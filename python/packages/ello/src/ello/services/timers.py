"""持久化跟进和日程，把到期状态与收件箱事件一起提交。"""

import asyncio
import sqlite3
from datetime import UTC, datetime, timedelta
from typing import Any, Literal
from zoneinfo import ZoneInfo, ZoneInfoNotFoundError

from cronsim import CronSim, CronSimError
from loguru import logger

from ello.core.settings import TimersConfig
from ello.db import utc

from .inbox import Inbox


class TimerConflict(ValueError):
    """定时器当前状态不允许这次操作。"""


def next_fire(cron: str, zone: ZoneInfo, after: datetime) -> datetime:
    """在本地日历上求值；不存在的分钟不触发，重复的分钟只触发第一次。"""
    if len(cron.split()) != 5:
        raise ValueError("cron 必须有五段")
    try:
        times = CronSim(cron, after.astimezone(zone).replace(tzinfo=None))
        if len(times.minutes) != 1:
            raise ValueError("日程的间隔不能小于一小时")
        for wall in times:
            instant = wall.replace(tzinfo=zone, fold=0).astimezone(UTC)
            if instant > after and instant.astimezone(zone).replace(tzinfo=None) == wall:
                return instant
    except (CronSimError, StopIteration, OverflowError) as exc:
        raise ValueError("cron 无有效的触发时刻") from exc
    raise ValueError("cron 无有效的触发时刻")


