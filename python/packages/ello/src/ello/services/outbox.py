"""逐片确认、按渠道去重窗口重试投递。"""

import asyncio
import json
from datetime import UTC, datetime, time, timedelta
from zoneinfo import ZoneInfo

from loguru import logger

from ello.channels import AppSender, ChannelSender, Delivery, DeliveryError, split_paragraphs
from ello.core.settings import OutboxConfig, QuietHours
from ello.db import Database, utc


class Outbox:
    def __init__(self, db: Database, config: OutboxConfig, quiet: QuietHours, zone: ZoneInfo):
        self.quiet, self.zone = quiet, zone
        self.db, self.config = db, config
        self.senders: dict[str, ChannelSender] = {"app": AppSender()}
        self.paused: set[str] = set()
        self._warned: set[str] = set()
        self.wake = asyncio.Event()

    def _check_channel(self, channel: str) -> None:
        if (channel not in self.senders or channel in self.paused) and channel not in self._warned:
            self._warned.add(channel)
            logger.warning("渠道 {} 暂不可用，待投递消息保留在发件箱", channel)

    def quiet_until(self, now: datetime) -> datetime | None:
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

    def attended(self, run_id: str) -> bool:
        row = self.db.sql.execute("SELECT attended FROM runs WHERE id=?", (run_id,)).fetchone()
        if not row:
            raise ValueError("运行不存在")
        return bool(row[0])

    def send_message(self, run_id: str, call_id: str, text: str) -> dict:
        if not text.strip() or len(text) > 8000:
            raise ValueError("消息须为 1 到 8000 字符")
        key = f"run:{run_id}:send:{call_id}"
        with self.db.transaction() as sql:
            row = sql.execute(
                "SELECT id,channel,kind,not_before,created_at FROM outbox WHERE idem_key=?", (key,)
            ).fetchone()
            if row:
                deferred = row["kind"] == "proactive" and row["not_before"] > row["created_at"]
                until = datetime.fromisoformat(row["not_before"]).astimezone(self.zone) if deferred else None
                return dict(
                    outbox_id=row["id"], channel=row["channel"], deferred_until=until.isoformat() if until else None
                )
            r = sql.execute(
                "SELECT session_id FROM runs r WHERE id=? AND agent='ello' AND (status='running' OR EXISTS ("
                "SELECT 1 FROM approvals a WHERE a.run_id=r.id AND a.session_id=r.session_id AND a.call_id=? "
                "AND a.tool='send_message' AND a.status='executing'))",
                (run_id, call_id),
            ).fetchone()
            if not r:
                raise ValueError("只有门面运行或它已批准的调用能发消息")
            count = sql.execute(
                "SELECT count(*) FROM outbox WHERE run_id=? AND kind IN ('message','proactive')", (run_id,)
            ).fetchone()[0]
            if count >= self.config.max_sends_per_run:
                raise ValueError("本次运行发消息数已达上限")
            channel, reply_to, kind = "feishu" if "feishu" in self.senders else "app", None, "proactive"
            now = self.db.clock()
            until = None
            if self.attended(run_id):
                source = sql.execute(
                    "SELECT source,payload FROM events WHERE run_id=? AND kind='owner.message' "
                    "ORDER BY id DESC LIMIT 1",
                    (run_id,),
                ).fetchone()
                channel, reply_to, kind = source[0], json.loads(source[1]).get("reply_to"), "message"
            else:
                until = self.quiet_until(now)
            oid = self.put(
                session_id=r[0],
                run_id=run_id,
                channel=channel,
                reply_to=reply_to,
                kind=kind,
                text=text,
                idem_key=key,
                not_before=utc(until or now),
            )
            return dict(outbox_id=oid, channel=channel, deferred_until=until.isoformat() if until else None)

    def put(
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
        with self.db.transaction() as sql:
            now = self.db.clock()
            due = not_before or utc(now)
            if not_before is None and kind not in ("reply", "message"):
                if run_id:
                    unattended = not self.attended(run_id)
                elif kind == "notice" and idem_key.startswith("notice:event:"):
                    # /new 的确认由来源直接写出，没有运行，但主人仍然在等。
                    unattended = not sql.execute(
                        "SELECT 1 FROM events WHERE id=? AND kind IN ('owner.command','owner.message')",
                        (idem_key.removeprefix("notice:event:"),),
                    ).fetchone()
                else:
                    unattended = kind in ("proactive", "notice")
                if unattended and (until := self.quiet_until(now)):
                    due = utc(until)
            row = sql.execute(
                "INSERT INTO outbox(session_id,run_id,channel,kind,text,idem_key,reply_to,not_before,"
                "next_attempt_at,created_at) VALUES(?,?,?,?,?,?,?,?,?,utc_now()) "
                "ON CONFLICT(idem_key) DO NOTHING RETURNING id",
                (session_id, run_id, channel, kind, text, idem_key, reply_to, due, due),
            ).fetchone()
            if not row:
                return sql.execute("SELECT id FROM outbox WHERE idem_key=?", (idem_key,)).fetchone()[0]
            self._check_channel(channel)
            sender = self.senders.get(channel)
            parts = sender.split(text) if sender else split_paragraphs(text)
            if not parts:
                raise ValueError("消息不能没有分片")
            sql.executemany(
                "INSERT INTO outbox_parts(outbox_id,part,text) VALUES(?,?,?)",
                ((row[0], i, t) for i, t in enumerate(parts)),
            )
            self.wake.set()
            return row[0]

    def resolve(self, oid: int, mark_sent: bool) -> bool:
        with self.db.transaction() as sql:
            row = sql.execute("SELECT status,channel FROM outbox WHERE id=?", (oid,)).fetchone()
            if row is None:
                raise KeyError(oid)
            if row[0] != "uncertain":
                return False
            if mark_sent:
                sql.execute(
                    "UPDATE outbox_parts SET status='sent',sent_at=utc_now() WHERE outbox_id=? AND status='uncertain'",
                    (oid,),
                )
            else:
                sql.execute(
                    "UPDATE outbox_parts SET status='pending',sending_at=NULL WHERE outbox_id=? AND status='uncertain'",
                    (oid,),
                )
            pending = sql.execute(
                "SELECT 1 FROM outbox_parts WHERE outbox_id=? AND status!='sent' LIMIT 1", (oid,)
            ).fetchone()
            sql.execute(
                "UPDATE outbox SET attempts=0,error=NULL,next_attempt_at=utc_now(),status=?,sent_at=? WHERE id=?",
                ("pending" if pending else "sent", None if pending else self.db.now(), oid),
            )
            if pending:
                self._check_channel(row["channel"])
        self.wake.set()
        return True

    async def tick(self) -> bool:
        db = self.db
        with db.transaction() as sql:
            available = self.senders.keys() - self.paused
            row = sql.execute(
                "SELECT * FROM outbox WHERE status='pending' AND next_attempt_at<=utc_now() "
                f"AND channel IN ({','.join('?' for _ in available)}) ORDER BY id LIMIT 1",
                tuple(available),
            ).fetchone()
            if not row:
                return False
            oid = row["id"]
            p = sql.execute(
                "SELECT * FROM outbox_parts WHERE outbox_id=? AND status!='sent' ORDER BY part LIMIT 1", (oid,)
            ).fetchone()
            part = p["part"]
            prior = p["status"] == "sending"
            sender = self.senders[row["channel"]]
            window = sender.dedupe_window
            if prior and window is not None and db.clock() - datetime.fromisoformat(p["sending_at"]) > window:
                sql.execute("UPDATE outbox_parts SET status='uncertain' WHERE outbox_id=? AND part=?", (oid, part))
                sql.execute("UPDATE outbox SET status='uncertain' WHERE id=?", (oid,))
                return True
            sql.execute(
                "UPDATE outbox_parts SET status='sending',sending_at=coalesce(sending_at,utc_now()) "
                "WHERE outbox_id=? AND part=?",
                (oid, part),
            )
        key = row["idem_key"] + (f"#{part}" if part else "")
        delivery = Delivery(oid, part, key, row["session_id"], row["kind"], p["text"], row["reply_to"])
        try:
            external = await sender.send(delivery)
        except Exception as exc:
            error = exc if isinstance(exc, DeliveryError) else DeliveryError("unknown")
            uncertain = prior or error.outcome == "unknown"
            attempts = row["attempts"] + 1
            terminal = attempts >= self.config.max_attempts or (error.outcome == "rejected" and not error.retryable)
            status = ("uncertain" if uncertain else "failed") if terminal else ("sending" if uncertain else "pending")
            delays = self.config.backoff_seconds
            due = utc(db.clock() + timedelta(seconds=delays[min(attempts, len(delays)) - 1]))
            logger.warning(
                "发件投递失败 outbox_id={} part={} channel={} session_id={} attempts={} status={} outcome={}",
                oid,
                part,
                row["channel"],
                row["session_id"],
                attempts,
                status,
                error.outcome,
            )
            with db.transaction() as sql:
                sql.execute(
                    "UPDATE outbox_parts SET status=?,sending_at=CASE WHEN ?='pending' THEN NULL ELSE sending_at END "
                    "WHERE outbox_id=? AND part=?",
                    (status, status, oid, part),
                )
                overall = {"uncertain": "uncertain", "failed": "dead"}.get(status, "pending")
                sql.execute(
                    "UPDATE outbox SET attempts=?,next_attempt_at=?,status=?,error=? WHERE id=?",
                    (attempts, due, overall, error.outcome, oid),
                )
        else:
            logger.info(
                "发件投递成功 outbox_id={} part={} channel={} session_id={}",
                oid,
                part,
                row["channel"],
                row["session_id"],
            )
            with db.transaction() as sql:
                sql.execute(
                    "UPDATE outbox_parts SET status='sent',sent_at=utc_now(),external_id=? "
                    "WHERE outbox_id=? AND part=?",
                    (external, oid, part),
                )
                sql.execute(
                    "UPDATE outbox SET status='sent',sent_at=utc_now(),error=NULL WHERE id=? AND NOT EXISTS "
                    "(SELECT 1 FROM outbox_parts WHERE outbox_id=? AND status!='sent')",
                    (oid, oid),
                )
        return True

    async def run(self) -> None:
        for row in self.db.sql.execute("SELECT DISTINCT channel FROM outbox WHERE status='pending'"):
            self._check_channel(row[0])
        while True:
            self.wake.clear()
            if not await self.tick():
                try:
                    await asyncio.wait_for(self.wake.wait(), 1)
                except TimeoutError:
                    pass
