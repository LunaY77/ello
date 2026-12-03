# pyright: strict
"""`SOUL.md`、Bot/Project 记忆与可撤回 `memTidy` HTTP DTO。"""

from __future__ import annotations

from pydantic import BaseModel, ConfigDict, Field

from ello.services.memory import (
    BotMemoryListView,
    MemoryTidyRunPage,
    MemoryTidyRunView,
    MemoryTopicDetail,
    ProjectMemoryListView,
    SoulDocument,
    UndoScope,
    UndoTidyResult,
)
from ello_agent.memory import MemoryMaintenance, MemoryType

_MAX_TOPIC_DESCRIPTION = 120
_MAX_TOPIC_BODY = 8000


class SoulPutRequest(BaseModel):
    """原子更新 Bot `SOUL.md` 的严格请求体（强制强 ETag 乐观锁）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    content: str
    expected_etag: str = Field(min_length=1)


class MemoryTopicPutRequest(BaseModel):
    """创建或更新单个记忆主题的严格请求体（纯 string 字段，支持 `maintenance`）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    description: str = Field(min_length=1, max_length=_MAX_TOPIC_DESCRIPTION)
    type: MemoryType
    body: str = Field(min_length=1, max_length=_MAX_TOPIC_BODY)
    expected_revision: str | None = None
    maintenance: MemoryMaintenance = "auto"


class MemoryTidyTriggerRequest(BaseModel):
    """手动触发记忆整理的可选参数体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    session_id: str | None = None


class MemoryTidyTriggerResponse(BaseModel):
    """手动触发记忆整理返回的 `202 Accepted` 异步追踪载荷。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    tidy_run_id: str
    bot_id: str
    status: str


class MemoryTidyUndoRequest(BaseModel):
    """一键 `Undo tidy-up` 请求体（默认 `index_only`，可选 `full`）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    scope: UndoScope = "index_only"


__all__ = [
    "BotMemoryListView",
    "MemoryTidyRunPage",
    "MemoryTidyRunView",
    "MemoryTidyTriggerRequest",
    "MemoryTidyTriggerResponse",
    "MemoryTidyUndoRequest",
    "MemoryTopicDetail",
    "MemoryTopicPutRequest",
    "ProjectMemoryListView",
    "SoulDocument",
    "SoulPutRequest",
    "UndoScope",
    "UndoTidyResult",
]
