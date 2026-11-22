"""Agent 公共 API：stream 与 run 共用同一条执行路径。"""

import asyncio
from collections.abc import AsyncIterator, Mapping, Sequence
from pathlib import Path
from typing import Any
from uuid import uuid4

from loguru import logger

from ello_agent.context import (
    Checkpoint,
    ContextManager,
    EnvironmentInfoSource,
    MessageLog,
    MessageSource,
    ProjectInstructionsSource,
    SystemPromptSource,
)
from ello_agent.definition import UNLIMITED, AgentDefinition, load_agent_definition
from ello_agent.environment import Environment
from ello_agent.errors import ElloError, InternalError, RunBusyError, RunCancelledError, RunTimeoutError
from ello_agent.events import (
    AgentEvent,
    AgentResult,
    ContextCompacted,
    RunCancelled,
    RunCompleted,
    RunFailed,
    RunStarted,
    TerminalEvent,
)
from ello_agent.images import UserInput, validate_user_input
from ello_agent.loop import ReActLoop, RunState
from ello_agent.messages import Message
from ello_agent.models import ResolvedModel
from ello_agent.models.base import RunModelResolver
from ello_agent.queue import QueueItem, QueueReceipt, QueueSnapshot, SteerQueue
from ello_agent.runtime import AgentRuntime, EventSink
from ello_agent.tools import (
    BUILTIN_TOOLS,
    FileReadState,
    ToolContext,
    ToolRegistry,
    ToolScheduler,
)


