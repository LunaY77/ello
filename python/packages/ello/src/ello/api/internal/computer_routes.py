# pyright: strict
"""Internal Agent Bridge 受控 Computer Use 子路由（`/internal/v1/computer/{action}`）。"""

from __future__ import annotations

from collections.abc import Mapping
from typing import Annotated, Any, Literal, cast

from fastapi import APIRouter, Body, status
from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello.core.logging import log
from ello.services.computer import (
    ComputerActionRequest,
    ComputerExecutionContext,
    ComputerScreenshotRequest,
    ComputerService,
    ComputerSnapshotRequest,
)
from ello.services.permissions.models import PermissionPolicy
from ello.services.realtime.redaction import redact_tool_output

from .deps import InternalBridgeHttpError, InternalDepsDep, RunScopeDep
from .tokens import RunTokenScope

router = APIRouter(tags=["internal-bridge"])

type InternalComputerActionRoute = Literal[
    "status",
    "enable",
    "disable",
    "apps",
    "snapshot",
    "action",
    "screenshot",
]


class InternalComputerStatusRequest(BaseModel):
    """`POST /internal/v1/computer/status` 请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    preferred_host_id: str | None = None


class InternalComputerAppsRequest(BaseModel):
    """`POST /internal/v1/computer/apps` 请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    running_only: bool = True
    include_windows: bool = True
    preferred_host_id: str | None = None


class InternalComputerSnapshotRequest(ComputerSnapshotRequest):
    """`POST /internal/v1/computer/snapshot` 请求体。"""

    preferred_host_id: str | None = None


class InternalComputerActionRequest(ComputerActionRequest):
    """`POST /internal/v1/computer/action` 请求体。"""

    preferred_host_id: str | None = None
    wait_for_approval: bool = False
    platform: str = "darwin"


class InternalComputerScreenshotRequest(ComputerScreenshotRequest):
    """`POST /internal/v1/computer/screenshot` 请求体。"""

    preferred_host_id: str | None = None
    wait_for_approval: bool = False


class InternalComputerResponse(BaseModel):
    """`POST /internal/v1/computer/{action}` 统一脱敏响应体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: Literal[True] = True
    action: InternalComputerActionRoute
    data: JsonValue = Field(default_factory=dict)


def _build_computer_context(
    scope: RunTokenScope,
    *,
    preferred_host_id: str | None = None,
    wait_for_approval: bool = False,
    platform: str = "darwin",
) -> ComputerExecutionContext:
    return ComputerExecutionContext(
        bot_id=scope.bot_id,
        session_id=scope.session_id,
        run_id=scope.run_id,
        session_permission_mode=scope.permission_mode,
        permission_policy=PermissionPolicy(allow_full_access=scope.allow_full_access),
        preferred_host_id=preferred_host_id,
        harness=scope.harness,
        wait_for_approval=wait_for_approval,
        platform=platform,
    )


async def _dispatch_computer_action(
    action: InternalComputerActionRoute,
    payload: Mapping[str, Any],
    scope: RunTokenScope,
    service: ComputerService,
) -> JsonValue:
    if action == "status":
        req = InternalComputerStatusRequest.model_validate(payload)
        res = await service.get_status(preferred_host_id=req.preferred_host_id)
        return cast(JsonValue, res.model_dump(mode="json"))

    if action == "enable":
        state = await service.set_enabled(True)
        return cast(JsonValue, state.model_dump(mode="json"))

    if action == "disable":
        state = await service.set_enabled(False)
        return cast(JsonValue, state.model_dump(mode="json"))

    if action == "apps":
        req = InternalComputerAppsRequest.model_validate(payload)
        ctx = _build_computer_context(scope, preferred_host_id=req.preferred_host_id)
        res = await service.list_apps(
            running_only=req.running_only,
            include_windows=req.include_windows,
            ctx=ctx,
        )
        return cast(JsonValue, res.model_dump(mode="json"))

    if action == "snapshot":
        req = InternalComputerSnapshotRequest.model_validate(payload)
        ctx = _build_computer_context(scope, preferred_host_id=req.preferred_host_id)
        domain_req = ComputerSnapshotRequest(
            app=req.app,
            bundle_id=req.bundle_id,
            pid=req.pid,
            window_id=req.window_id,
            query=req.query,
            max_elements=req.max_elements,
            max_depth=req.max_depth,
        )
        res = await service.capture_snapshot(domain_req, ctx=ctx)
        return cast(JsonValue, res.model_dump(mode="json"))

    if action == "screenshot":
        req = InternalComputerScreenshotRequest.model_validate(payload)
        ctx = _build_computer_context(
            scope,
            preferred_host_id=req.preferred_host_id,
            wait_for_approval=req.wait_for_approval,
        )
        domain_req = ComputerScreenshotRequest(
            app=req.app,
            bundle_id=req.bundle_id,
            pid=req.pid,
            window_id=req.window_id,
            scope=req.scope,
            max_image_dimension=req.max_image_dimension,
        )
        res = await service.capture_screenshot(domain_req, ctx=ctx)
        return cast(JsonValue, res.model_dump(mode="json"))

    req = InternalComputerActionRequest.model_validate(payload)
    ctx = _build_computer_context(
        scope,
        preferred_host_id=req.preferred_host_id,
        wait_for_approval=req.wait_for_approval,
        platform=req.platform,
    )
    domain_req = ComputerActionRequest(
        action=req.action,
        app=req.app,
        bundle_id=req.bundle_id,
        pid=req.pid,
        window_id=req.window_id,
        scope=req.scope,
        delivery_mode=req.delivery_mode,
        ref=req.ref,
        x=req.x,
        y=req.y,
        to_x=req.to_x,
        to_y=req.to_y,
        text=req.text,
        value=req.value,
        secret_ref=req.secret_ref,
        key=req.key,
        modifiers=req.modifiers,
        keys=req.keys,
        direction=req.direction,
        amount=req.amount,
        expected_value=req.expected_value,
    )
    res = await service.execute_action(domain_req, ctx=ctx)
    return cast(JsonValue, res.model_dump(mode="json"))


@router.post("/computer/{action}", response_model=InternalComputerResponse)
async def handle_computer(
    action: InternalComputerActionRoute,
    scope: RunScopeDep,
    deps: InternalDepsDep,
    body: Annotated[dict[str, Any] | None, Body()] = None,
) -> InternalComputerResponse:
    """分派单 Run 作用域内的受控 Computer Use 操作并返回脱敏结果。"""
    if deps.computer_service is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "COMPUTER_SERVICE_UNAVAILABLE",
            "Computer Use service is not configured.",
        )
    payload: Mapping[str, Any] = body if body is not None else {}
    raw_data = await _dispatch_computer_action(action, payload, scope, deps.computer_service)
    safe_data = redact_tool_output(f"computer_{action}", raw_data, redactor=deps.redactor)
    log.debug(
        "内部桥接 Computer Use 操作完成",
        event_name="internal_computer_action",
        action=action,
        run_id=scope.run_id,
        bot_id=scope.bot_id,
        session_id=scope.session_id,
    )
    return InternalComputerResponse(action=action, data=safe_data)


__all__ = [
    "InternalComputerActionRequest",
    "InternalComputerActionRoute",
    "InternalComputerAppsRequest",
    "InternalComputerResponse",
    "InternalComputerScreenshotRequest",
    "InternalComputerSnapshotRequest",
    "InternalComputerStatusRequest",
    "router",
]
