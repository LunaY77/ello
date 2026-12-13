# pyright: strict
"""离线端到端全链路 Langfuse v4 单根 Trace 树集成测试（ADR-5 包 D2 / Issue #60）。

完整覆盖：
1. HTTP 入站（`TraceContextMiddleware`）→ 主 Bot Run（落库 `runs.trace_id`/`parent_span_id`）
   → `llm.request`（`duration_ms > 0`、`completion_start_time`、缓存 Token、`usage_details`/`cost_details`）
   → `ello swarm spawn` 跨 Bot W3C `traceparent` 透传 → 子 Worker Run & 工具 Span（带 `swarm:<swarm_id>`）
   → `Inbox` 审批挂起事件（`approval.requested`/`approval.answered`）→ `POST /v1/runs/{run_id}/score`；
2. 四大 Harness（`claude`/`codex`/`agy`/`native`）子进程 `TRACEPARENT`/`TRACESTATE` 注入、`CredentialFilter`
   零泄漏边界与流式 LLM/Tool Span 桥接；
3. `MailboxService` `waiting_for_peer` 事件 + `mailbox_wake` 跨 Bot 透传、`PromptCacheBreak` 与 `WorkflowEngine`；
4. `[tracing] exporter = "none"` 独立子进程零 `opentelemetry.sdk` 导入；
5. Mock Langfuse 不可达（连接拒绝 / 500 / 超时）时主链路零阻塞降级。
"""

from __future__ import annotations

import asyncio
import io
import json
import logging
import os
import socket
import subprocess
import sys
import threading
import time
from collections.abc import AsyncGenerator, Generator, Mapping, Sequence
from contextlib import contextmanager
from dataclasses import dataclass, field
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from typing import Any, Literal, cast

import httpx
import pytest
from fastapi import FastAPI
from loguru import logger
from opentelemetry.proto.collector.trace.v1.trace_service_pb2 import ExportTraceServiceRequest
from opentelemetry.proto.common.v1.common_pb2 import AnyValue
from opentelemetry.sdk.trace import ReadableSpan
from opentelemetry.sdk.trace.export.in_memory_span_exporter import InMemorySpanExporter
from pydantic import BaseModel
from sqlalchemy import select
from typer.testing import CliRunner

from ello.api.errors import register_exception_handlers
from ello.api.internal import (
    InternalBridgeDependencies,
    LocalInternalBridgeServer,
    RunTokenRegistry,
    create_internal_bridge_app,
    mount_swarm_internal_routers,
)
from ello.api.v1.observability import router as observability_router
from ello.cli.swarm_cli import swarm_app
from ello.config import TracingConfig
from ello.core.database import Database
from ello.core.lifespan import RunTaskRegistry
from ello.core.logging import configure_logging
from ello.middleware.trace_context import TraceContextMiddleware
from ello.models import RunRow
from ello.observability.audit import RunScoreAuditStore
from ello.services.bots import BotRepository
from ello.services.harness import (
    AgyHarness,
    ClaudeHarness,
    CodexHarness,
    CredentialFilter,
    ExecutionBoundary,
    HarnessConcurrencyGate,
    HarnessEvent,
    HarnessRunRequest,
    JsonlSessionStoreV4,
    NativeHarness,
    RunInput,
    TraceContext,
)
from ello.services.inbox import ChoiceInboxPayload, ChoiceOption, ChoiceResolution, InboxService
from ello.services.realtime import InMemorySecretRegistry, RealtimeHub, SecretRedactor
from ello.services.runs import (
    HarnessCapabilitiesView,
    HarnessExecutionRequest,
    HarnessRunHandle,
    HarnessRunOutcome,
    HarnessUsage,
    RunExecutionContext,
    RunInputItem,
    RunRepository,
    RunScheduler,
    SessionJournal,
)
from ello.services.sessions import SessionRepository
from ello.services.swarm import BotMessageRepository, MailboxService, SwarmDispatchRepository, SwarmService
from ello.services.workflows import (
    CreateWorkflowInput,
    SchedulerWorkflowExecutor,
    WorkflowEngine,
)
from ello.tracing import (
    ATTR_GEN_AI_CACHE_CREATION_INPUT_TOKENS,
    ATTR_GEN_AI_CACHE_READ_INPUT_TOKENS,
    ATTR_LANGFUSE_COMPLETION_START_TIME,
    ATTR_LANGFUSE_COST_DETAILS,
    ATTR_LANGFUSE_METADATA_BOT_ID,
    ATTR_LANGFUSE_METADATA_DISPATCH_ID,
    ATTR_LANGFUSE_METADATA_HARNESS,
    ATTR_LANGFUSE_METADATA_SWARM_ID,
    ATTR_LANGFUSE_OBSERVATION_TYPE,
    ATTR_LANGFUSE_TAGS,
    ATTR_LANGFUSE_USAGE_DETAILS,
    ATTR_LLM_DURATION_MS,
    EVENT_APPROVAL_ANSWERED,
    EVENT_APPROVAL_REQUESTED,
    EVENT_MAILBOX_RESUMED,
    EVENT_MAILBOX_WAITING,
    EVENT_PROMPT_CACHE_BREAK,
    SPAN_HARNESS_RUN,
    SPAN_HARNESS_TOOL,
    SPAN_LLM_REQUEST,
    SPAN_WORKFLOW_RUN,
    LangfuseScoresClient,
    TracingExportHealth,
    build_tracing,
    new_trace_context,
    parse_traceparent_strict,
    trace_context_scope,
)
from ello.tracing.exporters import LANGFUSE_INGESTION_HEADER, LANGFUSE_INGESTION_VERSION
from ello.tracing.pipeline import Tracing
from ello_agent import AgentSpec, Tool, ToolContext
from ello_agent.messages import JsonObject
from ello_agent.models import ModelClientPool, ResolvedModel, StaticResolver
from ello_agent.models.base import StreamEvent
from ello_agent.session import DagJsonlSessionStore, new_v4_session_id
from tests.support import write_python_cli_script

SECRET_LF_PK = "pk-lf-e2e-public-11223344"  # noqa: S105
SECRET_LF_SK = "sk-lf-e2e-secret-55667788"  # noqa: S105
SECRET_API_TOKEN = "ello-api-secret-token-99887766"  # noqa: S105
SECRET_HOST_RUN_TOKEN = "ello-host-leaked-run-token-44332211"  # noqa: S105


def _unused_loopback_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind(("127.0.0.1", 0))
        return int(sock.getsockname()[1])


def _write_exec_script(path: Path, body: str) -> Path:
    return write_python_cli_script(path, body)


def _decode_any_value(val: AnyValue) -> object:
    kind = val.WhichOneof("value")
    if kind == "string_value":
        return val.string_value
    if kind == "bool_value":
        return val.bool_value
    if kind == "int_value":
        return val.int_value
    if kind == "double_value":
        return val.double_value
    if kind == "array_value":
        return [_decode_any_value(item) for item in val.array_value.values]
    if kind == "kvlist_value":
        return {kv.key: _decode_any_value(kv.value) for kv in val.kvlist_value.values}
    return None


@dataclass(frozen=True, slots=True)
class CapturedSpan:
    """从 OTLP Protobuf 批次解码得到的只读 Span 快照。"""

    trace_id: str
    span_id: str
    parent_span_id: str
    name: str
    start_time_unix_nano: int
    end_time_unix_nano: int
    attributes: dict[str, object]
    events: tuple[tuple[str, dict[str, object]], ...]


def _empty_header_list() -> list[dict[str, str]]:
    return []


def _empty_bytes_list() -> list[bytes]:
    return []


def _empty_span_list() -> list[CapturedSpan]:
    return []


def _empty_payload_list() -> list[dict[str, Any]]:
    return []


@dataclass
class MockLangfuseCapture:
    """本地 Mock Langfuse HTTP 接收端捕获的全部 OTLP 与 Scores 请求。"""

    otlp_headers: list[dict[str, str]] = field(default_factory=_empty_header_list)
    otlp_raw_bodies: list[bytes] = field(default_factory=_empty_bytes_list)
    spans: list[CapturedSpan] = field(default_factory=_empty_span_list)
    score_headers: list[dict[str, str]] = field(default_factory=_empty_header_list)
    score_payloads: list[dict[str, Any]] = field(default_factory=_empty_payload_list)
    score_raw_bodies: list[bytes] = field(default_factory=_empty_bytes_list)
    lock: threading.Lock = field(default_factory=threading.Lock)


