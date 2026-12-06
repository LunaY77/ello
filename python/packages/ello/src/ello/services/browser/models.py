# pyright: strict
"""浏览器控制面领域模型：严格统一 `browser_tab_id`、`browser_batch`、增量快照与执行上下文。"""

from __future__ import annotations

import re
from collections.abc import Mapping
from enum import StrEnum, unique
from typing import Literal, Self, cast

from pydantic import BaseModel, ConfigDict, Field, JsonValue, model_validator

from ello.models.enums import (
    ID_PREFIX_BROWSER_TAB,
    BotPermissionMode,
    BrowserHostKind,
    BrowserProfileScope,
    SessionPermissionMode,
)
from ello.services.inbox.models import BrowserHandoffReason
from ello.services.permissions.models import PermissionPolicy
from ello.services.realtime.session_bus import HarnessId
from ello_agent.secrets import SecretRef

type BrowserActionKind = Literal[
    "goto",
    "click",
    "fill",
    "type",
    "select",
    "press",
    "scroll",
    "hover",
    "wait",
    "upload",
    "dialog",
    "eval",
    "read",
    "screenshot",
    "snapshot",
]

type RealtimeHandoffReason = Literal["passkey", "captcha", "login", "payment", "permission", "other"]
type BrowserControlOwner = Literal["agent", "human"]

_BOT_OWNER_RE = re.compile(r"^bot:[A-Za-z0-9._-]+$")


@unique
class HandoffCategory(StrEnum):
    """18 类需人类接管的浏览器边界事件枚举。"""

    PASSKEY_WEBAUTHN = "passkey_webauthn"
    OAUTH_SSO = "oauth_sso"
    TWO_FACTOR_OTP = "two_factor_otp"
    CAPTCHA_TURNSTILE = "captcha_turnstile"
    PAYMENT_CHECKOUT = "payment_checkout"
    FILE_PICKER = "file_picker"
    OS_PERMISSION_NOTIFICATIONS = "os_permission_notifications"
    OS_PERMISSION_GEOLOCATION = "os_permission_geolocation"
    OS_PERMISSION_CAMERA = "os_permission_camera"
    OS_PERMISSION_MICROPHONE = "os_permission_microphone"
    OS_PERMISSION_CLIPBOARD = "os_permission_clipboard"
    OS_PERMISSION_USB_BLUETOOTH = "os_permission_usb_bluetooth"
    OS_PERMISSION_LOCAL_NETWORK = "os_permission_local_network"
    PASSWORD_MANAGER_DIALOG = "_".join(("password", "manager", "dialog"))
    LOGIN_WALL = "login_wall"
    NATIVE_DIALOG_PRINT = "native_dialog_print"
    CERTIFICATE_CLIENT_AUTH = "certificate_client_auth"
    MANUAL_TAKEOVER = "manual_takeover"


def reject_browser_page_id(data: object) -> object:
    """强制拒绝已废弃的 `browser_page_id` 字段，贯彻统一 `browser_tab_id` 约定。"""
    if isinstance(data, Mapping):
        mapping = cast(Mapping[object, object], data)
        if "browser_page_id" in mapping:
            raise ValueError("Use 'browser_tab_id' instead of forbidden 'browser_page_id' (decision A2).")
        return mapping
    return data


def validate_opened_by(value: str) -> str:
    """校验标签页归属标识：仅允许 `user` 或 `bot:<id>`。"""
    cleaned = value.strip()
    if cleaned == "user":
        return cleaned
    if _BOT_OWNER_RE.match(cleaned):
        return cleaned
    raise ValueError(f"opened_by must be 'user' or 'bot:<id>', got {value!r}")


def validate_browser_tab_id(value: str) -> str:
    """校验 `browser_tab_id` 必须使用统一 `btab_` 前缀。"""
    cleaned = value.strip()
    if not cleaned.startswith(ID_PREFIX_BROWSER_TAB) or len(cleaned) <= len(ID_PREFIX_BROWSER_TAB):
        raise ValueError(f"browser_tab_id must start with {ID_PREFIX_BROWSER_TAB!r}, got {value!r}")
    return cleaned


