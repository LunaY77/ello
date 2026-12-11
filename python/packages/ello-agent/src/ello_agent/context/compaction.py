"""Compaction：护 KV Cache 双水位批量裁剪/压缩、仅摘要 history[:cut]、Map-Reduce 分块与 WorkingLedger 注入。"""

import inspect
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
from ello_agent.messages import FunctionCallItem, JsonObject, Message, UsageTotals

from .checkpoint import Checkpoint
from .pruning import choose_prune_mark, newly_pruned, prune_savings
from .tokens import estimate_tokens

if TYPE_CHECKING:
    from .manager import ContextManager

MAX_AUTO_FAILURES = 3
MAX_SUMMARY_OVERFLOW_RETRIES = 3
MAX_OUTPUT_RESERVE = 32_000
_MIN_NON_TOOL_SUMMARY_CHARS = 200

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

## Dead Ends (Ruled Out Hypotheses)
Approaches, edits, or hypotheses that were tried and failed or ruled out, and why, so we never repeat them.

## Last Verification State
Exact verification commands run (tests, linters, builds), their exit codes, and specific passing/failing test names.

## Errors and Fixes
Failures encountered, their causes and how they were resolved.

## Next Steps
The concrete next actions, in order.

## Critical Context
Facts needed to continue: paths, identifiers, commands, values, open questions.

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


