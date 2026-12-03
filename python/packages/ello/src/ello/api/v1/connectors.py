# pyright: strict
"""可插拔连接器控制面 FastAPI 路由（`/v1/connectors/*`，零特定平台硬编码）。"""

from __future__ import annotations

from typing import Annotated

from fastapi import APIRouter, Depends, Path, Query, Response

from ello.api.deps import ConnectorManagerDep, require_auth, require_write_not_draining
from ello.core.errors import ServerDrainingError
from ello.schemas.connectors import (
    AdapterProbeResult,
    BotAclEntryView,
    BotAclGrantRequest,
    BotAclListResponse,
    ConnectorListResponse,
    ConnectorView,
    CreateConnectorInput,
    UpdateConnectorInput,
    WhitelistListResponse,
    WhitelistMemberInput,
    WhitelistMemberView,
)
from ello.services.connectors import ConnectorManager


def _check_manager_draining(manager: ConnectorManager) -> None:
    if manager.lifespan is not None and manager.lifespan.is_draining:
        raise ServerDrainingError()


def _paginate_connectors(
    items: list[ConnectorView],
    *,
    cursor: str | None,
    limit: int,
) -> ConnectorListResponse:
    start_idx = 0
    if cursor is not None:
        matched = next((idx + 1 for idx, item in enumerate(items) if item.id == cursor), None)
        if matched is not None:
            start_idx = matched
    sliced = items[start_idx : start_idx + limit + 1]
    has_more = len(sliced) > limit
    page_items = sliced[:limit]
    next_cursor = page_items[-1].id if has_more and page_items else None
    return ConnectorListResponse(items=tuple(page_items), next_cursor=next_cursor, has_more=has_more)


router = APIRouter(
    prefix="/connectors",
    tags=["connectors"],
    dependencies=[Depends(require_auth), Depends(require_write_not_draining)],
)


@router.get("", response_model=ConnectorListResponse)
async def list_connectors(
    manager: ConnectorManagerDep,
    kind: Annotated[str | None, Query()] = None,
    enabled_only: Annotated[bool, Query()] = False,
    cursor: Annotated[str | None, Query()] = None,
    limit: Annotated[int, Query(ge=1, le=200)] = 50,
) -> ConnectorListResponse:
    """分页列举可插拔连接器安全视图（绝不回显明文凭据）。"""
    items = await manager.list_connectors(kind=kind, enabled_only=enabled_only)
    return _paginate_connectors(items, cursor=cursor, limit=limit)


@router.post("", response_model=ConnectorView, status_code=201)
async def create_connector(payload: CreateConnectorInput, manager: ConnectorManagerDep) -> ConnectorView:
    """创建可插拔连接器并写入 Secret-Ref 凭据句柄。"""
    _check_manager_draining(manager)
    return await manager.create_connector(payload)


@router.get("/{cid}", response_model=ConnectorView)
async def get_connector(cid: Annotated[str, Path(min_length=1)], manager: ConnectorManagerDep) -> ConnectorView:
    """查询单个连接器的配置摘要、连接态与凭据来源（无明文）。"""
    return await manager.get_connector(cid)


@router.patch("/{cid}", response_model=ConnectorView)
async def update_connector(
    cid: Annotated[str, Path(min_length=1)],
    payload: UpdateConnectorInput,
    manager: ConnectorManagerDep,
) -> ConnectorView:
    """按乐观锁 `expected_revision` 更新连接器配置与凭据句柄。"""
    _check_manager_draining(manager)
    return await manager.update_connector(cid, payload)


@router.delete("/{cid}", status_code=204)
async def delete_connector(cid: Annotated[str, Path(min_length=1)], manager: ConnectorManagerDep) -> Response:
    """热停并删除连接器及其密钥引用。"""
    _check_manager_draining(manager)
    await manager.delete_connector(cid)
    return Response(status_code=204)


@router.post("/{cid}/start", response_model=ConnectorView)
async def start_connector(cid: Annotated[str, Path(min_length=1)], manager: ConnectorManagerDep) -> ConnectorView:
    """运行期热启动连接器适配器。"""
    _check_manager_draining(manager)
    return await manager.start(cid)


