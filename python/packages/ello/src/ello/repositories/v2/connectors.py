"""Connectors、白名单、Bot ACL、路由映射与泛化 Outbox 表 v2 数据访问仓储。"""

from __future__ import annotations

from typing import Any

from sqlalchemy import delete, or_, select

from ello.core.errors import ResourceNotFoundError
from ello.db.v2_database import V2Database
from ello.db.v2_models import (
    ConnectorBotAclRow,
    ConnectorRouteRow,
    ConnectorRow,
    ConnectorWhitelistRow,
    OutboxItemRow,
)
from ello.db.v2_schema import (
    ID_PREFIX_CONNECTOR,
    ID_PREFIX_OUTBOX,
    ConnectorConnectionState,
    ConnectorTransportMode,
    OutboxKind,
    OutboxStatus,
    generate_id,
)

from ._base import UNSET, Unset, UnsetType, dumps_json, rowcount_of, update_with_revision


class ConnectorRepository:
    """封装 `connectors` 表的可插拔连接器配置与连接态读写。"""

    def __init__(self, db: V2Database) -> None:
        self.db = db

    async def get(self, connector_id: str) -> ConnectorRow | None:
        """按主键查询连接器。"""
        async with self.db.read_session() as session:
            return await session.get(ConnectorRow, connector_id)

    async def list(self, *, kind: str | None = None, enabled_only: bool = False) -> list[ConnectorRow]:
        """按类别或启用态列举连接器。"""
        async with self.db.read_session() as session:
            stmt = select(ConnectorRow)
            if kind is not None:
                stmt = stmt.where(ConnectorRow.kind == kind)
            if enabled_only:
                stmt = stmt.where(ConnectorRow.enabled == 1)
            stmt = stmt.order_by(ConnectorRow.created_at.asc(), ConnectorRow.id.asc())
            return list((await session.execute(stmt)).scalars().all())

    async def create(
        self,
        *,
        kind: str,
        name: str,
        connector_id: str | None = None,
        mark: str = "",
        enabled: bool = True,
        transport_mode: ConnectorTransportMode | None = None,
        endpoint: str | None = None,
        app_id: str | None = None,
        secret_ref: str | None = None,
        config: dict[str, Any] | None = None,
        default_bot_id: str | None = None,
    ) -> ConnectorRow:
        """创建连接器（仅保存 `secret_ref` 句柄，不落盘明文密钥）。"""
        now = self.db.now()
        cid = connector_id or generate_id(ID_PREFIX_CONNECTOR)
        async with self.db.uow() as uow:
            row = ConnectorRow(
                id=cid,
                kind=kind,
                name=name,
                mark=mark,
                enabled=int(enabled),
                transport_mode=transport_mode,
                endpoint=endpoint,
                app_id=app_id,
                secret_ref=secret_ref,
                config_json=dumps_json(config or {}),
                default_bot_id=default_bot_id,
                connection_state="disconnected",
                revision=1,
                created_at=now,
                updated_at=now,
            )
            uow.session.add(row)
            await uow.session.flush()
            uow.track("connector", "created", cid, revision=1, patch={"kind": kind, "name": name})
            return row

    async def update(
        self,
        connector_id: str,
        *,
        expected_revision: int,
        name: str | Unset = UNSET,
        mark: str | Unset = UNSET,
        enabled: bool | Unset = UNSET,
        transport_mode: ConnectorTransportMode | Unset | None = UNSET,
        endpoint: str | Unset | None = UNSET,
        app_id: str | Unset | None = UNSET,
        secret_ref: str | Unset | None = UNSET,
        config: dict[str, Any] | Unset = UNSET,
        default_bot_id: str | Unset | None = UNSET,
    ) -> ConnectorRow:
        """按乐观锁 `expected_revision` 更新连接器配置。"""
        values: dict[str, Any] = {"updated_at": self.db.now()}
        patch: dict[str, Any] = {}
        for key, val in (
            ("name", name),
            ("mark", mark),
            ("transport_mode", transport_mode),
            ("endpoint", endpoint),
            ("app_id", app_id),
            ("secret_ref", secret_ref),
            ("default_bot_id", default_bot_id),
        ):
            if not isinstance(val, UnsetType):
                values[key] = val
                if key != "secret_ref":
                    patch[key] = val
        if not isinstance(enabled, UnsetType):
            values["enabled"] = int(enabled)
            patch["enabled"] = enabled
        if not isinstance(config, UnsetType):
            values["config_json"] = dumps_json(config)

        async with self.db.uow() as uow:
            row = await update_with_revision(
                uow.session,
                model=ConnectorRow,
                pk_attr=ConnectorRow.id,
                rev_attr=ConnectorRow.revision,
                entity_name="connector",
                entity_id=connector_id,
                expected_revision=expected_revision,
                values=values,
            )
            uow.track("connector", "updated", connector_id, revision=row.revision, patch=patch)
            return row

    async def update_connection_state(
        self,
        connector_id: str,
        *,
        connection_state: ConnectorConnectionState,
        last_error: str | None = None,
    ) -> ConnectorRow:
        """更新连接器实时连接态与最近诊断错误。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            row = await uow.session.get(ConnectorRow, connector_id)
            if row is None:
                raise ResourceNotFoundError(entity="connector", entity_id=connector_id)
            row.connection_state = connection_state
            row.last_error = last_error
            if connection_state == "connected":
                row.last_connected_at = now
            row.updated_at = now
            await uow.session.flush()
            uow.track(
                "connector",
                "state_changed",
                connector_id,
                revision=row.revision,
                patch={"connection_state": connection_state, "last_error": last_error},
            )
            return row

    async def delete(self, connector_id: str) -> None:
        """删除连接器及其级联白名单/路由记录。"""
        async with self.db.uow() as uow:
            result = await uow.session.execute(delete(ConnectorRow).where(ConnectorRow.id == connector_id))
            if rowcount_of(result) == 0:
                raise ResourceNotFoundError(entity="connector", entity_id=connector_id)
            uow.track("connector", "deleted", connector_id)


class ConnectorWhitelistRepository:
    """封装 `connector_whitelist` 表的结构化白名单成员管理。"""

    def __init__(self, db: V2Database) -> None:
        self.db = db

    async def upsert(
        self,
        connector_id: str,
        peer_id: str,
        *,
        peer_kind: str = "dm",
        display_name: str = "",
        note: str = "",
    ) -> ConnectorWhitelistRow:
        """新增或更新连接器白名单成员。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            existing = await uow.session.get(ConnectorWhitelistRow, (connector_id, peer_id))
            if existing is not None:
                existing.peer_kind = peer_kind
                existing.display_name = display_name
                existing.note = note
                row = existing
            else:
                row = ConnectorWhitelistRow(
                    connector_id=connector_id,
                    peer_id=peer_id,
                    peer_kind=peer_kind,
                    display_name=display_name,
                    note=note,
                    created_at=now,
                )
                uow.session.add(row)
            await uow.session.flush()
            uow.track("connector", "updated", connector_id, patch={"whitelist_peer": peer_id})
            return row

    async def remove(self, connector_id: str, peer_id: str) -> bool:
        """移除连接器白名单成员。"""
        async with self.db.uow() as uow:
            result = await uow.session.execute(
                delete(ConnectorWhitelistRow).where(
                    ConnectorWhitelistRow.connector_id == connector_id,
                    ConnectorWhitelistRow.peer_id == peer_id,
                )
            )
            removed = rowcount_of(result) > 0
            if removed:
                uow.track("connector", "updated", connector_id, patch={"whitelist_removed": peer_id})
            return removed

    async def is_allowed(self, connector_id: str, peer_id: str) -> bool:
        """判断指定联系人是否在连接器白名单内。"""
        async with self.db.read_session() as session:
            return (await session.get(ConnectorWhitelistRow, (connector_id, peer_id))) is not None

    async def list_for_connector(self, connector_id: str) -> list[ConnectorWhitelistRow]:
        """列出指定连接器的全部白名单成员。"""
        async with self.db.read_session() as session:
            stmt = (
                select(ConnectorWhitelistRow)
                .where(ConnectorWhitelistRow.connector_id == connector_id)
                .order_by(ConnectorWhitelistRow.created_at.asc())
            )
            return list((await session.execute(stmt)).scalars().all())