class Agent:
    """拥有独立上下文和输入队列；同一时刻最多一个活动运行或手动压缩。"""

    def __init__(
        self,
        definition: AgentDefinition,
        runtime: AgentRuntime,
        *,
        environment: Environment | None = None,
        log: MessageLog | None = None,
        history: Sequence[Message] = (),
        checkpoint: Checkpoint | None = None,
        pruned_before: int = 0,
        sources: Sequence[MessageSource] = (),
        sinks: Sequence[EventSink] = (),
        model_settings: Mapping[str, Any] | None = None,
        agent_id: str | None = None,
        session_id: str | None = None,
    ) -> None:
        """补全定义、解析模型并装配上下文、工具和循环。

        其余关键字参数属于单个会话：执行环境、消息日志、恢复出的历史、最新 compaction
        checkpoint 与裁剪水位、排在内置 source 之后的会话级 source、接收全部事件（含手动压缩）的
        会话级 sink、覆盖档案与定义的 Responses 请求参数（值为 None 表示删去该参数）、
        稳定的 Agent ID（缺省随机生成，后台任务以它为所有者）
        与所属会话 ID（写入 ToolContext.session_id）。

        Raises:
            ValueError: 定义引用了不存在的工具。
            ModelConfigError: 定义引用的模型无法解析。
        """
        self.definition = definition = definition.with_defaults(runtime.defaults)
        assert definition.model is not None and definition.tools is not None
        self.agent_id = agent_id or uuid4().hex
        self.tools = ToolRegistry((*runtime.tools, *BUILTIN_TOOLS)).select(definition.tools)
        self._runtime = runtime
        resolver = runtime.model_resolver
        self._run_resolver = resolver if isinstance(resolver, RunModelResolver) else None
        self._model_ref = definition.model
        self._model_settings = model_settings
        resolved = None if self._run_resolver else resolver.resolve(definition.model)
        self._image_input = resolved.image_input if resolved else True
        self._context_window = resolved.context_window if resolved else None
        self.context = ContextManager(
            _sources(definition, runtime, environment, sources),
            log=log,
            history=history,
            checkpoint=checkpoint,
            pruned_before=pruned_before,
            image_input=self._image_input,
        )
        self.queue = SteerQueue()
        self._sinks = (*runtime.event_sinks, *sinks)
        self._max_runtime = None if definition.max_runtime == UNLIMITED else definition.max_runtime
        self._loop = ReActLoop(
            model=self._with_overrides(resolved, model_settings) if resolved else None,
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
                    library=runtime.library,
                ),
                self.queue,
            ),
            retry=runtime.retry,
            compaction=runtime.compaction,
            cwd=environment.cwd if environment is not None else None,
        )
        self._pending_model: ResolvedModel | None = None
        self._active: asyncio.Task[object] | None = None

    @property
    def busy(self) -> bool:
        """是否有活动运行或手动压缩。"""
        return self._active is not None

    @property
    def context_window(self) -> int | None:
        """当前模型的上下文窗口：min(档案 context_window, max_context_tokens)；档案未声明时为 None。"""
        limit = self._runtime.compaction.max_context_tokens
        if self._context_window is None or limit == UNLIMITED:
            return self._context_window
        return min(self._context_window, limit)

    async def context_tokens(self) -> int:
        """当前请求视图的 token 用量，与自动压缩的计量相同。"""
        return await self._loop.compactor.used_tokens()

    def validate_input(self, user_input: UserInput) -> None:
        """校验用户输入能否交给当前模型；不改变任何状态。

        Raises:
            InvalidInputError: 空序列、不支持的元素、非法或超限的图片。
            ImageInputUnsupportedError: 输入含图片而当前模型不接受图片。
        """
        validate_user_input(user_input, image_input=True if self._run_resolver and not self.busy else self._image_input)

    async def stream(self, user_input: UserInput | None, *, run_id: str | None = None) -> AsyncIterator[AgentEvent]:
        """执行一次运行，按序产出事件，最后一个事件是 RunCompleted、RunFailed 或 RunCancelled。

        运行的第一次模型请求交付 `user_input`（非 None 时排在最前）与队列中的全部输入；`user_input`
        为 None 时运行从队列开始。运行在独立的 task 中推进；提前关闭迭代器会取消该运行。`run_id`
        缺省时自动生成。输入在运行开始前校验，失败时不产生事件和历史。

        Raises:
            RunBusyError: 已有活动运行或手动压缩；新增输入请使用 steer 或 follow_up。
            InvalidInputError: 输入格式非法。
            ImageInputUnsupportedError: 输入含图片而当前模型不接受图片。
            ValueError: `user_input` 为 None 而队列为空。
        """
        if self._active is not None:
            raise RunBusyError()
        if user_input is not None:
            self.validate_input(user_input)
        elif not self.queue.has_pending():
            raise ValueError("Nothing to run: no input and the queue is empty")
        state = RunState(user_input, self.definition.max_turns, self._sinks, run_id or uuid4().hex)
        self._active = task = asyncio.create_task(self._drive(state))
        try:
            while (event := await state.events.get()) is not None:
                yield event
        finally:
            task.cancel()
            await asyncio.gather(task, return_exceptions=True)
            self._finish_operation()

    async def run(self, user_input: UserInput | None, *, run_id: str | None = None) -> AgentResult:
        """执行一次运行并返回最终结果。

        Raises:
            ElloError: 输入非法、运行失败、超时、被取消或实例繁忙。
        """
        return await final_result(self.stream(user_input, run_id=run_id))

    async def steer(self, content: UserInput, idempotency_id: str | None = None) -> QueueReceipt:
        """在下一次模型请求前交付输入；当前 blocking 工具会先完成。空闲时留在队列，由下一次运行交付。

        Raises:
            InvalidInputError: 输入格式非法；不入队。
            ImageInputUnsupportedError: 输入含图片而当前模型不接受图片；不入队。
        """
        self.validate_input(content)
        return self.queue.steer(content, idempotency_id)

    async def follow_up(self, content: UserInput, idempotency_id: str | None = None) -> QueueReceipt:
        """在当前运行结束后交付输入：作为下一次运行的首批。

        Raises:
            InvalidInputError: 输入格式非法；不入队。
            ImageInputUnsupportedError: 输入含图片而当前模型不接受图片；不入队。
        """
        self.validate_input(content)
        return self.queue.follow_up(content, idempotency_id)

    async def wait_input(self) -> None:
        """队列非空时返回，不取出队列项。"""
        await self.queue.wait_nonempty()

    def withdraw_inputs(self) -> tuple[QueueItem, ...]:
        """从队列移除全部 steer 与 follow_up 并返回它们；任务完成通知保留。"""
        return self.queue.withdraw()

    def append(self, message: Message) -> None:
        """空闲时把一条 user 消息追加进历史（经 MessageLog 写入），不开始运行。

        Raises:
            RunBusyError: 有活动运行或手动压缩。
            ValueError: 不是 user 消息。
        """
        if self._active is not None:
            raise RunBusyError()
        if message.role != "user":
            raise ValueError("Only user messages can be appended")
        self.context.append(message)

    def update(self, resolved: ResolvedModel, model_settings: Mapping[str, Any] | None = None) -> None:
        """选择之后运行的模型；当前运行的压缩、工具往返和图片投影使用同一快照。"""
        model = self._with_overrides(resolved, model_settings)
        if self.busy:
            self._pending_model = model
        else:
            self._apply_model(model)

    def _finish_operation(self) -> None:
        self._active = None
        if self._pending_model is not None:
            self._apply_model(self._pending_model)
            self._pending_model = None

    def _apply_model(self, resolved: ResolvedModel) -> None:
        self._image_input = resolved.image_input
        self._context_window = resolved.context_window
        self.context.image_input = resolved.image_input
        self._loop.update(resolved)

    def select_model(self, ref: str, settings: Mapping[str, Any] | None = None) -> None:
        """登记下次运行的模型引用和覆盖设置。"""
        self._model_ref, self._model_settings = ref, settings

    async def _refresh_model(self) -> None:
        if self._run_resolver is not None:
            model = await self._run_resolver.for_run(self._model_ref)
            self._apply_model(self._with_overrides(model, self._model_settings))

    async def queue_state(self) -> QueueSnapshot:
        """仍待交付的输入。"""
        return self.queue.snapshot()

    async def compact(self, instructions: str | None = None) -> ContextCompacted:
        """空闲时手动压缩上下文；`instructions` 是追加给摘要的侧重要求。事件经 sink 发出，`run_id` 为空。

        Raises:
            RunBusyError: 有活动运行或手动压缩。
            RunCancelledError: 被 cancel() 取消。
            ElloError: 压缩失败。
        """
        if self._active is not None:
            raise RunBusyError()
        recorder = _Detached(self._sinks)

        async def perform() -> ContextCompacted:
            await self._refresh_model()
            return await self._loop.compactor.compact("manual", recorder, instructions)

        self._active = task = asyncio.create_task(perform())
        try:
            return await task
        except asyncio.CancelledError:
            current = asyncio.current_task()
            if current is not None and current.cancelling():
                raise
            raise RunCancelledError() from None  # cancel() 取消的是压缩，不是调用方
        finally:
            self._finish_operation()

    async def cancel(self) -> None:
        """取消当前运行或手动压缩；未完成的工具调用以已取消结果收口。"""
        if self._active is not None:
            self._active.cancel()

    async def aclose(self) -> None:
        """取消并等待本 Agent 拥有的全部后台任务；之后到达的完成通知被丢弃。"""
        self.queue.close()
        await self._runtime.task_registry.cancel_owner(self.agent_id)

    def _with_overrides(self, resolved: ResolvedModel, override: Mapping[str, Any] | None) -> ResolvedModel:
        return resolved.with_params(self.definition.model_settings, override)

    async def _drive(self, state: RunState) -> None:
        state.emit(RunStarted())
        deadline = asyncio.timeout(self._max_runtime)
        try:
            async with deadline:
                await self._refresh_model()
                if self._run_resolver and state.user_input is not None:
                    self.validate_input(state.user_input)
                result = await self._loop.run(state)
        except asyncio.CancelledError:
            state.emit(RunCancelled(aborted_usage=self._loop.aborted_usage()))
        except Exception as exc:
            error = RunTimeoutError() if deadline.expired() else _public_error(exc)
            state.emit(RunFailed(error=error, aborted_usage=self._loop.aborted_usage()))
        else:
            state.emit(RunCompleted(result=result))
        finally:
            state.close()


