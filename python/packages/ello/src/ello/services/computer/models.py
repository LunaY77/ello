# pyright: strict
"""Computer Use 控制面强类型 Pydantic 模型：MIT `cua-driver` 状态、安全动作、诚实三态校验与执行上下文。"""

from __future__ import annotations

from enum import StrEnum, unique
from typing import Literal, Self

from pydantic import BaseModel, ConfigDict, Field, JsonValue, model_validator

from ello.models.enums import BotPermissionMode, SessionPermissionMode
from ello.services.permissions.models import PermissionPolicy
from ello.services.realtime.session_bus import HarnessId
from ello_agent.secrets import SecretRef

type ComputerActionKind = Literal[
    "click",
    "double_click",
    "right_click",
    "set_value",
    "type",
    "press",
    "hotkey",
    "scroll",
    "drag",
]
type ComputerDeliveryMode = Literal["background", "foreground"]
type ComputerScope = Literal["window", "desktop"]
type ComputerScrollDirection = Literal["up", "down", "left", "right"]


@unique
class VerificationState(StrEnum):
    """动作执行后诚实三态校验结果（杜绝假点击幻觉）。"""

    VERIFIED = "verified"
    UNVERIFIED = "unverified"
    CONTRADICTED = "contradicted"


class ActionVerification(BaseModel):
    """执行后校验归一化摘要：严格区分 `verified` / `unverified` / `contradicted`。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    state: VerificationState
    reason: str = Field(min_length=1)
    effect: str = "unknown"
    route: str = "unknown"
    delivery_mode: str = "unknown"
    committed: str | None = None
    observed_value: str | None = None
    expected_value: str | None = None
    follow_up_hint: str | None = None


class ComputerPermissionsGuidance(BaseModel):
    """macOS TCC 权限缺失时的系统设置引导路径。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    accessibility_settings_url: str = "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility"
    screen_recording_settings_url: str = "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture"
    message: str | None = None


class ComputerPermissionsStatus(BaseModel):
    """宿主机 macOS Accessibility / Screen Recording 授权状态。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    accessibility: bool = False
    screen_recording: bool = False
    granted: bool = False
    guidance: ComputerPermissionsGuidance = Field(default_factory=ComputerPermissionsGuidance)


class ComputerConfigState(BaseModel):
    """`$ELLO_HOME/computer-use.json` 持久化开关状态（默认关闭）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    enabled: bool = False
    source: Literal["default_off", "config_file", "env"] = "default_off"
    config_path: str = Field(min_length=1)
    updated_at: str | None = None


class ComputerStatusResult(BaseModel):
    """`ello computer status --json` 聚合状态：总开关、宿主在线态、MIT `cua-driver` 元数据与 TCC 权限。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    enabled: bool
    toggle_source: Literal["default_off", "config_file", "env"]
    config_path: str
    desktop_host_online: bool
    host_id: str | None = None
    driver: Literal["cua-driver"] = "cua-driver"
    driver_version: str | None = None
    license: Literal["MIT"] = "MIT"
    embedded: bool = True
    platform: str | None = None
    available: bool = False
    permissions: ComputerPermissionsStatus = Field(default_factory=ComputerPermissionsStatus)
    error: str | None = None


class ComputerWindowBounds(BaseModel):
    """原生桌面窗口几何边界。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    x: float = 0.0
    y: float = 0.0
    width: float = 0.0
    height: float = 0.0


class ComputerWindowInfo(BaseModel):
    """单个可操作桌面窗口元数据（`window_id` 统一以字符串承载 64-bit 整型防精度丢失）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    window_id: str = Field(min_length=1)
    pid: int
    app_name: str
    title: str = ""
    is_on_screen: bool = True
    minimized: bool = False
    bounds: ComputerWindowBounds = Field(default_factory=ComputerWindowBounds)


class ComputerAppInfo(BaseModel):
    """单个已过 L3 过滤的桌面应用及其窗口列表。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    pid: int | None = None
    name: str = Field(min_length=1)
    bundle_id: str | None = None
    running: bool = True
    active: bool = False
    windows: tuple[ComputerWindowInfo, ...] = ()


