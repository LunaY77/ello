"""`exec --json` 的行格式：运行事件到行对象的映射。"""

from pydantic_ai.messages import PartStartEvent, RetryPromptPart, ThinkingPart

from ello_server.agent.events import (
    AgentResult,
    ModelRetrying,
    ModelStream,
    RunCancelled,
    RunCompleted,
    RunFailed,
    ToolFinished,
)
from ello_server.cli.json_lines import AgentEventMessage, RunError, RunResult, run_message
from ello_server.errors import ErrorCode, ModelProviderError, RunBusyError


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
    result = run_message(RunCompleted(result=AgentResult("r", "done", 2), run_id="r", sequence=9), "a")
    assert isinstance(result, RunResult) and (result.output, result.turns) == ("done", 2)
    cancelled = run_message(RunCancelled(run_id="r", sequence=9), "a")
    assert isinstance(cancelled, RunError) and cancelled.code == ErrorCode.RUN_CANCELLED
    failed = run_message(RunFailed(error=RunBusyError(), run_id="r", sequence=1), "a")
    assert isinstance(failed, RunError) and failed.code == ErrorCode.RUN_BUSY
