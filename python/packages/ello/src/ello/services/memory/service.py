"""MemoryService：后台记忆抽取调度与执行。

主助手任务结束进入空闲 `extract_idle_minutes` 后，从上次抽取之后的会话记录中补写记忆。一个会话同时最多一个运行中的
抽取加一个待运行：运行期间的再次触发只做标记，结束后再跑一次，读到最新的记录。抽取的失败只写日志，不影响会话。
"""

import asyncio
import time
from importlib import resources
from pathlib import Path

from loguru import logger

from ello.core.settings import MemoryPolicy
from ello_agent import AgentDefinition, AgentRuntime, create_agent
from ello_agent.errors import ElloError, ModelConfigError, SessionNotFoundError
from ello_agent.memory import MemoryStore, project_root, render_index
from ello_agent.session import EnvironmentFactory, HeaderRecord, SessionRecord, SessionStore

from .extract import extraction_input, render_conversation, select_window
from .state import MemoryState, read_state, set_cursor, update_state

EXTRACT_MAX_RUNTIME = 300.0
_PROMPT = resources.files("ello.services.memory").joinpath("prompts/extract.md").read_text(encoding="utf-8")


class MemoryService:
    """一个记忆目录上的后台抽取；进程内一个实例。"""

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
        self._idle: dict[str, asyncio.TimerHandle] = {}
        self._running: dict[str, asyncio.Task[None]] = {}
        self._again: set[str] = set()
        self._stopping = False
        self._model_warned = False

    # 进程入口

    async def start(self) -> None:
        """重新调度上次停止时未完成的抽取。"""
        if not self._policy.extract:
            return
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
        for sid in tuple(self._idle):
            self.busy(sid)
            self.schedule(sid)
        deadline = time.monotonic() + timeout
        while self._running and (left := deadline - time.monotonic()) > 0:
            await asyncio.wait(set(self._running.values()), timeout=left)
        self._stopping = True
        residual_idle = tuple(self._idle)
        for sid in residual_idle:
            self.busy(sid)
        unfinished = sorted({*self._running, *self._again, *residual_idle})
        for task in self._running.values():
            task.cancel()
        await asyncio.gather(*self._running.values(), return_exceptions=True)
        if unfinished:

            def keep(state: MemoryState) -> None:
                state.pending = sorted({*state.pending, *unfinished})

            await update_state(self.store, keep)

    # 调度（同步，不做 IO）

    def busy(self, session_id: str) -> None:
        """主助手开始处理新输入，取消尚未到期的空闲计时。"""
        if timer := self._idle.pop(session_id, None):
            timer.cancel()

    def idle(self, session_id: str) -> None:
        """主助手释放任务后再开始计时；会话可继续接收新消息。"""
        self.busy(session_id)
        if not self._policy.extract or self._stopping:
            return

        def expired() -> None:
            del self._idle[session_id]
            self.schedule(session_id)

        self._idle[session_id] = asyncio.get_running_loop().call_later(self._policy.extract_idle_minutes * 60, expired)

    def schedule(self, session_id: str) -> None:
        """调度一次抽取；同一会话已有抽取在运行时只标记，结束后再跑一次。停止后忽略。"""
        if self._stopping or not self._policy.extract:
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
            )
            try:
                await agent.run(extraction_input(render_index(visible.topics), conversation))
            finally:
                await agent.aclose()
        finally:
            await environment.aclose()
        await set_cursor(self.store, session_id, window.end_seq)
        logger.info("Memory extraction completed for session {}", session_id)