class ComputerAppsResult(BaseModel):
    """`ello computer apps --json` 返回的可操作应用与窗口清单。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: bool = True
    driver: Literal["cua-driver"] = "cua-driver"
    host_id: str | None = None
    permissions: ComputerPermissionsStatus = Field(default_factory=ComputerPermissionsStatus)
    apps: tuple[ComputerAppInfo, ...] = ()
    error_code: str | None = None
    error_message: str | None = None


class ComputerSnapshotElement(BaseModel):
    """窗口无障碍树单个元素节点（密码框明文已强制遮罩）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    element_index: int = 0
    element_token: str | None = None
    role: str = ""
    depth: int = 0
    label: str | None = None
    value: str | None = None
    enabled: bool | None = None
    selected: bool | None = None
    is_password: bool = False
    actions: tuple[str, ...] = ()


class ComputerSnapshotRequest(BaseModel):
    """桌面窗口无障碍树快照请求。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    app: str | None = None
    bundle_id: str | None = None
    pid: int | None = None
    window_id: str | None = None
    query: str | None = None
    max_elements: int = Field(default=200, ge=1, le=1000)
    max_depth: int | None = Field(default=None, ge=1, le=64)

    @model_validator(mode="after")
    def _require_target(self) -> Self:
        if not any((self.app, self.bundle_id, self.pid is not None, self.window_id)):
            raise ValueError("At least one of 'app', 'bundle_id', 'pid', or 'window_id' is required.")
        return self


class ComputerSnapshotResult(BaseModel):
    """桌面窗口无障碍树快照结果。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: bool = True
    driver: Literal["cua-driver"] = "cua-driver"
    host_id: str | None = None
    snapshot_id: str | None = None
    pid: int | None = None
    window_id: str | None = None
    app_name: str | None = None
    bundle_id: str | None = None
    window_title: str = ""
    tree_markdown: str = ""
    elements: tuple[ComputerSnapshotElement, ...] = ()
    element_count: int = 0
    total_element_count: int = 0
    degraded: bool = False
    degraded_reason: str | None = None
    truncated: bool = False
    truncation_hint: str | None = None
    error_code: str | None = None
    error_message: str | None = None


class ComputerActionRequest(BaseModel):
    """受控桌面动作请求：默认 `delivery_mode='background'` 与 `scope='window'`，敏感文本支持 `SecretRef`。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    action: ComputerActionKind
    app: str | None = None
    bundle_id: str | None = None
    pid: int | None = None
    window_id: str | None = None
    scope: ComputerScope = "window"
    delivery_mode: ComputerDeliveryMode = "background"
    ref: str | None = None
    x: float | None = None
    y: float | None = None
    to_x: float | None = None
    to_y: float | None = None
    text: str | None = None
    value: str | None = None
    secret_ref: SecretRef | None = None
    sensitive_input: bool = False
    key: str | None = None
    modifiers: tuple[str, ...] = ()
    keys: tuple[str, ...] = ()
    direction: ComputerScrollDirection = "down"
    amount: int = Field(default=3, ge=1, le=50)
    expected_value: str | None = None

    @model_validator(mode="after")
    def _validate_request(self) -> Self:
        if self.secret_ref is not None and (self.text is not None or self.value is not None):
            raise ValueError("Cannot specify both plaintext 'text'/'value' and 'secret_ref' in the same action.")
        if self.secret_ref is not None and self.action not in {"type", "set_value"}:
            raise ValueError("'secret_ref' is only permitted for 'type' or 'set_value' actions.")
        if self.scope == "window" and not any((self.app, self.bundle_id, self.pid is not None, self.window_id)):
            raise ValueError(
                "Window-scoped computer action requires at least one of 'app', 'bundle_id', 'pid', or 'window_id'."
            )
        if self.action == "press" and (not self.key or not self.key.strip()):
            raise ValueError("'press' action requires non-empty 'key'.")
        if self.action == "press" and self.keys:
            raise ValueError("'press' action cannot combine 'keys' with 'key'; use 'hotkey' for key combos.")
        if self.action == "hotkey" and not self.keys:
            raise ValueError("'hotkey' action requires non-empty 'keys'.")
        if self.action == "hotkey" and (self.key is not None or self.modifiers):
            raise ValueError("'hotkey' action cannot combine 'key'/'modifiers' with 'keys'.")
        if self.action == "set_value" and not self.ref:
            raise ValueError("'set_value' action requires 'ref' (element_token from snapshot).")
        if self.action == "drag" and any(v is None for v in (self.x, self.y, self.to_x, self.to_y)):
            raise ValueError("'drag' action requires 'x', 'y', 'to_x', and 'to_y'.")
        return self

    def safe_audit_dict(self) -> dict[str, JsonValue]:
        """导出用于权限审批、Inbox 卡片与日志的安全参数字典，绝不暴露敏感明文。"""
        optional_scalars: tuple[tuple[str, JsonValue | None], ...] = (
            ("app", self.app),
            ("bundle_id", self.bundle_id),
            ("pid", self.pid),
            ("window_id", self.window_id),
            ("ref", self.ref),
            ("key", self.key),
        )
        data: dict[str, JsonValue] = {
            "action": self.action,
            "scope": self.scope,
            "delivery_mode": self.delivery_mode,
            **{k: v for k, v in optional_scalars if v is not None},
        }
        if self.x is not None and self.y is not None:
            data["x"] = self.x
            data["y"] = self.y
        if self.secret_ref is not None:
            data["secret_ref"] = self.secret_ref.secret_ref
            data["sensitive_input"] = True
        elif self.text is not None:
            data["text_length"] = len(self.text)
            if self.sensitive_input:
                data["sensitive_input"] = True
        elif self.value is not None:
            data["value_length"] = len(self.value)
            if self.sensitive_input:
                data["sensitive_input"] = True
        if self.modifiers:
            data["modifiers"] = list(self.modifiers)
        if self.keys:
            data["keys"] = list(self.keys)
        return data


class ComputerActionResult(BaseModel):
    """受控桌面动作最终结果（包含诚实三态校验 `verification`）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: bool
    driver: Literal["cua-driver"] = "cua-driver"
    host_id: str | None = None
    action: ComputerActionKind
    app_name: str | None = None
    bundle_id: str | None = None
    window_id: str | None = None
    summary: str = ""
    verification: ActionVerification
    approval_required: bool = False
    approval_inbox_item_id: str | None = None
    error_code: str | None = None
    error_message: str | None = None


