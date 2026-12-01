"""把 QQ 私聊消息写入当前会话，并将投递与接收登记到 Ello 服务。"""

from __future__ import annotations

import asyncio
import re
from datetime import tzinfo
from typing import Any

from loguru import logger

from ello.connectors import DeliveryError
from ello.core.connectors import QQConfig
from ello.repositories import ApprovalRepository, EventRepository, OutboxRepository
from ello.services.inbox import Inbox
from ello.services.outbox import Outbox
from ello.services.permissions import AlreadyAnswered, Approvals

from .client import OneBotClient, resolve_ws_mode_status
from .parser import ParsedQQMessage, admitted, extract_message, hashed_ignore_log

_APPROVAL_RE = re.compile(r"(同意|允许|拒绝)(?:\s*[#＃]?(\d+))?[。.!！]?")


class QQSource:
    """QQ OneBot v11 入站连接器：维护 WS 生命周期并分派私聊消息与审批批复。"""

    name = "qq"

    def __init__(
        self,
        config: QQConfig,
        client: OneBotClient,
        outbox: Outbox,
        zone: tzinfo,
        approvals: Approvals,
    ) -> None:
        self.config = config
        self.client = client
        self.outbox = outbox
        self.zone = zone
        self.approvals = approvals

    @property
    def connected(self) -> bool:
        """当前 QQ WebSocket 是否在线。"""
        return self.client.connected

    def health(self) -> dict[str, Any]:
        """返回 QQ 连接器健康状态。"""
        if not self.config.enabled:
            return {"enabled": False, "connected": False, "error": None}
        error = None if self.connected else resolve_ws_mode_status(self.client, self.config.mode)
        return {"enabled": True, "connected": self.connected, "error": error}

    async def _consume(self, inbox: Inbox) -> None:
        while True:
            event = await self.client.inbound_queue.get()
            try:
                await self.receive(inbox, event)
            except asyncio.CancelledError:
                raise
            except (OSError, ValueError, RuntimeError, LookupError) as exc:
                logger.exception("QQ 入站消息处理异常: {}", exc)
            finally:
                self.client.inbound_queue.task_done()

    async def run(self, inbox: Inbox) -> None:
        """运行 QQ 入站连接器直到服务关闭。"""
        try:
            if not self.client.credentials.ready:
                logger.warning("QQ 连接器缺少凭据 ({})，暂停建连与投递", ", ".join(self.client.credentials.missing))
                await asyncio.Future()
            logger.info("启动 QQ 连接器 mode={}", self.config.mode)
            if self.config.mode == "forward":
                async with asyncio.TaskGroup() as tg:
                    tg.create_task(self.client.run_forward())
                    tg.create_task(self._consume(inbox))
            else:
                await self._consume(inbox)
        finally:
            await self.client.aclose()

    async def _approval_answer(
        self,
        inbox: Inbox,
        match: re.Match[str],
        mid: str,
        answer_mid: str,
        notice_key: str,
    ) -> bool:
        db = inbox.db
        approvals = ApprovalRepository(db)

        async def notice(reason: str) -> None:
            await self.outbox.put(
                session_id=await inbox.current("qq"),
                run_id=None,
                channel="qq",
                kind="notice",
                reply_to=mid,
                text=reason,
                idem_key=notice_key,
                not_before=db.now(),
            )

        if match[2] is None:
            pending = await approvals.list_pending()
            if not pending:
                return False
            if len(pending) > 1:
                choices = "\n".join(f"#{row.id}：{row.summary[:40]}" for row in pending)
                await notice(f"有多个待审批请求，请带编号批复（如「拒绝 {pending[0].id}」）：\n{choices}")
                return True
            aid = pending[0].id
        else:
            digits = match[2].lstrip("0") or "0"
            if len(digits) > 19 or int(digits) > 2**63 - 1:
                await notice("审批编号不存在。")
                return True
            aid = int(digits)
        try:
            await self.approvals.answer(aid, match[1] != "拒绝", "qq", message_id=answer_mid)
        except KeyError:
            await notice("审批编号不存在。")
        except AlreadyAnswered:
            await notice("这条审批已处理。")
        return True

    async def _ack_emoji(self, mid: str) -> None:
        if not self.config.reaction_emoji_id or not self.client.connected:
            return
        try:
            msg_id: int | str = int(mid) if mid.isdigit() else mid
            await self.client.call_action(
                "set_msg_emoji_like",
                {"message_id": msg_id, "emoji_id": self.config.reaction_emoji_id},
            )
        except (DeliveryError, OSError, ValueError) as exc:
            logger.warning("QQ 表情回应失败 (mid={}): {}", mid, exc)

    async def _enqueue_message(
        self,
        inbox: Inbox,
        events_repo: EventRepository,
        outbox_repo: OutboxRepository,
        mid: str,
        parsed: ParsedQQMessage,
    ) -> None:
        command = parsed.text.strip() == "/new"
        sid = await inbox.current("qq", new=command)
        if command:
            eid = await inbox.write("qq", mid, "owner.command", sid, {"channel": "qq", "command": "new"})
            if eid is not None:
                await events_repo.mark_done(eid)
            await self.outbox.put(
                session_id=sid,
                run_id=None,
                channel="qq",
                kind="notice",
                reply_to=mid,
                text="已开始新会话。",
                idem_key=f"notice:event:{eid}",
            )
            logger.info("QQ 新开会话 mid={} session_id={}", mid, sid)
            return

        carried = await outbox_repo.claim_carried_proactive(sid, parsed.quoted, channel="qq")
        await inbox.write(
            "qq",
            mid,
            "owner.message",
            sid,
            {
                "channel": "qq",
                "text": parsed.text,
                "files": parsed.files,
                "images": parsed.images,
                "reply_to": mid,
                "quoted": parsed.quoted,
                "carried": carried,
            },
        )
        logger.debug(
            "QQ 私聊入队 mid={} session_id={} images={} files={}",
            mid,
            sid,
            len(parsed.images),
            len(parsed.files),
        )

    async def receive(self, inbox: Inbox, event: dict[str, Any]) -> None:
        """处理单条 QQ 私聊入站消息，幂等落盘附件并写入事件或审批批复。"""
        if not admitted(event, self.client.credentials.owners):
            hashed_ignore_log(event)
            return
        mid_raw = event.get("message_id")
        if isinstance(mid_raw, bool) or not isinstance(mid_raw, (int, str)) or not str(mid_raw):
            logger.warning("QQ 消息缺少合法 message_id，已跳过")
            return
        mid = str(mid_raw)
        uid_raw = event.get("user_id")
        if not isinstance(uid_raw, bool) and isinstance(uid_raw, (int, str)) and str(uid_raw).isdigit():
            self.client.remember_sender(mid, int(uid_raw))

        db = inbox.db
        events_repo = EventRepository(db)
        outbox_repo = OutboxRepository(db)
        notice_key = f"notice:approval-answer:qq:{mid}"
        answer_mid = f"qq:{mid}"
        if await events_repo.has_connector_duplicate("qq", mid, notice_key, answer_mid=answer_mid):
            return

        stamp = db.clock().astimezone(self.zone).strftime("%Y%m%d-%H%M%S")
        parsed = await extract_message(event, self.client, db.home, stamp, self.zone, self.config)

        async with db.uow():
            match = _APPROVAL_RE.fullmatch(parsed.text.strip())
            if not (match and await self._approval_answer(inbox, match, mid, answer_mid, notice_key)):
                await self._enqueue_message(inbox, events_repo, outbox_repo, mid, parsed)
        await self._ack_emoji(mid)
