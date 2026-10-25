"""MemoryService：Engine 的会话钩子与后台记忆抽取。

会话空闲 `extract_idle_minutes` 或关闭时，从上次抽取之后的会话记录中补写记忆。一个会话同时最多一个运行中的
抽取加一个待运行：运行期间的再次触发只做标记，结束后再跑一次，读到最新的记录。抽取只在运行 Engine 的进程中
发生；它的失败只写日志，不影响会话。
"""

import asyncio
import time
from collections.abc import Coroutine
from importlib import resources
from pathlib import Path
from typing import Any

from loguru import logger

from ello.config import MemoryPolicy
from ello_agent import AgentDefinition, AgentEvent, AgentRuntime, create_agent
from ello_agent.errors import ElloError, ModelConfigError, SessionNotFoundError
from ello_agent.memory import MemoryStore, project_root, render_index
from ello_agent.session import EnvironmentFactory, HeaderRecord, SessionRecord, SessionStore

from .extract import extraction_input, render_conversation, select_window
from .state import MemoryState, drop_cursor, read_state, set_cursor, update_state

MEMORY_STOP_TIMEOUT = 5.0
"""drain 模式停止时等待抽取的秒数；force 时为 0。未完成的抽取在下次启动时继续。"""

EXTRACT_MAX_RUNTIME = 300.0
_PROMPT = resources.files("ello.memory").joinpath("prompts/extract.md").read_text(encoding="utf-8")


