# pyright: strict
"""Harness 并发门禁、凭据过滤、事件脱敏、W3C Trace 解析与 RealtimeHub 事件槽。"""

from __future__ import annotations

import asyncio
import os
import sys
import time
from collections import deque
from collections.abc import AsyncGenerator, Mapping, Sequence
from contextlib import asynccontextmanager
from dataclasses import dataclass
from pathlib import Path

from ello.core.logging import log
from ello.services.realtime import (
    HarnessId,
    InMemorySecretRegistry,
    RealtimeHub,
    SecretRedactor,
    SessionStreamEvent,
    redact_tool_output,
)
from ello.tracing.context import (
    W3CTraceContext,
    get_current_trace_context,
    is_valid_span_id,
    is_valid_trace_id,
    parse_traceparent,
)

from .models import (
    DEFAULT_DENIED_ENV_NAMES,
    DEFAULT_HARNESS_CONCURRENCY,
    DEFAULT_HARNESS_STAGGER_SECONDS,
    TRACE_ENV_NAMES,
    HarnessEvent,
)
from .protocols import HarnessRunRequest

_DENIED_ENV_SUFFIXES: tuple[str, ...] = (
    "_APP_SECRET",
    "_ENCRYPT_KEY",
    "_VERIFICATION_TOKEN",
    "_TENANT_ACCESS_TOKEN",
)

_NEVER_OVERRIDE_ENV_NAMES: frozenset[str] = frozenset(
    {
        "ELLO_API_TOKEN",
        "ELLO_AUTH_TOKEN",
        "ELLO_SERVER_TOKEN",
        "ELLO_TOKEN",
        "ELLO_BRIDGE_TOKEN",
        "ELLO_SECRET",
        "ELLO_SECRET_KEY",
        "ELLO_ENCRYPTION_KEY",
        "ELLO_MASTER_KEY",
        "ELLO_KEYRING_SECRET",
        "ELLO_STREAM_TICKET_SECRET",
        "LANGFUSE_PUBLIC_KEY",
        "LANGFUSE_SECRET_KEY",
    }
)


def _is_denied_env_name(upper_key: str, denied_upper: set[str]) -> bool:
    if upper_key in denied_upper:
        return True
    if upper_key.endswith(_DENIED_ENV_SUFFIXES):
        return True
    return upper_key.startswith("ELLO_") and upper_key.endswith("_APP_ID")


class RealtimeHubEventSink:
    """将 HarnessEvent 直接桥接至 RealtimeHub 通道二（SessionEventBus）的适配器。

    生产环境默认 `max_retained=0` 不在本地保留历史帧，避免长会话内存无界增长；
    测试或诊断场景可显式传入有界 `max_retained > 0` 以保留最近 N 条事件快照。
    """

    def __init__(self, hub: RealtimeHub, *, max_retained: int = 0) -> None:
        if max_retained < 0:
            raise ValueError("max_retained must be >= 0")
        self._hub = hub
        self._max_retained = max_retained
        self._published: deque[SessionStreamEvent] | None = deque(maxlen=max_retained) if max_retained > 0 else None

    @property
    def published(self) -> tuple[SessionStreamEvent, ...]:
        """按 `max_retained` 有界保留的最近已发布事件快照；默认 `max_retained=0` 时为空元组。"""
        if self._published is None:
            return ()
        return tuple(self._published)

    def emit(self, event: HarnessEvent) -> None:
        """将规范化 HarnessEvent 发布到通道二单会话 SSE 总线。"""
        if self._hub.is_closed:
            return
        published = self._hub.publish_session(
            event.session_id,
            event.event,
            harness=event.harness,
            run_id=event.run_id,
            payload=event.payload,
            at=event.at,
        )
        if self._published is not None:
            self._published.append(published)


