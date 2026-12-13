# pyright: strict
"""Ello 控制面领域枚举类型、表名清单、锚点结构与 ULID 前缀生成器。"""

from __future__ import annotations

import secrets
import time
from typing import Any, Literal

from pydantic import BaseModel, ConfigDict, Field

from ello.core.database import ChangeAction

type SessionPermissionMode = Literal["ask", "accept_edits", "smart_auto", "full_access"]
type BotPermissionMode = Literal["inherit", "ask", "accept_edits", "smart_auto", "full_access"]
type ComputerTarget = Literal["local", "cloud"]
type WhoCanAskMode = Literal["owner_only", "whitelist", "any_connector_peer"]
type ProjectAccessRole = Literal["member", "readonly"]
type KanbanStatus = Literal["todo", "in_progress", "in_review", "done"]
type SleepState = Literal["active", "sleeping"]
type SessionKind = Literal["home", "project", "btw", "delegation", "workflow"]
type RunStatus = Literal[
    "queued",
    "running",
    "waiting_for_user",
    "waiting_for_peer",
    "completed",
    "failed",
    "cancelled",
    "interrupted",
]
type RunTriggerKind = Literal[
    "user",
    "workflow",
    "delegation",
    "connector",
    "approval_resume",
    "mailbox_wake",
    "memory_tidy",
]
type SwarmTaskStatus = Literal["pending", "running", "blocked", "completed", "failed", "cancelled"]
type SwarmTaskLifecycleStatus = Literal[
    "pending",
    "ready",
    "running",
    "awaiting_verification",
    "blocked",
    "completed",
    "failed",
    "cancelled",
]
type SwarmDispatchStatus = Literal["running", "completed", "failed", "stale", "cancelled", "circuit_broken"]
type WorktreeLeaseMode = Literal["exclusive", "shared_readonly"]
type VerificationVerdict = Literal["approved", "changes_requested"]
type OnceWaitState = Literal["armed", "fired", "expired", "cancelled"]
type BotMessageKind = Literal["task", "question", "reply", "broadcast", "handoff", "status"]
type BotMessageStatus = Literal["pending", "delivered", "consumed", "expired"]
type QueueDeliveryMode = Literal["auto", "steer", "queue"]
type QueueItemStatus = Literal["queued", "steering", "injected", "consumed", "cancelled"]
type InboxKind = Literal[
    "cmd",
    "choice",
    "fail",
    "memory_candidate",
    "browser_handoff",
    "browser_write",
    "computer_foreground",
]
type InboxState = Literal["pending", "resolved", "rejected", "ignored", "expired"]
type WorkflowTriggerKind = Literal["cron", "interval", "event", "manual"]
type WorkflowOverlapPolicy = Literal["skip", "queue", "parallel"]
type WorkflowDeliveryPolicy = Literal["always", "on_non_empty", "on_alert", "never"]
type WorkflowLastStatus = Literal["idle", "running", "completed", "failed", "skipped_precheck"]
type WorkflowRunSource = Literal["schedule", "manual", "event"]
type WorkflowRunStatus = Literal["queued", "prechecking", "skipped_precheck", "running", "completed", "failed"]
type WorkflowDeliveryStatus = Literal["pending", "sent", "failed", "skipped"]
type ConnectorTransportMode = Literal["forward", "reverse", "websocket", "polling"]
type ConnectorConnectionState = Literal["connected", "connecting", "disconnected", "error"]
type OutboxKind = Literal["reply", "proactive", "inbox_prompt", "workflow"]
type OutboxStatus = Literal["pending", "sending", "sent", "uncertain", "dead", "cancelled"]
type CodeCommentSide = Literal["file", "new", "old"]
type CodeCommentStatus = Literal["open", "sent", "resolved"]
type MemoryTidyStatus = Literal["running", "completed", "failed", "undone"]
type BrowserProfileScope = Literal["global", "project", "bot"]
type BrowserHostKind = Literal["desktop", "headless"]
type PageAnnotationIntent = Literal["change", "question"]
type PageAnnotationPriority = Literal["low", "normal", "high"]
type PageAnnotationStatus = Literal["draft", "sent", "resolved"]
# ChangeAction 权威定义位于 ello.core.database，此处保留重导出以遵守 models -> core 单向依赖
type WorkItemStatus = Literal["planned", "in_progress", "needs_you", "waiting", "done", "cancelled"]
type WorkItemPriority = Literal["p0", "p1", "p2", "p3"]
type WorkItemCommentAuthorKind = Literal["user", "bot", "system"]
type WorkItemLinkKind = Literal[
    "session",
    "inbox_item",
    "swarm_task",
    "swarm_dispatch",
    "github_pr",
    "github_issue",
    "browser_tab",
    "url",
]
type GitHubObjectKind = Literal["pr", "issue"]
type GitHubObjectState = Literal["draft", "open", "merged", "closed"]
type GitHubMergeableState = Literal["mergeable", "conflicted", "unknown"]
type GitHubCiStatus = Literal["passed", "failed", "pending", "neutral"]
type DeviceRole = Literal["ui_client", "execution_node"]
type DevicePlatform = Literal["macos", "windows", "linux", "android", "web"]
type PairingTransportHint = Literal["direct", "relay"]

