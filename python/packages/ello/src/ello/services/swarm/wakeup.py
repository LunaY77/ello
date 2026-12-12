# pyright: strict
"""Bot Mailbox 热路径等待、并发槽释放/重获、调度器投递与回复作用域校验辅助模块。"""

from __future__ import annotations

import asyncio
import contextlib
import json
import re
import time
from dataclasses import dataclass

from pydantic import JsonValue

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


_SETTLED_HEADER_RE = re.compile(
    r"^Swarm task '(?P<title>[^']+)' \(task_id=[^,]+, dispatch_id=[^)]+\) settled with status=(?P<status>\S+)\.?\s*"
)


def _format_human_mailbox_event(
    row: BotMessageRow,
    *,
    payload: dict[str, JsonValue],
    rendered_body: str,
    from_name: str,
    to_name: str | None,
) -> dict[str, JsonValue]:
    """构造写入 `.v4.jsonl` `meta.event` 的干净跨 Bot 通信事件，剥离机器命令与冗余 ID。"""
    raw_subject = payload.get("subject") or payload.get("title")
    clean_title = raw_subject.strip() if isinstance(raw_subject, str) and raw_subject.strip() else None

    clean_body = rendered_body.strip()
    settled_match = _SETTLED_HEADER_RE.match(clean_body)
    if settled_match is not None:
        matched_title = settled_match.group("title").strip()
        matched_status = settled_match.group("status").strip()
        if clean_title is None and matched_title:
            clean_title = matched_title
        result_obj = payload.get("result")
        extracted_result = ""
        if isinstance(result_obj, dict):
            for key in ("summary", "message", "note", "notes", "output", "details", "text"):
                val = result_obj.get(key)
                if isinstance(val, str) and val.strip():
                    extracted_result = val.strip()
                    break
            if not extracted_result and result_obj:
                kv = [
                    f"{k}: {v}"
                    for k, v in result_obj.items()
                    if isinstance(v, (str, int, float, bool)) and str(v).strip()
                ]
                extracted_result = "\n".join(kv)
        clean_body = extracted_result or f"{matched_title} ({matched_status})"

    first_line = next((line.strip() for line in clean_body.splitlines() if line.strip()), "")
    summary = clean_title or first_line[:140] or f"{row.kind} from {from_name}"
    if clean_title and first_line and first_line != clean_title and row.kind in {"reply", "status"}:
        summary = f"{clean_title} · {first_line}"[:160]

    event_type: str = row.kind
    if row.kind == "reply" and isinstance(payload.get("task_id"), str):
        event_type = "result"

    task_id = payload.get("task_id") if isinstance(payload.get("task_id"), str) else None
    dispatch_id = row.dispatch_id or (
        payload.get("dispatch_id") if isinstance(payload.get("dispatch_id"), str) else None
    )
    work_item_id = payload.get("work_item_id") if isinstance(payload.get("work_item_id"), str) else None

    event_payload: dict[str, JsonValue] = {
        "event_type": event_type,
        "mail_kind": row.kind,
        "from_bot_id": row.from_bot_id,
        "from_bot_name": from_name,
        "from_session_id": row.from_session_id,
        "origin_bot_handle": from_name,
        "origin_session_id": row.from_session_id,
        "to_bot_id": row.to_bot_id,
        "to_bot_name": to_name or row.to_bot_id,
        "title": clean_title,
        "subject": clean_title,
        "summary": summary,
        "task": clean_body,
        "body": clean_body,
        "task_id": task_id,
        "dispatch_id": dispatch_id,
        "work_item_id": work_item_id,
        "swarm_id": row.swarm_id,
        "message_id": row.id,
    }
    return {
        "id": row.id,
        "kind": "delegation.task",
        "source": "mailbox",
        "external_id": f"bmsg:{row.id}",
        "payload": event_payload,
    }


def format_mailbox_input(
    row: BotMessageRow,
    *,
    from_name: str,
    to_name: str | None = None,
) -> RunInputItem:
    """将持久化邮箱消息格式化为调度器可投递的 `RunInputItem`（同步写入干净 `meta.event`）。"""
    payload = parse_json_object(row.payload_json)
    body_text = payload.get("body") or payload.get("question") or payload.get("text")
    if isinstance(body_text, str) and body_text.strip():
        rendered_body = body_text.strip()
    else:
        rendered_body = json.dumps(payload, ensure_ascii=False)

    header_parts = [
        f"[mail:{row.kind}]",
        f"from={from_name}",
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
        event=_format_human_mailbox_event(
            row,
            payload=payload,
            rendered_body=rendered_body,
            from_name=from_name,
            to_name=to_name,
        ),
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
    from_name = from_bot.name if from_bot is not None else row.from_bot_id
    to_bot = await peers.get_bot(row.to_bot_id)
    to_name = to_bot.name if to_bot is not None else row.to_bot_id
    input_item = format_mailbox_input(row, from_name=from_name, to_name=to_name)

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
