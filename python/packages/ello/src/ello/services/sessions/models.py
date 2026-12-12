# pyright: strict
"""统一 Session 领域请求与响应强类型模型（纯 string、UTC ISO 8601、extra='forbid'）。"""

from __future__ import annotations

from typing import Any, Literal

from pydantic import BaseModel, ConfigDict, Field

from ello.models.enums import (
    ComputerTarget,
    ContextBreakdown,
    RunStatus,
    SessionKind,
    SessionPermissionMode,
)
from ello.services.realtime.session_bus import HarnessId

from .segment_models import (
    BotMentionSegment,
    ChatMentionSegment,
    CommandSegment,
    FileMentionSegment,
    ImageRefSegment,
    MessageIngressRequest,
    MessageIngressResponse,
    MessageSegment,
    QueueItemPatchRequest,
    QueueItemResponse,
    QueueListResponse,
    ResolvedBotMention,
    ResolvedChatMention,
    ResolvedFileMention,
    SkillSegment,
    SkillSourceKind,
    TextSegment,
)

type ForkMode = Literal["btw", "handoff", "branch", "standalone", "edit_fork"]
type HandoffStrategy = Literal["latest_status", "recent_turns", "full_transcript"]
type SideChatMergeMode = Literal["summary", "verbatim_tail"]
type HandoverHarnessPolicy = Literal["keep_current", "switch_on_next_turn", "fork_new_session"]
type RecordBranchMode = Literal["active", "all"]