class MockLangfuseServer:
    """本机回环 Mock Langfuse v4 服务器：同时承接 OTLP/HTTP Protobuf 与 Scores JSON API。"""

    def __init__(
        self,
        *,
        mode: Literal["ok", "error_500", "slow"] = "ok",
        slow_delay_seconds: float = 0.0,
    ) -> None:
        self.capture = MockLangfuseCapture()
        self._mode = mode
        self._slow_delay = slow_delay_seconds
        capture = self.capture
        mode_val = mode
        slow_delay = slow_delay_seconds

        class _Handler(BaseHTTPRequestHandler):
            def do_POST(self) -> None:
                length = int(self.headers.get("Content-Length", "0"))
                raw_body = self.rfile.read(length) if length > 0 else b""
                header_map = {k.lower(): v for k, v in self.headers.items()}

                if mode_val == "slow" and slow_delay > 0:
                    time.sleep(slow_delay)
                if mode_val == "error_500":
                    self.send_response(500)
                    self.send_header("Content-Type", "application/json")
                    self.end_headers()
                    self.wfile.write(b'{"error":"mock langfuse internal failure"}')
                    return

                if self.path == "/api/public/otel/v1/traces":
                    req = ExportTraceServiceRequest()
                    req.ParseFromString(raw_body)
                    decoded_spans: list[CapturedSpan] = []
                    for resource_span in req.resource_spans:
                        for scope_span in resource_span.scope_spans:
                            for span in scope_span.spans:
                                attrs = {kv.key: _decode_any_value(kv.value) for kv in span.attributes}
                                events = tuple(
                                    (ev.name, {kv.key: _decode_any_value(kv.value) for kv in ev.attributes})
                                    for ev in span.events
                                )
                                decoded_spans.append(
                                    CapturedSpan(
                                        trace_id=span.trace_id.hex(),
                                        span_id=span.span_id.hex(),
                                        parent_span_id=span.parent_span_id.hex() if span.parent_span_id else "",
                                        name=span.name,
                                        start_time_unix_nano=span.start_time_unix_nano,
                                        end_time_unix_nano=span.end_time_unix_nano,
                                        attributes=attrs,
                                        events=events,
                                    )
                                )
                    with capture.lock:
                        capture.otlp_headers.append(header_map)
                        capture.otlp_raw_bodies.append(raw_body)
                        capture.spans.extend(decoded_spans)
                    self.send_response(200)
                    self.send_header("Content-Type", "application/x-protobuf")
                    self.end_headers()
                    self.wfile.write(b"")
                    return

                if self.path == "/api/public/scores":
                    parsed = cast(dict[str, Any], json.loads(raw_body.decode("utf-8"))) if raw_body else {}
                    with capture.lock:
                        capture.score_headers.append(header_map)
                        capture.score_raw_bodies.append(raw_body)
                        capture.score_payloads.append(parsed)
                    resp_body = json.dumps({"id": parsed.get("id", "score_mock_ok")}).encode("utf-8")
                    self.send_response(200)
                    self.send_header("Content-Type", "application/json")
                    self.end_headers()
                    self.wfile.write(resp_body)
                    return

                self.send_response(404)
                self.end_headers()

            def log_message(self, format: str, *args: object) -> None:
                return None

        self._server = HTTPServer(("127.0.0.1", 0), _Handler)
        self._thread = threading.Thread(target=self._server.serve_forever, daemon=True)

    @property
    def base_url(self) -> str:
        host, port = self._server.server_address[:2]
        return f"http://{host}:{port}"

    def __enter__(self) -> MockLangfuseServer:
        self._thread.start()
        return self

    def __exit__(self, *args: object) -> None:
        self._server.shutdown()
        self._server.server_close()
        self._thread.join(timeout=3.0)


def _make_claude_e2e_script(path: Path, *, env_dump_dir: Path, python_exe: str) -> Path:
    """构造同时支持 Coordinator（调用 `ello swarm spawn`）与 Worker 的离线 Fake Claude CLI。"""
    src = f"""
import json, os, subprocess, sys, time
from pathlib import Path

env_dump_dir = Path({str(env_dump_dir)!r})
env_dump_dir.mkdir(parents=True, exist_ok=True)
run_id = os.environ.get("ELLO_RUN_ID", "unknown")
bot_id = os.environ.get("ELLO_BOT_ID", "unknown")
dispatch_id = os.environ.get("ELLO_DISPATCH_ID", "")

snapshot = {{
    "run_id": run_id,
    "bot_id": bot_id,
    "dispatch_id": dispatch_id,
    "TRACEPARENT": os.environ.get("TRACEPARENT", ""),
    "TRACESTATE": os.environ.get("TRACESTATE", ""),
    "has_lf_sk": "LANGFUSE_SECRET_KEY" in os.environ,
    "has_lf_pk": "LANGFUSE_PUBLIC_KEY" in os.environ,
    "has_api_token": "ELLO_API_TOKEN" in os.environ,
    "has_run_token": "ELLO_RUN_TOKEN" in os.environ,
}}
(env_dump_dir / f"env_{{run_id}}.json").write_text(json.dumps(snapshot), encoding="utf-8")

raw = sys.stdin.readline()
msg = json.loads(raw)
prompt = str(msg.get("message", {{}}).get("content", ""))

time.sleep(0.01)
print(json.dumps({{
    "type": "stream_event",
    "session_id": f"claude_sess_{{bot_id}}",
    "event": {{"delta": {{"type": "text_delta", "text": f"Start {{bot_id}} "}}}},
}}), flush=True)

if "SPAWN_WORKER" in prompt:
    call_id = "call_coord_spawn"
    print(json.dumps({{
        "type": "assistant",
        "session_id": f"claude_sess_{{bot_id}}",
        "message": {{
            "model": "claude-sonnet-4-6",
            "content": [
                {{"type": "tool_use", "id": call_id, "name": "bash", "input": {{"cmd": "ello swarm spawn"}}}},
            ],
            "usage": {{
                "input_tokens": 20000,
                "output_tokens": 500,
                "cache_read_input_tokens": 80000,
                "cache_creation_input_tokens": 4000,
            }},
        }},
    }}), flush=True)

    # 通过真实 `ello swarm spawn` CLI（走 InternalBridgeClient）派发子 Worker，自动透传 TRACEPARENT/TRACESTATE
    cli_code = (
        "import sys; from ello.cli.swarm_cli import swarm_app; "
        "swarm_app(['spawn', '--to', '@worker', '--title', 'Audit trace propagation', '--json'], standalone_mode=False)"
    )
    proc = subprocess.run(
        [{python_exe!r}, "-c", cli_code],
        env=dict(os.environ),
        capture_output=True,
        text=True,
        check=True,
    )
    print(json.dumps({{
        "type": "tool_result",
        "tool_use_id": call_id,
        "name": "bash",
        "content": proc.stdout.strip(),
        "is_error": False,
    }}), flush=True)
    time.sleep(0.01)
    print(json.dumps({{
        "type": "result",
        "session_id": f"claude_sess_{{bot_id}}",
        "result": "Coordinator dispatched worker successfully",
        "is_error": False,
    }}), flush=True)
else:
    call_id = "call_worker_inspect"
    print(json.dumps({{
        "type": "assistant",
        "session_id": f"claude_sess_{{bot_id}}",
        "message": {{
            "model": "claude-sonnet-4-6",
            "content": [
                {{"type": "tool_use", "id": call_id, "name": "read_file", "input": {{"path": "README.md"}}}},
            ],
            "usage": {{
                "input_tokens": 10000,
                "output_tokens": 300,
                "cache_read_input_tokens": 40000,
                "cache_creation_input_tokens": 2000,
            }},
        }},
    }}), flush=True)
    time.sleep(0.01)
    print(json.dumps({{
        "type": "tool_result",
        "tool_use_id": call_id,
        "name": "read_file",
        "content": "worker file contents ok",
        "is_error": False,
    }}), flush=True)
    print(json.dumps({{
        "type": "result",
        "session_id": f"claude_sess_{{bot_id}}",
        "result": "Worker completed audit",
        "is_error": False,
    }}), flush=True)
"""
    return _write_exec_script(path, src)


