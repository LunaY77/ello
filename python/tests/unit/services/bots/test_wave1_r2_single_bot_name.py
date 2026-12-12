# pyright: strict
"""Wave 1 R2 单一 Bot `name` 架构单元测试：名称校验、`name_key` 唯一性、0006->0007 消歧迁移、最长提及匹配与路由解析。"""

from __future__ import annotations

import sqlite3
import unicodedata
from collections.abc import Mapping
from datetime import UTC, datetime, timedelta
from pathlib import Path
from typing import Any

import pytest
import sqlalchemy as sa
from alembic import command
from alembic.config import Config as AlembicConfig
from fastapi import FastAPI
from httpx import ASGITransport, AsyncClient
from pydantic import JsonValue
from sqlalchemy import create_engine, event, text

from ello.api.deps import get_bot_registry, require_auth
from ello.api.errors import register_exception_handlers
from ello.api.v1.bots import router as bots_router
from ello.core.database import Database
from ello.migrations import ALEMBIC_INI_PATH
from ello.models import BotRow, SessionPermissionMode
from ello.services.bots import (
    BOT_NAME_MAX_LENGTH,
    BotNameConflictError,
    BotRegistry,
    BotRepository,
    CreateBotInput,
    InvalidBotNameError,
    match_bot_mentions_longest,
    normalize_bot_name_key,
    validate_bot_name,
)
from ello.services.connectors import (
    AdapterHealth,
    AdapterProbeResult,
    AdapterRegistry,
    ChannelRouter,
    ConnectorConfig,
    ConnectorContext,
    ConnectorManager,
    CreateConnectorInput,
    DeliveryReceipt,
    InboundAttachment,
    InboundMessage,
    OutboundPayload,
    SecretStore,
    WhitelistMemberInput,
    utc_now_iso,
)
from ello.services.realtime import RealtimeHub
from ello.services.sessions import SessionRepository
from ello.services.swarm.routing import ScopedBotRouter


class _Clock:
    def __init__(self) -> None:
        self.current = datetime(2026, 12, 12, 5, 0, 0, tzinfo=UTC)

    def __call__(self) -> datetime:
        ts = self.current
        self.current = ts + timedelta(seconds=1)
        return ts


def _make_sqlite_engine(db_path: Path) -> sa.Engine:
    engine = create_engine(f"sqlite:///{db_path}")

    @event.listens_for(engine, "connect")
    def _set_fk_pragma(dbapi_conn: sqlite3.Connection, _record: Any) -> None:
        cursor = dbapi_conn.cursor()
        cursor.execute("PRAGMA foreign_keys = ON")
        cursor.close()

    return engine


def _mem_bot(bot_id: str, name: str) -> BotRow:
    cleaned = validate_bot_name(name)
    return BotRow(
        id=bot_id,
        name=cleaned,
        name_key=cleaned.casefold(),
        enabled=1,
        paused=0,
        archived_at=None,
        revision=1,
        created_at="2026-12-12T00:00:00Z",
        updated_at="2026-12-12T00:00:00Z",
    )


def test_validate_bot_name_unicode_spaces_strip_and_rejections() -> None:
    """验证中文、空格、前导 `@` 剥离、NFC 归一化、64 字符上限与禁用/控制字符拒绝。"""
    assert validate_bot_name("架构师") == "架构师"
    assert validate_bot_name("  @Code\t\u00a0Reviewer  ") == "Code Reviewer"
    assert validate_bot_name("@@@首席 架构师_v2.1-rc") == "首席 架构师_v2.1-rc"

    nfd_cafe = unicodedata.normalize("NFD", "Café Bot")
    assert validate_bot_name(nfd_cafe) == unicodedata.normalize("NFC", "Café Bot")

    exact_64 = "汉" * BOT_NAME_MAX_LENGTH
    assert validate_bot_name(f"@{exact_64}") == exact_64
    assert normalize_bot_name_key("@Code Reviewer") == "code reviewer"

    for invalid in (
        "",
        "   ",
        "@",
        "@@@",
        "a" * (BOT_NAME_MAX_LENGTH + 1),
        "path/bot",
        "win\\bot",
        "inner@at",
        "code`span",
        "bracket[0]",
        "bracket]",
        "tag<bot>",
        "line\nbreak",
        "carriage\rreturn",
        "null\x00byte",
        "zero\u200bwidth",
    ):
        with pytest.raises(InvalidBotNameError) as exc_info:
            validate_bot_name(invalid)
        assert exc_info.value.error_code == "INVALID_BOT_NAME"


