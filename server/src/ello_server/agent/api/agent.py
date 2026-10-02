"""Agent 公共 API：stream 与 run 共用同一条执行路径。"""

import asyncio
from collections.abc import AsyncIterator, Sequence
from pathlib import Path
from typing import cast
from uuid import uuid4

from loguru import logger
from pydantic_ai.messages import ModelMessage, ModelResponse
from pydantic_ai.settings import ModelSettings

from ello_server.agent.context import (
    Checkpoint,
    ContextManager,
    EnvironmentInfoSource,
    MessageLog,
    MessageSource,
    ProjectInstructionsSource,
    SystemPromptSource,
)
from ello_server.agent.definition import UNLIMITED, AgentDefinition, load_agent_definition
from ello_server.agent.events import (
    AgentEvent,
    AgentResult,
    ContextCompacted,
    RunCancelled,
    RunCompleted,
    RunFailed,
    RunStarted,
    TerminalEvent,
)
from ello_server.agent.images import UserInput, validate_user_input
from ello_server.agent.loop import ReActLoop, RunState
from ello_server.agent.queue import QueueReceipt, QueueSnapshot, SteerQueue
from ello_server.agent.runtime import AgentRuntime
from ello_server.agent.tools import BUILTIN_TOOLS, FileReadState, ToolContext, ToolRegistry, ToolScheduler
from ello_server.environment import Environment
from ello_server.errors import ElloError, InternalError, RunBusyError, RunCancelledError, RunTimeoutError


class Agent:
    """拥有独立上下文和输入队列；同一时刻最多一个活动运行。"""

    def __init__(
        self,
        definition: AgentDefinition,
        runtime: AgentRuntime,
        *,
        environment: Environment | None = None,
        log: MessageLog | None = None,
        history: Sequence[ModelMessage] = (),
        checkpoint: Checkpoint | None = None,
        pruned_before: int = 0,
        sources: Sequence[MessageSource] = (),
        agent_id: str | None = None,
        session_id: str | None = None,
    ) -> None:
        """补全定义、解析模型并装配上下文、工具和循环。

        其余关键字参数属于单个会话：执行环境、消息日志、恢复出的历史、最新 compaction
        checkpoint 与裁剪水位、排在内置 source 之后的会话级 source、稳定的 Agent ID（缺省随机生成，
        后台任务以它为所有者）与所属会话 ID（写入 ToolContext.session_id）。

        Raises:
            ValueError: 定义引用了不存在的工具。
            ModelConfigError: 定义引用的模型无法解析。
        """
        self.definition = definition = definition.with_defaults(runtime.defaults)
        assert definition.model is not None and definition.tools is not None
        self.agent_id = agent_id or uuid4().hex
        self.tools = ToolRegistry((*runtime.tools, *BUILTIN_TOOLS)).select(definition.tools)
        resolved = runtime.model_resolver.resolve(definition.model)
        self._image_input = resolved.image_input
        self.context = ContextManager(
            _sources(definition, runtime, environment, sources),
            log=log,
            history=history,
            checkpoint=checkpoint,
            pruned_before=pruned_before,
            image_input=resolved.image_input,
        )
        self.queue = SteerQueue()
        self._sinks = runtime.event_sinks
        self._max_runtime = None if definition.max_runtime == UNLIMITED else definition.max_runtime
        self._loop = ReActLoop(
            model=resolved.model,
            settings=cast(ModelSettings, {**resolved.settings, **(definition.model_settings or {})}),
            tools=self.tools,
            context=self.context,
            queue=self.queue,
            scheduler=ToolScheduler(
                self.tools,
                ToolContext(
                    self.agent_id,
                    runtime.task_registry,
                    FileReadState(),
                    environment,
                    session_id=session_id,
                    user_dir=runtime.user_dir,
                ),
                self.queue,
            ),
            retry=runtime.retry,
            compaction=runtime.compaction,
            context_window=resolved.context_window,
            cwd=environment.cwd if environment is not None else None,
        )
        self._active: asyncio.Task[object] | None = None

    def validate_input(self, user_input: UserInput) -> None:
        """校验用户输入能否交给当前模型；不改变任何状态。

        Raises:
            InvalidInputError: 空序列、不支持的元素、非法或超限的图片。
            ImageInputUnsupportedError: 输入含图片而当前模型不接受图片。
        """
        validate_user_input(user_input, image_input=self._image_input)

    async def stream(self, user_input: UserInput, *, run_id: str | None = None) -> AsyncIterator[AgentEvent]:
        """执行一次运行，按序产出事件，最后一个事件是 RunCompleted、RunFailed 或 RunCancelled。

        运行在独立的 task 中推进；提前关闭迭代器会取消该运行。`run_id` 缺省时自动生成。
        输入在运行开始前校验，失败时不产生事件和历史。

        Raises:
            RunBusyError: 已有活动运行；新增输入请使用 steer 或 follow_up。
            InvalidInputError: 输入格式非法。
            ImageInputUnsupportedError: 输入含图片而当前模型不接受图片。
        """
        if self._active is not None:
            raise RunBusyError()
        self.validate_input(user_input)
        state = RunState(user_input, self.definition.max_turns, self._sinks, run_id or uuid4().hex)
        self._active = task = asyncio.create_task(self._drive(state))
        try:
            while (event := await state.events.get()) is not None:
                yield event
        finally:
            task.cancel()
            await asyncio.gather(task, return_exceptions=True)
            self._active = None

    async def run(self, user_input: UserInput, *, run_id: str | None = None) -> AgentResult:
        """执行一次运行并返回最终结果。

        Raises:
            ElloError: 输入非法、运行失败、超时、被取消或实例繁忙。
        """
        return await final_result(self.stream(user_input, run_id=run_id))

    async def steer(self, content: UserInput, idempotency_id: str | None = None) -> QueueReceipt:
        """在下一次模型请求前交付输入；当前 blocking 工具会先完成。

        Raises:
            InvalidInputError: 输入格式非法；不入队。
            ImageInputUnsupportedError: 输入含图片而当前模型不接受图片；不入队。
        """
        self.validate_input(content)
        return self.queue.steer(content, idempotency_id)

    async def follow_up(self, content: UserInput, idempotency_id: str | None = None) -> QueueReceipt:
        """在当前运行结束后交付输入；空闲时立即进入历史。

        Raises:
            InvalidInputError: 输入格式非法；不入队。
            ImageInputUnsupportedError: 输入含图片而当前模型不接受图片；不入队。
        """
        self.validate_input(content)
        receipt = self.queue.follow_up(content, idempotency_id)
        if self._active is None:
            self._loop.deliver_follow_up()
        return receipt

    async def queue_state(self) -> QueueSnapshot:
        """仍待交付的输入。"""
        return self.queue.snapshot()

    async def compact(self, instructions: str | None = None) -> ContextCompacted:
        """空闲时手动压缩上下文；`instructions` 是追加给摘要的侧重要求。

        Raises:
            RunBusyError: 有活动运行。
            ElloError: 压缩失败。
        """
        if self._active is not None:
            raise RunBusyError()
        self._active = task = asyncio.create_task(self._loop.compactor.compact("manual", _DETACHED, instructions))
        try:
            return await task
        finally:
            self._active = None

    async def cancel(self) -> None:
        """取消当前运行；未完成的工具调用以已取消结果收口。"""
        if self._active is not None:
            self._active.cancel()

    async def _drive(self, state: RunState) -> None:
        state.emit(RunStarted())
        deadline = asyncio.timeout(self._max_runtime)
        try:
            async with deadline:
                result = await self._loop.run(state)
        except asyncio.CancelledError:
            state.emit(RunCancelled())
        except Exception as exc:
            state.emit(RunFailed(error=RunTimeoutError() if deadline.expired() else _public_error(exc)))
        else:
            state.emit(RunCompleted(result=result))
        finally:
            self._loop.deliver_follow_up()
            state.close()