type SummaryRequest = Callable[..., Awaitable[Message]]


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
        tool_specs: Sequence[JsonObject] = (),
    ) -> None:
        self._context = context
        self._request = request
        self._policy = policy
        self._threshold = threshold
        self._cwd = cwd
        self._file_roles: Mapping[str, FileRole] = _DEFAULT_FILE_ROLES if file_roles is None else file_roles
        self._tool_specs: tuple[JsonObject, ...] = tuple(tool_specs)
        self._failures = 0

    @property
    def disabled(self) -> bool:
        """是否已因连续失败停止自动压缩。"""
        return self._failures >= MAX_AUTO_FAILURES

    def retarget(self, threshold: int | None) -> None:
        """模型切换后替换自动压缩阈值；None 表示不再自动压缩。"""
        self._threshold = threshold

    async def used_tokens(self) -> int:
        """当前视图的 token 用量：最近响应报告的 usage，加上其后追加内容的估算（含 tool schemas）。"""
        history = self._context.history
        start = self._context.view_changed_at
        last = next(
            (i for i in range(len(history) - 1, start - 1, -1) if history[i].role == "assistant" and history[i].usage),
            None,
        )
        if last is None:
            return estimate_tokens(await self._context.build(), tool_specs=self._tool_specs)
        usage = history[last].usage
        if usage is None:
            return estimate_tokens(await self._context.build(), tool_specs=self._tool_specs)
        reported = usage.input_tokens + usage.output_tokens
        return reported + estimate_tokens(history[last + 1 :])

    async def maybe_compact(self, recorder: RunRecorder) -> bool:
        """护 KV Cache 双水位策略：低于硬阈值不改写前缀；超阈值时先批量裁剪，不够则结构化压缩。

        Returns:
            True 表示本次执行了结构化 Compaction，False 表示未触发或仅批量裁剪。
        """
        if self.disabled or self._threshold is None:
            return False
        used = await self.used_tokens()
        if used <= self._threshold:
            return False
        saved = self._prune(used, recorder) if self._policy.prune_tool_output else 0
        if saved and used - saved <= self._threshold:
            return False
        return await self._try_auto_compact(recorder)

    async def _try_auto_compact(self, recorder: RunRecorder) -> bool:
        try:
            await self.compact("auto", recorder)
        except ElloError as exc:
            logger.warning("Auto compaction failed (failures={}/{}): {}", self._failures, MAX_AUTO_FAILURES, exc.code)
            return False
        return True

    def _prune(self, used: int, recorder: RunRecorder) -> int:
        """批量裁剪：仅当单次节省量达到 prune_min_tokens 时一次性前移水位，避免高频小步击穿 KV Cache。"""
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
        """压缩较早的历史并写入带确定性 WorkingLedger 与真实锚点的 checkpoint。"""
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
        await self._context.ledger.refresh_git(self._cwd)
        response, summary_usage = await self._summarize(recorder, instructions, first_kept=first_kept, cut=cut)
        summary = response.text.strip()
        if not summary:
            raise CompactionError("Model returned an empty summary")
        read_files, modified_files = self._merged_files(previous, history[first_kept:cut])
        ledger_snapshot = self._context.ledger.render()
        first_kept_node_id = self._context.node_id_at(cut)
        self._context.checkpoint(
            Checkpoint(
                summary=summary,
                first_kept=cut,
                read_files=read_files,
                modified_files=modified_files,
                tokens_before=tokens_before,
                usage=summary_usage,
                first_kept_node_id=first_kept_node_id,
                git_head_sha=self._context.ledger.git_head_sha,
                ledger_snapshot=ledger_snapshot,
            )
        )
        tokens_after = estimate_tokens(await self._context.build(), tool_specs=self._tool_specs)
        return ContextCompacted(trigger=trigger, tokens_before=tokens_before, tokens_after=tokens_after)

    async def _summarize(
        self,
        recorder: RunRecorder,
        instructions: str | None,
        *,
        first_kept: int,
        cut: int,
    ) -> tuple[Message, UsageTotals]:
        prompt = SUMMARY_INSTRUCTION
        if instructions:
            prompt += f"\n\nAdditional focus from the user: {instructions}"
        # 仅把 history[:cut] 送入摘要，彻底消除与保留原文 history[cut:] 的重叠。
        built = await self._context.build(end=cut)
        try:
            response = await self._request_summary([*built, Message.user(prompt)], recorder)
        except ContextOverflowError:
            return await self._map_reduce_summarize(
                recorder,
                prompt=prompt,
                first_kept=first_kept,
                cut=cut,
            )
        usage = UsageTotals().add(response.usage, requests=int(response.usage is not None))
        return response, usage

    async def _map_reduce_summarize(
        self,
        recorder: RunRecorder,
        *,
        prompt: str,
        first_kept: int,
        cut: int,
    ) -> tuple[Message, UsageTotals]:
        """超限兜底：仅在合法调用配对边界执行 Map-Reduce 分块摘要，走完整投影管线并累加两段用量。"""
        history = self._context.history
        mid = _find_split_boundary(history, first_kept, cut)
        if mid is None or mid <= first_kept or mid >= cut:
            raise ContextOverflowError("No valid tool-pair split boundary available for Map-Reduce compaction")

        system_msgs = [m for m in await self._context.build(end=first_kept) if m.role == "system"]
        previous = self._context.last_checkpoint
        prev_block = [Message.user(previous.render())] if previous else []

        # Map 阶段：经 ContextManager 裁剪/渲染/图片过滤管线投影前半段
        first_chunk = self._context.project_slice(first_kept, mid)
        first_summary_msg = await self._request_summary(
            [*system_msgs, *prev_block, *first_chunk, Message.user(prompt)],
            recorder,
        )
        total_usage = UsageTotals().add(first_summary_msg.usage, requests=int(first_summary_msg.usage is not None))
        first_summary_text = first_summary_msg.text.strip()
        if not first_summary_text:
            raise CompactionError("Map-Reduce first chunk returned empty summary")

        # Reduce 阶段：前半段摘要 + 投影后的后半段原文生成最终统一摘要
        second_chunk = self._context.project_slice(mid, cut)
        reduce_messages = [
            *system_msgs,
            Message.user(f"Intermediate summary of earlier portion:\n\n{first_summary_text}"),
            *second_chunk,
            Message.user(prompt),
        ]
        final_msg = await self._request_summary(reduce_messages, recorder)
        total_usage = total_usage.add(final_msg.usage, requests=int(final_msg.usage is not None))
        return final_msg, total_usage

    async def _request_summary(self, messages: list[Message], recorder: RunRecorder) -> Message:
        """强制 `tool_choice="none"` 发起摘要；若整组响应含工具调用且正文过短，剥离 tools 重试一次。"""
        response = await self._invoke_request(messages, recorder, include_tools=True, tool_choice="none")
        text = response.text.strip()
        had_tool_calls = bool(response.tool_calls) or (
            isinstance(response.metadata, dict) and response.metadata.get("summary_had_tool_calls") is True
        )
        if had_tool_calls and len(text) < _MIN_NON_TOOL_SUMMARY_CHARS:
            logger.warning(
                "Compaction summary attempted tool call with short text ({} chars); retrying without tools",
                len(text),
            )
            response = await self._invoke_request(messages, recorder, include_tools=False, tool_choice="none")
        return response

    async def _invoke_request(
        self,
        messages: list[Message],
        recorder: RunRecorder,
        *,
        include_tools: bool,
        tool_choice: str | None,
    ) -> Message:
        sig = inspect.signature(self._request)
        kwargs: dict[str, object] = {}
        if "include_tools" in sig.parameters:
            kwargs["include_tools"] = include_tools
        if "tool_choice" in sig.parameters:
            kwargs["tool_choice"] = tool_choice
        return await self._request(messages, recorder, **kwargs)

    def _merged_files(
        self, previous: Checkpoint | None, compacted: Sequence[Message]
    ) -> tuple[tuple[str, ...], tuple[str, ...]]:
        """优先以 WorkingLedger（真实 git 状态 + 成功工具钩子）为准，并兼容无工具钩子的历史回放。"""
        ledger = self._context.ledger
        read = list(ledger.read_files)
        modified = list(ledger.modified_files)
        # 若 WorkingLedger 尚未记录任何文件（如离线纯历史测试），回退到仅统计成功调用的历史扫描。
        if not read and not modified:
            if previous:
                read.extend(previous.read_files)
                modified.extend(previous.modified_files)
            outcomes = {msg.tool_call_id: msg.outcome for msg in compacted if msg.tool_call_id is not None}
            for message in compacted:
                for call in message.tool_calls:
                    if outcomes.get(call.call_id) == "failed":
                        continue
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
    """合法切点：任意 `user` 消息，或无悬空工具调用的 `assistant` 响应组起点（解除对 response_id 的强绑定）。"""
    if index >= len(history):
        return False
    item = history[index]
    if item.role == "user":
        return True
    if item.role != "assistant":
        return False
    rid = item.meta.response_id
    if rid and index > 0 and history[index - 1].meta.response_id == rid:
        return False
    return not pending


def is_cut_point(history: Sequence[Message], index: int) -> bool:
    """只在用户输入或无悬空工具调用的响应组起点切开。"""
    if index >= len(history):
        return False
    return _is_boundary_at(history, index, _pending_calls(history[:index]))


def _find_split_boundary(history: Sequence[Message], start: int, end: int) -> int | None:
    target = start + (end - start) // 2
    pending = _pending_calls(history[:start])
    best: int | None = None
    best_dist = end - start
    for idx in range(start, end):
        if idx > start and _is_boundary_at(history, idx, pending):
            dist = abs(idx - target)
            if dist < best_dist:
                best = idx
                best_dist = dist
        _advance_pending(pending, history[idx])
    return best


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