async def test_name_key_case_insensitive_uniqueness_returns_409_bot_name_conflict(tmp_path: Path) -> None:
    """验证 `'Code Reviewer'` 与 `'code reviewer'`（及全 Unicode casefold）触发 `409 BOT_NAME_CONFLICT`。"""
    db = Database(tmp_path, _Clock())
    await db.init()
    hub = RealtimeHub()
    registry = BotRegistry(db, tmp_path, realtime=hub)
    app = FastAPI()
    register_exception_handlers(app)
    app.dependency_overrides[require_auth] = lambda: None
    app.dependency_overrides[get_bot_registry] = lambda: registry
    app.include_router(bots_router, prefix="/v1")

    try:
        async with AsyncClient(transport=ASGITransport(app=app), base_url="http://test") as client:
            create_ok = await client.post("/v1/bots", json={"name": "@Code Reviewer"})
            assert create_ok.status_code == 201
            created = create_ok.json()
            assert created["name"] == "Code Reviewer"
            assert "handle" not in created
            assert "display_name" not in created

            dup_resp = await client.post("/v1/bots", json={"name": "code   reviewer"})
            assert dup_resp.status_code == 409
            dup_err = dup_resp.json()["error"]
            assert dup_err["code"] == "BOT_NAME_CONFLICT"
            assert dup_err["details"]["name"] == "code reviewer"

            other_resp = await client.post("/v1/bots", json={"name": "架构师"})
            assert other_resp.status_code == 201
            other_id = other_resp.json()["id"]

            patch_conflict = await client.patch(
                f"/v1/bots/{other_id}",
                json={"expected_revision": 1, "name": "CODE REVIEWER"},
            )
            assert patch_conflict.status_code == 409
            assert patch_conflict.json()["error"]["code"] == "BOT_NAME_CONFLICT"

            # BotRepository 直接写同样把 SQLite uq_bots_name_key 唯一异常翻译为 BotNameConflictError
            repo = BotRepository(db)
            with pytest.raises(BotNameConflictError) as repo_exc:
                await repo.create(name="Code reviewer")
            assert repo_exc.value.error_code == "BOT_NAME_CONFLICT"
    finally:
        await hub.close()
        await db.close()