class HarnessConcurrencyGate:
    """按 Harness 维度的并发上限信号量与启动错峰锁。"""

    def __init__(
        self,
        harness_id: HarnessId,
        *,
        max_concurrency: int | None = None,
        stagger_seconds: float | None = None,
    ) -> None:
        limit = DEFAULT_HARNESS_CONCURRENCY[harness_id] if max_concurrency is None else max_concurrency
        stagger = DEFAULT_HARNESS_STAGGER_SECONDS[harness_id] if stagger_seconds is None else stagger_seconds
        if limit < 1:
            raise ValueError("max_concurrency must be >= 1")
        if stagger < 0:
            raise ValueError("stagger_seconds must be >= 0")
        self._harness_id: HarnessId = harness_id
        self._max_concurrency = limit
        self._stagger_seconds = stagger
        self._semaphore = asyncio.Semaphore(limit)
        self._launch_lock = asyncio.Lock()
        self._last_launch_mono: float = 0.0
        self._active_count = 0

    @property
    def harness_id(self) -> HarnessId:
        """门禁绑定的 Harness 标识。"""
        return self._harness_id

    @property
    def max_concurrency(self) -> int:
        """允许同时运行的最大并发数。"""
        return self._max_concurrency

    @property
    def stagger_seconds(self) -> float:
        """连续两次进程启动之间的最小错峰间隔（秒）。"""
        return self._stagger_seconds

    @property
    def active_count(self) -> int:
        """当前占用的并发槽数量。"""
        return self._active_count

    async def _wait_stagger(self) -> None:
        if self._stagger_seconds <= 0:
            return
        async with self._launch_lock:
            now = time.monotonic()
            elapsed = now - self._last_launch_mono
            if self._last_launch_mono > 0 and elapsed < self._stagger_seconds:
                await asyncio.sleep(self._stagger_seconds - elapsed)
            self._last_launch_mono = time.monotonic()

    @asynccontextmanager
    async def acquire(self) -> AsyncGenerator[None]:
        """获取该 Harness 的并发槽并执行启动错峰节流，退出时自动释放。"""
        await self._semaphore.acquire()
        try:
            await self._wait_stagger()
            self._active_count += 1
            try:
                yield
            finally:
                self._active_count -= 1
        finally:
            self._semaphore.release()


def resolve_w3c_trace_context(
    request: HarnessRunRequest,
    *,
    active_override: W3CTraceContext | None = None,
) -> W3CTraceContext | None:
    """按优先级解析当前 Run 的 W3C Trace Context：显式覆盖 -> `run_span` -> `request.trace_context` -> 协程上下文。"""
    if active_override is not None:
        return active_override
    if request.run_span is not None and request.run_span.trace_context is not None:
        return request.run_span.trace_context
    tc = request.trace_context
    if tc is not None:
        if tc.traceparent:
            parsed = parse_traceparent(tc.traceparent, tracestate=tc.tracestate)
            if parsed is not None:
                return parsed
        if tc.trace_id and tc.parent_span_id and is_valid_trace_id(tc.trace_id) and is_valid_span_id(tc.parent_span_id):
            return W3CTraceContext(
                trace_id=tc.trace_id,
                span_id=tc.parent_span_id,
                tracestate=tc.tracestate,
            )
    return get_current_trace_context()


def redact_harness_event(event: HarnessEvent, redactor: SecretRedactor) -> HarnessEvent:
    """对规范化 `HarnessEvent.payload` 执行统一凭据脱敏（覆盖单 Run 临时 `ELLO_RUN_TOKEN`）。"""
    if not event.payload:
        return event
    safe_payload = redact_tool_output(event.event.value, event.payload, redactor=redactor)
    return event.model_copy(update={"payload": safe_payload})


def prepend_ello_bin_to_path(raw_path: str | None) -> str:
    """将当前 Python 运行时 `bin` 目录前置到 `PATH` 首位，确保工具子 Shell 直接命中 `ello` CLI。"""
    py_bin = str(Path(sys.executable).resolve().parent)
    segments = [seg for seg in (raw_path or "").split(os.pathsep) if seg and seg != py_bin]
    return os.pathsep.join((py_bin, *segments))


