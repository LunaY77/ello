# pyright: strict
"""Internal Agent Bridge 对话内 Bot 创建提议子路由（`POST /internal/v1/bots/offer`）。"""

from __future__ import annotations

from fastapi import APIRouter, Request, status

from ello.services.sessions.bot_offers import BotCreateOfferRequest, BotCreateOfferResponse

from .deps import (
    InternalBridgeHttpError,
    InternalDepsDep,
    RunScopeDep,
    assert_scope_headers_match,
)

router = APIRouter(tags=["internal-bots"])


@router.post("/bots/offer", response_model=BotCreateOfferResponse, status_code=status.HTTP_201_CREATED)
async def create_bot_offer(
    request: Request,
    body: BotCreateOfferRequest,
    scope: RunScopeDep,
    deps: InternalDepsDep,
) -> BotCreateOfferResponse:
    """校验单 Run 令牌作用域并向当前会话流追加待确认的 Bot 创建提议卡片，绝不静默建 Bot。"""
    assert_scope_headers_match(request, scope)
    if deps.bot_offer_port is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "BOT_OFFER_PORT_UNAVAILABLE",
            "Bot offer service is not configured on internal bridge.",
        )
    return await deps.bot_offer_port.create_offer(
        session_id=scope.session_id,
        proposer_bot_id=scope.bot_id,
        run_id=scope.run_id,
        request=body,
    )


__all__ = ["router"]
