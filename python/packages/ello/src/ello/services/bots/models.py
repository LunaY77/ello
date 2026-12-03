# pyright: strict
"""多 Bot 领域模型：配置态与只读 `runtime_summary` 严格分离，纯 `string` 无 `LocalizedText`。"""

from __future__ import annotations

import re
from typing import Literal

from pydantic import BaseModel, ConfigDict, Field, field_validator

from ello.models.enums import BotPermissionMode, ComputerTarget, ProjectAccessRole, WhoCanAskMode
from ello.services.memory import BotMemoryStats

from .errors import InvalidBotHandleError

BOT_HANDLE_PATTERN = r"^[a-z0-9][a-z0-9-]{1,23}$"
_BOT_HANDLE_RE = re.compile(BOT_HANDLE_PATTERN)

type ReasoningEffortLevel = Literal["none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"]
type BotDeleteMode = Literal["archive", "hard"]


def validate_bot_handle(handle: str) -> str:
    """校验 Bot 可变短名 `handle` 满足 `^[a-z0-9][a-z0-9-]{1,23}$`。"""
    if not _BOT_HANDLE_RE.fullmatch(handle):
        raise InvalidBotHandleError(
            f"Invalid bot handle {handle!r}: must match {BOT_HANDLE_PATTERN}.",
            details={"handle": handle, "pattern": BOT_HANDLE_PATTERN},
        )
    return handle


