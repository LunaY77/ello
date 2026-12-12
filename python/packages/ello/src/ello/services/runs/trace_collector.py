# pyright: strict
"""外部 CLI Harness（Claude / AGY / Codex）工具调用与分段思考时序采集器。"""

from __future__ import annotations

import json
from collections.abc import Mapping
from dataclasses import dataclass, field
from typing import Literal

from pydantic import JsonValue

from ello.services.realtime.session_bus import SessionEventType
from ello_agent.messages import (
    FunctionCallItem,
    FunctionCallOutputItem,
    ItemMeta,
    Message,
    ReasoningItem,
    ReasoningSummaryPart,
)

MAX_TOOL_OUTPUT_BYTES = 64 * 1024
MAX_TOOL_ARGS_BYTES = 16 * 1024
MAX_TRACE_EVENTS = 512
_TRUNCATED_SUFFIX = "\n...[truncated]"


def _truncate_utf8(text: str, max_bytes: int) -> str:
    """按 UTF-8 字节上限安全截断文本，防止超大工具输出撑爆会话日志。"""
    encoded = text.encode("utf-8")
    if len(encoded) <= max_bytes:
        return text
    suffix_bytes = len(_TRUNCATED_SUFFIX.encode("utf-8"))
    keep = max(0, max_bytes - suffix_bytes)
    return encoded[:keep].decode("utf-8", errors="ignore") + _TRUNCATED_SUFFIX


def _serialize_tool_arguments(raw: object) -> str:
    """将工具入参规范化为有界合法 JSON 字符串。"""
    if raw is None:
        return "{}"
    if isinstance(raw, str):
        stripped = raw.strip()
        if not stripped:
            return "{}"
        try:
            json.loads(stripped)
            normalized = stripped
        except ValueError:
            normalized = json.dumps({"raw": stripped}, ensure_ascii=False, separators=(",", ":"))
    else:
        try:
            normalized = json.dumps(raw, ensure_ascii=False, separators=(",", ":"))
        except TypeError:
            normalized = json.dumps({"raw": str(raw)}, ensure_ascii=False, separators=(",", ":"))
    if len(normalized.encode("utf-8")) <= MAX_TOOL_ARGS_BYTES:
        return normalized
    return json.dumps(
        {"raw": _truncate_utf8(normalized, MAX_TOOL_ARGS_BYTES - 64)},
        ensure_ascii=False,
        separators=(",", ":"),
    )


def _stringify_tool_output(raw: object) -> str:
    """将工具结果载荷转为可读字符串。"""
    if raw is None:
        return ""
    if isinstance(raw, str):
        return raw
    try:
        return json.dumps(raw, ensure_ascii=False, separators=(",", ":"))
    except TypeError:
        return str(raw)


def _new_str_list() -> list[str]:
    return []


@dataclass(slots=True)
class _CollectedToolCall:
    """单次外部工具调用的流式状态与终态输出快照。"""

    call_id: str
    name: str
    arguments_json: str = "{}"
    delta_chunks: list[str] = field(default_factory=_new_str_list)
    delta_bytes: int = 0
    delta_truncated: bool = False
    finished: bool = False
    failed: bool = False
    final_output: str = ""


type _TraceStep = tuple[Literal["thinking"], str] | tuple[Literal["tool"], _CollectedToolCall]


