# pyright: strict
"""PageLedger 归属守卫、18 类 Handoff、A1 四级权限矩阵/L3 硬阻断与 SecretRef 零泄露端到端单测。"""

from __future__ import annotations

import asyncio
from pathlib import Path
from typing import Any

import pytest
from pydantic import ValidationError

from ello.core.database import Database as V2Database
from ello.core.errors import DomainErrorCode, HardBlockedL3Error
from ello.repositories.v2.bots import BotRepository
from ello.repositories.v2.sessions import SessionV2Repository
from ello.services.browser import (
    HANDOFF_CATEGORIES,
    AgentBrowserDriver,
    BrowserActionRequest,
    BrowserBatchRequest,
    BrowserExecutionContext,
    BrowserService,
    HandoffCategory,
    HandoffDetector,
    HeadlessBrowserPool,
    PageLedger,
    TabOwnershipError,
)
from ello.services.host_bridge import ExecutionHostRouter, HostBridge
from ello.services.inbox_v2 import BrowserHandoffInboxPayload, BrowserWriteResolution, InboxService
from ello.services.permissions_v2 import PermissionEngine, PermissionPolicy
from ello.services.realtime import GlobalDeltaEvent, RealtimeHub, SessionEventType, SessionStreamEvent
from ello_agent.secrets import MappingSecretResolver, SecretRef

from ._fakes import FakeClock, FakeCommandRunner


async def _build_service(
    tmp_path: Path,
    *,
    secrets: dict[str, str] | None = None,
) -> tuple[V2Database, RealtimeHub, BrowserService, InboxService, FakeCommandRunner, str, str, str]:
    clock = FakeClock()
    db = V2Database(tmp_path, clock)
    await db.init()
    bot = await BotRepository(db).create(handle="dev-bot", display_name="Dev Bot")
    sess = await SessionV2Repository(db).create(session_kind="home", bot_id=bot.id, harness_id="native")

    hub = RealtimeHub(ws_token="tok")  # noqa: S106
    bridge = HostBridge(ws_manager=hub.ws, hub=hub)
    router = ExecutionHostRouter(bridge)
    runner = FakeCommandRunner()
    driver = AgentBrowserDriver(runner=runner, redactor=hub.redactor)
    pool = HeadlessBrowserPool(ello_home=tmp_path, driver=driver)
    inbox = InboxService(db, hub=hub)
    permissions = PermissionEngine()
    resolver = MappingSecretResolver(secrets or {"keyring:prod_login": "MySuperSecret!2026"})
    service = BrowserService(
        db=db,
        router=router,
        driver=driver,
        headless_pool=pool,
        permission_engine=permissions,
        inbox_service=inbox,
        hub=hub,
        secret_resolver=resolver,
        ledger_persist_path=tmp_path / "browser" / "page_ledger.json",
    )
    profile = await service.create_profile(name="Default", scope_kind="global")
    return db, hub, service, inbox, runner, bot.id, sess.id, profile.id


