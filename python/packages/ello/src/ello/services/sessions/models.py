# pyright: strict
"""Ello v2 统一 Session 领域请求与响应强类型模型（纯 string、UTC ISO 8601、extra='forbid'）。"""

from __future__ import annotations

from typing import Annotated, Any, Literal, Self

from pydantic import BaseModel, ConfigDict, Field, JsonValue, model_validator

from ello.db.v2_schema import (
    ComputerTarget,
    ContextBreakdown,
    QueueDeliveryMode,
    QueueItemStatus,
    RunStatus,
    SessionKind,
    SessionPermissionMode,
)
from ello.realtime.session_bus import HarnessId
from ello.services.runs.ports import DeliveryMode
from ello.services.runs.scheduler import SubmissionDisposition

type ForkMode = Literal["btw", "handoff", "branch", "standalone"]
type HandoffStrategy = Literal["latest_status", "recent_turns", "full_transcript"]
type SideChatMergeMode = Literal["summary", "verbatim_tail"]
type HandoverHarnessPolicy = Literal["keep_current", "switch_on_next_turn", "fork_new_session"]
type RecordBranchMode = Literal["active", "all"]
type SkillSourceKind = Literal["project", "personal", "bot", "plugin"]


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
    """统一后的 v2 Session 资源（彻底合并 Session 与元信息，附 A9 `cli_resume_command`）。"""

    id: str
    session_kind: SessionKind
    bot_id: str
    bot_handle: str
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


# ==================== 3. D8 Ordered Segments & Message Ingress ====================


class TextSegment(_StrictModel):
    """行内纯文本段。"""

    type: Literal["text"] = "text"
    text: str


class BotMentionSegment(_StrictModel):
    """行内 `@bot` 原子块（支持单条消息内保序混排多个 Bot）。"""

    type: Literal["bot"] = "bot"
    bot_id: str | None = None
    handle: str | None = None

    @model_validator(mode="after")
    def _require_identifier(self) -> Self:
        has_id = isinstance(self.bot_id, str) and bool(self.bot_id.strip())
        has_handle = isinstance(self.handle, str) and bool(self.handle.strip())
        if not has_id and not has_handle:
            raise ValueError("Bot mention segment requires 'bot_id' or 'handle'")
        return self


class FileMentionSegment(_StrictModel):
    """行内 `@file` 原子块。"""

    type: Literal["file"] = "file"
    path: str = Field(min_length=1)
    project_id: str | None = None
    start_line: int | None = Field(default=None, ge=1)
    end_line: int | None = Field(default=None, ge=1)

    @model_validator(mode="after")
    def _validate_lines(self) -> Self:
        if self.end_line is not None and self.start_line is None:
            raise ValueError("end_line requires start_line in file mention segment")
        if self.start_line is not None and self.end_line is not None and self.end_line < self.start_line:
            raise ValueError("end_line must be >= start_line in file mention segment")
        return self


class ChatMentionSegment(_StrictModel):
    """行内 `@chat` 跨会话引用原子块。"""

    type: Literal["chat"] = "chat"
    session_id: str = Field(min_length=1)
    node_id: str | None = None
    title: str | None = None


class CommandSegment(_StrictModel):
    """行内 `/cmd` 斜杠命令原子块。"""

    type: Literal["cmd"] = "cmd"
    name: str = Field(min_length=1)
    args: str = ""


class SkillSegment(_StrictModel):
    """行内 `$skill` 技能原子块。"""

    type: Literal["skill"] = "skill"
    name: str = Field(min_length=1)
    source: SkillSourceKind | None = None


type MessageSegment = Annotated[
    TextSegment | BotMentionSegment | FileMentionSegment | ChatMentionSegment | CommandSegment | SkillSegment,
    Field(discriminator="type"),
]


class ResolvedBotMention(_StrictModel):
    """按出现顺序解析后的 `@bot` 提及。"""

    position: int = Field(ge=0)
    bot_id: str
    handle: str


class ResolvedFileMention(_StrictModel):
    """按出现顺序解析后的 `@file` 提及与规范 `ello://` URI。"""

    position: int = Field(ge=0)
    path: str
    uri: str | None = None
    start_line: int | None = None
    end_line: int | None = None


