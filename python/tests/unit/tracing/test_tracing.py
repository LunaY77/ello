"""Trace：span 树（run → 模型请求、工具）、trace ID 与 session.id、失败与取消、content policy、文件 exporter。

模型请求经真实的 `litellm.acompletion`（`mock_response`，不联网），因此 LiteLLM 的 OpenTelemetry callback 真实运行。
"""

import asyncio
import json
import sys
from dataclasses import dataclass
from pathlib import Path

import pytest
from opentelemetry.sdk.trace import ReadableSpan
from opentelemetry.sdk.trace.export.in_memory_span_exporter import InMemorySpanExporter
from opentelemetry.trace import SpanContext

from ello.config import TracingConfig
from ello.runtime import Engine
from ello.store import file_stores
from ello.tracing import build_tracing
from ello.tracing.exporters import JsonlSpanExporter
from ello.tracing.pipeline import Tracing
from ello_agent import AgentDefinition, AgentRuntime
from ello_agent.environment import LocalEnvironment
from ello_agent.models import ResolvedModel
from ello_agent.session import SessionDeps, fixed_runtime
from tests.support import EchoTool
from tests.unit.engine.helpers import collect, run_ended

SECRET = "MARKER-user-input-7d1f"
TOOL_ARG = "MARKER-tool-arg-91ac"


@dataclass
class Replies:
    """按顺序给出的 mock 响应：文本，或 (工具名, 参数) 表示一次工具调用。"""

    items: list[str | tuple[str, str]]

    def resolve(self, ref: str) -> ResolvedModel:
        complete = self._complete if ref == "primary" else self._title
        return ResolvedModel({"model": "openai/gpt-4o-mini", "api_key": "sk-test"}, completion=complete)

    async def _title(self, **kwargs: object) -> object:
        import litellm

        return await litellm.acompletion(**kwargs, mock_response="A title")  # type: ignore[arg-type]

    async def _complete(self, **kwargs: object) -> object:
        import litellm

        reply = self.items.pop(0)
        if isinstance(reply, tuple):
            name, args = reply
            call = {"id": "c1", "type": "function", "function": {"name": name, "arguments": args}}
            message = {"role": "assistant", "content": None, "tool_calls": [call]}
            response = litellm.ModelResponse(choices=[{"message": message, "finish_reason": "tool_calls"}])
            return await litellm.acompletion(**kwargs, mock_response=response)  # type: ignore[arg-type]
        return await litellm.acompletion(**kwargs, mock_response=reply)  # type: ignore[arg-type]


class Catalog:
    def load(self, ref: str) -> AgentDefinition:
        return AgentDefinition(name="tracer-test", prompt="test", model="primary", tools=("echo",))


async def run_once(tmp_path: Path, tracing: Tracing, replies: Replies, text: str = SECRET) -> str:
    stores = file_stores(tmp_path / "sessions", tmp_path / "queue")
    runtime = AgentRuntime(model_resolver=replies, tools=(EchoTool(),))
    deps = SessionDeps(
        store=stores.sessions, environment=LocalEnvironment, definitions=Catalog(), runtime=fixed_runtime(runtime)
    )
    engine = Engine(deps, stores.queue, hooks=(tracing,))
    workdir = tmp_path / "work"
    workdir.mkdir(exist_ok=True)
    active = await engine.create(cwd=workdir, agent="tracer-test")
    _, subscription = active.subscribe()
    await active.submit(text)
    await collect(subscription, run_ended, timeout=20)
    run_id = next(r.data.run_id for r in await engine.records(active.id) if r.kind == "run.started")  # type: ignore[union-attr]
    await engine.stop()
    await asyncio.sleep(0.2)  # LiteLLM 的成功回调在后台 task 中执行
    await tracing.aclose()
    return run_id


def ids(span: ReadableSpan) -> SpanContext:
    """导出后的 span 总有 context。"""
    assert span.context is not None
    return span.context


