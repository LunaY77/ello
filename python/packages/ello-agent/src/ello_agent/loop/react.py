"""直接实现的 ReAct 循环（ADR-0005）。

每一轮：交付队列中的输入 → 超过阈值时压缩上下文 → 请求模型 → 追加完整响应 → 执行工具并追加
配对结果。运行的第一轮交付队列中的全部输入，之后每轮交付 steer 与任务完成通知；
每条输入是一条 user 消息。模型不再调用工具且没有待交付的 steer 时，这一轮的回答就是运行结果。
"""

import time
from collections import Counter
from collections.abc import Callable, Sequence
from contextlib import aclosing
from pathlib import Path

from loguru import logger
from tenacity import AsyncRetrying, RetryCallState, retry_if_exception

from ello_agent.context import CompactionPolicy, ContextManager, FileRole, RunRecorder
from ello_agent.errors import ContextOverflowError, ElloError, ModelConfigError, RunLimitError
from ello_agent.events import AgentResult, ModelCompleted, ModelRetrying, ModelStream
from ello_agent.images import UserInput
from ello_agent.messages import Content, FunctionCallItem, Message, ResponseUsage, coerce_part
from ello_agent.models import (
    IncompleteResponseError,
    OutputTextDeltaEvent,
    ReasoningDeltaEvent,
    ResolvedModel,
    ResponseCompletedEvent,
    ResponseFailedEvent,
    ResponseIncompleteEvent,
    ResponseInProgressEvent,
    RetryPolicy,
    StreamEvent,
    classify_model_error,
    is_model_error,
)
from ello_agent.models.base import output_items
from ello_agent.queue import QueueItem, SteerQueue
from ello_agent.tools import ToolRegistry, ToolRound, ToolScheduler

from .state import RunState


class _RetryableModelError(Exception):
    def __init__(self, cause: Exception, delay: float) -> None:
        super().__init__(str(cause))
        self.delay = delay
        self.__cause__ = cause


def _wait_for_delay(retry_state: RetryCallState) -> float:
    outcome = retry_state.outcome
    if outcome is not None and outcome.failed:
        exc = outcome.exception()
        if isinstance(exc, _RetryableModelError):
            return exc.delay
    return 0.0


