# pyright: strict
"""`ChannelRouter` 多 Bot `@handle` 路由、IM 指令、Inbox 审批与个人订阅制 CLI 合规门禁测试。"""

from __future__ import annotations

from collections.abc import Mapping
from datetime import UTC, datetime, timedelta
from pathlib import Path

import pytest
from pydantic import JsonValue

from ello.connectors.v2 import (
    AdapterHealth,
    AdapterProbeResult,
    AdapterRegistry,
    ChannelRouter,
    ConnectorComplianceError,
    ConnectorConfig,
    ConnectorContext,
    ConnectorManager,
    ConnectorPermissionEscalationError,
    CreateConnectorInput,
    DeliveryReceipt,
    InboundAttachment,
    InboundMessage,
    OutboundPayload,
    OutboxV2,
    SecretStore,
    StaticHarnessAuthResolver,
    UpdateConnectorInput,
    WhitelistMemberInput,
    utc_now_iso,
)
from ello.db.v2_database import V2Database
from ello.db.v2_schema import SessionPermissionMode
from ello.repositories.v2.bots import BotRepository
from ello.repositories.v2.connectors import ConnectorRouteRepository
from ello.repositories.v2.sessions import SessionV2Repository
from ello.services.inbox_v2 import CmdInboxPayload, InboxService


class _FakeClock:
    def __init__(self) -> None:
        self.current = datetime(2026, 12, 2, 2, 0, 0, tzinfo=UTC)

    def __call__(self) -> datetime:
        self.current += timedelta(milliseconds=10)
        return self.current


class _StubAdapter:
    kind = "stub_im"
    chunk_limit = 4000
    dedupe_window: timedelta | None = None

    def __init__(self, config: ConnectorConfig, secrets: SecretStore) -> None:
        self.config = config
        self.secrets = secrets
        self.sent: list[tuple[str, OutboundPayload]] = []

    async def connect(self, ctx: ConnectorContext) -> None:
        return None

    async def disconnect(self) -> None:
        return None

    async def health(self) -> AdapterHealth:
        return AdapterHealth(state="connected", ready=True, checked_at=utc_now_iso())

    async def send(self, peer_id: str, payload: OutboundPayload) -> DeliveryReceipt:
        self.sent.append((peer_id, payload))
        return DeliveryReceipt(external_message_id=f"msg_{len(self.sent)}")

    async def probe(self) -> AdapterProbeResult:
        return AdapterProbeResult(ok=True, kind=self.kind, latency_ms=1)


class _StubFactory:
    kind = "stub_im"

    def create(self, config: ConnectorConfig, secrets: SecretStore) -> _StubAdapter:
        return _StubAdapter(config, secrets)


class _RecordingGateway:
    def __init__(self, db: V2Database) -> None:
        self._sessions = SessionV2Repository(db)
        self.dispatched: list[dict[str, object]] = []

    async def create_session(
        self,
        *,
        bot_id: str,
        harness_id: str,
        title: str,
        permission_mode_override: SessionPermissionMode | None = None,
    ) -> str:
        assert permission_mode_override != "full_access"
        row = await self._sessions.create(
            bot_id=bot_id,
            harness_id=harness_id,
            session_kind="project",
            title=title,
            permission_mode_override=permission_mode_override,
        )
        return row.id

    async def send_message(
        self,
        *,
        session_id: str,
        bot_id: str,
        text: str,
        attachments: tuple[InboundAttachment, ...],
        metadata: Mapping[str, JsonValue],
    ) -> str:
        assert "permission_mode_override" not in metadata
        run_id = f"run_{len(self.dispatched) + 1}"
        self.dispatched.append(
            {
                "run_id": run_id,
                "session_id": session_id,
                "bot_id": bot_id,
                "text": text,
                "metadata": dict(metadata),
            }
        )
        return run_id


