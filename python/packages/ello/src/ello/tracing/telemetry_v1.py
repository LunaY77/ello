# pyright: strict
"""毕业论文 `telemetry.v1` 统一遥测信封、标准化错误分类与六大维度聚合落盘服务。"""

from __future__ import annotations

import asyncio
import hashlib
import importlib.metadata
import json
import os
import shutil
import subprocess
import time
from collections.abc import Mapping
from datetime import datetime
from functools import lru_cache
from pathlib import Path
from typing import Any, Literal, cast

from pydantic import BaseModel, ConfigDict, Field, JsonValue
from sqlalchemy import select

from ello.core.database import Database
from ello.core.logging import log
from ello.models import (
    BotMessageRow,
    RunRow,
    SwarmDispatchRow,
    SwarmTaskRow,
    SwarmTelemetrySummaryRow,
    VerificationReceiptRow,
)

TELEMETRY_SCHEMA_VERSION: Literal["telemetry.v1"] = "telemetry.v1"
type TelemetryAgentRole = Literal["coordinator", "worker", "reviewer"]
type TelemetryErrorCategory = Literal["infra", "model", "tool", "coordination", "task"]


@lru_cache(maxsize=1)
def resolve_server_version() -> str:
    """获取当前安装的 `ello` 服务端版本号。"""
    try:
        return importlib.metadata.version("ello")
    except importlib.metadata.PackageNotFoundError:
        return "0.0.0-dev"


@lru_cache(maxsize=1)
def resolve_server_git_sha() -> str:
    """获取当前 Ello 服务端源码包 Git 短提交 SHA（优先读取 `ELLO_GIT_SHA` 环境变量）。"""
    env_sha = os.environ.get("ELLO_GIT_SHA", "").strip()
    if env_sha:
        return env_sha[:12]
    git_bin = shutil.which("git")
    if not git_bin:
        return "unknown"
    package_dir = Path(__file__).resolve().parent
    try:
        res = subprocess.run(  # noqa: S603  # 固定只读 git rev-parse 命令
            [git_bin, "rev-parse", "--short=12", "HEAD"],
            cwd=str(package_dir),
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            timeout=3,
            check=False,
        )
        if res.returncode == 0 and res.stdout.strip():
            return res.stdout.strip()
    except (OSError, subprocess.SubprocessError) as exc:
        log.debug("无法解析服务端源码 Git SHA，降级为 unknown", error=str(exc))
    return "unknown"


async def resolve_server_git_sha_async() -> str:
    """在工作线程中异步解析并缓存服务端源码 Git SHA，严禁阻塞事件循环。"""
    return await asyncio.to_thread(resolve_server_git_sha)


def compute_stable_hash(payload: Mapping[str, JsonValue] | str) -> str:
    """计算配置或计划对象的稳定 `sha256:` 指纹（防实验漂移）。"""
    raw = payload if isinstance(payload, str) else json.dumps(payload, ensure_ascii=False, sort_keys=True)
    digest = hashlib.sha256(raw.encode("utf-8")).hexdigest()
    return f"sha256:{digest}"


