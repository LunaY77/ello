# pyright: strict
"""W3C Trace Context (`traceparent` / `tracestate`) 解析、校验、异步上下文与子进程环境透传。

本模块完全基于 Python 标准库实现，不导入 opentelemetry.sdk，可在 tracing exporter 为 none 时
独立用于 HTTP/ASGI 请求边界、RunScheduler/Workflow/Fork 协程上下文与 SubprocessHarness 环境变量透传。
"""

from __future__ import annotations

import re
import secrets
import sys
from collections.abc import Awaitable, Callable, Generator, Mapping, MutableMapping, Sequence
from contextlib import contextmanager
from contextvars import ContextVar, Token
from dataclasses import dataclass
from typing import Protocol, cast

from loguru import logger

W3C_VERSION = "00"
FLAG_SAMPLED = 0x01
TRACEPARENT_HEADER = "traceparent"
TRACESTATE_HEADER = "tracestate"
X_TRACE_ID_HEADER = "x-trace-id"
TRACEPARENT_ENV = "TRACEPARENT"
TRACESTATE_ENV = "TRACESTATE"

_MAX_TRACESTATE_MEMBERS = 32
_MAX_TRACESTATE_KEY_LEN = 256
_MAX_TRACESTATE_TENANT_LEN = 241
_MAX_TRACESTATE_SYSTEM_LEN = 14
_MAX_TRACESTATE_VALUE_LEN = 256

_HEX_32_RE = re.compile(r"^[0-9a-f]{32}$")
_HEX_16_RE = re.compile(r"^[0-9a-f]{16}$")
_HEX_2_RE = re.compile(r"^[0-9a-f]{2}$")
_ZERO_TRACE_ID = "0" * 32
_ZERO_SPAN_ID = "0" * 16

_SIMPLE_KEY_RE = re.compile(r"^[a-z][a-z0-9_\-*/]{0,255}$")
_TENANT_KEY_RE = re.compile(r"^[a-z0-9][a-z0-9_\-*/]{0,240}@[a-z][a-z0-9_\-*/]{0,13}$")
_TRACESTATE_VALUE_RE = re.compile(r"^[\x20-\x2b\x2d-\x3c\x3e-\x7e]{0,255}[\x21-\x2b\x2d-\x3c\x3e-\x7e]$")

type ASGIScope = MutableMapping[str, object]
type ASGIMessage = MutableMapping[str, object]
type ASGIReceive = Callable[[], Awaitable[ASGIMessage]]
type ASGISend = Callable[[ASGIMessage], Awaitable[None]]


class ASGIApp(Protocol):
    """标准 ASGI 3.0 应用协议。"""

    async def __call__(self, scope: ASGIScope, receive: ASGIReceive, send: ASGISend) -> None:
        """处理单个 ASGI 连接或请求。"""
        ...


def is_valid_trace_id(value: str) -> bool:
    """校验是否为合法 W3C 32 位小写十六进制且非全零的 `trace_id`。"""
    return bool(_HEX_32_RE.match(value)) and value != _ZERO_TRACE_ID


def is_valid_span_id(value: str) -> bool:
    """校验是否为合法 W3C 16 位小写十六进制且非全零的 `span_id`。"""
    return bool(_HEX_16_RE.match(value)) and value != _ZERO_SPAN_ID


def new_trace_id() -> str:
    """生成随机且非全零的 32 位小写十六进制 W3C `trace_id`。"""
    while True:
        candidate = secrets.token_hex(16)
        if candidate != _ZERO_TRACE_ID:
            return candidate


def new_span_id() -> str:
    """生成随机且非全零的 16 位小写十六进制 W3C `span_id`。"""
    while True:
        candidate = secrets.token_hex(8)
        if candidate != _ZERO_SPAN_ID:
            return candidate