def tree(spans: tuple[ReadableSpan, ...]) -> dict[str, str | None]:
    """span 名称 -> 父 span 名称（同名的取最后一个）。"""
    names = {ids(span).span_id: span.name for span in spans}
    return {span.name: names.get(span.parent.span_id) if span.parent else None for span in spans}


@pytest.fixture
def exporter() -> InMemorySpanExporter:
    return InMemorySpanExporter()


async def test_run_tool_and_model_spans_form_one_tree(tmp_path: Path, exporter: InMemorySpanExporter) -> None:
    tracing = Tracing(exporter, content="metadata", profile="local", batch=False)
    run_id = await run_once(tmp_path, tracing, Replies([("echo", json.dumps({"value": TOOL_ARG})), "done"]))

    spans = exporter.get_finished_spans()
    names = [span.name for span in spans]
    assert names.count("litellm_request") == 3  # 两次运行请求加一次自动标题
    parents = tree(spans)
    assert parents["invoke_agent tracer-test"] is None
    assert parents["execute_tool echo"] == "invoke_agent tracer-test"
    by_id = {ids(span).span_id: span.name for span in spans}
    requests = [span for span in spans if span.name == "litellm_request"]
    assert all(span.parent and by_id[span.parent.span_id] == "invoke_agent tracer-test" for span in requests)
    root = next(span for span in spans if span.name == "invoke_agent tracer-test")
    assert format(ids(root).trace_id, "032x") == run_id
    assert all(ids(span).trace_id == ids(root).trace_id for span in spans)
    assert all(span.attributes and span.attributes.get("session.id") for span in spans)
    assert root.attributes and root.attributes["ello.run.status"] == "completed"
    assert list(root.attributes["langfuse.trace.tags"]) == ["local", "tracer-test"]  # type: ignore[arg-type]
    request = next(span for span in spans if span.name == "litellm_request")
    assert request.attributes and request.attributes["gen_ai.request.model"] == "gpt-4o-mini"
    assert "gen_ai.usage.input_tokens" in request.attributes
    tool = next(span for span in spans if span.name == "execute_tool echo")
    assert tool.attributes and tool.attributes["ello.tool.outcome"] == "success"


async def test_metadata_policy_exports_no_content(tmp_path: Path, exporter: InMemorySpanExporter) -> None:
    tracing = Tracing(exporter, content="metadata", profile="local", batch=False)
    await run_once(tmp_path, tracing, Replies([("echo", json.dumps({"value": TOOL_ARG})), "done"]))

    dumped = "".join(span.to_json() for span in exporter.get_finished_spans())
    assert SECRET not in dumped and TOOL_ARG not in dumped and "sk-test" not in dumped


async def test_full_policy_exports_content(tmp_path: Path, exporter: InMemorySpanExporter) -> None:
    tracing = Tracing(exporter, content="full", profile="local", batch=False)
    await run_once(tmp_path, tracing, Replies([("echo", json.dumps({"value": TOOL_ARG})), "final answer"]))

    spans = {span.name: span for span in exporter.get_finished_spans()}
    run = spans["invoke_agent tracer-test"].attributes or {}
    tool = spans["execute_tool echo"].attributes or {}
    assert run["langfuse.observation.input"] == SECRET and run["langfuse.observation.output"] == "final answer"
    assert TOOL_ARG in str(tool["gen_ai.tool.call.arguments"]) and tool["gen_ai.tool.call.result"] == TOOL_ARG
    assert "sk-test" not in "".join(span.to_json() for span in spans.values())


async def test_failed_run_marks_the_run_span(tmp_path: Path, exporter: InMemorySpanExporter) -> None:
    class Broken(Replies):
        async def _complete(self, **kwargs: object) -> object:
            raise ValueError("not a model error")

    tracing = Tracing(exporter, content="metadata", profile="local", batch=False)
    await run_once(tmp_path, tracing, Broken([]))

    root = next(span for span in exporter.get_finished_spans() if span.name.startswith("invoke_agent"))
    assert root.attributes and root.attributes["ello.run.status"] == "failed"
    assert root.status.status_code.name == "ERROR" and root.status.description is None


