"""Engine：一个 Server 进程内的活动会话注册表，以及停止与 drain 的领域语义。"""

import asyncio
import builtins
from collections.abc import Awaitable, Sequence
from pathlib import Path

from loguru import logger

from ello_agent.errors import RunBusyError, ServerDrainingError, SessionNotFoundError
from ello_agent.session import Session, SessionDeps, SessionRecord

from .active import ActiveSession, EngineState
from .ports import InputQueue, SessionHook


class Engine:
    """一个 Server 进程内的活动会话注册表；同一会话 ID 至多一个 ActiveSession，跨会话不共用锁。

    状态只前进：running → draining → stopped。注册表没有跨 await 持有的锁：同一 ID 的并发 open
    等待同一个打开任务，关闭与删除期间的 open 等待它们结束。

    `hooks` 是会话生命周期的旁路观察者：会话注册时 `attach`，之后的记录与事件经它返回的观察者转发；
    注销后 `closed`。它们的异常只记日志，不影响会话。
    """

    def __init__(self, deps: SessionDeps, queue: InputQueue, *, hooks: Sequence[SessionHook] = ()) -> None:
        self._deps = deps
        self._queue = queue
        self._hooks = tuple(hooks)
        self._state: EngineState = "running"
        self._sessions: dict[str, ActiveSession] = {}
        self._opening: dict[str, asyncio.Task[ActiveSession]] = {}
        self._closing: dict[str, asyncio.Task[None]] = {}

    async def start(self) -> None:
        """打开有待交付输入的全部会话并开始处理；会话已不存在时删除它的队列，其他打开失败只记日志。"""
        for session_id in await self._queue.sessions_with_pending():
            try:
                await self.open(session_id)
            except SessionNotFoundError:
                await self._queue.delete(session_id)
            except Exception:
                logger.exception("Failed to open session {} with pending input", session_id)

    async def create(
        self, *, cwd: Path, agent: str, model: str | None = None, interactive: bool = True
    ) -> ActiveSession:
        """Session.create 后注册并返回；参数与异常同 Session.create。

        Raises:
            ServerDrainingError: Engine 正在 drain 或已停止。
        """
        if self._state != "running":
            raise ServerDrainingError()
        active = self._new()
        session = await Session.create(
            self._deps, cwd=cwd, agent=agent, model=model, interactive=interactive, observer=active
        )
        await self._attach(active, session, pending=False)
        return active

    async def open(self, session_id: str) -> ActiveSession:
        """返回已注册的会话；未注册时 Session.resume、载入待交付输入后注册。

        Raises:
            SessionNotFoundError, SessionInvalidError, SessionLockedError: 同 Session.resume。
            ServerDrainingError: Engine 已停止（drain 期间允许打开以便观察）。
        """
        if self._state == "stopped":
            raise ServerDrainingError()
        if (closing := self._closing.get(session_id)) is not None:
            await _settled(closing)
        if (active := self._sessions.get(session_id)) is not None:
            return active
        task = self._opening.get(session_id)
        if task is None:
            task = asyncio.create_task(self._open(session_id), name=f"open-{session_id}")
            self._opening[session_id] = task
            task.add_done_callback(lambda done: self._opened(session_id, done))
        # 等待方被取消不影响打开：其他等待方照常得到结果，都取消时打开仍会完成并注册。
        return await asyncio.shield(task)

    def get(self, session_id: str) -> ActiveSession | None:
        """已注册的会话；不触发打开。"""
        return self._sessions.get(session_id)

    def list(self) -> list[ActiveSession]:
        """全部已注册的会话，按打开顺序。"""
        return list(self._sessions.values())

    async def close(self, session_id: str) -> None:
        """关闭并注销一个会话；未注册时什么也不做。取消调用方不中断关闭。"""
        if (closing := self._closing.get(session_id)) is not None:
            await asyncio.shield(closing)
            return
        active = self._sessions.pop(session_id, None)
        if active is None:
            return
        await asyncio.shield(self._track_closing(session_id, self._close(session_id, active)))

    async def delete(self, session_id: str) -> None:
        """删除会话的记录与输入队列；已打开的会话先关闭。取消调用方不中断删除。

        Raises:
            RunBusyError: 会话在本进程中有活动运行或手动压缩；什么都不删。
            SessionLockedError: 会话被另一个写入者占用；会话记录不删。
            SessionNotFoundError: 没有该会话。
        """
        active = self._sessions.get(session_id)
        if active is not None and active.status.state != "idle":
            raise RunBusyError()
        if (closing := self._closing.get(session_id)) is not None:
            await _settled(closing)
        await asyncio.shield(self._track_closing(session_id, self._delete(session_id)))

    async def records(self, session_id: str, *, start: int = 0) -> builtins.list[SessionRecord]:
        """会话记录中 seq >= start 的部分；不打开会话、不加锁。

        Raises:
            SessionNotFoundError, SessionInvalidError
        """
        return [record for record in await self._deps.store.read(session_id) if record.seq >= start]

    async def drain(self, timeout: float | None) -> bool:
        """不再开始新的运行，等待活动运行与手动压缩自然结束，然后关闭全部会话。

        timeout 到期仍未结束的运行被中断（同 stop）。返回 True 表示全部自然结束。
        """
        if self._state == "stopped":
            return True
        self._state = "draining"
        actives = self.list()
        natural = True
        try:
            async with asyncio.timeout(timeout):
                await asyncio.gather(*(active.wait_idle() for active in actives))
        except TimeoutError:
            natural = False
            await self._interrupt_all(actives)
        await self._close_all()
        self._state = "stopped"
        return natural

    async def stop(self) -> None:
        """中断全部活动运行，等它们写完终态，然后关闭全部会话。已停止时立即返回。"""
        if self._state == "stopped":
            return
        self._state = "stopped"
        await self._interrupt_all(self.list())
        await self._close_all()

    def _new(self) -> ActiveSession:
        return ActiveSession(self._queue, lambda: self._state)

    async def _open(self, session_id: str) -> ActiveSession:
        active = self._new()
        session = await Session.resume(self._deps, session_id, observer=active)
        await self._attach(active, session, pending=True)
        return active

    async def _attach(self, active: ActiveSession, session: Session, *, pending: bool) -> None:
        try:
            records = await self._deps.store.read(session.id)
            items = await self._queue.pending(session.id) if pending else []
            await active.attach(session, records, items)
        except BaseException:
            await session.close()
            raise
        self._sessions[session.id] = active
        for hook in self._hooks:
            try:
                active.observe(hook.attach(session.id, session.definition))
            except Exception:
                logger.exception("Session hook failed to attach to {}", session.id)

    def _opened(self, session_id: str, task: asyncio.Task[ActiveSession]) -> None:
        self._opening.pop(session_id, None)
        if not task.cancelled():
            task.exception()  # 异常已交给等待方；没有等待方时也不告警

    def _track_closing(self, session_id: str, work: Awaitable[None]) -> asyncio.Task[None]:
        task = asyncio.ensure_future(work)
        self._closing[session_id] = task
        task.add_done_callback(lambda _: self._closing.pop(session_id, None))
        return task

    async def _close(self, session_id: str, active: ActiveSession) -> None:
        try:
            await active.close()
        finally:
            self._notify_closed(session_id, deleted=False)

    async def _delete(self, session_id: str) -> None:
        active = self._sessions.pop(session_id, None)
        if active is not None:
            await active.close()
        try:
            await self._deps.store.delete(session_id)
        except BaseException:
            if active is not None:
                self._notify_closed(session_id, deleted=False)
            raise
        self._notify_closed(session_id, deleted=True)
        await self._queue.delete(session_id)

    def _notify_closed(self, session_id: str, *, deleted: bool) -> None:
        for hook in self._hooks:
            try:
                hook.closed(session_id, deleted=deleted)
            except Exception:
                logger.exception("Session hook failed on close of {}", session_id)

    async def _interrupt_all(self, actives: builtins.list[ActiveSession]) -> None:
        for active in actives:
            await active.cancel_work()
        await asyncio.gather(*(active.wait_idle() for active in actives))

    async def _close_all(self) -> None:
        ids = list(self._sessions)
        results = await asyncio.gather(*(self.close(session_id) for session_id in ids), return_exceptions=True)
        for session_id, result in zip(ids, results, strict=True):
            if isinstance(result, BaseException):
                logger.opt(exception=result).error("Failed to close session {}", session_id)


async def _settled(task: asyncio.Task[None]) -> None:
    """等待关闭或删除结束；它的异常属于发起方。"""
    await asyncio.gather(asyncio.shield(task), return_exceptions=True)
