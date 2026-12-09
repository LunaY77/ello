"""多 Bot 群聊持久化、并发容错、REST API 与 SSE 事件端到端测试。"""

from __future__ import annotations

import asyncio
from pathlib import Path

import httpx
import pytest

from ello.api import create_app
from ello.assembly import Paths, build_runtime
from ello.core.database import Database
from ello.core.lifespan import RunTaskRegistry
from ello.services.bot_groups import (
    MAX_GROUP_MEMBERS,
    BotGroupReplyRequest,
    BotGroupService,
    CreateBotGroupInput,
    GroupReplyPolicyAll,
    GroupReplyPolicyBot,
    GroupReplyPolicyMentionedOnly,
    SendBotGroupMessageInput,
    UpdateBotGroupInput,
)
from ello.services.bots.repository import BotRepository
from ello_agent.models import ResolvedModel, StaticResolver


class _FakeReplyExecutor:
    """可控延迟与异常注入的群聊回复执行桩，用于验证受界并发与异常隔离。"""

    def __init__(
        self,
        *,
        fail_handles: set[str] | None = None,
        delay_sec: float = 0.01,
    ) -> None:
        self._fail_handles = fail_handles or set()
        self._delay_sec = delay_sec
        self.calls: list[BotGroupReplyRequest] = []
        self.active = 0
        self.max_active = 0

    async def generate_reply(self, request: BotGroupReplyRequest) -> str:
        self.calls.append(request)
        self.active += 1
        self.max_active = max(self.max_active, self.active)
        try:
            await asyncio.sleep(self._delay_sec)
            if request.target_bot.handle in self._fail_handles:
                raise RuntimeError(f"simulated failure for {request.target_bot.handle}")
            return f"Reply from @{request.target_bot.handle}: ack '{request.trigger_message.content}'"
        finally:
            self.active -= 1


async def test_bot_group_crud_policy_fallback_and_cascade_delete(tmp_path: Path) -> None:
    db = Database(tmp_path)
    await db.init()
    try:
        bot_repo = BotRepository(db)
        lead = await bot_repo.create(handle="lead", display_name="Lead Bot")
        backend = await bot_repo.create(handle="backend", display_name="Backend Bot")
        frontend = await bot_repo.create(handle="frontend", display_name="Frontend Bot")

        service = BotGroupService(db)

        # 建群默认 reply_policy 取首位有效成员
        created = await service.create_group(
            CreateBotGroupInput(name="Core Team", member_bot_ids=(lead.id, backend.id, frontend.id))
        )
        assert created.name == "Core Team"
        assert created.member_bot_ids == (lead.id, backend.id, frontend.id)
        assert created.reply_policy == GroupReplyPolicyBot(bot_id=lead.id)
        assert created.muted is False
        assert created.unread is False
        assert created.last_message is None

        # 移除当前策略指向的 lead -> 自动安全回退到首位有效成员 backend
        updated = await service.update_group(
            created.id,
            UpdateBotGroupInput(remove_bot_ids=(lead.id,), muted=True),
        )
        assert updated.member_bot_ids == (backend.id, frontend.id)
        assert updated.reply_policy == GroupReplyPolicyBot(bot_id=backend.id)
        assert updated.muted is True

        # 禁用当前策略目标 backend 后查询 -> 自动回退到有效成员 frontend
        await bot_repo.update(backend.id, expected_revision=backend.revision, enabled=False)
        fetched = await service.get_group(created.id)
        assert fetched.reply_policy == GroupReplyPolicyBot(bot_id=frontend.id)

        # 禁用全部成员 -> 自动回退到 mentioned_only
        await bot_repo.update(frontend.id, expected_revision=frontend.revision, enabled=False)
        fetched_all_disabled = await service.get_group(created.id)
        assert fetched_all_disabled.reply_policy == GroupReplyPolicyMentionedOnly()

        # 删除群聊仅清理群成员与群消息，绝不删除 Bot 本身
        await service.delete_group(created.id)
        assert (await service.list_groups()).items == ()
        assert await bot_repo.get(lead.id) is not None
        assert await bot_repo.get(backend.id) is not None
        assert await bot_repo.get(frontend.id) is not None
    finally:
        await db.close()