class TelemetryErrorClassification(BaseModel):
    """标准化错误分类结构（严格区分基础设施/模型/工具/协调/任务五类故障）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    error_code: str
    category: TelemetryErrorCategory
    retryable: bool


def classify_telemetry_error(
    error_code: str | None,
    error_message: str | None = None,
) -> TelemetryErrorClassification:
    """将 `DomainErrorCode`、五位内核错误码与协调异常映射为标准 `{category, retryable}`。"""
    code = (error_code or "UNKNOWN").strip().upper()
    msg = (error_message or "").lower()

    if code.startswith("C10") or "RATE_LIMIT" in code or "429" in code or "TIMEOUT" in code or "INTERRUPTED" in code:
        return TelemetryErrorClassification(error_code=code, category="infra", retryable=True)
    if "MODEL" in code or code.startswith("C20") or "CONTEXT_LENGTH" in code:
        return TelemetryErrorClassification(error_code=code, category="model", retryable="UNAVAILABLE" in code)
    if (
        "STALE_DISPATCH" in code
        or "REVISION_CONFLICT" in code
        or "MAILBOX" in code
        or "WORKTREE_LEASE" in code
        or "SWARM_SCOPE" in code
        or "DAG_STALLED" in code
    ):
        return TelemetryErrorClassification(error_code=code, category="coordination", retryable=False)
    if "TOOL" in code or "PRECHECK" in code or "PERMISSION" in code or code.startswith("C30"):
        return TelemetryErrorClassification(error_code=code, category="tool", retryable=False)
    if "429" in msg or "connection" in msg or "timed out" in msg:
        return TelemetryErrorClassification(error_code=code, category="infra", retryable=True)
    return TelemetryErrorClassification(error_code=code, category="task", retryable=False)


class TelemetryV1Envelope(BaseModel):
    """单 Agent 与多 Agent 统一 `telemetry.v1` 事件信封（同时用于落盘与 `exec --json` 流）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    schema_version: Literal["telemetry.v1"] = TELEMETRY_SCHEMA_VERSION
    ts_ms: int = Field(default_factory=lambda: int(time.time() * 1000))
    server_version: str = Field(default_factory=resolve_server_version)
    server_git_sha: str = Field(default_factory=resolve_server_git_sha)
    config_hash: str = "sha256:default"
    plan_hash: str = "sha256:default"
    trace_id: str | None = None
    span_id: str | None = None
    swarm_id: str | None = None
    work_item_id: str | None = None
    task_id: str | None = None
    dispatch_id: str | None = None
    run_id: str | None = None
    parent_run_id: str | None = None
    agent_role: TelemetryAgentRole = "worker"
    bot_id: str | None = None
    depth: int = 0
    event_name: str = Field(min_length=1)
    error: TelemetryErrorClassification | None = None
    payload: dict[str, JsonValue] = Field(default_factory=dict)

    def to_jsonl_line(self) -> str:
        """序列化为单行紧凑 JSONL（供 `exec --json` 流式输出）。"""
        return json.dumps(self.model_dump(mode="json"), ensure_ascii=False, separators=(",", ":"))