SESSION_PERMISSION_MODES: tuple[SessionPermissionMode, ...] = (
    "ask",
    "accept_edits",
    "smart_auto",
    "full_access",
)
BOT_PERMISSION_MODES: tuple[BotPermissionMode, ...] = (
    "inherit",
    "ask",
    "accept_edits",
    "smart_auto",
    "full_access",
)

RESERVED_TABLE_PREFIXES: tuple[str, ...] = ("kb_", "canvas_")

CORE_BUSINESS_TABLES: tuple[str, ...] = (
    "bots",
    "projects",
    "bot_projects",
    "worktrees",
    "worktree_leases",
    "retired_worktree_names",
    "sessions",
    "session_nodes",
    "session_rewinds",
    "session_harness_threads",
    "runs",
    "run_queue_items",
    "inbox_items",
    "workflows",
    "workflow_runs",
    "once_waits",
    "connectors",
    "connector_whitelist",
    "connector_bot_acl",
    "connector_routes",
    "outbox_items",
    "code_comments",
    "memory_tidy_runs",
    "swarm_tasks",
    "swarm_dispatches",
    "verification_receipts",
    "swarm_telemetry_summaries",
    "bot_messages",
    "mailbox_deliveries",
    "work_items",
    "work_item_comments",
    "work_item_links",
    "item_dependencies",
    "bot_folders",
    "github_object_snapshots",
    "paired_devices",
    "pairing_sessions",
)

BROWSER_RESERVED_TABLES: tuple[str, ...] = (
    "browser_profiles",
    "browser_tabs",
    "page_annotations",
)

SYSTEM_TABLES: tuple[str, ...] = (
    "change_events",
    "idempotency_keys",
    "app_settings",
)

TABLE_NAMES: frozenset[str] = frozenset(
    (*CORE_BUSINESS_TABLES, *BROWSER_RESERVED_TABLES, *SYSTEM_TABLES),
)

