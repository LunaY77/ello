# pyright: strict
"""远端执行节点大产物 HTTP 流式上传路由（`POST /v1/hosts/{host_id}/artifacts`）。

安全边界：
- 仅放行 `execution_node`（且严格校验 `principal.device_id` 归属当前活跃 `host_id`）与 `local_admin`，
  `ui_client` 或跨节点越权上传一律拒绝 `403`；
- 校验 `Content-Length` 与逐块流式体积上限（默认 50 MB），落盘至 `$ELLO_HOME/artifacts/remote/`，
  全程防路径穿越、符号链接与 Windows NTFS Junction 逃逸。
"""

from __future__ import annotations

from pathlib import Path
from typing import Annotated

from fastapi import APIRouter, Depends, Request, status
from fastapi import Path as PathParam

from ello.api.deps import HostBridgeDep, NodeAuthDep, RuntimeDep, require_not_draining
from ello.core.errors import ForbiddenError, InvalidRequestError, PayloadTooLargeError, ResourceNotFoundError
from ello.schemas.host_bridge import HostArtifactUploadResponse
from ello.services.host_bridge import (
    HostArtifactStore,
    normalize_artifact_mime_type,
    validate_safe_host_id,
)

router = APIRouter(tags=["hosts"])


def _resolve_remote_artifacts_root(bridge: HostBridgeDep, runtime: RuntimeDep) -> Path:
    if bridge.artifacts_root is not None:
        return bridge.artifacts_root
    paths_obj = getattr(runtime, "paths", None)
    if paths_obj is not None:
        home_attr = getattr(paths_obj, "home", None)
        if isinstance(home_attr, (str, Path)):
            return Path(home_attr) / "artifacts" / "remote"
    raw_home = runtime.environ.get("ELLO_HOME")
    base_home = Path(raw_home) if raw_home else (Path.home() / ".ello")
    return base_home / "artifacts" / "remote"


def _check_content_length_header(request: Request, *, max_bytes: int, host_id: str) -> None:
    raw_len = request.headers.get("content-length")
    if raw_len is None:
        return
    try:
        declared = int(raw_len.strip())
    except ValueError as exc:
        raise InvalidRequestError("Invalid Content-Length header.") from exc
    if declared < 0:
        raise InvalidRequestError("Invalid Content-Length header.")
    if declared > max_bytes:
        raise PayloadTooLargeError(
            f"Host artifact exceeds maximum allowed size ({max_bytes} bytes).",
            details={"max_bytes": max_bytes, "content_length": declared, "host_id": host_id},
        )


@router.post(
    "/hosts/{host_id}/artifacts",
    response_model=HostArtifactUploadResponse,
    status_code=status.HTTP_201_CREATED,
    dependencies=[Depends(require_not_draining)],
)
async def upload_host_artifact(
    host_id: Annotated[str, PathParam(min_length=1, max_length=128)],
    request: Request,
    principal: NodeAuthDep,
    bridge: HostBridgeDep,
    runtime: RuntimeDep,
) -> HostArtifactUploadResponse:
    """流式接收执行节点上传的大体积执行产物（`> 256 KB`，默认上限 50 MB）并返回 `artifact_id` 与 SHA-256。"""
    safe_host_id = validate_safe_host_id(host_id)
    active_host = bridge.registry.get(safe_host_id)

    if principal.role == "execution_node":
        if (
            active_host is None
            or active_host.device_id is None
            or principal.device_id is None
            or active_host.device_id != principal.device_id
        ):
            raise ForbiddenError(
                "Execution node is not permitted to upload artifacts for this host.",
                details={"host_id": safe_host_id},
            )
    elif active_host is None:
        raise ResourceNotFoundError(entity="host", entity_id=safe_host_id)

    max_bytes = bridge.config.max_artifact_bytes
    _check_content_length_header(request, max_bytes=max_bytes, host_id=safe_host_id)

    remote_root = _resolve_remote_artifacts_root(bridge, runtime)
    store = HostArtifactStore(remote_root, max_bytes=max_bytes)
    mime_type = normalize_artifact_mime_type(request.headers.get("content-type"))
    stored = await store.save_stream(
        host_id=safe_host_id,
        chunks=request.stream(),
        mime_type=mime_type,
        max_bytes=max_bytes,
    )
    return HostArtifactUploadResponse(
        artifact_id=stored.artifact_id,
        sha256=stored.sha256,
        size_bytes=stored.size_bytes,
        mime_type=stored.mime_type,
    )


__all__ = ["router"]
