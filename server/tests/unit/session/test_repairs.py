"""interruption_repairs：未配对工具调用与未结束运行的修补，纯函数。"""

from datetime import UTC, datetime

from pydantic_ai.messages import ModelRequest, ModelResponse, RetryPromptPart, TextPart, ToolCallPart, ToolReturnPart

from ello_server.session import (
    INTERRUPTED_TOOL_CALL,
    HeaderRecord,
    MessageRecord,
    RunEndedData,
    RunEndedRecord,
    RunStartedData,
    RunStartedRecord,
    SessionHeader,
    SessionRecord,
    interruption_repairs,
)

AT = datetime(2026, 10, 1, tzinfo=UTC)
HEADER = HeaderRecord(seq=0, data=SessionHeader(id="0" * 32, created_at=AT, cwd="/", agent="ello", model="primary"))


def records(*items: object) -> list[SessionRecord]:
    """头记录之后依次编号的记录；ModelMessage 包成 message 记录，字符串 `start:x`/`end:x` 为运行记录。"""
    out: list[SessionRecord] = [HEADER]
    for seq, item in enumerate(items, start=1):
        match item:
            case str() if item.startswith("start:"):
                out.append(RunStartedRecord(seq=seq, data=RunStartedData(run_id=item[6:], at=AT)))
            case str():
                out.append(RunEndedRecord(seq=seq, data=RunEndedData(run_id=item[4:], at=AT, status="completed")))
            case _:
                out.append(MessageRecord(seq=seq, data=item))  # type: ignore[arg-type]
    return out


def calls(*ids: str) -> ModelResponse:
    return ModelResponse(parts=[ToolCallPart("echo", {"value": i}, i) for i in ids])


def test_clean_session_needs_no_repair() -> None:
    repairs = interruption_repairs(records("start:a", ModelResponse(parts=[TextPart("hi")]), "end:a"), at=AT)
    assert (repairs.message, repairs.runs) == (None, [])


def test_unpaired_calls_in_the_last_response_get_failed_results() -> None:
    settled = ModelRequest(parts=[ToolReturnPart("echo", "x", "done"), RetryPromptPart("bad", tool_call_id="retry")])
    repairs = interruption_repairs(records(calls("done", "retry", "lost"), settled), at=AT)
    assert repairs.message is not None
    [part] = repairs.message.parts
    assert isinstance(part, ToolReturnPart) and part.tool_call_id == "lost"
    assert part.content == {"code": "B2003", "message": INTERRUPTED_TOOL_CALL}


def test_only_the_last_response_is_considered() -> None:
    repairs = interruption_repairs(records(calls("old"), ModelResponse(parts=[TextPart("later")])), at=AT)
    assert repairs.message is None


def test_unfinished_runs_are_interrupted_at_the_given_time() -> None:
    repairs = interruption_repairs(records("start:a", "end:a", "start:b", "start:c"), at=AT)
    expected = [("b", "interrupted", AT), ("c", "interrupted", AT)]
    assert [(run.run_id, run.status, run.at) for run in repairs.runs] == expected
