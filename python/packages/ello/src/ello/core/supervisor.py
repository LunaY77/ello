"""后台服务结构化监督器：统一托管常驻协程、记录异常、指数退避重启与触发优雅停机。"""

import asyncio
import time
from collections.abc import Callable, Coroutine
from dataclasses import dataclass
from typing import Any, Literal

from ello.core.logging import log


@dataclass(frozen=True)
class ServiceSpec:
    """受监督后台协程的规格定义。"""

    name: str
    factory: Callable[[], Coroutine[Any, Any, None]]
    restart: Literal["always", "never"] = "always"
    fatal: bool = False
    group: Literal["core", "receiver"] = "core"


class Supervisor:
    """统一管理后台常驻协程的启动、异常监控、退避重启与优雅停止。"""

    def __init__(
        self,
        *,
        on_fatal: Callable[[str, BaseException | None], None] | None = None,
        base_backoff: float = 1.0,
        max_backoff: float = 60.0,
        stable_after: float = 60.0,
    ) -> None:
        self._on_fatal = on_fatal
        self._base_backoff = base_backoff
        self._max_backoff = max_backoff
        self._stable_after = stable_after
        self._specs: dict[str, ServiceSpec] = {}
        self._tasks: dict[str, asyncio.Task[None]] = {}
        self._stopping = False
        self._fatal_error: BaseException | None = None

    @property
    def fatal_error(self) -> BaseException | None:
        """首个导致停机的致命异常（若无则为 None）。"""
        return self._fatal_error

    def add(
        self,
        name: str,
        factory: Callable[[], Coroutine[Any, Any, None]],
        *,
        restart: Literal["always", "never"] = "always",
        fatal: bool = False,
        group: Literal["core", "receiver"] = "core",
    ) -> None:
        """注册一个受监督的后台服务。"""
        if name in self._specs:
            raise ValueError(f"重复注册后台服务: {name}")
        self._specs[name] = ServiceSpec(name=name, factory=factory, restart=restart, fatal=fatal, group=group)

    def start(self) -> None:
        """启动全部已注册的后台服务协程。"""
        self._stopping = False
        self._fatal_error = None
        for name, spec in self._specs.items():
            if name not in self._tasks or self._tasks[name].done():
                self._tasks[name] = asyncio.create_task(self._supervise(spec), name=f"supervisor:{name}")

    def task(self, name: str) -> asyncio.Task[None] | None:
        """返回指定服务的监督任务。"""
        return self._tasks.get(name)

    def cancel_group(self, group: Literal["core", "receiver"]) -> None:
        """取消指定分组的后台服务（不再触发重启）。"""
        for name, spec in self._specs.items():
            if spec.group == group and (task := self._tasks.get(name)) is not None and not task.done():
                task.cancel()

    async def wait_group(self, group: Literal["core", "receiver"]) -> None:
        """等待指定分组的后台服务任务结束。"""
        tasks = [self._tasks[name] for name, spec in self._specs.items() if spec.group == group and name in self._tasks]
        if tasks:
            await asyncio.gather(*tasks, return_exceptions=True)

    async def stop(self) -> None:
        """停止全部受监督服务并等待回收。"""
        self._stopping = True
        pending = [task for task in self._tasks.values() if not task.done()]
        for task in pending:
            task.cancel()
        if pending:
            await asyncio.gather(*pending, return_exceptions=True)
        self._tasks.clear()
        self._specs.clear()

    def _notify_fatal(self, name: str, exc: BaseException | None) -> None:
        if exc is not None and self._fatal_error is None:
            self._fatal_error = exc
        if self._on_fatal is not None:
            self._on_fatal(name, exc)

    def _should_stop_after_error(self, spec: ServiceSpec, exc: Exception) -> bool:
        if spec.fatal:
            self._notify_fatal(spec.name, exc)
            return True
        return self._stopping or spec.restart == "never"

    async def _supervise(self, spec: ServiceSpec) -> None:
        restarts = 0
        while not self._stopping:
            started = time.monotonic()
            try:
                await spec.factory()
            except asyncio.CancelledError:
                raise
            except Exception as exc:  # noqa: BLE001  # 监督循环必须捕获所有服务异常并决定重启或停机
                log.exception(
                    f"后台服务 {spec.name} 异常退出",
                    event_name="supervisor_service_crashed",
                    service=spec.name,
                    error_type=type(exc).__name__,
                )
                if self._should_stop_after_error(spec, exc):
                    return
                if time.monotonic() - started >= self._stable_after:
                    restarts = 0
                delay = min(self._base_backoff * (2**restarts), self._max_backoff)
                restarts += 1
                log.warning(
                    f"后台服务 {spec.name} 将在 {delay:.1f}s 后第 {restarts} 次重启",
                    event_name="supervisor_service_restarting",
                    service=spec.name,
                    delay_seconds=delay,
                    restart_attempt=restarts,
                )
                await asyncio.sleep(delay)
                continue
            if spec.fatal and not self._stopping:
                log.warning(
                    f"核心服务 {spec.name} 意外退出",
                    event_name="supervisor_fatal_service_exited",
                    service=spec.name,
                )
                self._notify_fatal(spec.name, None)
            return