class ResolvedChatMention(_StrictModel):
    """按出现顺序解析后的 `@chat` 引用与规范 `ello://` URI。"""

    position: int = Field(ge=0)
    session_id: str
    node_id: str | None = None
    uri: str
    title: str | None = None


class MessageIngressRequest(_StrictModel):
    """消息入站请求：支持 D8 保序 `segments[]` 和/或结构化 `parts[]`、`delivery_mode` 与 `reply_to_node_id`。"""

    segments: list[MessageSegment] | None = None
    parts: list[dict[str, JsonValue]] | None = None
    delivery_mode: DeliveryMode = "auto"
    reply_to_node_id: str | None = None

    @model_validator(mode="after")
    def _require_payload(self) -> Self:
        if not self.segments and not self.parts:
            raise ValueError("Message requires non-empty 'segments' or 'parts'")
        return self


class MessageIngressResponse(_StrictModel):
    """消息入站受理响应（支持 `Idempotency-Key` 精确回放）。"""

    session_id: str
    disposition: SubmissionDisposition
    delivery_mode: DeliveryMode
    input_id: str
    run_id: str | None = None
    node_id: str | None = None
    queue_item_id: str | None = None
    rendered_text: str
    mentioned_bots: tuple[ResolvedBotMention, ...] = ()
    file_mentions: tuple[ResolvedFileMention, ...] = ()
    chat_mentions: tuple[ResolvedChatMention, ...] = ()
    commands: tuple[str, ...] = ()
    skills: tuple[str, ...] = ()
    replayed: bool = False


# ==================== 4. Queue Manipulation ====================


class QueueItemResponse(_StrictModel):
    """运行中 Steer/Queue 缓冲队列项响应。"""

    id: str
    session_id: str
    delivery_mode: QueueDeliveryMode
    status: QueueItemStatus
    input_id: str
    text: str
    parts: tuple[dict[str, JsonValue], ...] = ()
    segments: tuple[dict[str, JsonValue], ...] = ()
    position: int
    created_at: str
    updated_at: str


class QueueListResponse(_StrictModel):
    """会话待处理队列响应。"""

    items: tuple[QueueItemResponse, ...]


class QueueItemPatchRequest(_StrictModel):
    """编辑排队中消息请求。"""

    segments: list[MessageSegment] | None = None
    parts: list[dict[str, JsonValue]] | None = None
    delivery_mode: QueueDeliveryMode | None = None


# ==================== 5. Dual-Mode Rewind & Restore (D4) ====================


class RewindRequest(_StrictModel):
    """双模式非破坏性 Rewind 请求（默认保留磁盘改动）。"""

    before_node_id: str = Field(min_length=1)
    revert_files: bool = False


class RewindResponse(_StrictModel):
    """非破坏性 Rewind 结果，用于回填 Composer 草稿与附件。"""

    rewind_id: str
    new_head_node_id: str | None = None
    discarded_count: int = Field(ge=0)
    prefill_text: str
    prefill_attachments: tuple[dict[str, Any], ...] = ()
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


# ==================== 6. Fork / btw Dual Exits / Zero-Interrupt Handover (D3) ====================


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
    """零中断 `Hand to bot` 移交请求。"""

    target_bot_id: str = Field(min_length=1)
    instruction: str | None = None
    harness_policy: HandoverHarnessPolicy = "keep_current"
    handoff_strategy: HandoffStrategy = "latest_status"
    expected_revision: int | None = Field(default=None, ge=1)


class HandoverResponse(_StrictModel):
    """零中断 `Hand to bot` 移交响应。"""

    mode: HandoverHarnessPolicy
    session: SessionResponse
    source_session_id: str
    previous_bot_id: str
    target_bot_id: str
    worktree_owner_updated: bool
    pending_harness_switch: str | None = None
    instruction_run_id: str | None = None
    instruction_queue_item_id: str | None = None
    active_run_interrupted: bool = False


# ==================== 7. Stop & Resume (D12) ====================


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