class ReActLoop:
    """驱动一个 Agent 的模型请求和工具调用闭环。"""

    def __init__(
        self,
        *,
        model: ResolvedModel | None,
        tools: ToolRegistry,
        context: ContextManager,
        queue: SteerQueue,
        scheduler: ToolScheduler,
        retry: RetryPolicy,
        compaction: CompactionPolicy,
        cwd: Path | None,
        file_roles: dict[str, FileRole] | None = None,
    ) -> None:
        """`model.params` 是合并了档案、定义与会话覆盖之后的最终请求参数。"""
        self._model = model
        self._inflight: ResponseUsage | None = None
        self._compaction = compaction
        self._tools = [dict(spec) for spec in tools.definitions]
        self._context = context
        self._queue = queue
        self._scheduler = scheduler
        self._retry = retry
        self._context.configure_compaction(
            self._send_hidden,
            compaction,
            threshold=self._threshold(model) if model else None,
            cwd=cwd,
            file_roles=file_roles,
        )

    def update(self, model: ResolvedModel) -> None:
        """替换之后的模型请求使用的模型，并按新窗口重算压缩阈值；进行中的请求不受影响。"""
        self._model = model
        self._context.retarget_compaction(self._threshold(model))

    def aborted_usage(self) -> ResponseUsage | None:
        """取出并清空因中断或失败而未写入历史的在途请求用量。"""
        usage, self._inflight = self._inflight, None
        return usage

    async def run(self, state: RunState) -> AgentResult:
        """执行一次运行并返回最终结果。

        Raises:
            RunLimitError: 用完 max_turns。
            ModelProviderError: 模型请求在重试预算内未能成功。
            ToolRetryExhaustedError: 模型连续给出无效的工具调用。
            ContextOverflowError: 上下文超出模型窗口，且 compaction 后仍无法发出请求。
            InternalError: 工具发生未知故障。
        """
        try:
            return await self._turns(state)
        finally:
            # 运行结束（成功、失败或取消）后历史落盘；取消时这里的等待仍会完成。
            await self._context.sync()

    async def _turns(self, state: RunState) -> AgentResult:
        self._inflight = None
        if state.user_input is not None:
            self._context.append(Message.user(_content(state.user_input), run_id=state.run_id))
        self._deliver(self._queue.drain_all(), state.run_id)
        while state.next_turn():
            with logger.contextualize(turn=state.turns):
                if state.turns > 1:
                    self._deliver(self._queue.drain_steer(), state.run_id)
                await self._context.compactor.maybe_compact(state)
                response = await self._request_model(state)
                for item in response:
                    self._context.append(item)
                state.emit(ModelCompleted())
                if calls := [call for item in response for call in item.tool_calls]:
                    await self._run_tools(calls, state)
                elif not self._queue.has_steer():
                    return state.result(response)
        raise RunLimitError()

    def _deliver(self, items: Sequence[QueueItem], run_id: str) -> None:
        """每个队列项追加为一条 user 消息，带交付它的输入 id。"""
        for item in items:
            self._context.append(Message.user(_content(item.content), input_id=item.idempotency_id, run_id=run_id))

    async def _request_model(self, state: RunState) -> list[Message]:
        """请求一次模型；上下文超限时被动压缩一次后重发。"""
        try:
            return await self._send(await self._context.build(), state, visible=True)
        except ContextOverflowError as overflow:
            if not await self._try_reactive_compact(state):
                raise overflow from overflow.__cause__
        return await self._send(await self._context.build(), state, visible=True)

    async def _try_reactive_compact(self, state: RunState) -> bool:
        try:
            await self._context.compactor.compact("reactive", state)
        except ElloError as exc:
            logger.warning("Reactive compaction failed: {}", exc.code.value)
            return False
        return True

    async def _send_hidden(self, messages: list[Message], recorder: RunRecorder) -> Message:
        items = await self._send(messages, recorder, visible=False)
        return items[-1].with_content("".join(item.text for item in items))

    async def _send(self, messages: list[Message], recorder: RunRecorder, *, visible: bool) -> list[Message]:
        """流式请求一次模型；瞬时错误按 RetryPolicy 重发同一请求，只返回完整响应。"""
        model = self._model
        if model is None:
            raise ModelConfigError("Model is not resolved")
        attempts: Counter[bool] = Counter()
        started_at = time.monotonic()

        async for attempt in AsyncRetrying(
            retry=retry_if_exception(lambda exc: isinstance(exc, _RetryableModelError)),
            wait=_wait_for_delay,
            reraise=True,
        ):
            with attempt:
                streamed = False

                def mark_streamed() -> None:
                    nonlocal streamed
                    streamed = True

                try:
                    response = await self._stream_once(
                        model, messages, recorder, visible=visible, on_stream=mark_streamed
                    )
                except Exception as exc:
                    if not is_model_error(exc):
                        raise
                    attempts[streamed] += 1
                    delay = self._retry.delay(exc, attempt=attempts[streamed], streamed=streamed)
                    error = classify_model_error(exc)
                    if delay is None:
                        logger.warning(
                            "Model request failed permanently: model={}, code={}, attempts={}, elapsed={:.2f}s",
                            model.name,
                            error.code.value,
                            dict(attempts),
                            time.monotonic() - started_at,
                        )
                        raise error from exc
                    self._inflight = None
                    logger.warning(
                        "Model request failed; retrying: model={}, attempt={}, streamed={}, delay={:.2f}s, code={}",
                        model.name,
                        attempts[streamed],
                        streamed,
                        delay,
                        error.code.value,
                    )
                    recorder.emit(ModelRetrying(attempt=attempts[streamed], delay=delay, error=error))
                    raise _RetryableModelError(exc, delay) from exc

                self._inflight = None
                recorder.record_response(response[-1])
                logger.debug(
                    "Model request completed: model={}, items={}, elapsed={:.2f}s",
                    model.name,
                    len(response),
                    time.monotonic() - started_at,
                )
                return response

        raise ModelConfigError("Model retry loop exited unexpectedly")

    async def _stream_once(
        self,
        model: ResolvedModel,
        messages: list[Message],
        recorder: RunRecorder,
        *,
        visible: bool,
        on_stream: Callable[[], None],
    ) -> list[Message]:
        run_id = getattr(recorder, "run_id", "")
        async with aclosing(model.stream(messages, self._tools)) as stream:
            async for event in stream:
                if (result := self._handle_stream_event(event, run_id, recorder, visible, on_stream)) is not None:
                    return result
        raise IncompleteResponseError("Stream ended before final response")

    def _handle_stream_event(
        self,
        event: StreamEvent,
        run_id: str,
        recorder: RunRecorder,
        visible: bool,
        on_stream: Callable[[], None],
    ) -> list[Message] | None:
        match event:
            case ResponseInProgressEvent(response=resp):
                if resp is not None and resp.usage is not None:
                    self._inflight = ResponseUsage(
                        input_tokens=resp.usage.input_tokens,
                        output_tokens=resp.usage.output_tokens,
                    )
            case ResponseCompletedEvent(response=resp):
                return output_items(resp, run_id)
            case ResponseIncompleteEvent(response=resp):
                reason = resp.incomplete_details.reason if resp.incomplete_details is not None else None
                if reason != "max_output_tokens":
                    raise IncompleteResponseError("Incomplete model response")
                return output_items(resp, run_id)
            case ResponseFailedEvent():
                raise IncompleteResponseError("Model response failed")
            case _:
                on_stream()
                _emit_delta(event, recorder, visible)
        return None

    async def _run_tools(self, calls: Sequence[FunctionCallItem], state: RunState) -> None:
        started_at = time.monotonic()
        tool_round = ToolRound(calls)
        try:
            await self._scheduler.run(tool_round, state.emit)
        finally:
            # 失败或取消时同样追加配对结果，历史中不会留下未配对的工具调用。
            for result in tool_round.results():
                self._context.append(
                    result.model_copy(update={"meta": result.meta.model_copy(update={"run_id": state.run_id})})
                )
        # 工具可能已经产生副作用，结果先落盘。
        await self._context.sync()
        state.record_tool_round(tool_round)
        logger.debug("Tool round completed: calls={}, elapsed={:.2f}s", len(calls), time.monotonic() - started_at)

    def _threshold(self, model: ResolvedModel) -> int | None:
        return self._compaction.threshold(model.context_window, model.params.get("max_output_tokens"))


def _emit_delta(event: StreamEvent, recorder: RunRecorder, visible: bool) -> None:
    if not visible:
        return
    if isinstance(event, OutputTextDeltaEvent) and event.delta:
        recorder.emit(ModelStream(kind="text", text=event.delta, item_index=event.output_index))
    elif isinstance(event, ReasoningDeltaEvent) and event.delta:
        recorder.emit(ModelStream(kind="reasoning", text=event.delta, item_index=event.output_index))


def _content(content: UserInput) -> Content:
    return content if isinstance(content, str) else [coerce_part(part) for part in content]
