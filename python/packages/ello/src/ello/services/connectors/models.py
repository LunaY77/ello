# pyright: strict
"""连接器管理与出站队列强类型输入/配置模型及配置 JSON 解析辅助。"""

from __future__ import annotations

import json
from typing import cast

from pydantic import BaseModel, ConfigDict, Field, JsonValue, model_validator

from ello.models import ConnectorTransportMode, OutboxStatus

from .protocol import PeerKind

ENCRYPT_KEY_REF_FIELD = "encrypt_key_ref"
DEFAULT_OUTBOX_CHUNK_LIMIT = 4000


class _StrictInput(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")


class CreateConnectorInput(_StrictInput):
    """创建可插拔连接器的强类型入参（密钥字段只写不回显，严禁传入只读状态字段）。"""

    kind: str = Field(min_length=1, max_length=64)
    name: str = Field(min_length=1, max_length=120)
    mark: str = Field(default="", max_length=64)
    enabled: bool = True
    transport_mode: ConnectorTransportMode | None = None
    endpoint: str | None = Field(default=None, max_length=512)
    app_id: str | None = Field(default=None, max_length=256)
    secret_ref: str | None = Field(default=None, max_length=256)
    app_secret: str | None = Field(default=None, min_length=1, max_length=2048)
    encrypt_key_ref: str | None = Field(default=None, max_length=256)
    encrypt_key: str | None = Field(default=None, min_length=1, max_length=2048)
    config: dict[str, JsonValue] = Field(default_factory=dict)
    default_bot_id: str | None = Field(default=None, max_length=64)
    auto_start: bool = False

    @model_validator(mode="after")
    def _check_secret_exclusivity(self) -> CreateConnectorInput:
        if self.app_secret is not None and self.secret_ref is not None:
            raise ValueError("Provide either 'app_secret' or 'secret_ref', not both.")
        if self.encrypt_key is not None and self.encrypt_key_ref is not None:
            raise ValueError("Provide either 'encrypt_key' or 'encrypt_key_ref', not both.")
        if not self.name.strip():
            raise ValueError("name must not be blank.")
        return self


class UpdateConnectorInput(_StrictInput):
    """按乐观锁 `expected_revision` 更新连接器配置的严格 PATCH 入参。"""

    expected_revision: int = Field(ge=1)
    name: str | None = Field(default=None, min_length=1, max_length=120)
    mark: str | None = Field(default=None, max_length=64)
    enabled: bool | None = None
    transport_mode: ConnectorTransportMode | None = None
    endpoint: str | None = Field(default=None, max_length=512)
    app_id: str | None = Field(default=None, max_length=256)
    secret_ref: str | None = Field(default=None, max_length=256)
    app_secret: str | None = Field(default=None, min_length=1, max_length=2048)
    clear_secret: bool = False
    encrypt_key_ref: str | None = Field(default=None, max_length=256)
    encrypt_key: str | None = Field(default=None, min_length=1, max_length=2048)
    clear_encrypt_key: bool = False
    config: dict[str, JsonValue] | None = None
    default_bot_id: str | None = Field(default=None, max_length=64)

    @model_validator(mode="after")
    def _check_secret_exclusivity(self) -> UpdateConnectorInput:
        secret_ops = sum(
            bool(flag) for flag in (self.app_secret is not None, self.secret_ref is not None, self.clear_secret)
        )
        if secret_ops > 1:
            raise ValueError("Specify at most one of 'app_secret', 'secret_ref', or 'clear_secret'.")
        enc_ops = sum(
            bool(flag)
            for flag in (self.encrypt_key is not None, self.encrypt_key_ref is not None, self.clear_encrypt_key)
        )
        if enc_ops > 1:
            raise ValueError("Specify at most one of 'encrypt_key', 'encrypt_key_ref', or 'clear_encrypt_key'.")
        if self.name is not None and not self.name.strip():
            raise ValueError("name must not be blank.")
        return self


class WhitelistMemberInput(_StrictInput):
    """新增或更新连接器白名单成员的严格入参。"""

    peer_id: str = Field(min_length=1, max_length=256)
    peer_kind: PeerKind = "dm"
    display_name: str = Field(default="", max_length=120)
    note: str = Field(default="", max_length=500)


class OutboxConfig(_StrictInput):
    """泛化出站投递队列配置。"""

    max_attempts: int = Field(default=3, ge=1, le=20)
    backoff_seconds: tuple[float, ...] = (1.0, 5.0, 15.0)
    default_chunk_limit: int = Field(default=DEFAULT_OUTBOX_CHUNK_LIMIT, ge=1)


class OutboxDeliveryResult(_StrictInput):
    """单条出站记录一次投递尝试后的结构化结果。"""

    outbox_id: str
    connector_id: str
    peer_id: str
    status: OutboxStatus
    attempts: int
    sent_chunks: int
    total_chunks: int
    external_ids: tuple[str, ...] = ()
    inbox_item_id: str | None = None
    last_error: str | None = None


def parse_config_json(raw: str) -> dict[str, JsonValue]:
    """安全反序列化连接器 `config_json` 字段。"""
    try:
        parsed: object = json.loads(raw)
    except ValueError:
        return {}
    if isinstance(parsed, dict):
        return cast(dict[str, JsonValue], parsed)
    return {}


def public_config(config: dict[str, JsonValue]) -> dict[str, JsonValue]:
    """剥离内部密钥引用句柄后返回可对外展示的配置字典。"""
    return {k: v for k, v in config.items() if k != ENCRYPT_KEY_REF_FIELD}


def extract_encrypt_key_ref(config: dict[str, JsonValue]) -> str | None:
    """从配置字典提取加密密钥句柄引用。"""
    raw = config.get(ENCRYPT_KEY_REF_FIELD)
    return raw if isinstance(raw, str) and raw else None


__all__ = [
    "DEFAULT_OUTBOX_CHUNK_LIMIT",
    "ENCRYPT_KEY_REF_FIELD",
    "CreateConnectorInput",
    "OutboxConfig",
    "OutboxDeliveryResult",
    "UpdateConnectorInput",
    "WhitelistMemberInput",
    "extract_encrypt_key_ref",
    "parse_config_json",
    "public_config",
]
