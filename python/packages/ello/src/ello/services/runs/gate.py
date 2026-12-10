# pyright: strict
"""无死锁、无饿死多维并发配额闸门与外部 CLI 启动错峰锁。"""

from __future__ import annotations

import asyncio
import time
from collections import OrderedDict
from collections.abc import Awaitable, Callable
from dataclasses import dataclass

from ello.core.logging import log

from .policy import HarnessConcurrencyPolicy

_MAX_TRACKED_STAGGER_HARNESSES = 64


@dataclass(frozen=True, slots=True)
class SlotPermit:
    """单次 Run 持有的多维并发配额凭证。"""

    run_id: str
    bot_id: str
    harness_id: str
    is_background: bool


@dataclass(slots=True)
class _WaitTicket:
    priority: int
    seq: int
    bot_id: str
    harness_id: str
    is_background: bool


@dataclass(frozen=True, slots=True)
class ConcurrencySnapshot:
    """当前并发槽占用情况的可观测快照。"""

    active_global: int
    active_background: int
    active_by_bot: dict[str, int]
    active_by_harness: dict[str, int]
    waiting_count: int


class ConcurrencyGate:
    """基于单一条件变量的原子多维并发闸门（Global / Bot / Background / Per-Harness）+ 300ms 错峰。

    所有配额在单次原子检查中同时满足才分配，彻底避免多信号量串行获取导致的跨 Harness 死锁与饿死。
    """

    def __init__(
        self,
        policy: HarnessConcurrencyPolicy | None = None,
        *,
        monotonic: Callable[[], float] = time.monotonic,
        sleep: Callable[[float], Awaitable[None]] = asyncio.sleep,
    ) -> None:
        self._policy = policy or HarnessConcurrencyPolicy()
        self._monotonic = monotonic
        self._sleep = sleep
        self._cond = asyncio.Condition()
        self._active_global = 0
        self._active_background = 0
        self._active_by_bot: dict[str, int] = {}
        self._active_by_harness: dict[str, int] = {}
        self._waiters: list[_WaitTicket] = []
        self._ticket_seq = 0
        self._launch_locks: OrderedDict[str, asyncio.Lock] = OrderedDict()
        self._last_launch_at: OrderedDict[str, float] = OrderedDict()

    @property
    def policy(self) -> HarnessConcurrencyPolicy:
        """当前生效的并发与错峰策略。"""
        return self._policy

    def snapshot(self) -> ConcurrencySnapshot:
        """返回当前各维度槽位占用与等待数的实时快照。"""
        return ConcurrencySnapshot(
            active_global=self._active_global,
            active_background=self._active_background,
            active_by_bot=dict(self._active_by_bot),
            active_by_harness=dict(self._active_by_harness),
            waiting_count=len(self._waiters),
        )

    def _has_capacity(self, *, bot_id: str, harness_id: str, is_background: bool) -> bool:
        if self._active_global >= self._policy.max_global_runs:
            return False
        if is_background and self._active_background >= self._policy.max_background_runs:
            return False
        if self._active_by_bot.get(bot_id, 0) >= self._policy.max_runs_per_bot:
            return False
        return self._active_by_harness.get(harness_id, 0) < self._policy.limit_for_harness(harness_id)

    def _higher_priority_eligible_ahead(self, ticket: _WaitTicket) -> bool:
        for other in self._waiters:
            if other is ticket:
                continue
            is_higher = (other.priority > ticket.priority) or (
                other.priority == ticket.priority and other.seq < ticket.seq
            )
            if is_higher and self._has_capacity(
                bot_id=other.bot_id,
                harness_id=other.harness_id,
                is_background=other.is_background,
            ):
                return True
        return False

    def _allocate_locked(self, *, bot_id: str, harness_id: str, is_background: bool) -> None:
        self._active_global += 1
        if is_background:
            self._active_background += 1
        self._active_by_bot[bot_id] = self._active_by_bot.get(bot_id, 0) + 1
        self._active_by_harness[harness_id] = self._active_by_harness.get(harness_id, 0) + 1

    def _release_locked(self, permit: SlotPermit) -> None:
        self._active_global = max(0, self._active_global - 1)
        if permit.is_background:
            self._active_background = max(0, self._active_background - 1)
        bot_count = self._active_by_bot.get(permit.bot_id, 0) - 1
        if bot_count <= 0:
            self._active_by_bot.pop(permit.bot_id, None)
        else:
            self._active_by_bot[permit.bot_id] = bot_count
        harness_count = self._active_by_harness.get(permit.harness_id, 0) - 1
        if harness_count <= 0:
            self._active_by_harness.pop(permit.harness_id, None)
        else:
            self._active_by_harness[permit.harness_id] = harness_count

    async def acquire(
        self,
        *,
        run_id: str,
        bot_id: str,
        harness_id: str,
        priority: int,
        is_background: bool,
    ) -> SlotPermit:
        """按优先级原子获取全部维度并发槽；等待期间可随时被 `Task.cancel()` 中断。"""
        async with self._cond:
            self._ticket_seq += 1
            ticket = _WaitTicket(
                priority=priority,
                seq=self._ticket_seq,
                bot_id=bot_id,
                harness_id=harness_id,
                is_background=is_background,
            )
            self._waiters.append(ticket)
            try:
                # 在单一 Condition 锁内原子校验全部配额维度 + 优先级公平性：
                # 1) 杜绝多信号量串行 acquire 导致的交叉死锁（如 A 占 Global 等 Harness，B 占 Harness 等 Global）；
                # 2) _higher_priority_eligible_ahead 仅检查“当前确实有容量可运行”的高优任务，
                #    防止高优任务因自身 Harness 满载而误阻塞其他空闲 Harness 的低优任务（避免队头阻塞）。
                while not (
                    self._has_capacity(bot_id=bot_id, harness_id=harness_id, is_background=is_background)
                    and not self._higher_priority_eligible_ahead(ticket)
                ):
                    await self._cond.wait()
                self._allocate_locked(bot_id=bot_id, harness_id=harness_id, is_background=is_background)
            finally:
                self._waiters.remove(ticket)
                # 即使当前等待者因 Task.cancel() 退出，也必须 notify_all：
                # 它之前可能正阻塞队列后方低优可运行等待者，漏唤醒会导致后者永久挂起。
                if self._waiters:
                    self._cond.notify_all()

        log.debug(
            "并发槽获取成功",
            event_name="run_slot_acquired",
            run_id=run_id,
            bot_id=bot_id,
            harness_id=harness_id,
            active_global=self._active_global,
            max_global=self._policy.max_global_runs,
            active_harness=self._active_by_harness.get(harness_id, 0),
            max_harness=self._policy.limit_for_harness(harness_id),
        )
        return SlotPermit(run_id=run_id, bot_id=bot_id, harness_id=harness_id, is_background=is_background)

    async def release(self, permit: SlotPermit) -> None:
        """归还并发槽凭证并唤醒等待中的高优先级任务。"""
        async with self._cond:
            self._release_locked(permit)
            self._cond.notify_all()
        log.debug(
            "并发槽已释放",
            event_name="run_slot_released",
            run_id=permit.run_id,
            bot_id=permit.bot_id,
            harness_id=permit.harness_id,
            active_global=self._active_global,
            max_global=self._policy.max_global_runs,
        )

    async def apply_launch_stagger(self, harness_id: str) -> float:
        """对受保护外部 CLI Harness 执行串行启动微错峰（默认 300ms），返回实际等待秒数。"""
        if not self._policy.requires_stagger(harness_id):
            return 0.0
        lock = self._launch_locks.get(harness_id)
        if lock is None:
            lock = asyncio.Lock()
            self._launch_locks[harness_id] = lock
            self._evict_stale_stagger_entries()
        else:
            self._launch_locks.move_to_end(harness_id)
        async with lock:
            stagger_sec = self._policy.launch_stagger_sec
            now = self._monotonic()
            last = self._last_launch_at.get(harness_id)
            waited = 0.0
            if last is not None:
                remaining = stagger_sec - (now - last)
                if remaining > 0:
                    waited = remaining
                    await self._sleep(remaining)
            # 时间戳必须在 sleep 完成后重新取 monotonic 写入，否则紧随其后的等待者
            # 会按“未等待前的旧时刻”计算间隔，导致突发并发击穿错峰保护。
            self._last_launch_at[harness_id] = self._monotonic()
            self._last_launch_at.move_to_end(harness_id)
            if waited > 0:
                log.debug(
                    "外部 Harness 启动错峰等待",
                    event_name="run_harness_stagger_waited",
                    harness_id=harness_id,
                    waited_ms=round(waited * 1000.0, 1),
                )
            return waited

    def _evict_stale_stagger_entries(self) -> None:
        # 仅淘汰当前未持锁的 LRU 项，避免弹出正在执行错峰等待的锁导致并发创建重复锁失效。
        while len(self._launch_locks) > _MAX_TRACKED_STAGGER_HARNESSES:
            evicted = next((key for key, lock in self._launch_locks.items() if not lock.locked()), None)
            if evicted is None:
                break
            self._launch_locks.pop(evicted, None)
            self._last_launch_at.pop(evicted, None)


__all__ = ["ConcurrencyGate", "ConcurrencySnapshot", "SlotPermit"]
