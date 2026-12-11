# pyright: strict
"""Bot Mailbox 热路径等待、并发槽释放/重获、调度器投递与回复作用域校验辅助模块。"""

from __future__ import annotations

import asyncio
import contextlib
import json
import time
from dataclasses import dataclass

from ello.core.errors import ServerDrainingError
from ello.core.logging import log
from ello.models import BotMessageRow
from ello.services.realtime.hub import RealtimeHub
from ello.services.runs import RunInputItem, RunScheduler

from .errors import SwarmScopeError
from .events import publish_message_event
from .message_repository import BotMessageRepository, SwarmPeerDirectory
from .models import MailAskResult, parse_json_object, row_to_message_view


@dataclass(slots=True)
class PeerWaiter:
    """热路径对等提问挂起等待器。"""

    question_msg_id: str
    swarm_id: str
    caller_session_id: str
    caller_run_id: str | None
    future: asyncio.Future[BotMessageRow]
    created_mono: float


def format_mailbox_input(row: BotMessageRow, *, from_handle: str) -> RunInputItem:
    """将持久化邮箱消息格式化为调度器可投递的 `RunInputItem`。"""
    payload = parse_json_object(row.payload_json)
    body_text = payload.get("body") or payload.get("question") or payload.get("text")
    if isinstance(body_text, str) and body_text.strip():
        rendered_body = body_text.strip()
    else:
        rendered_body = json.dumps(payload, ensure_ascii=False)

    header_parts = [
        f"[mail:{row.kind}]",
        f"from=@{from_handle}",
        f"msg_id={row.id}",
        f"swarm_id={row.swarm_id}",
    ]
    if row.thread_id:
        header_parts.append(f"thread_id={row.thread_id}")
    if row.reply_to_msg_id:
        header_parts.append(f"reply_to={row.reply_to_msg_id}")
    if row.dispatch_id:
        header_parts.append(f"dispatch_id={row.dispatch_id}")

    prompt_lines = [" ".join(header_parts), rendered_body]
    if row.kind == "question":
        prompt_lines.append(f"Reply using: ello mail reply --to-msg {row.id} --body '<answer>' --json")

    return RunInputItem(
        input_id=f"bmsg:{row.id}",
        text="\n".join(prompt_lines),
        source_kind="mailbox",
    )


def verify_reply_scope(
    original: BotMessageRow,
    *,
    from_bot_id: str,
    from_session_id: str,
    expected_swarm_id: str | None,
) -> None:
    """校验回复发送者是原消息合法的收件 Bot 与目标会话。"""
    if expected_swarm_id is not None and original.swarm_id != expected_swarm_id:
        raise SwarmScopeError(
            f"Message '{original.id}' belongs to swarm '{original.swarm_id}', not '{expected_swarm_id}'.",
            details={"message_id": original.id, "message_swarm_id": original.swarm_id},
        )
    if original.to_bot_id != from_bot_id:
        raise SwarmScopeError(
            f"Bot '{from_bot_id}' is not the recipient of message '{original.id}'.",
            details={"message_id": original.id, "from_bot_id": from_bot_id, "to_bot_id": original.to_bot_id},
        )
    if original.to_session_id is not None and original.to_session_id != from_session_id:
        raise SwarmScopeError(
            f"Session '{from_session_id}' is not the recipient session of message '{original.id}'.",
            details={
                "message_id": original.id,
                "from_session_id": from_session_id,
                "to_session_id": original.to_session_id,
            },
        )


async def deliver_mailbox_via_scheduler(
    row: BotMessageRow,
    *,
    peers: SwarmPeerDirectory,
    scheduler: RunScheduler,
    msg_repo: BotMessageRepository,
) -> tuple[str | None, str | None, str | None, BotMessageRow]:
    """将持久化消息投递到目标会话调度队列并标记为 `delivered`。"""
    target_session_id = row.to_session_id
    if target_session_id is None:
        return None, None, None, row

    # 投递前先原子查重占位 mailbox_deliveries，防止并发或重启重试重复触发 submit_message
    claimed = await msg_repo.claim_delivery(
        session_id=target_session_id,
        message_id=row.id,
        operation_id=f"claiming:{row.id}",
    )
    if not claimed:
        log.info(
            "邮箱消息已存在幂等投递记录，跳过重复唤醒",
            event_name="mailbox_delivery_already_claimed",
            msg_id=row.id,
            target_session_id=target_session_id,
        )
        return target_session_id, None, "already_delivered", row

    from_bot = await peers.get_bot(row.from_bot_id)
    from_handle = from_bot.handle if from_bot is not None else row.from_bot_id
    input_item = format_mailbox_input(row, from_handle=from_handle)

    try:
        submission = await scheduler.submit_message(
            target_session_id,
            input_item,
            delivery_mode="auto",
            trigger_kind="mailbox_wake",
            traceparent=row.traceparent,
            tracestate=row.tracestate,
            swarm_id=row.swarm_id,
            dispatch_id=row.dispatch_id,
        )
    except ServerDrainingError:
        await msg_repo.release_delivery(session_id=target_session_id, message_id=row.id)
        log.warning(
            "服务排水中，邮箱消息暂留 SQLite pending 等待下次恢复",
            event_name="mailbox_delivery_deferred_draining",
            msg_id=row.id,
        )
        return None, None, "deferred_draining", row
    except BaseException:
        await msg_repo.release_delivery(session_id=target_session_id, message_id=row.id)
        raise

    operation_id = (
        (submission.queue_item_id or row.id)
        if submission.disposition == "queued"
        else (submission.run_id or submission.queue_item_id or row.id)
    )
    await msg_repo.update_delivery_operation(
        session_id=target_session_id,
        message_id=row.id,
        operation_id=operation_id,
    )
    delivered_rows = await msg_repo.mark_delivered([row.id])
    updated_row = delivered_rows[0] if delivered_rows else row
    return target_session_id, submission.run_id, submission.disposition, updated_row


