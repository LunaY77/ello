# pyright: strict
"""统一收件箱 v2 FastAPI 路由：分页查询、详情读取与强类型判别联合决议（含 Idempotency-Key）。"""

from __future__ import annotations

import hashlib
import json
from collections.abc import Sequence
from typing import Annotated, Any, Literal

from fastapi import APIRouter, Depends, Header, Path, Query, Request
from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello.core.errors import DomainError, ResourceNotFoundError
from ello.db.v2_schema import InboxKind, InboxState
from ello.repositories.v2.system import IdempotencyKeyRepository
from ello.services.inbox_v2 import (
    BrowserHandoffResolution,
    BrowserWriteResolution,
    ChoiceResolution,
    CmdResolution,
    ComputerForegroundResolution,
    FailResolution,
    InboxAlreadyResolvedError,
    InboxItemView,
    InboxResolution,
    InboxResolutionOutcome,
    InboxService,
    MemoryCandidateResolution,
    ResumeMode,
    canonical_json_bytes,
)

from ..deps import require_auth
from ..errors import Fault, JSONResponse
from ..pagination import decode_pair_cursor, encode_cursor


class InboxListResponse(BaseModel):
    """统一收件箱游标分页列表响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: list[InboxItemView]
    next_cursor: str | None = None
    has_more: bool = False


class InboxResolveResponse(BaseModel):
    """提交人工决议后的标准化响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    item: InboxItemView
    outcome: InboxResolutionOutcome
    resolution: dict[str, JsonValue]
    resumed_via: ResumeMode


