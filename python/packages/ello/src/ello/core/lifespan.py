"""单宽限期有序停机协调器与任务注册表（LifespanCoordinator + RunTaskRegistry）。

停机严格按 5 步顺序执行，并共享单一 `shutdown_grace_sec`（默认 15s）超时预算：
1. 进入 draining 状态，停止接入新 HTTP/WS/Connector 事件（返回 503 draining）；
2. 并发向全部活跃 Run、PTY 进程组与后台协程发优雅取消，超时升级强制终止；
3. 刷盘全部 JSONL v4 Writer 并等待数据库后台通知队列清空；
4. 按固定顺序关闭 ConnectorManager、HostBridge、FsWatcher、HeadlessBrowserPool、ModelClientPool 与 Tracing；
5. 最后关闭数据库连接池，确保无运行中协程访问已关闭引擎且零游离 asyncio.Task。
"""

from __future__ import annotations

import asyncio
import inspect
import time
from collections.abc import Awaitable, Callable, Coroutine
from dataclasses import dataclass
from enum import StrEnum
from typing import Any, TypeVar

from .errors import ServerDrainingError
from .logging import log

T = TypeVar("T")

type ShutdownHook = Callable[[], Awaitable[None] | None]

DEFAULT_SHUTDOWN_GRACE_SEC = 15.0

SUBSYSTEM_ORDER_CONNECTORS = 10
SUBSYSTEM_ORDER_HOST_BRIDGE = 20
SUBSYSTEM_ORDER_FS_WATCHER = 30
SUBSYSTEM_ORDER_HEADLESS_BROWSER = 40
SUBSYSTEM_ORDER_MODEL_POOL = 50
SUBSYSTEM_ORDER_TRACING = 60


class ShutdownPhase(StrEnum):
    """控制面停机状态机阶段。"""

    RUNNING = "running"
    DRAINING = "draining"
    CANCELLING_RUNS = "cancelling_runs"
    FLUSHING_PERSISTENCE = "flushing_persistence"
    CLOSING_SUBSYSTEMS = "closing_subsystems"
    CLOSING_DATABASE = "closing_database"
    STOPPED = "stopped"


@dataclass(slots=True)
class _RunEntry:
    run_id: str
    task: asyncio.Task[Any]
    on_cancel: ShutdownHook | None = None
    on_force_kill: ShutdownHook | None = None


@dataclass(slots=True)
class _PtyGroupEntry:
    pty_id: str
    on_graceful_stop: ShutdownHook
    on_force_kill: ShutdownHook | None = None


@dataclass(frozen=True, slots=True)
class _HookEntry:
    name: str
    hook: ShutdownHook
    order: int
    seq: int


@dataclass(frozen=True, slots=True)
class DrainCancelReport:
    """第 2 步活跃任务与 PTY 进程组取消阶段的汇总结果。"""

    cancelled_runs: int
    stopped_ptys: int
    cancelled_background: int
    force_killed_handles: int
    grace_exceeded: bool
    remaining_tasks: int
    errors: tuple[tuple[str, str], ...]


@dataclass(frozen=True, slots=True)
class ShutdownReport:
    """单次有序停机的完整审计报告。"""

    phases_executed: tuple[ShutdownPhase, ...]
    elapsed_sec: float
    grace_exceeded: bool
    cancelled_runs: int
    stopped_ptys: int
    cancelled_background: int
    force_killed_handles: int
    flushed_writers: int
    closed_subsystems: tuple[str, ...]
    db_closed: bool
    remaining_tasks: int
    errors: tuple[tuple[str, str], ...]


async def _invoke_hook(hook: ShutdownHook) -> None:
    result = hook()
    if inspect.isawaitable(result):
        await result