@pytest.mark.parametrize("cli_harness", ["agy", "claude", "codex"])
async def test_personal_subscription_cli_force_locks_owner_only_and_rejects_multi_user_or_group(
    tmp_path: Path,
    cli_harness: str,
) -> None:
    """个人订阅制 CLI 引擎（agy/claude/codex）强制锁定 `who_can_ask='owner_only'`，拒绝多人与群聊共享。"""
    db = V2Database(tmp_path, _FakeClock())
    registry = AdapterRegistry()
    registry.register(_StubFactory())

    try:
        await db.init()
        bots = BotRepository(db)
        manager = ConnectorManager(db, registry)
        router = ChannelRouter(db, session_gateway=_RecordingGateway(db))

        # 1) who_can_ask="whitelist" 或 "any_connector_peer" 的个人订阅 CLI Bot 绑定连接器 -> 硬拒绝
        shared_cli_bot = await bots.create(
            handle=f"{cli_harness}-shared",
            display_name="Shared CLI Bot",
            default_harness_id=cli_harness,
            who_can_ask="whitelist",
        )
        with pytest.raises(ConnectorComplianceError) as exc_info:
            await manager.create_connector(
                CreateConnectorInput(
                    kind="stub_im",
                    name="Team Channel",
                    default_bot_id=shared_cli_bot.id,
                )
            )
        assert exc_info.value.http_status == 403
        assert exc_info.value.code.value == "TOS_VIOLATION"
        assert "owner_only" in exc_info.value.message
        assert "native" in exc_info.value.message

        # 2) who_can_ask="owner_only" 的个人订阅 CLI Bot 允许单人单聊绑定
        owner_cli_bot = await bots.create(
            handle=f"{cli_harness}-owner",
            display_name="Owner CLI Bot",
            default_harness_id=cli_harness,
            who_can_ask="owner_only",
        )
        conn = await manager.create_connector(
            CreateConnectorInput(
                kind="stub_im",
                name="Personal Channel",
                default_bot_id=owner_cli_bot.id,
                config={"owner_peer_id": "peer_owner"},
            )
        )
        await manager.upsert_whitelist_member(
            conn.id,
            WhitelistMemberInput(peer_id="peer_owner", peer_kind="dm", display_name="Owner"),
        )

        # 3) 拒绝新增第二个用户或群聊白名单成员
        with pytest.raises(ConnectorComplianceError):
            await manager.upsert_whitelist_member(
                conn.id,
                WhitelistMemberInput(peer_id="peer_colleague", peer_kind="dm", display_name="Colleague"),
            )
        with pytest.raises(ConnectorComplianceError):
            await manager.upsert_whitelist_member(
                conn.id,
                WhitelistMemberInput(peer_id="group_team", peer_kind="group", display_name="Team Group"),
            )

        # 4) 运行期路由：本人 DM 放行，群消息直接触发合规硬阻断
        ok_res = await router.handle_inbound(
            InboundMessage(
                connector_id=conn.id,
                peer_id="peer_owner",
                peer_kind="dm",
                message_id="m_ok",
                text="check build status",
            )
        )
        assert ok_res.action == "dispatched"
        assert ok_res.bot_id == owner_cli_bot.id

        with pytest.raises(ConnectorComplianceError):
            await router.handle_inbound(
                InboundMessage(
                    connector_id=conn.id,
                    peer_id="peer_owner",
                    peer_kind="group",
                    message_id="m_grp",
                    text="broadcast to group",
                )
            )
    finally:
        await db.close()


async def test_native_and_verified_api_key_bots_allow_multi_user_whitelist(tmp_path: Path) -> None:
    """`native` 引擎及显式验证为 `api_key` 模式的引擎允许向多联系人白名单开放。"""
    db = V2Database(tmp_path, _FakeClock())
    registry = AdapterRegistry()
    registry.register(_StubFactory())
    auth_resolver = StaticHarnessAuthResolver({"agy": "api_key"})

    try:
        await db.init()
        bots = BotRepository(db)
        manager = ConnectorManager(db, registry, auth_resolver=auth_resolver)

        native_bot = await bots.create(
            handle="team-native",
            display_name="Team Native",
            default_harness_id="native",
            who_can_ask="whitelist",
        )
        agy_api_bot = await bots.create(
            handle="team-agy-api",
            display_name="Team AGY API",
            default_harness_id="agy",
            who_can_ask="whitelist",
        )
        conn = await manager.create_connector(
            CreateConnectorInput(kind="stub_im", name="Shared IM", default_bot_id=native_bot.id)
        )
        await manager.grant_bot_acl(conn.id, agy_api_bot.id)
        await manager.upsert_whitelist_member(conn.id, WhitelistMemberInput(peer_id="u_alice", peer_kind="dm"))
        await manager.upsert_whitelist_member(conn.id, WhitelistMemberInput(peer_id="u_bob", peer_kind="dm"))
        assert len(await manager.list_whitelist(conn.id)) == 2
    finally:
        await db.close()