class ConnectorBotAclRepository:
    """封装 `connector_bot_acl` 表的连接器-Bot 路由访问控制。"""

    def __init__(self, db: V2Database) -> None:
        self.db = db

    async def grant(self, connector_id: str, bot_id: str) -> ConnectorBotAclRow:
        """允许连接器访问指定 Bot（幂等）。"""
        async with self.db.uow() as uow:
            existing = await uow.session.get(ConnectorBotAclRow, (connector_id, bot_id))
            if existing is not None:
                return existing
            row = ConnectorBotAclRow(connector_id=connector_id, bot_id=bot_id)
            uow.session.add(row)
            await uow.session.flush()
            uow.track("connector", "updated", connector_id, scope={"bot_id": bot_id})
            return row

    async def revoke(self, connector_id: str, bot_id: str) -> bool:
        """撤销连接器对指定 Bot 的访问授权。"""
        async with self.db.uow() as uow:
            result = await uow.session.execute(
                delete(ConnectorBotAclRow).where(
                    ConnectorBotAclRow.connector_id == connector_id,
                    ConnectorBotAclRow.bot_id == bot_id,
                )
            )
            return rowcount_of(result) > 0

    async def is_allowed(self, connector_id: str, bot_id: str) -> bool:
        """校验连接器是否允许路由到目标 Bot。"""
        async with self.db.read_session() as session:
            return (await session.get(ConnectorBotAclRow, (connector_id, bot_id))) is not None

    async def list_for_connector(self, connector_id: str) -> list[ConnectorBotAclRow]:
        """列举连接器已授权的全部 Bot ID 记录。"""
        async with self.db.read_session() as session:
            stmt = select(ConnectorBotAclRow).where(ConnectorBotAclRow.connector_id == connector_id)
            return list((await session.execute(stmt)).scalars().all())


