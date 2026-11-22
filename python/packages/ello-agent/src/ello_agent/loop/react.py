"""直接实现的 ReAct 循环（ADR-0005）。

每一轮：交付队列中的输入 → 超过阈值时压缩上下文 → 请求模型 → 追加完整响应 → 执行工具并追加
配对结果。运行的第一轮交付队列中的全部输入，之后每轮交付 steer 与任务完成通知；
每条输入是一条 user 消息。模型不再调用工具且没有待交付的 steer 时，这一轮的回答就是运行结果。

"""

import asyncio
from collections import Counter
from collections.abc import Sequence
from contextlib import aclosing
from pathlib import Path

from loguru import logger

from ello_agent.context import CompactionPolicy, Compactor, ContextManager, RunRecorder
from ello_agent.errors import ContextOverflowError, ElloError, RunLimitError
from ello_agent.events import AgentResult, ModelRetrying, ModelStream
from ello_agent.images import UserInput
from ello_agent.messages import Content, JsonObject, Message, ResponseUsage
from ello_agent.models import IncompleteResponseError, ResolvedModel, RetryPolicy, classify_model_error, is_model_error
from ello_agent.models.base import output_items
from ello_agent.queue import QueueItem, SteerQueue
from ello_agent.tools import ToolRegistry, ToolRound, ToolScheduler

from .state import RunState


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
    ) -> None:
        """`model.params` 是合并了档案、定义与会话覆盖之后的最终请求参数。"""
        self._model = model
        # 上一次可见请求实际使用的模型：摘要请求沿用它，整段历史命中同一缓存前缀。
        self._last: ResolvedModel | None = None
        self._inflight: ResponseUsage | None = None
        self._compaction = compaction
        self._tools = [dict(spec) for spec in tools.definitions]
        self._context = context
        self._queue = queue
        self._scheduler = scheduler
        self._retry = retry
        self.compactor = Compactor(
            context, self._send_hidden, compaction, threshold=self._threshold(model) if model else None, cwd=cwd
        )

    def update(self, model: ResolvedModel) -> None:
        """替换之后的模型请求使用的模型，并按新窗口重算压缩阈值；进行中的请求不受影响。"""
        self._model = model
        self.compactor.retarget(self._threshold(model))

    def aborted_usage(self) -> ResponseUsage | None:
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
            if state.turns > 1:
                self._deliver(self._queue.drain_steer(), state.run_id)
            await self.compactor.maybe_compact(state)
            response = await self._request_model(state)
            for item in response:
                self._context.append(item)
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
            try:
                await self.compactor.compact("reactive", state)
            except ElloError:
                raise overflow from None
        return await self._send(await self._context.build(), state, visible=True)

    async def _send_hidden(self, messages: list[Message], recorder: RunRecorder) -> Message:
        items = await self._send(messages, recorder, visible=False)
        return items[-1].with_content("".join(item.text for item in items))

    async def _send(self, messages: list[Message], recorder: RunRecorder, *, visible: bool) -> list[Message]:
        """流式请求一次模型；瞬时错误按 RetryPolicy 重发同一请求，只返回完整响应。

        可见请求使用此刻的当前模型，重试也用同一个；`visible` 为 False 时（摘要请求）沿用上一次可见请求
        的模型，且不发布流式增量。
        """
        model = self._model if visible or self._last is None else self._last
        assert model is not None
        attempts: Counter[bool] = Counter()
        while True:
            streamed = False
            try:
                async with aclosing(model.stream(messages, self._tools)) as stream:
                    async for event in stream:
                        kind = event["type"]
                        if reported := event.get("response", {}).get("usage"):
                            self._inflight = ResponseUsage(
                                input_tokens=reported["input_tokens"], output_tokens=reported["output_tokens"]
                            )
                        if kind in ("response.completed", "response.incomplete"):
                            if (
                                kind == "response.incomplete"
                                and event["response"].get("incomplete_details", {}).get("reason") != "max_output_tokens"
                            ):
                                raise IncompleteResponseError("Incomplete model response")
                            response = output_items(event["response"], getattr(recorder, "run_id", ""))
                            break
                        if kind in ("error", "response.failed"):
                            raise IncompleteResponseError("Model response failed")
                        streamed = True
                        if (
                            visible
                            and kind
                            in (
                                "response.output_text.delta",
                                "response.reasoning_summary_text.delta",
                                "response.reasoning_text.delta",
                            )
                            and event.get("delta")
                        ):
                            recorder.emit(
                                ModelStream(
                                    kind="text" if kind == "response.output_text.delta" else "reasoning",
                                    text=event["delta"],
                                    item_index=event["output_index"],
                                )
                            )
                    else:
                        raise IncompleteResponseError("Stream ended before final response")
            except Exception as exc:
                if not is_model_error(exc):
                    raise
                attempts[streamed] += 1
                delay = self._retry.delay(exc, attempt=attempts[streamed], streamed=streamed)
                error = classify_model_error(exc)
                if delay is None:
                    raise error from None
                self._inflight = None
                logger.warning("Model request failed; retrying in {:.2f}s", delay)
                recorder.emit(ModelRetrying(attempt=attempts[streamed], delay=delay, error=error))
                await asyncio.sleep(delay)
            else:
                self._inflight = None
                if visible:
                    self._last = model
                recorder.record_response(response[-1])
                return response

    async def _run_tools(self, calls: Sequence[JsonObject], state: RunState) -> None:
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

    def _threshold(self, model: ResolvedModel) -> int | None:
        return self._compaction.threshold(model.context_window, model.params.get("max_output_tokens"))


def _content(content: UserInput) -> Content:
    return content if isinstance(content, str) else list(content)
