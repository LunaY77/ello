"""外部连接器配置模型：按平台拆分连接器节定义并保持严格不可变校验。"""

from __future__ import annotations

from typing import Annotated, Literal, Self
from urllib.parse import urlparse

from pydantic import BaseModel, BeforeValidator, ConfigDict, Field, model_validator


def _coerce_qq_id(value: object) -> object:
    if isinstance(value, int) and not isinstance(value, bool):
        return str(value)
    return value


QQOwnerId = Annotated[
    str,
    BeforeValidator(_coerce_qq_id),
    Field(pattern=r"^([1-9][0-9]{4,14}|\$\{[A-Za-z_][A-Za-z0-9_]*\})$"),
]


class FeishuConfig(BaseModel):
    """飞书长连接与消息收发配置。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    app_id_env: str = Field(default="ELLO_FEISHU_APP_ID", min_length=1)
    app_secret_env: str = Field(default="ELLO_FEISHU_APP_SECRET", min_length=1)
    owner_open_ids: tuple[Annotated[str, Field(pattern=r"^(ou_[\w-]+|\$\{[A-Za-z_][A-Za-z0-9_]*\})$")], ...] = Field(
        min_length=1
    )
    reaction_emoji: str = Field(default="OK", min_length=1)
    max_file_mb: int = Field(default=30, gt=0)
    chunk_chars: int = Field(default=4000, gt=0)
    dedupe_window_minutes: int = Field(default=30, gt=0)


class QQConfig(BaseModel):
    """QQ OneBot v11 正向/反向 WebSocket 连接器配置。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    enabled: bool = True
    mode: Literal["forward", "reverse"] = "forward"
    ws_url: str = Field(default="ws://127.0.0.1:3001", min_length=1)
    reverse_path: str = Field(default="/onebot/v11/ws", min_length=1)
    access_token_env: str = Field(default="ELLO_QQ_ACCESS_TOKEN", pattern=r"^[A-Za-z_][A-Za-z0-9_]*$")
    owner_qq_ids: tuple[QQOwnerId, ...] = ()
    max_message_chars: int = Field(default=1500, gt=0)
    max_file_mb: int = Field(default=30, gt=0)
    max_forward_depth: int = Field(default=5, ge=0, le=10)
    reaction_emoji_id: str = "124"
    dedupe_window_minutes: int = Field(default=30, gt=0)
    action_timeout_seconds: float = Field(default=15.0, gt=0, allow_inf_nan=False)
    min_send_interval_ms: int = Field(default=800, ge=0)

    @model_validator(mode="after")
    def _validate_qq(self) -> Self:
        parsed = urlparse(self.ws_url)
        if parsed.scheme not in {"ws", "wss"} or not parsed.netloc:
            raise ValueError("ws_url 必须是有效的 ws:// 或 wss:// 地址")
        if (
            not self.reverse_path.startswith("/")
            or self.reverse_path == "/v1"
            or self.reverse_path.startswith("/v1/")
            or any(ch.isspace() for ch in self.reverse_path)
            or "?" in self.reverse_path
            or "#" in self.reverse_path
        ):
            raise ValueError("reverse_path 必须以 / 开头、不含空白或查询片段且不能占用 /v1 路径")
        if self.enabled and not self.owner_qq_ids:
            raise ValueError("启用 QQ 连接器时 owner_qq_ids 不能为空")
        return self


class ConnectorsConfig(BaseModel):
    """外部平台连接器配置。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    feishu: FeishuConfig | None = None
    qq: QQConfig | None = None
    proactive_targets: tuple[Literal["feishu", "qq", "app"], ...] = ()