def test_alembic_0006_to_0007_disambiguates_colliding_display_names_and_drops_legacy_columns(
    tmp_path: Path,
) -> None:
    """真实 SQLite `0006 -> 0007`：重名 `display_name` 自动消歧并删除 `handle`/`display_name` 旧列。"""
    db_path = tmp_path / "mig_0007.sqlite3"
    engine = _make_sqlite_engine(db_path)
    try:
        with engine.begin() as conn:
            cfg = AlembicConfig(str(ALEMBIC_INI_PATH))
            cfg.attributes["connection"] = conn
            command.upgrade(cfg, "0006_wave1_orchestration_verifier_telemetry")

            conn.execute(
                text(
                    "INSERT INTO bots (id, handle, display_name, created_at, updated_at) VALUES "
                    "('bot_01_first', 'fe-rev', 'Reviewer', '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z'), "
                    "('bot_02_second', 'be-rev', 'reviewer', '2026-12-02T00:00:00Z', '2026-12-02T00:00:00Z'), "
                    "('bot_03_clean', 'arch/lead', '@架构师/总控', '2026-12-03T00:00:00Z', '2026-12-03T00:00:00Z')"
                )
            )
            # 插入关联会话以验证外键 RESTRICT 表存在时重建 bots 表零破坏
            conn.execute(
                text(
                    "INSERT INTO sessions (id, session_kind, bot_id, harness_id, created_at, updated_at) "
                    "VALUES ('sess_keep', 'home', 'bot_01_first', 'native', "
                    "'2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')"
                )
            )

            command.upgrade(cfg, "0007_unify_bot_single_name")

            cols = [str(r[1]) for r in conn.execute(text("PRAGMA table_info(bots)")).all()]
            assert "name" in cols
            assert "name_key" in cols
            assert "handle" not in cols
            assert "display_name" not in cols

            rows = conn.execute(text("SELECT id, name, name_key FROM bots ORDER BY created_at ASC, id ASC")).all()
            assert [(str(r[0]), str(r[1]), str(r[2])) for r in rows] == [
                ("bot_01_first", "Reviewer", "reviewer"),
                ("bot_02_second", "reviewer (be-rev)", "reviewer (be-rev)"),
                ("bot_03_clean", "架构师-总控", "架构师-总控"),
            ]

            kept_sess = conn.execute(text("SELECT bot_id FROM sessions WHERE id = 'sess_keep'")).scalar_one()
            assert kept_sess == "bot_01_first"

            # 验证回滚至 0006 恢复 handle / display_name 且不丢失子表关联
            command.downgrade(cfg, "0006_wave1_orchestration_verifier_telemetry")
            down_cols = [str(r[1]) for r in conn.execute(text("PRAGMA table_info(bots)")).all()]
            assert "handle" in down_cols
            assert "display_name" in down_cols
            assert "name" not in down_cols
            assert "name_key" not in down_cols
    finally:
        engine.dispose()


def test_match_bot_mentions_longest_masks_code_urls_and_prevents_prefix_stealing() -> None:
    """验证最长前缀匹配：屏蔽代码块/URL、排除邮箱注解，且短名绝不抢占长名或路径前缀。"""
    bot_code = _mem_bot("bot_code", "Code")
    bot_reviewer = _mem_bot("bot_reviewer", "Code Reviewer")
    bot_arch = _mem_bot("bot_arch", "架构师")
    bot_dev = _mem_bot("bot_dev", "dev")
    active = (bot_code, bot_reviewer, bot_arch, bot_dev)

    text_sample = (
        "@Code Reviewer please check @架构师 and ignore ` @Code Reviewer ` in code "
        "or user@example.com or user@dev.io or @dataclass or https://github.com/@架构师 "
        "or @developer or @dev/path\n"
        "```python\n@Code\n@架构师\n```"
    )
    matched = match_bot_mentions_longest(text_sample, active)
    assert [b.name for b in matched] == ["Code Reviewer", "架构师"]

    # 单独提及 @Code 与中文标点紧邻 @架构师，均可精准命中并去重保序
    follow_up = "（@架构师，请与 @code 一起看；再次确认 @架构师）"
    matched_follow = match_bot_mentions_longest(follow_up, active)
    assert [b.name for b in matched_follow] == ["架构师", "Code"]


async def test_scoped_bot_router_resolves_chinese_spaced_and_bot_prefixed_targets(tmp_path: Path) -> None:
    """验证 `ScopedBotRouter` 支持 `'架构师'`、`'@Code Reviewer'`、大小写折叠与 `'bot:<bot_id>'` 解析。"""
    db = Database(tmp_path, _Clock())
    await db.init()
    hub = RealtimeHub()
    registry = BotRegistry(db, tmp_path, realtime=hub)
    try:
        arch = await registry.create(CreateBotInput(name="架构师"))
        reviewer = await registry.create(CreateBotInput(name="Code Reviewer"))
        router = ScopedBotRouter(db)

        r_cn = await router.resolve(swarm_id="swarm_r2", target="架构师")
        assert r_cn.bot_id == arch.id
        assert r_cn.bot_name == "架构师"

        r_spaced = await router.resolve(swarm_id="swarm_r2", target="@code reviewer")
        assert r_spaced.bot_id == reviewer.id
        assert r_spaced.bot_name == "Code Reviewer"

        r_prefixed_id = await router.resolve(swarm_id="swarm_r2", target=f"bot:{arch.id}")
        assert r_prefixed_id.bot_id == arch.id
        assert r_prefixed_id.bot_name == "架构师"
    finally:
        await hub.close()
        await db.close()