class _ResolveRequestBase(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")

    expected_args_hash: str | None = Field(default=None, min_length=1)
    expected_revision: int | None = Field(default=None, ge=1)
    decided_via: str = Field(default="app", min_length=1)
    note: str | None = None


class CmdResolveRequest(_ResolveRequestBase):
    """`cmd` 命令/工具权限审批决议入参。"""

    kind: Literal["cmd"]
    decision: Literal["allow", "deny"]
    remember_scope: Literal["once", "session", "project"] = "once"


class ChoiceResolveRequest(_ResolveRequestBase):
    """`choice` 决策卡决议入参。"""

    kind: Literal["choice"]
    decision: Literal["selected", "dismissed"] = "selected"
    selected_option_ids: tuple[str, ...] = ()


class FailResolveRequest(_ResolveRequestBase):
    """`fail` 异常与高优告警处理决议入参。"""

    kind: Literal["fail"]
    action: Literal["retry", "mark_handled", "ignore"]


class MemoryCandidateResolveRequest(_ResolveRequestBase):
    """`memory_candidate` 候选记忆晋升审批决议入参。"""

    kind: Literal["memory_candidate"]
    action: Literal["accept", "edit_accept", "reject"]
    edited_body: str | None = None


class BrowserHandoffResolveRequest(_ResolveRequestBase):
    """`browser_handoff` 人工接力决议入参。"""

    kind: Literal["browser_handoff"]
    action: Literal["completed", "cancel"]


class BrowserWriteResolveRequest(_ResolveRequestBase):
    """`browser_write` 外站高影响写操作审批决议入参。"""

    kind: Literal["browser_write"]
    decision: Literal["allow", "deny"]


class ComputerForegroundResolveRequest(_ResolveRequestBase):
    """`computer_foreground` 切前台授权审批决议入参。"""

    kind: Literal["computer_foreground"]
    decision: Literal["allow", "deny"]


type InboxResolveRequest = Annotated[
    CmdResolveRequest
    | ChoiceResolveRequest
    | FailResolveRequest
    | MemoryCandidateResolveRequest
    | BrowserHandoffResolveRequest
    | BrowserWriteResolveRequest
    | ComputerForegroundResolveRequest,
    Field(discriminator="kind"),
]


def _to_domain_resolution(payload: InboxResolveRequest) -> InboxResolution:
    if isinstance(payload, CmdResolveRequest):
        return CmdResolution(
            decision=payload.decision,
            remember_scope=payload.remember_scope,
            note=payload.note,
        )
    if isinstance(payload, ChoiceResolveRequest):
        return ChoiceResolution(
            decision=payload.decision,
            selected_option_ids=payload.selected_option_ids,
            note=payload.note,
        )
    if isinstance(payload, FailResolveRequest):
        return FailResolution(action=payload.action, note=payload.note)
    if isinstance(payload, MemoryCandidateResolveRequest):
        return MemoryCandidateResolution(
            action=payload.action,
            edited_body=payload.edited_body,
            note=payload.note,
        )
    if isinstance(payload, BrowserHandoffResolveRequest):
        return BrowserHandoffResolution(action=payload.action, note=payload.note)
    if isinstance(payload, BrowserWriteResolveRequest):
        return BrowserWriteResolution(decision=payload.decision, note=payload.note)
    return ComputerForegroundResolution(decision=payload.decision, note=payload.note)


def _domain_error_response(exc: DomainError) -> JSONResponse:
    return JSONResponse(status_code=exc.http_status, content=exc.to_envelope())


def _fault_response(exc: Fault) -> JSONResponse:
    return JSONResponse(
        status_code=exc.status_code,
        content={
            "error": {
                "code": exc.code,
                "message": str(exc.detail),
                "retryable": False,
                "details": exc.details,
            }
        },
    )


def _hash_request(payload: InboxResolveRequest) -> str:
    return hashlib.sha256(canonical_json_bytes(payload.model_dump(mode="json"))).hexdigest()


def get_inbox_service(request: Request) -> InboxService:
    """从 FastAPI 应用状态获取 v2 `InboxService` 实例（支持 `dependency_overrides` 注入）。"""
    service = getattr(request.app.state, "inbox_service", None)
    if not isinstance(service, InboxService):
        raise Fault(500, "A0001", "InboxService is not configured on app.state")
    return service


def get_idempotency_repo(
    request: Request,
    service: Annotated[InboxService, Depends(get_inbox_service)],
) -> IdempotencyKeyRepository:
    """获取幂等键仓储，默认复用 `InboxService.db` 构造。"""
    existing = getattr(request.app.state, "idempotency_repo", None)
    if isinstance(existing, IdempotencyKeyRepository):
        return existing
    return IdempotencyKeyRepository(service.db)


async def _lookup_cached_response(
    idem_repo: IdempotencyKeyRepository,
    *,
    idem_key: str,
    route: str,
    req_hash: str,
) -> JSONResponse | None:
    cached = await idem_repo.lookup(
        idem_key=idem_key,
        method="POST",
        route=route,
        request_hash=req_hash,
    )
    if cached is None:
        return None
    return JSONResponse(status_code=cached.status_code, content=json.loads(cached.response_json))


async def _list_inbox_items(
    service: Annotated[InboxService, Depends(get_inbox_service)],
    state: Annotated[InboxState | None, Query()] = None,
    kind: Annotated[InboxKind | None, Query()] = None,
    bot_id: Annotated[str | None, Query()] = None,
    session_id: Annotated[str | None, Query()] = None,
    cursor: Annotated[str | None, Query()] = None,
    limit: Annotated[int, Query(ge=1, le=200)] = 50,
) -> InboxListResponse | JSONResponse:
    """按状态、类别、Bot、会话与键集游标分页查询收件箱条目。"""
    try:
        decoded_cursor = decode_pair_cursor(cursor)
    except Fault as exc:
        return _fault_response(exc)
    page = await service.list_items(
        state=state,
        kind=kind,
        bot_id=bot_id,
        session_id=session_id,
        cursor=decoded_cursor,
        limit=limit,
    )
    next_cur = encode_cursor(page.next_cursor[0], page.next_cursor[1]) if page.next_cursor is not None else None
    return InboxListResponse(items=list(page.items), next_cursor=next_cur, has_more=page.has_more)


async def _get_inbox_item(
    item_id: Annotated[str, Path(min_length=1)],
    service: Annotated[InboxService, Depends(get_inbox_service)],
) -> InboxItemView | JSONResponse:
    """按 ID 查询单条收件箱条目完整视图。"""
    view = await service.get_item(item_id)
    if view is None:
        return _domain_error_response(ResourceNotFoundError(entity="inbox_item", entity_id=item_id))
    return view


async def _try_idempotent_fallback(
    idem_repo: IdempotencyKeyRepository,
    *,
    idem_key: str | None,
    route: str,
    req_hash: str,
    conflict_exc: InboxAlreadyResolvedError,
) -> JSONResponse:
    if idem_key is not None:
        try:
            cached = await _lookup_cached_response(idem_repo, idem_key=idem_key, route=route, req_hash=req_hash)
        except DomainError as idem_exc:
            return _domain_error_response(idem_exc)
        if cached is not None:
            return cached
    return _domain_error_response(conflict_exc)


async def _resolve_inbox_item(
    item_id: Annotated[str, Path(min_length=1)],
    payload: InboxResolveRequest,
    service: Annotated[InboxService, Depends(get_inbox_service)],
    idem_repo: Annotated[IdempotencyKeyRepository, Depends(get_idempotency_repo)],
    idempotency_key: Annotated[str | None, Header(alias="Idempotency-Key")] = None,
) -> InboxResolveResponse | JSONResponse:
    """提交强类型判别联合决议（支持 `Idempotency-Key`、`args_hash` 防篡改校验与 409 冲突返回）。"""
    normalized_idem = idempotency_key.strip() if idempotency_key is not None else None
    if idempotency_key is not None and not normalized_idem:
        return _fault_response(Fault(400, "A0004", "Idempotency-Key header must not be empty"))

    route = f"/v1/inbox/{item_id}/resolve"
    req_hash = _hash_request(payload)

    try:
        if normalized_idem is not None:
            cached = await _lookup_cached_response(idem_repo, idem_key=normalized_idem, route=route, req_hash=req_hash)
            if cached is not None:
                return cached
        result = await service.resolve(
            item_id,
            _to_domain_resolution(payload),
            expected_args_hash=payload.expected_args_hash,
            expected_revision=payload.expected_revision,
            decided_via=payload.decided_via,
            note=payload.note,
        )
    except InboxAlreadyResolvedError as exc:
        return await _try_idempotent_fallback(
            idem_repo,
            idem_key=normalized_idem,
            route=route,
            req_hash=req_hash,
            conflict_exc=exc,
        )
    except DomainError as exc:
        return _domain_error_response(exc)

    response_model = InboxResolveResponse(
        item=result.item,
        outcome=result.outcome,
        resolution=result.resolution,
        resumed_via=result.resumed_via,
    )
    if normalized_idem is not None:
        try:
            await idem_repo.insert(
                idem_key=normalized_idem,
                method="POST",
                route=route,
                request_hash=req_hash,
                status_code=200,
                response=response_model.model_dump(mode="json"),
            )
        except DomainError as exc:
            return _domain_error_response(exc)
    return response_model


def create_inbox_router(
    *,
    prefix: str = "/inbox",
    dependencies: Sequence[Any] = (),
) -> APIRouter:
    """构造挂载统一收件箱读、查、决议接口的 FastAPI 路由器。"""
    inbox_router = APIRouter(prefix=prefix, tags=["inbox"], dependencies=list(dependencies))
    inbox_router.add_api_route("", _list_inbox_items, methods=["GET"], response_model=InboxListResponse)
    inbox_router.add_api_route("/{item_id}", _get_inbox_item, methods=["GET"], response_model=InboxItemView)
    inbox_router.add_api_route(
        "/{item_id}/resolve",
        _resolve_inbox_item,
        methods=["POST"],
        response_model=InboxResolveResponse,
    )
    return inbox_router


router = create_inbox_router(dependencies=[Depends(require_auth)])

__all__ = [
    "BrowserHandoffResolveRequest",
    "BrowserWriteResolveRequest",
    "ChoiceResolveRequest",
    "CmdResolveRequest",
    "ComputerForegroundResolveRequest",
    "FailResolveRequest",
    "InboxListResponse",
    "InboxResolveRequest",
    "InboxResolveResponse",
    "MemoryCandidateResolveRequest",
    "create_inbox_router",
    "get_idempotency_repo",
    "get_inbox_service",
    "router",
]