def format_traceparent(trace_id: str, span_id: str, *, trace_flags: int = FLAG_SAMPLED) -> str:
    """按 W3C 规范格式化 `00-<trace_id>-<span_id>-<flags>`；参数非法时抛 ValueError。"""
    if not is_valid_trace_id(trace_id):
        raise ValueError(f"Invalid W3C trace_id: {trace_id!r}")
    if not is_valid_span_id(span_id):
        raise ValueError(f"Invalid W3C span_id: {span_id!r}")
    if isinstance(trace_flags, bool) or not (0 <= trace_flags <= 0xFF):
        raise ValueError(f"Invalid W3C trace_flags: {trace_flags!r}")
    return f"{W3C_VERSION}-{trace_id}-{span_id}-{trace_flags:02x}"


def _is_valid_tracestate_key(key: str) -> bool:
    if not key or len(key) > _MAX_TRACESTATE_KEY_LEN:
        return False
    if "@" in key:
        tenant, _, system = key.partition("@")
        if len(tenant) > _MAX_TRACESTATE_TENANT_LEN or len(system) > _MAX_TRACESTATE_SYSTEM_LEN:
            return False
        return bool(_TENANT_KEY_RE.match(key))
    return bool(_SIMPLE_KEY_RE.match(key))


def _is_valid_tracestate_value(value: str) -> bool:
    if not value or len(value) > _MAX_TRACESTATE_VALUE_LEN:
        return False
    return bool(_TRACESTATE_VALUE_RE.match(value))


def validate_tracestate(header: str) -> bool:
    """严格校验 W3C `tracestate` 字符串（键/值语法、无重复键、成员数 <= 32）。"""
    stripped = header.strip()
    if not stripped:
        return False
    seen: set[str] = set()
    count = 0
    for raw_member in stripped.split(","):
        member = raw_member.strip()
        if not member:
            return False
        if "=" not in member:
            return False
        key, value = member.split("=", 1)
        if not _is_valid_tracestate_key(key) or not _is_valid_tracestate_value(value):
            return False
        if key in seen:
            return False
        seen.add(key)
        count += 1
        if count > _MAX_TRACESTATE_MEMBERS:
            return False
    return count > 0


def parse_tracestate(header: str | None) -> tuple[tuple[str, str], ...]:
    """解析 W3C `tracestate` 为有序 `(key, value)` 元组；按规范忽略空成员与非法项并去重。"""
    if not header:
        return ()
    entries: list[tuple[str, str]] = []
    seen: set[str] = set()
    for raw_member in header.split(","):
        member = raw_member.strip()
        if not member or "=" not in member:
            continue
        key, value = member.split("=", 1)
        if key in seen or not _is_valid_tracestate_key(key) or not _is_valid_tracestate_value(value):
            continue
        seen.add(key)
        entries.append((key, value))
        if len(entries) >= _MAX_TRACESTATE_MEMBERS:
            break
    return tuple(entries)


def format_tracestate(entries: Sequence[tuple[str, str]]) -> str | None:
    """将有序 `(key, value)` 序列格式化为标准 W3C `tracestate`；过滤非法与重复键。"""
    if not entries:
        return None
    parts: list[str] = []
    seen: set[str] = set()
    for key, value in entries:
        if key in seen or not _is_valid_tracestate_key(key) or not _is_valid_tracestate_value(value):
            continue
        seen.add(key)
        parts.append(f"{key}={value}")
        if len(parts) >= _MAX_TRACESTATE_MEMBERS:
            break
    return ",".join(parts) if parts else None


def normalize_tracestate(header: str | None) -> str | None:
    """清洗并规范化 W3C `tracestate` 头，无可保留成员时返回 None。"""
    return format_tracestate(parse_tracestate(header))