ID_PREFIX_BOT = "bot_"
ID_PREFIX_PROJECT = "proj_"
ID_PREFIX_WORKTREE = "wt_"
ID_PREFIX_SESSION = "sess_"
ID_PREFIX_SESSION_NODE = "nd_"
ID_PREFIX_SESSION_REWIND = "rw_"
ID_PREFIX_RUN = "run_"
ID_PREFIX_RUN_QUEUE = "rq_"
ID_PREFIX_INBOX = "inb_"
ID_PREFIX_WORKFLOW = "wf_"
ID_PREFIX_WORKFLOW_RUN = "wfr_"
ID_PREFIX_CONNECTOR = "conn_"
ID_PREFIX_OUTBOX = "obx_"
ID_PREFIX_CODE_COMMENT = "cmt_"
ID_PREFIX_MEMORY_TIDY = "mtr_"
ID_PREFIX_BROWSER_PROFILE = "bprof_"
ID_PREFIX_BROWSER_TAB = "btab_"
ID_PREFIX_PAGE_ANNOTATION = "pann_"
ID_PREFIX_SWARM = "swarm_"
ID_PREFIX_SWARM_TASK = "stask_"
ID_PREFIX_SWARM_DISPATCH = "sdsp_"
ID_PREFIX_VERIFICATION_RECEIPT = "vrc_"
ID_PREFIX_ONCE_WAIT = "wait_"
ID_PREFIX_BOT_MESSAGE = "bmsg_"
ID_PREFIX_MAIL_THREAD = "mthd_"
ID_PREFIX_WORK_ITEM = "witem_"
ID_PREFIX_WORK_ITEM_COMMENT = "wicmt_"
ID_PREFIX_WORK_ITEM_LINK = "wilnk_"
ID_PREFIX_BOT_FOLDER = "bfld_"
ID_PREFIX_GITHUB_SNAPSHOT = "ghs_"
ID_PREFIX_DEVICE = "dev_"
ID_PREFIX_PAIRING_SESSION = "pair_"

_CROCKFORD_ALPHABET = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"


def _encode_crockford(value: int, length: int) -> str:
    chars = ["0"] * length
    for idx in range(length - 1, -1, -1):
        chars[idx] = _CROCKFORD_ALPHABET[value & 0x1F]
        value >>= 5
    return "".join(chars)


def generate_id(prefix: str) -> str:
    """生成带稳定前缀的时间排序 ULID 标识（例如 `bot_01J...`、`btab_01J...`）。"""
    ts_ms = int(time.time() * 1000) & ((1 << 48) - 1)
    rand_bits = secrets.randbits(80)
    return f"{prefix}{_encode_crockford(ts_ms, 10)}{_encode_crockford(rand_bits, 16)}"


class AnnotationRect(BaseModel):
    """页面或文档批注的矩形边界坐标。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    x: float
    y: float
    width: float = Field(ge=0)
    height: float = Field(ge=0)


class AnnotationAnchor(BaseModel):
    """统一的批注定位锚点子结构（对应 `page_annotations.payload_json["anchor"]`）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    kind: str = Field(min_length=1)
    uri: str = Field(min_length=1)
    quote: str | None = None
    selector: str | None = None
    rect: AnnotationRect | None = None