class _ClaudeBridgeRunner:
    """将 `RunScheduler` 端口桥接到真实 `ClaudeHarness` + `RunTokenRegistry` + 可选 `InboxService` 审批。"""

    def __init__(
        self,
        *,
        claude: ClaudeHarness,
        bridge_url: str,
        token_registry: RunTokenRegistry,
        base_env: Mapping[str, str],
        inbox: InboxService | None = None,
        trigger_approval_for_bot: str | None = None,
    ) -> None:
        self._claude = claude
        self._bridge_url = bridge_url
        self._token_registry = token_registry
        self._base_env = dict(base_env)
        self._inbox = inbox
        self._trigger_approval_for_bot = trigger_approval_for_bot
        self.issued_run_tokens: list[str] = []
        self.started_requests: list[HarnessExecutionRequest] = []

    def set_inbox(self, inbox: InboxService) -> None:
        self._inbox = inbox

    def capabilities(self, harness_id: str) -> HarnessCapabilitiesView:
        return HarnessCapabilitiesView(live_steer=True, inline_tool_approval=True)

    async def start(
        self,
        request: HarnessExecutionRequest,
        ctx: RunExecutionContext,
    ) -> HarnessRunHandle:
        self.started_requests.append(request)
        issued = self._token_registry.issue(
            run_id=request.run_id,
            session_id=request.session_id,
            bot_id=request.bot_id,
            dispatch_id=request.dispatch_id,
            harness=request.harness_id,
        )
        self.issued_run_tokens.append(issued.token)

        class _Sink:
            def emit(self, event: HarnessEvent) -> None:
                ctx.emit(event.event, event.payload)

        cwd_path = Path(request.cwd)
        await asyncio.to_thread(cwd_path.mkdir, parents=True, exist_ok=True)
        boundary = ExecutionBoundary(cwd=cwd_path, env=self._base_env)
        harness_req = HarnessRunRequest(
            run_id=request.run_id,
            session_id=request.session_id,
            bot_id=request.bot_id,
            boundary=boundary,
            agent_spec=AgentSpec(name=request.bot_id, prompt="test", model=request.model or "claude-sonnet-4-6"),
            inputs=tuple(RunInput(input_id=item.input_id, content=item.text) for item in request.inputs),
            harness_ref=request.harness_ref,
            model=request.model or "claude-sonnet-4-6",
            event_sink=_Sink(),
            trace_context=TraceContext(
                traceparent=request.traceparent,
                tracestate=request.tracestate,
                trace_id=request.trace_id,
                parent_span_id=request.parent_span_id,
            ),
            bridge_url=self._bridge_url,
            run_token=issued.token,
            swarm_id=request.swarm_id,
            dispatch_id=request.dispatch_id,
            worktree_id=request.worktree_id,
            run_span=request.run_span,
        )
        inner_handle = await self._claude.start(harness_req)
        inbox = self._inbox
        should_approve = inbox is not None and request.bot_id == self._trigger_approval_for_bot
        registry = self._token_registry

        class _AdapterHandle:
            @property
            def pid(self) -> int | None:
                return None

            async def wait(self) -> HarnessRunOutcome:
                try:
                    res = await inner_handle.wait()
                    if should_approve and inbox is not None:
                        inbox_svc = inbox
                        bg_tasks: set[asyncio.Task[None]] = set()

                        async def _auto_resolve(view: Any) -> None:
                            await asyncio.sleep(0.01)
                            await inbox_svc.resolve(
                                view.id,
                                ChoiceResolution(decision="selected", selected_option_ids=("proceed",)),
                            )

                        async def _on_created(view: Any) -> None:
                            task = asyncio.create_task(_auto_resolve(view))
                            bg_tasks.add(task)
                            task.add_done_callback(bg_tasks.discard)

                        await inbox_svc.suspend_and_wait(
                            kind="choice",
                            bot_id=request.bot_id,
                            session_id=request.session_id,
                            run_id=request.run_id,
                            title="Approve deployment step",
                            payload=ChoiceInboxPayload(
                                question="Proceed with release?",
                                options=(ChoiceOption(id="proceed", label="Proceed"),),
                            ),
                            on_created=_on_created,
                        )
                    return HarnessRunOutcome(
                        status="completed" if res.status == "completed" else "failed",
                        assistant_text=res.output,
                        harness_ref=res.harness_ref,
                        usage=HarnessUsage(
                            requests=res.usage.requests,
                            tool_calls=res.usage.tool_calls,
                            prompt_tokens=res.usage.prompt_tokens,
                            completion_tokens=res.usage.completion_tokens,
                            cache_read_tokens=res.usage.cache_read_tokens,
                            cache_write_tokens=res.usage.cache_write_tokens,
                            reasoning_tokens=res.usage.reasoning_tokens,
                        ),
                    )
                finally:
                    registry.revoke(issued.token)

            async def steer(self, item: RunInputItem) -> bool:
                return await inner_handle.steer(RunInput(input_id=item.input_id, content=item.text))

            async def cancel(self) -> None:
                await inner_handle.cancel()

            async def force_kill(self) -> None:
                await inner_handle.cancel()

        return _AdapterHandle()


async def _wait_for_bot_runs_terminal(
    db: Database,
    *,
    bot_ids: tuple[str, ...],
    timeout: float = 10.0,
) -> dict[str, RunRow]:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        found: dict[str, RunRow] = {}
        async with db.read_session() as session:
            for bid in bot_ids:
                stmt = (
                    select(RunRow)
                    .where(RunRow.bot_id == bid)
                    .order_by(RunRow.created_at.desc(), RunRow.id.desc())
                    .limit(1)
                )
                row = (await session.execute(stmt)).scalar_one_or_none()
                if row is None or row.status not in {"completed", "failed", "cancelled"}:
                    break
                found[bid] = row
        if len(found) == len(bot_ids):
            return found
        await asyncio.sleep(0.02)
    async with db.read_session() as session:
        all_rows = list((await session.execute(select(RunRow))).scalars().all())
    summary = [(r.bot_id, r.session_id, r.status, r.error_code, r.error_message) for r in all_rows]
    raise TimeoutError(f"Timed out waiting for terminal runs on bots={bot_ids}; current runs={summary}")


@contextmanager
def _isolated_json_logging(level: str = "INFO") -> Generator[io.StringIO]:
    """在测试作用域内启用 `configure_logging(..., log_format='json')`，退出时恢复全局日志与 stdlib logger 状态。"""
    intercepted = (
        "uvicorn",
        "uvicorn.error",
        "uvicorn.access",
        "sqlalchemy",
        "sqlalchemy.engine",
        "httpx",
        "openai",
    )
    saved: list[tuple[logging.Logger, list[logging.Handler], int, bool]] = []
    for name in intercepted:
        std_log = logging.getLogger(name)
        saved.append((std_log, list(std_log.handlers), std_log.level, std_log.propagate))
    buf = io.StringIO()
    sink_id = configure_logging(buf, level=level, log_format="json")
    try:
        yield buf
    finally:
        logger.remove(sink_id)
        for std_log, handlers, prev_level, prev_propagate in saved:
            std_log.handlers = handlers
            std_log.setLevel(prev_level)
            std_log.propagate = prev_propagate


def _build_e2e_lf_env() -> dict[str, str]:
    """构造单根 Trace 端到端测试环境变量（Windows 下保留最小系统运行变量）。"""
    env: dict[str, str] = {
        "PATH": os.environ.get("PATH", ""),
        "LANGFUSE_SECRET_KEY": SECRET_LF_SK,
        "LANGFUSE_PUBLIC_KEY": SECRET_LF_PK,
        "ELLO_API_TOKEN": SECRET_API_TOKEN,
        "ELLO_RUN_TOKEN": SECRET_HOST_RUN_TOKEN,
    }
    if sys.platform == "win32":
        for win_key in ("SYSTEMROOT", "COMSPEC", "TEMP", "TMP", "USERPROFILE"):
            if win_key in os.environ:
                env[win_key] = os.environ[win_key]
    return env


