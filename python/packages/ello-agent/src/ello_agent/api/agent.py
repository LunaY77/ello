"""Agent 公共 API：stream 与 run 共用同一条执行路径。"""

import asyncio
import time
from collections.abc import AsyncGenerator, AsyncIterator, Mapping, Sequence
from contextlib import asynccontextmanager
from dataclasses import dataclass
from pathlib import Path
from typing import Any, Literal, Self, TypedDict, Unpack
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
from ello_agent.definition import UNLIMITED, AgentSpec, load_agent_definition, load_agent_spec
from ello_agent.environment import Environment
from ello_agent.errors import (
    ElloError,
    InternalError,
    InvalidInputError,
    InvalidParameterError,
    RunBusyError,
    RunCancelledError,
    RunTimeoutError,
)
from ello_agent.events import (
    AgentEvent,
    AgentResult,
    ContextCompacted,
    ModelCompleted,
    RunCancelled,
    RunCompleted,
    RunFailed,
    RunStarted,
    SubagentCompleted,
    SubagentProgress,
    SubagentStarted,
    TerminalEvent,
    ToolCalled,
)
from ello_agent.images import UserInput, validate_user_input
from ello_agent.loop import ReActLoop, RunState
from ello_agent.messages import Message, UsageTotals
from ello_agent.models import ResolvedModel
from ello_agent.queue import QueueItem, QueueReceipt, QueueSnapshot, SteerQueue
from ello_agent.runtime import AgentRuntime, EventSink
from ello_agent.tools import (
    FileReadState,
    ToolContext,
    ToolScheduler,
)
from ello_agent.tools.builtin.spawn_subagent import (
    MAX_SUBAGENT_CONCURRENCY,
    SpawnSubagentOutput,
    SubagentModelTier,
    SubagentRole,
)


@dataclass(frozen=True)
class AgentConfig:
    """单个会话级别的 Agent 装配参数。"""

    environment: Environment | None = None
    log: MessageLog | None = None
    history: Sequence[Message] = ()
    checkpoint: Checkpoint | None = None
    pruned_before: int = 0
    message_node_ids: Sequence[str] = ()
    sources: Sequence[MessageSource] = ()
    sinks: Sequence[EventSink] = ()
    model_settings: Mapping[str, Any] | None = None
    agent_id: str | None = None
    session_id: str | None = None
    subagent_depth: int = 0


class _AgentOptions(TypedDict, total=False):
    environment: Environment | None
    log: MessageLog | None
    history: Sequence[Message]
    checkpoint: Checkpoint | None
    pruned_before: int
    message_node_ids: Sequence[str]
    sources: Sequence[MessageSource]
    sinks: Sequence[EventSink]
    model_settings: Mapping[str, Any] | None
    agent_id: str | None
    session_id: str | None
    subagent_depth: int


