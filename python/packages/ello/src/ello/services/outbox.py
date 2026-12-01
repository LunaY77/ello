"""逐片确认、按渠道去重窗口重试投递。"""

import asyncio
import contextlib
import json
from datetime import UTC, datetime, time, timedelta
from typing import Any
from zoneinfo import ZoneInfo

from loguru import logger

from ello.connectors import AppSender, ConnectorSender, Delivery, DeliveryError, split_paragraphs
from ello.core.settings import OutboxConfig, QuietHours
from ello.db import Database, utc
from ello.repositories import ApprovalRepository, EventRepository, OutboxRepository, RunRepository


class Outbox:
    """持久化待发送队列：支持免打扰时段顺延、分片投递与退避重试。"""

    def __init__(
        self,
        db: Database,
        config: OutboxConfig,
        quiet: QuietHours,
        zone: ZoneInfo,
        proactive_targets: tuple[str, ...] = (),
    ) -> None:
        self.quiet, self.zone = quiet, zone
        self.db, self.config = db, config
        self.proactive_targets = proactive_targets
        self.outbox_repo = OutboxRepository(db)
        self.runs = RunRepository(db)
        self.events = EventRepository(db)
        self.approvals = ApprovalRepository(db)
        self.senders: dict[str, ConnectorSender] = {"app": AppSender()}
        self.paused: set[str] = set()
        self._warned: set[str] = set()
        self.wake = asyncio.Event()

    def _pick_channel(self, candidates: tuple[str, ...], *, active_only: bool) -> str | None:
        for channel in candidates:
            if channel in self.senders and channel not in self.paused:
                return channel
        if active_only:
            return None
        for channel in candidates:
            if channel in self.senders:
                return channel
        return None

    def default_channel(self, *, active_only: bool = False, preferred: str | None = None) -> str:
        """选择默认外发渠道：优先匹配近期外部渠道或 proactive_targets，否则退回可用外部渠道或 app。"""
        if preferred and preferred != "app":
            picked = self._pick_channel((preferred,), active_only=active_only)
            if picked is not None:
                return picked
        if self.proactive_targets:
            picked = self._pick_channel(self.proactive_targets, active_only=active_only)
            if picked is not None:
                return picked
        external = tuple(ch for ch in self.senders if ch != "app")
        return self._pick_channel(external, active_only=active_only) or "app"

    def _check_channel(self, channel: str) -> None:
        if (channel not in self.senders or channel in self.paused) and channel not in self._warned:
            self._warned.add(channel)
            logger.warning("渠道 {} 暂不可用，待投递消息保留在待发送队列", channel)

    def quiet_until(self, now: datetime) -> datetime | None:
        """若当前处于免打扰时段，返回结束时刻（本地时区）；否则返回 None。"""
        local = now.astimezone(self.zone)
        hhmm = local.strftime("%H:%M")
        start, end = self.quiet.start, self.quiet.end
        active = start <= hhmm < end if start <= end else hhmm >= start or hhmm < end
        if not self.quiet.enabled or not active:
            return None
        day = local.date() + timedelta(days=hhmm >= end)
        until = datetime.combine(day, time.fromisoformat(end), self.zone)
        if until.astimezone(UTC) <= now:
            until = until.replace(fold=1)
        return until.astimezone(UTC).astimezone(self.zone)

    async def attended(self, run_id: str) -> bool:
        """判断任务是否有用户消息等待。"""
        row = await self.runs.get(run_id)
        if row is None:
            raise ValueError("任务不存在")
        return bool(row.attended)

    async def send_message(self, run_id: str, call_id: str, text: str) -> dict[str, Any]:
        """由主助手 send_message 工具调用，幂等写入普通或主动外发消息。"""
        if not text.strip() or len(text) > 8000:
            raise ValueError("消息须为 1 到 8000 字符")
        key = f"run:{run_id}:send:{call_id}"
        async with self.db.uow():
            existing = await self.outbox_repo.get_by_idem_key(key)
            if existing is not None:
                deferred = existing.kind == "proactive" and existing.not_before > existing.created_at
                until = datetime.fromisoformat(existing.not_before).astimezone(self.zone) if deferred else None
                return {
                    "outbox_id": existing.id,
                    "channel": existing.channel,
                    "deferred_until": until.isoformat() if until else None,
                }
            sid = await self.approvals.can_send_message(run_id, call_id)
            if sid is None:
                raise ValueError("只有主助手任务或它已批准的调用能发消息")
            if await self.outbox_repo.count_sends_for_run(run_id) >= self.config.max_sends_per_run:
                raise ValueError("本次任务发消息数已达上限")
            channel, reply_to, kind = self.default_channel(), None, "proactive"
            now = self.db.clock()
            until: datetime | None = None
            if await self.attended(run_id):
                source = await self.events.last_owner_message(run_id)
                if source is None:
                    source = await self.events.last_owner_message_for_session(sid)
                if source is not None:
                    channel = source.source
                    reply_to = json.loads(source.payload).get("reply_to")
                    kind = "message"
            else:
                last_source = await self.events.last_owner_message_for_session(sid)
                if last_source is not None:
                    channel = self.default_channel(preferred=last_source.source)
                until = self.quiet_until(now)
            oid = await self.put(
                session_id=sid,
                run_id=run_id,
                channel=channel,
                reply_to=reply_to,
                kind=kind,
                text=text,
                idem_key=key,
                not_before=utc(until or now),
            )
            return {
                "outbox_id": oid,
                "channel": channel,
                "deferred_until": until.isoformat() if until else None,
            }

    async def put(
        self,
        *,
        session_id: str,
        run_id: str | None,
        channel: str,
        kind: str,
        text: str,
        idem_key: str,
        reply_to: str | None = None,
        not_before: str | None = None,
    ) -> int:
        """幂等入库一条外发消息并按渠道规则拆分分片。"""
        async with self.db.uow():
            now = self.db.clock()
            due = not_before or utc(now)
            if not_before is None and kind not in ("reply", "message"):
                if run_id:
                    unattended = not await self.attended(run_id)
                elif kind == "notice" and idem_key.startswith("notice:event:"):
                    eid_raw = idem_key.removeprefix("notice:event:")
                    unattended = not (eid_raw.isdigit() and await self.events.has_owner_event(int(eid_raw)))
                else:
                    unattended = kind in ("proactive", "notice")
                if unattended and (until := self.quiet_until(now)):
                    due = utc(until)
            existing = await self.outbox_repo.get_by_idem_key(idem_key)
            if existing is not None:
                return existing.id
            self._check_channel(channel)
            sender = self.senders.get(channel)
            parts = sender.split(text) if sender else split_paragraphs(text)
            if not parts:
                raise ValueError("消息不能没有分片")
            oid = await self.outbox_repo.insert_idempotent(
                session_id=session_id,
                run_id=run_id,
                channel=channel,
                kind=kind,
                text=text,
                idem_key=idem_key,
                reply_to=reply_to,
                not_before=due,
                parts=parts,
            )
            self.wake.set()
            return oid

    async def resolve(self, oid: int, mark_sent: bool) -> bool:
        """人工裁决处于 uncertain 状态的发件记录。"""
        updated, pending, channel = await self.outbox_repo.resolve_uncertain(oid, mark_sent=mark_sent)
        if not updated:
            return False
        if pending and channel:
            self._check_channel(channel)
        self.wake.set()
        return True

    async def tick(self) -> bool:
        """尝试投递最早一条到期发件的下一个未发送分片。"""
        available = self.senders.keys() - self.paused
        async with self.db.uow():
            due_pair = await self.outbox_repo.next_due(available, self.db.now())
            if due_pair is None:
                return False
            row, part_row = due_pair
            oid = row.id
            part = part_row.part
            prior = part_row.status == "sending"
            sender = self.senders[row.channel]
            window = sender.dedupe_window
            if (
                prior
                and window is not None
                and part_row.sending_at is not None
                and self.db.clock() - datetime.fromisoformat(part_row.sending_at) > window
            ):
                await self.outbox_repo.mark_part_uncertain(oid, part)
                return True
            await self.outbox_repo.mark_part_sending(oid, part)

        key = row.idem_key + (f"#{part}" if part else "")
        delivery = Delivery(oid, part, key, row.session_id, row.kind, part_row.text, row.reply_to)
        try:
            external = await sender.send(delivery)
        except Exception as exc:  # 渠道发送失败统一转换为重试/uncertain 状态
            error = exc if isinstance(exc, DeliveryError) else DeliveryError("unknown")
            uncertain = prior or error.outcome == "unknown"
            attempts = row.attempts + 1
            terminal = attempts >= self.config.max_attempts or (error.outcome == "rejected" and not error.retryable)
            part_status = (
                ("uncertain" if uncertain else "failed") if terminal else ("sending" if uncertain else "pending")
            )
            delays = self.config.backoff_seconds
            due = utc(self.db.clock() + timedelta(seconds=delays[min(attempts, len(delays)) - 1]))
            logger.warning(
                "发件投递失败 outbox_id={} part={} channel={} session_id={} attempts={} status={} outcome={}",
                oid,
                part,
                row.channel,
                row.session_id,
                attempts,
                part_status,
                error.outcome,
            )
            overall = {"uncertain": "uncertain", "failed": "dead"}.get(part_status, "pending")
            await self.outbox_repo.mark_part_failed(
                oid,
                part,
                part_status=part_status,
                overall_status=overall,
                attempts=attempts,
                next_attempt_at=due,
                error=error.outcome,
            )
        else:
            logger.info(
                "发件投递成功 outbox_id={} part={} channel={} session_id={}",
                oid,
                part,
                row.channel,
                row.session_id,
            )
            await self.outbox_repo.mark_part_sent(oid, part, external)
        return True

    async def run(self) -> None:
        """待发送队列常驻投递循环。"""
        for channel in await self.outbox_repo.list_pending_channels():
            self._check_channel(channel)
        while True:
            self.wake.clear()
            if not await self.tick():
                with contextlib.suppress(TimeoutError):
                    await asyncio.wait_for(self.wake.wait(), 1)