async def test_e2e_single_root_langfuse_v4_trace_tree_full_pipeline(tmp_path: Path) -> None:
    """全链路单根 Trace 闭环：HTTP 入站 -> 主 Bot -> LLM -> Swarm Spawn -> 子 Bot & Tool -> Inbox -> Score。"""
    home = tmp_path / "ello_home"
    env_dump_dir = tmp_path / "env_dumps"
    workspace_dir = tmp_path / "workspace"
    workspace_dir.mkdir(parents=True, exist_ok=True)

    with _isolated_json_logging("INFO") as log_buf, MockLangfuseServer(mode="ok") as mock_lf:
        lf_env = _build_e2e_lf_env()
        redactor = SecretRedactor(
            InMemorySecretRegistry([SECRET_LF_SK, SECRET_LF_PK, SECRET_API_TOKEN, SECRET_HOST_RUN_TOKEN])
        )
        tracing_cfg = TracingConfig.model_validate(
            {
                "exporter": "langfuse",
                "content": "metadata",
                "langfuse": {
                    "base_url": mock_lf.base_url,
                    "public_key": SECRET_LF_PK,
                },
            }
        )
        export_health = TracingExportHealth()
        tracing = build_tracing(
            tracing_cfg,
            traces_dir=home / "traces",
            environ=lf_env,
            redactor=redactor,
            export_health=export_health,
        )
        assert tracing is not None

        db = Database(home)
        await db.init()
        hub = RealtimeHub(redactor=redactor)
        journal = SessionJournal(db, DagJsonlSessionStore(home / "sessions"))
        task_registry = RunTaskRegistry()
        token_registry = RunTokenRegistry()

        bot_repo = BotRepository(db)
        session_repo = SessionRepository(db)
        run_repo = RunRepository(db)
        dispatch_repo = SwarmDispatchRepository(db)
        msg_repo = BotMessageRepository(db)

        coord_bot = await bot_repo.create(name="coordinator", default_harness_id="claude")
        worker_bot = await bot_repo.create(name="worker", default_harness_id="claude")
        coord_session = await session_repo.create(session_kind="home", bot_id=coord_bot.id, harness_id="claude")
        worker_session = await session_repo.create(session_kind="home", bot_id=worker_bot.id, harness_id="claude")
        await journal.init_session(coord_session.id, cwd=str(workspace_dir), agent=coord_bot.id, model="claude")
        await journal.init_session(worker_session.id, cwd=str(workspace_dir), agent=worker_bot.id, model="claude")

        fake_claude_script = _make_claude_e2e_script(
            tmp_path / "fake_claude_e2e.py",
            env_dump_dir=env_dump_dir,
            python_exe=sys.executable,
        )
        claude_harness = ClaudeHarness(
            binary=str(fake_claude_script),
            credential_filter=CredentialFilter(
                denied_values=frozenset({SECRET_LF_SK, SECRET_LF_PK, SECRET_API_TOKEN, SECRET_HOST_RUN_TOKEN})
            ),
            redactor=redactor,
            concurrency_gate=HarnessConcurrencyGate("claude", max_concurrency=4, stagger_seconds=0.0),
        )

        # 启动真实本地 Internal Agent Bridge（回环 127.0.0.1），供 fake claude 子进程调用 `ello swarm spawn`
        bridge_deps = InternalBridgeDependencies(
            token_registry=token_registry,
            redactor=redactor,
        )
        bridge_app = create_internal_bridge_app(bridge_deps)
        bridge_server = LocalInternalBridgeServer(bridge_app, host="127.0.0.1", port=0)
        bridge_url = await bridge_server.start()

        inbox = InboxService(db, hub=hub)
        runner = _ClaudeBridgeRunner(
            claude=claude_harness,
            bridge_url=bridge_url,
            token_registry=token_registry,
            base_env=lf_env,
            inbox=inbox,
            trigger_approval_for_bot=coord_bot.id,
        )
        scheduler = RunScheduler(
            db=db,
            journal=journal,
            runner=runner,
            realtime=hub,
            task_registry=task_registry,
            tracing=tracing,
        )
        # 绑定 InboxService -> RunScheduler 审批 Span 事件观察者
        inbox_with_trace = InboxService(db, hub=hub, trace_observer=scheduler)
        runner.set_inbox(inbox_with_trace)

        swarm_service = SwarmService(db=db, scheduler=scheduler, realtime=hub)
        mailbox_service = MailboxService(db=db, scheduler=scheduler, realtime=hub)
        bridge_deps.swarm_port = swarm_service
        bridge_deps.mailbox_port = mailbox_service

        # 挂载 swarm/mail 内部路由（因初始构造时尚未挂载）
        mount_swarm_internal_routers(bridge_app)

        # 控制面 HTTP 应用：TraceContextMiddleware + 触发入口 + Observability Scores API
        scores_client = LangfuseScoresClient(
            base_url=mock_lf.base_url,
            public_key=SECRET_LF_PK,
            secret_key=SECRET_LF_SK,
            redactor=redactor,
        )
        from tests.runtime_helpers import mount_test_runtime

        audit_store = RunScoreAuditStore()
        api_app = FastAPI()
        api_app.add_middleware(TraceContextMiddleware)

        async def _resolve_run_trace(rid: str) -> str | None:
            row = await run_repo.get(rid)
            return row.trace_id if row is not None else None

        @api_app.post("/v1/e2e/trigger")
        async def _trigger_main_run() -> dict[str, str]:
            sub = await scheduler.submit_message(
                coord_session.id,
                RunInputItem(input_id="inp_e2e_root", text="SPAWN_WORKER please"),
                trigger_kind="user",
            )
            assert sub.run_id is not None
            return {"run_id": sub.run_id}

        register_exception_handlers(api_app)
        mount_test_runtime(
            api_app,
            token=SECRET_API_TOKEN.encode(),
            tracing_config=tracing_cfg,
            tracing_export_health=export_health,
            langfuse_scores_client=scores_client,
            score_audit_store=audit_store,
            run_trace_resolver=_resolve_run_trace,
            redactor=redactor,
            environ=lf_env,
        )
        api_app.include_router(observability_router, prefix="/v1")

        try:
            async with httpx.AsyncClient(
                transport=httpx.ASGITransport(app=api_app),
                base_url="http://testserver",
            ) as client:
                # 1. HTTP 入站触发主 Bot Run（带 W3C traceparent + tracestate，回传 x-trace-id）
                inbound_w3c = new_trace_context(tracestate="ello=e2e-root")
                resp = await client.post(
                    "/v1/e2e/trigger",
                    headers={
                        "traceparent": inbound_w3c.traceparent,
                        "tracestate": "ello=e2e-root",
                    },
                )
                assert resp.status_code == 200
                http_trace_id = resp.headers["x-trace-id"]
                http_traceparent = resp.headers["traceparent"]
                http_ctx = parse_traceparent_strict(http_traceparent)
                assert http_trace_id == inbound_w3c.trace_id
                assert http_ctx.trace_id == http_trace_id
                assert len(http_trace_id) == 32
                main_run_id = str(resp.json()["run_id"])

                # 2. 等待主 Bot Run 与子 Worker Bot Run 全部完成（ScopedBotRouter 会为子 Worker 创建独立 Swarm 会话）
                terminal_runs = await _wait_for_bot_runs_terminal(
                    db,
                    bot_ids=(coord_bot.id, worker_bot.id),
                )
                main_run = terminal_runs[coord_bot.id]
                child_run = terminal_runs[worker_bot.id]
                child_session_id = child_run.session_id
                assert main_run.id == main_run_id
                assert main_run.status == "completed"
                assert child_run.status == "completed"

                # 3. 校验 SQLite runs.trace_id / parent_span_id 精准落库
                assert main_run.trace_id == http_trace_id
                assert main_run.parent_span_id == http_ctx.span_id
                assert child_run.trace_id == http_trace_id
                assert child_run.parent_span_id is not None

                # 校验 swarm_dispatches 与 bot_messages 持久化了同根 W3C traceparent
                child_dispatches = await dispatch_repo.list_by_session(child_session_id)
                assert len(child_dispatches) == 1
                dispatch_row = child_dispatches[0]
                assert dispatch_row.traceparent is not None
                dispatch_w3c = parse_traceparent_strict(dispatch_row.traceparent, tracestate=dispatch_row.tracestate)
                assert dispatch_w3c.trace_id == http_trace_id
                assert dispatch_w3c.span_id == child_run.parent_span_id
                assert dispatch_w3c.tracestate == "ello=e2e-root"

                worker_msgs = await msg_repo.list_inbox(
                    to_session_id=child_session_id,
                    to_bot_id=worker_bot.id,
                    statuses=("pending", "delivered", "consumed"),
                )
                assert len(worker_msgs) >= 1
                assert worker_msgs[0].traceparent == dispatch_row.traceparent
                swarm_id = worker_msgs[0].swarm_id

                # 4. POST /v1/runs/{run_id}/score 回传评分（自动查库取 trace_id 并上报 Mock Langfuse）
                score_resp = await client.post(
                    f"/v1/runs/{main_run_id}/score",
                    headers={"Authorization": f"Bearer {SECRET_API_TOKEN}"},
                    json={
                        "name": "user_feedback",
                        "value": 1.0,
                        "comment": f"great run (should redact {SECRET_LF_SK} {SECRET_API_TOKEN})",
                        "source": "user",
                    },
                )
                assert score_resp.status_code == 200
                score_body = score_resp.json()
                assert score_body["trace_id"] == http_trace_id
                assert score_body["recorded_locally"] is True
                assert score_body["langfuse_forwarded"] is True
                assert score_body["langfuse_error"] is None
        finally:
            await tracing.aclose()
            await scores_client.aclose()
            await bridge_server.stop()
            mailbox_service.close()
            inbox_with_trace.close()
            await hub.close()
            await db.close()

        # ==================== 5 大显式端到端断言 ====================
        # 断言 2：OTLP HTTP 请求头包含 x-langfuse-ingestion-version: 4
        assert len(mock_lf.capture.otlp_headers) >= 1
        assert all(
            hdr.get(LANGFUSE_INGESTION_HEADER) == LANGFUSE_INGESTION_VERSION for hdr in mock_lf.capture.otlp_headers
        )

        # 断言 1：整条链路所有 Span 共享同一个根 trace_id，父子 parent_span_id 链完整连通无断链
        exported_spans = list(mock_lf.capture.spans)
        assert len(exported_spans) >= 6  # main(run+llm+tool) + child(run+llm+tool)
        assert all(span.trace_id == http_trace_id for span in exported_spans)

        spans_by_id = {span.span_id: span for span in exported_spans}
        run_spans = [s for s in exported_spans if s.name == SPAN_HARNESS_RUN]
        llm_spans = [s for s in exported_spans if s.name == SPAN_LLM_REQUEST]
        tool_spans = [s for s in exported_spans if s.name == SPAN_HARNESS_TOOL]
        assert len(run_spans) == 2
        assert len(llm_spans) >= 2
        assert len(tool_spans) >= 2

        main_run_span = next(s for s in run_spans if s.attributes.get("ello.run_id") == main_run.id)
        child_run_span = next(s for s in run_spans if s.attributes.get("ello.run_id") == child_run.id)

        # 父子链完整连通校验：主 Run 挂在 HTTP 入站 span 下，其余所有子 Span 的 parent_span_id 均命中已导出 Span
        assert main_run_span.parent_span_id == http_ctx.span_id
        assert child_run_span.parent_span_id == main_run_span.span_id
        for span in exported_spans:
            if span.span_id == main_run_span.span_id:
                continue
            assert span.parent_span_id in spans_by_id, f"Broken parent_span_id chain on {span.name}"

        # 校验 llm.request 真实耗时 > 0、completion_start_time、缓存 Token 与 usage_details/cost_details
        for llm_span in llm_spans:
            assert llm_span.attributes[ATTR_LANGFUSE_OBSERVATION_TYPE] == "generation"
            duration_ms = llm_span.attributes.get(ATTR_LLM_DURATION_MS)
            assert isinstance(duration_ms, float) and duration_ms > 0.0
            completion_start = llm_span.attributes.get(ATTR_LANGFUSE_COMPLETION_START_TIME)
            assert isinstance(completion_start, str) and completion_start.endswith("Z")
            assert int(str(llm_span.attributes.get(ATTR_GEN_AI_CACHE_READ_INPUT_TOKENS, 0))) > 0
            assert int(str(llm_span.attributes.get(ATTR_GEN_AI_CACHE_CREATION_INPUT_TOKENS, 0))) > 0
            usage_details = json.loads(str(llm_span.attributes[ATTR_LANGFUSE_USAGE_DETAILS]))
            cost_details = json.loads(str(llm_span.attributes[ATTR_LANGFUSE_COST_DETAILS]))
            assert usage_details["cached"] > 0
            assert usage_details["total"] > 0
            assert cost_details["total"] > 0

        # 校验子 Worker Run 与工具 Span 携带 swarm:<swarm_id> 标签及全量元数据
        swarm_tag = f"swarm:{swarm_id}"
        child_tags = child_run_span.attributes.get(ATTR_LANGFUSE_TAGS)
        assert isinstance(child_tags, list) and swarm_tag in child_tags
        assert child_run_span.attributes.get(ATTR_LANGFUSE_METADATA_SWARM_ID) == swarm_id
        assert child_run_span.attributes.get(ATTR_LANGFUSE_METADATA_DISPATCH_ID) == dispatch_row.id
        assert child_run_span.attributes.get(ATTR_LANGFUSE_METADATA_BOT_ID) == worker_bot.id
        assert child_run_span.attributes.get(ATTR_LANGFUSE_METADATA_HARNESS) == "claude"

        child_tool_spans = [s for s in tool_spans if s.parent_span_id == child_run_span.span_id]
        assert len(child_tool_spans) == 1
        child_tool_tags = child_tool_spans[0].attributes.get(ATTR_LANGFUSE_TAGS)
        assert isinstance(child_tool_tags, list) and swarm_tag in child_tool_tags
        assert child_tool_spans[0].attributes.get(ATTR_LANGFUSE_METADATA_SWARM_ID) == swarm_id

        # 校验 Inbox 审批挂起事件（approval.requested / approval.answered）完整挂载在主 Run Span 上
        main_event_names = [name for name, _ in main_run_span.events]
        assert EVENT_APPROVAL_REQUESTED in main_event_names
        assert EVENT_APPROVAL_ANSWERED in main_event_names

        # 校验 Mock Langfuse Scores 收到匹配 trace_id
        assert len(mock_lf.capture.score_payloads) == 1
        assert mock_lf.capture.score_payloads[0]["traceId"] == http_trace_id
        assert mock_lf.capture.score_payloads[0]["name"] == "user_feedback"

        # 断言 3：Loguru 捕获日志自动包含匹配的 trace_id/span_id/run_id/session_id/bot_id
        log_lines = [line for line in log_buf.getvalue().splitlines() if line.strip()]
        log_extras = [json.loads(line)["record"]["extra"] for line in log_lines]
        correlated = [
            ex
            for ex in log_extras
            if ex.get("trace_id") == http_trace_id
            and ex.get("span_id")
            and ex.get("run_id") in {main_run.id, child_run.id}
            and ex.get("session_id") in {coord_session.id, child_session_id}
            and ex.get("bot_id") in {coord_bot.id, worker_bot.id}
        ]
        assert len(correlated) >= 1

        # 断言 4：全部导出 Span、日志、Scores 与子进程环境中 4 类密钥严格 0 泄漏
        # 4a. 子进程环境断言：LANGFUSE_SECRET_KEY / LANGFUSE_PUBLIC_KEY / ELLO_API_TOKEN 绝对不存在，
        #     且 TRACEPARENT / TRACESTATE 精准透传
        for run_id_check in (main_run.id, child_run.id):
            snap = json.loads((env_dump_dir / f"env_{run_id_check}.json").read_text(encoding="utf-8"))
            assert snap["has_lf_sk"] is False
            assert snap["has_lf_pk"] is False
            assert snap["has_api_token"] is False
            assert parse_traceparent_strict(snap["TRACEPARENT"]).trace_id == http_trace_id
            assert snap["TRACESTATE"] == "ello=e2e-root"

        # 4b. 全部 OTLP 原始字节、日志文本、Scores 原始字节中 0 泄漏（含所有签发过的单 Run Token）
        #     注意：OTLP HTTP 头中的 Authorization: Basic 是合法的 Langfuse 鉴权头，此处严格检查载荷与日志本身
        all_secrets = [SECRET_LF_SK, SECRET_LF_PK, SECRET_API_TOKEN, SECRET_HOST_RUN_TOKEN, *runner.issued_run_tokens]
        otlp_payload_text = b"".join(mock_lf.capture.otlp_raw_bodies).decode("latin-1")
        score_payload_text = b"".join(mock_lf.capture.score_raw_bodies).decode("utf-8")
        full_logs_text = log_buf.getvalue()
        for secret in all_secrets:
            assert secret not in otlp_payload_text, f"Secret leaked into OTLP span payload: {secret[:8]}"
            assert secret not in score_payload_text, f"Secret leaked into Langfuse scores payload: {secret[:8]}"
            assert secret not in full_logs_text, f"Secret leaked into Loguru logs: {secret[:8]}"


