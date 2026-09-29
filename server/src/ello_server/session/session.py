"""Session：持久化的会话。持有一个 Agent，负责会话元数据、create/resume 和运行记录。"""

import asyncio
import re
from collections.abc import AsyncIterator, Sequence
from datetime import UTC, datetime
from pathlib import Path
from types import TracebackType
from typing import Self
from uuid import uuid4

from pydantic_ai.messages import (
    ModelMessage,
    ModelRequest,
    ModelResponse,
    RetryPromptPart,
    ToolCallPart,
    ToolReturnPart,
)

from ello_server.agent import (
    Agent,
    AgentDefinition,
    AgentEvent,
    AgentResult,
    AgentRuntime,
    create_agent,
    final_result,
    load_agent_definition,
    load_builtin_definition,
)
from ello_server.agent.events import RunCompleted, RunFailed, TerminalEvent
from ello_server.agent.tools import failed_result
from ello_server.environment import LocalEnvironment
from ello_server.errors import RunBusyError, RunCancelledError, SessionNotFoundError

from .log import SessionLog
from .records import (
    CompactionRecord,
    MessageRecord,
    RunEndedData,
    RunEndedRecord,
    RunStartedData,
    RunStartedRecord,
    SessionHeader,
    SessionRecord,
)

INTERRUPTED_TOOL_CALL = "Session interrupted; the tool call may or may not have run."
_SESSION_ID = re.compile(r"[0-9a-f]+")


class Session:
    """一个会话：JSONL 事实文件加上以它为 MessageLog 的 Agent。以 `async with` 使用。"""

    def __init__(self, header: SessionHeader, log: SessionLog, agent: Agent) -> None:
        self.id = header.id
        self.header = header
        self.agent = agent
        self._log = log
        self._running = False

    @property
    def path(self) -> Path:
        """会话 JSONL 文件。"""
        return self._log.path

    @classmethod
    async def create(
        cls, *, cwd: Path, definition: AgentDefinition, runtime: AgentRuntime, agent: str = "ello"
    ) -> Self:
        """创建新会话：写入头记录，以 `LocalEnvironment(cwd)` 创建 Agent。

        `agent` 是 definition 的来源（内置定义名或定义文件的绝对路径），供 resume 重新加载。

        Raises:
            ValueError: runtime.home 未设置，或定义引用了不存在的工具。
            ModelConfigError: 定义引用的模型无法解析。
        """
        home = _home(runtime)
        environment = LocalEnvironment(cwd)
        definition = definition.with_defaults(runtime.defaults)
        assert definition.model is not None
        created_at = datetime.now(UTC)
        header = SessionHeader(
            id=uuid4().hex, created_at=created_at, cwd=str(environment.cwd), agent=agent, model=definition.model
        )
        log = await asyncio.to_thread(SessionLog.create, _session_path(home, header), header)
        try:
            instance = create_agent(definition, runtime, environment=environment, log=log)
        except BaseException:
            log.close()
            log.path.unlink()
            raise
        await log.sync()
        return cls(header, log, instance)

    @classmethod
    async def resume(
        cls,
        session_id: str,
        *,
        runtime: AgentRuntime,
        definition: AgentDefinition | None = None,
        model: str | None = None,
    ) -> Self:
        """恢复会话：重建历史和最新 checkpoint，补齐中断留下的未配对工具调用和未结束的运行，之后继续写入同一文件。

        `definition` 缺省按头记录的 `agent` 重新加载；模型引用为 `model`，缺省取头记录。

        Raises:
            SessionNotFoundError: 找不到会话文件。
            SessionInvalidError: 会话文件缺少头记录、版本不受支持或中间记录损坏。
        """
        path = _find_session(_home(runtime), session_id)
        log, records = await asyncio.to_thread(SessionLog.open, path)
        try:
            header = records[0].data
            assert isinstance(header, SessionHeader)
            history = [record.data for record in records if isinstance(record, MessageRecord)]
            checkpoint = next((r.data for r in reversed(records) if isinstance(r, CompactionRecord)), None)
            if (repair := _pair_interrupted_calls(history)) is not None:
                log.append(repair)
                history.append(repair)
            for run_id in _unfinished_runs(records):
                log.write(RunEndedData(run_id=run_id, at=datetime.now(UTC), status="interrupted"))
            await log.sync()
            definition = (definition or _load_definition(header.agent)).model_copy(
                update={"model": model or header.model}
            )
            environment = LocalEnvironment(Path(header.cwd))
            instance = create_agent(
                definition, runtime, environment=environment, log=log, history=history, checkpoint=checkpoint
            )
        except BaseException:
            log.close()
            raise
        return cls(header, log, instance)

    async def stream(self, user_input: str) -> AsyncIterator[AgentEvent]:
        """执行一次运行并产出事件；运行前后写入 `run.started` 与 `run.ended`。

        提前关闭迭代器或取消时，运行记为 cancelled。

        Raises:
            RunBusyError: 会话已有活动运行。
        """
        if self._running:
            raise RunBusyError()
        self._running = True
        run_id = uuid4().hex
        terminal: TerminalEvent | None = None
        try:
            self._log.write(RunStartedData(run_id=run_id, at=datetime.now(UTC)))
            async for event in self.agent.stream(user_input, run_id=run_id):
                if isinstance(event, TerminalEvent):
                    terminal = event
                yield event
        finally:
            self._running = False
            self._log.write(_run_ended(run_id, terminal))
            await self._log.sync()

    async def run(self, user_input: str) -> AgentResult:
        """执行一次运行并返回最终结果。

        Raises:
            ElloError: 运行失败、超时、被取消或会话繁忙。
        """
        return await final_result(self.stream(user_input))

    async def close(self) -> None:
        """把已写入的记录落盘并关闭文件。"""
        await self._log.sync()
        self._log.close()

    async def __aenter__(self) -> Self:
        return self

    async def __aexit__(
        self, exc_type: type[BaseException] | None, exc: BaseException | None, traceback: TracebackType | None
    ) -> None:
        await self.close()


