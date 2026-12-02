# pyright: strict
"""可插拔 `ConnectorManager`：零适配器硬编码、运行期热启停/重连、Secret-Ref 边界、白名单与 Bot ACL 治理。"""

from __future__ import annotations

import asyncio
import contextlib
import json
from collections.abc import Sequence
from dataclasses import dataclass
from typing import cast

from loguru import logger
from pydantic import BaseModel, ConfigDict, Field, JsonValue, model_validator

from ello.core.errors import ResourceNotFoundError, ServerDrainingError
from ello.core.lifespan import SUBSYSTEM_ORDER_CONNECTORS, LifespanCoordinator
from ello.db.v2_database import V2Database
from ello.db.v2_models import BotRow, ConnectorRow, ConnectorWhitelistRow
from ello.db.v2_schema import (
    ID_PREFIX_CONNECTOR,
    ConnectorConnectionState,
    ConnectorTransportMode,
    generate_id,
)
from ello.realtime.global_bus import DeltaOp
from ello.realtime.hub import RealtimeHub
from ello.realtime.redaction import SecretRedactor
from ello.repositories.v2._base import UNSET
from ello.repositories.v2.bots import BotRepository
from ello.repositories.v2.connectors import (
    ConnectorBotAclRepository,
    ConnectorRepository,
    ConnectorWhitelistRepository,
)

from .compliance import (
    HarnessAuthModeResolver,
    enforce_bot_binding_compliance,
    enforce_whitelist_addition_compliance,
)
from .errors import ConnectorInvalidConfigError
from .protocol import (
    AdapterHealth,
    AdapterProbeResult,
    AdapterRegistry,
    BotAclEntryView,
    ConnectorAdapter,
    ConnectorConfig,
    ConnectorContext,
    ConnectorView,
    InboundMessage,
    InboundSink,
    PeerKind,
    WhitelistMemberView,
    utc_now_iso,
)
from .secrets import (
    PluggableSecretStore,
    SecretStore,
    assert_config_has_no_plaintext_secrets,
    validate_secret_ref,
)

_ENCRYPT_KEY_REF_FIELD = "encrypt_key_ref"


