# pyright: strict
"""`ello bot create --offer` 全链路单元测试：CLI 参数校验、Internal Bridge、.v4.jsonl 持久化、SSE 与 L0 白名单。"""

from __future__ import annotations

import asyncio
import json
from pathlib import Path

import pytest
from sqlalchemy import select
from typer.testing import CliRunner

from ello.api.internal import (
    InternalBridgeDependencies,
    LocalInternalBridgeServer,
    RunTokenRegistry,
    create_internal_bridge_app,
)
from ello.cli import app
from ello.core.database import Database
from ello.core.errors import InvalidRequestError
from ello.models import BotRow, ProjectRow, SessionRow
from ello.services.permissions import PermissionAction, PermissionEngine, PermissionPolicy
from ello.services.permissions.shell_host_rules import is_safe_ello_host_primitive
from ello.services.permissions.shell_lexer import parse_tokens, tokenize_posix
from ello.services.realtime.hub import RealtimeHub
from ello.services.realtime.session_models import SessionStreamEvent
from ello.services.runs.journal import SessionJournal
from ello.services.sessions.bot_offers import (
    BOT_CREATE_OFFER_CODE,
    BOT_CREATE_OFFER_RESOLVED_CODE,
    BotOfferService,
    ResolveBotOfferRequest,
)
from ello_agent.session import DagJsonlSessionStore, SystemNoticeRecordV4

runner = CliRunner()


async def _seed_session(tmp_path: Path) -> tuple[Database, SessionJournal, RealtimeHub, BotOfferService]:
    db = Database(tmp_path)
    await db.init()
    journal = SessionJournal(db, DagJsonlSessionStore(tmp_path / "sessions"))
    hub = RealtimeHub()
    now = db.now()
    async with db.uow() as uow:
        uow.session.add(
            BotRow(
                id="bot_lead",
                name="lead",
                name_key="lead",
                role="架构协调",
                default_harness_id="claude",
                default_model="claude-sonnet-4-5",
                created_at=now,
                updated_at=now,
            )
        )
        uow.session.add(
            ProjectRow(
                id="proj_ello",
                name="ello",
                root_path=str(tmp_path / "repo"),
                created_at=now,
                updated_at=now,
            )
        )
        uow.session.add(
            SessionRow(
                id="sess_lead_home",
                session_kind="home",
                bot_id="bot_lead",
                harness_id="claude",
                title="lead",
                created_at=now,
                updated_at=now,
            )
        )
    await journal.init_session("sess_lead_home", cwd=str(tmp_path), agent="lead", model="claude-sonnet-4-5")
    service = BotOfferService(db=db, journal=journal, realtime=hub)
    return db, journal, hub, service


def test_bot_create_requires_offer_flag() -> None:
    """未显式传入 `--offer` 时必须拒绝执行并返回 `OFFER_REQUIRED`。"""
    result = runner.invoke(app, ["bot", "create", "--name", "release-guard"])
    assert result.exit_code == 2
    payload = json.loads(result.output)
    assert payload["ok"] is False
    assert payload["error_code"] == "OFFER_REQUIRED"


@pytest.mark.parametrize("bad_name", ["foo/bar", "foo@bar", "foo\nbar", "@"])
def test_bot_create_offer_invalid_name_returns_structured_json_error(bad_name: str) -> None:
    """传入含禁用字符、换行符或剥离 `@` 后为空的名称时，应输出结构化 JSON 错误并以退出码 2 退出。"""
    result = runner.invoke(
        app,
        ["bot", "create", "--offer", "--name", bad_name, "--role", "test", "--json"],
    )
    assert result.exit_code == 2
    payload = json.loads(result.output)
    assert payload["ok"] is False
    assert payload["error_code"] == "INVALID_BOT_NAME"
    assert payload["message"]
    assert payload["usage_hint"]


async def test_resolve_offer_blank_offer_id_raises_invalid_request(tmp_path: Path) -> None:
    """空白 `offer_id` 应抛出 `InvalidRequestError`（HTTP 400），而非未映射的 `ValueError`。"""
    db, _journal, _hub, service = await _seed_session(tmp_path)
    try:
        with pytest.raises(InvalidRequestError, match="offer_id must not be empty"):
            await service.resolve_offer(
                session_id="sess_lead_home",
                offer_id="   ",
                request=ResolveBotOfferRequest(status="dismissed"),
            )
    finally:
        await db.close()