def _home(runtime: AgentRuntime) -> Path:
    if runtime.home is None:
        raise ValueError("AgentRuntime.home must be set to store sessions")
    return runtime.home


def _session_path(home: Path, header: SessionHeader) -> Path:
    at = header.created_at
    return home / "sessions" / at.strftime("%Y/%m/%d") / f"session-{at:%Y-%m-%dT%H-%M-%S}-{header.id}.jsonl"


def _find_session(home: Path, session_id: str) -> Path:
    matches = (
        sorted(home.glob(f"sessions/**/session-*-{session_id}.jsonl")) if _SESSION_ID.fullmatch(session_id) else []
    )
    if not matches:
        raise SessionNotFoundError(f"Session {session_id} not found")
    return matches[0]


def _load_definition(agent: str) -> AgentDefinition:
    return load_agent_definition(Path(agent)) if Path(agent).is_absolute() else load_builtin_definition(agent)


def _pair_interrupted_calls(history: Sequence[ModelMessage]) -> ModelRequest | None:
    """最后一条 ModelResponse 中没有结果的工具调用，补为失败结果；工具不重新执行。"""
    index = next((i for i in reversed(range(len(history))) if isinstance(history[i], ModelResponse)), None)
    if index is None:
        return None
    settled = {
        part.tool_call_id
        for message in history[index + 1 :]
        for part in message.parts
        if isinstance(part, ToolReturnPart | RetryPromptPart)
    }
    calls = [part for part in history[index].parts if isinstance(part, ToolCallPart)]
    unpaired = [call for call in calls if call.tool_call_id not in settled]
    if not unpaired:
        return None
    return ModelRequest(parts=[failed_result(call, RunCancelledError(INTERRUPTED_TOOL_CALL)) for call in unpaired])


def _unfinished_runs(records: Sequence[SessionRecord]) -> list[str]:
    ended = {record.data.run_id for record in records if isinstance(record, RunEndedRecord)}
    return [
        record.data.run_id
        for record in records
        if isinstance(record, RunStartedRecord) and record.data.run_id not in ended
    ]


def _run_ended(run_id: str, terminal: TerminalEvent | None) -> RunEndedData:
    at = datetime.now(UTC)
    match terminal:
        case RunCompleted(result=result):
            return RunEndedData(run_id=run_id, at=at, status="completed", usage=result.usage)
        case RunFailed(error=error):
            return RunEndedData(run_id=run_id, at=at, status="failed", error_code=error.code)
        case _:
            return RunEndedData(run_id=run_id, at=at, status="cancelled")