@dataclass(frozen=True, slots=True)
class W3CTraceContext:
    """不可变 W3C Trace Context 值对象，承载 `traceparent`、`tracestate` 与父子 Span 关联。"""

    trace_id: str
    span_id: str
    trace_flags: int = FLAG_SAMPLED
    tracestate: str | None = None
    parent_span_id: str | None = None
    version: str = W3C_VERSION

    def __post_init__(self) -> None:
        if self.version != W3C_VERSION:
            raise ValueError(f"Unsupported W3C traceparent version: {self.version!r}")
        if not is_valid_trace_id(self.trace_id):
            raise ValueError(f"Invalid W3C trace_id: {self.trace_id!r}")
        if not is_valid_span_id(self.span_id):
            raise ValueError(f"Invalid W3C span_id: {self.span_id!r}")
        if self.parent_span_id is not None and not is_valid_span_id(self.parent_span_id):
            raise ValueError(f"Invalid parent_span_id: {self.parent_span_id!r}")
        if isinstance(self.trace_flags, bool) or not (0 <= self.trace_flags <= 0xFF):
            raise ValueError(f"Invalid trace_flags: {self.trace_flags!r}")

    @property
    def sampled(self) -> bool:
        """当前上下文是否设置了 W3C sampled 标志位（bit 0）。"""
        return bool(self.trace_flags & FLAG_SAMPLED)

    @property
    def traceparent(self) -> str:
        """格式化后的标准 `traceparent` 头值。"""
        return f"{self.version}-{self.trace_id}-{self.span_id}-{self.trace_flags:02x}"

    def to_identity_tuple(self) -> tuple[str, str, str]:
        """返回 `(trace_id, span_id, traceparent)` 三元组，供持久化与 Langfuse/OTLP 关联。"""
        return (self.trace_id, self.span_id, self.traceparent)

    def child(
        self,
        *,
        span_id: str | None = None,
        sampled: bool | None = None,
        tracestate: str | None = None,
    ) -> W3CTraceContext:
        """派生同 `trace_id` 的子上下文，将当前 `span_id` 记录为子上下文的 `parent_span_id`。"""
        next_flags = self.trace_flags
        if sampled is not None:
            next_flags = (next_flags | FLAG_SAMPLED) if sampled else (next_flags & ~FLAG_SAMPLED)
        next_state = normalize_tracestate(tracestate) if tracestate is not None else self.tracestate
        return W3CTraceContext(
            trace_id=self.trace_id,
            span_id=span_id if span_id is not None else new_span_id(),
            trace_flags=next_flags,
            tracestate=next_state,
            parent_span_id=self.span_id,
        )

    def to_headers(self) -> dict[str, str]:
        """生成可注入下游 HTTP 请求的 `traceparent` / `tracestate` 头字典。"""
        headers = {TRACEPARENT_HEADER: self.traceparent}
        if self.tracestate:
            headers[TRACESTATE_HEADER] = self.tracestate
        return headers

    def to_env(self) -> dict[str, str]:
        """生成可注入子进程环境的 `TRACEPARENT` / `TRACESTATE` 字典。"""
        env = {TRACEPARENT_ENV: self.traceparent}
        if self.tracestate:
            env[TRACESTATE_ENV] = self.tracestate
        return env


def parse_traceparent_strict(header: str, *, tracestate: str | None = None) -> W3CTraceContext:
    """严格解析 W3C `traceparent` 字符串；任何格式或数值不合规范均抛出 ValueError。"""
    cleaned = header.strip()
    parts = cleaned.split("-")
    if len(parts) != 4:
        raise ValueError(f"Malformed W3C traceparent (expected 4 segments): {header!r}")
    version, trace_id, span_id, flags_hex = parts
    if version != W3C_VERSION:
        raise ValueError(f"Unsupported W3C traceparent version: {version!r}")
    if not is_valid_trace_id(trace_id):
        raise ValueError(f"Invalid W3C trace_id in traceparent: {trace_id!r}")
    if not is_valid_span_id(span_id):
        raise ValueError(f"Invalid W3C span_id in traceparent: {span_id!r}")
    if not _HEX_2_RE.match(flags_hex):
        raise ValueError(f"Invalid W3C trace_flags in traceparent: {flags_hex!r}")
    return W3CTraceContext(
        trace_id=trace_id,
        span_id=span_id,
        trace_flags=int(flags_hex, 16),
        tracestate=normalize_tracestate(tracestate),
    )


