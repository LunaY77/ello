"""Trace：span 树（run → 模型请求、工具）、trace ID 与 session.id、失败与取消、content policy、文件 exporter。"""

import asyncio
import contextlib
import json
import sys
from dataclasses import dataclass
from pathlib import Path

import pytest
from opentelemetry.sdk.trace import ReadableSpan
from opentelemetry.sdk.trace.export.in_memory_span_exporter import InMemorySpanExporter
from opentelemetry.trace import SpanContext

from ello.config import TracingConfig
from ello.tracing import build_tracing
from ello.tracing.exporters import JsonlSpanExporter
from ello.tracing.pipeline import Tracing
from ello_agent import AgentDefinition, AgentRuntime
from ello_agent.environment import LocalEnvironment
from ello_agent.errors import ElloError
from ello_agent.models import ResolvedModel, ScriptedCompletion, tool_call
from ello_agent.session import JsonlSessionStore, RunStartedRecord, SessionDeps, fixed_runtime
from tests.support import EchoTool, HookedSessions

SECRET = "MARKER-user-input-7d1f"
TOOL_ARG = "MARKER-tool-arg-91ac"


@dataclass
class Replies:
    """按顺序给出的 mock 响应：文本，或 (工具名, 参数) 表示一次工具调用。"""

    items: list[str | tuple[str, str]]

    async def resolve(self, ref: str) -> ResolvedModel:
        async def script(messages, info):
            reply = self.items.pop(0)
            yield tool_call(*reply, call_id="c1") if isinstance(reply, tuple) else reply

        return ScriptedCompletion(script).resolved()

    async def aclose(self) -> None:
        return None


class Catalog:
    def load(self, ref: str) -> AgentDefinition:
        return AgentDefinition(name="tracer-test", prompt="test", model="primary", tools=("echo",))


async def run_once(tmp_path: Path, tracing: Tracing, replies: Replies, text: str = SECRET) -> str:
    """挂上 tracing 打开一个会话，跑一次运行后关闭；返回该运行的 run_id。"""
    store = JsonlSessionStore(tmp_path / "sessions")
    runtime = AgentRuntime(model_resolver=replies, tools=(EchoTool(),))
    deps = SessionDeps(store=store, environment=LocalEnvironment, definitions=Catalog(), runtime=fixed_runtime(runtime))
    sessions = HookedSessions(deps, (tracing,))
    workdir = tmp_path / "work"
    workdir.mkdir(exist_ok=True)
    session = await sessions.create(cwd=workdir, agent="tracer-test")
    with contextlib.suppress(ElloError):
        await session.run(text)
    run_id = next(r.data.run_id for r in await store.read(session.id) if isinstance(r, RunStartedRecord))
    await sessions.close_all()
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
    tracing = Tracing(exporter, content="metadata", batch=False)
    run_id = await run_once(tmp_path, tracing, Replies([("echo", json.dumps({"value": TOOL_ARG})), "done"]))

    spans = exporter.get_finished_spans()
    names = [span.name for span in spans]
    assert names.count("llm.request") == 2
    parents = tree(spans)
    assert parents["invoke_agent tracer-test"] is None
    assert parents["execute_tool echo"] == "invoke_agent tracer-test"
    by_id = {ids(span).span_id: span.name for span in spans}
    requests = [span for span in spans if span.name == "llm.request"]
    assert all(span.parent and by_id[span.parent.span_id] == "invoke_agent tracer-test" for span in requests)
    root = next(span for span in spans if span.name == "invoke_agent tracer-test")
    assert format(ids(root).trace_id, "032x") == run_id
    assert all(ids(span).trace_id == ids(root).trace_id for span in spans)
    assert all(span.attributes and span.attributes.get("session.id") for span in spans)
    assert root.attributes and root.attributes["ello.run.status"] == "completed"
    assert list(root.attributes["langfuse.trace.tags"]) == ["tracer-test"]  # type: ignore[arg-type]
    request = next(span for span in spans if span.name == "llm.request")
    assert request.attributes and request.attributes["gen_ai.request.model"] == "scripted"
    assert "gen_ai.usage.input_tokens" in request.attributes
    assert float(request.attributes["ello.llm.duration_ms"]) > 0  # type: ignore[arg-type]
    assert request.start_time is not None and request.end_time is not None and request.end_time > request.start_time
    tool = next(span for span in spans if span.name == "execute_tool echo")
    assert tool.attributes and tool.attributes["ello.tool.outcome"] == "success"