class Timers:
    def __init__(self, inbox: Inbox, config: TimersConfig, zone: ZoneInfo):
        self.inbox, self.db, self.config, self.zone = inbox, inbox.db, config, zone
        self.wake = asyncio.Event()
        self.dream_enabled = True

    def local(self, row: sqlite3.Row) -> str | None:
        at = row["next_fire_at"]
        zone = ZoneInfo(row["timezone"]) if row["timezone"] else self.zone
        return datetime.fromisoformat(at).astimezone(zone).isoformat() if at else None

    def followup(self, session_id: str, at: str, prompt: str) -> dict:
        due = datetime.fromisoformat(at)
        if not due.tzinfo:
            due = due.replace(tzinfo=self.zone)
        delay = due.astimezone(UTC) - self.db.clock()
        if not timedelta(seconds=60) < delay <= timedelta(days=365):
            raise ValueError("跟进须在 60 秒之后、365 天以内")
        return self._create("followup", session_id, prompt, due)

    def schedule(
        self,
        session_id: str | None,
        name: str,
        prompt: str,
        cron: str,
        timezone: str | None = None,
        *,
        created_by: Literal["agent", "system"] = "agent",
    ) -> dict:
        if not 1 <= len(name.strip()) or len(name) > 40:
            raise ValueError("日程名称须为 1 到 40 字符")
        try:
            zone = self.zone if timezone is None else ZoneInfo(timezone)
        except (ValueError, ZoneInfoNotFoundError) as exc:
            raise ValueError("不认识的时区") from exc
        due = next_fire(cron, zone, self.db.clock())
        return self._create("schedule", session_id, prompt, due, name, cron, zone.key, created_by)

    def ensure_dream(self, enabled: bool, cron: str, prompt: str) -> None:
        """按主人配置同步系统日程；配置停用与主人暂停分开记。"""
        self.dream_enabled = enabled
        row = self.db.sql.execute("SELECT * FROM timers WHERE created_by='system' AND name='dream'").fetchone()
        if row is None:
            if enabled:
                self.schedule(None, "dream", prompt, cron, self.zone.key, created_by="system")
            return
        if not enabled:
            if row["status"] == "active":
                with self.db.transaction() as sql:
                    sql.execute(
                        "UPDATE timers SET status='paused', next_fire_at=NULL, updated_at=utc_now() WHERE id=?",
                        (row["id"],),
                    )
            return
        config_paused = row["next_fire_at"] is None
        if (cron, self.zone.key, prompt) == (row["cron"], row["timezone"], row["prompt"]) and not config_paused:
            return
        due = next_fire(cron, self.zone, self.db.clock())
        with self.db.transaction() as sql:
            sql.execute(
                "UPDATE timers SET cron=?,timezone=?,prompt=?,next_fire_at=?,status=?,updated_at=utc_now() WHERE id=?",
                (cron, self.zone.key, prompt, utc(due), "active" if config_paused else row["status"], row["id"]),
            )

    def _create(self, kind, sid, prompt, due, name=None, cron=None, timezone=None, creator="agent") -> dict:
        if not prompt.strip() or len(prompt) > 4000:
            raise ValueError("提示须为 1 到 4000 字符")
        with self.db.transaction() as sql:
            if creator != "system" and (
                sql.execute(
                    "SELECT count(*) FROM timers WHERE created_by='agent' AND status IN ('active','paused')"
                ).fetchone()[0]
                >= self.config.max_active
            ):
                raise TimerConflict("定时器数量已达上限")
            row = sql.execute(
                "INSERT INTO timers(kind,name,prompt,session_id,cron,timezone,next_fire_at,"
                "created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,utc_now(),utc_now()) RETURNING *",
                (kind, name, prompt, sid, cron, timezone, utc(due), creator),
            ).fetchone()
        self.wake.set()
        return dict(timer_id=row["id"], kind=kind, next_fire_at=row["next_fire_at"], next_fire_local=self.local(row))

    def list_active(self) -> list[dict]:
        rows = self.db.sql.execute(
            "SELECT id AS timer_id,kind,name,substr(prompt,1,200) AS prompt,cron,timezone,next_fire_at,status "
            "FROM timers WHERE status IN ('active','paused') ORDER BY id"
        )
        return [
            {k: r[k] for k in ("timer_id", "kind", "name", "prompt", "cron", "status")}
            | dict(next_fire_local=self.local(r))
            for r in rows
        ]

    def change(self, timer_id: int, status: Literal["active", "paused", "cancelled"]) -> None:
        with self.db.transaction() as sql:
            r = sql.execute("SELECT * FROM timers WHERE id=?", (timer_id,)).fetchone()
            if not r:
                raise KeyError("定时器不存在")
            if r["status"] not in ("active", "paused") or r["status"] == status:
                raise TimerConflict("定时器状态不允许此操作")
            due = r["next_fire_at"]
            if status == "cancelled":
                if r["created_by"] == "system":
                    raise TimerConflict("系统日程不能删除")
                due = None
            elif status == "active" and r["kind"] == "schedule":
                if r["created_by"] == "system" and not self.dream_enabled:
                    raise TimerConflict("记忆已停用")
                due = utc(next_fire(r["cron"], ZoneInfo(r["timezone"]), self.db.clock()))
            sql.execute(
                "UPDATE timers SET status=?,next_fire_at=?,updated_at=utc_now() WHERE id=?", (status, due, timer_id)
            )
        self.wake.set()

    def tick(self) -> None:
        now = self.db.clock().astimezone(UTC)
        rows = self.db.sql.execute(
            "SELECT * FROM timers WHERE status='active' AND next_fire_at<=? ORDER BY next_fire_at,id", (utc(now),)
        ).fetchall()
        for r in rows:
            with self.db.transaction() as sql:
                tid, sid = r["id"], r["session_id"]
                due = datetime.fromisoformat(r["next_fire_at"])
                following = None
                payload: dict[str, Any] = dict(timer_id=tid, timer_kind=r["kind"], name=r["name"], prompt=r["prompt"])
                if r["kind"] == "schedule":
                    zone = ZoneInfo(r["timezone"])
                    following = next_fire(r["cron"], zone, due)
                    while following <= now:
                        due, following = following, next_fire(r["cron"], zone, following)
                    pending = sql.execute(
                        "SELECT 1 FROM events WHERE id=? AND status IN ('pending','claimed')", (r["last_event_id"],)
                    ).fetchone()
                    if pending or (now - due).total_seconds() > self.config.schedule_catchup_hours * 3600:
                        logger.info("跳过过期或尚有未完成运行的周期日程 timer_id={} name={}", tid, r["name"])
                        sql.execute(
                            "UPDATE timers SET skipped=skipped+1,next_fire_at=?,updated_at=utc_now() WHERE id=?",
                            (utc(following), tid),
                        )
                        continue
                    previous = sql.execute(
                        "SELECT o.sent_at,substr(o.text,1,2000) AS text FROM outbox o JOIN sessions s "
                        "ON s.id=o.session_id WHERE s.timer_id=? AND o.kind='proactive' AND o.status='sent' "
                        "ORDER BY o.sent_at DESC,o.id DESC LIMIT 3",
                        (tid,),
                    ).fetchall()
                    payload["previous"] = [dict(m) for m in reversed(previous)]
                    sid = self.inbox.create_session(f"{r['name']} · {due.astimezone(zone).date()}", timer_id=tid)
                payload["scheduled_for"] = utc(due)
                eid = self.inbox.write("timer", f"timer:{tid}:{utc(due)}", "timer.due", sid, payload)
                assert eid is not None
                sql.execute(
                    "UPDATE timers SET status=?,next_fire_at=?,last_event_id=?,last_fired_at=?,"
                    "updated_at=utc_now() WHERE id=?",
                    ("active" if following else "done", utc(following) if following else None, eid, utc(due), tid),
                )
                logger.info("定时器触发 timer_id={} kind={} session_id={} event_id={}", tid, r["kind"], sid, eid)

    async def run(self) -> None:
        while True:
            self.wake.clear()
            self.tick()
            try:
                await asyncio.wait_for(self.wake.wait(), self.config.poll_seconds)
            except TimeoutError:
                pass
