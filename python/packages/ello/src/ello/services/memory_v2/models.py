# pyright: strict
"""Ello v2 记忆与人格服务领域模型（纯 string 字段、UTC ISO 8601、extra='forbid'）。"""

from __future__ import annotations

from typing import Literal

from pydantic import BaseModel, ConfigDict, Field

from ello.db.v2_schema import MemoryTidyStatus
from ello_agent.memory import MemoryMaintenance, MemoryType, TopicDraft

type UndoScope = Literal["index_only", "full"]
type HotReloadSource = Literal["external", "api", "tidy"]


class _FrozenModel(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")


class SoulDocument(_FrozenModel):
    """`SOUL.md` 读取与更新返回视图（强 ETag = `sha256(bytes)[:16]`）。"""

    bot_id: str
    content: str
    etag: str
    revision: str
    updated_at: str


class SystemUpdatePayload(_FrozenModel):
    """尾部 `<system-update>` 增量注入载荷（严禁改写会话前缀以保护 KV Cache）。"""

    bot_id: str
    source: HotReloadSource
    changed_files: tuple[str, ...]
    soul_etag: str | None = None
    memory_etag: str | None = None
    notice: str
    xml_block: str
    preserves_prompt_prefix: bool = True
    generated_at: str


class HotReloadEvent(_FrozenModel):
    """文件热重载检测结果：汇总变更文件、最新 ETag 与待追加的 `<system-update>`。"""

    bot_id: str
    source: HotReloadSource
    soul_changed: bool
    memory_changed: bool
    changed_files: tuple[str, ...]
    soul_etag: str | None = None
    memory_etag: str | None = None
    system_update: SystemUpdatePayload


class MemoryTopicItem(_FrozenModel):
    """列表视图中的单个记忆主题摘要。"""

    uri: str
    name: str
    description: str
    type: MemoryType
    maintenance: MemoryMaintenance = "auto"
    revision: str
    updated_at: str


class MemoryTopicDetail(MemoryTopicItem):
    """单个记忆主题完整详情（含 Markdown 正文）。"""

    body: str


class MemoryProblemItem(_FrozenModel):
    """扫描期间发现的损坏或非法记忆文件条目。"""

    file: str
    message: str
    revision: str | None = None


class TidyUpdateEntry(_FrozenModel):
    """单次记忆整理对已有主题的修订记录。"""

    uri: str
    before_rev: str
    after_rev: str


class TidySkippedEntry(_FrozenModel):
    """单次记忆整理自动跳过的主题记录（例如 `maintenance_manual`）。"""

    uri: str
    reason_code: str


class TidyDiffSummary(_FrozenModel):
    """`memory_tidy_runs.diff_summary_json` 标准化结构（对齐 RFC §3.3.3 & §5.5 #6）。"""

    adds: tuple[str, ...] = ()
    updates: tuple[TidyUpdateEntry, ...] = ()
    deletes: tuple[str, ...] = ()
    skipped: tuple[TidySkippedEntry, ...] = ()
    memory_md_diff: str = ""


class InferredMemoryCandidate(_FrozenModel):
    """自我建模推断候选记忆（落入 `memory/inferred/` 并通过 Inbox 人工确认，绝不静默覆盖正式记忆）。"""

    topic_name: str = Field(min_length=1, max_length=64)
    description: str = Field(min_length=1, max_length=120)
    body: str = Field(min_length=1)
    source_session_id: str | None = None
    confidence: float = Field(default=0.7, ge=0.0, le=1.0)


class TidyPlan(_FrozenModel):
    """一次记忆整理执行计划，可由默认策略或可插拔 Planner 生成。"""

    sessions_scanned: int = Field(default=0, ge=0)
    adds: tuple[TopicDraft, ...] = ()
    updates: tuple[TopicDraft, ...] = ()
    deletes: tuple[str, ...] = ()
    inferred_candidates: tuple[InferredMemoryCandidate, ...] = ()
    memory_md_override: str | None = None


class TidyContext(_FrozenModel):
    """提供给可插拔 `TidyPlanner` 的只读当前记忆快照上下文。"""

    bot_id: str
    auto_topics: tuple[MemoryTopicItem, ...]
    manual_topics: tuple[MemoryTopicItem, ...]
    memory_md: str


class MemoryTidyRunView(_FrozenModel):
    """单次记忆整理审计记录完整视图。"""

    id: str
    bot_id: str
    session_id: str | None = None
    status: MemoryTidyStatus
    snapshot_dir: str
    sessions_scanned: int
    changes_count: int
    diff_summary: TidyDiffSummary
    duration_ms: int
    created_at: str
    undone_at: str | None = None


class MemoryTidyRunPage(_FrozenModel):
    """游标分页的记忆整理审计历史列表。"""

    items: tuple[MemoryTidyRunView, ...]
    next_cursor: str | None = None
    has_more: bool = False


class BotMemoryStats(_FrozenModel):
    """Bot 详情页挂载的轻量记忆统计摘要（不含大段记忆全文）。"""

    topic_count: int = Field(default=0, ge=0)
    manual_topic_count: int = Field(default=0, ge=0)
    problem_count: int = Field(default=0, ge=0)
    inferred_count: int = Field(default=0, ge=0)
    last_tidy_run: MemoryTidyRunView | None = None


class BotMemoryListView(_FrozenModel):
    """Bot 记忆列表分页视图，附损坏条目、待审 `inferred` 数量与最近整理摘要。"""

    bot_id: str
    items: tuple[MemoryTopicItem, ...]
    next_cursor: str | None = None
    has_more: bool = False
    problems: tuple[MemoryProblemItem, ...] = ()
    inferred_count: int = Field(default=0, ge=0)
    latest_tidy_run: MemoryTidyRunView | None = None


class ProjectMemoryListView(_FrozenModel):
    """项目共享记忆（`$ELLO_HOME/projects/<pid>/memory/`）分页列表视图。"""

    project_id: str
    items: tuple[MemoryTopicItem, ...]
    next_cursor: str | None = None
    has_more: bool = False
    problems: tuple[MemoryProblemItem, ...] = ()


class SkippedModifiedTopic(_FrozenModel):
    """`scope="full"` 撤回时因发生二次人工编辑而跳过恢复的主题说明。"""

    uri: str
    topic: str
    reason_code: str


class UndoTidyResult(_FrozenModel):
    """一键 `Undo tidy-up` 的原子执行结果。"""

    tidy_run_id: str
    bot_id: str
    scope: UndoScope
    status: Literal["undone"] = "undone"
    undone_at: str
    memory_md_restored: bool
    restored_topics: tuple[str, ...] = ()
    deleted_topics: tuple[str, ...] = ()
    skipped_modified_topics: tuple[SkippedModifiedTopic, ...] = ()


__all__ = [
    "BotMemoryListView",
    "BotMemoryStats",
    "HotReloadEvent",
    "HotReloadSource",
    "InferredMemoryCandidate",
    "MemoryProblemItem",
    "MemoryTidyRunPage",
    "MemoryTidyRunView",
    "MemoryTopicDetail",
    "MemoryTopicItem",
    "ProjectMemoryListView",
    "SkippedModifiedTopic",
    "SoulDocument",
    "SystemUpdatePayload",
    "TidyContext",
    "TidyDiffSummary",
    "TidyPlan",
    "TidySkippedEntry",
    "TidyUpdateEntry",
    "UndoScope",
    "UndoTidyResult",
]
