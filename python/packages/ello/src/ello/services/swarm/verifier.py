# pyright: strict
"""控制面双层硬性验证门禁（Deterministic Verifier + Independent Reviewer）与 4 KB HandoffPayload 校验。"""

from __future__ import annotations

import asyncio
import contextlib
import json
import shlex
from collections.abc import Mapping
from pathlib import Path
from typing import Literal

from pydantic import BaseModel, ConfigDict, Field, JsonValue, ValidationError
from sqlalchemy import select

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError
from ello.core.logging import log
from ello.models import ID_PREFIX_VERIFICATION_RECEIPT, VerificationReceiptRow, VerificationVerdict, generate_id
from ello_agent.environment import (
    WinJobObject,
    attach_process_to_job,
    process_group_spawn_kwargs,
    resolve_argv_executable,
    stop_process_group,
)

from .errors import SwarmInvalidStateError, SwarmScopeError

MAX_HANDOFF_PAYLOAD_BYTES = 4096
MAX_RECEIPT_STDOUT_BYTES = 8192
DEFAULT_VERIFIER_TIMEOUT_SECONDS = 300
_KILL_GRACE_SECONDS = 2.0


class HandoffChangedFile(BaseModel):
    """结构化交接载荷中的单文件变更统计。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    path: str = Field(min_length=1, max_length=512)
    added: int = Field(default=0, ge=0)
    removed: int = Field(default=0, ge=0)


class HandoffPayload(BaseModel):
    """Worker 向主控提交的 4 KB 结构化交接载荷（杜绝将子会话过程日志灌回主控）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    schema_version: Literal["1.0"] = "1.0"
    task_id: str = Field(min_length=1)
    dispatch_id: str = Field(min_length=1)
    worktree_id: str | None = None
    branch: str | None = None
    base_sha: str | None = None
    head_sha: str | None = None
    summary: str = Field(min_length=1, max_length=2000)
    changed_files: tuple[HandoffChangedFile, ...] = ()
    verification_receipt_id: str | None = None
    unresolved_risks: tuple[str, ...] = ()
    detail_session_ref: str | None = None


class VerificationPolicy(BaseModel):
    """任务/工作项级控制面验证策略（确定性命令 + 可选独立只读审查）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    command: str | None = Field(default=None, min_length=1, max_length=2000)
    timeout_seconds: int = Field(default=DEFAULT_VERIFIER_TIMEOUT_SECONDS, ge=1, le=3600)
    require_clean_git: bool = True
    require_independent_review: bool = False
    reviewer_bot_id: str | None = None


class VerificationReceiptView(BaseModel):
    """`verification_receipts` 只读领域视图。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str
    task_id: str
    dispatch_id: str
    head_sha: str
    command: str
    exit_code: int
    stdout_tail: str
    reviewer_bot_id: str | None = None
    review_verdict: VerificationVerdict | None = None
    review_notes: str | None = None
    verified_at: str


def row_to_receipt_view(row: VerificationReceiptRow) -> VerificationReceiptView:
    """将 ORM `VerificationReceiptRow` 转换为不可变领域视图。"""
    verdict: VerificationVerdict | None = None
    if row.review_verdict == "approved":
        verdict = "approved"
    elif row.review_verdict == "changes_requested":
        verdict = "changes_requested"
    return VerificationReceiptView(
        id=row.id,
        task_id=row.task_id,
        dispatch_id=row.dispatch_id,
        head_sha=row.head_sha,
        command=row.command,
        exit_code=row.exit_code,
        stdout_tail=row.stdout_tail,
        reviewer_bot_id=row.reviewer_bot_id,
        review_verdict=verdict,
        review_notes=row.review_notes,
        verified_at=row.verified_at,
    )


def validate_handoff_payload(raw: Mapping[str, JsonValue] | HandoffPayload) -> tuple[HandoffPayload, str]:
    """校验 `HandoffPayload` Schema 与 4 KB 硬字节上限，返回强类型模型与规范 JSON。"""
    try:
        model = raw if isinstance(raw, HandoffPayload) else HandoffPayload.model_validate(raw)
    except ValidationError as exc:
        raise SwarmInvalidStateError(
            f"Invalid HandoffPayload schema: {exc}",
            details={"errors": str(exc)},
        ) from exc
    serialized = json.dumps(model.model_dump(mode="json"), ensure_ascii=False, separators=(",", ":"))
    byte_len = len(serialized.encode("utf-8"))
    if byte_len > MAX_HANDOFF_PAYLOAD_BYTES:
        raise SwarmInvalidStateError(
            f"HandoffPayload exceeds {MAX_HANDOFF_PAYLOAD_BYTES} bytes limit (got {byte_len} bytes).",
            details={"max_bytes": MAX_HANDOFF_PAYLOAD_BYTES, "actual_bytes": byte_len},
        )
    return model, serialized


