# pyright: strict
"""NativeHarness 辅助工具：模型解析池包装、输入合并与 7 行精确上下文统计。"""

from __future__ import annotations

import json
from typing import cast

from pydantic import JsonValue

from ello_agent import Agent, Message, UsageTotals
from ello_agent.context import estimate_tokens
from ello_agent.images import UserInput
from ello_agent.messages import ContentPart, JsonObject, text_part
from ello_agent.models import ModelClientPool, ModelResolver, ResolvedModel
from ello_agent.session import DagJsonlSessionStore

from .base import (
    ContextBreakdown,
    ContextSnapshot,
    HarnessRunRequest,
    SlashCommandSpec,
    UsageSnapshot,
    render_run_inputs,
)

JsonlSessionStoreV4 = DagJsonlSessionStore

DEFAULT_NATIVE_COMMANDS: tuple[SlashCommandSpec, ...] = (
    SlashCommandSpec(name="/compact", description="压缩当前会话上下文", source="provider"),
    SlashCommandSpec(name="/clear", description="开启干净上下文窗口", source="provider"),
    SlashCommandSpec(name="/rewind", description="非破坏性回退至历史节点", source="provider"),
    SlashCommandSpec(name="/btw", description="创建旁路临时追问分支", source="provider"),
    SlashCommandSpec(name="/handover", description="零中断移交给其他 Bot 或引擎", source="provider"),
    SlashCommandSpec(name="/model", description="切换当前会话模型或推理档位", source="provider"),
)


class PooledResolver:
    """将上层 `ModelResolver` 解析出的模型统一绑定至共享 `ModelClientPool`。"""

    def __init__(self, inner: ModelResolver, pool: ModelClientPool) -> None:
        self._inner = inner
        self._pool = pool

    async def resolve(self, ref: str) -> ResolvedModel:
        resolved = await self._inner.resolve(ref)
        return resolved.with_pool(self._pool)

    async def aclose(self) -> None:
        await self._inner.aclose()


def parse_tool_arguments(raw_args: object) -> dict[str, JsonValue]:
    """将工具参数规范化为 JSON 字典。"""
    if isinstance(raw_args, dict):
        raw_dict = cast(dict[object, object], raw_args)
        return {str(k): cast(JsonValue, v) for k, v in raw_dict.items()}
    if isinstance(raw_args, str) and raw_args.strip():
        try:
            loaded: object = json.loads(raw_args)
        except json.JSONDecodeError:
            return {"raw": raw_args}
        if isinstance(loaded, dict):
            loaded_dict = cast(dict[object, object], loaded)
            return {str(k): cast(JsonValue, v) for k, v in loaded_dict.items()}
        return {"value": cast(JsonValue, loaded)}
    return {}


def usage_from_totals(totals: UsageTotals, *, reasoning_tokens: int = 0) -> UsageSnapshot:
    """从内核 `UsageTotals` 构造精确整型 `UsageSnapshot`。"""
    return UsageSnapshot(
        requests=totals.requests,
        tool_calls=totals.tool_calls,
        prompt_tokens=totals.prompt_tokens,
        completion_tokens=totals.completion_tokens,
        cache_read_tokens=totals.cache_read_tokens,
        cache_write_tokens=totals.cache_write_tokens,
        reasoning_tokens=reasoning_tokens,
    )


def merge_inputs_for_agent(request: HarnessRunRequest) -> UserInput:
    """将请求中的交接包与多条 RunInput 合并为 `ello_agent.Agent` 可接受的输入。"""
    prefix_parts: list[ContentPart | JsonObject] = []
    if request.handoff_pack is not None and request.handoff_pack.summary_markdown:
        prefix_parts.append(text_part(request.handoff_pack.summary_markdown))

    if len(request.inputs) == 1 and not prefix_parts and not request.inputs[0].attachments:
        return request.inputs[0].content

    has_structured = any(not isinstance(item.content, str) for item in request.inputs)
    if not has_structured:
        text = render_run_inputs(request.inputs)
        if request.handoff_pack is not None and request.handoff_pack.summary_markdown:
            return f"{request.handoff_pack.summary_markdown}\n\n{text}".strip()
        return text or " "

    parts: list[ContentPart | JsonObject] = list(prefix_parts)
    for item in request.inputs:
        if isinstance(item.content, str):
            if item.content:
                parts.append(text_part(item.content))
        else:
            parts.extend(item.content)
        parts.extend(text_part(f"[attachment] {attachment}") for attachment in item.attachments)
    return parts or [text_part(" ")]


def count_text_tokens(text: str) -> int:
    """通过 `ello_agent` 公开 API `estimate_tokens` 计算纯文本 Token 数（零私有导入）。"""
    return estimate_tokens((Message.system(text),)) if text else 0


def compute_exact_context(
    agent: Agent,
    *,
    prev_tokens: int,
    memory_tokens: int,
    skills_tokens: int,
    provider_input_tokens: int | None = None,
) -> ContextSnapshot:
    """基于 Agent 真实组件精确计算 7 行 `ContextBreakdown(precision='exact')`。"""
    system_prompt_tokens = count_text_tokens(agent.spec.prompt)
    tool_defs = agent.tools.definitions
    system_tools_tokens = count_text_tokens(json.dumps(list(tool_defs), ensure_ascii=False)) if tool_defs else 0
    raw_messages_tokens = estimate_tokens(agent.context.history)

    fixed_tokens = system_prompt_tokens + system_tools_tokens + skills_tokens + memory_tokens
    if provider_input_tokens is not None and provider_input_tokens > 0:
        messages_tokens = max(0, provider_input_tokens - fixed_tokens)
        used = max(provider_input_tokens, fixed_tokens + messages_tokens)
    else:
        messages_tokens = raw_messages_tokens
        used = fixed_tokens + messages_tokens

    window = agent.context_window or 0
    if window > 0:
        autocompact_buffer = min(48_000, max(1, window // 10))
        free_space = max(0, window - used - autocompact_buffer)
    else:
        autocompact_buffer = 0
        free_space = 0

    breakdown = ContextBreakdown(
        precision="exact",
        system_prompt=system_prompt_tokens,
        system_tools=system_tools_tokens,
        skills=skills_tokens,
        memory_files=memory_tokens,
        messages=messages_tokens,
        autocompact_buffer=autocompact_buffer,
        free_space=free_space,
    )
    return ContextSnapshot(
        tokens=used,
        prev_tokens=prev_tokens,
        window=window,
        breakdown=breakdown,
    )


__all__ = [
    "DEFAULT_NATIVE_COMMANDS",
    "JsonlSessionStoreV4",
    "PooledResolver",
    "compute_exact_context",
    "count_text_tokens",
    "merge_inputs_for_agent",
    "parse_tool_arguments",
    "usage_from_totals",
]