async def test_page_ledger_ownership_close_guards_and_persistence(tmp_path: Path) -> None:
    """验证 PageLedger 追踪 `opened_by`：Bot 仅能关闭自己打开且未固定的标签页，并支持持久化恢复。"""
    db, hub, service, _inbox, _runner, bot_id, sess_id, profile_id = await _build_service(tmp_path)
    try:
        user_tab = await service.create_tab(
            profile_id=profile_id,
            session_id=sess_id,
            url="https://docs.python.org",
            opened_by="user",
        )
        bot_a_tab = await service.create_tab(
            profile_id=profile_id,
            session_id=sess_id,
            url="http://localhost:5173",
            opened_by=f"bot:{bot_id}",
        )
        bot_a_pinned = await service.create_tab(
            profile_id=profile_id,
            session_id=sess_id,
            url="http://localhost:5173/pinned",
            opened_by=f"bot:{bot_id}",
            is_pinned=True,
        )
        bot_b_tab = await service.create_tab(
            profile_id=profile_id,
            session_id=sess_id,
            url="http://localhost:5173/other",
            opened_by="bot:bot_other",
        )

        # 1. Bot 不能关闭用户打开的标签页
        with pytest.raises(TabOwnershipError) as exc1:
            await service.close_tab(user_tab.browser_tab_id, actor=f"bot:{bot_id}")
        assert exc1.value.http_status == 403

        # 2. Bot 不能关闭其他 Bot 打开的标签页
        with pytest.raises(TabOwnershipError):
            await service.close_tab(bot_b_tab.browser_tab_id, actor=f"bot:{bot_id}")

        # 3. Bot 不能自动关闭自己已固定的标签页
        with pytest.raises(TabOwnershipError):
            await service.close_tab(bot_a_pinned.browser_tab_id, actor=f"bot:{bot_id}")

        # 4. 持久化落盘后重新加载保留全部归属记录
        reloaded = PageLedger(persist_path=tmp_path / "browser" / "page_ledger.json")
        loaded_count = await reloaded.load()
        assert loaded_count == 4
        assert reloaded.get(user_tab.browser_tab_id) is not None
        assert reloaded.get(user_tab.browser_tab_id).opened_by == "user"  # type: ignore[union-attr]

        # 5. cleanup_bot_tabs 仅关闭 bot_a 未固定的自有标签页
        cleaned = await service.cleanup_bot_tabs(bot_id)
        assert cleaned == [bot_a_tab.browser_tab_id]
        assert service.ledger.get(user_tab.browser_tab_id) is not None
        assert service.ledger.get(bot_b_tab.browser_tab_id) is not None
        assert service.ledger.get(bot_a_pinned.browser_tab_id) is not None

        # 6. 用户有权关闭任意标签页
        await service.close_tab(bot_b_tab.browser_tab_id, actor="user")
        assert service.ledger.get(bot_b_tab.browser_tab_id) is None
    finally:
        await hub.close()
        await db.close()


@pytest.mark.parametrize(
    ("category", "kwargs"),
    [
        (HandoffCategory.PASSKEY_WEBAUTHN, {"signals": {"passkey_request": True}, "url": "https://github.com/session"}),
        (HandoffCategory.OAUTH_SSO, {"url": "https://accounts.google.com/o/oauth2/v2/auth"}),
        (HandoffCategory.TWO_FACTOR_OTP, {"url": "https://app.example.com/2fa", "snapshot_text": "Enter 6-digit code"}),
        (
            HandoffCategory.CAPTCHA_TURNSTILE,
            {"url": "https://example.com/cdn-cgi/challenge-platform", "title": "Cloudflare Turnstile"},
        ),
        (HandoffCategory.PAYMENT_CHECKOUT, {"url": "https://checkout.stripe.com/c/pay/cs_123"}),
        (HandoffCategory.FILE_PICKER, {"signals": {"file_chooser_opened": True}, "url": "https://upload.example.com"}),
        (
            HandoffCategory.OS_PERMISSION_NOTIFICATIONS,
            {"signals": {"permission_prompt": "notifications"}, "url": "https://news.example.com"},
        ),
        (
            HandoffCategory.OS_PERMISSION_GEOLOCATION,
            {"signals": {"permission_prompt": "geolocation"}, "url": "https://maps.example.com"},
        ),
        (
            HandoffCategory.OS_PERMISSION_CAMERA,
            {"signals": {"permission_prompt": "camera"}, "url": "https://meet.example.com"},
        ),
        (
            HandoffCategory.OS_PERMISSION_MICROPHONE,
            {"signals": {"permission_prompt": "microphone"}, "url": "https://meet.example.com"},
        ),
        (
            HandoffCategory.OS_PERMISSION_CLIPBOARD,
            {"signals": {"permission_prompt": "clipboard"}, "url": "https://docs.example.com"},
        ),
        (
            HandoffCategory.OS_PERMISSION_USB_BLUETOOTH,
            {"signals": {"permission_prompt": "usb"}, "url": "https://flash.example.com"},
        ),
        (
            HandoffCategory.OS_PERMISSION_LOCAL_NETWORK,
            {"signals": {"permission_prompt": "local_network_access"}, "url": "https://iot.example.com"},
        ),
        (
            HandoffCategory.PASSWORD_MANAGER_DIALOG,
            {"signals": {"password_manager_dialog": True}, "url": "https://login.example.com"},
        ),
        (HandoffCategory.LOGIN_WALL, {"url": "https://portal.example.com/login", "title": "Sign in to continue"}),
        (
            HandoffCategory.NATIVE_DIALOG_PRINT,
            {"signals": {"blocked_print": True}, "url": "https://invoice.example.com"},
        ),
        (
            HandoffCategory.CERTIFICATE_CLIENT_AUTH,
            {"signals": {"client_cert_prompt": True}, "url": "https://corp.example.com"},
        ),
        (HandoffCategory.MANUAL_TAKEOVER, {"signals": {"manual_takeover": True}, "url": "https://app.example.com"}),
    ],
)
def test_all_18_handoff_categories_detected(category: HandoffCategory, kwargs: dict[str, Any]) -> None:
    """验证全部 18 类浏览器人工接管边界均被精确识别并映射到有效 Inbox/SSE 原因。"""
    detector = HandoffDetector()
    assert len(HANDOFF_CATEGORIES) == 18
    assert len(HandoffCategory) == 18
    hit = detector.detect(**kwargs)
    assert hit is not None
    assert hit.category == category
    assert hit.origin.startswith("https://")
    assert hit.instruction