class Agent:
    """拥有独立上下文和输入队列；同一时刻最多一个活动运行或手动压缩。"""

    def __init__(
        self,
        definition: AgentSpec,
        runtime: AgentRuntime,
        config: AgentConfig | None = None,
        **kwargs: Unpack[_AgentOptions],
    ) -> None:
        """补全规格并装配上下文、工具和循环。

        Raises:
            InvalidParameterError: 规格缺少 model 或 tools。
            ValueError: 规格引用了不存在的工具。
        """
        cfg = config if config is not None else AgentConfig(**kwargs)
        self.spec: AgentSpec = definition.with_defaults(runtime.defaults)
        self.definition: AgentSpec = self.spec
        definition = self.spec
        if definition.model is None or definition.tools is None:
            raise InvalidParameterError("Agent definition must specify model and tools")
        self.agent_id = cfg.agent_id or uuid4().hex
        self._session_id = cfg.session_id
        self.tools = runtime.select_tools(definition.tools)
        self._runtime = runtime
        self._model_ref = definition.model
        self._model_settings = cfg.model_settings
        self._image_input = True
        self._context_window: int | None = None
        self._model_resolved = False
        self._environment = cfg.environment
        self._subagent_depth = cfg.subagent_depth
        self._subagent_semaphore = asyncio.Semaphore(MAX_SUBAGENT_CONCURRENCY)
        self._current_state: RunState | None = None
        self._file_state = FileReadState()
        self.context = ContextManager(
            _sources(definition, runtime, cfg.environment, cfg.sources),
            log=cfg.log,
            history=cfg.history,
            checkpoint=cfg.checkpoint,
            pruned_before=cfg.pruned_before,
            message_node_ids=cfg.message_node_ids,
            image_input=self._image_input,
            cwd=cfg.environment.cwd if cfg.environment is not None else None,
        )
        self.queue = SteerQueue()
        self._sinks = (*runtime.event_sinks, *cfg.sinks)
        self._max_runtime = None if definition.max_runtime == UNLIMITED else definition.max_runtime
        self._max_turns = None if definition.max_turns == UNLIMITED else definition.max_turns
        self._loop = ReActLoop(
            model=None,
            tools=self.tools,
            context=self.context,
            queue=self.queue,
            scheduler=ToolScheduler(
                self.tools,
                ToolContext(
                    self.agent_id,
                    runtime.task_registry,
                    self._file_state,
                    cfg.environment,
                    session_id=cfg.session_id,
                    library=runtime.library,
                    web_search=runtime.web_search,
                    allowed_skills=definition.allowed_skills,
                    secret_resolver=runtime.secret_resolver,
                    ledger=self.context.ledger,
                    subagent_depth=cfg.subagent_depth,
                    subagent_semaphore=self._subagent_semaphore,
                    subagent_runner=self._run_subagent,
                ),
                self.queue,
                runtime.tool_gate,
            ),
            retry=runtime.retry,
            compaction=runtime.compaction,
            cwd=cfg.environment.cwd if cfg.environment is not None else None,
            session_id=cfg.session_id,
        )
        self._active: asyncio.Task[object] | None = None

    @classmethod
    def from_spec(
        cls,
        path: Path,
        runtime: AgentRuntime,
        config: AgentConfig | None = None,
        **kwargs: Unpack[_AgentOptions],
    ) -> Self:
        """从纯内核 Markdown 规格文件创建 Agent。"""
        return cls(load_agent_spec(path), runtime, config=config, **kwargs)

    @classmethod
    def from_file(
        cls,
        path: Path,
        runtime: AgentRuntime,
        config: AgentConfig | None = None,
        **kwargs: Unpack[_AgentOptions],
    ) -> Self:
        """从 Markdown 定义文件创建 Agent。"""
        return cls(load_agent_definition(path), runtime, config=config, **kwargs)

    @property
    def busy(self) -> bool:
        """是否有活动运行或手动压缩。"""
        return self._active is not None

    @property
    def context_window(self) -> int | None:
        """当前模型的上下文窗口：min(档案 context_window, max_context_tokens)；档案未声明时为 None。"""
        limit = self._runtime.compaction.max_context_tokens
        if self._context_window is None or limit is None:
            return self._context_window
        return min(self._context_window, limit)

    async def context_tokens(self) -> int:
        """当前请求视图的 token 用量，与自动压缩的计量相同。"""
        return await self.context.compactor.used_tokens()

    def validate_input(self, user_input: UserInput) -> None:
        """校验用户输入能否交给当前模型；不改变任何状态。

        Raises:
            InvalidInputError: 空序列、不支持的元素、非法或超限的图片。
            ImageInputUnsupportedError: 输入含图片而当前模型不接受图片。
        """
        validate_user_input(user_input, image_input=self._image_input)

    @asynccontextmanager
    async def _exclusive_operation(self, task: asyncio.Task[object]) -> AsyncGenerator[None]:
        if self._active is not None:
            task.cancel()
            await asyncio.gather(task, return_exceptions=True)
            raise RunBusyError()
        self._active = task
        try:
            yield
        finally:
            self._active = None

    async def stream(self, user_input: UserInput | None, *, run_id: str | None = None) -> AsyncIterator[AgentEvent]:
        """执行一次运行，按序产出事件，最后一个事件是 RunCompleted、RunFailed 或 RunCancelled。

        Raises:
            RunBusyError: 已有活动运行或手动压缩；新增输入请使用 steer 或 follow_up。
            InvalidInputError: 输入格式非法，或 `user_input` 为 None 而队列为空。
            ImageInputUnsupportedError: 输入含图片而当前模型不接受图片。
        """
        if self._active is not None:
            raise RunBusyError()
        if user_input is not None:
            self.validate_input(user_input)
        elif not self.queue.has_pending():
            raise InvalidInputError("Nothing to run: no input and the queue is empty")
        state = RunState(user_input, self._max_turns, self._sinks, run_id or uuid4().hex)
        task = asyncio.create_task(self._drive(state))
        async with self._exclusive_operation(task):
            try:
                while (event := await state.events.get()) is not None:
                    yield event
            finally:
                task.cancel()
                await asyncio.gather(task, return_exceptions=True)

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
        if not self.busy and not self._model_resolved:
            await self._refresh_model()
        self.validate_input(content)
        return self.queue.steer(content, idempotency_id)

    async def follow_up(self, content: UserInput, idempotency_id: str | None = None) -> QueueReceipt:
        """在当前运行结束后交付输入：作为下一次运行的首批。

        Raises:
            InvalidInputError: 输入格式非法；不入队。
            ImageInputUnsupportedError: 输入含图片而当前模型不接受图片；不入队。
        """
        if not self.busy and not self._model_resolved:
            await self._refresh_model()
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
            InvalidParameterError: 不是 user 消息。
        """
        if self._active is not None:
            raise RunBusyError()
        if message.role != "user":
            raise InvalidParameterError("Only user messages can be appended")
        self.context.append(message)

    def _apply_model(self, resolved: ResolvedModel) -> None:
        self._model_resolved = True
        self._image_input = resolved.image_input
        self._context_window = resolved.context_window
        self.context.image_input = resolved.image_input
        self._loop.update(resolved)

    def select_model(self, ref: str, settings: Mapping[str, Any] | None = None) -> None:
        """登记下次运行的模型引用和覆盖设置。"""
        self._model_ref, self._model_settings = ref, settings

    async def _refresh_model(self) -> None:
        model = await self._runtime.model_resolver.resolve(self._model_ref)
        pooled = model.with_pool(self._runtime.client_pool)
        self._apply_model(self._with_overrides(pooled, self._model_settings))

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
            with logger.contextualize(session_id=self._session_id):
                await self._refresh_model()
                return await self.context.compactor.compact("manual", recorder, instructions)

        task = asyncio.create_task(perform())
        async with self._exclusive_operation(task):
            try:
                return await task
            except asyncio.CancelledError as exc:
                current = asyncio.current_task()
                if current is not None and current.cancelling():
                    raise
                raise RunCancelledError() from exc

    async def cancel(self) -> None:
        """取消当前运行或手动压缩；未完成的工具调用以已取消结果收口。"""
        if self._active is not None:
            self._active.cancel()

    async def aclose(self) -> None:
        """取消并等待本 Agent 拥有的全部后台任务；之后到达的完成通知被丢弃。"""
        self.queue.close()
        await self._runtime.task_registry.cancel_owner(self.agent_id)

    def _with_overrides(self, resolved: ResolvedModel, override: Mapping[str, Any] | None) -> ResolvedModel:
        base_fast: Mapping[str, Any] | None = {"fast": True} if self.spec.fast else None
        return resolved.with_params(base_fast, self.spec.model_settings, override)

    async def _run_subagent(
        self,
        *,
        subagent_id: str,
        role: SubagentRole,
        prompt: str,
        max_turns: int,
        model_tier: SubagentModelTier,
        allowed_tools: tuple[str, ...],
        system_prompt: str,
    ) -> SpawnSubagentOutput:
        """在独立上下文窗口内运行轻量 Subagent，归并用量并向上透传 SUBAGENT_* 事件。"""
        parent_state = self._current_state
        runtime_tools = set(self._runtime.tool_names())
        parent_tools = set(self.spec.tools) if self.spec.tools is not None else runtime_tools
        available = runtime_tools & parent_tools
        selected_tools = tuple(name for name in allowed_tools if name in available)
        sub_spec = AgentSpec(
            name=f"subagent-{role}",
            prompt=system_prompt,
            model=self._model_ref,
            fast=(model_tier == "fast") or self.spec.fast,
            tools=selected_tools,
            allowed_skills=self.spec.allowed_skills,
            max_turns=max_turns,
            max_runtime=self.spec.max_runtime,
        )
        child = Agent(
            sub_spec,
            self._runtime,
            config=AgentConfig(
                environment=self._environment,
                model_settings=self._model_settings,
                agent_id=subagent_id,
                session_id=self._session_id,
                subagent_depth=self._subagent_depth + 1,
            ),
        )
        preview = " ".join(prompt.split())[:120]
        if parent_state is not None and self._current_state is parent_state:
            parent_state.emit(SubagentStarted(subagent_id=subagent_id, role=role, prompt_preview=preview))
        turns = 0
        usage = UsageTotals()
        status: str = "completed"
        summary = ""
        try:
            async for event in child.stream(prompt):
                if isinstance(event, ModelCompleted):
                    turns += 1
                elif isinstance(event, ToolCalled) and parent_state is not None and self._current_state is parent_state:
                    parent_state.emit(
                        SubagentProgress(
                            subagent_id=subagent_id,
                            role=role,
                            turns=turns,
                            tool_name=event.call.name,
                            message=event.display.summary,
                        )
                    )
                elif isinstance(event, RunCompleted):
                    turns = event.result.turns
                    usage = event.result.usage
                    summary = event.result.output.strip() or "(no output)"
                    status = "completed"
                elif isinstance(event, RunFailed):
                    usage = _collect_child_usage(child, aborted_usage=event.aborted_usage)
                    status = "failed"
                    summary = f"Subagent failed ({event.error.code.value}): {event.error.message}"
                elif isinstance(event, RunCancelled):
                    usage = _collect_child_usage(child, aborted_usage=event.aborted_usage)
                    status = "cancelled"
                    summary = "Subagent cancelled."
        finally:
            await child.aclose()
        final_status: Literal["completed", "failed", "cancelled"] = (
            "completed" if status == "completed" else ("cancelled" if status == "cancelled" else "failed")
        )
        # 仅在父 Run 仍活跃时归并账单并发射 SubagentCompleted，避免向已关闭父流泄漏终态后事件。
        if parent_state is not None and self._current_state is parent_state:
            parent_state.usage = parent_state.usage.merge(usage)
            parent_state.emit(
                SubagentCompleted(
                    subagent_id=subagent_id,
                    role=role,
                    status=final_status,
                    turns=turns,
                    summary=summary[:300],
                    usage=usage,
                )
            )
        return SpawnSubagentOutput(
            subagent_id=subagent_id,
            role=role,
            status=final_status,
            turns=turns,
            summary=summary,
            usage=usage,
        )

    async def _drive(self, state: RunState) -> None:
        started_at = time.monotonic()
        self._current_state = state
        with logger.contextualize(session_id=self._session_id, run_id=state.run_id):
            logger.info("Agent run started: agent={}", self.definition.name)
            state.emit(RunStarted())
            deadline = asyncio.timeout(self._max_runtime)
            try:
                async with deadline:
                    await self._refresh_model()
                    if state.user_input is not None:
                        self.validate_input(state.user_input)
                    result = await self._loop.run(state)
                logger.info(
                    "Agent run completed: turns={}, elapsed={:.2f}s",
                    result.turns,
                    time.monotonic() - started_at,
                )
                state.emit(RunCompleted(result=result))
            except asyncio.CancelledError:
                logger.info("Agent run cancelled: elapsed={:.2f}s", time.monotonic() - started_at)
                state.emit(RunCancelled(aborted_usage=self._loop.aborted_usage()))
            except Exception as exc:  # noqa: BLE001
                error = RunTimeoutError() if deadline.expired() else _public_error(exc)
                state.emit(RunFailed(error=error, aborted_usage=self._loop.aborted_usage()))
            finally:
                self._current_state = None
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
    definition: AgentSpec,
    runtime: AgentRuntime,
    environment: Environment | None,
    session: Sequence[MessageSource],
) -> tuple[MessageSource, ...]:
    builtin: tuple[MessageSource, ...] = ()
    if environment is not None:
        builtin = (ProjectInstructionsSource(environment, runtime.library), EnvironmentInfoSource(environment))
    return (SystemPromptSource(definition.prompt), *builtin, *session)


def _collect_child_usage(child: Agent, *, aborted_usage: object | None = None) -> UsageTotals:
    """从失败/取消的子智能体历史中汇总已消耗用量与在途 aborted_usage。"""
    totals = UsageTotals()
    for msg in child.context.history:
        if msg.meta.usage is not None:
            totals = totals.add(msg.meta.usage, requests=1)
        elif msg.role == "tool" and msg.outcome != "retry":
            totals = totals.add(tool_calls=1)
    if aborted_usage is not None:
        from ello_agent.messages import ResponseUsage

        if isinstance(aborted_usage, ResponseUsage):
            totals = totals.add(aborted_usage)
    return totals


def _public_error(exc: Exception) -> ElloError:
    if isinstance(exc, ElloError):
        logger.opt(exception=exc).warning("Agent run failed: {}", exc.code.value)
        return exc
    logger.opt(exception=exc).error("Agent run failed unexpectedly")
    return InternalError(exc)


create_agent = Agent

__all__ = ["Agent", "AgentConfig", "create_agent", "final_result"]
