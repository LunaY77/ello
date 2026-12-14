# pyright: strict
"""统一 `ello` Agent CLI 原语：`ello memory`、`ello ask`、`ello browser`。

所有命令均遵循防模型拼错设计：
- 参数统一走 Pydantic 严格校验（`extra="forbid"`）；
- 默认输出机器可读 JSON（支持 `--json/--no-json`）；
- 任何参数错误、凭据缺失或桥接服务端错误均以结构化 JSON 输出
  `{ok: false, error_code, message, usage_hint}` 并返回非零退出码；
- 仅支持本机回环 HTTP（`127.0.0.1`/`::1`/`localhost`）与 Unix Domain Socket（`unix:///...`）。
"""

from __future__ import annotations

import ipaddress
import json
import os
from collections.abc import Generator, Mapping
from contextlib import contextmanager
from contextvars import ContextVar
from pathlib import Path
from typing import Annotated, Any, NoReturn, cast
from urllib.parse import urlparse

import httpx
import typer
import typer.core
from pydantic import BaseModel, ConfigDict, JsonValue, ValidationError

from ello.api.internal import INTERNAL_API_PREFIX
from ello.api.internal.models import (
    InternalAskRequest,
    InternalBrowserActionRequest,
    InternalBrowserBatchRequest,
    InternalBrowserCloseRequest,
    InternalBrowserDevToolsConfigRequest,
    InternalBrowserHandoffResumeRequest,
    InternalBrowserOpenRequest,
    InternalBrowserSnapshotRequest,
    InternalBrowserTabsRequest,
    InternalMemoryReadRequest,
    InternalMemorySearchRequest,
    InternalMemoryWriteRequest,
)
from ello.core.logging import log
from ello.services.harness.run_auth import (
    ELLO_AGY_SESSIONS_DIR_ENV,
    ELLO_RUN_AUTH_FILE_ENV,
    RunAuthFileError,
    RunAuthPayload,
    is_safe_auth_file_id,
    read_verified_run_auth_file,
)
from ello.tracing.context import (
    W3CTraceContext,
    extract_trace_from_env,
    get_current_trace_context,
    inject_trace_headers,
    parse_traceparent,
)

DEFAULT_BRIDGE_TIMEOUT_SECONDS = 30.0
DEFAULT_ASK_WAIT_HTTP_BUFFER_SECONDS = 15.0

USAGE_HINTS: Mapping[str, str] = {
    "memory": "ello memory search --query '<keywords>' [--scope bot|project|personal] --json",
    "memory search": "ello memory search --query '<keywords>' [--scope bot|project|personal] [--limit 10] --json",
    "memory read": "ello memory read --topic '<topic>' [--scope bot|project|personal] --json",
    "memory write": (
        "ello memory write --topic '<topic>' --content '<markdown>' "
        "[--expected-revision '<rev>'] [--scope bot|project|personal] --json"
    ),
    "ask": (
        "ello ask --question '<question>' [--option '<A>' --option '<B>'] "
        "[--recommended '<A>'] [--wait] [--timeout 300] --json"
    ),
    "browser": "ello browser tabs|open|snapshot|action|batch|close|handoff-resume|devtools-config --json",
    "browser tabs": "ello browser tabs [--session-id '<sid>'] --json",
    "browser open": "ello browser open --profile-id '<pid>' --url 'https://...' [--title '<title>'] --json",
    "browser snapshot": "ello browser snapshot --tab-id 'btab_...' [--delta/--no-delta] [--selector '<css>'] --json",
    "browser action": (
        "ello browser action --tab-id 'btab_...' --action click|fill|goto|... "
        "[--ref '@e1'] [--selector '<css>'] [--value '<text>'] [--url 'https://...'] --json"
    ),
    "browser batch": (
        "ello browser batch --tab-id 'btab_...' "
        '--steps-json \'[{"action":"click","ref":"@e1"}]\' [--bail/--no-bail] --json'
    ),
    "browser close": "ello browser close --tab-id 'btab_...' [--force] --json",
    "browser handoff-resume": (
        "ello browser handoff-resume --tab-id 'btab_...' [--action completed|cancel] [--note '<note>'] --json"
    ),
    "browser devtools-config": (
        "ello browser devtools-config --tab-id 'btab_...' [--server-name 'chrome-devtools'] --json"
    ),
}

_TRANSPORT_OVERRIDE: ContextVar[httpx.BaseTransport | None] = ContextVar("ello_bridge_transport_override", default=None)


@contextmanager
def bridge_transport_override(transport: httpx.BaseTransport) -> Generator[None]:
    """在离线单测中临时注入自定义 `httpx.BaseTransport`，退出时自动恢复。"""
    token = _TRANSPORT_OVERRIDE.set(transport)
    try:
        yield
    finally:
        _TRANSPORT_OVERRIDE.reset(token)