class RunTaskRegistry:
    """统一托管全部活跃 Run、PTY 进程组与后台 asyncio.Task，消除游离任务。"""

    def __init__(self) -> None:
        self._draining = False
        self._runs: dict[str, _RunEntry] = {}
        self._ptys: dict[str, _PtyGroupEntry] = {}
        self._background: dict[asyncio.Task[Any], str] = {}
        self._captured_exceptions: list[BaseException] = []

    @property
    def is_draining(self) -> bool:
        """是否已进入停机排水状态。"""
        return self._draining

    @property
    def active_run_count(self) -> int:
        """当前未完成的活跃 Run 数量。"""
        return sum(1 for entry in self._runs.values() if not entry.task.done())

    @property
    def active_pty_count(self) -> int:
        """当前活跃 PTY 进程组数量。"""
        return len(self._ptys)

    @property
    def active_task_count(self) -> int:
        """当前所有未完成的托管 asyncio.Task 总数（含 Run 与后台任务）。"""
        return len(self.active_tasks())

    @property
    def captured_exceptions(self) -> tuple[BaseException, ...]:
        """最近一次排水阶段捕获的全部原始异常。"""
        return tuple(self._captured_exceptions)

    def active_tasks(self) -> frozenset[asyncio.Task[Any]]:
        """返回当前所有未完成的托管任务集合。"""
        run_tasks = [entry.task for entry in self._runs.values() if not entry.task.done()]
        bg_tasks = [task for task in self._background if not task.done()]
        return frozenset([*run_tasks, *bg_tasks])

    def begin_draining(self) -> None:
        """标记注册表进入排水状态，拒绝后续任何新任务或 PTY 注册。"""
        self._draining = True

    def _assert_accepting(self) -> None:
        if self._draining:
            raise ServerDrainingError()

    def spawn_run(
        self,
        run_id: str,
        coro: Coroutine[Any, Any, T],
        *,
        on_cancel: ShutdownHook | None = None,
        on_force_kill: ShutdownHook | None = None,
    ) -> asyncio.Task[T]:
        """创建并登记受托管的 Run 协程任务。"""
        if self._draining:
            # 拒绝注册前必须显式 close 未启动的协程对象，否则 GC 回收时会抛出
            # "RuntimeWarning: coroutine was never awaited" 并泄漏栈帧资源。
            coro.close()
            raise ServerDrainingError()
        if run_id in self._runs:
            coro.close()
            raise ValueError(f"Duplicate active run_id in registry: {run_id}")
        task: asyncio.Task[T] = asyncio.create_task(coro, name=f"run:{run_id}")
        self.register_run_task(run_id, task, on_cancel=on_cancel, on_force_kill=on_force_kill)
        return task

    def register_run_task(
        self,
        run_id: str,
        task: asyncio.Task[Any],
        *,
        on_cancel: ShutdownHook | None = None,
        on_force_kill: ShutdownHook | None = None,
    ) -> None:
        """登记已创建的 Run 任务并绑定完成自动清理回调。"""
        self._assert_accepting()
        if run_id in self._runs:
            raise ValueError(f"Duplicate active run_id in registry: {run_id}")
        self._runs[run_id] = _RunEntry(
            run_id=run_id,
            task=task,
            on_cancel=on_cancel,
            on_force_kill=on_force_kill,
        )

        def _cleanup(_done: asyncio.Task[Any]) -> None:
            # 必须按对象身份（is task）比对再删除，防止旧任务的延迟 done 回调误删
            # 后续以同 run_id 重新注册的新任务条目。
            current = self._runs.get(run_id)
            if current is not None and current.task is task:
                self._runs.pop(run_id, None)

        task.add_done_callback(_cleanup)

    def register_pty_group(
        self,
        pty_id: str,
        *,
        on_graceful_stop: ShutdownHook,
        on_force_kill: ShutdownHook | None = None,
    ) -> Callable[[], None]:
        """登记一个 PTY 进程组句柄，返回幂等注销函数。"""
        self._assert_accepting()
        if pty_id in self._ptys:
            raise ValueError(f"Duplicate active pty_id in registry: {pty_id}")
        self._ptys[pty_id] = _PtyGroupEntry(
            pty_id=pty_id,
            on_graceful_stop=on_graceful_stop,
            on_force_kill=on_force_kill,
        )

        def _unregister() -> None:
            self._ptys.pop(pty_id, None)

        return _unregister

    def spawn_background(self, name: str, coro: Coroutine[Any, Any, T]) -> asyncio.Task[T]:
        """创建并登记受托管的后台协程任务。"""
        if self._draining:
            # 停机排水阶段直接丢弃未调度协程，避免产生未 await 告警。
            coro.close()
            raise ServerDrainingError()
        task: asyncio.Task[T] = asyncio.create_task(coro, name=f"bg:{name}")
        self.register_background_task(name, task)
        return task

    def register_background_task(self, name: str, task: asyncio.Task[Any]) -> None:
        """登记已创建的后台协程任务并绑定幂等完成清理回调。"""
        self._assert_accepting()
        already_registered = task in self._background
        self._background[task] = name
        if not already_registered:

            def _cleanup(done: asyncio.Task[Any]) -> None:
                self._background.pop(done, None)

            task.add_done_callback(_cleanup)

    async def _run_named_hook(self, label: str, hook: ShutdownHook, errors: list[tuple[str, str]]) -> None:
        try:
            await _invoke_hook(hook)
        except asyncio.CancelledError:
            raise
        except Exception as exc:  # noqa: BLE001  # 停机钩子必须隔离异常以继续回收其余资源
            log.exception("停机钩子执行失败", event_name="shutdown_hook_failed", target=label)
            errors.append((label, repr(exc)))
            self._captured_exceptions.append(exc)

    async def _escalate_force_kills(
        self,
        run_entries: list[_RunEntry],
        pty_stop_map: dict[asyncio.Task[None], _PtyGroupEntry],
        pending: set[asyncio.Task[Any]],
        errors: list[tuple[str, str]],
    ) -> int:
        force_killed = 0
        kill_tasks: list[asyncio.Task[None]] = []
        for entry in run_entries:
            if not entry.task.done() and entry.on_force_kill is not None:
                force_killed += 1
                kill_tasks.append(
                    asyncio.create_task(
                        self._run_named_hook(f"run.kill:{entry.run_id}", entry.on_force_kill, errors),
                        name=f"shutdown:run-kill:{entry.run_id}",
                    )
                )
        for stop_task, pty_entry in pty_stop_map.items():
            if not stop_task.done():
                stop_task.cancel()
                if pty_entry.on_force_kill is not None:
                    force_killed += 1
                    kill_tasks.append(
                        asyncio.create_task(
                            self._run_named_hook(f"pty.kill:{pty_entry.pty_id}", pty_entry.on_force_kill, errors),
                            name=f"shutdown:pty-kill:{pty_entry.pty_id}",
                        )
                    )
        if kill_tasks:
            # 先等待底层子进程/PTY 强杀钩子执行完毕，再 cancel 并回收协程；
            # 若顺序颠倒，协程异常退出后可能留下脱离宿主看管的孤儿进程组。
            await asyncio.gather(*kill_tasks, return_exceptions=True)
        for task in pending:
            if not task.done():
                task.cancel()
        await asyncio.gather(*pending, return_exceptions=True)
        return force_killed

    async def drain_with_deadline(self, deadline: float) -> DrainCancelReport:
        """在共享截止时间 `deadline` 内并发取消全部 Run、PTY 与后台任务，超时升级强杀。"""
        self._draining = True
        self._captured_exceptions.clear()
        errors: list[tuple[str, str]] = []

        run_entries = [entry for entry in list(self._runs.values()) if not entry.task.done()]
        pty_entries = list(self._ptys.values())
        bg_tasks = [task for task in list(self._background) if not task.done()]

        wait_tasks: list[asyncio.Task[Any]] = []
        pty_stop_map: dict[asyncio.Task[None], _PtyGroupEntry] = {}

        for entry in run_entries:
            if entry.on_cancel is not None:
                cancel_task = asyncio.create_task(
                    self._run_named_hook(f"run.cancel:{entry.run_id}", entry.on_cancel, errors),
                    name=f"shutdown:run-cancel:{entry.run_id}",
                )
                wait_tasks.append(cancel_task)
            entry.task.cancel()
            wait_tasks.append(entry.task)

        for pty_entry in pty_entries:
            stop_task = asyncio.create_task(
                self._run_named_hook(f"pty.stop:{pty_entry.pty_id}", pty_entry.on_graceful_stop, errors),
                name=f"shutdown:pty-stop:{pty_entry.pty_id}",
            )
            pty_stop_map[stop_task] = pty_entry
            wait_tasks.append(stop_task)

        for task in bg_tasks:
            task.cancel()
            wait_tasks.append(task)

        grace_exceeded = False
        force_killed = 0

        if wait_tasks:
            remaining = max(0.0, deadline - time.monotonic())
            _done, pending = await asyncio.wait(wait_tasks, timeout=remaining)
            if pending:
                grace_exceeded = True
                log.warning(
                    "停机优雅宽限期耗尽，升级强制终止剩余任务",
                    event_name="shutdown_grace_exceeded",
                    pending_count=len(pending),
                )
                force_killed = await self._escalate_force_kills(run_entries, pty_stop_map, pending, errors)
            await asyncio.gather(*wait_tasks, return_exceptions=True)

        # 不变量：仅移除已终结条目，保留仍未结束的失控任务，使 remaining_tasks 真实反映游离任务数。
        self._ptys.clear()
        self._runs = {rid: entry for rid, entry in self._runs.items() if not entry.task.done()}
        self._background = {task: name for task, name in self._background.items() if not task.done()}

        return DrainCancelReport(
            cancelled_runs=len(run_entries),
            stopped_ptys=len(pty_entries),
            cancelled_background=len(bg_tasks),
            force_killed_handles=force_killed,
            grace_exceeded=grace_exceeded,
            remaining_tasks=self.active_task_count,
            errors=tuple(errors),
        )