async def test_metadata_policy_exports_no_content(tmp_path: Path, exporter: InMemorySpanExporter) -> None:
    tracing = Tracing(exporter, content="metadata", batch=False)
    await run_once(tmp_path, tracing, Replies([("echo", json.dumps({"value": TOOL_ARG})), "done"]))

    dumped = "".join(span.to_json() for span in exporter.get_finished_spans())
    assert SECRET not in dumped and TOOL_ARG not in dumped and "sk-test" not in dumped


async def test_full_policy_exports_content(tmp_path: Path, exporter: InMemorySpanExporter) -> None:
    tracing = Tracing(exporter, content="full", batch=False)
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

    tracing = Tracing(exporter, content="metadata", batch=False)
    await run_once(tmp_path, tracing, Broken([]))

    root = next(span for span in exporter.get_finished_spans() if span.name.startswith("invoke_agent"))
    assert root.attributes and root.attributes["ello.run.status"] == "failed"
    assert root.status.status_code.name == "ERROR" and root.status.description is None


async def test_file_exporter_writes_one_span_per_line(tmp_path: Path) -> None:
    tracing = Tracing(JsonlSpanExporter(tmp_path / "traces"), content="metadata")
    await run_once(tmp_path, tracing, Replies(["done"]))

    [path] = (tmp_path / "traces").glob("traces-*.jsonl")
    spans = [json.loads(line) for line in path.read_text().splitlines()]
    assert {span["name"] for span in spans} == {"invoke_agent tracer-test", "llm.request"}
    assert len({span["context"]["trace_id"] for span in spans}) == 1


async def test_aclose_is_idempotent_without_callbacks(exporter: InMemorySpanExporter) -> None:

    tracing = Tracing(exporter, content="metadata", batch=False)
    await tracing.aclose()
    await tracing.aclose()


def test_build_tracing_validation(tmp_path: Path) -> None:
    assert build_tracing(TracingConfig(), traces_dir=tmp_path) is None
    with pytest.raises(ValueError, match="requires"):
        TracingConfig.model_validate({"exporter": "langfuse"})
    config = TracingConfig.model_validate(
        {"exporter": "langfuse", "langfuse": {"base_url": "http://localhost:3000", "public_key": "pk"}}
    )
    with pytest.raises(ValueError, match="LANGFUSE_SECRET_KEY is not set"):
        build_tracing(config, traces_dir=tmp_path, environ={})


