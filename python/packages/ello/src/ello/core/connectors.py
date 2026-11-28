"""外部连接器配置模型：按平台拆分连接器节定义并保持严格不可变校验。"""

from __future__ import annotations

from typing import Annotated

from pydantic import BaseModel, ConfigDict, Field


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


class ConnectorsConfig(BaseModel):
    """外部平台连接器配置。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    feishu: FeishuConfig | None = None