class _R2StubAdapter:
    kind = "stub_im"
    chunk_limit = 4000
    dedupe_window: timedelta | None = None

    def __init__(self, config: ConnectorConfig, secrets: SecretStore) -> None:
        self.config = config
        self.secrets = secrets

    async def connect(self, ctx: ConnectorContext) -> None:
        return None

    async def disconnect(self) -> None:
        return None

    async def health(self) -> AdapterHealth:
        return AdapterHealth(state="connected", ready=True, checked_at=utc_now_iso())

    async def send(self, peer_id: str, payload: OutboundPayload) -> DeliveryReceipt:
        return DeliveryReceipt(external_message_id="msg_1")

    async def probe(self) -> AdapterProbeResult:
        return AdapterProbeResult(ok=True, kind=self.kind, latency_ms=1)


class _R2StubFactory:
    kind = "stub_im"

    def create(self, config: ConnectorConfig, secrets: SecretStore) -> _R2StubAdapter:
        return _R2StubAdapter(config, secrets)


class _R2Gateway:
    def __init__(self, db_inst: Database) -> None:
        self._sessions = SessionRepository(db_inst)
        self.dispatched: list[tuple[str, str]] = []

    async def create_session(
        self,
        *,
        bot_id: str,
        harness_id: str,
        title: str,
        permission_mode_override: SessionPermissionMode | None = None,
    ) -> str:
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
        self.dispatched.append((bot_id, text))
        return f"run_{len(self.dispatched)}"


async def test_channel_router_supports_unicode_and_multiword_bot_names(tmp_path: Path) -> None:
    """验证 `ChannelRouter` 对 `/bot`、`/new` 与首部 `@<Bot Name>` 的中文及多词最长匹配。"""
    db = Database(tmp_path, _Clock())
    registry = AdapterRegistry()
    registry.register(_R2StubFactory())
    await db.init()
    try:
        bots = BotRepository(db)
        bot_short = await bots.create(name="Code", default_harness_id="native", who_can_ask="whitelist")
        bot_long = await bots.create(name="Code Reviewer", default_harness_id="native", who_can_ask="whitelist")
        bot_cn = await bots.create(name="架构师", default_harness_id="native", who_can_ask="whitelist")

        manager = ConnectorManager(db, registry)
        conn = await manager.create_connector(
            CreateConnectorInput(kind="stub_im", name="R2 IM", default_bot_id=bot_short.id)
        )
        await manager.grant_bot_acl(conn.id, bot_long.id)
        await manager.grant_bot_acl(conn.id, bot_cn.id)
        await manager.upsert_whitelist_member(conn.id, WhitelistMemberInput(peer_id="p1", peer_kind="dm"))

        gw = _R2Gateway(db)
        router = ChannelRouter(db, session_gateway=gw)

        # 首部 @Code Reviewer 最长匹配命中 Code Reviewer 而非 Code
        r1 = await router.handle_inbound(
            InboundMessage(connector_id=conn.id, peer_id="p1", message_id="m1", text="@Code Reviewer audit PR #42")
        )
        assert r1.action == "dispatched"
        assert r1.bot_id == bot_long.id
        assert gw.dispatched[-1] == (bot_long.id, "audit PR #42")

        # /bot 架构师 支持中文名称切换默认 Bot
        r_sw = await router.handle_inbound(
            InboundMessage(connector_id=conn.id, peer_id="p1", message_id="m2", text="/bot 架构师")
        )
        assert r_sw.action == "bot_switched"
        assert r_sw.bot_id == bot_cn.id

        # /new Code Reviewer 支持含空格多词名称重置会话
        r_new = await router.handle_inbound(
            InboundMessage(connector_id=conn.id, peer_id="p1", message_id="m3", text="/new Code Reviewer")
        )
        assert r_new.action == "session_reset"
        assert r_new.bot_id == bot_long.id
        await manager.close()
    finally:
        await db.close()
