"""直接实现的 ReAct 循环（ADR-0005）。

每一轮：交付队列中的输入 → 超过阈值时压缩上下文 → 请求模型 → 追加完整响应 → 执行工具并追加
配对结果。运行的第一轮交付队列中的全部输入，之后每轮交付 steer、任务完成通知与 shell 输出；
每条输入是一条 user 消息。模型不再调用工具且没有待交付的 steer 时，这一轮的回答就是运行结果。

模型请求直接调用 LiteLLM（`ResolvedModel.completion`，缺省 `litellm.acompletion`）：历史消息原样作为
`messages`，流式增量原样发布，结束时用 `litellm.stream_chunk_builder` 得到定稿消息与用量。
"""

import asyncio
import json
from collections import Counter
from collections.abc import Sequence
from pathlib import Path
from typing import Any

import litellm
from litellm import Usage
from litellm.types.utils import ChatCompletionMessageToolCall, Choices
from loguru import logger

from ello_agent.context import CompactionPolicy, Compactor, ContextManager, RunRecorder
from ello_agent.errors import ContextOverflowError, ElloError, RunLimitError
from ello_agent.events import AgentResult, ModelRetrying, ModelStream
from ello_agent.images import UserInput
from ello_agent.messages import Content, JsonObject, Message
from ello_agent.models import IncompleteResponseError, ResolvedModel, RetryPolicy, classify_model_error, is_model_error
from ello_agent.queue import QueueItem, SteerQueue
from ello_agent.tools import ToolRegistry, ToolRound, ToolScheduler

from .state import RunState

_DELTA_KEYS = ("content", "reasoning_content", "thinking_blocks", "tool_calls")