async def test_handoff_triggers_inbox_with_browser_tab_id_sse_and_resume(tmp_path: Path) -> None:
    """验证命中 Handoff 即暂停并写入 Inbox(kind='browser_handoff', browser_tab_id=...) + Session SSE，resume 后恢复。"""
    db, hub, service, inbox, runner, bot_id, sess_id, profile_id = await _build_service(tmp_path)
    try:
        tab = await service.create_tab(
            profile_id=profile_id,
            session_id=sess_id,
            url="http://localhost:5173/login",
            opened_by=f"bot:{bot_id}",
        )
        ctx = BrowserExecutionContext(
            bot_id=bot_id,
            session_id=sess_id,
            session_permission_mode="smart_auto",
            actor=f"bot:{bot_id}",
        )

        # 订阅 Session SSE 验证 browser.handoff_required 与 browser.agent_cursor
        session_sub = hub.subscribe_session(sess_id)
        global_sub = hub.subscribe_global()

        runner.enqueue_json(
            {
                "ok": True,
                "url": "http://localhost:5173/webauthn",
                "title": "Passkey Verification",
                "output": "Waiting for Passkey",
                "passkey_request": True,
            }
        )
        res = await service.execute_action(
            tab.browser_tab_id,
            BrowserActionRequest(action="click", ref="@e4"),
            ctx=ctx,
        )
        assert res.ok is False
        assert res.paused_for_handoff is True
        assert res.handoff_inbox_item_id is not None
        assert res.effects.handoff_detected is not None
        assert res.effects.handoff_detected.category == HandoffCategory.PASSKEY_WEBAUTHN

        # 校验 Inbox 条目严格使用 browser_tab_id 且无 browser_page_id
        inbox_item = await inbox.get_item(res.handoff_inbox_item_id)
        assert inbox_item is not None
        assert inbox_item.kind == "browser_handoff"
        assert inbox_item.state == "pending"
        assert inbox_item.payload["browser_tab_id"] == tab.browser_tab_id
        assert "browser_page_id" not in inbox_item.payload

        # 显式验证 Inbox 与模型均拒绝 browser_page_id
        with pytest.raises(ValidationError):
            BrowserHandoffInboxPayload.model_validate(
                {
                    "reason": "passkey",
                    "browser_page_id": tab.browser_tab_id,
                    "origin": "http://localhost:5173",
                    "instruction": "Verify",
                }
            )

        # 校验 Session SSE 收到 browser.agent_cursor 与 browser.handoff_required（含 browser_tab_id）
        events: list[SessionStreamEvent] = []
        for _ in range(3):
            item = await asyncio.wait_for(session_sub.next_item(), timeout=1.0)
            if isinstance(item, SessionStreamEvent):
                events.append(item)
        event_types = {e.event for e in events}
        assert SessionEventType.BROWSER_AGENT_CURSOR in event_types
        assert SessionEventType.BROWSER_HANDOFF_REQUIRED in event_types
        handoff_evt = next(e for e in events if e.event == SessionEventType.BROWSER_HANDOFF_REQUIRED)
        assert handoff_evt.payload["browser_tab_id"] == tab.browser_tab_id
        assert "browser_page_id" not in handoff_evt.payload

        # 校验 Global SSE 收到 browser.tab_updated
        global_events: list[GlobalDeltaEvent] = []
        for _ in range(3):
            g_item = await asyncio.wait_for(global_sub.next_item(), timeout=1.0)
            if isinstance(g_item, GlobalDeltaEvent):
                global_events.append(g_item)
        assert any(e.event == "browser.tab_updated" for e in global_events)

        # 暂停期间写操作被阻断
        blocked = await service.execute_action(
            tab.browser_tab_id,
            BrowserActionRequest(action="click", ref="@e5"),
            ctx=ctx,
        )
        assert blocked.ok is False
        assert blocked.paused_for_handoff is True
        assert blocked.error_code == "BROWSER_HANDOFF_ACTIVE"

        # 人工 resume 后解除暂停并决议 Inbox 条目
        resumed_tab, resolved_id = await service.resume_handoff(tab.browser_tab_id, action="completed", note="verified")
        assert resumed_tab.handoff_active is False
        assert resolved_id == inbox_item.id
        updated_inbox = await inbox.get_item(inbox_item.id)
        assert updated_inbox is not None
        assert updated_inbox.state == "resolved"

        session_sub.close()
        global_sub.close()
    finally:
        await hub.close()
        await db.close()