class ContextBreakdown(BaseModel):
    """精确整型 7 行上下文构成明细。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    precision: Literal["exact", "estimated"] = "exact"
    system_prompt: int = Field(default=0, ge=0)
    system_tools: int = Field(default=0, ge=0)
    skills: int = Field(default=0, ge=0)
    memory_files: int = Field(default=0, ge=0)
    messages: int = Field(default=0, ge=0)
    autocompact_buffer: int = Field(default=0, ge=0)
    free_space: int = Field(default=0, ge=0)


def validate_page_annotation_payload(payload: dict[str, Any]) -> dict[str, Any]:
    """校验 `page_annotations.payload_json` 中的 `anchor` 子键约定并返回规范字典。"""
    if "anchor" not in payload:
        raise ValueError("page_annotations payload must include 'anchor' subkey")
    anchor_raw = payload["anchor"]
    if not isinstance(anchor_raw, dict):
        raise TypeError("page_annotations payload['anchor'] must be an object")
    anchor = AnnotationAnchor.model_validate(anchor_raw)
    normalized = dict(payload)
    normalized["anchor"] = anchor.model_dump(exclude_none=True)
    return normalized


__all__ = [
    "BOT_PERMISSION_MODES",
    "BROWSER_RESERVED_TABLES",
    "CORE_BUSINESS_TABLES",
    "ID_PREFIX_BOT",
    "ID_PREFIX_BOT_FOLDER",
    "ID_PREFIX_BOT_MESSAGE",
    "ID_PREFIX_BROWSER_PROFILE",
    "ID_PREFIX_BROWSER_TAB",
    "ID_PREFIX_CODE_COMMENT",
    "ID_PREFIX_CONNECTOR",
    "ID_PREFIX_DEVICE",
    "ID_PREFIX_GITHUB_SNAPSHOT",
    "ID_PREFIX_INBOX",
    "ID_PREFIX_MAIL_THREAD",
    "ID_PREFIX_MEMORY_TIDY",
    "ID_PREFIX_ONCE_WAIT",
    "ID_PREFIX_OUTBOX",
    "ID_PREFIX_PAGE_ANNOTATION",
    "ID_PREFIX_PAIRING_SESSION",
    "ID_PREFIX_PROJECT",
    "ID_PREFIX_RUN",
    "ID_PREFIX_RUN_QUEUE",
    "ID_PREFIX_SESSION",
    "ID_PREFIX_SESSION_NODE",
    "ID_PREFIX_SESSION_REWIND",
    "ID_PREFIX_SWARM",
    "ID_PREFIX_SWARM_DISPATCH",
    "ID_PREFIX_SWARM_TASK",
    "ID_PREFIX_VERIFICATION_RECEIPT",
    "ID_PREFIX_WORKFLOW",
    "ID_PREFIX_WORKFLOW_RUN",
    "ID_PREFIX_WORKTREE",
    "ID_PREFIX_WORK_ITEM",
    "ID_PREFIX_WORK_ITEM_COMMENT",
    "ID_PREFIX_WORK_ITEM_LINK",
    "RESERVED_TABLE_PREFIXES",
    "SESSION_PERMISSION_MODES",
    "SYSTEM_TABLES",
    "TABLE_NAMES",
    "AnnotationAnchor",
    "AnnotationRect",
    "BotMessageKind",
    "BotMessageStatus",
    "BotPermissionMode",
    "BrowserHostKind",
    "BrowserProfileScope",
    "ChangeAction",
    "CodeCommentSide",
    "CodeCommentStatus",
    "ComputerTarget",
    "ConnectorConnectionState",
    "ConnectorTransportMode",
    "ContextBreakdown",
    "DevicePlatform",
    "DeviceRole",
    "GitHubCiStatus",
    "GitHubMergeableState",
    "GitHubObjectKind",
    "GitHubObjectState",
    "InboxKind",
    "InboxState",
    "KanbanStatus",
    "MemoryTidyStatus",
    "OnceWaitState",
    "OutboxKind",
    "OutboxStatus",
    "PageAnnotationIntent",
    "PageAnnotationPriority",
    "PageAnnotationStatus",
    "PairingTransportHint",
    "ProjectAccessRole",
    "QueueDeliveryMode",
    "QueueItemStatus",
    "RunStatus",
    "RunTriggerKind",
    "SessionKind",
    "SessionPermissionMode",
    "SleepState",
    "SwarmDispatchStatus",
    "SwarmTaskLifecycleStatus",
    "SwarmTaskStatus",
    "VerificationVerdict",
    "WhoCanAskMode",
    "WorkItemCommentAuthorKind",
    "WorkItemLinkKind",
    "WorkItemPriority",
    "WorkItemStatus",
    "WorkflowDeliveryPolicy",
    "WorkflowDeliveryStatus",
    "WorkflowLastStatus",
    "WorkflowOverlapPolicy",
    "WorkflowRunSource",
    "WorkflowRunStatus",
    "WorkflowTriggerKind",
    "WorktreeLeaseMode",
    "generate_id",
    "validate_page_annotation_payload",
]