class _StrictModel(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")


# ==================== 1. Unified Session Resource ====================


class ActiveRunSummary(_StrictModel):
    """会话当前活跃 Run 摘要。"""

    id: str
    status: RunStatus
    started_at: str | None = None


class SideChatSummary(_StrictModel):
    """关联到主会话的 `btw` 旁路会话索引条目。"""

    id: str
    title: str
    forked_at_node_id: str | None = None
    updated_at: str


class SessionEffectiveConfig(_StrictModel):
    """结合 Bot 默认配置与 Session 覆盖项计算出的当前生效执行配置。"""

    model: str | None = None
    fallback_model: str | None = None
    effort: str
    fast: bool
    permission_mode: SessionPermissionMode
    computer_target: ComputerTarget


class SessionOverrides(_StrictModel):
    """会话级显式覆盖字段（None 表示继承所属 Bot）。"""

    model: str | None = None
    effort: str | None = None
    fast: bool | None = None
    permission_mode: SessionPermissionMode | None = None
    computer_target: ComputerTarget | None = None


class SessionContextStats(_StrictModel):
    """双态 Context 窗口实时水位与精确整型 7 行明细。"""

    tokens: int = Field(ge=0)
    prev_tokens: int = Field(ge=0)
    window: int = Field(ge=0)
    breakdown: ContextBreakdown | None = None


class SessionResponse(_StrictModel):
    """统一 Session 资源视图（含精确 Context 水位与 A9 `cli_resume_command`）。"""

    id: str
    session_kind: SessionKind
    bot_id: str
    bot_name: str
    project_id: str | None = None
    worktree_id: str | None = None
    branch: str | None = None
    harness_id: str
    harness_ref_valid: bool
    cli_resume_command: str | None = None
    parent_session_id: str | None = None
    parent_call_id: str | None = None
    forked_from_session_id: str | None = None
    forked_at_node_id: str | None = None
    ephemeral: bool
    title: str
    pinned: bool
    muted: bool
    archived_at: str | None = None
    latest_seq: int = Field(ge=0)
    last_read_seq: int = Field(ge=0)
    unread_count: int = Field(ge=0)
    active_run: ActiveRunSummary | None = None
    queued_count: int = Field(ge=0)
    side_chats: tuple[SideChatSummary, ...] = ()
    effective_config: SessionEffectiveConfig
    overrides: SessionOverrides
    context: SessionContextStats
    last_suggestion: str | None = None
    revision: int = Field(ge=1)
    created_at: str
    updated_at: str


class SessionListResponse(_StrictModel):
    """游标分页的统一会话列表响应。"""

    items: tuple[SessionResponse, ...]
    next_cursor: str | None = None
    has_more: bool = False


class SessionCreateRequest(_StrictModel):
    """创建统一会话请求。"""

    bot_id: str = Field(min_length=1)
    session_kind: SessionKind = "project"
    project_id: str | None = None
    worktree_id: str | None = None
    harness_id: HarnessId | None = None
    title: str = Field(default="", max_length=200)
    ephemeral: bool | None = None
    model_override: str | None = None
    effort_override: str | None = None
    fast_override: bool | None = None
    permission_mode_override: SessionPermissionMode | None = None
    computer_target_override: ComputerTarget | None = None


class SessionPatchRequest(_StrictModel):
    """单一统一 `PATCH /v1/sessions/{sid}` 请求（强制乐观锁 `expected_revision` 与 `extra='forbid'`）。"""

    expected_revision: int = Field(ge=1)
    title: str | None = Field(default=None, max_length=200)
    project_id: str | None = None
    worktree_id: str | None = None
    pinned: bool | None = None
    muted: bool | None = None
    archived: bool | None = None
    mark_read_seq: int | None = Field(default=None, ge=0)
    model_override: str | None = None
    effort_override: str | None = None
    fast_override: bool | None = None
    permission_mode_override: SessionPermissionMode | None = None
    computer_target_override: ComputerTarget | None = None


# ==================== 2. DAG Records (O(k) pread) ====================


class RecordItemResponse(_StrictModel):
    """单条 DAG v4 会话记录（由 `session_nodes` + `O(k) pread` 投影，含 `has_file_changes_after`）。"""

    node_id: str
    parent_node_id: str | None = None
    seq: int = Field(ge=0)
    kind: str
    role: str | None = None
    uri: str
    reply_to_node_id: str | None = None
    run_id: str | None = None
    input_id: str | None = None
    source_kind: str | None = None
    source_connector_id: str | None = None
    git_checkpoint_ref: str | None = None
    has_file_changes: bool = False
    has_file_changes_after: bool = False
    has_images: bool = False
    token_estimate: int = Field(default=0, ge=0)
    is_on_active_branch: bool = True
    created_at: str
    data: dict[str, Any]


class SessionRecordsResponse(_StrictModel):
    """游标分页的会话记录列表。"""

    items: tuple[RecordItemResponse, ...]
    next_cursor: str | None = None
    has_more: bool = False


# ==================== 3. Dual-Mode Rewind & Restore ====================


class RewindRequest(_StrictModel):
    """双模式非破坏性 Rewind 请求（默认保留磁盘改动）。"""

    before_node_id: str = Field(min_length=1)
    revert_files: bool = False


class RewindResponse(_StrictModel):
    """非破坏性 Rewind 结果，用于回填 Composer 草稿、保序段与附件。"""

    rewind_id: str
    new_head_node_id: str | None = None
    discarded_count: int = Field(ge=0)
    prefill_text: str
    prefill_attachments: tuple[dict[str, Any], ...] = ()
    prefill_segments: tuple[dict[str, Any], ...] = ()
    disk_changes_kept: bool
    harness_context_reset_required: bool


class RestoreRequest(_StrictModel):
    """服务端原子 Restore 请求：仅接受 `rewind_id`，严禁客户端回传 `records` 数组。"""

    rewind_id: str = Field(min_length=1)


class RestoreResponse(_StrictModel):
    """服务端原子 Restore 结果。"""

    rewind_id: str
    restored_head_node_id: str
    harness_ref_restored: bool
    files_restored: bool
    revision: int = Field(ge=1)


# ==================== 4. Fork / btw Dual Exits / Zero-Interrupt Handover ====================


class ForkRequest(_StrictModel):
    """会话分叉请求（`btw` 旁路 / `handoff` 跨引擎交接 / `branch` 或 `standalone` 独立分支）。"""

    mode: ForkMode = "branch"
    up_to_node_id: str | None = None
    target_bot_id: str | None = None
    target_harness: HarnessId | None = None
    handoff_strategy: HandoffStrategy = "latest_status"
    title: str | None = Field(default=None, max_length=200)


class ForkResponse(_StrictModel):
    """会话分叉响应。"""

    session: SessionResponse
    forked_from_session_id: str
    forked_at_node_id: str | None = None
    copied_nodes: int = Field(ge=0)
    handoff_strategy: HandoffStrategy | None = None
    handoff_summary: str | None = None


class PromoteSessionRequest(_StrictModel):
    """`btw` 旁路无损转正为独立会话请求。"""

    title: str | None = Field(default=None, max_length=200)
    expected_revision: int | None = Field(default=None, ge=1)


class MergeSideChatRequest(_StrictModel):
    """将 `btw` 旁路探索结论结构化回并主会话尾部请求（保主会话 KV Cache）。"""

    mode: SideChatMergeMode = "summary"
    conclusion: str | None = None


class MergeSideChatResponse(_StrictModel):
    """`btw` 回并主会话结果。"""

    main_session_id: str
    side_chat_id: str
    merged_node_id: str
    merged_seq: int = Field(ge=1)
    summary: str
    turns_merged: int = Field(ge=0)
    kv_cache_preserved: bool = True


class HandoverRequest(_StrictModel):
    """统一会话交接请求（默认按目标 Bot 默认引擎创建接力新会话，双向落盘回执并自动启动首轮 Run）。"""

    target_bot_id: str = Field(min_length=1)
    instruction: str | None = None
    harness_policy: HandoverHarnessPolicy = "fork_new_session"
    handoff_strategy: HandoffStrategy = "latest_status"
    transfer_worktree: bool = True
    auto_start_run: bool = True
    expected_revision: int | None = Field(default=None, ge=1)


class HandoverResponse(_StrictModel):
    """统一会话交接响应。"""

    mode: HandoverHarnessPolicy
    session: SessionResponse
    source_session_id: str
    previous_bot_id: str
    target_bot_id: str
    worktree_owner_updated: bool
    pending_harness_switch: str | None = None
    instruction_run_id: str | None = None
    instruction_queue_item_id: str | None = None
    handoff_summary: str | None = None
    active_run_interrupted: bool = False


# ==================== 5. Stop, Resume & Compact ====================


class StopSessionResponse(_StrictModel):
    """优雅停止当前活跃 Run 响应。"""

    session_id: str
    run_id: str | None = None
    status: RunStatus | None = None
    stopped: bool


class ResumeSessionRequest(_StrictModel):
    """一键恢复中断或 `MODEL_UNAVAILABLE` 会话请求。"""

    fallback_model: str | None = None
    allow_in_place_handoff: bool = False


class ResumeSessionResponse(_StrictModel):
    """恢复会话响应。"""

    session_id: str
    run_id: str
    status: RunStatus
    model_override: str | None = None


class CompactSessionRequest(_StrictModel):
    """显式手动压缩会话上下文请求。"""

    instructions: str | None = Field(default=None, max_length=2000)


class CompactSessionResponse(_StrictModel):
    """显式手动压缩会话上下文响应（含压缩前后精确整型 Token 统计与检查点节点 ID）。"""

    session_id: str
    harness_id: HarnessId
    compacted: bool
    tokens_before: int = Field(ge=0)
    tokens_after: int = Field(ge=0)
    saved_tokens: int = Field(ge=0)
    checkpoint_node_id: str | None = None
    summary_preview: str = ""
    revision: int = Field(ge=1)


# ==================== 6. Branch Aggregation & Home Session Reset ====================


class SessionBranchSummary(_StrictModel):
    """同源分叉分支摘要（支撑前端 `< 1 / 2 >` 分支切换胶囊）。"""

    session_id: str
    title: str
    forked_from_session_id: str | None = None
    forked_at_node_id: str | None = None
    is_current: bool = False
    latest_seq: int = Field(default=0, ge=0)
    created_at: str
    updated_at: str


class SessionBranchGroup(_StrictModel):
    """按 `forked_at_node_id` 聚合的同源分支组。"""

    forked_at_node_id: str
    branches: tuple[SessionBranchSummary, ...]
    total: int = Field(ge=1)
    current_index: int = Field(default=0, ge=0)


class SessionBranchesResponse(_StrictModel):
    """`GET /v1/sessions/{sid}/branches` 分支聚合查询响应。"""

    session_id: str
    root_session_id: str
    groups: tuple[SessionBranchGroup, ...] = ()


class HomeSessionResetRequest(_StrictModel):
    """`POST /v1/bots/{bot_id}/home-session/reset` 原子重置 Home Chat 请求。"""

    expected_revision: int | None = Field(default=None, ge=1)
    force_stop: bool = False


class HomeSessionResetResponse(_StrictModel):
    """`POST /v1/bots/{bot_id}/home-session/reset` 原子重置 Home Chat 响应。"""

    session: SessionResponse
    archived_session_id: str


__all__ = [
    "ActiveRunSummary",
    "BotMentionSegment",
    "ChatMentionSegment",
    "CommandSegment",
    "CompactSessionRequest",
    "CompactSessionResponse",
    "FileMentionSegment",
    "ForkMode",
    "ForkRequest",
    "ForkResponse",
    "HandoffStrategy",
    "HandoverHarnessPolicy",
    "HandoverRequest",
    "HandoverResponse",
    "HomeSessionResetRequest",
    "HomeSessionResetResponse",
    "ImageRefSegment",
    "MergeSideChatRequest",
    "MergeSideChatResponse",
    "MessageIngressRequest",
    "MessageIngressResponse",
    "MessageSegment",
    "PromoteSessionRequest",
    "QueueItemPatchRequest",
    "QueueItemResponse",
    "QueueListResponse",
    "RecordBranchMode",
    "RecordItemResponse",
    "ResolvedBotMention",
    "ResolvedChatMention",
    "ResolvedFileMention",
    "RestoreRequest",
    "RestoreResponse",
    "ResumeSessionRequest",
    "ResumeSessionResponse",
    "RewindRequest",
    "RewindResponse",
    "SessionBranchGroup",
    "SessionBranchSummary",
    "SessionBranchesResponse",
    "SessionContextStats",
    "SessionCreateRequest",
    "SessionEffectiveConfig",
    "SessionListResponse",
    "SessionOverrides",
    "SessionPatchRequest",
    "SessionRecordsResponse",
    "SessionResponse",
    "SideChatMergeMode",
    "SideChatSummary",
    "SkillSegment",
    "SkillSourceKind",
    "StopSessionResponse",
    "TextSegment",
]