async def test_bounded_concurrency_and_failure_isolation(tmp_path: Path) -> None:
    db = Database(tmp_path)
    await db.init()
    try:
        bot_repo = BotRepository(db)
        bots = [await bot_repo.create(handle=f"bot{i}", display_name=f"Bot {i}") for i in range(4)]

        registry = RunTaskRegistry()
        executor = _FakeReplyExecutor(fail_handles={"bot1"}, delay_sec=0.02)
        service = BotGroupService(
            db,
            executor=executor,
            task_registry=registry,
            max_concurrent_replies=2,
        )

        group = await service.create_group(
            CreateBotGroupInput(
                name="All Hands",
                member_bot_ids=tuple(b.id for b in bots),
                reply_policy=GroupReplyPolicyAll(),
            )
        )

        resp = await service.send_message(
            group.id,
            SendBotGroupMessageInput(content="Report status"),
        )
        assert resp.dispatched_bot_ids == tuple(b.id for b in bots)
        await service.wait_pending_replies()

        # 受界并发信号量生效（上限 2）且 RunTaskRegistry 无游离任务残留
        assert executor.max_active <= 2
        assert registry.active_task_count == 0

        page = await service.list_messages(group.id, limit=20)
        assert len(page.items) == 5  # 1 user + 4 bot replies
        assert page.items[0].sender_kind == "user"

        bot_msgs = [m for m in page.items if m.sender_kind == "bot"]
        succeeded = [m for m in bot_msgs if m.status == "completed"]
        failed = [m for m in bot_msgs if m.status == "failed"]
        assert len(succeeded) == 3
        assert len(failed) == 1
        assert failed[0].sender_bot_id == bots[1].id
        assert failed[0].error_message is not None and "simulated failure" in failed[0].error_message

        # 收到 Bot 回复后群聊自动标记未读，调用 mark_read 清零
        after_reply = await service.get_group(group.id)
        assert after_reply.unread is True
        assert after_reply.last_message is not None
        marked = await service.mark_read(group.id, unread=False)
        assert marked.unread is False
    finally:
        await db.close()


