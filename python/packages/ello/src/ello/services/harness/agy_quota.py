# pyright: strict
"""Antigravity `/usage` 实时额度轮询服务（`agy -p /usage --output-format json`）。"""

from __future__ import annotations

import asyncio
import contextlib
import json
import os
import re
import time
from asyncio.subprocess import PIPE
from collections.abc import Callable, Mapping, Sequence
from datetime import UTC, datetime
from pathlib import Path
from typing import Any, Final, Literal, cast

from pydantic import BaseModel, ConfigDict, Field

from ello.core.logging import log
from ello_agent.environment import (
    WinJobObject,
    attach_process_to_job,
    process_group_spawn_kwargs,
    resolve_argv_executable,
    stop_process_group,
)

from .agy_guard import (
    AGY_DISABLE_AUTO_UPDATE_ENV,
    MIN_AGY_USAGE_VERSION,
    has_agy_credentials_without_keychain_prompt,
    resolve_agy_binary,
)
from .base import utc_now_iso
from .subprocess_exec import probe_cli_version, version_is_below

type AgyQuotaWindow = Literal["5h", "weekly", "unknown"]
type AgyQuotaStatus = Literal[
    "ok",
    "missing_credentials",
    "no_subscription",
    "rate_limited",
    "unavailable",
    "error",
]

DEFAULT_POLL_INTERVAL_SECONDS: Final[float] = 900.0  # 15 分钟
MIN_REFETCH_DEBOUNCE_SECONDS: Final[float] = 300.0  # 5 分钟防抖
MIN_FORCE_REFRESH_SECONDS: Final[float] = 30.0  # 30s 强制刷新最小间隔
BASE_BACKOFF_SECONDS: Final[float] = 30.0  # 失败指数退避基数
STALE_AFTER_SECONDS: Final[float] = 1800.0  # 缓存超过 30 分钟标 stale
USAGE_COMMAND_TIMEOUT_SECONDS: Final[float] = 30.0
USAGE_MAX_STDOUT_BYTES: Final[int] = 512 * 1024

_LIMIT_REMAINING_SUFFIX: re.Pattern[str] = re.compile(r"\s*limit\s+remaining\s*$", re.IGNORECASE)
_WINDOW_MINUTES: dict[AgyQuotaWindow, int] = {"5h": 300, "weekly": 10080, "unknown": 0}


class AgyQuotaBucket(BaseModel):
    """单个 Antigravity 模型池的剩余额度与重置窗口。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str
    group: str
    label: str
    window: AgyQuotaWindow
    window_minutes: int = Field(ge=0)
    remaining_fraction: float = Field(ge=0.0, le=1.0)
    used_percent: int = Field(ge=0, le=100)
    resets_at: str | None = None


def _empty_bucket_list() -> list[AgyQuotaBucket]:
    return []


class AgyQuotaSnapshot(BaseModel):
    """Antigravity 全局额度快照（供 `/v1/harnesses/agy/quota` 与 `GET /v1/usage` 共用）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    status: AgyQuotaStatus = "unavailable"
    fetched_at: str | None = None
    stale: bool = False
    error_message: str | None = None
    buckets: list[AgyQuotaBucket] = Field(default_factory=_empty_bucket_list)
    most_constrained_percent: int | None = None


class BillingGuardTrippedError(RuntimeError):
    """`/usage` 响应意外出现 `num_turns > 0` 或非空 `conversation_id`，立即熔断防止偷跑计费。"""


def _normalize_window(raw: object) -> AgyQuotaWindow:
    text = str(raw or "").strip().lower()
    if text in {"5h", "5_hour", "five_hour", "five-hour"}:
        return "5h"
    if text in {"weekly", "week", "7d"}:
        return "weekly"
    return "unknown"


def _normalize_label(raw_name: str, window: AgyQuotaWindow) -> str:
    cleaned = _LIMIT_REMAINING_SUFFIX.sub("", raw_name.strip()).strip()
    if cleaned:
        return cleaned
    if window == "5h":
        return "5h"
    if window == "weekly":
        return "Weekly"
    return raw_name.strip() or "Quota"