async def release_peer_slot_if_active(
    scheduler: RunScheduler,
    question_row: BotMessageRow,
    waiter: PeerWaiter,
) -> bool:
    """若调用者 Run 处于活跃运行态则释放其 LLM 并发槽进入 `waiting_for_peer`。"""
    # 若对等回复在投递返回前已率先完成（waiter.future.done()），直接跳过释放/重获槽位，
    # 避免无意义的槽位抖动和短暂排队饥饿。
    run_id = waiter.caller_run_id
    if waiter.future.done() or run_id is None or not scheduler.is_run_active(run_id):
        return False
    scheduler.record_mailbox_event(
        run_id,
        "waiting",
        mailbox_id=question_row.id,
        sender=question_row.to_bot_id,
        attributes={"ello.swarm_id": question_row.swarm_id},
    )
    await scheduler.release_llm_slot(
        run_id,
        status="waiting_for_peer",
        event_id=question_row.id,
        sender=question_row.to_bot_id,
    )
    return True


async def reacquire_peer_slot_if_released(
    scheduler: RunScheduler,
    *,
    question_row: BotMessageRow,
    run_id: str | None,
    slot_released: bool,
    resumed_sender: str | None,
    resumed_count: int,
    wait_started: float,
) -> None:
    """若先前释放了 LLM 并发槽且 Run 仍活跃，则屏蔽取消保护地重新申请并发槽。"""
    if not slot_released or run_id is None or not scheduler.is_run_active(run_id):
        return
    scheduler.record_mailbox_event(
        run_id,
        "resumed",
        mailbox_id=question_row.id,
        sender=resumed_sender,
        message_count=resumed_count,
        wait_ms=(time.monotonic() - wait_started) * 1000.0,
        attributes={"ello.swarm_id": question_row.swarm_id},
    )
    # 使用 shield 保护重获 LLM 槽，确保热路径超时或外部取消退出时仍把 Run 状态从
    # waiting_for_peer 恢复一致；若 Run 自身正在关闭，reacquire_llm_slot 内部会主动归还槽位并抛 CancelledError。
    with contextlib.suppress(asyncio.CancelledError):
        await asyncio.shield(
            scheduler.reacquire_llm_slot(
                run_id,
                event_id=question_row.id,
                message_count=resumed_count,
            )
        )


async def await_hot_peer_reply(
    *,
    scheduler: RunScheduler,
    realtime: RealtimeHub,
    msg_repo: BotMessageRepository,
    question_row: BotMessageRow,
    waiter: PeerWaiter,
    effective_timeout: float,
) -> MailAskResult:
    """释放 LLM 并发槽并挂起等待热路径回复，超时或取消时安全降级为冷路径。"""
    run_id = waiter.caller_run_id
    wait_started = time.monotonic()
    slot_released = await release_peer_slot_if_active(scheduler, question_row, waiter)

    resumed_sender: str | None = None
    resumed_count = 0
    try:
        reply_row = await asyncio.wait_for(waiter.future, timeout=effective_timeout)
        resumed_sender = reply_row.from_bot_id
        resumed_count = 1
    except TimeoutError:
        log.info(
            "Bot Mailbox 热路径等待超时，降级冷路径持久化等待",
            event_name="mailbox_hot_wait_timeout",
            question_msg_id=question_row.id,
            caller_run_id=run_id,
            timeout_seconds=effective_timeout,
        )
        return MailAskResult(
            message=row_to_message_view(question_row, redactor=realtime.redactor),
            status="timeout",
            reply=None,
            wake_mode="cold_fallback",
        )
    except asyncio.CancelledError:
        log.info(
            "Bot Mailbox 热路径等待被取消",
            event_name="mailbox_hot_wait_cancelled",
            question_msg_id=question_row.id,
            caller_run_id=run_id,
        )
        return MailAskResult(
            message=row_to_message_view(question_row, redactor=realtime.redactor),
            status="cancelled",
            reply=None,
            wake_mode="cold_fallback",
        )
    finally:
        await reacquire_peer_slot_if_released(
            scheduler,
            question_row=question_row,
            run_id=run_id,
            slot_released=slot_released,
            resumed_sender=resumed_sender,
            resumed_count=resumed_count,
            wait_started=wait_started,
        )

    consumed_list = await msg_repo.mark_consumed([reply_row.id])
    final_reply = consumed_list[0] if consumed_list else reply_row
    publish_message_event(realtime, final_reply, created=False)
    return MailAskResult(
        message=row_to_message_view(question_row, redactor=realtime.redactor),
        status="replied",
        reply=row_to_message_view(final_reply, redactor=realtime.redactor),
        wake_mode="hot",
    )


__all__ = [
    "PeerWaiter",
    "await_hot_peer_reply",
    "deliver_mailbox_via_scheduler",
    "format_mailbox_input",
    "reacquire_peer_slot_if_released",
    "release_peer_slot_if_active",
    "verify_reply_scope",
]