async def test_a1_four_level_permissions_and_l3_password_vault_hard_block(tmp_path: Path) -> None:
    """验证 A1 四级权限矩阵（accept_edits / smart_auto / full_access）及 L3 密码库永不放行。"""
    db, hub, service, inbox, runner, bot_id, sess_id, profile_id = await _build_service(tmp_path)
    try:
        local_tab = await service.create_tab(
            profile_id=profile_id,
            session_id=sess_id,
            url="http://localhost:5173/app",
            opened_by=f"bot:{bot_id}",
        )
        ext_tab = await service.create_tab(
            profile_id=profile_id,
            session_id=sess_id,
            url="https://external.example.com/form",
            opened_by=f"bot:{bot_id}",
        )

        # 1. accept_edits：仅允许 L0 只读快照，localhost 写也必须走 Inbox(browser_write)
        runner.enqueue_json({"ok": True, "snapshot": '- button "Save" [ref=e1]', "url": "http://localhost:5173/app"})
        snap = await service.capture_snapshot(
            local_tab.browser_tab_id,
            ctx=BrowserExecutionContext(bot_id=bot_id, session_id=sess_id, session_permission_mode="accept_edits"),
        )
        assert "[ref=e1]" in snap.snapshot

        write_accept = await service.execute_action(
            local_tab.browser_tab_id,
            BrowserActionRequest(action="click", ref="@e1"),
            ctx=BrowserExecutionContext(bot_id=bot_id, session_id=sess_id, session_permission_mode="accept_edits"),
        )
        assert write_accept.ok is False
        assert write_accept.approval_required is True
        assert write_accept.approval_inbox_item_id is not None

        # 2. smart_auto：localhost 写自动放行，外站写走 Inbox(browser_write)
        runner.enqueue_json({"ok": True, "output": "clicked", "url": "http://localhost:5173/app"})
        local_ok = await service.execute_action(
            local_tab.browser_tab_id,
            BrowserActionRequest(action="click", ref="@e1"),
            ctx=BrowserExecutionContext(bot_id=bot_id, session_id=sess_id, session_permission_mode="smart_auto"),
        )
        assert local_ok.ok is True

        ext_ask = await service.execute_action(
            ext_tab.browser_tab_id,
            BrowserActionRequest(action="click", ref="@e2"),
            ctx=BrowserExecutionContext(bot_id=bot_id, session_id=sess_id, session_permission_mode="smart_auto"),
        )
        assert ext_ask.ok is False
        assert ext_ask.approval_required is True
        assert ext_ask.approval_inbox_item_id is not None
        ext_item = await inbox.get_item(ext_ask.approval_inbox_item_id)
        assert ext_item is not None
        assert ext_item.kind == "browser_write"
        assert ext_item.payload["browser_tab_id"] == ext_tab.browser_tab_id

        # 2b. smart_auto 内联挂起等待用户批准外站写
        runner.enqueue_json({"ok": True, "output": "submitted", "url": "https://external.example.com/form"})
        inline_task = asyncio.create_task(
            service.execute_action(
                ext_tab.browser_tab_id,
                BrowserActionRequest(action="click", ref="@e2"),
                ctx=BrowserExecutionContext(
                    bot_id=bot_id,
                    session_id=sess_id,
                    session_permission_mode="smart_auto",
                    wait_for_approval=True,
                ),
            )
        )
        # 等待新 pending browser_write 出现并批准
        for _ in range(50):
            page = await inbox.list_items(state="pending", kind="browser_write", session_id=sess_id)
            newest = [it for it in page.items if inbox.has_active_waiter(it.id)]
            if newest:
                await inbox.resolve(newest[0].id, BrowserWriteResolution(decision="allow"))
                break
            await asyncio.sleep(0.01)
        inline_res = await asyncio.wait_for(inline_task, timeout=2.0)
        assert inline_res.ok is True
        assert inline_res.output == "submitted"

        # 3. full_access（即便 allow_full_access=True）对 L3 密码库/浏览器密码设置仍绝对硬阻断！
        full_ctx = BrowserExecutionContext(
            bot_id=bot_id,
            session_id=sess_id,
            session_permission_mode="full_access",
            permission_policy=PermissionPolicy(allow_full_access=True),
        )
        for l3_url in (
            "https://vault.bitwarden.com/#/vault",
            "https://my.1password.com/vaults",
            "chrome://settings/passwords",
            "about:logins",
        ):
            with pytest.raises(HardBlockedL3Error) as exc_l3:
                await service.execute_action(
                    ext_tab.browser_tab_id,
                    BrowserActionRequest(action="goto", url=l3_url),
                    ctx=full_ctx,
                )
            assert exc_l3.value.code == DomainErrorCode.HARD_BLOCKED_L3
            assert exc_l3.value.http_status == 403
    finally:
        await hub.close()
        await db.close()


