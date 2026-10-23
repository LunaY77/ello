"""ScriptedCompletion：不联网的 completion 函数，按脚本产出 LiteLLM 流式块。

用于测试、录制协议 fixtures 和离线演示：脚本收到与 `litellm.acompletion` 相同的消息与工具，逐个产出文本
片段或增量 dict（工具调用、推理），由这里组装成 `ModelResponseStream`。最后一个块带结束原因与估算用量
（字符数 ÷ 4）；输入用量还随第一个块到达，被中断的流因此也报告用量。
"""

from collections.abc import AsyncIterator, Callable, Sequence
from dataclasses import dataclass, field
from typing import Any
from uuid import uuid4

import litellm
from litellm import ModelResponseStream, Usage
from litellm.types.utils import Delta, StreamingChoices

from ello_agent.messages import JsonObject

from .base import ResolvedModel


@dataclass(frozen=True)
class ScriptInfo:
    """一次请求中消息之外的部分：工具定义与其余 `acompletion` 参数。"""

    tools: Sequence[JsonObject] = ()
    params: dict[str, Any] = field(default_factory=dict)


type Script = Callable[[list[JsonObject], ScriptInfo], AsyncIterator[str | JsonObject]]
"""脚本：产出文本片段（content 增量）或增量 dict（如 `tool_call(...)`、`{"reasoning_content": ...}`）。"""


def tool_call(name: str, args: str = "{}", call_id: str = "call", *, index: int = 0) -> JsonObject:
    """一个完整工具调用的流式增量；同一响应中的多个调用用不同的 index。"""
    return {
        "tool_calls": [
            {"index": index, "id": call_id, "type": "function", "function": {"name": name, "arguments": args}}
        ]
    }


class ScriptedCompletion:
    """以脚本代替模型的 completion 函数；`stream=False` 时返回组装好的 `ModelResponse`。"""

    def __init__(self, script: Script) -> None:
        self._script = script

    def resolved(self, *, context_window: int | None = None, image_input: bool = True, **params: Any) -> ResolvedModel:
        """以本函数发起请求的模型；`params` 是额外的请求参数（如 `max_tokens`）。"""
        return ResolvedModel({"model": "scripted", **params}, context_window, image_input, completion=self)

    async def __call__(
        self,
        *,
        model: str,
        messages: list[JsonObject],
        stream: bool = False,
        tools: Sequence[JsonObject] | None = None,
        **params: Any,
    ) -> Any:
        params.pop("stream_options", None)
        chunks = self._chunks(model, messages, ScriptInfo(tuple(tools or ()), {"model": model, **params}))
        if stream:
            return chunks
        return litellm.stream_chunk_builder([chunk async for chunk in chunks])

    async def _chunks(self, model: str, messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[Any]:
        response_id = f"scripted-{uuid4().hex}"
        prompt = max(1, len(str(messages)) // 4)
        output = 0
        calls = False
        async for item in self._script(messages, info):
            delta: JsonObject = {"content": item} if isinstance(item, str) else item
            chunk = _chunk(response_id, model, Delta(**delta))
            if not output:
                # 与 Anthropic 的 message_start 一样，输入用量随第一个块到达；流中断时也已知道。
                chunk.usage = _usage(prompt, 0)
            output += len(str(delta))
            calls = calls or bool(delta.get("tool_calls"))
            yield chunk
        last = _chunk(response_id, model, Delta(), "tool_calls" if calls else "stop")
        last.usage = _usage(prompt, output // 4)
        yield last


def _usage(prompt: int, completion: int) -> Usage:
    return Usage(prompt_tokens=prompt, completion_tokens=completion, total_tokens=prompt + completion)


def _chunk(response_id: str, model: str, delta: Delta, finish_reason: str | None = None) -> ModelResponseStream:
    choice = StreamingChoices(index=0, delta=delta, finish_reason=finish_reason)
    return ModelResponseStream(id=response_id, model=model, choices=[choice])
