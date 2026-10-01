"""Session：持久化的会话。持有一个 Agent，负责会话元数据、create/resume 和运行记录。"""

from collections.abc import AsyncIterator, Sequence
from datetime import UTC, datetime
from pathlib import Path
from types import TracebackType
from typing import Self
from uuid import uuid4

from loguru import logger
from pydantic_ai.messages import (
    ModelMessage,
    ModelRequest,
    ModelResponse,
    RetryPromptPart,
    ToolCallPart,
    ToolReturnPart,
)

from ello_server.agent import Agent, AgentEvent, AgentResult, create_agent, final_result
from ello_server.agent.events import RunCompleted, RunFailed, TerminalEvent
from ello_server.agent.tools import failed_result
from ello_server.environment import Environment
from ello_server.errors import RunBusyError, RunCancelledError

from .deps import SessionDeps
from .records import (
    CompactionRecord,
    MessageRecord,
    RunEndedData,
    RunEndedRecord,
    RunStartedData,
    RunStartedRecord,
    SessionHeader,
    SessionRecord,
    SessionUpdatedData,
    SessionUpdatedRecord,
)
from .store import SessionWriter, new_session_id

INTERRUPTED_TOOL_CALL = "Session interrupted; the tool call may or may not have run."


class Session:
    """一个会话：SessionStore 中的事实记录加上以其 writer 为 MessageLog 的 Agent。以 `async with` 使用。"""

    def __init__(self, header: SessionHeader, writer: SessionWriter, agent: Agent, environment: Environment) -> None:
        self.id = header.id
        self.header = header
        self.agent = agent
        self._writer = writer
        self._environment = environment
        self._running = False

    @classmethod
    async def create(cls, deps: SessionDeps, *, cwd: Path, agent: str, model: str | None = None) -> Self:
        """创建新会话：写入头记录，以 `deps` 提供的执行环境、定义和运行时创建 Agent。

        `agent` 是定义 ref（内置定义名或定义文件的绝对路径），写入头记录供 resume 重新加载；
        `model` 覆盖定义中的模型引用。Agent 创建失败或被取消时删除已写入的头记录。

        Raises:
            FileNotFoundError: 执行目录或定义不存在。
            ValueError: 定义不合法，或引用了不存在的工具。
            ModelConfigError: 定义引用的模型无法解析。
        """
        environment = deps.environment(cwd)
        definition = deps.definitions.load(agent)
        runtime = await deps.runtime(environment)
        definition = definition.with_defaults(runtime.defaults)
        if model is not None:
            definition = definition.model_copy(update={"model": model})
        assert definition.model is not None
        at = datetime.now(UTC)
        header = SessionHeader(
            id=new_session_id(at), created_at=at, cwd=str(environment.cwd), agent=agent, model=definition.model
        )
        writer = await deps.store.create(header)
        try:
            instance = create_agent(
                definition,
                runtime,
                environment=environment,
                log=writer,
                sources=deps.sources(environment, definition),
                agent_id=header.id,
                session_id=header.id,
            )
        except BaseException:
            await writer.close()
            await deps.store.delete(header.id)
            raise
        return cls(header, writer, instance, environment)

    @classmethod
    async def resume(
        cls, deps: SessionDeps, session_id: str, *, agent: str | None = None, model: str | None = None
    ) -> Self:
        """恢复会话：重建历史和最新 checkpoint，补齐中断留下的未配对工具调用和未结束的运行。

        `agent` 只在本次进程改用另一个定义 ref；`model` 切换会话模型并写入 `session.updated`，
        之后的 resume 继续使用。Agent 装配成功之后才写入修补记录，装配失败时会话记录不变。

        Raises:
            SessionNotFoundError: 没有该会话。
            SessionInvalidError: 会话记录缺少头记录、版本不受支持或记录损坏。
            SessionLockedError: 会话已被其他写入者占用。
            FileNotFoundError: 执行目录或定义不存在。
            ValueError: 定义不合法。
            ModelConfigError: 模型无法解析。
        """
        writer, records = await deps.store.open(session_id)
        try:
            header = records[0].data
            assert isinstance(header, SessionHeader)
            current = _session_model(records)
            history = [record.data for record in records if isinstance(record, MessageRecord)]
            repair = _pair_interrupted_calls(history)
            environment = deps.environment(Path(header.cwd))
            definition = deps.definitions.load(agent or header.agent)
            runtime = await deps.runtime(environment)
            definition = definition.with_defaults(runtime.defaults).model_copy(update={"model": model or current})
            instance = create_agent(
                definition,
                runtime,
                environment=environment,
                log=writer,
                history=history if repair is None else [*history, repair],
                checkpoint=next((r.data for r in reversed(records) if isinstance(r, CompactionRecord)), None),
                sources=deps.sources(environment, definition),
                agent_id=header.id,
                session_id=header.id,
            )
            _write_repairs(writer, records, repair)
            if model is not None and model != current:
                writer.write(SessionUpdatedData(at=datetime.now(UTC), model=model))
            await writer.sync()
        except BaseException:
            await writer.close()
            raise
        return cls(header, writer, instance, environment)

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
            self._writer.write(RunStartedData(run_id=run_id, at=datetime.now(UTC)))
            async for event in self.agent.stream(user_input, run_id=run_id):
                if isinstance(event, TerminalEvent):
                    terminal = event
                yield event
        finally:
            self._running = False
            self._writer.write(_run_ended(run_id, terminal))
            await self._writer.sync()

    async def run(self, user_input: str) -> AgentResult:
        """执行一次运行并返回最终结果。

        Raises:
            ElloError: 运行失败、超时、被取消或会话繁忙。
        """
        return await final_result(self.stream(user_input))

    async def close(self) -> None:
        """回收会话中启动的后台进程，再持久化已写入的记录并释放会话。

        回收失败只记日志，会话照常释放。
        """
        try:
            await self._environment.aclose()
        except Exception:
            logger.exception("Closing the environment of session {} failed", self.id)
        finally:
            await self._writer.close()

    async def __aenter__(self) -> Self:
        return self

    async def __aexit__(
        self, exc_type: type[BaseException] | None, exc: BaseException | None, traceback: TracebackType | None
    ) -> None:
        await self.close()


def _session_model(records: Sequence[SessionRecord]) -> str:
    """会话层的模型：最后一条 `session.updated` 的模型，没有时取头记录。"""
    updated = next((r.data for r in reversed(records) if isinstance(r, SessionUpdatedRecord)), None)
    if updated is not None:
        return updated.model
    header = records[0].data
    assert isinstance(header, SessionHeader)
    return header.model


def _write_repairs(writer: SessionWriter, records: Sequence[SessionRecord], repair: ModelRequest | None) -> None:
    if repair is not None:
        writer.append(repair)
    for run_id in _unfinished_runs(records):
        writer.write(RunEndedData(run_id=run_id, at=datetime.now(UTC), status="interrupted"))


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