class AgentCliError(Exception):
    """Agent CLI 结构化可恢复错误，统一渲染为 JSON 并以非零码退出。"""

    def __init__(
        self,
        *,
        error_code: str,
        message: str,
        usage_hint: str,
        exit_code: int = 1,
        details: Mapping[str, JsonValue] | None = None,
    ) -> None:
        super().__init__(message)
        self.error_code = error_code
        self.message = message
        self.usage_hint = usage_hint
        self.exit_code = exit_code
        self.details: dict[str, JsonValue] = dict(details) if details is not None else {}


class CliErrorPayload(BaseModel):
    """CLI 面向 Agent 模型输出的结构化错误 JSON。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: bool = False
    error_code: str
    message: str
    usage_hint: str
    details: dict[str, JsonValue] | None = None


def emit_cli_error(
    *,
    error_code: str,
    message: str,
    usage_hint: str,
    exit_code: int = 1,
    details: Mapping[str, JsonValue] | None = None,
) -> NoReturn:
    """以单行结构化 JSON 输出错误与 1 行 `usage_hint`，随后以非零退出码结束。"""
    payload = CliErrorPayload(
        ok=False,
        error_code=error_code,
        message=message,
        usage_hint=usage_hint,
        details=dict(details) if details else None,
    )
    typer.echo(json.dumps(payload.model_dump(mode="json", exclude_none=True), ensure_ascii=False))
    raise typer.Exit(code=exit_code)


def _format_validation_error(exc: ValidationError) -> str:
    parts: list[str] = []
    for err in exc.errors():
        loc = ".".join(str(seg) for seg in err.get("loc", ()))
        msg = str(err.get("msg", "invalid value"))
        parts.append(f"{loc}: {msg}" if loc else msg)
    return "; ".join(parts) if parts else str(exc)


def _usage_hint_for_path(command_path: str) -> str:
    normalized = command_path.strip().lower()
    if normalized in USAGE_HINTS:
        return USAGE_HINTS[normalized]
    parts = normalized.split()
    if len(parts) >= 2 and " ".join(parts[-2:]) in USAGE_HINTS:
        return USAGE_HINTS[" ".join(parts[-2:])]
    if parts and parts[-1] in USAGE_HINTS:
        return USAGE_HINTS[parts[-1]]
    return "ello memory|ask|browser --help"


def _resolve_hint_from_ctx(ctx: Any, fallback_name: str) -> str:
    names: list[str] = []
    cursor: Any = ctx
    while cursor is not None:
        info = getattr(cursor, "info_name", None)
        if isinstance(info, str) and info and info != "ello":
            names.append(info)
        cursor = getattr(cursor, "parent", None)
    names.reverse()
    if fallback_name and (not names or names[-1] != fallback_name):
        names.append(fallback_name)
    return _usage_hint_for_path(" ".join(names))


def _format_typer_error(exc: typer.TyperException) -> str:
    formatter = getattr(exc, "format_message", None)
    if callable(formatter):
        msg = formatter()
        if isinstance(msg, str) and msg:
            return msg
    return str(exc) or "Invalid command arguments."


class _AgentCommand(typer.core.TyperCommand):
    """拦截 Typer/Click 参数拼错与缺参，输出统一 JSON 错误与 1 行纠正提示。"""

    def make_context(
        self,
        info_name: str | None,
        args: list[str],
        parent: Any = None,
        **extra: Any,
    ) -> Any:
        try:
            return super().make_context(info_name, args, parent=parent, **extra)
        except typer.Exit:
            raise
        except typer.TyperException as exc:
            hint = _resolve_hint_from_ctx(parent, info_name or self.name or "")
            emit_cli_error(
                error_code="INVALID_ARGS",
                message=_format_typer_error(exc),
                usage_hint=hint,
                exit_code=2,
            )


class _AgentGroup(typer.core.TyperGroup):
    """拦截子命令组拼错子命令或未知选项，输出统一 JSON 错误与 1 行纠正提示。"""

    def make_context(
        self,
        info_name: str | None,
        args: list[str],
        parent: Any = None,
        **extra: Any,
    ) -> Any:
        try:
            return super().make_context(info_name, args, parent=parent, **extra)
        except typer.Exit:
            raise
        except typer.TyperException as exc:
            hint = _resolve_hint_from_ctx(parent, info_name or self.name or "")
            emit_cli_error(
                error_code="INVALID_ARGS",
                message=_format_typer_error(exc),
                usage_hint=hint,
                exit_code=2,
            )

    def resolve_command(
        self,
        ctx: Any,
        args: list[str],
    ) -> tuple[str | None, Any, list[str]]:
        try:
            return super().resolve_command(ctx, args)
        except typer.Exit:
            raise
        except typer.TyperException as exc:
            hint = _resolve_hint_from_ctx(ctx, self.name or "")
            emit_cli_error(
                error_code="INVALID_ARGS",
                message=_format_typer_error(exc),
                usage_hint=hint,
                exit_code=2,
            )


def parse_bridge_url(bridge_url: str, *, usage_hint: str) -> tuple[str, Path | None]:
    """校验并解析 `ELLO_BRIDGE_URL`：仅接受 `127.0.0.1`/`::1`/`localhost` 或 `unix:///...`。"""
    cleaned = bridge_url.strip()
    if not cleaned:
        raise AgentCliError(
            error_code="INVALID_BRIDGE_URL",
            message="ELLO_BRIDGE_URL is empty.",
            usage_hint=usage_hint,
        )
    if cleaned.startswith("unix://"):
        sock_str = cleaned.removeprefix("unix://")
        if not sock_str or "\x00" in sock_str:
            raise AgentCliError(
                error_code="INVALID_BRIDGE_URL",
                message=f"Invalid Unix socket bridge URL: {bridge_url!r}.",
                usage_hint=usage_hint,
            )
        return "http://ello-bridge.local", Path(sock_str)

    parsed = urlparse(cleaned)
    if parsed.scheme != "http" or not parsed.hostname:
        raise AgentCliError(
            error_code="INVALID_BRIDGE_URL",
            message=f"ELLO_BRIDGE_URL must use http://127.0.0.1:<port> or unix:///path, got {bridge_url!r}.",
            usage_hint=usage_hint,
        )
    host = parsed.hostname.lower()
    is_loopback = host == "localhost"
    if not is_loopback:
        try:
            is_loopback = ipaddress.ip_address(host).is_loopback
        except ValueError:
            is_loopback = False
    if not is_loopback:
        raise AgentCliError(
            error_code="INVALID_BRIDGE_URL",
            message=f"Refusing non-loopback ELLO_BRIDGE_URL host {host!r}.",
            usage_hint=usage_hint,
        )
    return cleaned.rstrip("/"), None


def _load_fallback_run_auth(source_env: Mapping[str, str]) -> tuple[RunAuthPayload | None, str | None]:
    """按 `ELLO_RUN_AUTH_FILE` 与 `ELLO_AGY_SESSIONS_DIR` 顺序解析 `0600` 凭据文件。"""
    auth_file_raw = source_env.get(ELLO_RUN_AUTH_FILE_ENV, "").strip()
    if auth_file_raw:
        try:
            return read_verified_run_auth_file(Path(auth_file_raw)), None
        except RunAuthFileError as exc:
            return None, str(exc)

    agy_dir_raw = source_env.get(ELLO_AGY_SESSIONS_DIR_ENV, "").strip()
    if not agy_dir_raw:
        return None, None
    agy_dir = Path(agy_dir_raw)
    seen_ids: set[str] = set()
    for id_env in ("ANTIGRAVITY_CONVERSATION_ID", "ANTIGRAVITY_ROOT_CONVERSATION_ID"):
        raw_id = source_env.get(id_env, "").strip()
        if not raw_id or raw_id in seen_ids:
            continue
        seen_ids.add(raw_id)
        if not is_safe_auth_file_id(raw_id):
            return None, f"Unsafe {id_env} value for session credential lookup."
        candidate = agy_dir / f"{raw_id}.json"
        if not os.path.lexists(candidate):
            continue
        try:
            return read_verified_run_auth_file(candidate), None
        except RunAuthFileError as exc:
            return None, str(exc)
    return None, None


class InternalBridgeClient:
    """面向本地 Internal Agent Bridge 的同步 HTTP / Unix Domain Socket 客户端。"""

    def __init__(
        self,
        *,
        bridge_url: str | None = None,
        run_token: str | None = None,
        env: Mapping[str, str] | None = None,
        transport: httpx.BaseTransport | None = None,
        timeout: float = DEFAULT_BRIDGE_TIMEOUT_SECONDS,
    ) -> None:
        source_env = os.environ if env is None else env
        self._bridge_url = bridge_url if bridge_url is not None else source_env.get("ELLO_BRIDGE_URL", "")
        self._run_token = run_token if run_token is not None else source_env.get("ELLO_RUN_TOKEN", "")
        self._run_id = source_env.get("ELLO_RUN_ID", "")
        self._session_id = source_env.get("ELLO_SESSION_ID", "")
        self._bot_id = source_env.get("ELLO_BOT_ID", "")
        self._dispatch_id = source_env.get("ELLO_DISPATCH_ID", "")
        self._auth_error: str | None = None

        auth_payload = self._hydrate_from_fallback_auth(
            source_env,
            allow_fallback=(bridge_url is None or run_token is None),
        )
        env_trace = extract_trace_from_env(source_env)
        if env_trace is None and auth_payload is not None and auth_payload.traceparent:
            env_trace = parse_traceparent(auth_payload.traceparent, tracestate=auth_payload.tracestate)
        self._trace_context: W3CTraceContext | None = env_trace or get_current_trace_context()
        self._transport = transport if transport is not None else _TRANSPORT_OVERRIDE.get()
        self._timeout = timeout

    def _hydrate_from_fallback_auth(
        self,
        source_env: Mapping[str, str],
        *,
        allow_fallback: bool,
    ) -> RunAuthPayload | None:
        if not allow_fallback or (self._bridge_url.strip() and self._run_token.strip()):
            return None
        auth_payload, self._auth_error = _load_fallback_run_auth(source_env)
        if auth_payload is None:
            return None
        self._bridge_url = self._bridge_url.strip() or auth_payload.bridge_url
        self._run_token = self._run_token.strip() or auth_payload.run_token
        self._run_id = self._run_id or auth_payload.run_id
        self._session_id = self._session_id or auth_payload.session_id
        self._bot_id = self._bot_id or auth_payload.bot_id
        self._dispatch_id = self._dispatch_id or (auth_payload.dispatch_id or "")
        return auth_payload

    @property
    def dispatch_id(self) -> str:
        """当前运行上下文绑定的 Swarm `dispatch_id`（无则为空字符串）。"""
        return self._dispatch_id

    @classmethod
    def from_env(cls) -> InternalBridgeClient:
        """从当前进程环境变量构造内部桥接客户端。"""
        return cls()

    def request(
        self,
        method: str,
        path: str,
        *,
        payload: Mapping[str, Any] | None = None,
        usage_hint: str = "",
        timeout: float | None = None,
    ) -> dict[str, Any]:
        """向 `/internal/v1/...` 发送认证 HTTP 请求（GET/POST/PATCH/DELETE）并返回结构化 JSON 响应。"""
        if not self._bridge_url.strip():
            msg = self._auth_error or "ELLO_BRIDGE_URL is not set in the current run environment."
            raise AgentCliError(
                error_code="MISSING_BRIDGE_CREDENTIALS",
                message=msg,
                usage_hint=usage_hint,
            )
        if not self._run_token.strip():
            msg = self._auth_error or "ELLO_RUN_TOKEN is not set in the current run environment."
            raise AgentCliError(
                error_code="MISSING_BRIDGE_CREDENTIALS",
                message=msg,
                usage_hint=usage_hint,
            )

        base_url, uds_path = parse_bridge_url(self._bridge_url, usage_hint=usage_hint)
        effective_transport: httpx.BaseTransport | None = self._transport
        if effective_transport is None and uds_path is not None:
            effective_transport = httpx.HTTPTransport(uds=str(uds_path))

        headers: dict[str, str] = {
            "Authorization": f"Bearer {self._run_token.strip()}",
            "Content-Type": "application/json",
            "Accept": "application/json",
        }
        if self._run_id:
            headers["X-Ello-Run-Id"] = self._run_id
        if self._session_id:
            headers["X-Ello-Session-Id"] = self._session_id
        if self._bot_id:
            headers["X-Ello-Bot-Id"] = self._bot_id
        inject_trace_headers(headers, self._trace_context)

        full_path = f"{INTERNAL_API_PREFIX}{path}" if not path.startswith(INTERNAL_API_PREFIX) else path
        effective_timeout = self._timeout if timeout is None else timeout
        try:
            with httpx.Client(
                base_url=base_url,
                transport=effective_transport,
                timeout=effective_timeout,
            ) as client:
                response = client.request(
                    method.upper(),
                    full_path,
                    json=dict(payload) if payload is not None else None,
                    headers=headers,
                )
        except httpx.TimeoutException as exc:
            log.warning(
                f"Internal bridge 请求超时 path={full_path}: {exc}",
                event_name="agent_cli_bridge_timeout",
                path=full_path,
                timeout_seconds=effective_timeout,
                error=str(exc),
            )
            raise AgentCliError(
                error_code="BRIDGE_TIMEOUT",
                message=f"Internal bridge request timed out after {effective_timeout:g}s.",
                usage_hint=usage_hint,
            ) from exc
        except httpx.HTTPError as exc:
            log.warning(
                f"Internal bridge 网络/套接字连接失败 path={full_path}: {exc}",
                event_name="agent_cli_bridge_connect_failed",
                path=full_path,
                error=str(exc),
            )
            raise AgentCliError(
                error_code="BRIDGE_UNAVAILABLE",
                message=f"Failed to connect to Ello internal bridge: {exc}",
                usage_hint=usage_hint,
            ) from exc

        return self._decode_response(response, usage_hint=usage_hint)

    def post_json(
        self,
        path: str,
        payload: Mapping[str, Any],
        *,
        usage_hint: str = "",
        timeout: float | None = None,
    ) -> dict[str, Any]:
        """向 `/internal/v1/...` 发送认证 POST JSON 请求。"""
        return self.request("POST", path, payload=payload, usage_hint=usage_hint, timeout=timeout)

    def post(
        self,
        path: str,
        payload: Mapping[str, Any],
        *,
        usage_hint: str,
        timeout: float | None = None,
    ) -> dict[str, Any]:
        """向 `/internal/v1/...` 发送认证 POST 请求并返回结构化 JSON 响应。"""
        return self.request("POST", path, payload=payload, usage_hint=usage_hint, timeout=timeout)

    @staticmethod
    def _decode_response(response: httpx.Response, *, usage_hint: str) -> dict[str, Any]:
        try:
            parsed: object = response.json()
        except ValueError as exc:
            raise AgentCliError(
                error_code="BRIDGE_BAD_RESPONSE",
                message=f"Bridge returned non-JSON response (HTTP {response.status_code}).",
                usage_hint=usage_hint,
            ) from exc
        if not isinstance(parsed, dict):
            raise AgentCliError(
                error_code="BRIDGE_BAD_RESPONSE",
                message=f"Bridge returned unexpected JSON payload (HTTP {response.status_code}).",
                usage_hint=usage_hint,
            )
        body = cast(dict[str, Any], parsed)
        if response.status_code >= 400 or body.get("ok") is False:
            error_code = str(body.get("error_code") or f"HTTP_{response.status_code}")
            message = str(body.get("message") or f"Bridge request failed with HTTP {response.status_code}.")
            raw_details = body.get("details")
            details = cast(Mapping[str, JsonValue], raw_details) if isinstance(raw_details, Mapping) else None
            raise AgentCliError(
                error_code=error_code,
                message=message,
                usage_hint=usage_hint,
                details=details,
            )
        return body


def _print_result(data: Mapping[str, Any], *, json_output: bool) -> None:
    if json_output:
        typer.echo(json.dumps(dict(data), ensure_ascii=False))
        return
    typer.echo(json.dumps(dict(data), ensure_ascii=False, indent=2))


def _execute_bridge_call(
    *,
    path: str,
    model_cls: type[BaseModel],
    raw_payload: Mapping[str, Any],
    usage_hint: str,
    json_output: bool,
    timeout: float | None = None,
) -> None:
    try:
        validated = model_cls.model_validate(dict(raw_payload))
    except ValidationError as exc:
        emit_cli_error(
            error_code="INVALID_ARGS",
            message=_format_validation_error(exc),
            usage_hint=usage_hint,
            exit_code=2,
        )

    client = InternalBridgeClient()
    try:
        result = client.post(
            path,
            validated.model_dump(mode="json", exclude_none=True),
            usage_hint=usage_hint,
            timeout=timeout,
        )
    except AgentCliError as exc:
        emit_cli_error(
            error_code=exc.error_code,
            message=exc.message,
            usage_hint=exc.usage_hint,
            exit_code=exc.exit_code,
            details=exc.details,
        )
    _print_result(result, json_output=json_output)


# ==================== Subcommand Groups ====================

memory_app = typer.Typer(
    name="memory",
    cls=_AgentGroup,
    help="检索、读取与写入 Ello 分层记忆。",
    no_args_is_help=True,
)
browser_app = typer.Typer(
    name="browser",
    cls=_AgentGroup,
    help="通过 Ello 受控浏览器桥接操作标签页、快照与动作。",
    no_args_is_help=True,
)


@memory_app.command("search", cls=_AgentCommand)
def memory_search_cmd(
    query_pos: Annotated[str | None, typer.Argument(help="检索关键词（可改用 --query）。")] = None,
    query: Annotated[str | None, typer.Option("--query", "-q", help="检索关键词。")] = None,
    scope: Annotated[str, typer.Option("--scope", help="记忆作用域：bot | project | personal。")] = "bot",
    limit: Annotated[int, typer.Option("--limit", help="返回条目上限（1–50）。")] = 10,
    json_output: Annotated[bool, typer.Option("--json/--no-json", help="输出结构化 JSON（默认开启）。")] = True,
) -> None:
    """按作用域检索 Ello 记忆条目。"""
    hint = USAGE_HINTS["memory search"]
    if query_pos is not None and query is not None:
        emit_cli_error(
            error_code="INVALID_ARGS",
            message="Provide either positional query or --query, not both.",
            usage_hint=hint,
            exit_code=2,
        )
    resolved_query = query if query is not None else (query_pos or "")
    _execute_bridge_call(
        path="/memory/search",
        model_cls=InternalMemorySearchRequest,
        raw_payload={"query": resolved_query, "scope": scope, "limit": limit},
        usage_hint=hint,
        json_output=json_output,
    )


@memory_app.command("read", cls=_AgentCommand)
def memory_read_cmd(
    topic_pos: Annotated[str | None, typer.Argument(help="记忆主题名（可改用 --topic）。")] = None,
    topic: Annotated[str | None, typer.Option("--topic", "-t", help="记忆主题名。")] = None,
    scope: Annotated[str, typer.Option("--scope", help="记忆作用域：bot | project | personal。")] = "bot",
    json_output: Annotated[bool, typer.Option("--json/--no-json", help="输出结构化 JSON（默认开启）。")] = True,
) -> None:
    """读取单个 Ello 记忆主题及其 revision。"""
    hint = USAGE_HINTS["memory read"]
    if topic_pos is not None and topic is not None:
        emit_cli_error(
            error_code="INVALID_ARGS",
            message="Provide either positional topic or --topic, not both.",
            usage_hint=hint,
            exit_code=2,
        )
    resolved_topic = topic if topic is not None else (topic_pos or "")
    _execute_bridge_call(
        path="/memory/read",
        model_cls=InternalMemoryReadRequest,
        raw_payload={"topic": resolved_topic, "scope": scope},
        usage_hint=hint,
        json_output=json_output,
    )


@memory_app.command("write", cls=_AgentCommand)
def memory_write_cmd(
    topic: Annotated[str, typer.Option("--topic", "-t", help="目标记忆主题名。")],
    content: Annotated[str, typer.Option("--content", "-c", help="写入的 Markdown 内容。")],
    expected_revision: Annotated[
        str | None,
        typer.Option("--expected-revision", help="乐观锁版本号（冲突时返回 409）。"),
    ] = None,
    scope: Annotated[str, typer.Option("--scope", help="记忆作用域：bot | project | personal。")] = "bot",
    json_output: Annotated[bool, typer.Option("--json/--no-json", help="输出结构化 JSON（默认开启）。")] = True,
) -> None:
    """写入或更新 Ello 记忆主题（支持 `--expected-revision` 乐观锁）。"""
    payload: dict[str, Any] = {"topic": topic, "content": content, "scope": scope}
    if expected_revision is not None:
        payload["expected_revision"] = expected_revision
    _execute_bridge_call(
        path="/memory/write",
        model_cls=InternalMemoryWriteRequest,
        raw_payload=payload,
        usage_hint=USAGE_HINTS["memory write"],
        json_output=json_output,
    )


def ask_cmd(
    question: Annotated[str, typer.Option("--question", "-q", help="向用户提出的问题。")],
    option: Annotated[list[str] | None, typer.Option("--option", help="可重复指定的候选项。")] = None,
    recommended: Annotated[str | None, typer.Option("--recommended", help="推荐选项（须匹配 --option 之一）。")] = None,
    note: Annotated[str | None, typer.Option("--note", help="补充背景说明。")] = None,
    wait: Annotated[bool, typer.Option("--wait", help="阻塞等待用户决策（等待期间自动释放 LLM 并发槽）。")] = False,
    timeout: Annotated[
        float | None,
        typer.Option("--timeout", help="配合 --wait 使用的等待超时秒数（最大 3600）。"),
    ] = None,
    json_output: Annotated[bool, typer.Option("--json/--no-json", help="输出结构化 JSON（默认开启）。")] = True,
) -> None:
    """向 Ello Inbox 发送 `choice` 类型决策卡片，可选 `--wait` 阻塞等待决议。"""
    payload: dict[str, Any] = {
        "question": question,
        "options": tuple(option or ()),
        "wait": wait,
    }
    if recommended is not None:
        payload["recommended"] = recommended
    if note is not None:
        payload["note"] = note
    if timeout is not None:
        payload["timeout_seconds"] = timeout

    http_timeout: float | None = None
    if wait:
        wait_cap = timeout if timeout is not None else 300.0
        http_timeout = wait_cap + DEFAULT_ASK_WAIT_HTTP_BUFFER_SECONDS

    _execute_bridge_call(
        path="/ask",
        model_cls=InternalAskRequest,
        raw_payload=payload,
        usage_hint=USAGE_HINTS["ask"],
        json_output=json_output,
        timeout=http_timeout,
    )


@browser_app.command("tabs", cls=_AgentCommand)
def browser_tabs_cmd(
    session_id: Annotated[str | None, typer.Option("--session-id", help="按会话 ID 筛选标签页。")] = None,
    project_id: Annotated[str | None, typer.Option("--project-id", help="按项目 ID 筛选标签页。")] = None,
    json_output: Annotated[bool, typer.Option("--json/--no-json", help="输出结构化 JSON（默认开启）。")] = True,
) -> None:
    """列出当前会话或项目关联的浏览器标签页。"""
    payload: dict[str, Any] = {}
    if session_id is not None:
        payload["session_id"] = session_id
    if project_id is not None:
        payload["project_id"] = project_id
    _execute_bridge_call(
        path="/browser/tabs",
        model_cls=InternalBrowserTabsRequest,
        raw_payload=payload,
        usage_hint=USAGE_HINTS["browser tabs"],
        json_output=json_output,
    )


@browser_app.command("open", cls=_AgentCommand)
def browser_open_cmd(
    profile_id: Annotated[str, typer.Option("--profile-id", help="浏览器 Profile ID。")],
    url: Annotated[str, typer.Option("--url", help="目标打开 URL。")] = "about:blank",
    title: Annotated[str, typer.Option("--title", help="可选标签页标题。")] = "",
    pinned: Annotated[bool, typer.Option("--pinned", help="是否固定标签页。")] = False,
    computer_target: Annotated[str | None, typer.Option("--computer-target", help="可选目标宿主策略。")] = None,
    json_output: Annotated[bool, typer.Option("--json/--no-json", help="输出结构化 JSON（默认开启）。")] = True,
) -> None:
    """打开新浏览器标签页并登记 `PageLedger`。"""
    payload: dict[str, Any] = {
        "profile_id": profile_id,
        "url": url,
        "title": title,
        "is_pinned": pinned,
    }
    if computer_target is not None:
        payload["computer_target"] = computer_target
    _execute_bridge_call(
        path="/browser/open",
        model_cls=InternalBrowserOpenRequest,
        raw_payload=payload,
        usage_hint=USAGE_HINTS["browser open"],
        json_output=json_output,
    )


@browser_app.command("snapshot", cls=_AgentCommand)
def browser_snapshot_cmd(
    tab_id: Annotated[str, typer.Option("--tab-id", help="统一浏览器标签页 ID（`btab_...`）。")],
    delta: Annotated[bool, typer.Option("--delta/--no-delta", help="是否启用增量快照（默认开启）。")] = True,
    interactive_only: Annotated[
        bool,
        typer.Option("--interactive-only/--all-elements", help="仅保留可交互元素引用。"),
    ] = True,
    compact: Annotated[bool, typer.Option("--compact/--no-compact", help="折叠空容器以节省 token。")] = True,
    selector: Annotated[str | None, typer.Option("--selector", help="可选局部 CSS 选择器范围。")] = None,
    json_output: Annotated[bool, typer.Option("--json/--no-json", help="输出结构化 JSON（默认开启）。")] = True,
) -> None:
    """采集指定标签页的 DOM/无障碍增量快照。"""
    payload: dict[str, Any] = {
        "browser_tab_id": tab_id,
        "delta": delta,
        "interactive_only": interactive_only,
        "compact": compact,
    }
    if selector is not None:
        payload["selector"] = selector
    _execute_bridge_call(
        path="/browser/snapshot",
        model_cls=InternalBrowserSnapshotRequest,
        raw_payload=payload,
        usage_hint=USAGE_HINTS["browser snapshot"],
        json_output=json_output,
    )


@browser_app.command("action", cls=_AgentCommand)
def browser_action_cmd(
    tab_id: Annotated[str, typer.Option("--tab-id", help="统一浏览器标签页 ID（`btab_...`）。")],
    action: Annotated[str, typer.Option("--action", help="动作类型：goto|click|fill|type|press|scroll|... 。")],
    url: Annotated[str | None, typer.Option("--url", help="导航目标 URL（goto 必填）。")] = None,
    ref: Annotated[str | None, typer.Option("--ref", help="快照元素引用（如 `@e1`）。")] = None,
    selector: Annotated[str | None, typer.Option("--selector", help="CSS 选择器。")] = None,
    value: Annotated[str | None, typer.Option("--value", help="填充/输入值。")] = None,
    secret_ref: Annotated[str | None, typer.Option("--secret-ref", help="凭据引用句柄（仅 fill/type 允许）。")] = None,
    key: Annotated[str | None, typer.Option("--key", help="按键名（press 使用）。")] = None,
    expect_url: Annotated[str | None, typer.Option("--expect-url", help="防 TOCTOU 预期当前 URL。")] = None,
    timeout_ms: Annotated[int, typer.Option("--timeout-ms", help="动作超时毫秒数（100–120000）。")] = 15_000,
    json_output: Annotated[bool, typer.Option("--json/--no-json", help="输出结构化 JSON（默认开启）。")] = True,
) -> None:
    """在指定浏览器标签页上执行单步动作（受权限引擎与脱敏守卫保护）。"""
    payload: dict[str, Any] = {
        "browser_tab_id": tab_id,
        "action": action,
        "timeout_ms": timeout_ms,
    }
    optional_fields: dict[str, Any] = {
        "url": url,
        "ref": ref,
        "selector": selector,
        "value": value,
        "key": key,
        "expect_url": expect_url,
    }
    payload.update({key_name: field_val for key_name, field_val in optional_fields.items() if field_val is not None})
    if secret_ref is not None:
        payload["secret_ref"] = {"secret_ref": secret_ref}
    _execute_bridge_call(
        path="/browser/action",
        model_cls=InternalBrowserActionRequest,
        raw_payload=payload,
        usage_hint=USAGE_HINTS["browser action"],
        json_output=json_output,
    )


@browser_app.command("batch", cls=_AgentCommand)
def browser_batch_cmd(
    tab_id: Annotated[str, typer.Option("--tab-id", help="统一浏览器标签页 ID（`btab_...`）。")],
    steps_json: Annotated[str, typer.Option("--steps-json", help="JSON 数组格式的动作步骤列表。")],
    bail: Annotated[bool, typer.Option("--bail/--no-bail", help="单步失败时是否立即中止。")] = True,
    expect_url: Annotated[str | None, typer.Option("--expect-url", help="防 TOCTOU 预期当前 URL。")] = None,
    json_output: Annotated[bool, typer.Option("--json/--no-json", help="输出结构化 JSON（默认开启）。")] = True,
) -> None:
    """在单次调用中按序合批执行多步浏览器动作。"""
    hint = USAGE_HINTS["browser batch"]
    try:
        parsed_steps: object = json.loads(steps_json)
    except json.JSONDecodeError as exc:
        emit_cli_error(
            error_code="INVALID_ARGS",
            message=f"--steps-json must be valid JSON array: {exc.msg}",
            usage_hint=hint,
            exit_code=2,
        )
    if not isinstance(parsed_steps, list):
        emit_cli_error(
            error_code="INVALID_ARGS",
            message="--steps-json must decode to a JSON array of action objects.",
            usage_hint=hint,
            exit_code=2,
        )
    payload: dict[str, Any] = {
        "browser_tab_id": tab_id,
        "steps": parsed_steps,
        "bail": bail,
    }
    if expect_url is not None:
        payload["expect_url"] = expect_url
    _execute_bridge_call(
        path="/browser/batch",
        model_cls=InternalBrowserBatchRequest,
        raw_payload=payload,
        usage_hint=hint,
        json_output=json_output,
    )


@browser_app.command("close", cls=_AgentCommand)
def browser_close_cmd(
    tab_id: Annotated[str, typer.Option("--tab-id", help="统一浏览器标签页 ID（`btab_...`）。")],
    force: Annotated[bool, typer.Option("--force", help="请求强制关闭（仍受服务端归属守卫保护）。")] = False,
    json_output: Annotated[bool, typer.Option("--json/--no-json", help="输出结构化 JSON（默认开启）。")] = True,
) -> None:
    """关闭由当前 Bot 打开的浏览器标签页。"""
    _execute_bridge_call(
        path="/browser/close",
        model_cls=InternalBrowserCloseRequest,
        raw_payload={"browser_tab_id": tab_id, "force": force},
        usage_hint=USAGE_HINTS["browser close"],
        json_output=json_output,
    )


@browser_app.command("handoff-resume", cls=_AgentCommand)
def browser_handoff_resume_cmd(
    tab_id: Annotated[str, typer.Option("--tab-id", help="统一浏览器标签页 ID（`btab_...`）。")],
    action: Annotated[str, typer.Option("--action", help="恢复决议：completed | cancel。")] = "completed",
    note: Annotated[str | None, typer.Option("--note", help="可选备注说明。")] = None,
    json_output: Annotated[bool, typer.Option("--json/--no-json", help="输出结构化 JSON（默认开启）。")] = True,
) -> None:
    """在人工接管（登录/2FA/CAPTCHA 等）完成后恢复标签页（仅限人类，严禁 Agent 自调）。"""
    _ = json_output
    payload: dict[str, Any] = {"browser_tab_id": tab_id, "action": action}
    if note is not None:
        payload["note"] = note
    hint = USAGE_HINTS["browser handoff-resume"]
    try:
        InternalBrowserHandoffResumeRequest.model_validate(payload)
    except ValidationError as exc:
        emit_cli_error(
            error_code="INVALID_ARGS",
            message=_format_validation_error(exc),
            usage_hint=hint,
            exit_code=2,
        )
    emit_cli_error(
        error_code="BROWSER_HANDOFF_HUMAN_ONLY",
        message="等待人类操作完成，严禁 Agent 自调恢复（请立即停手，等待用户在右侧浏览器接力条或 Inbox 点击恢复）。",
        usage_hint=hint,
        exit_code=1,
    )


@browser_app.command("devtools-config", cls=_AgentCommand)
def browser_devtools_config_cmd(
    tab_id: Annotated[str, typer.Option("--tab-id", help="统一浏览器标签页 ID（`btab_...`）。")],
    server_name: Annotated[str, typer.Option("--server-name", help="MCP Server 配置名称。")] = "chrome-devtools",
    host_id: Annotated[str | None, typer.Option("--host-id", help="可选指定在线桌面宿主 ID。")] = None,
    json_output: Annotated[bool, typer.Option("--json/--no-json", help="输出结构化 JSON（默认开启）。")] = True,
) -> None:
    """基于在线桌面宿主 `CdpWsProxy` 带令牌地址，生成只读 `chrome-devtools-mcp` 调试配置。"""
    payload: dict[str, Any] = {"browser_tab_id": tab_id, "server_name": server_name}
    if host_id is not None:
        payload["preferred_host_id"] = host_id
    _execute_bridge_call(
        path="/browser/devtools_config",
        model_cls=InternalBrowserDevToolsConfigRequest,
        raw_payload=payload,
        usage_hint=USAGE_HINTS["browser devtools-config"],
        json_output=json_output,
    )


def register_agent_cli(root_app: typer.Typer) -> None:
    """将 Agent CLI 原语（`memory`、`ask`、`browser`）注册到主 `ello` Typer 应用。"""
    root_app.add_typer(memory_app, name="memory")
    root_app.command("ask", cls=_AgentCommand)(ask_cmd)
    root_app.add_typer(browser_app, name="browser")


__all__ = [
    "DEFAULT_ASK_WAIT_HTTP_BUFFER_SECONDS",
    "DEFAULT_BRIDGE_TIMEOUT_SECONDS",
    "USAGE_HINTS",
    "AgentCliError",
    "CliErrorPayload",
    "InternalBridgeClient",
    "ask_cmd",
    "bridge_transport_override",
    "browser_app",
    "emit_cli_error",
    "memory_app",
    "parse_bridge_url",
    "register_agent_cli",
]
