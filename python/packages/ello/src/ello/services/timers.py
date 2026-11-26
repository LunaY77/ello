"""持久化单次提醒和周期日程，把到期状态与收件箱事件一起提交。"""

import asyncio
import contextlib
from datetime import UTC, datetime, timedelta
from typing import Any, Literal
from zoneinfo import ZoneInfo, ZoneInfoNotFoundError

from cronsim import CronSim, CronSimError
from loguru import logger

from ello.core.settings import TimersConfig
from ello.db import Timer, utc
from ello.repositories import EventRepository, OutboxRepository, TimerRepository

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
    """定时器调度器：管理单次提醒与周期日程的创建、变更和到期触发。"""

    def __init__(self, inbox: Inbox, config: TimersConfig, zone: ZoneInfo) -> None:
        self.inbox, self.db, self.config, self.zone = inbox, inbox.db, config, zone
        self.timers = TimerRepository(self.db)
        self.events = EventRepository(self.db)
        self.outbox = OutboxRepository(self.db)
        self.wake = asyncio.Event()
        self.dream_enabled = True

    def local(self, row: Timer) -> str | None:
        """将定时器的下一次触发时间格式化为其本地时区 ISO 字符串。"""
        at = row.next_fire_at
        zone = ZoneInfo(row.timezone) if row.timezone else self.zone
        return datetime.fromisoformat(at).astimezone(zone).isoformat() if at else None

    async def followup(self, session_id: str, at: str, prompt: str) -> dict[str, Any]:
        """创建单次提醒定时器。"""
        due = datetime.fromisoformat(at)
        if not due.tzinfo:
            due = due.replace(tzinfo=self.zone)
        delay = due.astimezone(UTC) - self.db.clock()
        if not timedelta(seconds=60) < delay <= timedelta(days=365):
            raise ValueError("单次提醒须在 60 秒之后、365 天以内")
        return await self._create("followup", session_id, prompt, due)

    async def schedule(
        self,
        session_id: str | None,
        name: str,
        prompt: str,
        cron: str,
        timezone: str | None = None,
        *,
        created_by: Literal["agent", "system"] = "agent",
    ) -> dict[str, Any]:
        """创建周期重复日程定时器。"""
        if not name.strip() or len(name) > 40:
            raise ValueError("日程名称须为 1 到 40 字符")
        try:
            zone = self.zone if timezone is None else ZoneInfo(timezone)
        except (ValueError, ZoneInfoNotFoundError) as exc:
            raise ValueError("无效时区") from exc
        due = next_fire(cron, zone, self.db.clock())
        return await self._create("schedule", session_id, prompt, due, name, cron, zone.key, created_by)

    async def ensure_dream(self, enabled: bool, cron: str, prompt: str) -> None:
        """按用户配置同步系统日程；配置停用与用户暂停分开记。"""
        self.dream_enabled = enabled
        row = await self.timers.get_dream()
        if row is None:
            if enabled:
                await self.schedule(None, "dream", prompt, cron, self.zone.key, created_by="system")
            return
        if not enabled:
            if row.status == "active":
                await self.timers.update_fields(row.id, status="paused", next_fire_at=None)
            return
        config_paused = row.next_fire_at is None
        if (cron, self.zone.key, prompt) == (row.cron, row.timezone, row.prompt) and not config_paused:
            return
        due = next_fire(cron, self.zone, self.db.clock())
        await self.timers.update_fields(
            row.id,
            cron=cron,
            timezone=self.zone.key,
            prompt=prompt,
            next_fire_at=utc(due),
            status="active" if config_paused else row.status,
        )

    async def _create(
        self,
        kind: Literal["followup", "schedule"],
        sid: str | None,
        prompt: str,
        due: datetime,
        name: str | None = None,
        cron: str | None = None,
        timezone: str | None = None,
        creator: Literal["agent", "system"] = "agent",
    ) -> dict[str, Any]:
        if not prompt.strip() or len(prompt) > 4000:
            raise ValueError("提示须为 1 到 4000 字符")
        async with self.db.uow():
            if creator != "system" and await self.timers.count_active_agent() >= self.config.max_active:
                raise TimerConflict("定时器数量已达上限")
            row = await self.timers.create(
                kind=kind,
                name=name,
                prompt=prompt,
                session_id=sid,
                cron=cron,
                timezone=timezone,
                next_fire_at=utc(due),
                created_by=creator,
            )
        self.wake.set()
        return {
            "timer_id": row.id,
            "kind": kind,
            "next_fire_at": row.next_fire_at,
            "next_fire_local": self.local(row),
        }

    async def list_active(self) -> list[dict[str, Any]]:
        """列出全部活跃或暂停的定时器摘要。"""
        rows = await self.timers.list_active()
        return [
            {
                "timer_id": r.id,
                "kind": r.kind,
                "name": r.name,
                "prompt": r.prompt[:200],
                "cron": r.cron,
                "status": r.status,
                "next_fire_local": self.local(r),
            }
            for r in rows
        ]

    async def change(self, timer_id: int, status: Literal["active", "paused", "cancelled"]) -> None:
        """修改定时器状态（暂停、恢复或取消）。"""
        async with self.db.uow():
            r = await self.timers.get(timer_id)
            if r is None:
                raise KeyError("定时器不存在")
            if r.status not in ("active", "paused") or r.status == status:
                raise TimerConflict("定时器状态不允许此操作")
            due = r.next_fire_at
            if status == "cancelled":
                if r.created_by == "system":
                    raise TimerConflict("系统日程不能删除")
                due = None
            elif status == "active" and r.kind == "schedule":
                if r.created_by == "system" and not self.dream_enabled:
                    raise TimerConflict("记忆已停用")
                if r.cron is None or r.timezone is None:
                    raise TimerConflict("日程配置不完整")
                due = utc(next_fire(r.cron, ZoneInfo(r.timezone), self.db.clock()))
            await self.timers.update_fields(timer_id, status=status, next_fire_at=due)
        self.wake.set()

    async def _fire_one(self, r: Timer, now: datetime) -> None:
        async with self.db.uow():
            tid, sid = r.id, r.session_id
            if r.next_fire_at is None:
                return
            due = datetime.fromisoformat(r.next_fire_at)
            following: datetime | None = None
            payload: dict[str, Any] = {"timer_id": tid, "timer_kind": r.kind, "name": r.name, "prompt": r.prompt}
            if r.kind == "schedule":
                if r.cron is None or r.timezone is None:
                    raise ValueError("周期日程缺少 cron 或时区")
                zone = ZoneInfo(r.timezone)
                following = next_fire(r.cron, zone, due)
                while following <= now:
                    due, following = following, next_fire(r.cron, zone, following)
                pending = r.last_event_id is not None and await self.events.is_active_event(r.last_event_id)
                if pending or (now - due).total_seconds() > self.config.schedule_catchup_hours * 3600:
                    logger.info("跳过过期或尚有未完成运行的周期日程 timer_id={} name={}", tid, r.name)
                    await self.timers.increment_skipped(tid, utc(following))
                    return
                previous = await self.outbox.list_previous_proactive_for_timer(tid)
                payload["previous"] = list(reversed(previous))
                sid = await self.inbox.create_session(f"{r.name} · {due.astimezone(zone).date()}", timer_id=tid)
            if sid is None:
                raise ValueError("定时器缺少目标会话")
            payload["scheduled_for"] = utc(due)
            eid = await self.inbox.write("timer", f"timer:{tid}:{utc(due)}", "timer.due", sid, payload)
            if eid is None:
                raise ValueError(f"定时器事件重复写入 timer_id={tid}")
            await self.timers.update_fields(
                tid,
                status="active" if following else "done",
                next_fire_at=utc(following) if following else None,
                last_event_id=eid,
                last_fired_at=utc(due),
            )
            logger.info("定时器触发 timer_id={} kind={} session_id={} event_id={}", tid, r.kind, sid, eid)

    async def tick(self) -> None:
        """检查并触发全部已到期的活跃定时器，单条异常彼此隔离。"""
        now = self.db.clock().astimezone(UTC)
        rows = await self.timers.list_due(utc(now))
        for r in rows:
            try:
                await self._fire_one(r, now)
            except Exception:  # noqa: BLE001  # 单条定时器异常隔离，避免拖垮整个调度循环
                logger.exception("定时器触发失败 timer_id={} name={}", r.id, r.name)

    async def run(self) -> None:
        """定时器常驻调度循环。"""
        while True:
            self.wake.clear()
            await self.tick()
            with contextlib.suppress(TimeoutError):
                await asyncio.wait_for(self.wake.wait(), self.config.poll_seconds)