def _normalize_reset_time(raw: object) -> str | None:
    if not isinstance(raw, str):
        return None
    text = raw.strip()
    if not text or text.startswith("1970-01-01T00:00:00"):
        return None
    return text


def _extract_json_envelope(stdout_text: str) -> dict[str, Any] | None:
    """逐行扫描 stdout 寻找有效 JSON 对象信封（容忍前后日志噪声）。"""
    for line in stdout_text.splitlines():
        stripped = line.strip()
        if not stripped.startswith("{"):
            continue
        try:
            parsed: object = json.loads(stripped)
        except json.JSONDecodeError:
            continue
        if isinstance(parsed, dict):
            return cast(dict[str, Any], parsed)
    stripped_all = stdout_text.strip()
    if stripped_all.startswith("{"):
        try:
            parsed_all: object = json.loads(stripped_all)
        except json.JSONDecodeError:
            return None
        if isinstance(parsed_all, dict):
            return cast(dict[str, Any], parsed_all)
    return None


def _parse_group_buckets(groups_raw: Sequence[Any]) -> list[AgyQuotaBucket]:
    buckets: list[AgyQuotaBucket] = []
    for group_item in groups_raw:
        if not isinstance(group_item, Mapping):
            continue
        group_map = cast(Mapping[str, Any], group_item)
        group_name = str(group_map.get("name") or "Antigravity").strip()
        raw_buckets = group_map.get("buckets")
        if not isinstance(raw_buckets, Sequence):
            continue
        for bucket_item in cast(Sequence[object], raw_buckets):
            parsed_bucket = _parse_single_bucket(group_name, bucket_item)
            if parsed_bucket is not None:
                buckets.append(parsed_bucket)
    return buckets


def _parse_single_bucket(group_name: str, bucket_item: object) -> AgyQuotaBucket | None:
    if not isinstance(bucket_item, Mapping):
        return None
    b_map = cast(Mapping[str, Any], bucket_item)
    if b_map.get("disabled") is True:
        return None
    raw_rem = b_map.get("remaining_fraction")
    if not isinstance(raw_rem, (int, float)) or isinstance(raw_rem, bool):
        return None
    rem_clamped = max(0.0, min(1.0, float(raw_rem)))
    used_pct = max(0, min(100, round((1.0 - rem_clamped) * 100.0)))
    window = _normalize_window(b_map.get("window"))
    bucket_id = str(b_map.get("id") or f"{group_name.lower()}-{window}").strip()
    raw_name = str(b_map.get("name") or window)
    return AgyQuotaBucket(
        id=bucket_id,
        group=group_name,
        label=_normalize_label(raw_name, window),
        window=window,
        window_minutes=_WINDOW_MINUTES[window],
        remaining_fraction=rem_clamped,
        used_percent=used_pct,
        resets_at=_normalize_reset_time(b_map.get("reset_time")),
    )


def parse_agy_usage_json(stdout_text: str, *, fetched_at: str | None = None) -> AgyQuotaSnapshot:
    """解析 `agy -p /usage --output-format json` 输出；若命中计费误触立即抛 `BillingGuardTrippedError`。"""
    envelope = _extract_json_envelope(stdout_text)
    if envelope is None:
        return AgyQuotaSnapshot(status="error", fetched_at=fetched_at, error_message="无法解析 agy /usage JSON 响应。")

    num_turns = envelope.get("num_turns")
    conv_id = str(envelope.get("conversation_id") or "").strip()
    if (isinstance(num_turns, int) and not isinstance(num_turns, bool) and num_turns > 0) or conv_id:
        raise BillingGuardTrippedError(
            f"agy /usage unexpectedly triggered a model turn (num_turns={num_turns!r}, conversation_id={conv_id!r}); "
            "halting quota polling to prevent accidental billing."
        )

    if str(envelope.get("status") or "").upper() != "SUCCESS":
        err_msg = str(envelope.get("error") or envelope.get("message") or "agy /usage 返回非 SUCCESS 状态")
        return AgyQuotaSnapshot(status=classify_usage_error(err_msg), fetched_at=fetched_at, error_message=err_msg)

    cmd_raw = envelope.get("command")
    cmd: Mapping[str, Any] = cast(Mapping[str, Any], cmd_raw) if isinstance(cmd_raw, Mapping) else {}
    if str(cmd.get("name") or "").lower() != "usage":
        return AgyQuotaSnapshot(
            status="error",
            fetched_at=fetched_at,
            error_message="agy /usage 响应缺少 command.name=usage。",
        )

    data_raw = cmd.get("data")
    data: Mapping[str, Any] = cast(Mapping[str, Any], data_raw) if isinstance(data_raw, Mapping) else {}
    groups_raw = data.get("groups")
    if not isinstance(groups_raw, Sequence):
        return AgyQuotaSnapshot(
            status="error",
            fetched_at=fetched_at,
            error_message="agy /usage 响应缺少 groups 数组。",
        )

    buckets = _parse_group_buckets(cast(Sequence[Any], groups_raw))
    most_constrained = max((b.used_percent for b in buckets), default=None)
    return AgyQuotaSnapshot(
        status="ok",
        fetched_at=fetched_at or utc_now_iso(),
        stale=False,
        error_message=None,
        buckets=buckets,
        most_constrained_percent=most_constrained,
    )


