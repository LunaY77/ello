"""Compaction：判断何时裁剪或压缩、选择切点、生成文件清单、请求摘要并写入 checkpoint（ADR-0021）。

超过阈值时先尝试请求级工具输出裁剪（ADR-0026），裁剪不够时才压缩。摘要请求与上一次主请求使用同一个模型、系统指令、工具定义、请求设置和视图前缀，只在末尾
追加摘要指令，使整段历史命中 prompt cache。
"""

import os
import time
from collections.abc import Awaitable, Callable, Mapping, Sequence
from pathlib import Path
from typing import TYPE_CHECKING, Literal, Protocol, Self

from loguru import logger
from pydantic import BaseModel, ConfigDict, Field, TypeAdapter, field_validator, model_validator

from ello_agent.errors import CompactionError, ContextOverflowError, ElloError
from ello_agent.events import (
    AgentEvent,
    CompactionFailed,
    CompactionStarted,
    CompactionTrigger,
    ContextCompacted,
    ContextPruned,
)
from ello_agent.messages import FunctionCallItem, Message, UsageTotals

from .checkpoint import Checkpoint
from .pruning import choose_prune_mark, newly_pruned, prune_savings
from .tokens import estimate_tokens

if TYPE_CHECKING:
    from .manager import ContextManager

MAX_AUTO_FAILURES = 3
MAX_SUMMARY_OVERFLOW_RETRIES = 3
MAX_OUTPUT_RESERVE = 32_000

type FileRole = Literal["read", "modified"]
_DEFAULT_FILE_ROLES: dict[str, FileRole] = {"read": "read", "write": "modified", "edit": "modified"}

SUMMARY_INSTRUCTION = """\
Your task is to create a checkpoint summary of the conversation so far. It will replace the
earlier history, so another assistant can continue the work without losing anything important.
Do not call any tools. Respond with the summary only, in the language the user has been using.

If the conversation begins with a previous summary, update it: keep every point that still
holds, add what happened since, and correct anything that changed. Do not drop the original
goal or any user requirement.

Use exactly these sections:

## Goal
What the user ultimately wants, including the original request.

## User Requirements
Every explicit instruction, constraint and preference the user stated, quoted where precise
wording matters.

## Progress
### Done
### In Progress
### Blocked

## Key Decisions
Decisions made and why.

## Errors and Fixes
Failures encountered, their causes and how they were resolved.

## Next Steps
The concrete next actions, in order.

## Critical Context
Facts needed to continue: paths, identifiers, commands, test results, values, open questions.

Keep it dense and factual. Target at most 2,000 words."""


class CompactionPolicy(BaseModel):
    """`config.toml` 的 `[context]` 段：compaction 与请求级工具输出裁剪。

    `max_context_tokens = None`（配置中可用 `-1`）表示使用模型的 context_window。
    """

    model_config = ConfigDict(frozen=True, extra="forbid")

    compact_buffer_tokens: int = Field(default=20_000, ge=0)
    keep_recent_tokens: int = Field(default=20_000, ge=0)
    max_context_tokens: int | None = None
    prune_tool_output: bool = True
    prune_keep_recent_tokens: int = Field(default=40_000, ge=0)
    prune_min_tokens: int = Field(default=20_000, ge=0)

    @field_validator("max_context_tokens", mode="before")
    @classmethod
    def _normalize_unlimited(cls, value: object) -> object:
        return None if value == -1 else value

    @model_validator(mode="after")
    def _check_limit(self) -> Self:
        if self.max_context_tokens is not None and self.max_context_tokens <= 0:
            raise ValueError("max_context_tokens must be positive, or None/-1 to use the model context window")
        return self

    def threshold(self, context_window: int | None, max_tokens: int | None) -> int | None:
        """自动压缩的 token 阈值；模型没有 context_window 时返回 None（不自动压缩）。"""
        if context_window is None:
            return None
        window = context_window if self.max_context_tokens is None else min(context_window, self.max_context_tokens)
        reserve = min(max_tokens or MAX_OUTPUT_RESERVE, MAX_OUTPUT_RESERVE)
        return window - reserve - self.compact_buffer_tokens