def parse_traceparent(header: str | None, *, tracestate: str | None = None) -> W3CTraceContext | None:
    """安全解析 W3C `traceparent` 字符串；缺失或非法时记录 debug 日志并返回 None。"""
    if not header:
        return None
    try:
        return parse_traceparent_strict(header, tracestate=tracestate)
    except ValueError as exc:
        logger.debug("Ignored malformed W3C traceparent: {}", exc)
        return None


def new_trace_context(
    *,
    trace_id: str | None = None,
    span_id: str | None = None,
    sampled: bool = True,
    tracestate: str | None = None,
    parent_span_id: str | None = None,
) -> W3CTraceContext:
    """构造新的根或显式指定的 W3C Trace Context。"""
    resolved_trace_id = trace_id if trace_id is not None else new_trace_id()
    resolved_span_id = span_id if span_id is not None else new_span_id()
    return W3CTraceContext(
        trace_id=resolved_trace_id,
        span_id=resolved_span_id,
        trace_flags=FLAG_SAMPLED if sampled else 0x00,
        tracestate=normalize_tracestate(tracestate),
        parent_span_id=parent_span_id,
    )


_current_trace_context: ContextVar[W3CTraceContext | None] = ContextVar("ello_w3c_trace_context", default=None)


def get_current_trace_context() -> W3CTraceContext | None:
    """获取当前协程上下文中激活的 W3C Trace Context。"""
    return _current_trace_context.get()


def set_current_trace_context(ctx: W3CTraceContext | None) -> Token[W3CTraceContext | None]:
    """将指定 W3C Trace Context 绑定到当前协程上下文并返回还原 Token。"""
    return _current_trace_context.set(ctx)


def reset_current_trace_context(token: Token[W3CTraceContext | None]) -> None:
    """使用先前的 Token 还原当前协程的 W3C Trace Context。"""
    _current_trace_context.reset(token)


@contextmanager
def trace_context_scope(ctx: W3CTraceContext | None) -> Generator[W3CTraceContext | None]:
    """上下文管理器：在作用域内绑定指定 W3C Trace Context，退出时无条件还原。"""
    token = _current_trace_context.set(ctx)
    try:
        yield ctx
    finally:
        _current_trace_context.reset(token)


@contextmanager
def child_trace_scope(
    *,
    parent: W3CTraceContext | None = None,
    trace_id: str | None = None,
    span_id: str | None = None,
    sampled: bool | None = None,
    tracestate: str | None = None,
) -> Generator[W3CTraceContext]:
    """在当前或给定父上下文下派生子上下文并绑定到 `contextvars`（跨 `asyncio.create_task` 自动继承）。"""
    effective_parent = parent if parent is not None else _current_trace_context.get()
    if effective_parent is not None:
        child = effective_parent.child(span_id=span_id, sampled=sampled, tracestate=tracestate)
    else:
        child = new_trace_context(
            trace_id=trace_id,
            span_id=span_id,
            sampled=True if sampled is None else sampled,
            tracestate=tracestate,
        )
    token = _current_trace_context.set(child)
    try:
        yield child
    finally:
        _current_trace_context.reset(token)


def _decode_header_part(part: str | bytes) -> str:
    if isinstance(part, bytes):
        return part.decode("latin-1")
    return part


def extract_trace_context(
    headers: Mapping[str, str] | Sequence[tuple[str | bytes, str | bytes]],
) -> W3CTraceContext | None:
    """从 HTTP Header 映射或 ASGI 原始字节头列表中提取 W3C `traceparent` 与 `tracestate`。"""
    traceparent_val: str | None = None
    tracestate_parts: list[str] = []

    if isinstance(headers, Mapping):
        for raw_key, raw_val in headers.items():
            lowered = raw_key.lower()
            if lowered == TRACEPARENT_HEADER and traceparent_val is None:
                traceparent_val = raw_val
            elif lowered == TRACESTATE_HEADER and raw_val.strip():
                tracestate_parts.append(raw_val.strip())
    else:
        for raw_key, raw_val in headers:
            lowered = _decode_header_part(raw_key).lower()
            if lowered == TRACEPARENT_HEADER and traceparent_val is None:
                traceparent_val = _decode_header_part(raw_val)
            elif lowered == TRACESTATE_HEADER:
                decoded = _decode_header_part(raw_val).strip()
                if decoded:
                    tracestate_parts.append(decoded)

    if traceparent_val is None:
        return None
    joined_state = ",".join(tracestate_parts) if tracestate_parts else None
    return parse_traceparent(traceparent_val, tracestate=joined_state)