def classify_usage_error(text: str) -> AgyQuotaStatus:
    """将 `/usage` stderr 或错误文案归类为标准 `AgyQuotaStatus`（RFC-1C §3.1）。"""
    lowered = text.lower()
    if any(tok in lowered for tok in ("unauthenticated", "authentication required", "401", "not logged in")):
        return "missing_credentials"
    if any(tok in lowered for tok in ("permission_denied", "403", "subscription_required", "no subscription")):
        return "no_subscription"
    if any(tok in lowered for tok in ("resource_exhausted", "429", "rate limit", "quota exceeded")):
        return "rate_limited"
    return "error"


def compute_backoff_seconds(failure_streak: int) -> float:
    """失败指数退避：`30s * 2^(streak - 1)`，上限 15 分钟（900s）。"""
    if failure_streak <= 0:
        return DEFAULT_POLL_INTERVAL_SECONDS
    return min(DEFAULT_POLL_INTERVAL_SECONDS, BASE_BACKOFF_SECONDS * (2 ** (failure_streak - 1)))


def _is_snapshot_stale(fetched_at: str | None, *, now_dt: datetime) -> bool:
    if not fetched_at:
        return False
    try:
        parsed = datetime.fromisoformat(fetched_at.replace("Z", "+00:00"))
    except ValueError:
        return False
    return (now_dt - parsed.astimezone(UTC)).total_seconds() > STALE_AFTER_SECONDS


_USAGE_MAX_STDERR_BYTES: Final[int] = 65536


async def _read_stream_bounded(stream: asyncio.StreamReader | None, max_bytes: int) -> tuple[bytes, bool]:
    """有界分块读取子进程流，防止异常输出撑爆内存；返回 `(data, truncated)`。"""
    if stream is None:
        return b"", False
    chunks: list[bytes] = []
    total = 0
    while True:
        remaining = max_bytes + 1 - total
        if remaining <= 0:
            return b"".join(chunks)[:max_bytes], True
        chunk = await stream.read(min(16384, remaining))
        if not chunk:
            break
        chunks.append(chunk)
        total += len(chunk)
    joined = b"".join(chunks)
    if len(joined) > max_bytes:
        return joined[:max_bytes], True
    return joined, False