class ConnectorRouteRepository:
    """封装 `connector_routes` 表的多联系人 × 多 Bot 活跃会话映射。"""

    def __init__(self, db: V2Database) -> None:
        self.db = db

    async def get(self, connector_id: str, peer_id: str, bot_id: str) -> ConnectorRouteRow | None:
        """按复合主键查询活跃会话路由。"""
        async with self.db.read_session() as session:
            return await session.get(ConnectorRouteRow, (connector_id, peer_id, bot_id))

    async def upsert(
        self,
        connector_id: str,
        peer_id: str,
        bot_id: str,
        active_session_id: str,
    ) -> ConnectorRouteRow:
        """绑定或切换 `(connector_id, peer_id, bot_id)` 对应的活跃会话。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            existing = await uow.session.get(ConnectorRouteRow, (connector_id, peer_id, bot_id))
            if existing is not None:
                existing.active_session_id = active_session_id
                existing.updated_at = now
                row = existing
            else:
                row = ConnectorRouteRow(
                    connector_id=connector_id,
                    peer_id=peer_id,
                    bot_id=bot_id,
                    active_session_id=active_session_id,
                    updated_at=now,
                )
                uow.session.add(row)
            await uow.session.flush()
            return row

    async def delete(self, connector_id: str, peer_id: str, bot_id: str) -> bool:
        """删除指定联系人与 Bot 的路由映射。"""
        async with self.db.uow() as uow:
            result = await uow.session.execute(
                delete(ConnectorRouteRow).where(
                    ConnectorRouteRow.connector_id == connector_id,
                    ConnectorRouteRow.peer_id == peer_id,
                    ConnectorRouteRow.bot_id == bot_id,
                )
            )
            return rowcount_of(result) > 0


class OutboxV2Repository:
    """封装 v2 `outbox_items` 表的幂等入队、重试扫描与状态迁移。"""

    def __init__(self, db: V2Database) -> None:
        self.db = db

    async def get(self, outbox_id: str) -> OutboxItemRow | None:
        """按主键查询出站条目。"""
        async with self.db.read_session() as session:
            return await session.get(OutboxItemRow, outbox_id)

    async def get_by_idem_key(self, idem_key: str) -> OutboxItemRow | None:
        """按幂等键查询出站条目。"""
        async with self.db.read_session() as session:
            stmt = select(OutboxItemRow).where(OutboxItemRow.idem_key == idem_key)
            return (await session.execute(stmt)).scalar_one_or_none()

    async def enqueue(
        self,
        *,
        connector_id: str,
        peer_id: str,
        kind: OutboxKind,
        idem_key: str,
        payload: dict[str, Any],
        outbox_id: str | None = None,
        session_id: str | None = None,
        run_id: str | None = None,
        next_retry_at: str | None = None,
    ) -> OutboxItemRow:
        """幂等入队出站投递项；若同 `idem_key` 已存在则直接返回原记录。"""
        now = self.db.now()
        oid = outbox_id or generate_id(ID_PREFIX_OUTBOX)
        async with self.db.uow() as uow:
            existing = (
                await uow.session.execute(select(OutboxItemRow).where(OutboxItemRow.idem_key == idem_key))
            ).scalar_one_or_none()
            if existing is not None:
                return existing
            row = OutboxItemRow(
                id=oid,
                connector_id=connector_id,
                peer_id=peer_id,
                session_id=session_id,
                run_id=run_id,
                kind=kind,
                idem_key=idem_key,
                payload_json=dumps_json(payload),
                status="pending",
                attempts=0,
                next_retry_at=next_retry_at or now,
                created_at=now,
                updated_at=now,
            )
            uow.session.add(row)
            await uow.session.flush()
            uow.track("outbox", "created", oid, scope={"session_id": session_id}, patch={"status": "pending"})
            return row

    async def list_due(self, *, now: str | None = None, limit: int = 50) -> list[OutboxItemRow]:
        """扫描待发送且已到重试时间的出站条目。"""
        cutoff = now or self.db.now()
        async with self.db.read_session() as session:
            stmt = (
                select(OutboxItemRow)
                .where(
                    OutboxItemRow.status == "pending",
                    or_(OutboxItemRow.next_retry_at.is_(None), OutboxItemRow.next_retry_at <= cutoff),
                )
                .order_by(OutboxItemRow.next_retry_at.asc(), OutboxItemRow.created_at.asc())
                .limit(limit)
            )
            return list((await session.execute(stmt)).scalars().all())

    async def update_status(
        self,
        outbox_id: str,
        *,
        status: OutboxStatus,
        attempts: int | None = None,
        last_error: str | None = None,
        next_retry_at: str | None = None,
    ) -> OutboxItemRow:
        """更新出站投递项状态与重试计数。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            row = await uow.session.get(OutboxItemRow, outbox_id)
            if row is None:
                raise ResourceNotFoundError(entity="outbox_item", entity_id=outbox_id)
            row.status = status
            if attempts is not None:
                row.attempts = attempts
            if last_error is not None:
                row.last_error = last_error
            if next_retry_at is not None:
                row.next_retry_at = next_retry_at
            row.updated_at = now
            await uow.session.flush()
            uow.track(
                "outbox",
                "state_changed",
                outbox_id,
                scope={"session_id": row.session_id},
                patch={"status": status},
            )
            return row


__all__ = [
    "ConnectorBotAclRepository",
    "ConnectorRepository",
    "ConnectorRouteRepository",
    "ConnectorWhitelistRepository",
    "OutboxV2Repository",
]
