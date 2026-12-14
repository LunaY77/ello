# pyright: strict
"""多端配对与已配对设备管理 HTTP DTO（`/v1/pairing/*`、`/v1/devices/*`）。"""

from __future__ import annotations

from pydantic import BaseModel, ConfigDict, Field, field_validator

from ello.models.enums import DevicePlatform, DeviceRole, PairingTransportHint


class CreatePairingCodeRequest(BaseModel):
    """`POST /v1/pairing/codes` 创建一次性配对码请求。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    role: DeviceRole
    label: str | None = Field(default=None, min_length=1, max_length=128)
    ttl_seconds: int = Field(default=300, ge=60, le=900)
    transport_hint: PairingTransportHint = "direct"


class PairingCodeResponse(BaseModel):
    """`POST /v1/pairing/codes` 一次性配对码签发响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    pair_id: str = Field(min_length=1)
    uri: str = Field(min_length=1)
    code_preview: str = Field(min_length=1)
    role: DeviceRole
    label: str | None = None
    transport_hint: PairingTransportHint = "direct"
    expires_at: str = Field(min_length=1)


class PairingExchangeRequest(BaseModel):
    """`POST /v1/pairing/exchange` 一次性配对码换发设备 Token 请求（免旧 Bearer Token）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    code: str
    challenge: str
    device_name: str = Field(min_length=1, max_length=128)
    platform: DevicePlatform
    host_id: str | None = Field(default=None, min_length=1, max_length=128)
    public_key: str | None = Field(default=None, min_length=1, max_length=256)


class PairingExchangeResponse(BaseModel):
    """`POST /v1/pairing/exchange` 设备 Token 与主脑 Ed25519 挑战签名响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    device_id: str = Field(min_length=1)
    device_token: str = Field(min_length=1)
    role: DeviceRole
    scopes: tuple[str, ...] = ()
    server_id: str = Field(min_length=1)
    server_name: str = Field(min_length=1)
    server_public_key: str = Field(min_length=1)
    server_fingerprint: str = Field(min_length=1)
    challenge_signature: str = Field(min_length=1)


class DeviceView(BaseModel):
    """已配对设备安全视图（严禁包含 `token_hash` 或明文 Token）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str = Field(min_length=1)
    name: str = Field(min_length=1)
    role: DeviceRole
    scopes: tuple[str, ...] = ()
    token_prefix: str = Field(min_length=1)
    platform: DevicePlatform
    public_key: str | None = None
    host_id: str | None = None
    online: bool = False
    capabilities: tuple[str, ...] = ()
    created_at: str = Field(min_length=1)
    last_seen_at: str | None = None
    revoked_at: str | None = None
    last_ip: str | None = None


class DeviceListResponse(BaseModel):
    """`GET /v1/devices` 设备清单响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: tuple[DeviceView, ...] = ()


class DevicePatchRequest(BaseModel):
    """`PATCH /v1/devices/{device_id}` 设备展示名更新请求。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    name: str = Field(min_length=1, max_length=128)

    @field_validator("name")
    @classmethod
    def _validate_non_blank_name(cls, value: str) -> str:
        """剥离首尾空白并拒绝纯空白设备名称，统一在 Schema 校验阶段返回 422。"""
        stripped = value.strip()
        if not stripped:
            raise ValueError("Device name must not be blank")
        return stripped


__all__ = [
    "CreatePairingCodeRequest",
    "DeviceListResponse",
    "DevicePatchRequest",
    "DeviceView",
    "PairingCodeResponse",
    "PairingExchangeRequest",
    "PairingExchangeResponse",
]
