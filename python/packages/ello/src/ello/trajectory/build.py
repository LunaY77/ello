"""build_trajectory：从会话记录切出一次运行，分类步骤、折叠用量、判定质量。纯函数。"""

from collections.abc import Sequence

from ello import __version__
from ello.build_info import GIT_COMMIT
from ello_agent import AgentDefinition
from ello_agent.messages import UsageTotals, total_usage
from ello_agent.session import (
    CompactionRecord,
    HeaderRecord,
    MessageRecord,
    PruneRecord,
    RunEndedData,
    RunStartedRecord,
    SessionRecord,
    SessionUpdatedRecord,
)

from .models import (
    EnvironmentRef,
    Outcome,
    Quality,
    QualityFlag,
    StepRole,
    Trajectory,
    TrajectoryMetadata,
    TrajectoryStep,
)


def build_trajectory(
    records: Sequence[SessionRecord], *, definition: AgentDefinition, ended: RunEndedData, profile: str | None
) -> Trajectory:
    """从会话全部记录与即将写入的 run.ended 构造这次运行的 Trajectory。

    Raises:
        ValueError: records 中没有 run_id 对应的 run.started。
    """
    header = records[0]
    assert isinstance(header, HeaderRecord)
    started = next((r for r in records if isinstance(r, RunStartedRecord) and r.data.run_id == ended.run_id), None)
    if started is None:
        raise ValueError(f"Run {ended.run_id} has no run.started record")
    steps = [
        TrajectoryStep(role=_role(record), record=record)
        for record in records
        if record.seq > started.seq and isinstance(record, MessageRecord | CompactionRecord | PruneRecord)
    ]
    model = header.data.model
    for record in records:
        if record.seq >= started.seq:
            break
        if isinstance(record, SessionUpdatedRecord):
            model = record.data.model
    status = ended.status
    flags = _flags(steps)
    return Trajectory(
        run_id=ended.run_id,
        session_id=header.data.id,
        started_at=started.data.at,
        ended_at=ended.at,
        history_seq=started.seq,
        steps=steps,
        outcome=Outcome(status=status, error_code=ended.error_code, usage=_usage(steps, ended)),
        quality=Quality(usable=status == "completed" and not flags, flags=flags),
        metadata=TrajectoryMetadata(
            agent=header.data.agent,
            definition=definition.name,
            model=model,
            tools=list(definition.tools or ()),
            profile=profile,
            server_version=__version__,
            build_commit=GIT_COMMIT,
            environment=EnvironmentRef(cwd=header.data.cwd, instance=header.data.id),
        ),
    )


def _role(record: MessageRecord | CompactionRecord | PruneRecord) -> StepRole:
    match record:
        case MessageRecord(data=message) if message.role == "assistant":
            return "action"
        case MessageRecord(data=message) if message.role == "tool":
            return "result"
        case _:
            return "observation"


def _usage(steps: Sequence[TrajectoryStep], ended: RunEndedData) -> UsageTotals:
    """与会话用量同一规则：消息的请求与工具调用，加上 compaction 摘要与中断的那次请求。"""
    totals = total_usage(step.record.data for step in steps if isinstance(step.record, MessageRecord))
    for step in steps:
        if isinstance(step.record, CompactionRecord):
            totals += step.record.data.usage
    if ended.aborted_usage is not None:
        totals = totals.add(ended.aborted_usage, requests=1)
    return totals


def _flags(steps: Sequence[TrajectoryStep]) -> list[QualityFlag]:
    actions = [step.record.data for step in steps if step.role == "action" and isinstance(step.record, MessageRecord)]
    if not actions:
        return ["no_response"]
    last = actions[-1]
    if not last.text.strip() and not last.tool_calls:
        return ["empty_response"]
    return []