class SwarmTelemetrySummary(BaseModel):
    """`RFC-1A §3.2` 毕业论文六大维度聚合指标完整模型（可直接导出 `summary.json`）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    schema_version: Literal["telemetry.v1"] = TELEMETRY_SCHEMA_VERSION
    swarm_id: str
    server_version: str
    server_git_sha: str
    config_hash: str
    plan_hash: str

    # 1. 执行效率与并行度
    wall_clock_ms: int = 0
    sum_worker_active_ms: int = 0
    critical_path_ms: int = 0
    parallel_speedup: float = 0.0
    max_concurrent_workers: int = 0
    slot_wait_ms_total: int = 0

    # 2. 成本与协作开销
    total_tokens: int = 0
    cost_usd_est: float = 0.0
    coordinator_tokens: int = 0
    reviewer_tokens: int = 0
    mailbox_payload_tokens_est: int = 0
    coordination_overhead_ratio: float = 0.0

    # 3. 上下文管理效率
    coordinator_peak_context_tokens: int = 0
    worker_peak_context_tokens: int = 0
    prune_count: int = 0
    compaction_count: int = 0
    cache_hit_ratio: float = 0.0
    prompt_cache_break_count: int = 0

    # 4. 可靠性与验证门禁
    submit_count: int = 0
    verifier_reject_count: int = 0
    false_completion_rate: float = 0.0
    final_pass: int | None = None

    # 5. 状态与死循环治理
    ping_pong_blocked_count: int = 0
    stale_dispatch_count: int = 0
    revision_conflict_count: int = 0
    timeout_kill_count: int = 0
    dag_deadlock_count: int = 0

    # 6. 双轨异常恢复
    infra_recovery_attempts: int = 0
    infra_recovery_success_rate: float = 0.0
    task_rework_attempts: int = 0
    task_rework_success_rate: float = 0.0


def _parse_iso_ms(ts: str | None) -> int | None:
    if not ts:
        return None
    try:
        dt = datetime.fromisoformat(ts.replace("Z", "+00:00"))
        return int(dt.timestamp() * 1000)
    except ValueError:
        return None


def _compute_critical_path_ms(tasks: list[SwarmTaskRow], task_durations: dict[str, int]) -> int:
    """在任务 DAG 上按拓扑记忆化计算最长依赖路径耗时（`critical_path_ms`）。"""
    deps_map: dict[str, list[str]] = {}
    for task in tasks:
        try:
            raw: object = json.loads(task.depends_on_task_ids_json or "[]")
            deps_map[task.id] = [str(d) for d in cast(list[object], raw)] if isinstance(raw, list) else []
        except ValueError:
            deps_map[task.id] = []

    memo: dict[str, int] = {}
    visiting: set[str] = set()

    def _longest_to(tid: str) -> int:
        if tid in memo:
            return memo[tid]
        if tid in visiting:
            return task_durations.get(tid, 0)
        visiting.add(tid)
        best_dep = 0
        for dep in deps_map.get(tid, ()):
            if dep in task_durations:
                best_dep = max(best_dep, _longest_to(dep))
        visiting.discard(tid)
        total = best_dep + task_durations.get(tid, 0)
        memo[tid] = total
        return total

    return max((_longest_to(t.id) for t in tasks), default=0)


def _compute_max_concurrency(intervals: list[tuple[int, int]]) -> int:
    """扫描线计算实测峰值并行活跃 Worker 数。"""
    events: list[tuple[int, int]] = []
    for start_ms, end_ms in intervals:
        events.append((start_ms, 1))
        events.append((max(start_ms, end_ms), -1))
    events.sort(key=lambda item: (item[0], item[1]))
    cur = 0
    peak = 0
    for _, delta in events:
        cur += delta
        if cur > peak:
            peak = cur
    return peak


class SwarmTelemetryService:
    """聚合并持久化 `swarm_telemetry_summaries`，支持导出毕业论文 `summary.json`。"""

    def __init__(self, db: Database) -> None:
        self._db = db

    async def compute_and_persist_summary(
        self,
        swarm_id: str,
        *,
        config_hash: str | None = None,
        plan_hash: str | None = None,
        final_pass: int | None = None,
        extra_counters: Mapping[str, int] | None = None,
    ) -> SwarmTelemetrySummary:
        """从控制面持久化表聚合指定 `swarm_id` 的全部六大维度指标并落盘。"""
        counters = dict(extra_counters or {})
        async with self._db.read_session() as session:
            tasks = list(
                (await session.execute(select(SwarmTaskRow).where(SwarmTaskRow.swarm_id == swarm_id))).scalars().all()
            )
            task_ids = [t.id for t in tasks]
            dispatches = (
                list(
                    (await session.execute(select(SwarmDispatchRow).where(SwarmDispatchRow.task_id.in_(task_ids))))
                    .scalars()
                    .all()
                )
                if task_ids
                else []
            )
            receipts = (
                list(
                    (
                        await session.execute(
                            select(VerificationReceiptRow).where(VerificationReceiptRow.task_id.in_(task_ids))
                        )
                    )
                    .scalars()
                    .all()
                )
                if task_ids
                else []
            )
            runs = list((await session.execute(select(RunRow).where(RunRow.swarm_id == swarm_id))).scalars().all())
            messages = list(
                (await session.execute(select(BotMessageRow).where(BotMessageRow.swarm_id == swarm_id))).scalars().all()
            )

        plan_tasks_json: list[JsonValue] = list(sorted(task_ids))
        server_git_sha = await resolve_server_git_sha_async()
        summary = self._aggregate_metrics(
            swarm_id=swarm_id,
            tasks=tasks,
            dispatches=dispatches,
            receipts=receipts,
            runs=runs,
            messages=messages,
            config_hash=config_hash or compute_stable_hash({"swarm_id": swarm_id}),
            plan_hash=plan_hash or compute_stable_hash({"tasks": plan_tasks_json}),
            final_pass=final_pass,
            counters=counters,
            server_git_sha=server_git_sha,
        )

        now = self._db.now()
        summary_json_str = json.dumps(summary.model_dump(mode="json"), ensure_ascii=False, separators=(",", ":"))
        async with self._db.uow() as uow:
            existing = await uow.session.get(SwarmTelemetrySummaryRow, swarm_id)
            if existing is None:
                row = SwarmTelemetrySummaryRow(
                    swarm_id=swarm_id,
                    schema_version=summary.schema_version,
                    server_version=summary.server_version,
                    server_git_sha=summary.server_git_sha,
                    config_hash=summary.config_hash,
                    plan_hash=summary.plan_hash,
                    summary_json=summary_json_str,
                    wall_clock_ms=summary.wall_clock_ms,
                    sum_worker_active_ms=summary.sum_worker_active_ms,
                    critical_path_ms=summary.critical_path_ms,
                    parallel_speedup=summary.parallel_speedup,
                    total_tokens=summary.total_tokens,
                    coordination_overhead_ratio=summary.coordination_overhead_ratio,
                    coordinator_peak_context_tokens=summary.coordinator_peak_context_tokens,
                    submit_count=summary.submit_count,
                    verifier_reject_count=summary.verifier_reject_count,
                    false_completion_rate=summary.false_completion_rate,
                    ping_pong_blocked_count=summary.ping_pong_blocked_count,
                    final_pass=summary.final_pass,
                    updated_at=now,
                )
                uow.session.add(row)
            else:
                existing.server_version = summary.server_version
                existing.server_git_sha = summary.server_git_sha
                existing.config_hash = summary.config_hash
                existing.plan_hash = summary.plan_hash
                existing.summary_json = summary_json_str
                existing.wall_clock_ms = summary.wall_clock_ms
                existing.sum_worker_active_ms = summary.sum_worker_active_ms
                existing.critical_path_ms = summary.critical_path_ms
                existing.parallel_speedup = summary.parallel_speedup
                existing.total_tokens = summary.total_tokens
                existing.coordination_overhead_ratio = summary.coordination_overhead_ratio
                existing.coordinator_peak_context_tokens = summary.coordinator_peak_context_tokens
                existing.submit_count = summary.submit_count
                existing.verifier_reject_count = summary.verifier_reject_count
                existing.false_completion_rate = summary.false_completion_rate
                existing.ping_pong_blocked_count = summary.ping_pong_blocked_count
                existing.final_pass = summary.final_pass
                existing.updated_at = now
            await uow.session.flush()
        return summary

    def _aggregate_metrics(
        self,
        *,
        swarm_id: str,
        tasks: list[SwarmTaskRow],
        dispatches: list[SwarmDispatchRow],
        receipts: list[VerificationReceiptRow],
        runs: list[RunRow],
        messages: list[BotMessageRow],
        config_hash: str,
        plan_hash: str,
        final_pass: int | None,
        counters: dict[str, int],
        server_git_sha: str,
    ) -> SwarmTelemetrySummary:
        start_timestamps: list[int] = []
        end_timestamps: list[int] = []
        worker_intervals: list[tuple[int, int]] = []
        task_durations: dict[str, int] = {}
        sum_worker_active_ms = 0

        for task in tasks:
            c_ms = _parse_iso_ms(task.created_at)
            u_ms = _parse_iso_ms(task.updated_at)
            if c_ms is not None:
                start_timestamps.append(c_ms)
            if u_ms is not None:
                end_timestamps.append(u_ms)
            task_durations[task.id] = max(0, (u_ms - c_ms)) if (c_ms is not None and u_ms is not None) else 0

        for disp in dispatches:
            s_ms = _parse_iso_ms(disp.started_at)
            e_ms = _parse_iso_ms(disp.ended_at) or s_ms
            if s_ms is not None and e_ms is not None:
                dur = max(0, e_ms - s_ms)
                sum_worker_active_ms += dur
                worker_intervals.append((s_ms, e_ms))
                start_timestamps.append(s_ms)
                end_timestamps.append(e_ms)

        wall_clock_ms = (
            max(0, max(end_timestamps) - min(start_timestamps)) if start_timestamps and end_timestamps else 0
        )
        critical_path_ms = _compute_critical_path_ms(tasks, task_durations)
        parallel_speedup = round(sum_worker_active_ms / wall_clock_ms, 4) if wall_clock_ms > 0 else 0.0
        max_concurrent_workers = _compute_max_concurrency(worker_intervals)

        coordinator_sessions = {t.coordinator_session_id for t in tasks}
        (
            total_tokens,
            cost_usd_est,
            coordinator_tokens,
            coordinator_peak_context,
            worker_peak_context,
            cached_tokens_total,
            input_tokens_total,
            run_timeout_kills,
        ) = self._aggregate_run_usage(runs, coordinator_sessions)
        timeout_kill_count = counters.get("timeout_kill_count", 0) + run_timeout_kills

        mailbox_chars = sum(len(m.payload_json or "") for m in messages)
        mailbox_payload_tokens_est = max(0, mailbox_chars // 4)
        reviewer_tokens = counters.get("reviewer_tokens", 0)
        denom_tokens = total_tokens + mailbox_payload_tokens_est
        coordination_overhead_ratio = (
            round((coordinator_tokens + reviewer_tokens + mailbox_payload_tokens_est) / denom_tokens, 4)
            if denom_tokens > 0
            else 0.0
        )
        cache_hit_ratio = round(cached_tokens_total / input_tokens_total, 4) if input_tokens_total > 0 else 0.0

        submit_count = len(receipts) or sum(1 for t in tasks if t.handoff_payload_json is not None)
        verifier_reject_count = sum(1 for r in receipts if r.exit_code != 0 or r.review_verdict == "changes_requested")
        false_completion_rate = round(verifier_reject_count / submit_count, 4) if submit_count > 0 else 0.0

        stale_dispatch_count = sum(1 for d in dispatches if d.status == "stale")
        infra_recovery_attempts = sum(d.infra_retry_count for d in dispatches) + sum(r.infra_retry_count for r in runs)
        infra_recovered_ok = sum(1 for d in dispatches if d.infra_retry_count > 0 and d.status == "completed")
        infra_recovery_success_rate = (
            round(infra_recovered_ok / infra_recovery_attempts, 4) if infra_recovery_attempts > 0 else 0.0
        )

        task_rework_attempts = sum(t.failure_count for t in tasks)
        reworked_completed = sum(1 for t in tasks if t.failure_count > 0 and t.status == "completed")
        task_rework_success_rate = (
            round(reworked_completed / task_rework_attempts, 4) if task_rework_attempts > 0 else 0.0
        )

        return SwarmTelemetrySummary(
            swarm_id=swarm_id,
            server_version=resolve_server_version(),
            server_git_sha=server_git_sha,
            config_hash=config_hash,
            plan_hash=plan_hash,
            wall_clock_ms=wall_clock_ms,
            sum_worker_active_ms=sum_worker_active_ms,
            critical_path_ms=critical_path_ms,
            parallel_speedup=parallel_speedup,
            max_concurrent_workers=max_concurrent_workers,
            slot_wait_ms_total=counters.get("slot_wait_ms_total", 0),
            total_tokens=total_tokens,
            cost_usd_est=round(cost_usd_est, 6),
            coordinator_tokens=coordinator_tokens,
            reviewer_tokens=reviewer_tokens,
            mailbox_payload_tokens_est=mailbox_payload_tokens_est,
            coordination_overhead_ratio=coordination_overhead_ratio,
            coordinator_peak_context_tokens=coordinator_peak_context,
            worker_peak_context_tokens=worker_peak_context,
            prune_count=counters.get("prune_count", 0),
            compaction_count=counters.get("compaction_count", 0),
            cache_hit_ratio=cache_hit_ratio,
            prompt_cache_break_count=counters.get("prompt_cache_break_count", 0),
            submit_count=submit_count,
            verifier_reject_count=verifier_reject_count,
            false_completion_rate=false_completion_rate,
            final_pass=final_pass,
            ping_pong_blocked_count=counters.get("ping_pong_blocked_count", 0),
            stale_dispatch_count=stale_dispatch_count,
            revision_conflict_count=counters.get("revision_conflict_count", 0),
            timeout_kill_count=timeout_kill_count,
            dag_deadlock_count=counters.get("dag_deadlock_count", 0),
            infra_recovery_attempts=infra_recovery_attempts,
            infra_recovery_success_rate=infra_recovery_success_rate,
            task_rework_attempts=task_rework_attempts,
            task_rework_success_rate=task_rework_success_rate,
        )

    async def export_summary_json(
        self,
        swarm_id: str,
        *,
        output_path: Path | None = None,
        recompute: bool = True,
    ) -> dict[str, JsonValue]:
        """导出指定 Swarm 的 `telemetry.v1` `summary.json` 字典，可选原子写入磁盘文件。"""
        if recompute:
            summary = await self.compute_and_persist_summary(swarm_id)
            data: dict[str, JsonValue] = dict(summary.model_dump(mode="json"))
        else:
            async with self._db.read_session() as session:
                row = await session.get(SwarmTelemetrySummaryRow, swarm_id)
            if row is None:
                summary = await self.compute_and_persist_summary(swarm_id)
                data = dict(summary.model_dump(mode="json"))
            else:
                data = json.loads(row.summary_json)

        if output_path is not None:
            rendered_text = json.dumps(data, ensure_ascii=False, indent=2) + "\n"

            def _write_summary() -> None:
                output_path.parent.mkdir(parents=True, exist_ok=True)
                output_path.write_text(rendered_text, encoding="utf-8")

            await asyncio.to_thread(_write_summary)
        return data

    @staticmethod
    def _aggregate_run_usage(
        runs: list[RunRow],
        coordinator_sessions: set[str],
    ) -> tuple[int, float, int, int, int, int, int, int]:
        total_tokens = 0
        cost_usd_est = 0.0
        coordinator_tokens = 0
        coordinator_peak_context = 0
        worker_peak_context = 0
        cached_tokens_total = 0
        input_tokens_total = 0
        timeout_kills = 0
        for run in runs:
            usage_map: dict[str, Any] = {}
            if run.usage_json:
                try:
                    loaded_usage: object = json.loads(run.usage_json)
                    if isinstance(loaded_usage, dict):
                        usage_map = cast(dict[str, Any], loaded_usage)
                except ValueError:
                    usage_map = {}
            prompt_tok = int(usage_map.get("prompt_tokens") or usage_map.get("input_tokens") or 0)
            completion_tok = int(usage_map.get("completion_tokens") or usage_map.get("output_tokens") or 0)
            cache_read_tok = int(
                usage_map.get("cache_read_tokens")
                or usage_map.get("cached_tokens")
                or usage_map.get("cache_read_input_tokens")
                or 0
            )
            cache_write_tok = int(usage_map.get("cache_write_tokens") or 0)
            reasoning_tok = int(usage_map.get("reasoning_tokens") or 0)
            context_tok = prompt_tok + cache_read_tok + cache_write_tok
            run_tokens = context_tok + completion_tok + reasoning_tok
            total_tokens += run_tokens
            cost_usd_est += float(run.cost_usd_est or 0.0)
            cached_tokens_total += cache_read_tok
            input_tokens_total += context_tok
            if run.session_id in coordinator_sessions:
                coordinator_tokens += run_tokens
                coordinator_peak_context = max(coordinator_peak_context, context_tok)
            else:
                worker_peak_context = max(worker_peak_context, context_tok)
            if run.error_code and "TIMEOUT" in run.error_code.upper():
                timeout_kills += 1
        return (
            total_tokens,
            cost_usd_est,
            coordinator_tokens,
            coordinator_peak_context,
            worker_peak_context,
            cached_tokens_total,
            input_tokens_total,
            timeout_kills,
        )


__all__ = [
    "TELEMETRY_SCHEMA_VERSION",
    "SwarmTelemetryService",
    "SwarmTelemetrySummary",
    "TelemetryAgentRole",
    "TelemetryErrorCategory",
    "TelemetryErrorClassification",
    "TelemetryV1Envelope",
    "classify_telemetry_error",
    "compute_stable_hash",
    "resolve_server_git_sha",
    "resolve_server_git_sha_async",
    "resolve_server_version",
]