class _StrictInput(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")


class CreateConnectorInput(_StrictInput):
    """创建可插拔连接器的强类型入参（密钥字段只写不回显，严禁传入只读状态字段）。"""

    kind: str = Field(min_length=1, max_length=64)
    name: str = Field(min_length=1, max_length=120)
    mark: str = Field(default="", max_length=64)
    enabled: bool = True
    transport_mode: ConnectorTransportMode | None = None
    endpoint: str | None = Field(default=None, max_length=512)
    app_id: str | None = Field(default=None, max_length=256)
    secret_ref: str | None = Field(default=None, max_length=256)
    app_secret: str | None = Field(default=None, min_length=1, max_length=2048)
    encrypt_key_ref: str | None = Field(default=None, max_length=256)
    encrypt_key: str | None = Field(default=None, min_length=1, max_length=2048)
    config: dict[str, JsonValue] = Field(default_factory=dict)
    default_bot_id: str | None = Field(default=None, max_length=64)
    auto_start: bool = False

    @model_validator(mode="after")
    def _check_secret_exclusivity(self) -> CreateConnectorInput:
        if self.app_secret is not None and self.secret_ref is not None:
            raise ValueError("Provide either 'app_secret' or 'secret_ref', not both.")
        if self.encrypt_key is not None and self.encrypt_key_ref is not None:
            raise ValueError("Provide either 'encrypt_key' or 'encrypt_key_ref', not both.")
        if not self.name.strip():
            raise ValueError("name must not be blank.")
        return self


class UpdateConnectorInput(_StrictInput):
    """按乐观锁 `expected_revision` 更新连接器配置的严格 PATCH 入参。"""

    expected_revision: int = Field(ge=1)
    name: str | None = Field(default=None, min_length=1, max_length=120)
    mark: str | None = Field(default=None, max_length=64)
    enabled: bool | None = None
    transport_mode: ConnectorTransportMode | None = None
    endpoint: str | None = Field(default=None, max_length=512)
    app_id: str | None = Field(default=None, max_length=256)
    secret_ref: str | None = Field(default=None, max_length=256)
    app_secret: str | None = Field(default=None, min_length=1, max_length=2048)
    clear_secret: bool = False
    encrypt_key_ref: str | None = Field(default=None, max_length=256)
    encrypt_key: str | None = Field(default=None, min_length=1, max_length=2048)
    clear_encrypt_key: bool = False
    config: dict[str, JsonValue] | None = None
    default_bot_id: str | None = Field(default=None, max_length=64)

    @model_validator(mode="after")
    def _check_secret_exclusivity(self) -> UpdateConnectorInput:
        secret_ops = sum(
            bool(flag) for flag in (self.app_secret is not None, self.secret_ref is not None, self.clear_secret)
        )
        if secret_ops > 1:
            raise ValueError("Specify at most one of 'app_secret', 'secret_ref', or 'clear_secret'.")
        enc_ops = sum(
            bool(flag)
            for flag in (self.encrypt_key is not None, self.encrypt_key_ref is not None, self.clear_encrypt_key)
        )
        if enc_ops > 1:
            raise ValueError("Specify at most one of 'encrypt_key', 'encrypt_key_ref', or 'clear_encrypt_key'.")
        if self.name is not None and not self.name.strip():
            raise ValueError("name must not be blank.")
        return self


class WhitelistMemberInput(_StrictInput):
    """新增或更新连接器白名单成员的严格入参。"""

    peer_id: str = Field(min_length=1, max_length=256)
    peer_kind: PeerKind = "dm"
    display_name: str = Field(default="", max_length=120)
    note: str = Field(default="", max_length=500)


@dataclass(slots=True)
class _SupervisedConnector:
    connector_id: str
    adapter: ConnectorAdapter
    task: asyncio.Task[None] | None = None


def _parse_config_json(raw: str) -> dict[str, JsonValue]:
    try:
        parsed: object = json.loads(raw)
    except ValueError:
        return {}
    if isinstance(parsed, dict):
        return cast(dict[str, JsonValue], parsed)
    return {}


def _public_config(config: dict[str, JsonValue]) -> dict[str, JsonValue]:
    return {k: v for k, v in config.items() if k != _ENCRYPT_KEY_REF_FIELD}


def _extract_encrypt_key_ref(config: dict[str, JsonValue]) -> str | None:
    raw = config.get(_ENCRYPT_KEY_REF_FIELD)
    return raw if isinstance(raw, str) and raw else None


class ConnectorManager:
    """可插拔连接器统一管理器：负责热启停/重连、状态持久化、SSE 广播、合规校验与有序停机。"""

    def __init__(
        self,
        db: V2Database,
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
        self._inbound_sink = inbound_sink
        self._realtime = realtime
        self._lifespan = lifespan
        self._redactor = redactor or (realtime.redactor if realtime is not None else SecretRedactor())
        self._auth_resolver = auth_resolver

        self._repo = ConnectorRepository(db)
        self._whitelist_repo = ConnectorWhitelistRepository(db)
        self._acl_repo = ConnectorBotAclRepository(db)
        self._bot_repo = BotRepository(db)

        self._running: dict[str, _SupervisedConnector] = {}
        self._locks: dict[str, asyncio.Lock] = {}
        self._draining = False
        self._closed = False

        if self._lifespan is not None:
            self._lifespan.register_ingress_stopper("connectors.ingress", self._begin_draining)
            self._lifespan.register_subsystem("connectors", self.close, order=SUBSYSTEM_ORDER_CONNECTORS)

    @property
    def db(self) -> V2Database:
        """底层 v2 数据库实例。"""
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
        return len(self._running)

    def get_adapter(self, connector_id: str) -> ConnectorAdapter | None:
        """返回运行中的适配器实例（实现 `OutboxAdapterLookup` 协议）。"""
        entry = self._running.get(connector_id)
        return entry.adapter if entry is not None else None

    def set_inbound_sink(self, sink: InboundSink) -> None:
        """绑定入站消息路由接收端（支持打破初始化期循环构造顺序）。"""
        self._inbound_sink = sink

    def _begin_draining(self) -> None:
        self._draining = True

    def _assert_accepting(self) -> None:
        if self._draining or (self._lifespan is not None and self._lifespan.is_draining):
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

        secret_ref = await self._store_initial_secret(
            connector_id, "app_secret", payload.app_secret, payload.secret_ref
        )
        encrypt_ref = await self._store_initial_secret(
            connector_id, "encrypt_key", payload.encrypt_key, payload.encrypt_key_ref
        )
        if encrypt_ref is not None:
            config_data[_ENCRYPT_KEY_REF_FIELD] = encrypt_ref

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
        self._broadcast_global(row.id, "created", revision=row.revision, payload={"kind": row.kind, "name": row.name})
        logger.info(
            "已创建连接器 connector_id={} kind={} has_secret={} secret_source={}",
            row.id,
            row.kind,
            view.has_secret,
            view.secret_source,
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
            old_config = _parse_config_json(existing.config_json)
            new_config = self._merge_updated_config(old_config, payload.config)
            fields_set = payload.model_fields_set
            await self._validate_updated_bound_bots(connector_id, existing, payload, new_config)

            secret_ref, old_secret_to_delete = await self._resolve_updated_secret(
                connector_id=connector_id,
                slot="app_secret",
                current_ref=existing.secret_ref,
                plaintext=payload.app_secret,
                explicit_ref=payload.secret_ref,
                clear=payload.clear_secret,
            )
            enc_ref, old_enc_to_delete = await self._resolve_updated_secret(
                connector_id=connector_id,
                slot="encrypt_key",
                current_ref=_extract_encrypt_key_ref(old_config),
                plaintext=payload.encrypt_key,
                explicit_ref=payload.encrypt_key_ref,
                clear=payload.clear_encrypt_key,
            )
            if enc_ref is None:
                new_config.pop(_ENCRYPT_KEY_REF_FIELD, None)
            else:
                new_config[_ENCRYPT_KEY_REF_FIELD] = enc_ref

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

    @staticmethod
    def _merge_updated_config(
        old_config: dict[str, JsonValue],
        incoming: dict[str, JsonValue] | None,
    ) -> dict[str, JsonValue]:
        if incoming is None:
            return dict(old_config)
        assert_config_has_no_plaintext_secrets(incoming)
        merged = dict(incoming)
        existing_enc_ref = _extract_encrypt_key_ref(old_config)
        if existing_enc_ref is not None:
            merged[_ENCRYPT_KEY_REF_FIELD] = existing_enc_ref
        return merged

    async def _validate_updated_bound_bots(
        self,
        connector_id: str,
        existing: ConnectorRow,
        payload: UpdateConnectorInput,
        new_config: dict[str, JsonValue],
    ) -> None:
        target_default_bot = (
            payload.default_bot_id if "default_bot_id" in payload.model_fields_set else existing.default_bot_id
        )
        bot_ids: set[str] = set()
        if target_default_bot is not None:
            await self._require_bot(target_default_bot)
            bot_ids.add(target_default_bot)
        acl_rows = await self._acl_repo.list_for_connector(connector_id)
        bot_ids.update(entry.bot_id for entry in acl_rows)
        if not bot_ids:
            return
        whitelist = await self._whitelist_repo.list_for_connector(connector_id)
        for bid in sorted(bot_ids):
            bot = await self._bot_repo.get(bid)
            if bot is not None:
                await enforce_bot_binding_compliance(
                    bot,
                    connector_config=new_config,
                    whitelist=whitelist,
                    auth_resolver=self._auth_resolver,
                )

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
        self._broadcast_global(
            updated.id,
            "updated",
            revision=updated.revision,
            payload={"name": updated.name, "enabled": bool(updated.enabled)},
        )
        if connector_id not in self._running:
            return
        if not updated.enabled:
            await self._stop_unlocked(connector_id)
        elif self._requires_reload(existing, updated):
            await self._stop_unlocked(connector_id)
            await self._start_unlocked(updated)

    async def delete_connector(self, connector_id: str) -> None:
        """热停并删除连接器配置，同时清理其 `keyring:` 凭据句柄。"""
        self._assert_accepting()
        async with self._lock_for(connector_id):
            row = await self._require_connector(connector_id)
            await self._stop_unlocked(connector_id, persist_state=False)
            config_data = _parse_config_json(row.config_json)
            encrypt_ref = _extract_encrypt_key_ref(config_data)
            await self._repo.delete(connector_id)
            if row.secret_ref is not None:
                await self._secrets.delete(row.secret_ref)
            if encrypt_ref is not None:
                await self._secrets.delete(encrypt_ref)
            self._locks.pop(connector_id, None)
            self._broadcast_global(connector_id, "deleted")
            logger.info("已热删除连接器 connector_id={} kind={}", connector_id, row.kind)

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
            if connector_id not in self._running:
                await self._start_unlocked(row)
            refreshed = await self._require_connector(connector_id)
            return await self._to_view(refreshed)

    async def stop(self, connector_id: str) -> ConnectorView:
        """运行期热停止连接器适配器，回收任务与连接池并写回 `disconnected`。"""
        async with self._lock_for(connector_id):
            await self._require_connector(connector_id)
            await self._stop_unlocked(connector_id)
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
            await self._stop_unlocked(connector_id, persist_state=False)
            await self._start_unlocked(row)
            refreshed = await self._require_connector(connector_id)
            return await self._to_view(refreshed)

    async def probe(self, connector_id: str) -> AdapterProbeResult:
        """对指定连接器执行非破坏性凭据与连通性自检（临时适配器确保关闭无泄漏）。"""
        row = await self._require_connector(connector_id)
        running = self._running.get(connector_id)
        if running is not None:
            return await running.adapter.probe()
        adapter = self._adapters.create(self._to_adapter_config(row), self._secrets)
        try:
            return await adapter.probe()
        finally:
            await adapter.disconnect()

    async def health(self, connector_id: str) -> AdapterHealth:
        """查询连接器当前实时健康状态。"""
        row = await self._require_connector(connector_id)
        running = self._running.get(connector_id)
        if running is not None:
            return await running.adapter.health()
        return AdapterHealth(
            state=cast(ConnectorConnectionState, row.connection_state),
            ready=False,
            detail="stopped",
            last_error=row.last_error,
            checked_at=utc_now_iso(),
        )

    async def list_whitelist(self, connector_id: str) -> list[WhitelistMemberView]:
        """列举指定连接器的全部白名单成员。"""
        await self._require_connector(connector_id)
        rows = await self._whitelist_repo.list_for_connector(connector_id)
        return [self._whitelist_row_to_view(row) for row in rows]

    async def upsert_whitelist_member(
        self,
        connector_id: str,
        payload: WhitelistMemberInput,
    ) -> WhitelistMemberView:
        """新增或更新连接器白名单成员（受个人订阅制 CLI 合规门禁保护）。"""
        self._assert_accepting()
        row = await self._require_connector(connector_id)
        existing = await self._whitelist_repo.list_for_connector(connector_id)
        bound_bots = await self._load_bound_bots(row)
        await enforce_whitelist_addition_compliance(
            peer_id=payload.peer_id.strip(),
            peer_kind=payload.peer_kind,
            existing_whitelist=existing,
            connector_config=_parse_config_json(row.config_json),
            bound_bots=bound_bots,
            auth_resolver=self._auth_resolver,
        )
        saved = await self._whitelist_repo.upsert(
            connector_id,
            payload.peer_id.strip(),
            peer_kind=payload.peer_kind,
            display_name=payload.display_name.strip(),
            note=payload.note.strip(),
        )
        self._broadcast_global(connector_id, "updated", payload={"whitelist_peer": saved.peer_id})
        return self._whitelist_row_to_view(saved)

    async def remove_whitelist_member(self, connector_id: str, peer_id: str) -> None:
        """移除连接器白名单成员；不存在时抛出 `ResourceNotFoundError`。"""
        self._assert_accepting()
        await self._require_connector(connector_id)
        removed = await self._whitelist_repo.remove(connector_id, peer_id)
        if not removed:
            raise ResourceNotFoundError(entity="connector_whitelist", entity_id=f"{connector_id}:{peer_id}")
        self._broadcast_global(connector_id, "updated", payload={"whitelist_removed": peer_id})

    async def list_bot_acl(self, connector_id: str) -> list[BotAclEntryView]:
        """列举连接器已授权路由的 Bot 列表。"""
        await self._require_connector(connector_id)
        rows = await self._acl_repo.list_for_connector(connector_id)
        return [BotAclEntryView(connector_id=r.connector_id, bot_id=r.bot_id) for r in rows]

    async def grant_bot_acl(self, connector_id: str, bot_id: str) -> BotAclEntryView:
        """授权连接器路由到目标 Bot，执行个人订阅制 CLI `owner_only` 合规门禁校验。"""
        self._assert_accepting()
        row = await self._require_connector(connector_id)
        bot = await self._require_bot(bot_id)
        whitelist = await self._whitelist_repo.list_for_connector(connector_id)
        await enforce_bot_binding_compliance(
            bot,
            connector_config=_parse_config_json(row.config_json),
            whitelist=whitelist,
            auth_resolver=self._auth_resolver,
        )
        saved = await self._acl_repo.grant(connector_id, bot_id)
        self._broadcast_global(connector_id, "updated", scope={"bot_id": bot_id}, payload={"granted_bot_id": bot_id})
        return BotAclEntryView(connector_id=saved.connector_id, bot_id=saved.bot_id)

    async def revoke_bot_acl(self, connector_id: str, bot_id: str) -> None:
        """撤销连接器对目标 Bot 的路由授权。"""
        self._assert_accepting()
        await self._require_connector(connector_id)
        removed = await self._acl_repo.revoke(connector_id, bot_id)
        if not removed:
            raise ResourceNotFoundError(entity="connector_bot_acl", entity_id=f"{connector_id}:{bot_id}")
        self._broadcast_global(connector_id, "updated", scope={"bot_id": bot_id}, payload={"revoked_bot_id": bot_id})

    async def close(self) -> None:
        """幂等关闭全部运行中适配器并清理所有监督任务，保证 0 泄漏任务与连接池。"""
        if self._closed:
            return
        self._closed = True
        self._draining = True
        connector_ids = list(self._running.keys())
        for cid in connector_ids:
            try:
                await self._stop_unlocked(cid, persist_state=False)
            except Exception as exc:  # noqa: BLE001  # 停机阶段隔离单个连接器关闭异常，确保其余连接器全部回收
                logger.exception("关闭连接器异常 connector_id={} err={}", cid, exc)
        self._running.clear()
        logger.info("ConnectorManager 已完成全部连接器关闭与资源回收 count={}", len(connector_ids))

    async def _start_unlocked(self, row: ConnectorRow) -> None:
        adapter = self._adapters.create(self._to_adapter_config(row), self._secrets)
        await self._set_state(row.id, "connecting", None)

        async def _on_inbound(msg: InboundMessage) -> None:
            if self._draining:
                return
            if self._inbound_sink is not None:
                await self._inbound_sink.handle_inbound(msg)

        async def _on_state_change(state: ConnectorConnectionState, last_error: str | None) -> None:
            safe_err = self._redactor.redact_text(last_error) if last_error else None
            await self._set_state(row.id, state, safe_err)

        async def _is_peer_allowed(peer_id: str) -> bool:
            return await self._whitelist_repo.is_allowed(row.id, peer_id)

        ctx = ConnectorContext(
            connector_id=row.id,
            config=self._to_adapter_config(row),
            secrets=self._secrets,
            redactor=self._redactor,
            on_inbound=_on_inbound,
            on_state_change=_on_state_change,
            is_peer_allowed=_is_peer_allowed,
        )

        entry = _SupervisedConnector(connector_id=row.id, adapter=adapter)
        self._running[row.id] = entry
        try:
            await adapter.connect(ctx)
        except Exception as exc:  # noqa: BLE001  # 适配器启动异常写回 error 态并安全回收资源
            self._running.pop(row.id, None)
            safe_err = self._redactor.redact_text(f"{type(exc).__name__}: {exc}")
            with contextlib.suppress(Exception):
                await adapter.disconnect()
            await self._set_state(row.id, "error", safe_err)
            logger.error("连接器启动失败 connector_id={} kind={} err={}", row.id, row.kind, safe_err)
            return

        health = await adapter.health()
        final_state: ConnectorConnectionState = health.state
        safe_err = self._redactor.redact_text(health.last_error) if health.last_error else None
        await self._set_state(row.id, final_state, safe_err)
        logger.info("连接器已热启动 connector_id={} kind={} state={}", row.id, row.kind, final_state)

    async def _stop_unlocked(self, connector_id: str, *, persist_state: bool = True) -> None:
        entry = self._running.pop(connector_id, None)
        if entry is not None:
            if entry.task is not None and not entry.task.done():
                entry.task.cancel()
                with contextlib.suppress(asyncio.CancelledError):
                    await entry.task
            await entry.adapter.disconnect()
        if persist_state:
            await self._set_state(connector_id, "disconnected", None)
        logger.info("连接器已停止 connector_id={}", connector_id)

    async def _set_state(
        self,
        connector_id: str,
        state: ConnectorConnectionState,
        last_error: str | None,
    ) -> None:
        try:
            updated = await self._repo.update_connection_state(
                connector_id,
                connection_state=state,
                last_error=last_error,
            )
        except ResourceNotFoundError:
            return
        self._broadcast_global(
            connector_id,
            "updated",
            revision=updated.revision,
            payload={"connection_state": state, "last_error": last_error},
        )

    def _broadcast_global(
        self,
        connector_id: str,
        op: DeltaOp,
        *,
        revision: int | None = None,
        payload: dict[str, JsonValue] | None = None,
        scope: dict[str, str] | None = None,
    ) -> None:
        if self._realtime is None:
            return
        self._realtime.publish_global(
            "connector",
            connector_id,
            op,
            revision=revision,
            payload=payload,
            scope=scope,
        )

    async def _store_initial_secret(
        self,
        connector_id: str,
        slot: str,
        plaintext: str | None,
        explicit_ref: str | None,
    ) -> str | None:
        if plaintext is not None:
            return await self._secrets.put(f"{connector_id}:{slot}", plaintext)
        if explicit_ref is not None:
            return validate_secret_ref(explicit_ref)
        return None

    async def _resolve_updated_secret(
        self,
        *,
        connector_id: str,
        slot: str,
        current_ref: str | None,
        plaintext: str | None,
        explicit_ref: str | None,
        clear: bool,
    ) -> tuple[str | None, str | None]:
        if clear:
            old_to_delete = current_ref if self._secrets.source_of(current_ref) == "keyring" else None
            return None, old_to_delete
        if plaintext is not None:
            new_ref = await self._secrets.put(f"{connector_id}:{slot}", plaintext)
            old_to_delete = (
                current_ref if current_ref != new_ref and self._secrets.source_of(current_ref) == "keyring" else None
            )
            return new_ref, old_to_delete
        if explicit_ref is not None:
            validated = validate_secret_ref(explicit_ref)
            old_to_delete = (
                current_ref if current_ref != validated and self._secrets.source_of(current_ref) == "keyring" else None
            )
            return validated, old_to_delete
        return current_ref, None

    @staticmethod
    def _requires_reload(before: ConnectorRow, after: ConnectorRow) -> bool:
        return (
            before.app_id != after.app_id
            or before.secret_ref != after.secret_ref
            or before.endpoint != after.endpoint
            or before.transport_mode != after.transport_mode
            or before.config_json != after.config_json
        )

    async def _require_connector(self, connector_id: str) -> ConnectorRow:
        row = await self._repo.get(connector_id)
        if row is None:
            raise ResourceNotFoundError(entity="connector", entity_id=connector_id)
        return row

    async def _require_bot(self, bot_id: str) -> BotRow:
        bot = await self._bot_repo.get(bot_id)
        if bot is None:
            raise ResourceNotFoundError(entity="bot", entity_id=bot_id)
        return bot

    async def _load_bound_bots(self, row: ConnectorRow) -> list[BotRow]:
        bot_ids: set[str] = set()
        if row.default_bot_id is not None:
            bot_ids.add(row.default_bot_id)
        acl_rows = await self._acl_repo.list_for_connector(row.id)
        bot_ids.update(entry.bot_id for entry in acl_rows)
        bots: list[BotRow] = []
        for bid in sorted(bot_ids):
            bot = await self._bot_repo.get(bid)
            if bot is not None:
                bots.append(bot)
        return bots

    def _to_adapter_config(self, row: ConnectorRow) -> ConnectorConfig:
        return ConnectorConfig(
            connector_id=row.id,
            kind=row.kind,
            name=row.name,
            enabled=bool(row.enabled),
            transport_mode=cast(ConnectorTransportMode | None, row.transport_mode),
            endpoint=row.endpoint,
            app_id=row.app_id,
            secret_ref=row.secret_ref,
            config=_parse_config_json(row.config_json),
            default_bot_id=row.default_bot_id,
        )

    async def _to_view(self, row: ConnectorRow) -> ConnectorView:
        raw_config = _parse_config_json(row.config_json)
        encrypt_ref = _extract_encrypt_key_ref(raw_config)
        whitelist = await self._whitelist_repo.list_for_connector(row.id)
        acl = await self._acl_repo.list_for_connector(row.id)
        return ConnectorView(
            id=row.id,
            kind=row.kind,
            name=row.name,
            mark=row.mark,
            enabled=bool(row.enabled),
            transport_mode=cast(ConnectorTransportMode | None, row.transport_mode),
            endpoint=row.endpoint,
            app_id=row.app_id,
            has_secret=self._secrets.has_secret(row.secret_ref),
            secret_source=self._secrets.source_of(row.secret_ref),
            has_encrypt_key=self._secrets.has_secret(encrypt_ref),
            encrypt_key_source=self._secrets.source_of(encrypt_ref),
            config=_public_config(raw_config),
            default_bot_id=row.default_bot_id,
            connection_state=cast(ConnectorConnectionState, row.connection_state),
            last_error=row.last_error,
            last_connected_at=row.last_connected_at,
            whitelist_count=len(whitelist),
            allowed_bot_ids=tuple(sorted(entry.bot_id for entry in acl)),
            revision=row.revision,
            created_at=row.created_at,
            updated_at=row.updated_at,
        )

    @staticmethod
    def _whitelist_row_to_view(row: ConnectorWhitelistRow) -> WhitelistMemberView:
        peer_kind: PeerKind = "group" if row.peer_kind == "group" else "dm"
        return WhitelistMemberView(
            connector_id=row.connector_id,
            peer_id=row.peer_id,
            peer_kind=peer_kind,
            display_name=row.display_name,
            note=row.note,
            created_at=row.created_at,
        )


def list_registered_kinds(registry: AdapterRegistry) -> Sequence[str]:
    """返回当前适配器注册表中已注册的所有连接器类型。"""
    return registry.kinds()


__all__ = [
    "ConnectorManager",
    "CreateConnectorInput",
    "UpdateConnectorInput",
    "WhitelistMemberInput",
    "list_registered_kinds",
]