class HandoffDetection(BaseModel):
    """单次 18 类人工接管边界命中结果。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    category: HandoffCategory
    inbox_reason: BrowserHandoffReason
    realtime_reason: RealtimeHandoffReason
    origin: str = Field(min_length=1)
    matched_signal: str = Field(min_length=1)
    instruction: str = Field(min_length=1)


class BrowserProfileView(BaseModel):
    """浏览器 Profile 分区的不可变领域视图。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str = Field(min_length=1)
    name: str = Field(min_length=1)
    scope_kind: BrowserProfileScope
    owner_id: str | None = None
    partition_key: str = Field(min_length=1)
    created_at: str = Field(min_length=1)


class BrowserTabView(BaseModel):
    """浏览器标签页的不可变领域视图（统一 `browser_tab_id` 与 `PageLedger` 归属信息）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    browser_tab_id: str = Field(min_length=1)
    session_id: str | None = None
    project_id: str | None = None
    profile_id: str = Field(min_length=1)
    url: str = "about:blank"
    title: str = ""
    host_kind: BrowserHostKind = "desktop"
    is_pinned: bool = False
    opened_by: str = "user"
    handoff_active: bool = False
    handoff_inbox_item_id: str | None = None
    control_owner: BrowserControlOwner = "agent"
    control_epoch: int = Field(default=0, ge=0)
    last_active_at: str = Field(min_length=1)
    created_at: str = Field(min_length=1)

    @model_validator(mode="before")
    @classmethod
    def _guard_a2(cls, data: object) -> object:
        return reject_browser_page_id(data)

    @model_validator(mode="after")
    def _validate_invariants(self) -> Self:
        validate_browser_tab_id(self.browser_tab_id)
        validate_opened_by(self.opened_by)
        return self


class CursorPosition(BaseModel):
    """可选虚拟光标坐标，用于在 Session SSE 广播 `browser.agent_cursor`。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    x: float
    y: float
    label: str | None = None


class BrowserActionRequest(BaseModel):
    """单步浏览器动作请求（支持 `SecretRef` 在最终 `fill` 边界解引用，严禁明文入库）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    action: BrowserActionKind
    url: str | None = None
    selector: str | None = None
    ref: str | None = None
    value: str | None = None
    secret_ref: SecretRef | None = None
    key: str | None = None
    expect_url: str | None = None
    delta: bool = True
    interactive_only: bool = True
    compact: bool = True
    timeout_ms: int = Field(default=15_000, ge=100, le=120_000)
    cursor: CursorPosition | None = None
    extra_args: dict[str, JsonValue] = Field(default_factory=dict)

    @model_validator(mode="before")
    @classmethod
    def _guard_a2(cls, data: object) -> object:
        return reject_browser_page_id(data)

    @model_validator(mode="after")
    def _validate_action_params(self) -> Self:
        if self.secret_ref is not None and self.value is not None:
            raise ValueError("Cannot specify both plaintext 'value' and 'secret_ref' in the same action.")
        if self.secret_ref is not None and self.action not in {"fill", "type"}:
            raise ValueError("'secret_ref' is only permitted for 'fill' or 'type' actions.")
        if self.action == "goto" and (not self.url or not self.url.strip()):
            raise ValueError("'goto' action requires non-empty 'url'.")
        return self

    def safe_audit_dict(self) -> dict[str, JsonValue]:
        """导出用于审计/Inbox/日志的安全参数字典：仅保留 `secret_ref` 句柄，绝不暴露敏感明文。"""
        data: dict[str, JsonValue] = {"action": self.action}
        if self.url is not None:
            data["url"] = self.url
        if self.selector is not None:
            data["selector"] = self.selector
        if self.ref is not None:
            data["ref"] = self.ref
        if self.secret_ref is not None:
            data["secret_ref"] = self.secret_ref.secret_ref
        elif self.value is not None:
            data["value_length"] = len(self.value)
        if self.key is not None:
            data["key"] = self.key
        if self.expect_url is not None:
            data["expect_url"] = self.expect_url
        return data


class BrowserActionEffects(BaseModel):
    """单步或批处理动作执行后的结构化副作用汇总（均已脱敏）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    url: str = ""
    title: str = ""
    navigated: bool = False
    new_tab_ids: tuple[str, ...] = ()
    console_errors: tuple[str, ...] = ()
    dialogs: tuple[str, ...] = ()
    downloads: tuple[str, ...] = ()
    blocked_print: bool = False
    delta_snapshot: str | None = None
    handoff_detected: HandoffDetection | None = None


