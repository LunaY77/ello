# pyright: strict
"""Internal Agent Bridge GitHub 编排路由（`/internal/v1/github/*`）：status、pr-view 与 watch-pr。"""

from __future__ import annotations

from typing import Annotated

from fastapi import APIRouter, Path, Query, Request, status
from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello.services.github.models import WatchPrInput
from ello.services.github.watch_pr import DEFAULT_WATCH_PR_TIMEOUT_SEC
from ello.services.items.models import CreateWorkItemLinkInput

from .deps import (
    InternalBridgeHttpError,
    InternalDepsDep,
    RunScopeDep,
    assert_scope_headers_match,
    redact_dict,
)

router = APIRouter(prefix="/github", tags=["internal-github"])


class InternalWatchPrRequest(BaseModel):
    """内部 Agent CLI 注册 `watch-pr` 监听的请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    subject: str = Field(min_length=3, max_length=256)
    bot: str | None = Field(default=None, max_length=128)
    item_id: str | None = Field(default=None, max_length=128)
    timeout_seconds: int = Field(default=DEFAULT_WATCH_PR_TIMEOUT_SEC, ge=30, le=7 * 86400)
    max_fix: int = Field(default=2, ge=0, le=10)
    fix_attempt: int = Field(default=1, ge=1, le=10)
    host: str = Field(default="github.com", min_length=1, max_length=255)
    prompt: str | None = Field(default=None, max_length=8000)


def _require_github_service(deps: InternalDepsDep):
    if deps.github_service is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "GITHUB_SERVICE_UNAVAILABLE",
            "GitHub service is not configured on internal bridge.",
        )
    return deps.github_service


@router.get("/status")
async def internal_github_status(
    request: Request,
    deps: InternalDepsDep,
    scope: RunScopeDep,
    require_workflow_scope: Annotated[bool, Query()] = False,
) -> dict[str, object]:
    """查询本机 `gh` 认证状态、Scope 校验、免配额水位与 SSH 仓库映射。"""
    assert_scope_headers_match(request, scope)
    gh_svc = _require_github_service(deps)
    view = await gh_svc.build_status(require_workflow_scope=require_workflow_scope)
    return dict(redact_dict("github_status", view.model_dump(mode="json"), deps))


@router.get("/pr")
async def internal_github_pr_view(
    request: Request,
    deps: InternalDepsDep,
    scope: RunScopeDep,
    ref: Annotated[str, Query(min_length=3, max_length=256)],
    host: Annotated[str, Query(min_length=1, max_length=255)] = "github.com",
    refresh: Annotated[bool, Query()] = False,
) -> dict[str, object]:
    """以 ETag 304 免配额同步并返回单个 GitHub PR 最新状态、CI 汇总与冲突信息。"""
    assert_scope_headers_match(request, scope)
    gh_svc = _require_github_service(deps)
    snapshot, resp = await gh_svc.view_pr(ref, host=host, bypass_cache=refresh)
    payload: dict[str, JsonValue] = {
        "snapshot": snapshot.model_dump(mode="json"),
        "not_modified": resp.not_modified,
        "spend": resp.spend,
        "rate_limit": resp.rate_limit.model_dump(mode="json"),
    }
    return dict(redact_dict("github_pr_view", payload, deps))


@router.post("/watch-pr", status_code=201)
async def internal_github_watch_pr(
    request: Request,
    payload: InternalWatchPrRequest,
    deps: InternalDepsDep,
    scope: RunScopeDep,
) -> dict[str, object]:
    """注册 `watch-pr` 一次性 PR 监听（复用 `once_waits`），自动关联可选 Work Item。"""
    assert_scope_headers_match(request, scope)
    gh_svc = _require_github_service(deps)

    target_bot_id = scope.bot_id
    if payload.bot and payload.bot.strip() and deps.work_item_service is not None:
        target_bot_id = await deps.work_item_service.resolve_owner_bot_id(payload.bot)

    watch_view = await gh_svc.watch_pr(
        WatchPrInput(
            subject=payload.subject,
            bot_id=target_bot_id,
            session_id=scope.session_id,
            work_item_id=payload.item_id,
            timeout_seconds=payload.timeout_seconds,
            max_fix=payload.max_fix,
            fix_attempt=payload.fix_attempt,
            host=payload.host,
            prompt=payload.prompt,
        )
    )

    if payload.item_id and deps.work_item_service is not None:
        existing_detail = await deps.work_item_service.get_item(payload.item_id)
        has_link = any(
            link.link_kind == "github_pr" and link.target_ref.strip().lower() == watch_view.subject.lower()
            for link in existing_detail.links
        )
        if not has_link:
            await deps.work_item_service.add_link(
                payload.item_id,
                CreateWorkItemLinkInput(
                    link_kind="github_pr",
                    target_ref=watch_view.subject,
                    label=f"PR #{watch_view.number}",
                ),
            )

    return dict(redact_dict("github_watch_pr", watch_view.model_dump(mode="json"), deps))


@router.delete("/watch-pr/{wait_id}")
async def internal_github_unwatch_pr(
    request: Request,
    wait_id: Annotated[str, Path(min_length=1)],
    deps: InternalDepsDep,
    scope: RunScopeDep,
) -> dict[str, object]:
    """取消指定的 `watch-pr` 一次性监听。"""
    assert_scope_headers_match(request, scope)
    gh_svc = _require_github_service(deps)
    cancelled = await gh_svc.watch_pr_service.cancel_watch(wait_id)
    return dict(redact_dict("github_unwatch_pr", cancelled.model_dump(mode="json"), deps))


__all__ = ["InternalWatchPrRequest", "router"]