class RunRecorder(Protocol):
    """接收 compaction 的事件和摘要请求的用量；运行中由 RunState 提供。"""

    def emit(self, event: AgentEvent) -> None:
        """发布一个运行事件。"""
        ...

    def record_response(self, response: Message) -> None:
        """累计一次模型请求（一条 assistant 消息）的用量。"""
        ...


type SummaryRequest = Callable[[list[Message], RunRecorder], Awaitable[Message]]


class Compactor:
    """一个 Agent 的裁剪与 compaction；连续 3 次自动压缩失败后停止自动裁剪和压缩，任何一次成功重置计数。"""

    def __init__(
        self,
        context: "ContextManager",
        request: SummaryRequest,
        policy: CompactionPolicy,
        *,
        threshold: int | None,
        cwd: Path | None,
        file_roles: Mapping[str, FileRole] | None = None,
    ) -> None:
        """
        Args:
            context: 被压缩的上下文。
            request: 以主模型和主请求设置发出一次请求；上下文超限时抛出 ContextOverflowError。
            policy: 压缩参数。
            threshold: 自动压缩阈值；None 表示不自动压缩。
            cwd: 执行目录，用于文件清单中的路径显示。
            file_roles: 工具名到文件追踪角色（`read`/`modified`）的映射；默认覆盖内置文件工具。
        """
        self._context = context
        self._request = request
        self._policy = policy
        self._threshold = threshold
        self._cwd = cwd
        self._file_roles: Mapping[str, FileRole] = _DEFAULT_FILE_ROLES if file_roles is None else file_roles
        self._failures = 0

    @property
    def disabled(self) -> bool:
        """是否已因连续失败停止自动压缩。"""
        return self._failures >= MAX_AUTO_FAILURES

    def retarget(self, threshold: int | None) -> None:
        """模型切换后替换自动压缩阈值；None 表示不再自动压缩。"""
        self._threshold = threshold

    async def used_tokens(self) -> int:
        """当前视图的 token 用量：最近响应报告的 usage，加上其后追加内容的估算。"""
        history = self._context.history
        start = self._context.view_changed_at
        last = next(
            (i for i in range(len(history) - 1, start - 1, -1) if history[i].role == "assistant" and history[i].usage),
            None,
        )
        if last is None:
            return estimate_tokens(await self._context.build())
        usage = history[last].usage
        if usage is None:
            return estimate_tokens(await self._context.build())
        reported = usage.input_tokens + usage.output_tokens
        return reported + estimate_tokens(history[last + 1 :])

    async def maybe_compact(self, recorder: RunRecorder) -> None:
        """超过阈值时先裁剪，裁剪后仍超过才自动压缩；压缩失败只发出 CompactionFailed，不中断运行。

        Raises:
            Exception: 裁剪水位写入 MessageLog 失败；内存水位不变。
        """
        if self.disabled or self._threshold is None:
            return
        used = await self.used_tokens()
        if used <= self._threshold:
            return
        saved = self._prune(used, recorder) if self._policy.prune_tool_output else 0
        if saved and used - saved <= self._threshold:
            return
        await self._try_auto_compact(recorder)

    async def _try_auto_compact(self, recorder: RunRecorder) -> None:
        try:
            await self.compact("auto", recorder)
        except ElloError as exc:
            logger.warning("Auto compaction failed (failures={}/{}): {}", self._failures, MAX_AUTO_FAILURES, exc.code)

    def _prune(self, used: int, recorder: RunRecorder) -> int:
        """节省量达到 prune_min_tokens 时前移水位并发出 ContextPruned，返回省下的估算 token；否则返回 0。"""
        history = self._context.history
        checkpoint = self._context.last_checkpoint
        start = checkpoint.first_kept if checkpoint else 0
        old = self._context.pruned_before
        mark = choose_prune_mark(history, start=start, keep_recent_tokens=self._policy.prune_keep_recent_tokens)
        saved = prune_savings(history, start=start, old=old, new=mark) if mark > old else 0
        if saved <= 0 or saved < self._policy.prune_min_tokens:
            return 0
        pruned = newly_pruned(history, start=start, old=old, new=mark)
        self._context.prune(mark)
        logger.info("Context pruned: pruned_items={}, tokens_before={}, tokens_after={}", pruned, used, used - saved)
        recorder.emit(ContextPruned(tokens_before=used, tokens_after=used - saved, pruned=pruned))
        return saved

    async def compact(
        self, trigger: CompactionTrigger, recorder: RunRecorder, instructions: str | None = None
    ) -> ContextCompacted:
        """压缩较早的历史并写入 checkpoint。

        Raises:
            CompactionError: 没有可压缩的内容，或模型没有给出摘要。
            ContextOverflowError: 摘要请求在丢弃重试后仍超出窗口。
            ElloError: 摘要请求的其他模型错误。
        """
        started_at = time.monotonic()
        logger.info("Compaction started: trigger={}", trigger)
        recorder.emit(CompactionStarted(trigger=trigger))
        try:
            event = await self._compact(trigger, recorder, instructions)
        except ElloError as error:
            if trigger == "auto":
                self._failures += 1
            logger.warning(
                "Compaction failed: trigger={}, code={}, elapsed={:.2f}s",
                trigger,
                error.code.value,
                time.monotonic() - started_at,
            )
            recorder.emit(CompactionFailed(trigger=trigger, error=error, disabled=self.disabled))
            raise
        self._failures = 0
        logger.info(
            "Compaction completed: trigger={}, tokens_before={}, tokens_after={}, elapsed={:.2f}s",
            trigger,
            event.tokens_before,
            event.tokens_after,
            time.monotonic() - started_at,
        )
        recorder.emit(event)
        return event

    async def _compact(
        self, trigger: CompactionTrigger, recorder: RunRecorder, instructions: str | None
    ) -> ContextCompacted:
        history = self._context.history
        previous = self._context.last_checkpoint
        first_kept = previous.first_kept if previous else 0
        cut = choose_cut(history, first_kept, self._policy.keep_recent_tokens)
        if cut is None:
            raise CompactionError("Nothing to compact")
        tokens_before = await self.used_tokens()
        response = await self._summarize(recorder, instructions, first_kept)
        # 摘要请求保留工具定义以命中缓存；模型若仍调用工具，只取文本部分。
        summary = response.text.strip()
        if not summary:
            raise CompactionError("Model returned an empty summary")
        # 摘要请求不进入任何 message 记录；checkpoint 承载它的用量，会话累计才能计入。
        usage = UsageTotals().add(response.usage, requests=int(response.usage is not None))
        read, modified = self._files(previous, history[first_kept:cut])
        self._context.checkpoint(Checkpoint(summary, cut, read, modified, tokens_before, usage))
        tokens_after = estimate_tokens(await self._context.build())
        return ContextCompacted(trigger=trigger, tokens_before=tokens_before, tokens_after=tokens_after)

    async def _summarize(self, recorder: RunRecorder, instructions: str | None, first_kept: int) -> Message:
        prompt = SUMMARY_INSTRUCTION
        if instructions:
            prompt += f"\n\nAdditional focus from the user: {instructions}"
        omit = 0
        for attempt in range(MAX_SUMMARY_OVERFLOW_RETRIES + 1):
            built = await self._context.build(omit=omit)
            try:
                return await self._request([*built, Message.user(prompt)], recorder)
            except ContextOverflowError:
                if attempt == MAX_SUMMARY_OVERFLOW_RETRIES:
                    raise
                omit = self._omit_more(first_kept, omit, estimate_tokens(built))
        raise CompactionError("Summary request exhausted overflow retries")

    def _omit_more(self, first_kept: int, omit: int, total: int) -> int:
        """兜底：从摘要之后的原始消息开头按消息组丢弃约为超出量的内容。"""
        history = self._context.history
        start = first_kept + omit
        excess = total - self._threshold if self._threshold is not None else 0
        goal = max(excess, total // 4)
        dropped = 0
        pending = _pending_calls(history[: start + 1])
        for index in range(start + 1, len(history) + 1):
            dropped += estimate_tokens(history[index - 1 : index])
            if index < len(history) and _is_boundary_at(history, index, pending) and dropped >= goal:
                return index - first_kept
            if index < len(history):
                _advance_pending(pending, history[index])
        return len(history) - first_kept

    def _files(
        self, previous: Checkpoint | None, compacted: Sequence[Message]
    ) -> tuple[tuple[str, ...], tuple[str, ...]]:
        read = list(previous.read_files) if previous else []
        modified = list(previous.modified_files) if previous else []
        for message in compacted:
            for call in message.tool_calls:
                role = self._file_roles.get(call.name)
                if role is None:
                    continue
                if not isinstance(path := _arguments(call).get("file_path"), str):
                    continue
                target = modified if role == "modified" else read
                if (shown := self._display(path)) not in target:
                    target.append(shown)
        return tuple(path for path in read if path not in modified), tuple(modified)

    def _display(self, path: str) -> str:
        if self._cwd is None:
            return path
        absolute = Path(os.path.normpath(self._cwd / path))
        return str(absolute.relative_to(self._cwd)) if absolute.is_relative_to(self._cwd) else str(absolute)


def _advance_pending(pending: set[str], message: Message) -> None:
    if isinstance(message.item, FunctionCallItem):
        pending.add(message.item.call_id)
    elif message.tool_call_id is not None:
        pending.discard(message.tool_call_id)


def _pending_calls(messages: Sequence[Message]) -> set[str]:
    pending: set[str] = set()
    for message in messages:
        _advance_pending(pending, message)
    return pending


def _is_boundary_at(history: Sequence[Message], index: int, pending: set[str]) -> bool:
    if index >= len(history):
        return False
    item = history[index]
    if item.role == "user":
        return True
    rid = item.meta.response_id
    if item.role != "assistant" or not rid or (index > 0 and history[index - 1].meta.response_id == rid):
        return False
    return not pending


def is_cut_point(history: Sequence[Message], index: int) -> bool:
    """只在用户输入或无悬空工具调用的响应组起点切开。"""
    if index >= len(history):
        return False
    return _is_boundary_at(history, index, _pending_calls(history[:index]))


def choose_cut(history: Sequence[Message], first_kept: int, keep_recent_tokens: int) -> int | None:
    """选择切点：保留末尾约 keep_recent_tokens 的原文，只落在合法边界；没有可压缩内容时返回 None。"""
    candidate, kept = len(history), 0
    while candidate > first_kept and kept < keep_recent_tokens:
        candidate -= 1
        kept += estimate_tokens(history[candidate : candidate + 1])

    pending: set[str] = set()
    last_before: int | None = None
    first_after: int | None = None
    for index, message in enumerate(history):
        if index > first_kept and _is_boundary_at(history, index, pending):
            if index <= candidate:
                last_before = index
            elif first_after is None:
                first_after = index
        _advance_pending(pending, message)
    return last_before if last_before is not None else first_after


_ARGS_ADAPTER: TypeAdapter[dict[str, object]] = TypeAdapter(dict[str, object])


def _arguments(call: FunctionCallItem) -> dict[str, object]:
    try:
        return _ARGS_ADAPTER.validate_json(call.arguments or "{}")
    except ValueError:
        return {}