def inject_trace_headers(
    headers: MutableMapping[str, str],
    ctx: W3CTraceContext | None = None,
) -> MutableMapping[str, str]:
    """将指定或当前激活的 W3C Trace Context 注入到 HTTP 请求头映射中。"""
    active = ctx if ctx is not None else _current_trace_context.get()
    if active is None:
        return headers
    headers[TRACEPARENT_HEADER] = active.traceparent
    if active.tracestate:
        headers[TRACESTATE_HEADER] = active.tracestate
    return headers


def extract_trace_from_env(environ: Mapping[str, str]) -> W3CTraceContext | None:
    """从进程环境变量字典中读取 `TRACEPARENT` 与 `TRACESTATE`（兼容大小写键名）。"""
    traceparent = environ.get(TRACEPARENT_ENV) or environ.get(TRACEPARENT_HEADER)
    if not traceparent:
        return None
    tracestate = environ.get(TRACESTATE_ENV) or environ.get(TRACESTATE_HEADER)
    return parse_traceparent(traceparent, tracestate=tracestate)


def inject_trace_env(
    env: Mapping[str, str] | None = None,
    ctx: W3CTraceContext | None = None,
) -> dict[str, str]:
    """复制环境变量字典并注入 `TRACEPARENT` / `TRACESTATE`，供 `SubprocessHarness` 透传给子进程。"""
    merged = dict(env) if env is not None else {}
    active = ctx if ctx is not None else _current_trace_context.get()
    if active is None:
        return merged
    merged[TRACEPARENT_ENV] = active.traceparent
    if active.tracestate:
        merged[TRACESTATE_ENV] = active.tracestate
    else:
        merged.pop(TRACESTATE_ENV, None)
    return merged


def _otel_active_identity() -> tuple[str, str, str] | None:
    """仅当 opentelemetry.trace 已被加载时尝试读取当前活跃 Span 的 W3C 标识。"""
    trace_mod = sys.modules.get("opentelemetry.trace")
    if trace_mod is None:
        return None
    get_current_span = getattr(trace_mod, "get_current_span", None)
    if not callable(get_current_span):
        return None
    span = get_current_span()
    get_ctx = getattr(span, "get_span_context", None)
    if not callable(get_ctx):
        return None
    span_ctx = get_ctx()
    if not getattr(span_ctx, "is_valid", False):
        return None
    trace_id = format(int(getattr(span_ctx, "trace_id", 0)), "032x")
    span_id = format(int(getattr(span_ctx, "span_id", 0)), "016x")
    flags = int(getattr(span_ctx, "trace_flags", FLAG_SAMPLED))
    return (trace_id, span_id, format_traceparent(trace_id, span_id, trace_flags=flags))


def trace_identity(ctx: W3CTraceContext | None = None) -> tuple[str, str, str] | None:
    """返回 `(trace_id, span_id, traceparent)` 三元组；无激活上下文时返回 None。"""
    active = ctx if ctx is not None else _current_trace_context.get()
    if active is not None:
        return active.to_identity_tuple()
    return _otel_active_identity()


def ensure_trace_identity(
    ctx: W3CTraceContext | None = None,
    *,
    run_id: str | None = None,
) -> tuple[str, str, str]:
    """确保返回合法的 `(trace_id, span_id, traceparent)`，供写入 `runs.trace_id`/`parent_span_id` 与 Langfuse 关联。"""
    existing = trace_identity(ctx)
    if existing is not None:
        return existing
    valid_tid = run_id if (run_id is not None and is_valid_trace_id(run_id)) else None
    created = new_trace_context(trace_id=valid_tid)
    return created.to_identity_tuple()