async def test_all_four_harnesses_inject_trace_env_and_stream_spans(tmp_path: Path) -> None:
    """验证 Codex / Agy / Native / CredentialFilter 的 W3C 环境透传、零泄漏及流式 LLM/Tool Span 桥接。"""
    # 1. CredentialFilter 放行 TRACEPARENT/TRACESTATE，严格阻断 4 类凭据（含白名单模式与 explicit_overrides）
    parent_env = {
        "PATH": os.environ.get("PATH", ""),
        "TRACEPARENT": "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
        "TRACESTATE": "ello=allow",
        "LANGFUSE_SECRET_KEY": SECRET_LF_SK,
        "LANGFUSE_PUBLIC_KEY": SECRET_LF_PK,
        "ELLO_API_TOKEN": SECRET_API_TOKEN,
        "ELLO_RUN_TOKEN": SECRET_HOST_RUN_TOKEN,
    }
    strict_filter = CredentialFilter(
        allow_names=frozenset({"PATH"}),
        denied_values=frozenset({SECRET_LF_SK, SECRET_LF_PK, SECRET_API_TOKEN, SECRET_HOST_RUN_TOKEN}),
    )
    sanitized = strict_filter.sanitize(
        parent_env,
        explicit_overrides={
            "LANGFUSE_SECRET_KEY": SECRET_LF_SK,
            "LANGFUSE_PUBLIC_KEY": SECRET_LF_PK,
            "ELLO_API_TOKEN": SECRET_API_TOKEN,
        },
    )
    assert sanitized["TRACEPARENT"] == parent_env["TRACEPARENT"]
    assert sanitized["TRACESTATE"] == "ello=allow"
    for forbidden in ("LANGFUSE_SECRET_KEY", "LANGFUSE_PUBLIC_KEY", "ELLO_API_TOKEN", "ELLO_RUN_TOKEN"):
        assert forbidden not in sanitized

    exporter = InMemorySpanExporter()
    tracing = Tracing(exporter, content="metadata", batch=False)
    root_w3c = new_trace_context(tracestate="ello=four-harnesses")

    # 2. CodexHarness（app-server 主轨）
    codex_script = _write_exec_script(
        tmp_path / "fake_codex.py",
        """
import json, os, sys, time
assert os.environ.get("TRACEPARENT", "").startswith("00-")
assert os.environ.get("TRACESTATE") == "ello=four-harnesses"
assert "LANGFUSE_SECRET_KEY" not in os.environ
assert "ELLO_RUN_TOKEN" not in os.environ
def emit(obj):
    print(json.dumps(obj), flush=True)
for raw in sys.stdin:
    msg = json.loads(raw)
    method = msg.get("method")
    req_id = msg.get("id")
    if method == "initialize":
        emit({"jsonrpc": "2.0", "id": req_id, "result": {"serverInfo": {"name": "codex"}}})
    elif method == "thread/start":
        emit({"jsonrpc": "2.0", "id": req_id, "result": {"threadId": "thr_codex_1"}})
    elif method == "turn/start":
        emit({"jsonrpc": "2.0", "id": req_id, "result": {"turnId": "turn_1"}})
        time.sleep(0.01)
        emit({"jsonrpc": "2.0", "method": "item/agentMessage/delta", "params": {"delta": "codex hi"}})
        emit({"jsonrpc": "2.0", "method": "item/toolCall/started", "params": {"callId": "cx_c1", "name": "shell"}})
        time.sleep(0.01)
        emit({
            "jsonrpc": "2.0",
            "method": "item/toolCall/completed",
            "params": {"callId": "cx_c1", "name": "shell", "output": "ok"},
        })
        emit({
            "jsonrpc": "2.0",
            "method": "turn/completed",
            "params": {
                "output": "codex hi",
                "usage": {"input_tokens": 2000, "output_tokens": 200, "cached_input_tokens": 1000},
            },
        })
        break
""",
    )
    codex = CodexHarness(
        binary=str(codex_script),
        prefer_app_server=True,
        concurrency_gate=HarnessConcurrencyGate("codex", max_concurrency=2, stagger_seconds=0.0),
        tracing=tracing,
    )
    with trace_context_scope(root_w3c):
        cx_handle = await codex.start(
            HarnessRunRequest(
                run_id="run_codex_obs",
                session_id="ses_codex_obs",
                bot_id="bot_codex",
                boundary=ExecutionBoundary(cwd=tmp_path, env=parent_env),
                agent_spec=AgentSpec(name="codex-bot", prompt="hi", model="gpt-5.3-codex"),
                inputs=(RunInput(input_id="i1", content="hello codex"),),
                model="gpt-5.3-codex",
            )
        )
        cx_res = await cx_handle.wait()
        assert cx_res.status == "completed"

    # 3. AgyHarness
    agy_script = _write_exec_script(
        tmp_path / "fake_agy.py",
        """
import json, os, sys, time
assert os.environ.get("TRACEPARENT", "").startswith("00-")
assert os.environ.get("TRACESTATE") == "ello=four-harnesses"
assert "LANGFUSE_SECRET_KEY" not in os.environ
assert "ELLO_RUN_TOKEN" not in os.environ
def emit(obj):
    print(json.dumps(obj), flush=True)
_ = sys.stdin.readline()
time.sleep(0.01)
emit({"event": "step_update", "conversation_id": "agy_conv_1", "step": {"type": "text", "delta": "agy hi"}})
emit({"event": "step_update", "step": {"type": "tool_call", "call_id": "ag_c1", "name": "grep"}})
time.sleep(0.01)
emit({"event": "step_update", "step": {"type": "tool_result", "call_id": "ag_c1", "name": "grep", "output": "ok"}})
emit({
    "event": "result",
    "content": "agy hi",
    "usage": {"input_tokens": 1500, "output_tokens": 150, "cache_read_tokens": 500},
})
""",
    )
    agy = AgyHarness(
        binary=str(agy_script),
        concurrency_gate=HarnessConcurrencyGate("agy", max_concurrency=2, stagger_seconds=0.0),
        tracing=tracing,
    )
    with trace_context_scope(root_w3c):
        ag_handle = await agy.start(
            HarnessRunRequest(
                run_id="run_agy_obs",
                session_id="ses_agy_obs",
                bot_id="bot_agy",
                boundary=ExecutionBoundary(cwd=tmp_path, env=parent_env),
                agent_spec=AgentSpec(name="agy-bot", prompt="hi", model="gemini-3-pro"),
                inputs=(RunInput(input_id="i2", content="hello agy"),),
                model="gemini-3-pro",
            )
        )
        ag_res = await ag_handle.wait()
        assert ag_res.status == "completed"

    # 4. NativeHarness（纯进程内内核 + 工具调用 + Tracing 观察者）
    class _PingArgs(BaseModel):
        msg: str

    class _PingTool(Tool[_PingArgs, str]):
        name = "ping_tool"
        description = "Echoes message"
        args_type = _PingArgs

        async def call(self, args: _PingArgs, ctx: ToolContext) -> str:
            return f"pong:{args.msg}"

    store = JsonlSessionStoreV4(tmp_path / "native_sessions")
    pool = ModelClientPool()
    native = NativeHarness(
        model_resolver=_build_native_resolver(),
        session_store=store,
        client_pool=pool,
        extra_tools=(_PingTool(),),
        tracing=tracing,
    )
    with trace_context_scope(root_w3c):
        native_req = HarnessRunRequest(
            run_id="run_native_obs",
            session_id=new_v4_session_id(),
            bot_id="bot_native",
            boundary=ExecutionBoundary(cwd=tmp_path, env=parent_env),
            agent_spec=AgentSpec(name="native-bot", prompt="hi", model="gpt-5.4"),
            inputs=(RunInput(input_id="i3", content="hello native"),),
            model="gpt-5.4",
        )
        built_native_env = native.build_env(native_req)
        assert built_native_env["TRACEPARENT"] == root_w3c.traceparent
        assert built_native_env["TRACESTATE"] == "ello=four-harnesses"
        assert "LANGFUSE_SECRET_KEY" not in built_native_env
        assert "ELLO_RUN_TOKEN" not in built_native_env

        nat_handle = await native.start(native_req)
        nat_res = await nat_handle.wait()
        assert nat_res.status == "completed"
        assert nat_res.output == "native done"
    await native.aclose()
    await tracing.aclose()

    finished = exporter.get_finished_spans()
    assert all(format(s.context.trace_id, "032x") == root_w3c.trace_id for s in finished if s.context is not None)
    harnesses_seen = {str((s.attributes or {}).get("ello.harness")) for s in finished if s.name == SPAN_HARNESS_RUN}
    assert harnesses_seen == {"codex", "agy", "native"}
    tool_names_seen = {
        str((s.attributes or {}).get("gen_ai.tool.name")) for s in finished if s.name == SPAN_HARNESS_TOOL
    }
    assert {"shell", "grep", "ping_tool"}.issubset(tool_names_seen)
    llm_spans = [s for s in finished if s.name == SPAN_LLM_REQUEST]
    assert len(llm_spans) >= 4
    for span in llm_spans:
        attrs = span.attributes or {}
        assert float(cast(float, attrs[ATTR_LLM_DURATION_MS])) > 0.0
        assert isinstance(attrs.get(ATTR_LANGFUSE_COMPLETION_START_TIME), str)