async def test_multi_bot_mention_routing_commands_inbox_approval_and_permission_guard(tmp_path: Path) -> None:
    """验证 `@handle` 多 Bot 路由、`/new`、`/bot @handle`、Inbox 审批回复与禁止 `full_access` 提权。"""
    db = V2Database(tmp_path, _FakeClock())
    registry = AdapterRegistry()
    registry.register(_StubFactory())

    try:
        await db.init()
        bots = BotRepository(db)
        inbox = InboxService(db)
        manager = ConnectorManager(db, registry)
        outbox = OutboxV2(db, manager, inbox=inbox)
        gateway = _RecordingGateway(db)
        router = ChannelRouter(db, session_gateway=gateway, outbox=outbox, inbox=inbox)

        bot_alpha = await bots.create(
            handle="alpha",
            display_name="Alpha",
            default_harness_id="native",
            who_can_ask="whitelist",
        )
        bot_beta = await bots.create(
            handle="beta",
            display_name="Beta",
            default_harness_id="native",
            who_can_ask="whitelist",
        )
        bot_blocked = await bots.create(
            handle="gamma",
            display_name="Gamma",
            default_harness_id="native",
            who_can_ask="whitelist",
        )

        conn = await manager.create_connector(
            CreateConnectorInput(kind="stub_im", name="Multi-Bot IM", default_bot_id=bot_alpha.id)
        )
        await manager.start(conn.id)
        await manager.grant_bot_acl(conn.id, bot_beta.id)
        await manager.upsert_whitelist_member(conn.id, WhitelistMemberInput(peer_id="peer_1", peer_kind="dm"))

        # 非白名单静默丢弃
        dropped = await router.handle_inbound(
            InboundMessage(connector_id=conn.id, peer_id="stranger", message_id="m0", text="hello")
        )
        assert dropped.action == "dropped_not_whitelisted"

        # 尝试在入站消息中提权至 full_access -> L3 硬阻断
        with pytest.raises(ConnectorPermissionEscalationError) as perm_exc:
            await router.handle_inbound(
                InboundMessage(
                    connector_id=conn.id,
                    peer_id="peer_1",
                    message_id="m_esc",
                    text="run shell",
                    metadata={"permission_mode_override": "full_access"},
                )
            )
        assert perm_exc.value.http_status == 403
        assert perm_exc.value.code.value == "HARD_BLOCKED_L3"

        # 默认 Bot 路由（无 @handle）
        res_default = await router.handle_inbound(
            InboundMessage(connector_id=conn.id, peer_id="peer_1", message_id="m1", text="summarize PR")
        )
        assert res_default.action == "dispatched"
        assert res_default.bot_id == bot_alpha.id
        assert gateway.dispatched[-1]["text"] == "summarize PR"

        # 显式 @beta 路由（剥离前缀并建立独立会话路由）
        res_beta = await router.handle_inbound(
            InboundMessage(connector_id=conn.id, peer_id="peer_1", message_id="m2", text="@beta check tests")
        )
        assert res_beta.action == "dispatched"
        assert res_beta.bot_id == bot_beta.id
        assert res_beta.session_id != res_default.session_id
        assert gateway.dispatched[-1]["text"] == "check tests"

        # 未授权 ACL 的 @gamma 被拒绝
        res_denied = await router.handle_inbound(
            InboundMessage(connector_id=conn.id, peer_id="peer_1", message_id="m3", text="@gamma do something")
        )
        assert res_denied.action == "rejected_bot_acl"
        assert res_denied.bot_id == bot_blocked.id

        # /bot @beta 切换该联系人的默认 Bot
        res_switch = await router.handle_inbound(
            InboundMessage(connector_id=conn.id, peer_id="peer_1", message_id="m4", text="/bot @beta")
        )
        assert res_switch.action == "bot_switched"
        assert res_switch.bot_id == bot_beta.id

        res_after_switch = await router.handle_inbound(
            InboundMessage(connector_id=conn.id, peer_id="peer_1", message_id="m5", text="follow up")
        )
        assert res_after_switch.action == "dispatched"
        assert res_after_switch.bot_id == bot_beta.id
        assert res_after_switch.session_id == res_beta.session_id

        # /new 开启新会话并刷新 connector_routes
        res_new = await router.handle_inbound(
            InboundMessage(connector_id=conn.id, peer_id="peer_1", message_id="m6", text="/new")
        )
        assert res_new.action == "session_reset"
        assert res_new.bot_id == bot_beta.id
        assert res_new.session_id is not None
        assert res_new.session_id != res_beta.session_id
        route_repo = ConnectorRouteRepository(db)
        active_route = await route_repo.get(conn.id, "peer_1", bot_beta.id)
        assert active_route is not None
        assert active_route.active_session_id == res_new.session_id

        # Inbox 审批卡片回复（通过 IM 回复「同意」自动决议当前活跃会话的待审 cmd 项）
        pending_item = await inbox.create_item(
            kind="cmd",
            bot_id=bot_beta.id,
            session_id=res_new.session_id,
            title="Approve pytest run",
            payload=CmdInboxPayload(tool="bash", command_or_args="pytest -q", risk_level="L2"),
        )
        res_approve = await router.handle_inbound(
            InboundMessage(connector_id=conn.id, peer_id="peer_1", message_id="m7", text="同意")
        )
        assert res_approve.action == "inbox_resolved"
        assert res_approve.inbox_item_id == pending_item.id
        resolved_item = await inbox.get_item(pending_item.id)
        assert resolved_item is not None
        assert resolved_item.state == "resolved"
        assert resolved_item.decided_via == f"connector:{conn.id}"

        await manager.close()
    finally:
        await db.close()