class ComputerScreenshotRequest(BaseModel):
    """桌面单窗或整屏截图请求（默认单窗 `ScreenCaptureKit` 后台截屏，绝不抢焦点）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    app: str | None = None
    bundle_id: str | None = None
    pid: int | None = None
    window_id: str | None = None
    scope: ComputerScope = "window"
    max_image_dimension: int | None = Field(default=1600, ge=128, le=8192)

    @model_validator(mode="after")
    def _validate_target(self) -> Self:
        if self.scope == "window" and not any((self.app, self.bundle_id, self.pid is not None, self.window_id)):
            raise ValueError(
                "Window-scoped screenshot requires at least one of 'app', 'bundle_id', 'pid', or 'window_id'."
            )
        return self


class ComputerScreenshotResult(BaseModel):
    """桌面截图返回载荷。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: bool = True
    driver: Literal["cua-driver"] = "cua-driver"
    host_id: str | None = None
    scope: ComputerScope = "window"
    pid: int | None = None
    window_id: str | None = None
    app_name: str | None = None
    bundle_id: str | None = None
    window_title: str = ""
    mime_type: str = "image/png"
    data_base64: str = ""
    width: int | None = None
    height: int | None = None
    frame_valid: bool = True
    approval_required: bool = False
    approval_inbox_item_id: str | None = None
    error_code: str | None = None
    error_message: str | None = None


class ComputerExecutionContext(BaseModel):
    """单次 Computer Use 调用携带的权限、会话与审批上下文。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    bot_id: str = Field(default="bot_system", min_length=1)
    session_id: str | None = None
    run_id: str | None = None
    session_permission_mode: SessionPermissionMode = "accept_edits"
    bot_permission_mode: BotPermissionMode = "inherit"
    permission_policy: PermissionPolicy = Field(default_factory=PermissionPolicy)
    preferred_host_id: str | None = None
    harness: HarnessId = "native"
    wait_for_approval: bool = False
    platform: str | None = None


__all__ = [
    "ActionVerification",
    "ComputerActionKind",
    "ComputerActionRequest",
    "ComputerActionResult",
    "ComputerAppInfo",
    "ComputerAppsResult",
    "ComputerConfigState",
    "ComputerDeliveryMode",
    "ComputerExecutionContext",
    "ComputerPermissionsGuidance",
    "ComputerPermissionsStatus",
    "ComputerScope",
    "ComputerScreenshotRequest",
    "ComputerScreenshotResult",
    "ComputerScrollDirection",
    "ComputerSnapshotElement",
    "ComputerSnapshotRequest",
    "ComputerSnapshotResult",
    "ComputerStatusResult",
    "ComputerWindowBounds",
    "ComputerWindowInfo",
    "VerificationState",
]