def _queued_native_completion(turns: Sequence[Sequence[JsonObject]]) -> Any:
    queue = list(turns)

    async def _complete(**_kwargs: Any) -> AsyncGenerator[StreamEvent | JsonObject]:
        current = queue.pop(0)
        await asyncio.sleep(0.005)
        for item in current:
            yield item

    return _complete


def _build_native_resolver() -> StaticResolver:
    """构造满足 `ModelResolver` 协议的离线双轮模型（首轮调 `ping_tool`，次轮返回文本），全程严格类型校验。"""
    turns: list[list[JsonObject]] = [
        [
            {"type": "response.output_text.delta", "delta": "calling ping", "output_index": 0},
            {
                "type": "response.completed",
                "response": {
                    "id": "resp_tool_1",
                    "model": "gpt-5.4",
                    "output": [
                        {
                            "type": "function_call",
                            "call_id": "nat_c1",
                            "name": "ping_tool",
                            "arguments": '{"msg":"hi"}',
                        }
                    ],
                    "usage": {
                        "input_tokens": 1000,
                        "output_tokens": 50,
                        "input_tokens_details": {"cached_tokens": 400},
                    },
                },
            },
        ],
        [
            {"type": "response.output_text.delta", "delta": "native done", "output_index": 0},
            {
                "type": "response.completed",
                "response": {
                    "id": "resp_text_2",
                    "model": "gpt-5.4",
                    "output": [
                        {
                            "type": "message",
                            "role": "assistant",
                            "status": "completed",
                            "content": [{"type": "output_text", "text": "native done"}],
                        }
                    ],
                    "usage": {
                        "input_tokens": 1200,
                        "output_tokens": 80,
                        "input_tokens_details": {"cached_tokens": 600},
                    },
                },
            },
        ],
    ]
    resolved = ResolvedModel(
        params={"model": "gpt-5.4", "base_url": "https://example.invalid/v1"},
        context_window=200_000,
        completion=_queued_native_completion(turns),
    )
    return StaticResolver(resolved)


