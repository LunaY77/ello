# pyright: strict
"""可插拔 `ConnectorManager`：零适配器硬编码、运行期热启停/重连、Secret-Ref 边界、白名单与 Bot ACL 治理。"""

from __future__ import annotations

import asyncio
from collections.abc import Sequence

from pydantic import JsonValue

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError, ServerDrainingError
from ello.core.lifespan import SUBSYSTEM_ORDER_CONNECTORS, LifespanCoordinator
from ello.core.logging import log
from ello.models import (
    ID_PREFIX_CONNECTOR,
    BotRow,
    ConnectorRow,
    generate_id,
)
from ello.services.realtime.hub import RealtimeHub
from ello.services.realtime.redaction import SecretRedactor

from .access_control import ConnectorAccessControl
from .compliance import (
    HarnessAuthModeResolver,
    enforce_bot_binding_compliance,
)
from .errors import ConnectorInvalidConfigError
from .manager_helpers import (
    build_connector_view,
    merge_updated_config,
    requires_connector_reload,
    resolve_updated_secret,
    store_initial_secret,
)
from .models import (
    ENCRYPT_KEY_REF_FIELD,
    CreateConnectorInput,
    UpdateConnectorInput,
    WhitelistMemberInput,
    extract_encrypt_key_ref,
    parse_config_json,
)
from .protocol import (
    AdapterHealth,
    AdapterProbeResult,
    AdapterRegistry,
    BotAclEntryView,
    ConnectorAdapter,
    ConnectorConfig,
    ConnectorView,
    InboundSink,
    WhitelistMemberView,
)
from .repository import (
    UNSET,
    ConnectorBotAclRepository,
    ConnectorPeerLookup,
    ConnectorRepository,
    ConnectorWhitelistRepository,
)
from .secrets import (
    PluggableSecretStore,
    SecretStore,
    assert_config_has_no_plaintext_secrets,
)
from .supervisor import ConnectorRuntimeSupervisor