class LifespanCoordinator:
    """控制面单宽限期 5 步有序停机协调器。"""

    def __init__(
        self,
        *,
        shutdown_grace_sec: float = DEFAULT_SHUTDOWN_GRACE_SEC,
        registry: RunTaskRegistry | None = None,
    ) -> None:
        if shutdown_grace_sec <= 0:
            raise ValueError("shutdown_grace_sec must be > 0")
        self._shutdown_grace_sec = float(shutdown_grace_sec)
        self._registry = registry if registry is not None else RunTaskRegistry()
        self._phase = ShutdownPhase.RUNNING
        self._shutdown_lock = asyncio.Lock()
        self._report: ShutdownReport | None = None
        self._last_exceptions: list[BaseException] = []
        self._seq = 0
        self._ingress_stoppers: list[_HookEntry] = []
        self._jsonl_flushers: list[_HookEntry] = []
        self._db_notify_drainers: list[_HookEntry] = []
        self._subsystems: list[_HookEntry] = []
        self._database_closers: list[_HookEntry] = []

    @property
    def shutdown_grace_sec(self) -> float:
        """统一的单一停机宽限期（秒）。"""
        return self._shutdown_grace_sec

    @property
    def phase(self) -> ShutdownPhase:
        """当前停机状态机所处阶段。"""
        return self._phase

    @property
    def is_draining(self) -> bool:
        """是否已进入停机排水或已完全停止。"""
        return self._phase != ShutdownPhase.RUNNING

    @property
    def is_stopped(self) -> bool:
        """是否已完成全部 5 步停机流程。"""
        return self._phase == ShutdownPhase.STOPPED

    @property
    def registry(self) -> RunTaskRegistry:
        """关联的 Run 与后台任务注册表。"""
        return self._registry

    @property
    def last_exceptions(self) -> tuple[BaseException, ...]:
        """最近一次有序停机期间捕获的全部原始异常。"""
        return tuple(self._last_exceptions)

    def assert_accepting(self) -> None:
        """在 HTTP/WS/Connector 入口校验服务尚未进入排水，否则抛出 503 ServerDrainingError。"""
        if self.is_draining:
            raise ServerDrainingError()

    def _next_seq(self) -> int:
        self._seq += 1
        return self._seq

    def register_ingress_stopper(self, name: str, hook: ShutdownHook) -> None:
        """注册第 1 步入站停收钩子（HTTP/WS/Connector 停止接入新事件）。"""
        self._ingress_stoppers.append(_HookEntry(name=name, hook=hook, order=0, seq=self._next_seq()))

    def register_jsonl_flusher(self, name: str, hook: ShutdownHook) -> None:
        """注册第 3 步 JSONL v4 Writer 刷盘钩子。"""
        self._jsonl_flushers.append(_HookEntry(name=name, hook=hook, order=0, seq=self._next_seq()))

    def register_db_notify_drainer(self, name: str, hook: ShutdownHook) -> None:
        """注册第 3 步数据库后台通知队列排空钩子。"""
        self._db_notify_drainers.append(_HookEntry(name=name, hook=hook, order=1, seq=self._next_seq()))

    def register_subsystem(self, name: str, hook: ShutdownHook, *, order: int = 100) -> None:
        """注册第 4 步子系统关闭钩子，按 `order` 从小到大依次关闭。"""
        self._subsystems.append(_HookEntry(name=name, hook=hook, order=order, seq=self._next_seq()))

    def register_database(self, hook: ShutdownHook, *, name: str = "database") -> None:
        """注册第 5 步数据库最终关闭钩子（恒定最后执行）。"""
        self._database_closers.append(_HookEntry(name=name, hook=hook, order=0, seq=self._next_seq()))

    async def _run_step_hook(
        self,
        entry: _HookEntry,
        errors: list[tuple[str, str]],
        exceptions: list[BaseException],
    ) -> bool:
        try:
            await _invoke_hook(entry.hook)
        except asyncio.CancelledError:
            raise
        except Exception as exc:  # noqa: BLE001  # 单个子系统关闭失败不得阻断后续池与 DB 清理
            log.exception(
                "停机关闭失败",
                event_name="shutdown_step_failed",
                step=self._phase.value,
                target=entry.name,
            )
            errors.append((entry.name, repr(exc)))
            exceptions.append(exc)
            return False
        return True

    async def _run_hook_list(
        self,
        entries: list[_HookEntry],
        errors: list[tuple[str, str]],
        exceptions: list[BaseException],
    ) -> int:
        succeeded = 0
        for entry in entries:
            if await self._run_step_hook(entry, errors, exceptions):
                succeeded += 1
        return succeeded

    async def _execute_shutdown(self) -> ShutdownReport:
        started = time.monotonic()
        deadline = started + self._shutdown_grace_sec
        phases: list[ShutdownPhase] = []
        errors: list[tuple[str, str]] = []
        exceptions: list[BaseException] = []

        # 停机 5 步依赖顺序不变量（严禁重排）：
        # Step 1 先切断所有入站源并置 draining，防止 Step 2 取消期间仍有新 Run/事件涌入；
        # Step 2 共享单一 deadline 排空全部 Run/PTY/后台任务，确保 Step 3 刷盘时无并发写入者；
        # Step 3 必须在 Step 4/5 关闭外部子系统与 DB 之前落盘 JSONL 与 DB 后台通知；
        # Step 5 恒定最后关闭数据库池，防止清理中协程访问已关闭连接池报错。
        # Step 1: draining -> 停止接入新 HTTP/WS/Connector 事件
        self._phase = ShutdownPhase.DRAINING
        phases.append(self._phase)
        self._registry.begin_draining()
        await self._run_hook_list(self._ingress_stoppers, errors, exceptions)

        # Step 2: 并发取消全部活跃 Run、PTY 进程组与后台协程（共享单一 grace 预算）
        self._phase = ShutdownPhase.CANCELLING_RUNS
        phases.append(self._phase)
        cancel_report = await self._registry.drain_with_deadline(deadline)
        errors.extend(cancel_report.errors)
        exceptions.extend(self._registry.captured_exceptions)

        # Step 3: 刷盘全部 JSONL v4 Writer 并等待 DB 后台通知队列排空
        self._phase = ShutdownPhase.FLUSHING_PERSISTENCE
        phases.append(self._phase)
        flushed = await self._run_hook_list(self._jsonl_flushers, errors, exceptions)
        await self._run_hook_list(self._db_notify_drainers, errors, exceptions)

        # Step 4: 按顺序关闭 connectors / host_bridge / fs_watcher / headless_browser / model_pool / tracing
        self._phase = ShutdownPhase.CLOSING_SUBSYSTEMS
        phases.append(self._phase)
        ordered_subsystems = sorted(self._subsystems, key=lambda item: (item.order, item.seq))
        await self._run_hook_list(ordered_subsystems, errors, exceptions)
        closed_subsystems = tuple(entry.name for entry in ordered_subsystems)

        # Step 5: 最后关闭数据库连接池
        self._phase = ShutdownPhase.CLOSING_DATABASE
        phases.append(self._phase)
        db_closed = await self._run_hook_list(self._database_closers, errors, exceptions) > 0

        self._phase = ShutdownPhase.STOPPED
        phases.append(self._phase)
        self._last_exceptions = exceptions

        elapsed = time.monotonic() - started
        report = ShutdownReport(
            phases_executed=tuple(phases),
            elapsed_sec=elapsed,
            grace_exceeded=cancel_report.grace_exceeded,
            cancelled_runs=cancel_report.cancelled_runs,
            stopped_ptys=cancel_report.stopped_ptys,
            cancelled_background=cancel_report.cancelled_background,
            force_killed_handles=cancel_report.force_killed_handles,
            flushed_writers=flushed,
            closed_subsystems=closed_subsystems,
            db_closed=db_closed,
            remaining_tasks=self._registry.active_task_count,
            errors=tuple(errors),
        )
        log.info(
            "控制面有序停机完成",
            event_name="lifespan_shutdown_completed",
            elapsed_sec=round(elapsed, 2),
            cancelled_runs=cancel_report.cancelled_runs,
            stopped_ptys=cancel_report.stopped_ptys,
            remaining_tasks=report.remaining_tasks,
            db_closed=db_closed,
            error_count=len(errors),
        )
        return report

    async def shutdown(self, *, raise_on_error: bool = False) -> ShutdownReport:
        """幂等执行 5 步有序停机并返回完整停机报告；`raise_on_error=True` 时以 `BaseExceptionGroup` 聚合异常。"""
        # 用单一异步锁序列化并发停机调用（如 SIGTERM 与 ASGI lifespan 同时触发），
        # 保证 5 步清理钩子严格执行一次且后续调用复用同一份 ShutdownReport。
        async with self._shutdown_lock:
            if self._report is None:
                self._report = await self._execute_shutdown()
            if raise_on_error and self._last_exceptions:
                raise BaseExceptionGroup("lifespan shutdown failed", list(self._last_exceptions))
            return self._report


__all__ = [
    "DEFAULT_SHUTDOWN_GRACE_SEC",
    "SUBSYSTEM_ORDER_CONNECTORS",
    "SUBSYSTEM_ORDER_FS_WATCHER",
    "SUBSYSTEM_ORDER_HEADLESS_BROWSER",
    "SUBSYSTEM_ORDER_HOST_BRIDGE",
    "SUBSYSTEM_ORDER_MODEL_POOL",
    "SUBSYSTEM_ORDER_TRACING",
    "DrainCancelReport",
    "LifespanCoordinator",
    "RunTaskRegistry",
    "ShutdownHook",
    "ShutdownPhase",
    "ShutdownReport",
]