async def test_bot_groups_http_api_and_sse_events(tmp_path: Path) -> None:
    paths = Paths(tmp_path)
    api_key = "test-bot-groups-bearer"
    resolver = StaticResolver(
        ResolvedModel(
            params={"model": "test-model", "base_url": "https://example.invalid/v1"},
            context_window=200_000,
        )
    )
    runtime = build_runtime(paths, resolver=resolver, api_token=api_key, configure_logs=False)
    await runtime.start(start_internal_bridge=False, start_workflows=False, start_connectors=False)
    try:
        # 注入测试执行桩以确定性验证 HTTP + SSE 闭环
        executor = _FakeReplyExecutor(delay_sec=0.01)
        group_service = BotGroupService(
            runtime.db,
            executor=executor,
            task_registry=runtime.lifespan.registry,
        )
        app = create_app(runtime=runtime, token=api_key)
        app.state.bot_group_service = group_service
        # 覆盖 runtime 上挂载的 service 供 deps 优先解析
        object.__setattr__(runtime.modules, "bot_group_service", group_service)

        bot_repo = BotRepository(runtime.db)
        alpha = await bot_repo.create(handle="alpha", display_name="Alpha")
        beta = await bot_repo.create(handle="beta", display_name="Beta")

        headers = {"Authorization": f"Bearer {api_key}"}
        transport = httpx.ASGITransport(app=app)
        async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
            # 1. 创建群聊
            create_res = await client.post(
                "/v1/bot-groups",
                json={"name": "Engineering", "member_bot_ids": [alpha.id, beta.id]},
                headers=headers,
            )
            assert create_res.status_code == 201
            group = create_res.json()
            group_id = group["id"]
            assert group["reply_policy"] == {"kind": "bot", "bot_id": alpha.id}

            # 2. 发送默认单选消息 -> 仅 alpha 响应
            msg1 = await client.post(
                f"/v1/bot-groups/{group_id}/messages",
                json={"content": "Hello default"},
                headers=headers,
            )
            assert msg1.status_code == 201
            assert msg1.json()["dispatched_bot_ids"] == [alpha.id]
            await group_service.wait_pending_replies()

            # 3. 切换策略为 mentioned_only
            patch_res = await client.patch(
                f"/v1/bot-groups/{group_id}",
                json={"reply_policy": {"kind": "mentioned_only"}},
                headers=headers,
            )
            assert patch_res.status_code == 200
            assert patch_res.json()["reply_policy"] == {"kind": "mentioned_only"}

            # 4. mentioned_only 下无提及 -> 静默不触发
            msg2 = await client.post(
                f"/v1/bot-groups/{group_id}/messages",
                json={"content": "Quiet note"},
                headers=headers,
            )
            assert msg2.status_code == 201
            assert msg2.json()["dispatched_bot_ids"] == []

            # 5. mentioned_only 下 @beta 显式提及 -> 仅 beta 响应
            msg3 = await client.post(
                f"/v1/bot-groups/{group_id}/messages",
                json={"content": "Ping @beta please"},
                headers=headers,
            )
            assert msg3.status_code == 201
            assert msg3.json()["dispatched_bot_ids"] == [beta.id]
            await group_service.wait_pending_replies()

            # 6. 分页读取消息（共 3 user + 2 bot = 5 条）
            page1 = await client.get(
                f"/v1/bot-groups/{group_id}/messages",
                params={"limit": 3},
                headers=headers,
            )
            assert page1.status_code == 200
            p1_body = page1.json()
            assert len(p1_body["items"]) == 3
            assert p1_body["has_more"] is True
            assert p1_body["next_cursor"] is not None

            page2 = await client.get(
                f"/v1/bot-groups/{group_id}/messages",
                params={"limit": 3, "cursor": p1_body["next_cursor"]},
                headers=headers,
            )
            assert page2.status_code == 200
            p2_body = page2.json()
            assert len(p2_body["items"]) == 2
            assert p2_body["has_more"] is False

            # 7. 标记已读
            read_res = await client.post(f"/v1/bot-groups/{group_id}/read", headers=headers)
            assert read_res.status_code == 200
            assert read_res.json()["unread"] is False

            # 8. 核验实时增量事件总线已广播 bot_group.* 与 bot_group.message.created
            await asyncio.sleep(0.05)
            changes_res = await client.get("/v1/events/changes", params={"after": 0, "limit": 200}, headers=headers)
            assert changes_res.status_code == 200
            entities = {(item["entity"], item["action"]) for item in changes_res.json()["items"]}
            assert ("bot_group", "created") in entities
            assert ("bot_group", "updated") in entities
            assert ("bot_group_message", "created") in entities

            # 9. 删除群聊返回 204
            del_res = await client.delete(f"/v1/bot-groups/{group_id}", headers=headers)
            assert del_res.status_code == 204
            missing_res = await client.get(f"/v1/bot-groups/{group_id}", headers=headers)
            assert missing_res.status_code == 404
    finally:
        await runtime.close()


async def test_bot_group_invalid_inputs_rejected(tmp_path: Path) -> None:
    db = Database(tmp_path)
    await db.init()
    try:
        bot_repo = BotRepository(db)
        alpha = await bot_repo.create(handle="alpha", display_name="Alpha")
        beta = await bot_repo.create(handle="beta", display_name="Beta")
        service = BotGroupService(db)

        # 不存在的 bot_id -> 404 ResourceNotFoundError
        with pytest.raises(Exception) as exc_info:
            await service.create_group(CreateBotGroupInput(name="Bad", member_bot_ids=("bot_nonexistent",)))
        assert getattr(exc_info.value, "http_status", None) == 404

        # reply_policy.bot_id 不在成员中 -> 400 InvalidRequestError
        with pytest.raises(Exception) as exc_info2:
            await service.create_group(
                CreateBotGroupInput(
                    name="Bad Policy",
                    member_bot_ids=(alpha.id,),
                    reply_policy=GroupReplyPolicyBot(bot_id=beta.id),
                )
            )
        assert getattr(exc_info2.value, "http_status", None) == 400
    finally:
        await db.close()


