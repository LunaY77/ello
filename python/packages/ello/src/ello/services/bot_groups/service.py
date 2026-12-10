# pyright: strict
"""多 Bot 群聊控制面服务门面：整合持久化仓储、路由解析、受界并发调度与容错降级。"""

from __future__ import annotations

import asyncio
from collections.abc import Sequence

from ello.core.database import Database
from ello.core.errors import InvalidRequestError, ResourceNotFoundError
from ello.core.lifespan import RunTaskRegistry
from ello.core.logging import log
from ello.models import BotRow

from .executor import BotGroupReplyExecutor, BotGroupReplyRequest, make_recent_tuple
from .models import (
    DEFAULT_BOT_GROUP_MESSAGES_LIMIT,
    BotGroupListResponse,
    BotGroupMessageListResponse,
    BotGroupMessageView,
    BotGroupView,
    CreateBotGroupInput,
    SendBotGroupMessageInput,
    SendBotGroupMessageResponse,
    UpdateBotGroupInput,
)
from .repository import BotGroupRepository
from .routing import bot_display_label, resolve_effective_reply_policy, resolve_group_responders

DEFAULT_MAX_CONCURRENT_REPLIES = 4
_MAX_ERROR_MESSAGE_LENGTH = 280


def _sanitize_error_message(exc: Exception) -> str:
    raw = str(exc).strip() or type(exc).__name__
    first_line = raw.splitlines()[0].strip()
    if len(first_line) > _MAX_ERROR_MESSAGE_LENGTH:
        return f"{first_line[: _MAX_ERROR_MESSAGE_LENGTH - 3]}..."
    return first_line