async def test_tracing_off_does_not_import_the_sdk(tmp_path: Path) -> None:
    (tmp_path / "config.toml").write_text('[models]\nsource="file"')
    script = (
        "import sys\n"
        "from pathlib import Path\n"
        "from ello.assembly import Paths, build\n"
        f"assembly = build(Paths(Path({str(tmp_path)!r})))\n"
        "assert assembly.tracing is None and assembly.memory is not None\n"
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
        tracing = build_tracing(config, traces_dir=tmp_path, environ={"LANGFUSE_SECRET_KEY": "sk-lf"})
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


async def test_shell_native_harness_exports_spans_and_cleans_up_observer(tmp_path: Path) -> None:
    from ello.assembly import Paths, build
    from ello.services.shell import Shell
    from ello_agent.models import StaticResolver
    from tests.test_delegation import until
    from tests.test_shell import Clock

    (tmp_path / "config.toml").write_text(
        '[models]\nsource="file"\n[worker]\nmerge_window_seconds=0\n'
        '[memory]\nenabled=false\n[tracing]\nexporter="file"\n'
    )
    (tmp_path / "workspace").mkdir()
    (tmp_path / "workspace/note.txt").write_text("hello tracing\n")
    step = 0

    async def script(items, info):
        nonlocal step
        step += 1
        if step == 1:
            yield tool_call("read", json.dumps({"file_path": "note.txt"}), "r1")
        else:
            yield "读取完成"

    assembly = build(Paths(tmp_path), resolver=StaticResolver(ScriptedCompletion(script).resolved()))
    assert assembly.tracing is not None
    shell = Shell(assembly, Clock())
    await shell.start()
    try:
        from tests.support import db_scalar

        sid = await shell.inbox.create_session("追踪")
        await shell.inbox.write("app", "m1", "owner.message", sid, {"text": "请读 note.txt"})
        await until(lambda: db_scalar(shell, "SELECT 1 FROM runs WHERE session_id=? AND status='completed'", (sid,)))
        # 运行结束后 observer 已从 tracing 清理，无泄漏。
        assert not assembly.tracing._observers  # pyright: ignore[reportPrivateUsage]
        run_id = db_scalar(shell, "SELECT id FROM runs WHERE session_id=?", (sid,))
    finally:
        await shell.close()

    [trace_file] = (tmp_path / "traces").glob("traces-*.jsonl")
    exported = [json.loads(line) for line in trace_file.read_text().splitlines()]
    names = [span["name"] for span in exported]
    assert "invoke_agent ello" in names
    assert "execute_tool read" in names
    assert names.count("llm.request") == 2
    by_id = {span["context"]["span_id"]: span for span in exported}
    root = next(span for span in exported if span["name"] == "invoke_agent ello")
    assert root["context"]["trace_id"] == f"0x{run_id}"
    assert root["attributes"]["ello.run.status"] == "completed"
    assert all(span["attributes"].get("session.id") == sid for span in exported)
    for child_span in exported:
        if child_span is not root:
            assert by_id[child_span["parent_id"]]["name"] == "invoke_agent ello"


async def test_native_run_cleans_up_tracing_and_draft_when_session_close_fails(tmp_path: Path) -> None:
    from ello.harness import ExecutionBoundary, HarnessRequest, ModelEvent, RunInput
    from ello.harness.native import NativeRun
    from ello_agent.events import ModelStream

    closed: list[tuple[str, bool]] = []
    model_events: list[ModelEvent] = []

    class FakeTracing:
        def attach(self, session_id: str, definition: AgentDefinition):
            raise AssertionError("not called")

        def closed(self, session_id: str, *, deleted: bool) -> None:
            closed.append((session_id, deleted))

    class BrokenCloseSession:
        async def steer(self, content: object, *, idempotency_id: str | None = None) -> None:
            pass

        async def stream(self, content: object, *, run_id: str):
            yield ModelStream(kind="text", item_index=0, text="草稿")

        def withdraw_inputs(self) -> None:
            pass

        async def close(self) -> None:
            raise RuntimeError("close boom")

    req = HarnessRequest(
        run_id="r1",
        session_id="s1",
        harness_ref=None,
        definition=AgentDefinition(name="ello", prompt="p"),
        cwd=tmp_path,
        boundary=ExecutionBoundary(mode="workspace", cwd=tmp_path, roots=(), env={}),
        inputs=[RunInput("event:1", "hi")],
        raw=None,
        model=model_events.append,
    )
    run = NativeRun(BrokenCloseSession(), req, tracing=FakeTracing())  # type: ignore[arg-type]
    with pytest.raises(RuntimeError, match="close boom"):
        await run.result()
    assert closed == [("s1", False)]
    assert [e.kind for e in model_events] == ["text", "end"]


def test_trace_observer_detaches_and_ends_overwritten_spans(tmp_path: Path) -> None:
    from opentelemetry import trace
    from opentelemetry.sdk.trace.export.in_memory_span_exporter import InMemorySpanExporter

    from ello_agent.events import AgentResult, CompactionStarted, ContextCompacted, RunCompleted, RunStarted, ToolCalled
    from ello_agent.messages import FunctionCallItem, UsageTotals
    from ello_agent.tools.base import ToolDisplay

    exporter = InMemorySpanExporter()
    tracing = Tracing(exporter, content="metadata", batch=False)
    observer = tracing.attach("s1", AgentDefinition(name="ello", prompt="p"))

    # 未附着前当前 span 应为无效
    assert not trace.get_current_span().get_span_context().is_valid

    observer.emit(RunStarted(run_id="0" * 31 + "1"))
    # 覆盖活跃 tool span（同 call_id）
    call = FunctionCallItem(call_id="c1", name="read", arguments="{}")
    display = ToolDisplay(title="read")
    observer.emit(ToolCalled(call=call, display=display))
    observer.emit(ToolCalled(call=call, display=display))
    # 连续两次 CompactionStarted，前一次必须 detach 且结束
    observer.emit(CompactionStarted(trigger="auto"))
    observer.emit(CompactionStarted(trigger="auto"))
    observer.emit(ContextCompacted(trigger="auto", tokens_before=100, tokens_after=50))
    # 覆盖活跃 run span
    observer.emit(RunStarted(run_id="0" * 31 + "2"))
    observer.emit(RunCompleted(result=AgentResult(run_id="0" * 31 + "2", output="ok", turns=1, usage=UsageTotals())))

    # 全部结束并 detach 后，当前上下文应回到无活跃 span 状态
    assert not trace.get_current_span().get_span_context().is_valid
    finished = exporter.get_finished_spans()
    assert len([s for s in finished if s.name == "invoke_agent ello"]) == 2
    assert len([s for s in finished if s.name == "execute_tool read"]) == 2
    assert len([s for s in finished if s.name == "compaction auto"]) == 2
