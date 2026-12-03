# pyright: strict
"""统一收件箱实时事件广播器：向全局与会话实时通道推送审批创建、接力与决议事件。"""

from __future__ import annotations

from typing import Literal

from pydantic import JsonValue

from ello.services.realtime.hub import RealtimeHub
from ello.services.realtime.session_bus import BrowserHandoffRequiredPayload, HarnessId, SessionEventType

from .models import InboxItemView, InboxResolutionOutcome

type _RealtimeHandoffReason = Literal["passkey", "captcha", "login", "payment", "permission", "other"]

_HANDOFF_REASON_MAP: dict[str, _RealtimeHandoffReason] = {
    "passkey": "passkey",
    "2fa": "login",
    "captcha": "captcha",
    "login": "login",
    "payment": "payment",
    "permission": "permission",
    "other": "other",
}


def _build_scope(bot_id: str, session_id: str | None) -> dict[str, str]:
    """构造全局事件路由所需的 `bot_id`/`session_id` 作用域映射。"""
    scope = {"bot_id": bot_id}
    if session_id:
        scope["session_id"] = session_id
    return scope


class InboxBroadcaster:
    """封装收件箱生命周期事件向 `RealtimeHub` 的广播投影。"""

    def __init__(self, hub: RealtimeHub | None) -> None:
        self._hub = hub

    def broadcast_created(self, view: InboxItemView, *, harness: HarnessId) -> None:
        """广播新收件箱条目创建事件，并在 `browser_handoff` 场景补发接力提示。"""
        if self._hub is None or self._hub.is_closed:
            return
        event_payload: dict[str, JsonValue] = {
            "event_name": "inbox.item_created",
            "item_id": view.id,
            "kind": view.kind,
            "state": view.state,
            "bot_id": view.bot_id,
            "session_id": view.session_id,
            "run_id": view.run_id,
            "call_id": view.call_id,
            "title": view.title,
            "summary": view.summary,
            "args_hash": view.args_hash,
            "payload": view.payload,
        }
        self._hub.publish_global(
            "inbox",
            view.id,
            "created",
            revision=view.revision,
            payload=event_payload,
            event="inbox.item_created",
            scope=_build_scope(view.bot_id, view.session_id),
        )
        if not view.session_id:
            return
        self._hub.publish_session(
            view.session_id,
            SessionEventType.APPROVAL_REQUESTED,
            harness=harness,
            run_id=view.run_id,
            payload=event_payload,
        )
        if view.kind == "browser_handoff":
            self._broadcast_browser_handoff(view, harness=harness)

    def _broadcast_browser_handoff(self, view: InboxItemView, *, harness: HarnessId) -> None:
        """向会话通道推送浏览器人工接力事件。"""
        if self._hub is None or not view.session_id:
            return
        tab_id = view.payload.get("browser_tab_id")
        origin = view.payload.get("origin")
        raw_reason = view.payload.get("reason")
        instruction = view.payload.get("instruction")
        if not isinstance(tab_id, str) or not isinstance(origin, str):
            return
        mapped_reason = _HANDOFF_REASON_MAP.get(str(raw_reason), "other")
        handoff_payload = BrowserHandoffRequiredPayload(
            browser_tab_id=tab_id,
            reason=mapped_reason,
            origin=origin,
            inbox_item_id=view.id,
            message=instruction if isinstance(instruction, str) else None,
        )
        self._hub.publish_browser_handoff_required(
            view.session_id,
            handoff_payload,
            harness=harness,
            run_id=view.run_id,
        )

    def broadcast_resolved(
        self,
        view: InboxItemView,
        *,
        outcome: InboxResolutionOutcome,
        harness: HarnessId,
    ) -> None:
        """广播收件箱条目决议完成事件。"""
        if self._hub is None or self._hub.is_closed:
            return
        event_payload: dict[str, JsonValue] = {
            "event_name": "inbox.item_resolved",
            "item_id": view.id,
            "kind": view.kind,
            "state": view.state,
            "outcome": outcome,
            "bot_id": view.bot_id,
            "session_id": view.session_id,
            "run_id": view.run_id,
            "decided_via": view.decided_via,
            "resolution": view.resolution,
        }
        self._hub.publish_global(
            "inbox",
            view.id,
            "updated",
            revision=view.revision,
            payload=event_payload,
            event="inbox.item_resolved",
            scope=_build_scope(view.bot_id, view.session_id),
        )
        if not view.session_id:
            return
        self._hub.publish_session(
            view.session_id,
            SessionEventType.APPROVAL_RESOLVED,
            harness=harness,
            run_id=view.run_id,
            payload=event_payload,
        )


__all__ = ["InboxBroadcaster"]
