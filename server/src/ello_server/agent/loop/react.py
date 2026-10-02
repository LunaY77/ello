"""直接实现的 ReAct 循环（ADR-0005）。

每一轮：交付 steer → 超过阈值时压缩上下文 → 请求模型 → 追加完整响应 → 执行工具并追加
配对结果。模型不再调用工具且没有待交付的 steer 时，这一轮的回答就是运行结果。
"""

import asyncio
from collections import Counter
from collections.abc import Sequence
from pathlib import Path

from loguru import logger
from pydantic_ai.messages import ModelMessage, ModelRequest, ModelResponse, ToolCallPart, UserPromptPart
from pydantic_ai.models import Model, ModelRequestParameters
from pydantic_ai.settings import ModelSettings

from ello_server.agent.context import CompactionPolicy, Compactor, ContextManager, RunRecorder
from ello_server.agent.events import AgentResult, ModelRetrying, ModelStream
from ello_server.agent.queue import SteerQueue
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
        self._context.append(ModelRequest(parts=[UserPromptPart(state.user_input)]))
        while state.next_turn():
            self._deliver_steer()
            await self.compactor.maybe_compact(state)
            response = await self._request_model(state)
            self._context.append(response)
            if response.tool_calls:
                await self._run_tools(response.tool_calls, state)
            elif not self._queue.has_steer():
                return state.result(response)
        raise RunLimitError()

    def deliver_follow_up(self) -> None:
        """把 follow_up 追加到历史；只在运行结束后调用。"""
        for item in self._queue.drain_follow_up():
            self._context.append(ModelRequest(parts=[UserPromptPart(item.content)]))

    def _deliver_steer(self) -> None:
        for item in self._queue.drain_steer():
            self._context.append(ModelRequest(parts=[UserPromptPart(item.content)]))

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

        `visible` 为 False 时不发布流式增量（摘要请求）。
        """
        attempts: Counter[bool] = Counter()
        while True:
            streamed = False
            try:
                async with self._model.request_stream(messages, self._settings, self._parameters) as stream:
                    async for event in stream:
                        streamed = True
                        if visible:
                            recorder.emit(ModelStream(event=event))
                    response = stream.get()
            except Exception as exc:
                if not is_model_error(exc):
                    raise
                attempts[streamed] += 1
                delay = self._retry.delay(exc, attempt=attempts[streamed], streamed=streamed)
                error = classify_model_error(exc)
                if delay is None:
                    raise error from exc
                logger.opt(exception=exc).warning("Model request failed; retrying in {:.2f}s", delay)
                recorder.emit(ModelRetrying(attempt=attempts[streamed], delay=delay, error=error))
                await asyncio.sleep(delay)
            else:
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
