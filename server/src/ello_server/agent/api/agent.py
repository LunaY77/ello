"""Agent 公共 API：stream 与 run 共用同一条执行路径。"""

import asyncio
from collections.abc import AsyncIterator, Sequence
from pathlib import Path
from typing import cast
from uuid import uuid4

from loguru import logger
from pydantic_ai.messages import ModelMessage, ModelRequest, ModelResponse, UserPromptPart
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
from ello_server.agent.queue import QueueItem, QueueReceipt, QueueSnapshot, SteerQueue
from ello_server.agent.runtime import AgentRuntime, EventSink
from ello_server.agent.tools import (
    BUILTIN_TOOLS,
    FileReadState,
    ToolContext,
    ToolRegistry,
    ToolScheduler,
    UserInputBroker,
    UserInputResponse,
)
from ello_server.environment import Environment
from ello_server.errors import ElloError, InternalError, RunBusyError, RunCancelledError, RunTimeoutError
from ello_server.models import ResolvedModel


class Agent:
    """拥有独立上下文和输入队列；同一时刻最多一个活动运行或手动压缩。"""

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
        sinks: Sequence[EventSink] = (),
        model_settings: ModelSettings | None = None,
        agent_id: str | None = None,
        session_id: str | None = None,
        interactive: bool = True,
    ) -> None:
        """补全定义、解析模型并装配上下文、工具和循环。

        其余关键字参数属于单个会话：执行环境、消息日志、恢复出的历史、最新 compaction
        checkpoint 与裁剪水位、排在内置 source 之后的会话级 source、接收全部事件（含手动压缩）的
        会话级 sink、覆盖档案与定义的请求设置、稳定的 Agent ID（缺省随机生成，后台任务以它为所有者）
        与所属会话 ID（写入 ToolContext.session_id）。`interactive` 为 False 时去掉定义选择的工具中
        需要用户应答的工具（`requires_user`），模型看到的清单与定义没有选择它们时相同。

        Raises:
            ValueError: 定义引用了不存在的工具。
            ModelConfigError: 定义引用的模型无法解析。
        """
        self.definition = definition = definition.with_defaults(runtime.defaults)
        assert definition.model is not None and definition.tools is not None
        self.agent_id = agent_id or uuid4().hex
        names = definition.tools
        registry = ToolRegistry((*runtime.tools, *BUILTIN_TOOLS))
        if not interactive:
            dropped = [name for name in names if (tool := registry.get(name)) is not None and tool.requires_user]
            if dropped:
                logger.debug("Non-interactive agent drops {}", ", ".join(dropped))
            names = tuple(name for name in names if name not in dropped)
        self.tools = registry.select(names)
        self._user_input = UserInputBroker()
        self._runtime = runtime
        resolved = runtime.model_resolver.resolve(definition.model)
        self._image_input = resolved.image_input
        self._context_window = resolved.context_window
        self.context = ContextManager(
            _sources(definition, runtime, environment, sources),
            log=log,
            history=history,
            checkpoint=checkpoint,
            pruned_before=pruned_before,
            image_input=resolved.image_input,
        )
        self.queue = SteerQueue()
        self._sinks = (*runtime.event_sinks, *sinks)
        self._max_runtime = None if definition.max_runtime == UNLIMITED else definition.max_runtime
        self._loop = ReActLoop(
            model=resolved.model,
            settings=self._settings(resolved, model_settings),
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
                    user_input=self._user_input,
                ),
                self.queue,
            ),
            retry=runtime.retry,
            compaction=runtime.compaction,
            context_window=resolved.context_window,
            cwd=environment.cwd if environment is not None else None,
        )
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
        validate_user_input(user_input, image_input=self._image_input)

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
            self._active = None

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
        """从队列移除全部 steer 与 follow_up 并返回它们；任务完成通知与 shell 输出保留。"""
        return self.queue.withdraw()

    def respond(self, request_id: str, response: UserInputResponse) -> None:
        """回答一个挂起的 request_user_input 请求；同步完成，返回时 UserInputResolved 已发出。

        Raises:
            RequestNotPendingError: 没有该挂起请求（B2013）。
            InvalidParameterError: 回答与问题不对齐（A0004）；请求仍挂起。
        """
        self._user_input.respond(request_id, response)

    def shell_output(self, text: str, *, item_id: str, command: str, exit_code: int) -> None:
        """排入一条用户 shell 命令的输出：在下一个请求边界交付，运行收尾时仍未交付则直接进入历史。"""
        self.queue.shell_output(text, item_id=item_id, command=command, exit_code=exit_code)

    def append(self, request: ModelRequest) -> None:
        """空闲时把一条只含用户输入的请求追加进历史（经 MessageLog 写入），不开始运行。

        Raises:
            RunBusyError: 有活动运行或手动压缩。
            ValueError: 请求中含有用户输入以外的 part。
        """
        if self._active is not None:
            raise RunBusyError()
        if not all(isinstance(part, UserPromptPart) for part in request.parts):
            raise ValueError("Only user prompt parts can be appended")
        self.context.append(request)

    def update(self, resolved: ResolvedModel, model_settings: ModelSettings | None = None) -> None:
        """从下一次模型请求起改用 `resolved` 与合并后的请求设置；进行中的请求不受影响。

        同时更新上下文窗口、自动压缩阈值与图片能力。
        """
        self._image_input = resolved.image_input
        self._context_window = resolved.context_window
        self.context.image_input = resolved.image_input
        self._loop.update(resolved.model, self._settings(resolved, model_settings), resolved.context_window)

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
        self._active = task = asyncio.create_task(self._loop.compactor.compact("manual", recorder, instructions))
        try:
            return await task
        except asyncio.CancelledError:
            current = asyncio.current_task()
            if current is not None and current.cancelling():
                raise
            raise RunCancelledError() from None  # cancel() 取消的是压缩，不是调用方
        finally:
            self._active = None

    async def cancel(self) -> None:
        """取消当前运行或手动压缩；未完成的工具调用以已取消结果收口。"""
        if self._active is not None:
            self._active.cancel()

    async def aclose(self) -> None:
        """取消并等待本 Agent 拥有的全部后台任务；之后到达的完成通知被丢弃。"""
        self.queue.close()
        await self._runtime.task_registry.cancel_owner(self.agent_id)

    def _settings(self, resolved: ResolvedModel, override: ModelSettings | None) -> ModelSettings:
        return cast(ModelSettings, {**resolved.settings, **(self.definition.model_settings or {}), **(override or {})})

    async def _drive(self, state: RunState) -> None:
        state.emit(RunStarted())
        deadline = asyncio.timeout(self._max_runtime)
        try:
            async with deadline:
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

    def record_response(self, response: ModelResponse) -> None:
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
        sinks: Sequence[EventSink] = (),
        model_settings: ModelSettings | None = None,
        agent_id: str | None = None,
        session_id: str | None = None,
        interactive: bool = True,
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
            interactive=interactive,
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
        sinks: Sequence[EventSink] = (),
        model_settings: ModelSettings | None = None,
        agent_id: str | None = None,
        session_id: str | None = None,
        interactive: bool = True,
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
            interactive=interactive,
        )


create_agent = _CreateAgent()


__all__ = ["Agent", "create_agent", "final_result"]