async def test_bot_create_offer_persists_notice_without_creating_bot_row(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """`ello bot create --offer` 应将提案写入 `.v4.jsonl`、推送 SSE，且绝不创建 `BotRow`。"""
    db, journal, hub, service = await _seed_session(tmp_path)
    server: LocalInternalBridgeServer | None = None
    try:
        registry = RunTokenRegistry()
        issued = registry.issue(
            run_id="run_offer_1",
            session_id="sess_lead_home",
            bot_id="bot_lead",
            project_id="proj_ello",
        )
        internal_app = create_internal_bridge_app(
            InternalBridgeDependencies(
                token_registry=registry,
                bot_offer_port=service,
            )
        )
        server = LocalInternalBridgeServer(internal_app, host="127.0.0.1", port=0)
        bridge_url = await server.start()
        sub = hub.subscribe_session("sess_lead_home")

        monkeypatch.setenv("ELLO_BRIDGE_URL", bridge_url)
        monkeypatch.setenv("ELLO_RUN_TOKEN", issued.token)
        monkeypatch.setenv("ELLO_RUN_ID", "run_offer_1")
        monkeypatch.setenv("ELLO_SESSION_ID", "sess_lead_home")
        monkeypatch.setenv("ELLO_BOT_ID", "bot_lead")

        result = await asyncio.to_thread(
            runner.invoke,
            app,
            [
                "bot",
                "create",
                "--offer",
                "--name",
                "发布守门员",
                "--role",
                "发版前核验构建与依赖",
                "--soul",
                "核验 CI 与高危依赖，未经确认不推送。",
                "--engine",
                "agy",
                "--effort",
                "high",
                "--perm",
                "accept_edits",
                "--project",
                "ello",
                "--no-web",
                "--no-browser",
            ],
        )
        assert result.exit_code == 0, result.output
        body = json.loads(result.stdout)
        assert body["status"] == "pending"
        assert body["proposer_bot_id"] == "bot_lead"
        assert body["proposer_bot_name"] == "lead"
        assert body["proposal"]["name"] == "发布守门员"
        assert body["proposal"]["default_harness_id"] == "agy"
        # AGY 引擎下联网搜索强制锁定开启，即便传了 --no-web
        assert body["proposal"]["tools_config"] == {"web": True, "browser": False, "terminal": True}
        # 项目名称 "ello" 自动解析为项目 ID "proj_ello"
        assert body["proposal"]["project_ids"] == ["proj_ello"]

        # 1. 绝未绕过用户静默建 Bot
        async with db.read_session() as session:
            bots = (await session.execute(select(BotRow))).scalars().all()
        assert [b.id for b in bots] == ["bot_lead"]

        # 2. `.v4.jsonl` 已落盘 `bot.create_offer` 通知
        records = await journal.read_active_records("sess_lead_home")
        notices = [r for r in records if isinstance(r, SystemNoticeRecordV4)]
        assert len(notices) == 1
        assert notices[0].data.code == BOT_CREATE_OFFER_CODE
        assert notices[0].data.metadata is not None
        assert notices[0].data.metadata["offer_id"] == body["offer_id"]

        # 3. 单会话 SSE 通道收到实时 `system.notice` 事件
        event = await asyncio.wait_for(sub.next_item(), timeout=1.0)
        assert isinstance(event, SessionStreamEvent)
        assert event.event == "system.notice"
        assert event.payload["code"] == BOT_CREATE_OFFER_CODE
        assert event.payload["offer_id"] == body["offer_id"]

        # 4. 决议接口追加 `bot.create_offer.resolved`
        resolved = await service.resolve_offer(
            session_id="sess_lead_home",
            offer_id=body["offer_id"],
            request=ResolveBotOfferRequest(
                status="created",
                created_bot_id="bot_new_123",
                created_bot_name="发布守门员",
                created_bot_avatar_ref="preset:shiba",
            ),
        )
        assert resolved.status == "created"
        assert resolved.created_bot_id == "bot_new_123"
        records_after = await journal.read_active_records("sess_lead_home")
        notices_after = [r for r in records_after if isinstance(r, SystemNoticeRecordV4)]
        assert [n.data.code for n in notices_after] == [
            BOT_CREATE_OFFER_CODE,
            BOT_CREATE_OFFER_RESOLVED_CODE,
        ]
    finally:
        if server is not None:
            await server.stop()
        await db.close()


def test_shell_host_rules_allow_ello_bot_create_offer_l0() -> None:
    """L0 宿主原语白名单应自动放行 `ello bot create --offer`，并拦截非法子动作或危险选项。"""
    cmds_ok, ops_ok, sub_ok = parse_tokens(
        tokenize_posix("ello bot create --offer --name '发布守门员' --role '核验构建' --json")
    )
    assert is_safe_ello_host_primitive(cmds_ok, ops_ok, sub_ok, None) is True

    cmds_bad, ops_bad, sub_bad = parse_tokens(tokenize_posix("ello bot delete bot_123"))
    assert is_safe_ello_host_primitive(cmds_bad, ops_bad, sub_bad, None) is False

    cmds_flag, ops_flag, sub_flag = parse_tokens(tokenize_posix("ello bot create --offer --name foo --token secret"))
    assert is_safe_ello_host_primitive(cmds_flag, ops_flag, sub_flag, None) is False


async def test_permission_engine_auto_allows_claude_bash_ello_bot_offer_in_accept_edits() -> None:
    """Claude CLI 发送首字母大写的 `Bash` 执行 `ello bot create --offer` 时，应在 `accept_edits` 下自动 L0 放行。"""
    engine = PermissionEngine()
    decision = await engine.decide(
        PermissionPolicy(),
        "accept_edits",
        "Bash",
        {"command": "ello bot create --offer --name '发布守门员' --role '核验构建' --json"},
    )
    assert decision.action == PermissionAction.ALLOW
    assert decision.reason_code == "shell_ello_host_primitive_l0"