async def test_patch_owner_peer_id_validates_acl_bound_personal_cli_bots(tmp_path: Path) -> None:
    """回归测试：`PATCH` 修改 `config.owner_peer_id` 时必须校验全部 ACL 绑定的个人订阅 CLI Bot。"""
    db = V2Database(tmp_path, _FakeClock())
    registry = AdapterRegistry()
    registry.register(_StubFactory())

    try:
        await db.init()
        bots = BotRepository(db)
        manager = ConnectorManager(db, registry)

        native_bot = await bots.create(
            handle="patch-native",
            display_name="Patch Native",
            default_harness_id="native",
            who_can_ask="whitelist",
        )
        agy_owner_bot = await bots.create(
            handle="patch-agy-owner",
            display_name="Patch AGY Owner",
            default_harness_id="agy",
            who_can_ask="owner_only",
        )

        # default_bot_id 为 native，但通过 connector_bot_acl 授权了个人订阅制 agy Bot
        conn = await manager.create_connector(
            CreateConnectorInput(
                kind="stub_im",
                name="Hybrid Channel",
                default_bot_id=native_bot.id,
                config={"owner_peer_id": "peer_owner"},
            )
        )
        await manager.upsert_whitelist_member(
            conn.id,
            WhitelistMemberInput(peer_id="peer_owner", peer_kind="dm", display_name="Owner"),
        )
        await manager.grant_bot_acl(conn.id, agy_owner_bot.id)

        # PATCH 篡改 owner_peer_id 使其与现有白名单冲突 -> 必须触发 403 TOS_VIOLATION
        with pytest.raises(ConnectorComplianceError) as exc_info:
            await manager.update_connector(
                conn.id,
                UpdateConnectorInput(
                    expected_revision=conn.revision,
                    config={"owner_peer_id": "peer_other"},
                ),
            )
        assert exc_info.value.http_status == 403
        assert exc_info.value.code.value == "TOS_VIOLATION"
        assert exc_info.value.bot_id == agy_owner_bot.id
    finally:
        await db.close()