class _Detached:
    """手动压缩不属于任何运行：事件只交给会话级 sink，摘要请求的用量由 checkpoint 承载。"""

    def __init__(self, sinks: Sequence[EventSink]) -> None:
        self._sinks = sinks

    def emit(self, event: AgentEvent) -> None:
        for sink in self._sinks:
            sink.emit(event)

    def record_response(self, response: Message) -> None:
        pass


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
        builtin = (ProjectInstructionsSource(environment, runtime.library), EnvironmentInfoSource(environment))
    return (SystemPromptSource(definition.prompt), *builtin, *session)


def _public_error(exc: Exception) -> ElloError:
    if isinstance(exc, ElloError):
        logger.opt(exception=exc).warning("Agent run failed: {}", exc.code.value)
        return exc
    logger.opt(exception=exc).error("Agent run failed unexpectedly")
    return InternalError(exc)


class _CreateAgent:
    """`create_agent(definition, runtime, **session)` 是核心装配入口；`create_agent.from_file` 先加载定义文件。

    `runtime` 是进程级共享依赖；`environment` 等关键字参数属于单个会话。
    """

    def __call__(
        self,
        definition: AgentDefinition,
        runtime: AgentRuntime,
        *,
        environment: Environment | None = None,
        log: MessageLog | None = None,
        history: Sequence[Message] = (),
        checkpoint: Checkpoint | None = None,
        pruned_before: int = 0,
        sources: Sequence[MessageSource] = (),
        sinks: Sequence[EventSink] = (),
        model_settings: Mapping[str, Any] | None = None,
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
            sinks=sinks,
            model_settings=model_settings,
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
        history: Sequence[Message] = (),
        checkpoint: Checkpoint | None = None,
        pruned_before: int = 0,
        sources: Sequence[MessageSource] = (),
        sinks: Sequence[EventSink] = (),
        model_settings: Mapping[str, Any] | None = None,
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
            sinks=sinks,
            model_settings=model_settings,
            agent_id=agent_id,
            session_id=session_id,
        )


create_agent = _CreateAgent()


__all__ = ["Agent", "create_agent", "final_result"]