class ExternalRunTraceCollector:
    """在外部 CLI Run 执行期按真实时序采集分段思考与工具调用，供终态落盘 `SessionJournal`。"""

    def __init__(self) -> None:
        self._thinking_buf: list[str] = []
        self._steps: list[_TraceStep] = []
        self._tools_by_id: dict[str, _CollectedToolCall] = {}
        self._tool_seq: int = 0

    def has_tool_calls(self) -> bool:
        """返回本轮是否采集到至少一次外部工具调用。"""
        return bool(self._tools_by_id)

    def iter_tool_calls(self) -> tuple[tuple[str, str, bool], ...]:
        """返回按发生顺序排列的 `(name, arguments_json, failed)` 元组，供产物采集器消费。"""
        return tuple(
            (step[1].name, step[1].arguments_json, step[1].failed) for step in self._steps if step[0] == "tool"
        )

    def record_event(self, event: SessionEventType, payload: Mapping[str, JsonValue] | None) -> None:
        """消费 `THINKING_DELTA` / `TOOL_STARTED` / `TOOL_DELTA` / `TOOL_FINISHED` 事件并保持真实时序。"""
        if payload is None:
            return
        if event == SessionEventType.THINKING_DELTA:
            self._record_thinking_delta(payload)
        elif event == SessionEventType.TOOL_STARTED:
            self._record_tool_started(payload)
        elif event == SessionEventType.TOOL_DELTA:
            self._record_tool_delta(payload)
        elif event == SessionEventType.TOOL_FINISHED:
            self._record_tool_finished(payload)

    def _record_thinking_delta(self, payload: Mapping[str, JsonValue]) -> None:
        raw = payload.get("delta")
        if not isinstance(raw, str) or not raw:
            raw = payload.get("text")
        if isinstance(raw, str) and raw:
            self._thinking_buf.append(raw)

    def _flush_thinking_segment(self) -> None:
        if not self._thinking_buf:
            return
        text = "".join(self._thinking_buf)
        self._thinking_buf.clear()
        if text.strip() and len(self._steps) < MAX_TRACE_EVENTS:
            self._steps.append(("thinking", text))

    def _record_tool_started(self, payload: Mapping[str, JsonValue]) -> None:
        self._flush_thinking_segment()
        raw_id = payload.get("call_id") or payload.get("id")
        if isinstance(raw_id, str) and raw_id.strip():
            call_id = raw_id.strip()
        else:
            self._tool_seq += 1
            call_id = f"ext_call_{self._tool_seq}"

        raw_name = payload.get("name") or payload.get("tool_name") or payload.get("display_title") or "tool"
        name = str(raw_name).strip() or "tool"
        raw_args = payload.get("arguments")
        if raw_args is None:
            raw_args = payload.get("input")
        args_json = _serialize_tool_arguments(raw_args)

        existing = self._tools_by_id.get(call_id)
        if existing is not None:
            existing.name = name
            if args_json != "{}":
                existing.arguments_json = args_json
            return

        if len(self._steps) >= MAX_TRACE_EVENTS:
            return
        call = _CollectedToolCall(call_id=call_id, name=name, arguments_json=args_json)
        self._tools_by_id[call_id] = call
        self._steps.append(("tool", call))

    def _record_tool_delta(self, payload: Mapping[str, JsonValue]) -> None:
        raw_id = payload.get("call_id") or payload.get("id")
        if not isinstance(raw_id, str) or not raw_id.strip():
            return
        call = self._tools_by_id.get(raw_id.strip())
        if call is None or call.delta_truncated:
            return
        raw_chunk = payload.get("delta") or payload.get("output") or payload.get("text")
        chunk = _stringify_tool_output(raw_chunk)
        if not chunk:
            return
        chunk_bytes = len(chunk.encode("utf-8"))
        if call.delta_bytes + chunk_bytes > MAX_TOOL_OUTPUT_BYTES:
            remaining = max(0, MAX_TOOL_OUTPUT_BYTES - call.delta_bytes)
            if remaining > 0:
                call.delta_chunks.append(_truncate_utf8(chunk, remaining))
            call.delta_bytes = MAX_TOOL_OUTPUT_BYTES
            call.delta_truncated = True
            return
        call.delta_chunks.append(chunk)
        call.delta_bytes += chunk_bytes

    def _record_tool_finished(self, payload: Mapping[str, JsonValue]) -> None:
        raw_id = payload.get("call_id") or payload.get("id")
        call_id = raw_id.strip() if isinstance(raw_id, str) and raw_id.strip() else ""
        call = self._tools_by_id.get(call_id) if call_id else None
        if call is None:
            if not call_id:
                self._tool_seq += 1
                call_id = f"ext_call_{self._tool_seq}"
            if len(self._steps) >= MAX_TRACE_EVENTS:
                return
            self._flush_thinking_segment()
            raw_name = payload.get("name") or payload.get("tool_name") or "tool"
            call = _CollectedToolCall(call_id=call_id, name=str(raw_name).strip() or "tool")
            self._tools_by_id[call_id] = call
            self._steps.append(("tool", call))

        raw_args = payload.get("arguments")
        if raw_args is None:
            raw_args = payload.get("input")
        if raw_args is not None and call.arguments_json == "{}":
            args_json = _serialize_tool_arguments(raw_args)
            if args_json != "{}":
                call.arguments_json = args_json

        raw_out = payload.get("output")
        if raw_out is None or raw_out == "":
            raw_out = payload.get("result")
        if raw_out is None or raw_out == "":
            raw_out = payload.get("error")
        out_text = _stringify_tool_output(raw_out)
        if not out_text and call.delta_chunks:
            out_text = "".join(call.delta_chunks)

        outcome_val = payload.get("outcome")
        status_val = payload.get("status")
        failed = (
            outcome_val == "failed"
            or status_val == "failed"
            or bool(payload.get("is_error"))
            or (payload.get("error") is not None and str(payload.get("error")).strip() != "")
        )
        call.finished = True
        call.failed = failed
        call.final_output = _truncate_utf8(out_text, MAX_TOOL_OUTPUT_BYTES)

    def build_journal_messages(self, *, run_id: str) -> list[Message]:
        """将采集到的交错思考与工具调用转换为配对完整的 DAG v4 `Message` 列表。"""
        if not self.has_tool_calls():
            return []
        self._flush_thinking_segment()

        messages: list[Message] = []
        for step in self._steps:
            if step[0] == "thinking":
                messages.append(
                    Message(
                        item=ReasoningItem(summary=[ReasoningSummaryPart(text=step[1])]),
                        meta=ItemMeta(run_id=run_id),
                    )
                )
                continue

            call = step[1]
            messages.append(
                Message(
                    item=FunctionCallItem(
                        call_id=call.call_id,
                        name=call.name,
                        arguments=call.arguments_json,
                    ),
                    meta=ItemMeta(run_id=run_id),
                )
            )
            if call.finished:
                out_text = call.final_output
                if call.failed and not out_text.strip():
                    out_text = "[error] Tool execution failed."
                meta = (
                    ItemMeta(run_id=run_id, metadata={"outcome": "failed"}) if call.failed else ItemMeta(run_id=run_id)
                )
            else:
                partial = _truncate_utf8("".join(call.delta_chunks), MAX_TOOL_OUTPUT_BYTES) if call.delta_chunks else ""
                suffix = "[interrupted] Tool call did not finish before run ended."
                out_text = f"{partial}\n{suffix}" if partial else suffix
                meta = ItemMeta(run_id=run_id, metadata={"outcome": "interrupted"})
            messages.append(
                Message(
                    item=FunctionCallOutputItem(call_id=call.call_id, output=out_text),
                    meta=meta,
                )
            )
        return messages


__all__ = [
    "MAX_TOOL_ARGS_BYTES",
    "MAX_TOOL_OUTPUT_BYTES",
    "MAX_TRACE_EVENTS",
    "ExternalRunTraceCollector",
]
