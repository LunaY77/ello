"""离线 Responses 模型：脚本接收请求投影，按顺序产出原始 item 或文本。"""

from collections.abc import AsyncGenerator, AsyncIterator, Callable, Sequence
from dataclasses import dataclass, field
from typing import Any
from uuid import uuid4

from ello_agent.messages import JsonObject

from .base import ResolvedModel


@dataclass(frozen=True)
class ScriptInfo:
    """工具和请求级设置（含 instructions）。"""

    tools: Sequence[JsonObject] = ()
    params: dict[str, Any] = field(default_factory=lambda: {})


type Script = Callable[[list[JsonObject], ScriptInfo], AsyncIterator[str | JsonObject]]


def tool_call(name: str, args: str = "{}", call_id: str = "call") -> JsonObject:
    """构造一个完整的函数调用 item。"""
    return {"type": "function_call", "name": name, "arguments": args, "call_id": call_id}


class ScriptedCompletion:
    """完整执行脚本才产生 response.completed。"""

    def __init__(self, script: Script):
        self._script = script

    def resolved(self, *, context_window: int | None = None, image_input: bool = True, **params: Any) -> ResolvedModel:
        return ResolvedModel({"model": "scripted", **params}, context_window, image_input, completion=self)

    async def __call__(
        self, *, model: str, input: list[JsonObject], tools: Sequence[JsonObject] = (), **params: Any
    ) -> AsyncGenerator[JsonObject]:
        output: list[JsonObject] = []
        text = ""
        first = True
        async for item in self._script(input, ScriptInfo(tools, {"model": model, **params})):
            if first:
                first = False
                yield {
                    "type": "response.in_progress",
                    "response": {"usage": {"input_tokens": max(1, len(str(input)) // 4), "output_tokens": 0}},
                }
            if isinstance(item, str):
                text += item
                yield {"type": "response.output_text.delta", "delta": item, "output_index": len(output)}
            else:
                if text:
                    output.append(_message(text))
                    text = ""
                if item.get("type") == "reasoning":
                    for part in item.get("summary", []):
                        yield {
                            "type": "response.reasoning_summary_text.delta",
                            "delta": part["text"],
                            "output_index": len(output),
                        }
                output.append(item)
                yield {"type": "response.output_item.done", "item": item}
        if text:
            output.append(_message(text))
        yield {
            "type": "response.completed",
            "response": {
                "id": uuid4().hex,
                "model": model,
                "output": output,
                "usage": {"input_tokens": max(1, len(str(input)) // 4), "output_tokens": len(str(output)) // 4},
            },
        }


def _message(text: str) -> JsonObject:
    return {
        "type": "message",
        "role": "assistant",
        "content": [{"type": "output_text", "text": text, "annotations": []}],
    }