class ReActLoop:
    """驱动一个 Agent 的模型请求和工具调用闭环。"""

    def __init__(
        self,
        *,
        model: ResolvedModel,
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
        self._inflight: list[Any] | None = None
        self._compaction = compaction
        self._tools = [dict(spec) for spec in tools.definitions]
        self._context = context
        self._queue = queue
        self._scheduler = scheduler
        self._retry = retry
        self.compactor = Compactor(context, self._send_hidden, compaction, threshold=self._threshold(model), cwd=cwd)

    def update(self, model: ResolvedModel) -> None:
        """替换之后的模型请求使用的模型，并按新窗口重算压缩阈值；进行中的请求不受影响。"""
        self._model = model
        self.compactor.retarget(self._threshold(model))

    def aborted_usage(self) -> Usage | None:
        """取出流式中断的那次请求中 provider 已报告的用量；没有中断的请求或用量为零时返回 None。"""
        chunks, self._inflight = self._inflight, None
        usage = next((u for chunk in reversed(chunks or ()) if (u := getattr(chunk, "usage", None))), None)
        return usage if usage is not None and (usage.prompt_tokens or usage.completion_tokens) else None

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
        if state.user_input is not None:
            self._context.append(Message.user(_content(state.user_input)))
        self._deliver(self._queue.drain_all())
        while state.next_turn():
            if state.turns > 1:
                self._deliver(self._queue.drain_steer())
            await self.compactor.maybe_compact(state)
            response = await self._request_model(state)
            self._context.append(response)
            if calls := response.tool_calls:
                await self._run_tools(calls, state)
            elif not self._queue.has_steer():
                return state.result(response)
        raise RunLimitError()

    def _deliver(self, items: Sequence[QueueItem]) -> None:
        """每个队列项追加为一条 user 消息，带交付它的输入 id 与 shell 命令。"""
        for item in items:
            self._context.append(Message.user(_content(item.content), input_id=item.idempotency_id, shell=item.shell))

    async def _request_model(self, state: RunState) -> Message:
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
        return await self._send(messages, recorder, visible=False)

    async def _send(self, messages: list[Message], recorder: RunRecorder, *, visible: bool) -> Message:
        """流式请求一次模型；瞬时错误按 RetryPolicy 重发同一请求，只返回完整响应。

        可见请求使用此刻的当前模型，重试也用同一个；`visible` 为 False 时（摘要请求）沿用上一次可见请求
        的模型，且不发布流式增量。
        """
        model = self._model if visible or self._last is None else self._last
        attempts: Counter[bool] = Counter()
        while True:
            chunks: list[Any] = []
            self._inflight = chunks
            try:
                stream = await model.completion(**self._request(model, messages))
                async for chunk in stream:
                    chunks.append(chunk)
                    if visible and (delta := _delta(chunk)):
                        recorder.emit(ModelStream(delta=delta))
                response = _response(model, chunks)
            except Exception as exc:
                if not is_model_error(exc):
                    raise
                self._inflight = None
                streamed = any(map(_delta, chunks))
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
                    self._last = model
                recorder.record_response(response)
                return response

    def _request(self, model: ResolvedModel, messages: list[Message]) -> dict[str, Any]:
        request = {
            **model.params,
            "messages": [message.chat for message in messages],
            "stream": True,
            "stream_options": {"include_usage": True},
        }
        if self._tools:
            request["tools"] = self._tools
            # 工具由 Ello 执行，不走 LiteLLM 的 MCP 工具路由；1.106.2 中这条路由还会导入未声明依赖的 mcp 包。
            request["_skip_mcp_handler"] = True
        return request

    async def _run_tools(self, calls: Sequence[JsonObject], state: RunState) -> None:
        tool_round = ToolRound(calls)
        try:
            await self._scheduler.run(tool_round, state.emit)
        finally:
            # 失败或取消时同样追加配对结果，历史中不会留下未配对的工具调用。
            for result in tool_round.results():
                self._context.append(result)
        # 工具可能已经产生副作用，结果先落盘。
        await self._context.sync()
        state.record_tool_round(tool_round)

    def _threshold(self, model: ResolvedModel) -> int | None:
        return self._compaction.threshold(model.context_window, model.params.get("max_tokens"))


def _content(content: UserInput) -> Content:
    return content if isinstance(content, str) else list(content)


def _delta(chunk: Any) -> JsonObject | None:
    """一个流式块中 Ello 转发的增量；只有角色、用量或结束原因的块返回 None。"""
    if not chunk.choices:
        return None
    data = chunk.choices[0].delta.model_dump(exclude_none=True)
    delta = {key: data[key] for key in _DELTA_KEYS if data.get(key)}
    return delta or None


def _response(model: ResolvedModel, chunks: list[Any]) -> Message:
    """把一次请求的全部流式块组装为一条 assistant 消息（含用量）。

    Raises:
        IncompleteResponseError: 流里没有任何内容或工具调用。
    """
    built = litellm.stream_chunk_builder(chunks) if chunks else None
    choice = built.choices[0] if built is not None and built.choices else None
    if not isinstance(choice, Choices):
        raise IncompleteResponseError("The model stream ended without a response")
    message = choice.message
    chat: JsonObject = {"role": "assistant", "content": message.content}
    if reasoning := getattr(message, "reasoning_content", None):
        chat["reasoning_content"] = reasoning
    if blocks := getattr(message, "thinking_blocks", None):
        chat["thinking_blocks"] = [dict(block) for block in blocks]
    calls = [call for call in message.tool_calls or () if isinstance(call, ChatCompletionMessageToolCall)]
    if calls:
        chat["tool_calls"] = [
            {
                "id": call.id,
                "type": "function",
                "function": {"name": call.function.name, "arguments": _arguments(call.function.arguments or "")},
            }
            for call in calls
        ]
    if not chat["content"] and len(chat) == 2:
        raise IncompleteResponseError("The model returned an empty response")
    usage = getattr(built, "usage", None)
    return Message(chat=chat, usage=usage if isinstance(usage, Usage) else None, model=model.name)


def _arguments(raw: str) -> str:
    """工具调用的参数原文，去掉 Responses 桥接下重复发送的一份。

    有的 Responses 端点在 `output_item.added` 里已给出完整参数，随后又逐段发送同样的参数增量，
    LiteLLM 把两者拼接。只有拼接结果不是合法 JSON、且恰好是同一段合法 JSON 重复两遍时才取一份。
    """
    half, odd = divmod(len(raw), 2)
    if odd or not half or raw[:half] != raw[half:] or _is_json(raw) or not _is_json(raw[:half]):
        return raw
    return raw[:half]


def _is_json(text: str) -> bool:
    try:
        json.loads(text)
    except ValueError:
        return False
    return True
