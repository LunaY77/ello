"""直接实现的 ReAct 循环（ADR-0005）。

每一轮：交付队列中的输入 → 超过阈值时压缩上下文 → 请求模型 → 追加完整响应 → 执行工具并追加
配对结果。运行的第一轮交付队列中的全部输入，之后每轮交付 steer、任务完成通知与 shell 输出；
同一批输入合成一条 ModelRequest。模型不再调用工具且没有待交付的 steer 时，这一轮的回答就是运行结果。
"""

import asyncio
from collections import Counter
from collections.abc import Sequence
from pathlib import Path

from loguru import logger
from pydantic_ai.messages import ModelMessage, ModelRequest, ModelResponse, ToolCallPart, UserPromptPart
from pydantic_ai.models import Model, ModelRequestParameters, StreamedResponse
from pydantic_ai.settings import ModelSettings
from pydantic_ai.usage import RequestUsage

from ello_server.agent.context import CompactionPolicy, Compactor, ContextManager, RunRecorder
from ello_server.agent.events import AgentResult, ModelRetrying, ModelStream
from ello_server.agent.queue import INPUT_ID_METADATA, SHELL_METADATA, QueueItem, SteerQueue
from ello_server.agent.tools import ToolRegistry, ToolRound, ToolScheduler
from ello_server.errors import ContextOverflowError, ElloError, RunLimitError
from ello_server.models import RetryPolicy, classify_model_error, is_model_error

from .state import RunState


class ReActLoop:
    """驱动一个 Agent 的模型请求和工具调用闭环。"""

    def __init__(
        self,
        *,
        model: Model,
        settings: ModelSettings,
        tools: ToolRegistry,
        context: ContextManager,
        queue: SteerQueue,
        scheduler: ToolScheduler,
        retry: RetryPolicy,
        compaction: CompactionPolicy,
        context_window: int | None,
        cwd: Path | None,
    ) -> None:
        self._model = model
        self._settings = settings
        # 上一次可见请求实际使用的模型与设置：摘要请求沿用它，整段历史命中同一缓存前缀。
        self._last: tuple[Model, ModelSettings] | None = None
        self._inflight: StreamedResponse | None = None
        self._compaction = compaction
        self._parameters = ModelRequestParameters(function_tools=list(tools.definitions))
        self._context = context
        self._queue = queue
        self._scheduler = scheduler
        self._retry = retry
        self.compactor = Compactor(
            context,
            self._send_hidden,
            compaction,
            threshold=compaction.threshold(context_window, settings.get("max_tokens")),
            cwd=cwd,
        )

    def update(self, model: Model, settings: ModelSettings, context_window: int | None) -> None:
        """替换之后的模型请求使用的模型与设置，并按新窗口重算压缩阈值；进行中的请求不受影响。"""
        self._model = model
        self._settings = settings
        self.compactor.retarget(self._compaction.threshold(context_window, settings.get("max_tokens")))

    def aborted_usage(self) -> RequestUsage | None:
        """取出流式中断的那次请求中 provider 已报告的用量；没有中断的请求或用量为零时返回 None。"""
        stream, self._inflight = self._inflight, None
        if stream is None:
            return None
        usage = stream.usage
        return usage if usage.input_tokens or usage.output_tokens else None

    def finish(self) -> None:
        """运行收尾（run 的 finally 中调用）：仍未交付的 shell 输出直接追加进历史，不引起新的模型请求。"""
        self._deliver(self._queue.drain_shell())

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
            self.finish()
            # 运行结束（成功、失败或取消）后历史落盘；取消时这里的等待仍会完成。
            await self._context.sync()

    async def _turns(self, state: RunState) -> AgentResult:
        self._inflight = None
        first = [UserPromptPart(state.user_input)] if state.user_input is not None else []
        self._deliver(self._queue.drain_all(), first)
        while state.next_turn():
            if state.turns > 1:
                self._deliver(self._queue.drain_steer())
            await self.compactor.maybe_compact(state)
            response = await self._request_model(state)
            self._context.append(response)
            if response.tool_calls:
                await self._run_tools(response.tool_calls, state)
            elif not self._queue.has_steer():
                return state.result(response)
        raise RunLimitError()

    def _deliver(self, items: Sequence[QueueItem], parts: Sequence[UserPromptPart] = ()) -> None:
        """把一批输入合成一条 ModelRequest；metadata 记录交付的队列项 id 与 shell 命令。"""
        if not items and not parts:
            return
        metadata: dict[str, object] | None = None
        if items:
            metadata = {INPUT_ID_METADATA: [item.idempotency_id for item in items]}
            if shell := {item.idempotency_id: item.shell for item in items if item.shell is not None}:
                metadata[SHELL_METADATA] = shell
        parts = [*parts, *(UserPromptPart(item.content) for item in items)]
        self._context.append(ModelRequest(parts=parts, metadata=metadata))

    async def _request_model(self, state: RunState) -> ModelResponse:
        """请求一次模型；上下文超限时被动压缩一次后重发。"""
        try:
            return await self._send(await self._context.build(), state, visible=True)
        except ContextOverflowError as overflow:
            try:
                await self.compactor.compact("reactive", state)
            except ElloError:
                raise overflow from None
        return await self._send(await self._context.build(), state, visible=True)

    async def _send_hidden(self, messages: list[ModelMessage], recorder: RunRecorder) -> ModelResponse:
        return await self._send(messages, recorder, visible=False)

    async def _send(self, messages: list[ModelMessage], recorder: RunRecorder, *, visible: bool) -> ModelResponse:
        """流式请求一次模型；瞬时错误按 RetryPolicy 重发同一请求，只返回完整响应。

        可见请求使用此刻的当前模型，重试也用同一个；`visible` 为 False 时（摘要请求）沿用上一次可见请求
        的模型与设置，且不发布流式增量。
        """
        model, settings = (self._model, self._settings) if visible or self._last is None else self._last
        attempts: Counter[bool] = Counter()
        while True:
            streamed = False
            try:
                async with model.request_stream(messages, settings, self._parameters) as stream:
                    self._inflight = stream
                    async for event in stream:
                        streamed = True
                        if visible:
                            recorder.emit(ModelStream(event=event))
                    response = stream.get()
            except Exception as exc:
                if not is_model_error(exc):
                    raise
                self._inflight = None
                attempts[streamed] += 1
                delay = self._retry.delay(exc, attempt=attempts[streamed], streamed=streamed)
                error = classify_model_error(exc)
                if delay is None:
                    raise error from exc
                logger.opt(exception=exc).warning("Model request failed; retrying in {:.2f}s", delay)
                recorder.emit(ModelRetrying(attempt=attempts[streamed], delay=delay, error=error))
                await asyncio.sleep(delay)
            else:
                self._inflight = None
                if visible:
                    self._last = (model, settings)
                recorder.record_response(response)
                return response

    async def _run_tools(self, calls: Sequence[ToolCallPart], state: RunState) -> None:
        tool_round = ToolRound(calls)
        try:
            await self._scheduler.run(tool_round, state.emit)
        finally:
            # 失败或取消时同样追加配对结果，历史中不会留下未配对的工具调用。
            self._context.append(tool_round.to_request())
        # 工具可能已经产生副作用，结果先落盘。
        await self._context.sync()
        state.record_tool_round(tool_round)
