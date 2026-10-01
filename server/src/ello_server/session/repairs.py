"""崩溃留下的会话修补：未配对的工具调用和未结束的运行。resume 与投影的恢复扫描共用。"""

from collections.abc import Sequence
from dataclasses import dataclass
from datetime import datetime

from pydantic_ai.messages import (
    ModelMessage,
    ModelRequest,
    ModelResponse,
    RetryPromptPart,
    ToolCallPart,
    ToolReturnPart,
)

from ello_server.agent.tools import failed_result
from ello_server.errors import RunCancelledError

from .records import MessageRecord, RunEndedData, RunEndedRecord, RunStartedRecord, SessionRecord

INTERRUPTED_TOOL_CALL = "Session interrupted; the tool call may or may not have run."


@dataclass(frozen=True)
class InterruptionRepairs:
    """崩溃留下的未配对工具调用和未结束运行的修补。"""

    message: ModelRequest | None
    runs: list[RunEndedData]


def interruption_repairs(records: Sequence[SessionRecord], *, at: datetime) -> InterruptionRepairs:
    """计算 resume 修补；纯函数，不写入。

    最后一条 ModelResponse 中没有结果的工具调用补为失败结果（工具不重新执行）；
    有 `run.started` 而没有对应 `run.ended` 的运行补为 `interrupted`。
    """
    history = [record.data for record in records if isinstance(record, MessageRecord)]
    runs = [RunEndedData(run_id=run_id, at=at, status="interrupted") for run_id in _unfinished_runs(records)]
    return InterruptionRepairs(message=_pair_interrupted_calls(history), runs=runs)


def _pair_interrupted_calls(history: Sequence[ModelMessage]) -> ModelRequest | None:
    index = next((i for i in reversed(range(len(history))) if isinstance(history[i], ModelResponse)), None)
    if index is None:
        return None
    settled = {
        part.tool_call_id
        for message in history[index + 1 :]
        for part in message.parts
        if isinstance(part, ToolReturnPart | RetryPromptPart)
    }
    calls = [part for part in history[index].parts if isinstance(part, ToolCallPart)]
    unpaired = [call for call in calls if call.tool_call_id not in settled]
    if not unpaired:
        return None
    return ModelRequest(parts=[failed_result(call, RunCancelledError(INTERRUPTED_TOOL_CALL)) for call in unpaired])


def _unfinished_runs(records: Sequence[SessionRecord]) -> list[str]:
    ended = {record.data.run_id for record in records if isinstance(record, RunEndedRecord)}
    return [
        record.data.run_id
        for record in records
        if isinstance(record, RunStartedRecord) and record.data.run_id not in ended
    ]