class _MailboxScenarioRunner:
    """配合 Mailbox 热路径、PromptCacheBreak 与 Workflow 验证的双 Bot 模拟 Runner。"""

    def __init__(
        self,
        *,
        bot_a_id: str,
        ses_a_id: str,
        bot_b_id: str,
        ses_b_id: str,
        mailbox_holder: list[MailboxService],
    ) -> None:
        self._bot_a_id = bot_a_id
        self._ses_a_id = ses_a_id
        self._bot_b_id = bot_b_id
        self._ses_b_id = ses_b_id
        self._mailbox_holder = mailbox_holder
        self._alpha_turns = 0

    def capabilities(self, harness_id: str) -> HarnessCapabilitiesView:
        return HarnessCapabilitiesView(live_steer=True)

    async def _run_alpha(self, run_id: str) -> HarnessRunOutcome:
        self._alpha_turns += 1
        if self._alpha_turns == 1:
            mb = self._mailbox_holder[0]
            ask_res = await mb.ask_peer(
                from_bot_id=self._bot_a_id,
                from_session_id=self._ses_a_id,
                to="@beta",
                question="Need schema review",
                wait=True,
                timeout_seconds=5.0,
                caller_run_id=run_id,
            )
            assert ask_res.status == "replied"
            assert ask_res.wake_mode == "hot"
            return HarnessRunOutcome(
                status="completed",
                assistant_text="turn1 ok",
                usage=HarnessUsage(prompt_tokens=10_000, completion_tokens=200, cache_read_tokens=8_000),
            )
        return HarnessRunOutcome(
            status="completed",
            assistant_text="turn2 ok",
            usage=HarnessUsage(prompt_tokens=12_000, completion_tokens=200, cache_read_tokens=0),
        )

    async def _run_beta(self, session_id: str) -> HarnessRunOutcome:
        mb = self._mailbox_holder[0]
        inbox_msgs = await mb.read_inbox(session_id=session_id, bot_id=self._bot_b_id)
        for msg in inbox_msgs:
            if msg.kind == "question":
                await mb.reply_message(
                    from_bot_id=self._bot_b_id,
                    from_session_id=session_id,
                    reply_to_msg_id=msg.id,
                    body="Schema looks good",
                )
        return HarnessRunOutcome(status="completed", assistant_text="beta replied")

    async def start(self, request: HarnessExecutionRequest, ctx: RunExecutionContext) -> HarnessRunHandle:
        coro = (
            self._run_alpha(request.run_id) if request.bot_id == self._bot_a_id else self._run_beta(request.session_id)
        )
        task = asyncio.create_task(coro)

        class _H:
            @property
            def pid(self) -> int | None:
                return None

            async def wait(self) -> HarnessRunOutcome:
                return await task

            async def steer(self, item: RunInputItem) -> bool:
                return False

            async def cancel(self) -> None:
                task.cancel()

            async def force_kill(self) -> None:
                task.cancel()

        return _H()


async def _wait_for_run_completed(repo: RunRepository, run_id: str, *, timeout: float = 5.0) -> None:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        row = await repo.get(run_id)
        if row is not None and row.status == "completed":
            return
        await asyncio.sleep(0.02)
    raise TimeoutError(f"Run {run_id} did not complete in {timeout}s")


def _assert_mailbox_cache_and_workflow_spans(
    spans: Sequence[ReadableSpan],
    *,
    run1_id: str,
    run2_id: str,
    wf_trace_id: str,
) -> None:
    alpha_t1_span = next(
        s for s in spans if s.name == SPAN_HARNESS_RUN and (s.attributes or {}).get("ello.run_id") == run1_id
    )
    alpha_t1_events = [ev.name for ev in alpha_t1_span.events]
    assert EVENT_MAILBOX_WAITING in alpha_t1_events
    assert EVENT_MAILBOX_RESUMED in alpha_t1_events

    alpha_t2_span = next(
        s for s in spans if s.name == SPAN_HARNESS_RUN and (s.attributes or {}).get("ello.run_id") == run2_id
    )
    assert any(ev.name == EVENT_PROMPT_CACHE_BREAK for ev in alpha_t2_span.events)

    wf_spans = [s for s in spans if s.name == SPAN_WORKFLOW_RUN]
    assert len(wf_spans) == 1
    wf_span = wf_spans[0]
    assert wf_span.context is not None
    assert format(wf_span.context.trace_id, "032x") == wf_trace_id
    wf_child_runs = [
        s
        for s in spans
        if s.name == SPAN_HARNESS_RUN and s.context is not None and format(s.context.trace_id, "032x") == wf_trace_id
    ]
    assert len(wf_child_runs) == 1
    assert wf_child_runs[0].parent is not None
    assert wf_child_runs[0].parent.span_id == wf_span.context.span_id


async def test_mailbox_waiting_for_peer_prompt_cache_break_and_workflow_trace_tree(tmp_path: Path) -> None:
    """验证 Mailbox `waiting_for_peer` 事件 + 跨 Bot 透传、`PromptCacheBreak` 与 `WorkflowEngine` 单根 Trace 树。"""
    home = tmp_path / "ello_mb_wf"
    db = Database(home)
    await db.init()
    hub = RealtimeHub()
    journal = SessionJournal(db, DagJsonlSessionStore(home / "sessions"))
    task_registry = RunTaskRegistry()

    exporter = InMemorySpanExporter()
    tracing = Tracing(exporter, content="metadata", batch=False)

    bot_repo = BotRepository(db)
    session_repo = SessionRepository(db)
    run_repo = RunRepository(db)
    bot_a = await bot_repo.create(name="alpha", default_harness_id="native")
    bot_b = await bot_repo.create(name="beta", default_harness_id="native")
    ses_a = await session_repo.create(session_kind="home", bot_id=bot_a.id, harness_id="native")
    ses_b = await session_repo.create(session_kind="home", bot_id=bot_b.id, harness_id="native")
    await journal.init_session(ses_a.id, cwd=str(tmp_path), agent=bot_a.id, model="native")
    await journal.init_session(ses_b.id, cwd=str(tmp_path), agent=bot_b.id, model="native")

    mailbox_holder: list[MailboxService] = []
    runner = _MailboxScenarioRunner(
        bot_a_id=bot_a.id,
        ses_a_id=ses_a.id,
        bot_b_id=bot_b.id,
        ses_b_id=ses_b.id,
        mailbox_holder=mailbox_holder,
    )
    scheduler = RunScheduler(
        db=db,
        journal=journal,
        runner=runner,
        realtime=hub,
        task_registry=task_registry,
        tracing=tracing,
    )
    mailbox = MailboxService(db=db, scheduler=scheduler, realtime=hub)
    mailbox_holder.append(mailbox)

    try:
        # 1. Alpha 首轮（触发 mailbox.waiting / mailbox.resumed + 跨 Bot mailbox_wake 同根 trace_id）
        root_ctx = new_trace_context(tracestate="ello=mailbox-e2e")
        with trace_context_scope(root_ctx):
            sub1 = await scheduler.submit_message(ses_a.id, RunInputItem(input_id="mb_i1", text="start"))
            assert sub1.run_id is not None
        runs_t1 = await _wait_for_bot_runs_terminal(db, bot_ids=(bot_a.id, bot_b.id))
        assert runs_t1[bot_a.id].trace_id == root_ctx.trace_id
        assert runs_t1[bot_b.id].trace_id == root_ctx.trace_id

        # 2. Alpha 次轮（触发 PromptCacheBreak 事件）
        with trace_context_scope(root_ctx):
            sub2 = await scheduler.submit_message(ses_a.id, RunInputItem(input_id="mb_i2", text="next turn"))
            assert sub2.run_id is not None
        await _wait_for_run_completed(run_repo, sub2.run_id)

        # 3. WorkflowEngine -> SchedulerWorkflowExecutor -> RunScheduler 完整单根 Trace
        wf_executor = SchedulerWorkflowExecutor(db=db, scheduler=scheduler, journal=journal)
        wf_engine = WorkflowEngine(
            db=db,
            executor=wf_executor,
            realtime=hub,
            task_registry=task_registry,
            tracing=tracing,
        )
        wf = await wf_engine.create_workflow(
            CreateWorkflowInput(
                name="Trace Audit Workflow",
                bot_id=bot_b.id,
                trigger_kind="manual",
                prompt="Run nightly trace audit",
            )
        )
        wf_root = new_trace_context(tracestate="ello=wf-e2e")
        with trace_context_scope(wf_root):
            trig = await wf_engine.trigger_workflow(wf.id, source="manual")
            assert trig.accepted is True
        await wf_engine.wait_idle(timeout=5.0)
    finally:
        await tracing.aclose()
        mailbox.close()
        await hub.close()
        await db.close()

    _assert_mailbox_cache_and_workflow_spans(
        exporter.get_finished_spans(),
        run1_id=sub1.run_id,
        run2_id=sub2.run_id,
        wf_trace_id=wf_root.trace_id,
    )