class BotGroupService:
    """多 Bot 群聊主服务：管理群 CRUD、消息持久化、路由解析与有界并发真实 Bot 回复。"""

    def __init__(
        self,
        db: Database,
        *,
        executor: BotGroupReplyExecutor | None = None,
        task_registry: RunTaskRegistry | None = None,
        max_concurrent_replies: int = DEFAULT_MAX_CONCURRENT_REPLIES,
    ) -> None:
        if max_concurrent_replies < 1:
            raise ValueError("max_concurrent_replies must be >= 1")
        self._repo = BotGroupRepository(db)
        self._executor = executor
        self._task_registry = task_registry if task_registry is not None else RunTaskRegistry()
        self._semaphore = asyncio.Semaphore(max_concurrent_replies)
        self._in_flight_tasks: set[asyncio.Task[None]] = set()

    async def list_groups(self) -> BotGroupListResponse:
        """列出全部群聊。"""
        items = await self._repo.list_groups()
        return BotGroupListResponse(items=tuple(items))

    async def create_group(self, payload: CreateBotGroupInput) -> BotGroupView:
        """创建群聊。"""
        return await self._repo.create_group(payload)

    async def get_group(self, group_id: str) -> BotGroupView:
        """读取单个群聊详情。"""
        return await self._repo.get_group(group_id)

    async def update_group(self, group_id: str, payload: UpdateBotGroupInput) -> BotGroupView:
        """更新群名、成员列表、回复策略或静音状态。"""
        return await self._repo.update_group(group_id, payload)

    async def delete_group(self, group_id: str) -> None:
        """删除群聊（级联清成员与消息，绝不删除 Bot 本身）。"""
        await self._repo.delete_group(group_id)

    async def mark_read(self, group_id: str, *, unread: bool = False) -> BotGroupView:
        """标记群聊已读或未读。"""
        return await self._repo.set_unread(group_id, unread=unread)

    async def list_messages(
        self,
        group_id: str,
        *,
        cursor: str | None = None,
        limit: int = DEFAULT_BOT_GROUP_MESSAGES_LIMIT,
    ) -> BotGroupMessageListResponse:
        """按稳定顺序分页读取群消息。"""
        return await self._repo.list_messages(group_id, cursor=cursor, limit=limit)

    async def send_message(
        self,
        group_id: str,
        payload: SendBotGroupMessageInput,
    ) -> SendBotGroupMessageResponse:
        """持久化用户群消息，按优先级解析响应 Bot 并通过受托管任务异步调度真实回复。"""
        content = payload.content.strip()
        if not content:
            raise InvalidRequestError("Message content cannot be blank.")
        sender_name = payload.sender_name.strip() or "You"

        group_row, members, stored_policy = await self._repo.load_group_context(group_id)
        effective_policy = resolve_effective_reply_policy(
            payload.reply_policy if payload.reply_policy is not None else stored_policy,
            members,
        )
        responders, normalized_mentions = resolve_group_responders(
            content=content,
            members=members,
            effective_policy=effective_policy,
            explicit_mentioned_bot_ids=payload.mentioned_bot_ids,
        )

        user_msg = await self._repo.append_message(
            group_id=group_id,
            sender_kind="user",
            sender_bot_id=None,
            sender_name=sender_name,
            content=content,
            reply_policy=effective_policy,
            mentioned_bot_ids=normalized_mentions,
            status="completed",
            mark_read=True,
        )

        dispatched_ids = tuple(bot.id for bot in responders)
        if responders and self._executor is not None:
            recent = await self._repo.list_recent_messages(group_id)
            self._schedule_responder_tasks(
                group_id=group_id,
                group_name=group_row.name,
                all_members=tuple(members),
                responders=responders,
                trigger_message=user_msg,
                recent_messages=recent,
            )

        log.info(
            "群聊用户消息已落盘并完成路由",
            event_name="bot_group_message_accepted",
            group_id=group_id,
            message_id=user_msg.id,
            policy_kind=effective_policy.kind,
            dispatched_count=len(dispatched_ids),
            dispatched_bot_ids=list(dispatched_ids),
        )
        return SendBotGroupMessageResponse(
            message=user_msg,
            effective_reply_policy=effective_policy,
            dispatched_bot_ids=dispatched_ids,
        )

    def _schedule_responder_tasks(
        self,
        *,
        group_id: str,
        group_name: str,
        all_members: tuple[BotRow, ...],
        responders: Sequence[BotRow],
        trigger_message: BotGroupMessageView,
        recent_messages: Sequence[BotGroupMessageView],
    ) -> None:
        recent_snapshot = make_recent_tuple(recent_messages)
        for target_bot in responders:
            request = BotGroupReplyRequest(
                group_id=group_id,
                group_name=group_name,
                target_bot=target_bot,
                all_members=all_members,
                trigger_message=trigger_message,
                recent_messages=recent_snapshot,
            )
            task_name = f"bot-group-reply:{group_id}:{target_bot.id}:{trigger_message.id}"
            # 所有回复协程必须经 task_registry 托管并在 done 回调中摘除 _in_flight_tasks：
            # 1) 保证停机 Step 2 可统一取消并回收全部在途群回复，杜绝游离协程访问已关闭数据库；
            # 2) _in_flight_tasks 仅作观测/等待集合，依赖 done 回调自动释放避免内存累积。
            task = self._task_registry.spawn_background(task_name, self._run_single_bot_reply(request))
            self._in_flight_tasks.add(task)
            task.add_done_callback(self._in_flight_tasks.discard)

    async def _generate_non_empty_reply(
        self,
        executor: BotGroupReplyExecutor,
        request: BotGroupReplyRequest,
    ) -> str:
        # 信号量仅包裹外部 Harness/LLM 回复生成，拿回文本后立刻释放再落盘 SQLite，
        # 避免慢 DB 写回占住群级并发配额。
        async with self._semaphore:
            reply_text = await executor.generate_reply(request)
        cleaned = reply_text.strip()
        if not cleaned:
            raise RuntimeError("Bot returned an empty reply.")
        return cleaned

    async def _run_single_bot_reply(self, request: BotGroupReplyRequest) -> None:
        executor = self._executor
        if executor is None:
            return
        sender_name = bot_display_label(request.target_bot)
        try:
            cleaned = await self._generate_non_empty_reply(executor, request)
            await self._persist_bot_reply_safe(
                request=request,
                sender_name=sender_name,
                content=cleaned,
                status="completed",
                error_message=None,
            )
            log.info(
                "群聊 Bot 回复已持久化",
                event_name="bot_group_reply_completed",
                group_id=request.group_id,
                bot_id=request.target_bot.id,
                bot_handle=request.target_bot.handle,
                trigger_message_id=request.trigger_message.id,
            )
        except asyncio.CancelledError:
            # 停机或显式取消必须向外传播 CancelledError，绝不伪装成失败消息写库。
            log.info(
                "群聊 Bot 回复任务已取消",
                event_name="bot_group_reply_cancelled",
                group_id=request.group_id,
                bot_id=request.target_bot.id,
                trigger_message_id=request.trigger_message.id,
            )
            raise
        except Exception as exc:  # noqa: BLE001  # 单 Bot 失败必须隔离，绝不拖垮同批其他 Bot
            summary = _sanitize_error_message(exc)
            log.warning(
                "群聊 Bot 回复失败，已优雅降级",
                event_name="bot_group_reply_failed",
                group_id=request.group_id,
                bot_id=request.target_bot.id,
                bot_handle=request.target_bot.handle,
                trigger_message_id=request.trigger_message.id,
                error=summary,
            )
            await self._persist_bot_reply_safe(
                request=request,
                sender_name=sender_name,
                content=f"[回复失败] {summary}",
                status="failed",
                error_message=summary,
            )

    async def _persist_bot_reply_safe(
        self,
        *,
        request: BotGroupReplyRequest,
        sender_name: str,
        content: str,
        status: str,
        error_message: str | None,
    ) -> None:
        try:
            await self._repo.append_message(
                group_id=request.group_id,
                sender_kind="bot",
                sender_bot_id=request.target_bot.id,
                sender_name=sender_name,
                content=content,
                status="failed" if status == "failed" else "completed",
                error_message=error_message,
                mark_unread=True,
            )
        except ResourceNotFoundError:
            log.info(
                "群聊在 Bot 回复完成前已被删除，忽略写回",
                event_name="bot_group_reply_dropped_deleted_group",
                group_id=request.group_id,
                bot_id=request.target_bot.id,
            )
        except Exception as exc:  # noqa: BLE001  # 持久化失败记录日志但不向后台任务外泄未处理异常
            log.exception(
                "群聊 Bot 回复落盘失败",
                event_name="bot_group_reply_persist_failed",
                group_id=request.group_id,
                bot_id=request.target_bot.id,
                error=str(exc),
            )

    async def wait_pending_replies(self) -> None:
        """等待当前所有在途群聊回复任务结束（供测试与优雅观测使用）。"""
        pending = list(self._in_flight_tasks)
        if pending:
            await asyncio.gather(*pending, return_exceptions=True)


__all__ = [
    "DEFAULT_MAX_CONCURRENT_REPLIES",
    "BotGroupService",
]