async def test_file_exporter_writes_one_span_per_line(tmp_path: Path) -> None:
    tracing = Tracing(JsonlSpanExporter(tmp_path / "traces"), content="metadata", profile="local")
    await run_once(tmp_path, tracing, Replies(["done"]))

    [path] = (tmp_path / "traces").glob("traces-*.jsonl")
    spans = [json.loads(line) for line in path.read_text().splitlines()]
    assert {span["name"] for span in spans} == {"invoke_agent tracer-test", "litellm_request"}
    assert len({span["context"]["trace_id"] for span in spans}) == 1


async def test_aclose_is_idempotent_and_unregisters_the_callback(exporter: InMemorySpanExporter) -> None:
    import litellm

    tracing = Tracing(exporter, content="metadata", profile="local", batch=False)
    assert tracing._callback in litellm.callbacks
    await tracing.aclose()
    await tracing.aclose()
    assert tracing._callback not in litellm.callbacks


def test_build_tracing_validation(tmp_path: Path) -> None:
    assert build_tracing(TracingConfig(), traces_dir=tmp_path, profile="local") is None
    with pytest.raises(ValueError, match="requires"):
        TracingConfig.model_validate({"exporter": "langfuse"})
    config = TracingConfig.model_validate(
        {"exporter": "langfuse", "langfuse": {"base_url": "http://localhost:3000", "public_key": "pk"}}
    )
    with pytest.raises(ValueError, match="LANGFUSE_SECRET_KEY is not set"):
        build_tracing(config, traces_dir=tmp_path, profile="local", environ={})


async def test_tracing_off_does_not_import_the_sdk(tmp_path: Path) -> None:
    script = (
        "import sys\n"
        "from pathlib import Path\n"
        "from ello.assembly import LOCAL, Paths, build\n"
        f"assembly = build(LOCAL, Paths(Path({str(tmp_path)!r})))\n"
        "assert assembly.tracing is None and assembly.hooks == (assembly.memory,)\n"
        "assert not any(name.startswith('opentelemetry.sdk') for name in sys.modules), 'sdk imported'\n"
    )
    proc = await asyncio.create_subprocess_exec(
        sys.executable, "-c", script, stderr=asyncio.subprocess.PIPE, stdout=asyncio.subprocess.PIPE
    )
    _, err = await proc.communicate()
    assert proc.returncode == 0, err.decode()[-500:]


async def test_langfuse_exporter_posts_otlp_with_basic_auth(tmp_path: Path) -> None:
    import base64
    import threading
    from http.server import BaseHTTPRequestHandler, HTTPServer

    from opentelemetry.proto.collector.trace.v1.trace_service_pb2 import ExportTraceServiceRequest

    received: list[tuple[str, str, bytes]] = []

    class Handler(BaseHTTPRequestHandler):
        def do_POST(self) -> None:
            body = self.rfile.read(int(self.headers["Content-Length"]))
            received.append((self.path, self.headers.get("Authorization", ""), body))
            self.send_response(200)
            self.end_headers()

        def log_message(self, format: str, *args: object) -> None:
            pass

    server = HTTPServer(("127.0.0.1", 0), Handler)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    try:
        config = TracingConfig.model_validate(
            {
                "exporter": "langfuse",
                "langfuse": {"base_url": f"http://127.0.0.1:{server.server_port}", "public_key": "pk-lf"},
            }
        )
        tracing = build_tracing(config, traces_dir=tmp_path, profile="local", environ={"LANGFUSE_SECRET_KEY": "sk-lf"})
        assert tracing is not None
        run_id = await run_once(tmp_path, tracing, Replies(["done"]))
    finally:
        server.shutdown()

    path, auth, body = received[0]
    assert path == "/api/public/otel/v1/traces"
    assert auth == "Basic " + base64.b64encode(b"pk-lf:sk-lf").decode()
    request = ExportTraceServiceRequest.FromString(b"".join(item[2] for item in received[:1]))
    spans = [span for resource in request.resource_spans for scope in resource.scope_spans for span in scope.spans]
    assert any(span.name == "invoke_agent tracer-test" and span.trace_id.hex() == run_id for span in spans)