def test_exporter_none_zero_otel_sdk_import_in_fresh_subprocess(tmp_path: Path) -> None:
    """`[tracing] exporter = "none"` 时独立子进程导入全部主链路模块，断言零 `opentelemetry.sdk` 导入。"""
    probe = f"""
import sys
from pathlib import Path
from ello.config import TracingConfig
from ello.tracing import build_tracing
from ello.observability import log_context_scope, install_loguru_trace_patcher
from ello.services.runs import RunScheduler
from ello.services.inbox import InboxService
from ello.services.swarm import SwarmService, MailboxService
from ello.services.harness import ClaudeHarness, CodexHarness, AgyHarness, NativeHarness, CredentialFilter
from ello.services.workflows import WorkflowEngine, SchedulerWorkflowExecutor
from ello.api.internal import create_internal_bridge_app
from ello.api.v1.observability import router as observability_router
from ello.middleware.trace_context import TraceContextMiddleware
from ello.cli.agent_cli import InternalBridgeClient
from ello.cli.swarm_cli import swarm_app, mail_app

res = build_tracing(TracingConfig(exporter="none"), traces_dir=Path({str(tmp_path)!r}))
assert res is None
sdk_mods = [name for name in sys.modules if name == "opentelemetry.sdk" or name.startswith("opentelemetry.sdk.")]
assert sdk_mods == [], f"Unexpected opentelemetry.sdk imports: {{sdk_mods}}"
print("ZERO_OTEL_SDK_OK")
"""
    proc = subprocess.run(  # noqa: S603
        [sys.executable, "-c", probe],
        capture_output=True,
        text=True,
        check=False,
    )
    assert proc.returncode == 0, f"Subprocess failed:\nSTDOUT={proc.stdout}\nSTDERR={proc.stderr}"
    assert "ZERO_OTEL_SDK_OK" in proc.stdout


def _open_failure_endpoint(
    failure_mode: Literal["refused", "error_500", "slow_timeout"],
) -> tuple[str, MockLangfuseServer | None]:
    if failure_mode == "refused":
        return f"http://127.0.0.1:{_unused_loopback_port()}", None
    if failure_mode == "error_500":
        server = MockLangfuseServer(mode="error_500")
        server.__enter__()
        return server.base_url, server
    server = MockLangfuseServer(mode="slow", slow_delay_seconds=0.35)
    server.__enter__()
    return server.base_url, server


class _FastOkRunner:
    def capabilities(self, harness_id: str) -> HarnessCapabilitiesView:
        return HarnessCapabilitiesView()

    async def start(self, request: HarnessExecutionRequest, ctx: RunExecutionContext) -> HarnessRunHandle:
        class _H:
            @property
            def pid(self) -> int | None:
                return None

            async def wait(self) -> HarnessRunOutcome:
                return HarnessRunOutcome(status="completed", assistant_text="main flow unaffected")

            async def steer(self, item: RunInputItem) -> bool:
                return False

            async def cancel(self) -> None:
                return None

            async def force_kill(self) -> None:
                return None

        return _H()


async def _assert_score_degradation(
    *,
    base_url: str,
    run_id: str,
    trace_id: str | None,
    failure_mode: Literal["refused", "error_500", "slow_timeout"],
    health: TracingExportHealth,
    redactor: SecretRedactor,
) -> None:
    scores_client = LangfuseScoresClient(
        base_url=base_url,
        public_key=SECRET_LF_PK,
        secret_key=SECRET_LF_SK,
        timeout=0.15 if failure_mode == "slow_timeout" else 1.0,
        redactor=redactor,
    )
    from tests.runtime_helpers import mount_test_runtime

    app = FastAPI()
    register_exception_handlers(app)

    def _resolve_trace(_run_id: str) -> str | None:
        return trace_id

    mount_test_runtime(
        app,
        token=SECRET_API_TOKEN.encode(),
        tracing_config=TracingConfig.model_validate(
            {"exporter": "langfuse", "langfuse": {"base_url": base_url, "public_key": SECRET_LF_PK}}
        ),
        tracing_export_health=health,
        langfuse_scores_client=scores_client,
        run_trace_resolver=_resolve_trace,
        redactor=redactor,
    )
    app.include_router(observability_router, prefix="/v1")
    try:
        async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://testserver") as client:
            score_resp = await client.post(
                f"/v1/runs/{run_id}/score",
                headers={"Authorization": f"Bearer {SECRET_API_TOKEN}"},
                json={"name": "resilience_check", "value": 1.0},
            )
        assert score_resp.status_code == 200
        score_data = score_resp.json()
        assert score_data["recorded_locally"] is True
        assert score_data["langfuse_forwarded"] is False
        assert score_data["langfuse_error"] is not None
        assert SECRET_LF_SK not in str(score_data)
    finally:
        await scores_client.aclose()


@pytest.mark.parametrize("failure_mode", ["refused", "error_500", "slow_timeout"])
async def test_langfuse_unreachable_never_blocks_main_pipeline(
    tmp_path: Path,
    failure_mode: Literal["refused", "error_500", "slow_timeout"],
) -> None:
    """Mock Langfuse 连接拒绝 / HTTP 500 / 超时时，主链路 Run 与本地 Score 记录均零阻塞正常返回。"""
    home = tmp_path / f"home_{failure_mode}"
    db = Database(home)
    await db.init()
    hub = RealtimeHub()
    journal = SessionJournal(db, DagJsonlSessionStore(home / "sessions"))
    task_registry = RunTaskRegistry()

    bot_repo = BotRepository(db)
    session_repo = SessionRepository(db)
    bot = await bot_repo.create(name=f"bot_{failure_mode}", default_harness_id="native")
    session = await session_repo.create(session_kind="home", bot_id=bot.id, harness_id="native")
    await journal.init_session(session.id, cwd=str(tmp_path), agent=bot.id, model="native")

    base_url, server_cm = _open_failure_endpoint(failure_mode)
    try:
        from ello.core.settings import LangfuseExporter
        from ello.tracing.exporters import langfuse_exporter

        health = TracingExportHealth()
        redactor = SecretRedactor(InMemorySecretRegistry([SECRET_LF_SK, SECRET_LF_PK]))
        lf_settings = LangfuseExporter.model_validate({"base_url": base_url, "public_key": SECRET_LF_PK})
        exporter = langfuse_exporter(lf_settings, SECRET_LF_SK, health=health, redactor=redactor, timeout=1)
        tracing = Tracing(exporter, content="metadata", batch=True, redactor=redactor, export_health=health)

        scheduler = RunScheduler(
            db=db,
            journal=journal,
            runner=_FastOkRunner(),
            realtime=hub,
            task_registry=task_registry,
            tracing=tracing,
        )
        t0 = time.monotonic()
        sub = await scheduler.submit_message(session.id, RunInputItem(input_id=f"inp_{failure_mode}", text="hello"))
        assert sub.run_id is not None
        runs = await _wait_for_bot_runs_terminal(db, bot_ids=(bot.id,))
        elapsed_run = time.monotonic() - t0
        assert runs[bot.id].status == "completed"
        assert runs[bot.id].trace_id is not None
        assert elapsed_run < 3.0

        await _assert_score_degradation(
            base_url=base_url,
            run_id=sub.run_id,
            trace_id=runs[bot.id].trace_id,
            failure_mode=failure_mode,
            health=health,
            redactor=redactor,
        )
        await tracing.aclose()
        if failure_mode != "slow_timeout":
            snap = health.snapshot()
            assert snap.failed_exports >= 1
            assert SECRET_LF_SK not in (snap.last_error or "")
    finally:
        if server_cm is not None:
            server_cm.__exit__(None, None, None)
        await hub.close()
        await db.close()


def test_swarm_cli_propagates_traceparent_and_tracestate_headers_from_env() -> None:
    """直接验证 `ello swarm spawn` CLI 从 `TRACEPARENT`/`TRACESTATE` 环境变量透传 HTTP 头至 Internal Bridge。"""
    captured_headers: dict[str, str] = {}

    def _handler(request: httpx.Request) -> httpx.Response:
        captured_headers.update({k.lower(): v for k, v in request.headers.items()})
        return httpx.Response(
            200,
            json={
                "ok": True,
                "swarm_id": "swm_cli_hdr",
                "items": [],
            },
        )

    from ello.cli.agent_cli import bridge_transport_override

    tp = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
    ts = "ello=cli-hop"
    runner = CliRunner()
    with bridge_transport_override(httpx.MockTransport(_handler)):
        res = runner.invoke(
            swarm_app,
            ["spawn", "--to", "@reviewer", "--title", "Trace check", "--json"],
            env={
                "ELLO_BRIDGE_URL": "http://127.0.0.1:18799",
                "ELLO_RUN_TOKEN": "tok_cli_trace_check",
                "TRACEPARENT": tp,
                "TRACESTATE": ts,
            },
        )
    assert res.exit_code == 0, res.output
    assert captured_headers["traceparent"] == tp
    assert captured_headers["tracestate"] == ts
