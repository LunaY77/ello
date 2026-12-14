# pyright: strict
"""多节点 HostBridge 与远端执行产物上传 HTTP DTO（`/v1/hosts`、`/v1/hosts/{host_id}/artifacts`）。"""

from __future__ import annotations

from pydantic import BaseModel, ConfigDict, Field

from ello.services.host_bridge import (
    DesktopHostInfo,
    HostCapability,
    HostNodeKind,
    HostTransportKind,
)


class HostArtifactUploadResponse(BaseModel):
    """`POST /v1/hosts/{host_id}/artifacts` 大产物 HTTP 流式上传响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    artifact_id: str = Field(min_length=1)
    sha256: str = Field(min_length=64, max_length=64)
    size_bytes: int = Field(ge=0)
    mime_type: str = Field(min_length=1, max_length=128)


__all__ = [
    "DesktopHostInfo",
    "HostArtifactUploadResponse",
    "HostCapability",
    "HostNodeKind",
    "HostTransportKind",
]