async def test_hard_delete_policy_target_bot_falls_back_to_next_active_member(tmp_path: Path) -> None:
    db = Database(tmp_path)
    await db.init()
    try:
        bot_repo = BotRepository(db)
        lead = await bot_repo.create(handle="lead", display_name="Lead")
        backend = await bot_repo.create(handle="backend", display_name="Backend")
        service = BotGroupService(db)

        group = await service.create_group(
            CreateBotGroupInput(name="Fallback Squad", member_bot_ids=(lead.id, backend.id))
        )
        assert group.reply_policy == GroupReplyPolicyBot(bot_id=lead.id)

        # 硬删策略目标 Bot（触发 ON DELETE SET NULL -> reply_policy_bot_id=NULL & 级联移出成员）
        await bot_repo.delete_hard(lead.id)

        reloaded = await service.get_group(group.id)
        assert reloaded.member_bot_ids == (backend.id,)
        assert reloaded.reply_policy == GroupReplyPolicyBot(bot_id=backend.id)

        # 再硬删最后一位成员 -> 回退 mentioned_only
        await bot_repo.delete_hard(backend.id)
        empty_group = await service.get_group(group.id)
        assert empty_group.member_bot_ids == ()
        assert empty_group.reply_policy == GroupReplyPolicyMentionedOnly()
    finally:
        await db.close()


async def test_patch_incremental_members_max_limit_and_existing_archived_member(tmp_path: Path) -> None:
    db = Database(tmp_path)
    await db.init()
    try:
        bot_repo = BotRepository(db)
        archived_member = await bot_repo.create(handle="old-member", display_name="Old Member")
        active_member = await bot_repo.create(handle="active-member", display_name="Active Member")
        new_member = await bot_repo.create(handle="new-member", display_name="New Member")
        other_archived = await bot_repo.create(handle="other-archived", display_name="Other Archived")
        service = BotGroupService(db)

        group = await service.create_group(
            CreateBotGroupInput(name="Archive Test", member_bot_ids=(archived_member.id, active_member.id))
        )
        # 软归档既有群成员与外部 Bot
        await bot_repo.archive(archived_member.id, expected_revision=archived_member.revision)
        await bot_repo.archive(other_archived.id, expected_revision=other_archived.revision)

        # 既有归档成员仍在群内时，增量添加新活跃成员不被阻断
        updated = await service.update_group(
            group.id,
            UpdateBotGroupInput(add_bot_ids=(new_member.id,)),
        )
        assert updated.member_bot_ids == (archived_member.id, active_member.id, new_member.id)
        assert updated.reply_policy == GroupReplyPolicyBot(bot_id=active_member.id)

        # 试图新增外部已归档 Bot 仍被 404 拒绝
        with pytest.raises(Exception) as exc_archived:
            await service.update_group(
                group.id,
                UpdateBotGroupInput(add_bot_ids=(other_archived.id,)),
            )
        assert getattr(exc_archived.value, "http_status", None) == 404

        # 增量添加导致总数超过 MAX_GROUP_MEMBERS -> 400 InvalidRequestError
        extra_bots = [
            await bot_repo.create(handle=f"bulk-{idx}", display_name=f"Bulk {idx}") for idx in range(MAX_GROUP_MEMBERS)
        ]
        with pytest.raises(Exception) as exc_limit:
            await service.update_group(
                group.id,
                UpdateBotGroupInput(add_bot_ids=tuple(b.id for b in extra_bots)),
            )
        assert getattr(exc_limit.value, "http_status", None) == 400
    finally:
        await db.close()