class ConnectorManager:
    """可插拔连接器统一管理器：负责配置治理、密钥边界、合规门禁与运行时适配器监督委托。"""

    def __init__(
        self,
        db: Database,
        adapters: AdapterRegistry,
        *,
        secrets: SecretStore | None = None,
        inbound_sink: InboundSink | None = None,
        realtime: RealtimeHub | None = None,
        lifespan: LifespanCoordinator | None = None,
        redactor: SecretRedactor | None = None,
        auth_resolver: HarnessAuthModeResolver | None = None,
    ) -> None:
        self._db = db
        self._adapters = adapters
        self._secrets: SecretStore = secrets if secrets is not None else PluggableSecretStore()
        self._lifespan = lifespan
        effective_redactor = redactor or (realtime.redactor if realtime is not None else SecretRedactor())
        self._auth_resolver = auth_resolver

        self._repo = ConnectorRepository(db)
        self._whitelist_repo = ConnectorWhitelistRepository(db)
        self._acl_repo = ConnectorBotAclRepository(db)
        self._peers = ConnectorPeerLookup(db)
        self._supervisor = ConnectorRuntimeSupervisor(
            adapters=adapters,
            secrets=self._secrets,
            repo=self._repo,
            whitelist_repo=self._whitelist_repo,
            redactor=effective_redactor,
            realtime=realtime,
            inbound_sink=inbound_sink,
        )
        self._access = ConnectorAccessControl(
            whitelist_repo=self._whitelist_repo,
            acl_repo=self._acl_repo,
            peers=self._peers,
            supervisor=self._supervisor,
            auth_resolver=auth_resolver,
        )
        self._locks: dict[str, asyncio.Lock] = {}

        if self._lifespan is not None:
            self._lifespan.register_ingress_stopper("connectors.ingress", self._supervisor.begin_draining)
            self._lifespan.register_subsystem("connectors", self.close, order=SUBSYSTEM_ORDER_CONNECTORS)

    @property
    def db(self) -> Database:
        """底层控制面数据库实例。"""
        return self._db

    @property
    def adapters(self) -> AdapterRegistry:
        """已注册的适配器工厂注册表。"""
        return self._adapters

    @property
    def secrets(self) -> SecretStore:
        """连接器密钥引用存储实例。"""
        return self._secrets

    @property
    def lifespan(self) -> LifespanCoordinator | None:
        """关联的有序停机协调器（若已挂载）。"""
        return self._lifespan

    @property
    def active_count(self) -> int:
        """当前运行中的连接器实例数量。"""
        return self._supervisor.active_count

    def get_adapter(self, connector_id: str) -> ConnectorAdapter | None:
        """返回运行中的适配器实例（实现 `OutboxAdapterLookup` 协议）。"""
        return self._supervisor.get_adapter(connector_id)

    async def get_adapter_config(self, connector_id: str) -> ConnectorConfig:
        """返回指定连接器的内部适配器配置快照（仅含 `secret_ref` 引用句柄，绝不含明文）。"""
        row = await self._require_connector(connector_id)
        return self._supervisor.to_adapter_config(row)

    def set_inbound_sink(self, sink: InboundSink) -> None:
        """绑定入站消息路由接收端（支持打破初始化期循环构造顺序）。"""
        self._supervisor.set_inbound_sink(sink)

    def _assert_accepting(self) -> None:
        if self._supervisor.is_draining or (self._lifespan is not None and self._lifespan.is_draining):
            raise ServerDrainingError()

    def _lock_for(self, connector_id: str) -> asyncio.Lock:
        lock = self._locks.get(connector_id)
        if lock is None:
            lock = asyncio.Lock()
            self._locks[connector_id] = lock
        return lock

    async def create_connector(self, payload: CreateConnectorInput) -> ConnectorView:
        """创建连接器配置、写入 Secret-Ref 句柄、校验合规门禁并可选立即热启动。"""
        self._assert_accepting()
        normalized_kind = payload.kind.strip().lower()
        self._adapters.get(normalized_kind)
        assert_config_has_no_plaintext_secrets(payload.config)

        connector_id = generate_id(ID_PREFIX_CONNECTOR)
        config_data: dict[str, JsonValue] = dict(payload.config)

        if payload.default_bot_id is not None:
            bot = await self._require_bot(payload.default_bot_id)
            await enforce_bot_binding_compliance(
                bot,
                connector_config=config_data,
                whitelist=(),
                auth_resolver=self._auth_resolver,
            )

        secret_ref = await store_initial_secret(
            self._secrets, connector_id, "app_secret", payload.app_secret, payload.secret_ref
        )
        encrypt_ref = await store_initial_secret(
            self._secrets, connector_id, "encrypt_key", payload.encrypt_key, payload.encrypt_key_ref
        )
        if encrypt_ref is not None:
            config_data[ENCRYPT_KEY_REF_FIELD] = encrypt_ref

        row = await self._repo.create(
            connector_id=connector_id,
            kind=normalized_kind,
            name=payload.name.strip(),
            mark=payload.mark.strip(),
            enabled=payload.enabled,
            transport_mode=payload.transport_mode,
            endpoint=payload.endpoint,
            app_id=payload.app_id,
            secret_ref=secret_ref,
            config=config_data,
            default_bot_id=payload.default_bot_id,
        )
        if payload.default_bot_id is not None:
            await self._acl_repo.grant(connector_id, payload.default_bot_id)

        view = await self._to_view(row)
        self._supervisor.broadcast_global(
            row.id,
            "created",
            revision=row.revision,
            payload={"kind": row.kind, "name": row.name},
        )
        log.info(
            "已创建连接器",
            event_name="connector_created",
            connector_id=row.id,
            kind=row.kind,
            has_secret=view.has_secret,
            secret_source=view.secret_source,
        )
        if payload.enabled and payload.auto_start:
            return await self.start(row.id)
        return view

    async def get_connector(self, connector_id: str) -> ConnectorView:
        """按主键查询连接器安全视图（绝不回显明文凭据）。"""
        row = await self._require_connector(connector_id)
        return await self._to_view(row)

    async def list_connectors(
        self,
        *,
        kind: str | None = None,
        enabled_only: bool = False,
    ) -> list[ConnectorView]:
        """列举已配置的连接器安全视图。"""
        normalized_kind = kind.strip().lower() if kind is not None else None
        rows = await self._repo.list(kind=normalized_kind, enabled_only=enabled_only)
        return [await self._to_view(row) for row in rows]

    async def update_connector(self, connector_id: str, payload: UpdateConnectorInput) -> ConnectorView:
        """按乐观锁更新连接器配置与凭据引用，并在必要时对活跃连接器执行热重载或热停止。"""
        self._assert_accepting()
        async with self._lock_for(connector_id):
            existing = await self._require_connector(connector_id)
            old_config = parse_config_json(existing.config_json)
            new_config = merge_updated_config(old_config, payload.config)
            fields_set = payload.model_fields_set
            await self._access.validate_updated_bound_bots(connector_id, existing, payload, new_config)

            secret_ref, old_secret_to_delete = await resolve_updated_secret(
                self._secrets,
                connector_id=connector_id,
                slot="app_secret",
                current_ref=existing.secret_ref,
                plaintext=payload.app_secret,
                explicit_ref=payload.secret_ref,
                clear=payload.clear_secret,
            )
            enc_ref, old_enc_to_delete = await resolve_updated_secret(
                self._secrets,
                connector_id=connector_id,
                slot="encrypt_key",
                current_ref=extract_encrypt_key_ref(old_config),
                plaintext=payload.encrypt_key,
                explicit_ref=payload.encrypt_key_ref,
                clear=payload.clear_encrypt_key,
            )
            if enc_ref is None:
                new_config.pop(ENCRYPT_KEY_REF_FIELD, None)
            else:
                new_config[ENCRYPT_KEY_REF_FIELD] = enc_ref

            updated = await self._repo.update(
                connector_id,
                expected_revision=payload.expected_revision,
                name=payload.name.strip() if payload.name is not None else UNSET,
                mark=payload.mark.strip() if payload.mark is not None else UNSET,
                enabled=payload.enabled if payload.enabled is not None else UNSET,
                transport_mode=payload.transport_mode if "transport_mode" in fields_set else UNSET,
                endpoint=payload.endpoint if "endpoint" in fields_set else UNSET,
                app_id=payload.app_id if "app_id" in fields_set else UNSET,
                secret_ref=secret_ref,
                config=new_config,
                default_bot_id=payload.default_bot_id if "default_bot_id" in fields_set else UNSET,
            )
            await self._finalize_update_effects(
                connector_id=connector_id,
                existing=existing,
                updated=updated,
                payload=payload,
                old_secrets=(old_secret_to_delete, old_enc_to_delete),
            )
            refreshed = await self._require_connector(connector_id)
            return await self._to_view(refreshed)

    async def delete_connector(self, connector_id: str) -> None:
        """热停并删除连接器配置，同时清理其 `keyring:` 凭据句柄。"""
        self._assert_accepting()
        async with self._lock_for(connector_id):
            row = await self._require_connector(connector_id)
            await self._supervisor.stop_unlocked(connector_id, persist_state=False)
            encrypt_ref = extract_encrypt_key_ref(parse_config_json(row.config_json))
            await self._repo.delete(connector_id)
            if row.secret_ref is not None:
                await self._secrets.delete(row.secret_ref)
            if encrypt_ref is not None:
                await self._secrets.delete(encrypt_ref)
            self._locks.pop(connector_id, None)
            self._supervisor.broadcast_global(connector_id, "deleted")
            log.info("已热删除连接器", event_name="connector_deleted", connector_id=connector_id, kind=row.kind)

    async def start(self, connector_id: str) -> ConnectorView:
        """运行期热启动连接器适配器，同步更新 DB 连接态并广播 Global SSE。"""
        self._assert_accepting()
        async with self._lock_for(connector_id):
            row = await self._require_connector(connector_id)
            if not row.enabled:
                raise ConnectorInvalidConfigError(
                    f"Connector '{connector_id}' is disabled; enable it before starting.",
                    details={"connector_id": connector_id},
                )
            if not self._supervisor.is_running(connector_id):
                await self._supervisor.start_unlocked(row)
            refreshed = await self._require_connector(connector_id)
            return await self._to_view(refreshed)

    async def stop(self, connector_id: str) -> ConnectorView:
        """运行期热停止连接器适配器，回收任务与连接池并写回 `disconnected`。"""
        async with self._lock_for(connector_id):
            await self._require_connector(connector_id)
            await self._supervisor.stop_unlocked(connector_id)
            refreshed = await self._require_connector(connector_id)
            return await self._to_view(refreshed)

    async def reconnect(self, connector_id: str) -> ConnectorView:
        """原子执行热断开并重新拉起连接器适配器。"""
        self._assert_accepting()
        async with self._lock_for(connector_id):
            row = await self._require_connector(connector_id)
            if not row.enabled:
                raise ConnectorInvalidConfigError(
                    f"Connector '{connector_id}' is disabled; enable it before reconnecting.",
                    details={"connector_id": connector_id},
                )
            await self._supervisor.stop_unlocked(connector_id, persist_state=False)
            await self._supervisor.start_unlocked(row)
            refreshed = await self._require_connector(connector_id)
            return await self._to_view(refreshed)

    async def probe(self, connector_id: str) -> AdapterProbeResult:
        """对指定连接器执行非破坏性凭据与连通性自检。"""
        row = await self._require_connector(connector_id)
        return await self._supervisor.probe(row)

    async def health(self, connector_id: str) -> AdapterHealth:
        """查询连接器当前实时健康状态。"""
        row = await self._require_connector(connector_id)
        return await self._supervisor.health(row)

    async def list_whitelist(self, connector_id: str) -> list[WhitelistMemberView]:
        """列举指定连接器的全部白名单成员。"""
        await self._require_connector(connector_id)
        return await self._access.list_whitelist(connector_id)

    async def upsert_whitelist_member(
        self,
        connector_id: str,
        payload: WhitelistMemberInput,
    ) -> WhitelistMemberView:
        """新增或更新连接器白名单成员（受个人订阅制 CLI 合规门禁保护）。"""
        self._assert_accepting()
        row = await self._require_connector(connector_id)
        return await self._access.upsert_whitelist_member(row, payload)

    async def remove_whitelist_member(self, connector_id: str, peer_id: str) -> None:
        """移除连接器白名单成员；不存在时抛出 `ResourceNotFoundError`。"""
        self._assert_accepting()
        await self._require_connector(connector_id)
        await self._access.remove_whitelist_member(connector_id, peer_id)

    async def list_bot_acl(self, connector_id: str) -> list[BotAclEntryView]:
        """列举连接器已授权路由的 Bot 列表。"""
        await self._require_connector(connector_id)
        return await self._access.list_bot_acl(connector_id)

    async def grant_bot_acl(self, connector_id: str, bot_id: str) -> BotAclEntryView:
        """授权连接器路由到目标 Bot，执行个人订阅制 CLI `owner_only` 合规门禁校验。"""
        self._assert_accepting()
        row = await self._require_connector(connector_id)
        return await self._access.grant_bot_acl(row, bot_id)

    async def revoke_bot_acl(self, connector_id: str, bot_id: str) -> None:
        """撤销连接器对目标 Bot 的路由授权。"""
        self._assert_accepting()
        await self._require_connector(connector_id)
        await self._access.revoke_bot_acl(connector_id, bot_id)

    async def close(self) -> None:
        """幂等关闭全部运行中适配器并清理所有监督任务。"""
        await self._supervisor.close()

    async def _finalize_update_effects(
        self,
        *,
        connector_id: str,
        existing: ConnectorRow,
        updated: ConnectorRow,
        payload: UpdateConnectorInput,
        old_secrets: tuple[str | None, str | None],
    ) -> None:
        for old_ref in old_secrets:
            if old_ref is not None:
                await self._secrets.delete(old_ref)
        if "default_bot_id" in payload.model_fields_set and payload.default_bot_id is not None:
            await self._acl_repo.grant(connector_id, payload.default_bot_id)
        self._supervisor.broadcast_global(
            updated.id,
            "updated",
            revision=updated.revision,
            payload={"name": updated.name, "enabled": bool(updated.enabled)},
        )
        if not self._supervisor.is_running(connector_id):
            return
        if not updated.enabled:
            await self._supervisor.stop_unlocked(connector_id)
        elif requires_connector_reload(existing, updated):
            await self._supervisor.stop_unlocked(connector_id)
            await self._supervisor.start_unlocked(updated)

    async def _require_connector(self, connector_id: str) -> ConnectorRow:
        row = await self._repo.get(connector_id)
        if row is None:
            raise ResourceNotFoundError(entity="connector", entity_id=connector_id)
        return row

    async def _require_bot(self, bot_id: str) -> BotRow:
        return await self._access.require_bot(bot_id)

    async def _to_view(self, row: ConnectorRow) -> ConnectorView:
        return await build_connector_view(
            row,
            secrets=self._secrets,
            whitelist_repo=self._whitelist_repo,
            acl_repo=self._acl_repo,
        )


def list_registered_kinds(registry: AdapterRegistry) -> Sequence[str]:
    """返回当前适配器注册表中已注册的所有连接器类型。"""
    return registry.kinds()


__all__ = [
    "AdapterRegistry",
    "ConnectorManager",
    "CreateConnectorInput",
    "UpdateConnectorInput",
    "WhitelistMemberInput",
    "list_registered_kinds",
]