async def test_secret_ref_end_to_end_never_leaks_plaintext(tmp_path: Path) -> None:
    """验证 SecretRef 仅在最终 fill 执行点解引用，明文绝不泄露到审批载荷、结果输出或数据库。"""
    secret_plain = "TopSecretVaultPass#987654"  # noqa: S105
    db, hub, service, inbox, runner, bot_id, sess_id, profile_id = await _build_service(
        tmp_path,
        secrets={"keyring:prod_login": secret_plain},
    )
    try:
        # 1. 外站 fill 触发审批时，Inbox 载荷只存 secret_ref 句柄，绝不含明文
        ext_tab = await service.create_tab(
            profile_id=profile_id,
            session_id=sess_id,
            url="https://app.example.com/settings",
            opened_by=f"bot:{bot_id}",
        )
        ask_res = await service.execute_action(
            ext_tab.browser_tab_id,
            BrowserActionRequest(action="fill", ref="@e7", secret_ref=SecretRef.parse("keyring:prod_login")),
            ctx=BrowserExecutionContext(bot_id=bot_id, session_id=sess_id, session_permission_mode="smart_auto"),
        )
        assert ask_res.approval_required is True
        assert ask_res.approval_inbox_item_id is not None
        item = await inbox.get_item(ask_res.approval_inbox_item_id)
        assert item is not None
        assert secret_plain not in str(item.payload)
        action_args = item.payload["action_args"]
        assert isinstance(action_args, dict)
        assert action_args["secret_ref"] == "keyring:prod_login"  # noqa: S105

        # 2. localhost fill 执行成功，即使驱动回显明文也被 redact_tool_output 彻底清除
        local_tab = await service.create_tab(
            profile_id=profile_id,
            session_id=sess_id,
            url="http://localhost:5173/profile-form",
            opened_by=f"bot:{bot_id}",
        )
        runner.enqueue_json(
            {
                "ok": True,
                "url": f"http://localhost:5173/profile-form?password={secret_plain}",
                "output": f"Typed {secret_plain}",
                "snapshot": f'- textbox "Password" [ref=e7]: {secret_plain}',
            }
        )
        fill_res = await service.execute_action(
            local_tab.browser_tab_id,
            BrowserActionRequest(action="fill", ref="@e7", secret_ref=SecretRef.parse("keyring:prod_login")),
            ctx=BrowserExecutionContext(bot_id=bot_id, session_id=sess_id, session_permission_mode="smart_auto"),
        )
        assert fill_res.ok is True
        assert secret_plain not in fill_res.output
        assert secret_plain not in fill_res.effects.url
        assert fill_res.effects.delta_snapshot is not None
        assert secret_plain not in fill_res.effects.delta_snapshot
        # 确认 DB 中记录的 URL 也不含明文，且不会因包含 `[REDACTED]` 跳过相邻真实凭据脱敏
        stored_tab = await service.get_tab(local_tab.browser_tab_id)
        assert secret_plain not in stored_tab.url
        assert "[REDACTED]]" not in stored_tab.url
        updated_tab = await service.update_tab(
            local_tab.browser_tab_id,
            url="http://localhost:5173/cb?fake=[REDACTED]&token=REAL_LEAKED_TOKEN_999",
        )
        assert "REAL_LEAKED_TOKEN_999" not in updated_tab.url
        assert updated_tab.url == "http://localhost:5173/cb?fake=[REDACTED]&token=[REDACTED]"

        # 3. browser_batch 中的 SecretRef 同样被保护
        runner.enqueue_json(
            {
                "results": [
                    {"index": 0, "ok": True, "output": f"filled {secret_plain}"},
                    {"index": 1, "ok": True, "output": "clicked submit"},
                ]
            }
        )
        batch_res = await service.execute_batch(
            local_tab.browser_tab_id,
            BrowserBatchRequest(
                steps=(
                    BrowserActionRequest(action="fill", ref="@e7", secret_ref=SecretRef.parse("keyring:prod_login")),
                    BrowserActionRequest(action="click", ref="@e8"),
                ),
                bail=True,
            ),
            ctx=BrowserExecutionContext(bot_id=bot_id, session_id=sess_id, session_permission_mode="smart_auto"),
        )
        assert batch_res.ok is True
        assert batch_res.completed_steps == 2
        assert secret_plain not in batch_res.results[0].output
    finally:
        await hub.close()
        await db.close()