class TraceContextMiddleware:
    """ASGI 3.0 中间件：自动提取入站 W3C `traceparent`/`tracestate`、绑定协程上下文并回写响应头。"""

    def __init__(
        self,
        app: ASGIApp,
        *,
        create_if_missing: bool = True,
        expose_response_headers: bool = True,
    ) -> None:
        self._app = app
        self._create_if_missing = create_if_missing
        self._expose_response_headers = expose_response_headers

    async def __call__(self, scope: ASGIScope, receive: ASGIReceive, send: ASGISend) -> None:
        """为 HTTP/WebSocket 请求建立 W3C Trace Context 作用域并在结束时自动恢复。"""
        scope_type = scope.get("type")
        if scope_type not in ("http", "websocket"):
            await self._app(scope, receive, send)
            return

        raw_headers = scope.get("headers")
        header_pairs = cast(Sequence[tuple[bytes, bytes]], raw_headers) if isinstance(raw_headers, Sequence) else ()
        incoming = extract_trace_context(header_pairs)
        active = self._resolve_request_context(incoming)
        if active is None:
            await self._app(scope, receive, send)
            return

        send_fn = self._wrap_send(send, active) if (scope_type == "http" and self._expose_response_headers) else send
        token = _current_trace_context.set(active)
        try:
            await self._app(scope, receive, send_fn)
        finally:
            _current_trace_context.reset(token)

    def _resolve_request_context(self, incoming: W3CTraceContext | None) -> W3CTraceContext | None:
        if incoming is not None:
            return incoming.child()
        if self._create_if_missing:
            return new_trace_context()
        return None

    def _wrap_send(self, send: ASGISend, ctx: W3CTraceContext) -> ASGISend:
        async def send_with_trace(message: ASGIMessage) -> None:
            if message.get("type") == "http.response.start":
                raw = message.get("headers")
                headers: list[tuple[bytes, bytes]] = (
                    list(cast(Sequence[tuple[bytes, bytes]], raw)) if isinstance(raw, Sequence) else []
                )
                existing_keys = {key.lower() for key, _ in headers}
                if b"x-trace-id" not in existing_keys:
                    headers.append((b"x-trace-id", ctx.trace_id.encode("ascii")))
                if b"traceparent" not in existing_keys:
                    headers.append((b"traceparent", ctx.traceparent.encode("ascii")))
                if ctx.tracestate and b"tracestate" not in existing_keys:
                    headers.append((b"tracestate", ctx.tracestate.encode("ascii")))
                message["headers"] = headers
            await send(message)

        return send_with_trace


__all__ = [
    "FLAG_SAMPLED",
    "TRACEPARENT_ENV",
    "TRACEPARENT_HEADER",
    "TRACESTATE_ENV",
    "TRACESTATE_HEADER",
    "W3C_VERSION",
    "X_TRACE_ID_HEADER",
    "ASGIApp",
    "ASGIMessage",
    "ASGIReceive",
    "ASGIScope",
    "ASGISend",
    "TraceContextMiddleware",
    "W3CTraceContext",
    "child_trace_scope",
    "ensure_trace_identity",
    "extract_trace_context",
    "extract_trace_from_env",
    "format_traceparent",
    "format_tracestate",
    "get_current_trace_context",
    "inject_trace_env",
    "inject_trace_headers",
    "is_valid_span_id",
    "is_valid_trace_id",
    "new_span_id",
    "new_trace_context",
    "new_trace_id",
    "normalize_tracestate",
    "parse_traceparent",
    "parse_traceparent_strict",
    "parse_tracestate",
    "reset_current_trace_context",
    "set_current_trace_context",
    "trace_context_scope",
    "trace_identity",
    "validate_tracestate",
]
