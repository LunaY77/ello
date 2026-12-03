# pyright: strict
"""连接器白名单与 Bot ACL 治理子组件（含个人订阅制 CLI 合规门禁校验）。"""

from __future__ import annotations

from pydantic import JsonValue

from ello.core.errors import ResourceNotFoundError
from ello.models import BotRow, ConnectorRow

from .compliance import (
    HarnessAuthModeResolver,
    enforce_bot_binding_compliance,
    enforce_whitelist_addition_compliance,
)
from .manager_helpers import whitelist_row_to_view
from .models import UpdateConnectorInput, WhitelistMemberInput, parse_config_json
from .protocol import BotAclEntryView, WhitelistMemberView
from .repository import (
    ConnectorBotAclRepository,
    ConnectorPeerLookup,
    ConnectorWhitelistRepository,
)
from .supervisor import ConnectorRuntimeSupervisor


class ConnectorAccessControl:
    """负责连接器白名单成员、Bot 路由 ACL 以及绑定变更的合规校验。"""

    def __init__(
        self,
        *,
        whitelist_repo: ConnectorWhitelistRepository,
        acl_repo: ConnectorBotAclRepository,
        peers: ConnectorPeerLookup,
        supervisor: ConnectorRuntimeSupervisor,
        auth_resolver: HarnessAuthModeResolver | None,
    ) -> None:
        self._whitelist_repo = whitelist_repo
        self._acl_repo = acl_repo
        self._peers = peers
        self._supervisor = supervisor
        self._auth_resolver = auth_resolver

    async def require_bot(self, bot_id: str) -> BotRow:
        """查询并断言目标 Bot 存在。"""
        bot = await self._peers.get_bot(bot_id)
        if bot is None:
            raise ResourceNotFoundError(entity="bot", entity_id=bot_id)
        return bot

    async def load_bound_bots(self, row: ConnectorRow) -> list[BotRow]:
        """加载与连接器关联的默认 Bot 及全部 ACL 授权 Bot。"""
        bot_ids: set[str] = set()
        if row.default_bot_id is not None:
            bot_ids.add(row.default_bot_id)
        acl_rows = await self._acl_repo.list_for_connector(row.id)
        bot_ids.update(entry.bot_id for entry in acl_rows)
        bots: list[BotRow] = []
        for bid in sorted(bot_ids):
            bot = await self._peers.get_bot(bid)
            if bot is not None:
                bots.append(bot)
        return bots

    async def validate_updated_bound_bots(
        self,
        connector_id: str,
        existing: ConnectorRow,
        payload: UpdateConnectorInput,
        new_config: dict[str, JsonValue],
    ) -> None:
        """在连接器更新时校验默认 Bot 与所有已授权 Bot 的合规门禁。"""
        target_default_bot = (
            payload.default_bot_id if "default_bot_id" in payload.model_fields_set else existing.default_bot_id
        )
        bot_ids: set[str] = set()
        if target_default_bot is not None:
            await self.require_bot(target_default_bot)
            bot_ids.add(target_default_bot)
        acl_rows = await self._acl_repo.list_for_connector(connector_id)
        bot_ids.update(entry.bot_id for entry in acl_rows)
        if not bot_ids:
            return
        whitelist = await self._whitelist_repo.list_for_connector(connector_id)
        for bid in sorted(bot_ids):
            bot = await self._peers.get_bot(bid)
            if bot is not None:
                await enforce_bot_binding_compliance(
                    bot,
                    connector_config=new_config,
                    whitelist=whitelist,
                    auth_resolver=self._auth_resolver,
                )

    async def list_whitelist(self, connector_id: str) -> list[WhitelistMemberView]:
        """列举指定连接器的全部白名单成员。"""
        rows = await self._whitelist_repo.list_for_connector(connector_id)
        return [whitelist_row_to_view(row) for row in rows]

    async def upsert_whitelist_member(
        self,
        row: ConnectorRow,
        payload: WhitelistMemberInput,
    ) -> WhitelistMemberView:
        """新增或更新连接器白名单成员（受个人订阅制 CLI 合规门禁保护）。"""
        existing = await self._whitelist_repo.list_for_connector(row.id)
        bound_bots = await self.load_bound_bots(row)
        await enforce_whitelist_addition_compliance(
            peer_id=payload.peer_id.strip(),
            peer_kind=payload.peer_kind,
            existing_whitelist=existing,
            connector_config=parse_config_json(row.config_json),
            bound_bots=bound_bots,
            auth_resolver=self._auth_resolver,
        )
        saved = await self._whitelist_repo.upsert(
            row.id,
            payload.peer_id.strip(),
            peer_kind=payload.peer_kind,
            display_name=payload.display_name.strip(),
            note=payload.note.strip(),
        )
        self._supervisor.broadcast_global(row.id, "updated", payload={"whitelist_peer": saved.peer_id})
        return whitelist_row_to_view(saved)

    async def remove_whitelist_member(self, connector_id: str, peer_id: str) -> None:
        """移除连接器白名单成员；不存在时抛出 `ResourceNotFoundError`。"""
        removed = await self._whitelist_repo.remove(connector_id, peer_id)
        if not removed:
            raise ResourceNotFoundError(entity="connector_whitelist", entity_id=f"{connector_id}:{peer_id}")
        self._supervisor.broadcast_global(connector_id, "updated", payload={"whitelist_removed": peer_id})

    async def list_bot_acl(self, connector_id: str) -> list[BotAclEntryView]:
        """列举连接器已授权路由的 Bot 列表。"""
        rows = await self._acl_repo.list_for_connector(connector_id)
        return [BotAclEntryView(connector_id=r.connector_id, bot_id=r.bot_id) for r in rows]

    async def grant_bot_acl(self, row: ConnectorRow, bot_id: str) -> BotAclEntryView:
        """授权连接器路由到目标 Bot，执行个人订阅制 CLI `owner_only` 合规门禁校验。"""
        bot = await self.require_bot(bot_id)
        whitelist = await self._whitelist_repo.list_for_connector(row.id)
        await enforce_bot_binding_compliance(
            bot,
            connector_config=parse_config_json(row.config_json),
            whitelist=whitelist,
            auth_resolver=self._auth_resolver,
        )
        saved = await self._acl_repo.grant(row.id, bot_id)
        self._supervisor.broadcast_global(
            row.id, "updated", scope={"bot_id": bot_id}, payload={"granted_bot_id": bot_id}
        )
        return BotAclEntryView(connector_id=saved.connector_id, bot_id=saved.bot_id)

    async def revoke_bot_acl(self, connector_id: str, bot_id: str) -> None:
        """撤销连接器对目标 Bot 的路由授权。"""
        removed = await self._acl_repo.revoke(connector_id, bot_id)
        if not removed:
            raise ResourceNotFoundError(entity="connector_bot_acl", entity_id=f"{connector_id}:{bot_id}")
        self._supervisor.broadcast_global(
            connector_id, "updated", scope={"bot_id": bot_id}, payload={"revoked_bot_id": bot_id}
        )


__all__ = ["ConnectorAccessControl"]