class _Detached:
    """手动压缩不属于任何运行：事件不进入事件流，摘要请求的用量不计入运行。"""

    def emit(self, event: AgentEvent) -> None:
        pass

    def record_response(self, response: ModelResponse) -> None:
        pass


_DETACHED = _Detached()


async def final_result(events: AsyncIterator[AgentEvent]) -> AgentResult:
    """消费一条运行事件流，返回成功结果。

    Raises:
        ElloError: 运行以 RunFailed 结束时抛出其错误；被取消时抛出 RunCancelledError。
    """
    terminal: TerminalEvent | None = None
    async for event in events:
        if isinstance(event, TerminalEvent):
            terminal = event
    match terminal:
        case RunCompleted(result=result):
            return result
        case RunFailed(error=error):
            raise error
        case _:
            raise RunCancelledError()


def _sources(
    definition: AgentDefinition,
    runtime: AgentRuntime,
    environment: Environment | None,
    session: Sequence[MessageSource],
) -> tuple[MessageSource, ...]:
    builtin: tuple[MessageSource, ...] = ()
    if environment is not None:
        builtin = (ProjectInstructionsSource(environment, runtime.user_dir), EnvironmentInfoSource(environment))
    return (SystemPromptSource(definition.prompt), *builtin, *session)


def _public_error(exc: Exception) -> ElloError:
    if isinstance(exc, ElloError):
        logger.opt(exception=exc).warning("Agent run failed: {}", exc.code.value)
        return exc
    logger.opt(exception=exc).error("Agent run failed unexpectedly")
    return InternalError(exc)


class _CreateAgent:
    """`create_agent(definition, runtime, **session)` 是核心装配入口；`create_agent.from_file` 先加载定义文件。

    `runtime` 是 Engine 级共享依赖；`environment` 等关键字参数属于单个会话。
    """

    def __call__(
        self,
        definition: AgentDefinition,
        runtime: AgentRuntime,
        *,
        environment: Environment | None = None,
        log: MessageLog | None = None,
        history: Sequence[ModelMessage] = (),
        checkpoint: Checkpoint | None = None,
        pruned_before: int = 0,
        sources: Sequence[MessageSource] = (),
        agent_id: str | None = None,
        session_id: str | None = None,
    ) -> Agent:
        """从定义、共享依赖和会话级依赖创建 Agent。"""
        return Agent(
            definition,
            runtime,
            environment=environment,
            log=log,
            history=history,
            checkpoint=checkpoint,
            pruned_before=pruned_before,
            sources=sources,
            agent_id=agent_id,
            session_id=session_id,
        )

    def from_file(
        self,
        path: Path,
        runtime: AgentRuntime,
        *,
        environment: Environment | None = None,
        log: MessageLog | None = None,
        history: Sequence[ModelMessage] = (),
        checkpoint: Checkpoint | None = None,
        pruned_before: int = 0,
        sources: Sequence[MessageSource] = (),
        agent_id: str | None = None,
        session_id: str | None = None,
    ) -> Agent:
        """从 Markdown 定义文件创建 Agent。"""
        return self(
            load_agent_definition(path),
            runtime,
            environment=environment,
            log=log,
            history=history,
            checkpoint=checkpoint,
            pruned_before=pruned_before,
            sources=sources,
            agent_id=agent_id,
            session_id=session_id,
        )


create_agent = _CreateAgent()


__all__ = ["Agent", "create_agent", "final_result"]