class AgyQuotaPoller:
    """Antigravity `/usage` 独立后台轮询器（15m 周期、5m 防抖、30s 强刷保护、防串号与计费熔断）。"""

    def __init__(
        self,
        *,
        binary: str = "agy",
        gemini_dir: Path | None = None,
        get_login_revision: Callable[[], int] | None = None,
        get_known_authenticated: Callable[[], bool | None] | None = None,
        on_snapshot_changed: Callable[[AgyQuotaSnapshot], None] | None = None,
        poll_interval_seconds: float = DEFAULT_POLL_INTERVAL_SECONDS,
        min_refetch_seconds: float = MIN_REFETCH_DEBOUNCE_SECONDS,
        min_force_refresh_seconds: float = MIN_FORCE_REFRESH_SECONDS,
        monotonic_clock: Callable[[], float] = time.monotonic,
        wall_clock: Callable[[], datetime] | None = None,
    ) -> None:
        self._binary = binary
        self._gemini_dir = gemini_dir
        self._get_login_revision = get_login_revision or (lambda: 0)
        self._get_known_authenticated = get_known_authenticated or (lambda: None)
        self._on_snapshot_changed = on_snapshot_changed
        self._poll_interval_seconds = poll_interval_seconds
        self._min_refetch_seconds = min_refetch_seconds
        self._min_force_refresh_seconds = min_force_refresh_seconds
        self._monotonic = monotonic_clock
        self._wall_clock = wall_clock or (lambda: datetime.now(UTC))

        self._snapshot = AgyQuotaSnapshot(status="unavailable")
        self._last_attempt_mono: float | None = None
        self._last_force_mono: float | None = None
        self._failure_streak = 0
        self._suspended_until_login = False
        self._blacklisted_binaries: set[str] = set()
        self._fetch_lock = asyncio.Lock()
        self._bg_task: asyncio.Task[None] | None = None
        self._wake_event = asyncio.Event()
        self._closed = False

    def set_on_snapshot_changed(self, callback: Callable[[AgyQuotaSnapshot], None] | None) -> None:
        self._on_snapshot_changed = callback

    def snapshot(self) -> AgyQuotaSnapshot:
        """返回当前内存快照，并按 30 分钟规则动态计算 `stale` 标记。"""
        snap = self._snapshot
        if snap.status == "ok" and _is_snapshot_stale(snap.fetched_at, now_dt=self._wall_clock()):
            return snap.model_copy(update={"stale": True})
        return snap

    def ensure_started(self) -> None:
        """懒启动独立后台轮询协程（幂等）。"""
        if self._closed:
            return
        if self._bg_task is None or self._bg_task.done():
            self._bg_task = asyncio.create_task(self._poll_loop(), name="agy-quota-poller")

    def notify_login_changed(self) -> None:
        """登录成功或换号后解除挂起态并立即唤醒后台轮询刷新。"""
        self._suspended_until_login = False
        self._failure_streak = 0
        self._last_attempt_mono = None
        self._last_force_mono = None
        self._wake_event.set()
        self.ensure_started()

    async def refresh(self, *, force: bool = False) -> AgyQuotaSnapshot:
        """执行一次额度抓取（受 5 分钟防抖 / 30s 强制刷新最小间隔与防串号保护）。"""
        now_mono = self._monotonic()
        if force:
            if (
                self._last_force_mono is not None
                and (now_mono - self._last_force_mono) < self._min_force_refresh_seconds
                and self._snapshot.status == "ok"
            ):
                return self.snapshot()
            self._suspended_until_login = False
        else:
            if self._suspended_until_login:
                return self.snapshot()
            if (
                self._last_attempt_mono is not None
                and (now_mono - self._last_attempt_mono) < self._min_refetch_seconds
                and self._snapshot.fetched_at is not None
            ):
                return self.snapshot()

        async with self._fetch_lock:
            return await self._fetch_once(force=force)

    async def _fetch_once(self, *, force: bool) -> AgyQuotaSnapshot:
        rev_before = self._get_login_revision()
        now_mono = self._monotonic()
        self._last_attempt_mono = now_mono
        if force:
            self._last_force_mono = now_mono

        env = {**os.environ, AGY_DISABLE_AUTO_UPDATE_ENV: "true"}
        executable = resolve_agy_binary(self._binary, env=env)
        if executable is None:
            return self._commit_snapshot(
                AgyQuotaSnapshot(status="unavailable", error_message="未检测到本机 agy CLI。"),
                is_failure=False,
            )
        if executable in self._blacklisted_binaries:
            return self._commit_snapshot(
                AgyQuotaSnapshot(
                    status="unavailable",
                    error_message="当前 agy 二进制已因 /usage 计费护栏熔断停止轮询。",
                ),
                is_failure=False,
            )

        installed, cli_version = await probe_cli_version(executable, args=("--version",), env=env)
        if not installed or version_is_below(cli_version, MIN_AGY_USAGE_VERSION):
            return self._commit_snapshot(
                AgyQuotaSnapshot(
                    status="unavailable",
                    error_message=(
                        f"agy 版本（{cli_version or 'unknown'}）低于 /usage 最低要求 {MIN_AGY_USAGE_VERSION}。"
                    ),
                ),
                is_failure=False,
            )

        # force=True（用户手动刷新）不应被缓存的 known_auth=False 短路，允许外部终端登录后立即生效
        known_auth = None if force else self._get_known_authenticated()
        if known_auth is True:
            has_creds = True
        elif known_auth is False:
            has_creds = False
        else:
            has_creds = await asyncio.to_thread(has_agy_credentials_without_keychain_prompt, self._gemini_dir, env=env)
        if not has_creds:
            self._suspended_until_login = True
            return self._commit_snapshot(
                AgyQuotaSnapshot(
                    status="missing_credentials",
                    error_message="未检测到 Antigravity 登录凭证，请先完成 Google 登录。",
                ),
                is_failure=False,
            )

        snap = await self._run_usage_command(executable, env=env)
        rev_after = self._get_login_revision()
        if rev_after != rev_before:
            log.info("harness.agy.quota_discarded_login_revision_changed", before=rev_before, after=rev_after)
            self._wake_event.set()
            return self.snapshot()

        return self._commit_snapshot(snap, is_failure=(snap.status in {"error", "rate_limited"}))

    async def _reap_proc(self, proc: asyncio.subprocess.Process, *, job: WinJobObject | None = None) -> None:
        if proc.returncode is None:
            with contextlib.suppress(ProcessLookupError, OSError):
                await stop_process_group(proc.pid, 2.0, job_handle=job)
        with contextlib.suppress(ProcessLookupError, OSError, TimeoutError):
            await asyncio.wait_for(proc.wait(), timeout=2.0)

    def _decode_usage_result(
        self,
        executable: str,
        returncode: int | None,
        stdout_text: str,
        stderr_text: str,
    ) -> AgyQuotaSnapshot:
        if returncode != 0:
            status = classify_usage_error(f"{stderr_text}\n{stdout_text}")
            if status == "missing_credentials":
                self._suspended_until_login = True
            return AgyQuotaSnapshot(
                status=status,
                fetched_at=self._snapshot.fetched_at if status == "rate_limited" else None,
                stale=bool(self._snapshot.buckets) if status == "rate_limited" else False,
                buckets=list(self._snapshot.buckets) if status == "rate_limited" else [],
                most_constrained_percent=self._snapshot.most_constrained_percent if status == "rate_limited" else None,
                error_message=(stderr_text.strip() or f"agy /usage exit code {returncode}")[:240],
            )
        try:
            parsed = parse_agy_usage_json(stdout_text, fetched_at=utc_now_iso())
        except BillingGuardTrippedError as exc:
            self._blacklisted_binaries.add(executable)
            self._suspended_until_login = True
            log.error("harness.agy.quota_billing_guard_tripped", executable=executable, reason=str(exc))
            return AgyQuotaSnapshot(status="unavailable", error_message=str(exc))
        if parsed.status == "missing_credentials":
            self._suspended_until_login = True
        return parsed

    async def _run_usage_command(self, executable: str, *, env: Mapping[str, str]) -> AgyQuotaSnapshot:
        # 绝对禁止传 --disable-slash-commands，否则 /usage 会按普通文本计费！
        argv = [executable, "-p", "/usage", "--output-format", "json", "--print-timeout", "20s"]
        if self._gemini_dir is not None:
            argv.extend(["--gemini-dir", str(self._gemini_dir)])
        launch_argv = resolve_argv_executable(argv, env=env)
        creating = asyncio.ensure_future(
            asyncio.create_subprocess_exec(
                *launch_argv,
                env=dict(env),
                stdin=PIPE,
                stdout=PIPE,
                stderr=PIPE,
                **process_group_spawn_kwargs(),
            )
        )
        try:
            proc = await asyncio.shield(creating)
        except asyncio.CancelledError:
            with contextlib.suppress(OSError, RuntimeError, asyncio.CancelledError):
                spawned = await creating
                spawned_job = attach_process_to_job(spawned.pid)
                try:
                    await self._reap_proc(spawned, job=spawned_job)
                finally:
                    if spawned_job is not None:
                        spawned_job.close()
            raise
        except OSError as exc:
            return AgyQuotaSnapshot(status="error", error_message=f"启动 agy /usage 失败：{exc}")

        job = attach_process_to_job(proc.pid)
        try:
            if proc.stdin is not None:
                proc.stdin.close()
            async with asyncio.timeout(USAGE_COMMAND_TIMEOUT_SECONDS):
                (stdout_bytes, stdout_truncated), (stderr_bytes, _) = await asyncio.gather(
                    _read_stream_bounded(proc.stdout, USAGE_MAX_STDOUT_BYTES),
                    _read_stream_bounded(proc.stderr, _USAGE_MAX_STDERR_BYTES),
                )
                if stdout_truncated:
                    await self._reap_proc(proc, job=job)
                else:
                    await proc.wait()
        except TimeoutError:
            await self._reap_proc(proc, job=job)
            return AgyQuotaSnapshot(status="error", error_message="agy /usage 执行超时（30s）。")
        except asyncio.CancelledError:
            await self._reap_proc(proc, job=job)
            raise
        finally:
            if job is not None:
                job.close()

        return self._decode_usage_result(
            executable,
            proc.returncode,
            stdout_bytes.decode("utf-8", errors="replace"),
            stderr_bytes.decode("utf-8", errors="replace"),
        )

    def _commit_snapshot(self, new_snap: AgyQuotaSnapshot, *, is_failure: bool) -> AgyQuotaSnapshot:
        if is_failure:
            self._failure_streak += 1
            if self._snapshot.status == "ok" and self._snapshot.buckets and new_snap.status == "error":
                # 刷新失败时保留上次读数并标 stale
                merged = self._snapshot.model_copy(update={"stale": True, "error_message": new_snap.error_message})
                changed = merged != self._snapshot
                self._snapshot = merged
                if changed and self._on_snapshot_changed is not None:
                    self._on_snapshot_changed(merged)
                return self.snapshot()
        else:
            self._failure_streak = 0

        changed = new_snap != self._snapshot
        self._snapshot = new_snap
        if changed and self._on_snapshot_changed is not None:
            self._on_snapshot_changed(new_snap)
        return self.snapshot()

    async def _poll_loop(self) -> None:
        while not self._closed:
            if not self._suspended_until_login:
                try:
                    await self.refresh(force=False)
                except asyncio.CancelledError:
                    raise
                except Exception as exc:  # noqa: BLE001
                    log.warning("harness.agy.quota_poll_iteration_failed", error=str(exc))
            delay = (
                self._poll_interval_seconds
                if self._failure_streak == 0
                else compute_backoff_seconds(self._failure_streak)
            )
            self._wake_event.clear()
            with contextlib.suppress(TimeoutError):
                await asyncio.wait_for(self._wake_event.wait(), timeout=delay)

    async def aclose(self) -> None:
        """优雅停止后台轮询协程。"""
        if self._closed:
            return
        self._closed = True
        self._wake_event.set()
        if self._bg_task is not None and not self._bg_task.done():
            self._bg_task.cancel()
            with contextlib.suppress(asyncio.CancelledError):
                await self._bg_task
        self._bg_task = None


__all__ = [
    "BASE_BACKOFF_SECONDS",
    "DEFAULT_POLL_INTERVAL_SECONDS",
    "MIN_FORCE_REFRESH_SECONDS",
    "MIN_REFETCH_DEBOUNCE_SECONDS",
    "STALE_AFTER_SECONDS",
    "USAGE_COMMAND_TIMEOUT_SECONDS",
    "USAGE_MAX_STDOUT_BYTES",
    "AgyQuotaBucket",
    "AgyQuotaPoller",
    "AgyQuotaSnapshot",
    "AgyQuotaStatus",
    "AgyQuotaWindow",
    "BillingGuardTrippedError",
    "classify_usage_error",
    "compute_backoff_seconds",
    "parse_agy_usage_json",
]