@router.post("/{cid}/stop", response_model=ConnectorView)
async def stop_connector(cid: Annotated[str, Path(min_length=1)], manager: ConnectorManagerDep) -> ConnectorView:
    """运行期热停止连接器适配器并释放资源。"""
    _check_manager_draining(manager)
    return await manager.stop(cid)


@router.post("/{cid}/reconnect", response_model=ConnectorView)
async def reconnect_connector(cid: Annotated[str, Path(min_length=1)], manager: ConnectorManagerDep) -> ConnectorView:
    """运行期原子热重连连接器适配器。"""
    _check_manager_draining(manager)
    return await manager.reconnect(cid)


@router.post("/{cid}/probe", response_model=AdapterProbeResult)
async def probe_connector(cid: Annotated[str, Path(min_length=1)], manager: ConnectorManagerDep) -> AdapterProbeResult:
    """执行非破坏性凭据与连通性自检。"""
    _check_manager_draining(manager)
    return await manager.probe(cid)


@router.get("/{cid}/whitelist", response_model=WhitelistListResponse)
async def list_whitelist(
    cid: Annotated[str, Path(min_length=1)],
    manager: ConnectorManagerDep,
) -> WhitelistListResponse:
    """列举指定连接器的全部白名单成员。"""
    items = await manager.list_whitelist(cid)
    return WhitelistListResponse(items=tuple(items))


@router.post("/{cid}/whitelist", response_model=WhitelistMemberView, status_code=201)
async def upsert_whitelist_member(
    cid: Annotated[str, Path(min_length=1)],
    payload: WhitelistMemberInput,
    manager: ConnectorManagerDep,
) -> WhitelistMemberView:
    """新增或更新连接器白名单成员（受个人订阅制 CLI 合规门禁保护）。"""
    _check_manager_draining(manager)
    return await manager.upsert_whitelist_member(cid, payload)


@router.delete("/{cid}/whitelist/{peer_id}", status_code=204)
async def remove_whitelist_member(
    cid: Annotated[str, Path(min_length=1)],
    peer_id: Annotated[str, Path(min_length=1)],
    manager: ConnectorManagerDep,
) -> Response:
    """从连接器白名单中移除指定联系人。"""
    _check_manager_draining(manager)
    await manager.remove_whitelist_member(cid, peer_id)
    return Response(status_code=204)


@router.get("/{cid}/bot-acl", response_model=BotAclListResponse)
async def list_bot_acl(cid: Annotated[str, Path(min_length=1)], manager: ConnectorManagerDep) -> BotAclListResponse:
    """列举指定连接器允许路由访问的 Bot 列表。"""
    items = await manager.list_bot_acl(cid)
    return BotAclListResponse(items=tuple(items))


@router.post("/{cid}/bot-acl", response_model=BotAclEntryView, status_code=201)
async def grant_bot_acl_post(
    cid: Annotated[str, Path(min_length=1)],
    payload: BotAclGrantRequest,
    manager: ConnectorManagerDep,
) -> BotAclEntryView:
    """为连接器授予指定 Bot 的路由访问权限。"""
    _check_manager_draining(manager)
    return await manager.grant_bot_acl(cid, payload.bot_id)


@router.put("/{cid}/bot-acl/{bot_id}", response_model=BotAclEntryView)
async def grant_bot_acl_put(
    cid: Annotated[str, Path(min_length=1)],
    bot_id: Annotated[str, Path(min_length=1)],
    manager: ConnectorManagerDep,
) -> BotAclEntryView:
    """幂等授予连接器访问指定 Bot 的路由权限。"""
    _check_manager_draining(manager)
    return await manager.grant_bot_acl(cid, bot_id)


@router.delete("/{cid}/bot-acl/{bot_id}", status_code=204)
async def revoke_bot_acl(
    cid: Annotated[str, Path(min_length=1)],
    bot_id: Annotated[str, Path(min_length=1)],
    manager: ConnectorManagerDep,
) -> Response:
    """撤销连接器对指定 Bot 的路由访问权限。"""
    _check_manager_draining(manager)
    await manager.revoke_bot_acl(cid, bot_id)
    return Response(status_code=204)


__all__ = ["router"]
