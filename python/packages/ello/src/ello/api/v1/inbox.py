# pyright: strict
"""统一收件箱控制面 FastAPI 路由：分页查询、详情读取与强类型判别联合决议（含 Idempotency-Key）。"""

from __future__ import annotations

import hashlib
import json
from typing import Annotated

from fastapi import APIRouter, Depends, Header, Path, Query

from ello.api.deps import IdempotencyRepoDep, InboxServiceDep, require_auth
from ello.api.errors import Fault, JSONResponse
from ello.api.pagination import decode_pair_cursor, encode_cursor
from ello.core.errors import ResourceNotFoundError
from ello.models.enums import InboxKind, InboxState
from ello.schemas.inbox import (
    InboxItemView,
    InboxListResponse,
    InboxResolveRequest,
    InboxResolveResponse,
    to_domain_resolution,
)
from ello.services.inbox import InboxAlreadyResolvedError, canonical_json_bytes
from ello.services.sessions import IdempotencyKeyRepository


def _hash_request(payload: InboxResolveRequest) -> str:
    return hashlib.sha256(canonical_json_bytes(payload.model_dump(mode="json"))).hexdigest()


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


router = APIRouter(prefix="/inbox", tags=["inbox"], dependencies=[Depends(require_auth)])


@router.get("", response_model=InboxListResponse)
async def list_inbox_items(
    service: InboxServiceDep,
    state: Annotated[InboxState | None, Query()] = None,
    kind: Annotated[InboxKind | None, Query()] = None,
    bot_id: Annotated[str | None, Query()] = None,
    session_id: Annotated[str | None, Query()] = None,
    cursor: Annotated[str | None, Query()] = None,
    limit: Annotated[int, Query(ge=1, le=200)] = 50,
) -> InboxListResponse:
    """按状态、类别、Bot、会话与键集游标分页查询收件箱条目。"""
    decoded_cursor = decode_pair_cursor(cursor)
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


@router.get("/{item_id}", response_model=InboxItemView)
async def get_inbox_item(
    item_id: Annotated[str, Path(min_length=1)],
    service: InboxServiceDep,
) -> InboxItemView:
    """按 ID 查询单条收件箱条目完整视图。"""
    view = await service.get_item(item_id)
    if view is None:
        raise ResourceNotFoundError(entity="inbox_item", entity_id=item_id)
    return view


@router.post("/{item_id}/resolve", response_model=InboxResolveResponse)
async def resolve_inbox_item(
    item_id: Annotated[str, Path(min_length=1)],
    payload: InboxResolveRequest,
    service: InboxServiceDep,
    idem_repo: IdempotencyRepoDep,
    idempotency_key: Annotated[str | None, Header(alias="Idempotency-Key")] = None,
) -> InboxResolveResponse | JSONResponse:
    """提交强类型判别联合决议（支持 `Idempotency-Key`、`args_hash` 防篡改校验与 409 冲突返回）。"""
    normalized_idem = idempotency_key.strip() if idempotency_key is not None else None
    if idempotency_key is not None and not normalized_idem:
        raise Fault(400, "A0004", "Idempotency-Key header must not be empty")

    route = f"/v1/inbox/{item_id}/resolve"
    req_hash = _hash_request(payload)

    if normalized_idem is not None:
        cached = await _lookup_cached_response(idem_repo, idem_key=normalized_idem, route=route, req_hash=req_hash)
        if cached is not None:
            return cached

    try:
        result = await service.resolve(
            item_id,
            to_domain_resolution(payload),
            expected_args_hash=payload.expected_args_hash,
            expected_revision=payload.expected_revision,
            decided_via=payload.decided_via,
            note=payload.note,
        )
    except InboxAlreadyResolvedError:
        if normalized_idem is not None:
            cached = await _lookup_cached_response(idem_repo, idem_key=normalized_idem, route=route, req_hash=req_hash)
            if cached is not None:
                return cached
        raise

    response_model = InboxResolveResponse(
        item=result.item,
        outcome=result.outcome,
        resolution=result.resolution,
        resumed_via=result.resumed_via,
    )
    if normalized_idem is not None:
        await idem_repo.insert(
            idem_key=normalized_idem,
            method="POST",
            route=route,
            request_hash=req_hash,
            status_code=200,
            response=response_model.model_dump(mode="json"),
        )
    return response_model


__all__ = ["router"]
