# pyright: strict
"""Internal Agent Bridge 受控浏览器子路由（`/internal/v1/browser/{action}`）。"""

from __future__ import annotations

from collections.abc import Mapping
from typing import Annotated, Any, Protocol, cast, runtime_checkable

from fastapi import APIRouter, Body, status
from pydantic import JsonValue

from ello.core.logging import log
from ello.services.browser.devtools_mcp import DevToolsMcpConfig
from ello.services.browser.models import BrowserBatchRequest, BrowserExecutionContext
from ello.services.permissions.models import PermissionPolicy
from ello.services.realtime.redaction import redact_tool_output

from .deps import InternalBridgeHttpError, InternalDepsDep, RunScopeDep
from .models import (
    InternalBrowserActionRequest,
    InternalBrowserActionRoute,
    InternalBrowserBatchRequest,
    InternalBrowserCloseRequest,
    InternalBrowserDevToolsConfigRequest,
    InternalBrowserHandoffResumeRequest,
    InternalBrowserOpenRequest,
    InternalBrowserResponse,
    InternalBrowserSnapshotRequest,
    InternalBrowserTabsRequest,
)
from .ports import InternalBrowserPort
from .tokens import RunTokenScope

router = APIRouter(tags=["internal-bridge"])


@runtime_checkable
class _DevToolsConfigPort(Protocol):
    """可选扩展端口：提供按会话隔离的单页只读 `chrome-devtools-mcp` 配置生成。"""

    async def get_devtools_mcp_config(
        self,
        browser_tab_id: str,
        *,
        expected_session_id: str | None = None,
        preferred_host_id: str | None = None,
        server_name: str = "ello-devtools",
    ) -> DevToolsMcpConfig: ...


def _build_browser_context(
    scope: RunTokenScope,
    *,
    computer_target: str | None = None,
    is_background_workflow: bool = False,
    preferred_host_id: str | None = None,
) -> BrowserExecutionContext:
    return BrowserExecutionContext(
        bot_id=scope.bot_id,
        session_id=scope.session_id,
        run_id=scope.run_id,
        session_permission_mode=scope.permission_mode,
        permission_policy=PermissionPolicy(allow_full_access=scope.allow_full_access),
        computer_target=computer_target,
        is_background_workflow=is_background_workflow,
        preferred_host_id=preferred_host_id,
        harness=scope.harness,
        actor=f"bot:{scope.bot_id}",
    )


async def _handle_tabs_action(
    payload: Mapping[str, Any],
    scope: RunTokenScope,
    browser_port: InternalBrowserPort,
) -> JsonValue:
    req = InternalBrowserTabsRequest.model_validate(payload)
    if req.session_id is not None and req.session_id != scope.session_id:
        log.warning(
            "拒绝跨会话列举浏览器标签页",
            event_name="internal_browser_scope_mismatch",
            run_id=scope.run_id,
            requested_session_id=req.session_id,
            scope_session_id=scope.session_id,
        )
        raise InternalBridgeHttpError(
            status.HTTP_403_FORBIDDEN,
            "SCOPE_MISMATCH",
            "Requested session_id does not match the authenticated run scope.",
            details={"requested_session_id": req.session_id, "scope_session_id": scope.session_id},
        )
    if req.project_id is not None and req.project_id != scope.project_id:
        log.warning(
            "拒绝跨项目列举浏览器标签页",
            event_name="internal_browser_scope_mismatch",
            run_id=scope.run_id,
            requested_project_id=req.project_id,
            scope_project_id=scope.project_id,
        )
        raise InternalBridgeHttpError(
            status.HTTP_403_FORBIDDEN,
            "SCOPE_MISMATCH",
            "Requested project_id does not match the authenticated run scope.",
            details={"requested_project_id": req.project_id, "scope_project_id": scope.project_id},
        )
    tabs = await browser_port.list_tabs(session_id=scope.session_id, project_id=scope.project_id)
    return cast(JsonValue, {"items": [tab.model_dump(mode="json") for tab in tabs]})