def build_run_scoped_env(request: HarnessRunRequest) -> dict[str, str]:
    """构造单次 Run 的最小作用域环境变量集合（仅包含本地桥接与当前 Run 标识，不含宿主主密钥）。"""
    env: dict[str, str] = {
        "ELLO_RUN_ID": request.run_id,
        "ELLO_SESSION_ID": request.session_id,
        "ELLO_BOT_ID": request.bot_id,
    }
    if request.bridge_url:
        env["ELLO_BRIDGE_URL"] = request.bridge_url
    if request.run_token:
        env["ELLO_RUN_TOKEN"] = request.run_token
    if request.dispatch_id:
        env["ELLO_DISPATCH_ID"] = request.dispatch_id
    if request.chat_scratch_dir is not None:
        env["ELLO_CHAT_SCRATCH_DIR"] = str(request.chat_scratch_dir)
    return env


@dataclass
class CredentialFilter:
    """运行环境变量凭据清洗器：严格剥离宿主主 Token 及模型/连接器密钥，仅允许受控单 Run 覆盖项。"""

    denied_names: frozenset[str] = DEFAULT_DENIED_ENV_NAMES
    denied_values: frozenset[str] = frozenset()
    allow_names: frozenset[str] | None = None
    min_value_length: int = 6

    def _collect_blocked_values(
        self,
        source_env: Mapping[str, str],
        denied_upper: set[str],
    ) -> set[str]:
        blocked = {v for v in self.denied_values if len(v) >= self.min_value_length}
        for key, value in source_env.items():
            if _is_denied_env_name(key.upper(), denied_upper) and len(value) >= self.min_value_length:
                blocked.add(value)
        return blocked

    def sanitize(
        self,
        source_env: Mapping[str, str],
        *,
        extra_pass: Sequence[str] = (),
        explicit_overrides: Mapping[str, str] | None = None,
    ) -> dict[str, str]:
        """构造清洗后的环境变量映射；剥离继承密钥后仅叠加受控显式覆盖项（严禁注入主密钥）。"""
        denied_upper = {name.upper() for name in self.denied_names}
        blocked_values = self._collect_blocked_values(source_env, denied_upper)

        if self.allow_names is not None:
            allowed_keys = set(self.allow_names) | set(extra_pass) | TRACE_ENV_NAMES
            candidates = {k: v for k, v in source_env.items() if k in allowed_keys}
        else:
            candidates = dict(source_env)

        sanitized: dict[str, str] = {}
        for key, value in candidates.items():
            if _is_denied_env_name(key.upper(), denied_upper):
                continue
            if value in blocked_values:
                log.warning("harness.env.secret_value_stripped", env_key=key)
                continue
            sanitized[key] = value

        if explicit_overrides:
            self._apply_overrides(sanitized, explicit_overrides, blocked_values)
        return sanitized

    def _apply_overrides(
        self,
        sanitized: dict[str, str],
        overrides: Mapping[str, str],
        blocked_values: set[str],
    ) -> None:
        for key, value in overrides.items():
            upper = key.upper()
            if upper in _NEVER_OVERRIDE_ENV_NAMES:
                log.warning("harness.env.protected_override_rejected", env_key=key)
                continue
            if value in blocked_values:
                log.warning("harness.env.secret_override_rejected", env_key=key)
                continue
            sanitized[key] = value

    def build_redactor(
        self,
        base_redactor: SecretRedactor | None = None,
        *,
        extra_secrets: Sequence[str] = (),
    ) -> SecretRedactor:
        """结合静态脱敏器、动态已知凭据值与单次 Run 临时 Token 构造输出脱敏器。"""
        extras = [v for v in extra_secrets if len(v) >= self.min_value_length]
        if not self.denied_values and not extras and base_redactor is not None:
            return base_redactor
        existing: list[str] = []
        if base_redactor is not None and base_redactor.registry is not None:
            existing.extend(base_redactor.registry.get_secrets())
        existing.extend(v for v in self.denied_values if len(v) >= self.min_value_length)
        existing.extend(extras)
        return SecretRedactor(registry=InMemorySecretRegistry(existing))


__all__ = [
    "CredentialFilter",
    "HarnessConcurrencyGate",
    "RealtimeHubEventSink",
    "build_run_scoped_env",
    "prepend_ello_bin_to_path",
    "redact_harness_event",
    "resolve_w3c_trace_context",
]