def _truncate_tail(text: str, max_bytes: int = MAX_RECEIPT_STDOUT_BYTES) -> str:
    encoded = text.encode("utf-8")
    if len(encoded) <= max_bytes:
        return text
    return encoded[-max_bytes:].decode("utf-8", errors="ignore")


async def _run_exec(argv: tuple[str, ...], *, cwd: Path, timeout_seconds: int) -> tuple[int, str]:
    """在目标目录以无 Shell 注入风险的 `create_subprocess_exec` 执行命令并捕获有界尾部输出。"""
    launch_argv = resolve_argv_executable(argv)
    job: WinJobObject | None = None
    try:
        proc = await asyncio.create_subprocess_exec(
            *launch_argv,
            cwd=str(cwd),
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.STDOUT,
            **process_group_spawn_kwargs(),
        )
    except OSError as exc:
        cmd_name = argv[0] if argv else "<empty>"
        return 127, _truncate_tail(f"Failed to execute command '{cmd_name}': {exc}")
    job = attach_process_to_job(proc.pid)
    try:
        stdout_bytes, _ = await asyncio.wait_for(proc.communicate(), timeout=timeout_seconds)
    except TimeoutError:
        if proc.returncode is None and proc.pid > 0:
            with contextlib.suppress(ProcessLookupError, OSError):
                await stop_process_group(proc.pid, _KILL_GRACE_SECONDS, job_handle=job)
        with contextlib.suppress(ProcessLookupError, OSError):
            await proc.wait()
        return 124, f"Verification command timed out after {timeout_seconds}s."
    finally:
        if job is not None:
            job.close()
    output_text = stdout_bytes.decode("utf-8", errors="replace").strip()
    return int(proc.returncode or 0), _truncate_tail(output_text)


async def read_worktree_git_state(worktree_path: Path) -> tuple[str, list[str], str | None]:
    """读取目标 Worktree 当前 `HEAD` SHA、`git status --porcelain` 脏文件列表与 Git 命令错误。"""
    head_code, head_out = await _run_exec(("git", "rev-parse", "HEAD"), cwd=worktree_path, timeout_seconds=15)
    head_sha = head_out.splitlines()[0].strip() if head_code == 0 and head_out else "unknown"
    status_code, status_out = await _run_exec(("git", "status", "--porcelain"), cwd=worktree_path, timeout_seconds=15)
    dirty_lines = [line for line in status_out.splitlines() if line.strip()] if status_code == 0 else []
    errors: list[str] = []
    if head_code != 0:
        errors.append(f"git rev-parse HEAD failed (exit {head_code}): {head_out}")
    if status_code != 0:
        errors.append(f"git status --porcelain failed (exit {status_code}): {status_out}")
    git_error = "; ".join(errors) if errors else None
    return head_sha, dirty_lines, git_error


async def _execute_policy_command(worktree_path: Path, policy: VerificationPolicy) -> tuple[int, str]:
    """解析并执行确定性验证命令，非法语法或空命令直接早返回 Fail-Closed 错误码。"""
    command_text = policy.command or ""
    try:
        argv = tuple(shlex.split(command_text))
    except ValueError as exc:
        return 1, _truncate_tail(f"Invalid verification command syntax: {exc}")
    if not argv:
        return 1, "Empty verification command."
    return await _run_exec(argv, cwd=worktree_path, timeout_seconds=policy.timeout_seconds)