class _FrozenModel(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")


class BotToolsConfig(_FrozenModel):
    """Bot 能力开关配置。"""

    web: bool = True
    browser: bool = False
    terminal: bool = True
    computer_use: bool = False


class BotPatrolConfig(_FrozenModel):
    """Bot 定时巡检配置。"""

    enabled: bool = False
    every_sec: int = Field(default=14400, ge=60)
    precheck_cmd: str | None = None


class BotMemoryTidyConfig(_FrozenModel):
    """Bot 自动记忆整理配置。"""

    enabled: bool = True
    cron: str = Field(default="0 4 * * *", min_length=1)
    stale_days: int = Field(default=30, ge=1)


class BotNotifyPrefs(_FrozenModel):
    """Bot 系统通知偏好配置。"""

    ask: bool = True
    done: bool = False
    fail: bool = True


class BotRuntimeSummary(_FrozenModel):
    """Bot 只读运行态派生摘要（严格独立于可写配置态，禁止客户端直接写入）。"""

    active_run_count: int = Field(default=0, ge=0)
    pending_inbox_count: int = Field(default=0, ge=0)
    unread_session_count: int = Field(default=0, ge=0)
    last_active_at: str | None = None
    next_scheduled_at: str | None = None


class BotProjectGrant(_FrozenModel):
    """Bot 对受管 Project 的访问授权记录。"""

    bot_id: str
    project_id: str
    access_role: ProjectAccessRole
    created_at: str


class CreateBotInput(_FrozenModel):
    """创建一等 Bot 实体的强类型入参（禁止未知字段与只读状态字段）。"""

    handle: str = Field(min_length=2, max_length=24)
    display_name: str = Field(min_length=1, max_length=120)
    role: str = Field(default="", max_length=500)
    icon: str = Field(default="code", min_length=1, max_length=64)
    color: str = Field(default="indigo", min_length=1, max_length=64)
    avatar_ref: str | None = Field(default=None, max_length=256)
    enabled: bool = True
    paused: bool = False
    muted: bool = False
    default_harness_id: str = Field(default="native", min_length=1, max_length=64)
    default_model: str | None = Field(default=None, max_length=128)
    fallback_model: str | None = Field(default=None, max_length=128)
    default_effort: ReasoningEffortLevel = "medium"
    default_fast: bool = False
    default_permission_mode: BotPermissionMode = "inherit"
    computer_target: ComputerTarget = "local"
    who_can_ask: WhoCanAskMode = "owner_only"
    tools_config: BotToolsConfig = Field(default_factory=BotToolsConfig)
    allowed_skills: tuple[str, ...] = ()
    patrol_config: BotPatrolConfig = Field(default_factory=BotPatrolConfig)
    mem_tidy_config: BotMemoryTidyConfig = Field(default_factory=BotMemoryTidyConfig)
    notify_prefs: BotNotifyPrefs = Field(default_factory=BotNotifyPrefs)
    project_ids: tuple[str, ...] = ()
    initial_soul: str | None = None

    @field_validator("handle")
    @classmethod
    def _check_handle(cls, value: str) -> str:
        """校验 `handle` 符合合法字符与长度规范。"""
        return validate_bot_handle(value)

    @field_validator("display_name")
    @classmethod
    def _strip_display_name(cls, value: str) -> str:
        """去除展示名首尾空白并拒绝纯空白字符串。"""
        stripped = value.strip()
        if not stripped:
            raise ValueError("display_name must not be empty")
        return stripped


class UpdateBotInput(_FrozenModel):
    """更新 Bot 配置态的严格 PATCH 入参（强制 `expected_revision`，禁止写入只读字段）。"""

    expected_revision: int = Field(ge=1)
    handle: str | None = Field(default=None, min_length=2, max_length=24)
    display_name: str | None = Field(default=None, min_length=1, max_length=120)
    role: str | None = Field(default=None, max_length=500)
    icon: str | None = Field(default=None, min_length=1, max_length=64)
    color: str | None = Field(default=None, min_length=1, max_length=64)
    avatar_ref: str | None = Field(default=None, max_length=256)
    enabled: bool | None = None
    paused: bool | None = None
    muted: bool | None = None
    default_harness_id: str | None = Field(default=None, min_length=1, max_length=64)
    default_model: str | None = Field(default=None, max_length=128)
    fallback_model: str | None = Field(default=None, max_length=128)
    default_effort: ReasoningEffortLevel | None = None
    default_fast: bool | None = None
    default_permission_mode: BotPermissionMode | None = None
    computer_target: ComputerTarget | None = None
    who_can_ask: WhoCanAskMode | None = None
    tools_config: BotToolsConfig | None = None
    allowed_skills: tuple[str, ...] | None = None
    patrol_config: BotPatrolConfig | None = None
    mem_tidy_config: BotMemoryTidyConfig | None = None
    notify_prefs: BotNotifyPrefs | None = None
    project_ids: tuple[str, ...] | None = None

    @field_validator("handle")
    @classmethod
    def _check_handle(cls, value: str | None) -> str | None:
        """非空时校验更新后的 `handle` 格式。"""
        if value is None:
            return None
        return validate_bot_handle(value)

    @field_validator("display_name")
    @classmethod
    def _strip_display_name(cls, value: str | None) -> str | None:
        """非空时去除展示名首尾空白并拒绝纯空白。"""
        if value is None:
            return None
        stripped = value.strip()
        if not stripped:
            raise ValueError("display_name must not be empty")
        return stripped


class BotView(_FrozenModel):
    """Bot 完整资源视图：配置态字段与只读 `runtime_summary` 明确分层。"""

    id: str
    handle: str
    display_name: str
    role: str
    icon: str
    color: str
    avatar_ref: str | None = None
    enabled: bool
    paused: bool
    muted: bool
    archived_at: str | None = None
    default_harness_id: str
    default_model: str | None = None
    fallback_model: str | None = None
    default_effort: str
    default_fast: bool
    default_permission_mode: BotPermissionMode
    computer_target: ComputerTarget
    who_can_ask: WhoCanAskMode
    tools_config: BotToolsConfig
    allowed_skills: tuple[str, ...]
    patrol_config: BotPatrolConfig
    mem_tidy_config: BotMemoryTidyConfig
    notify_prefs: BotNotifyPrefs
    project_ids: tuple[str, ...]
    projects: tuple[BotProjectGrant, ...]
    home_session_id: str | None = None
    soul_revision: str
    revision: int
    created_at: str
    updated_at: str
    runtime_summary: BotRuntimeSummary


class BotDetailView(BotView):
    """Bot 详情视图：附带轻量记忆统计，不夹带大段记忆全文。"""

    memory_stats: BotMemoryStats


class BotPage(_FrozenModel):
    """游标分页的 Bot 列表结果。"""

    items: tuple[BotView, ...]
    next_cursor: str | None = None
    has_more: bool = False


class DeleteBotResult(_FrozenModel):
    """Bot 删除操作（D6 软归档 / 显式移交硬删 / 显式孤儿归档）结构化结果。"""

    bot_id: str
    mode: BotDeleteMode
    hard_deleted: bool
    bot_archived: bool
    orphan_archived: bool
    archived_at: str | None = None
    reassign_to_bot_id: str | None = None
    reassigned_project_count: int = Field(default=0, ge=0)
    reassigned_connector_count: int = Field(default=0, ge=0)
    reassigned_worktree_count: int = Field(default=0, ge=0)
    reassigned_session_count: int = Field(default=0, ge=0)
    reassigned_run_count: int = Field(default=0, ge=0)
    reassigned_workflow_count: int = Field(default=0, ge=0)
    archived_session_count: int = Field(default=0, ge=0)


__all__ = [
    "BOT_HANDLE_PATTERN",
    "BotDeleteMode",
    "BotDetailView",
    "BotMemoryTidyConfig",
    "BotNotifyPrefs",
    "BotPage",
    "BotPatrolConfig",
    "BotProjectGrant",
    "BotRuntimeSummary",
    "BotToolsConfig",
    "BotView",
    "CreateBotInput",
    "DeleteBotResult",
    "ReasoningEffortLevel",
    "UpdateBotInput",
    "validate_bot_handle",
]