class MemoryService:
    """一个记忆目录上的后台抽取；进程内一个实例，实现 Engine 的 SessionHook。"""

    def __init__(
        self,
        store: MemoryStore,
        *,
        policy: MemoryPolicy,
        model: str,
        runtime: AgentRuntime,
        sessions: SessionStore,
        environment: EnvironmentFactory,
    ) -> None:
        self.store = store
        self._policy = policy
        self._runtime = runtime
        self._sessions = sessions
        self._environment = environment
        self._definition = AgentDefinition(
            name="memory-extractor",
            prompt=_PROMPT,
            model=model,
            tools=("memory_read", "memory_write", "memory_delete"),
            max_turns=policy.extract_max_turns,
            max_runtime=EXTRACT_MAX_RUNTIME,
        )
        self._observers: dict[str, _Observer] = {}
        self._running: dict[str, asyncio.Task[None]] = {}
        self._again: set[str] = set()
        self._chores: set[asyncio.Task[None]] = set()
        self._stopping = False
        self._model_warned = False

    # SessionHook

    def attach(self, session_id: str, definition: AgentDefinition) -> "_Observer":
        """会话注册到 Engine 之后：返回观察记录、维护空闲计时的观察者。"""
        observer = _Observer(self, session_id, self._policy)
        self._observers[session_id] = observer
        return observer

    def closed(self, session_id: str, *, deleted: bool) -> None:
        """会话注销：未删除时补抽一次；已删除时取消它的抽取并删除游标。"""
        if (observer := self._observers.pop(session_id, None)) is not None:
            observer.stop()
        if not deleted:
            if self._policy.extract:
                self.schedule(session_id)
            return
        self._again.discard(session_id)
        if (task := self._running.get(session_id)) is not None:
            task.cancel()
        self._chore(drop_cursor(self.store, session_id))

    # 进程入口

    async def start(self) -> None:
        """重新调度上次停止时未完成的抽取。"""
        pending: list[str] = []

        def take(state: MemoryState) -> None:
            pending.extend(state.pending)
            state.pending = []

        if (await read_state(self.store)).pending:
            await update_state(self.store, take)
        for session_id in pending:
            self.schedule(session_id)

    async def drain(self, timeout: float) -> None:
        """等待进行中与待运行的抽取，最多 timeout 秒；之后取消剩余的，把它们的会话记进 pending。"""
        for observer in self._observers.values():
            observer.stop()
        deadline = time.monotonic() + timeout
        while self._running and (left := deadline - time.monotonic()) > 0:
            await asyncio.wait(set(self._running.values()), timeout=left)
        self._stopping = True
        unfinished = sorted({*self._running, *self._again})
        for task in self._running.values():
            task.cancel()
        await asyncio.gather(*self._running.values(), *self._chores, return_exceptions=True)
        if unfinished:

            def keep(state: MemoryState) -> None:
                state.pending = sorted({*state.pending, *unfinished})

            await update_state(self.store, keep)

    # 调度（同步，不做 IO）

    def schedule(self, session_id: str) -> None:
        """调度一次抽取；同一会话已有抽取在运行时只标记，结束后再跑一次。停止后忽略。"""
        if self._stopping:
            return
        if session_id in self._running:
            self._again.add(session_id)
            return
        task = asyncio.create_task(self._extract_safely(session_id), name=f"memory-extract-{session_id}")
        self._running[session_id] = task
        task.add_done_callback(lambda _: self._finished(session_id))

    def _finished(self, session_id: str) -> None:
        self._running.pop(session_id, None)
        if session_id in self._again and not self._stopping:
            self._again.discard(session_id)
            self.schedule(session_id)

    def _chore(self, work: Coroutine[Any, Any, None]) -> None:
        task = asyncio.create_task(work)
        self._chores.add(task)
        task.add_done_callback(self._chores.discard)

    # 抽取

    async def _extract_safely(self, session_id: str) -> None:
        try:
            await self._extract(session_id)
        except asyncio.CancelledError:
            raise
        except SessionNotFoundError:
            pass
        except ModelConfigError as exc:
            if not self._model_warned:
                self._model_warned = True
                logger.warning("Memory extraction is unavailable: {}", exc.message)
        except ElloError as exc:
            logger.warning("Memory extraction for session {} failed: {} {}", session_id, exc.code.value, exc.message)
        except Exception:
            logger.exception("Memory extraction for session {} failed", session_id)

    async def _extract(self, session_id: str) -> None:
        records: list[SessionRecord] = await self._sessions.read(session_id)
        state = await read_state(self.store)
        cursor = state.sessions.get(session_id)
        window = select_window(records, cursor.extracted_seq if cursor is not None else 0)
        if not window.messages or window.wrote_memory:
            if cursor is None or cursor.extracted_seq != window.end_seq:
                await set_cursor(self.store, session_id, window.end_seq)
            return
        header = records[0]
        assert isinstance(header, HeaderRecord)
        environment = self._environment(Path(header.data.cwd))
        try:
            visible = await self.store.list(await project_root(environment))
            conversation = render_conversation(window.messages, self._policy.extract_max_window_tokens)
            agent = create_agent(
                self._definition,
                self._runtime,
                environment=environment,
                agent_id=f"memory-extract-{session_id}",
                interactive=False,
            )
            try:
                result = await agent.run(extraction_input(render_index(visible.topics), conversation))
            finally:
                await agent.aclose()
        finally:
            await environment.aclose()
        await set_cursor(self.store, session_id, window.end_seq)
        logger.info("Memory extraction for session {}: {}", session_id, result.output.strip()[:200])


class _Observer:
    """一个会话的空闲计时：运行之外每条记录都重新开始计时，到期且有新消息时调度抽取。"""

    def __init__(self, service: MemoryService, session_id: str, policy: MemoryPolicy) -> None:
        self._service = service
        self._session_id = session_id
        self._policy = policy
        self._running = False
        self._dirty = False
        self._timer: asyncio.TimerHandle | None = None

    def record(self, record: SessionRecord) -> None:
        match record.kind:
            case "run.started":
                self._running = True
                self._cancel()
                return
            case "run.ended":
                self._running = False
            case "message":
                self._dirty = True
        if not self._running:
            self._restart()

    def emit(self, event: AgentEvent) -> None:
        pass

    def stop(self) -> None:
        self._cancel()

    def _restart(self) -> None:
        self._cancel()
        if self._policy.extract:
            delay = self._policy.extract_idle_minutes * 60
            self._timer = asyncio.get_running_loop().call_later(delay, self._expired)

    def _expired(self) -> None:
        self._timer = None
        if self._dirty and not self._running:
            self._dirty = False
            self._service.schedule(self._session_id)

    def _cancel(self) -> None:
        if self._timer is not None:
            self._timer.cancel()
            self._timer = None
