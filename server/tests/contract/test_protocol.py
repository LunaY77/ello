"""跨语言 fixtures、事件到传输对象的映射、安全错误和原生消息 envelope。"""

import json
import re
from pathlib import Path

import pytest
from pydantic import BaseModel, ValidationError
from pydantic_ai.messages import (
    ModelRequest,
    ModelResponse,
    PartStartEvent,
    RetryPromptPart,
    ThinkingPart,
    ToolCallPart,
    ToolReturnPart,
    UserPromptPart,
)

from ello_server.agent.events import AgentResult, ModelRetrying, ModelStream, RunCancelled, RunFailed, ToolFinished
from ello_server.devtools import codegen
from ello_server.errors import ErrorCode, InternalError, ModelProviderError, RunBusyError
from ello_server.protocol import (
    AgentEventMessage,
    Handshake,
    MessageEnvelope,
    RunError,
    RunResult,
    RunStart,
    decode_messages,
    encode_messages,
    request_error,
    run_message,
)

ROOT = Path(__file__).resolve().parents[3]
FIXTURES = ROOT / "api/fixtures/v1"
MODELS: dict[str, type[BaseModel]] = {
    "handshake": Handshake,
    "agent.run.start": RunStart,
    "agent.event": AgentEventMessage,
    "agent.run.result": RunResult,
    "agent.run.error": RunError,
}


@pytest.mark.parametrize("name", list(MODELS))
@pytest.mark.parametrize("origin", ["", ".typescript"])
def test_fixtures_from_both_languages_round_trip(name: str, origin: str) -> None:
    raw = json.loads((FIXTURES / f"{name}{origin}.json").read_text())
    assert MODELS[name].model_validate(raw).model_dump(mode="json") == raw
    with pytest.raises(ValidationError):
        MODELS[name].model_validate({**raw, "unexpected": True})


def test_stream_events_carry_native_pydantic_ai_json() -> None:
    thinking = run_message(
        ModelStream(event=PartStartEvent(index=0, part=ThinkingPart("hmm")), run_id="r", sequence=2), "a"
    )
    assert isinstance(thinking, AgentEventMessage)
    assert thinking.event.type == "model_stream"
    assert thinking.event.event["part"]["part_kind"] == "thinking"  # type: ignore[index]

    retry = RetryPromptPart("bad args", tool_name="echo", tool_call_id="c")
    finished = run_message(ToolFinished(part=retry, run_id="r", sequence=3), "a")
    assert isinstance(finished, AgentEventMessage)
    assert finished.event.part["part_kind"] == "retry-prompt"  # type: ignore[union-attr,index]

    retrying = run_message(ModelRetrying(attempt=1, delay=0.5, error=ModelProviderError(), run_id="r", sequence=4), "a")
    assert isinstance(retrying, AgentEventMessage) and retrying.event.code == ErrorCode.MODEL_PROVIDER_ERROR  # type: ignore[union-attr]


def test_terminal_events_map_to_result_and_error() -> None:
    from ello_server.agent.events import RunCompleted

    result = run_message(RunCompleted(result=AgentResult("r", "done", 2), run_id="r", sequence=9), "a")
    assert isinstance(result, RunResult) and (result.output, result.turns) == ("done", 2)
    cancelled = run_message(RunCancelled(run_id="r", sequence=9), "a")
    assert isinstance(cancelled, RunError) and cancelled.code == ErrorCode.RUN_CANCELLED


def test_error_codes_are_unique_and_safely_mapped() -> None:
    codes = [code.value for code in ErrorCode]
    assert len(codes) == len(set(codes))
    assert all(re.fullmatch(r"[ABC][0-9]{4}", code) for code in codes)
    rejected = request_error(RunBusyError(), "request")
    running = run_message(RunFailed(error=RunBusyError(), run_id="r", sequence=1), "a")
    assert isinstance(running, RunError) and rejected.error.code == running.code
    cause = RuntimeError("private diagnostic")
    assert "private diagnostic" not in request_error(cause, "request").model_dump_json()
    assert InternalError(cause).__cause__ is cause


def test_message_envelope_keeps_tool_ids_and_provider_metadata() -> None:
    messages = [
        ModelRequest(parts=[UserPromptPart("input")]),
        ModelResponse(
            parts=[ToolCallPart("echo", {"value": "hello"}, "call")],
            provider_name="test",
            provider_details={"trace": "metadata"},
        ),
        ModelRequest(parts=[ToolReturnPart("echo", "hello", "call")]),
    ]
    restored = decode_messages(MessageEnvelope.model_validate_json(encode_messages(messages).model_dump_json()))
    assert restored == messages
    with pytest.raises(ValidationError):
        decode_messages(MessageEnvelope(messages=[{"kind": "invalid"}]))


def test_schema_check_reports_drift(tmp_path: Path) -> None:
    codegen.generate(tmp_path)
    assert codegen.check(tmp_path) == []
    (tmp_path / "api/schema/v1/handshake.schema.json").write_text("{}")
    assert codegen.check(tmp_path) == ["api/schema/v1/handshake.schema.json"]
