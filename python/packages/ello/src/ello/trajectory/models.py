"""Trajectory 的模型：一次运行的 observation/action/result 步骤、结果、质量与复现元数据。"""

from datetime import datetime
from typing import Final, Literal

from pydantic import BaseModel, ConfigDict, Field

from ello_agent.errors import ErrorCode
from ello_agent.messages import UsageTotals
from ello_agent.session import CompactionRecord, MessageRecord, PruneRecord

TRAJECTORY_VERSION: Final = 1

type StepRole = Literal["observation", "action", "result"]
type QualityFlag = Literal["no_response", "empty_response"]


class _Model(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid", ser_json_bytes="base64", val_json_bytes="base64")


class TrajectoryStep(_Model):
    """一个步骤：会话记录原样（含 seq）。"""

    role: StepRole
    record: MessageRecord | CompactionRecord | PruneRecord = Field(discriminator="kind")


class ReplaySpec(_Model):
    """离线重放到新环境所需的描述；由外部驱动方在运行结束后回填。"""

    image: str | None = None
    base_commit: str | None = None
    patch: str | None = None


class EnvironmentRef(_Model):
    cwd: str
    instance: str
    """同一执行环境实例的引用：本机为会话 ID。"""
    replay: ReplaySpec | None = None


class TrajectoryMetadata(_Model):
    agent: str
    """定义 ref（头记录）。"""
    definition: str
    model: str
    """运行开始时的会话模型 ref；每次请求实际的模型见各 action 的 `model`。"""
    tools: list[str]
    profile: str | None
    server_version: str
    build_commit: str | None
    environment: EnvironmentRef


class Outcome(_Model):
    status: Literal["completed", "failed", "cancelled", "interrupted"]
    error_code: ErrorCode | None = None
    usage: UsageTotals
    reward: float | None = None
    """外部 grader 回填。"""
    grader_id: str | None = None
    graded_at: datetime | None = None


class Quality(_Model):
    usable: bool
    """`status == "completed"` 且 flags 为空。"""
    flags: list[QualityFlag]


class Trajectory(_Model):
    version: Literal[1] = TRAJECTORY_VERSION
    run_id: str
    session_id: str
    started_at: datetime
    ended_at: datetime
    history_seq: int = Field(ge=1)
    """本次运行 run.started 的 seq；更早的上下文在会话记录 seq < history_seq 中。"""
    steps: list[TrajectoryStep]
    outcome: Outcome
    quality: Quality
    metadata: TrajectoryMetadata