class SwarmVerifierGate:
    """控制面双层硬性验证门禁服务：确定性测试执行 + 独立只读审查签发。"""

    def __init__(self, db: Database) -> None:
        self._db = db

    async def run_deterministic_gate(
        self,
        *,
        task_id: str,
        dispatch_id: str,
        worktree_path: Path | None,
        policy: VerificationPolicy,
        fallback_head_sha: str = "no-worktree",
    ) -> tuple[VerificationReceiptRow, bool]:
        """在目标 Worktree 执行干净 `git status` 检查与确定性命令，并持久化 `verification_receipts`。"""
        head_sha = fallback_head_sha
        dirty_lines: list[str] = []
        git_error: str | None = None
        wt_exists = worktree_path is not None and await asyncio.to_thread(worktree_path.is_dir)
        if worktree_path is not None and wt_exists:
            head_sha, dirty_lines, git_error = await read_worktree_git_state(worktree_path)

        command_str = policy.command or "git-clean-check"
        if worktree_path is not None and not wt_exists:
            exit_code = 1
            stdout_tail = "Target worktree directory does not exist for deterministic verification."
        elif worktree_path is not None and git_error is not None:
            exit_code = 1
            stdout_tail = _truncate_tail(f"Failed to read git state for verification: {git_error}")
        elif worktree_path is not None and policy.require_clean_git and dirty_lines:
            exit_code = 1
            stdout_tail = _truncate_tail(
                f"Dirty worktree detected ({len(dirty_lines)} uncommitted entries):\n" + "\n".join(dirty_lines[:20])
            )
        elif policy.command is None:
            exit_code = 0
            stdout_tail = "Clean worktree verified."
        elif worktree_path is None:
            exit_code = 1
            stdout_tail = "Target worktree directory does not exist for deterministic verification."
        else:
            exit_code, stdout_tail = await _execute_policy_command(worktree_path, policy)

        now = self._db.now()
        receipt = VerificationReceiptRow(
            id=generate_id(ID_PREFIX_VERIFICATION_RECEIPT),
            task_id=task_id,
            dispatch_id=dispatch_id,
            head_sha=head_sha,
            command=command_str,
            exit_code=exit_code,
            stdout_tail=stdout_tail,
            verified_at=now,
        )
        async with self._db.uow() as uow:
            uow.session.add(receipt)
            await uow.session.flush()

        passed = exit_code == 0
        log.info(
            "控制面确定性 Verifier Gate 执行完成",
            event_name="swarm_verifier_deterministic_finished",
            receipt_id=receipt.id,
            task_id=task_id,
            dispatch_id=dispatch_id,
            head_sha=head_sha,
            exit_code=exit_code,
            passed=passed,
        )
        return receipt, passed

    async def record_independent_review(
        self,
        *,
        receipt_id: str,
        reviewer_bot_id: str,
        worker_bot_id: str | None,
        verdict: VerificationVerdict,
        notes: str | None = None,
        expected_task_id: str | None = None,
        expected_dispatch_id: str | None = None,
        expected_reviewer_bot_id: str | None = None,
    ) -> VerificationReceiptRow:
        """记录独立只读审查结论；强制禁止自审、跨任务/过期派发冒用及未通过确定性门禁的放行。"""
        if worker_bot_id is not None and reviewer_bot_id == worker_bot_id:
            raise SwarmScopeError(
                f"Bot '{reviewer_bot_id}' cannot independently review its own task.",
                details={"reviewer_bot_id": reviewer_bot_id, "worker_bot_id": worker_bot_id},
            )
        if expected_reviewer_bot_id is not None and reviewer_bot_id != expected_reviewer_bot_id:
            raise SwarmScopeError(
                f"Bot '{reviewer_bot_id}' is not the designated reviewer '{expected_reviewer_bot_id}'.",
                details={
                    "reviewer_bot_id": reviewer_bot_id,
                    "expected_reviewer_bot_id": expected_reviewer_bot_id,
                },
            )
        async with self._db.uow() as uow:
            row = await uow.session.get(VerificationReceiptRow, receipt_id)
            if row is None:
                raise ResourceNotFoundError(entity="verification_receipt", entity_id=receipt_id)
            if expected_task_id is not None and row.task_id != expected_task_id:
                raise SwarmScopeError(
                    f"Verification receipt '{receipt_id}' belongs to task '{row.task_id}', not '{expected_task_id}'.",
                    details={"receipt_id": receipt_id, "receipt_task_id": row.task_id, "task_id": expected_task_id},
                )
            if expected_dispatch_id is not None and row.dispatch_id != expected_dispatch_id:
                raise SwarmScopeError(
                    f"Verification receipt '{receipt_id}' belongs to dispatch '{row.dispatch_id}', "
                    f"not active dispatch '{expected_dispatch_id}'.",
                    details={
                        "receipt_id": receipt_id,
                        "receipt_dispatch_id": row.dispatch_id,
                        "active_dispatch_id": expected_dispatch_id,
                    },
                )
            if verdict == "approved" and row.exit_code != 0:
                raise SwarmInvalidStateError(
                    f"Cannot approve verification receipt '{receipt_id}' because deterministic gate failed "
                    f"(exit_code={row.exit_code}).",
                    details={"receipt_id": receipt_id, "exit_code": row.exit_code},
                )
            row.reviewer_bot_id = reviewer_bot_id
            row.review_verdict = verdict
            row.review_notes = notes
            await uow.session.flush()
            updated = row
        log.info(
            "独立只读审查结论已落盘",
            event_name="swarm_verifier_review_recorded",
            receipt_id=receipt_id,
            reviewer_bot_id=reviewer_bot_id,
            verdict=verdict,
        )
        return updated

    async def get_latest_receipt_for_task(self, task_id: str) -> VerificationReceiptRow | None:
        """查询指定 SwarmTask 的最新一条验证回执。"""
        async with self._db.read_session() as session:
            stmt = (
                select(VerificationReceiptRow)
                .where(VerificationReceiptRow.task_id == task_id)
                .order_by(VerificationReceiptRow.verified_at.desc(), VerificationReceiptRow.id.desc())
                .limit(1)
            )
            return (await session.execute(stmt)).scalar_one_or_none()


__all__ = [
    "DEFAULT_VERIFIER_TIMEOUT_SECONDS",
    "MAX_HANDOFF_PAYLOAD_BYTES",
    "MAX_RECEIPT_STDOUT_BYTES",
    "HandoffChangedFile",
    "HandoffPayload",
    "SwarmVerifierGate",
    "VerificationPolicy",
    "VerificationReceiptView",
    "read_worktree_git_state",
    "row_to_receipt_view",
    "validate_handoff_payload",
]