class BrowserActionResult(BaseModel):
    """单步浏览器动作执行结果（输出已通过 `redact_tool_output()` 脱敏）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    browser_tab_id: str = Field(min_length=1)
    action: BrowserActionKind
    ok: bool
    host_kind: BrowserHostKind
    output: str = ""
    effects: BrowserActionEffects = Field(default_factory=BrowserActionEffects)
    paused_for_handoff: bool = False
    handoff_inbox_item_id: str | None = None
    approval_required: bool = False
    approval_inbox_item_id: str | None = None
    error_code: str | None = None
    error_message: str | None = None

    @model_validator(mode="before")
    @classmethod
    def _guard_a2(cls, data: object) -> object:
        return reject_browser_page_id(data)


class BrowserBatchRequest(BaseModel):
    """`browser_batch` 单轮多步合批请求。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    steps: tuple[BrowserActionRequest, ...] = Field(min_length=1, max_length=50)
    bail: bool = True
    expect_url: str | None = None

    @model_validator(mode="before")
    @classmethod
    def _guard_a2(cls, data: object) -> object:
        return reject_browser_page_id(data)


class BrowserBatchStepResult(BaseModel):
    """`browser_batch` 中单一步骤的执行回执与副作用摘要。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    index: int = Field(ge=0)
    action: BrowserActionKind
    ok: bool
    output: str = ""
    effects: BrowserActionEffects = Field(default_factory=BrowserActionEffects)
    error_code: str | None = None
    error_message: str | None = None


class BrowserBatchResult(BaseModel):
    """`browser_batch` 合批执行聚合结果（支持 `bail` 快速失败或继续执行汇总）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    browser_tab_id: str = Field(min_length=1)
    host_kind: BrowserHostKind
    ok: bool
    bail: bool
    completed_steps: int = Field(ge=0)
    total_steps: int = Field(ge=1)
    stopped_at_index: int | None = None
    paused_for_handoff: bool = False
    handoff_inbox_item_id: str | None = None
    approval_required: bool = False
    approval_inbox_item_id: str | None = None
    error_code: str | None = None
    error_message: str | None = None
    results: tuple[BrowserBatchStepResult, ...]
    final_effects: BrowserActionEffects = Field(default_factory=BrowserActionEffects)

    @model_validator(mode="before")
    @classmethod
    def _guard_a2(cls, data: object) -> object:
        return reject_browser_page_id(data)


class BrowserSnapshotResult(BaseModel):
    """页面 DOM/无障碍快照结果（支持 `--delta` 增量压缩与密码定长遮罩）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    browser_tab_id: str = Field(min_length=1)
    host_kind: BrowserHostKind
    url: str = ""
    title: str = ""
    snapshot: str = ""
    is_delta: bool = False
    changed_lines: int = Field(default=0, ge=0)
    full_char_count: int = Field(default=0, ge=0)
    output_char_count: int = Field(default=0, ge=0)
    savings_ratio: float = Field(default=0.0, ge=0.0, le=1.0)
    preserved_refs: tuple[str, ...] = ()

    @model_validator(mode="before")
    @classmethod
    def _guard_a2(cls, data: object) -> object:
        return reject_browser_page_id(data)


class BrowserExecutionContext(BaseModel):
    """单次浏览器调用携带的权限、会话、路由与执行主体上下文。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    bot_id: str = Field(default="bot_system", min_length=1)
    session_id: str | None = None
    run_id: str | None = None
    session_permission_mode: SessionPermissionMode = "accept_edits"
    bot_permission_mode: BotPermissionMode = "inherit"
    permission_policy: PermissionPolicy = Field(default_factory=PermissionPolicy)
    computer_target: str | None = None
    is_background_workflow: bool = False
    preferred_host_id: str | None = None
    harness: HarnessId = "native"
    actor: str = "user"
    wait_for_approval: bool = False

    @model_validator(mode="after")
    def _validate_actor(self) -> Self:
        validate_opened_by(self.actor)
        return self


__all__ = [
    "BrowserActionEffects",
    "BrowserActionKind",
    "BrowserActionRequest",
    "BrowserActionResult",
    "BrowserBatchRequest",
    "BrowserBatchResult",
    "BrowserBatchStepResult",
    "BrowserExecutionContext",
    "BrowserProfileView",
    "BrowserSnapshotResult",
    "BrowserTabView",
    "CursorPosition",
    "HandoffCategory",
    "HandoffDetection",
    "RealtimeHandoffReason",
    "reject_browser_page_id",
    "validate_browser_tab_id",
    "validate_opened_by",
]