async def _dispatch_browser_action(
    action: InternalBrowserActionRoute,
    payload: Mapping[str, Any],
    scope: RunTokenScope,
    browser_port: InternalBrowserPort,
) -> JsonValue:
    if action == "tabs":
        return await _handle_tabs_action(payload, scope, browser_port)

    if action == "open":
        req = InternalBrowserOpenRequest.model_validate(payload)
        tab = await browser_port.create_tab(
            profile_id=req.profile_id,
            session_id=scope.session_id,
            project_id=scope.project_id,
            url=req.url,
            title=req.title,
            is_pinned=req.is_pinned,
            opened_by=f"bot:{scope.bot_id}",
            computer_target=req.computer_target,
            is_background_workflow=req.is_background_workflow,
            preferred_host_id=req.preferred_host_id,
        )
        return cast(JsonValue, tab.model_dump(mode="json"))

    if action == "snapshot":
        req = InternalBrowserSnapshotRequest.model_validate(payload)
        ctx = _build_browser_context(
            scope,
            computer_target=req.computer_target,
            is_background_workflow=req.is_background_workflow,
            preferred_host_id=req.preferred_host_id,
        )
        snap = await browser_port.capture_snapshot(
            req.browser_tab_id,
            delta=req.delta,
            interactive_only=req.interactive_only,
            compact=req.compact,
            selector=req.selector,
            ctx=ctx,
        )
        return cast(JsonValue, snap.model_dump(mode="json"))

    if action == "action":
        req = InternalBrowserActionRequest.model_validate(payload)
        ctx = _build_browser_context(
            scope,
            computer_target=req.computer_target,
            is_background_workflow=req.is_background_workflow,
            preferred_host_id=req.preferred_host_id,
        )
        res = await browser_port.execute_action(req.browser_tab_id, req.to_domain_action(), ctx=ctx)
        return cast(JsonValue, res.model_dump(mode="json"))

    if action == "batch":
        req = InternalBrowserBatchRequest.model_validate(payload)
        ctx = _build_browser_context(
            scope,
            computer_target=req.computer_target,
            is_background_workflow=req.is_background_workflow,
            preferred_host_id=req.preferred_host_id,
        )
        batch_req = BrowserBatchRequest(steps=req.steps, bail=req.bail, expect_url=req.expect_url)
        res = await browser_port.execute_batch(req.browser_tab_id, batch_req, ctx=ctx)
        return cast(JsonValue, res.model_dump(mode="json"))

    if action == "close":
        req = InternalBrowserCloseRequest.model_validate(payload)
        await browser_port.close_tab(req.browser_tab_id, actor=f"bot:{scope.bot_id}", force=req.force)
        return cast(JsonValue, {"browser_tab_id": req.browser_tab_id, "closed": True})

    if action == "devtools_config":
        req = InternalBrowserDevToolsConfigRequest.model_validate(payload)
        if not isinstance(browser_port, _DevToolsConfigPort):
            raise InternalBridgeHttpError(
                status.HTTP_503_SERVICE_UNAVAILABLE,
                "BROWSER_DEVTOOLS_UNAVAILABLE",
                "Browser service port does not expose chrome-devtools-mcp configuration.",
            )
        cfg = await browser_port.get_devtools_mcp_config(
            req.browser_tab_id,
            expected_session_id=scope.session_id,
            preferred_host_id=req.preferred_host_id,
            server_name=req.server_name,
        )
        return cast(JsonValue, cfg.model_dump(mode="json"))

    req = InternalBrowserHandoffResumeRequest.model_validate(payload)
    # P1 安全红线：人工接管恢复（login/2FA/CAPTCHA/支付）只能由人类经公开 UI/API 决议，
    # 严禁 Agent 经 Internal Bridge 自调恢复绕过人类边界或触发 approval_resume 自唤醒死循环。
    log.warning(
        "拒绝 Agent 经 Internal Bridge 自调浏览器人工接管恢复",
        event_name="internal_browser_handoff_resume_blocked",
        run_id=scope.run_id,
        bot_id=scope.bot_id,
        session_id=scope.session_id,
        browser_tab_id=req.browser_tab_id,
        requested_action=req.action,
    )
    raise InternalBridgeHttpError(
        status.HTTP_403_FORBIDDEN,
        "BROWSER_HANDOFF_HUMAN_ONLY",
        "Human handoff resolution is restricted to the user via the browser banner or Inbox UI; "
        "agents must stop immediately and wait for human completion.",
        details={
            "browser_tab_id": req.browser_tab_id,
            "requested_action": req.action,
            "reason_code": "BROWSER_HANDOFF_HUMAN_ONLY",
        },
    )


@router.post("/browser/{action}", response_model=InternalBrowserResponse)
async def handle_browser(
    action: InternalBrowserActionRoute,
    scope: RunScopeDep,
    deps: InternalDepsDep,
    body: Annotated[dict[str, Any] | None, Body()] = None,
) -> InternalBrowserResponse:
    """分派单 Run 作用域内的受控浏览器操作并返回脱敏结果。"""
    if not scope.tools_config.browser:
        raise InternalBridgeHttpError(
            status.HTTP_403_FORBIDDEN,
            "TOOL_DISABLED_BY_BOT_CONFIG",
            "Built-in browser tool is disabled for this bot.",
        )
    if deps.browser_port is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "BROWSER_PORT_UNAVAILABLE",
            "Browser service port is not configured.",
        )
    payload: Mapping[str, Any] = body if body is not None else {}
    raw_data = await _dispatch_browser_action(action, payload, scope, deps.browser_port)
    # devtools_config 已严格鉴权并校验同会话归属，签发单标签作用域令牌；
    # 日志保持仅记录元数据（零令牌落日志），响应体不经 redact_tool_output 损毁 `?token=` 导致 401。
    safe_data = (
        raw_data
        if action == "devtools_config"
        else redact_tool_output(f"browser_{action}", raw_data, redactor=deps.redactor)
    )
    log.debug(
        "内部桥接浏览器操作完成",
        event_name="internal_browser_action",
        action=action,
        run_id=scope.run_id,
        bot_id=scope.bot_id,
        session_id=scope.session_id,
    )
    return InternalBrowserResponse(action=action, data=safe_data)


__all__ = ["router"]
