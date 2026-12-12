"""确定性执行循环护栏（LoopGuard）：识别重复调用、连续失败、A↔B 乒乓与压缩空转。"""

import json
from collections import deque
from dataclasses import dataclass
from typing import Literal

from pydantic import BaseModel, ConfigDict, Field

from ello_agent.errors import RunLimitError
from ello_agent.messages import FunctionCallItem
from ello_agent.tools import ToolRound

type LoopGuardAction = Literal["ok", "nudge", "trip"]


class LoopDetectedError(RunLimitError):
    """LoopGuard 判定进入死循环并安全熔断。"""

    default_message = "Agent loop terminated by LoopGuard due to repeated unproductive actions"


class LoopGuardConfig(BaseModel):
    """LoopGuard 触发阈值配置；均为正整数。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    repeat_warn: int = Field(default=3, ge=2)
    repeat_stop: int = Field(default=5, ge=3)
    fail_warn: int = Field(default=4, ge=2)
    fail_stop: int = Field(default=7, ge=3)
    pingpong_cycles: int = Field(default=3, ge=2)
    compaction_min_progress: int = Field(default=3, ge=1)


@dataclass(frozen=True)
class LoopGuardVerdict:
    """单轮护栏判定结果。"""

    action: LoopGuardAction
    reason: str = ""
    reminder: str = ""


def canonical_call_fingerprint(call: FunctionCallItem) -> tuple[str, str]:
    """将单次工具调用规范化为 `(tool_name, canonical_json_args)` 指纹。"""
    try:
        parsed = json.loads(call.arguments)
        canonical = json.dumps(parsed, sort_keys=True, separators=(",", ":"), ensure_ascii=False)
    except (TypeError, ValueError):
        canonical = call.arguments.strip()
    return (call.name, canonical)


class LoopGuard:
    """运行级确定性死循环检测器；L1 追加队尾 `<system-reminder>` 保缓存，L2 安全熔断。"""

    def __init__(self, config: LoopGuardConfig | None = None) -> None:
        self._config = config or LoopGuardConfig()
        self._last_round_fp: tuple[tuple[str, str], ...] | None = None
        self._repeat_streak: int = 0
        self._fail_streak: int = 0
        self._recent_round_fps: deque[tuple[tuple[str, str], ...]] = deque(maxlen=16)
        self._pingpong_nudged: bool = False
        self._rounds_since_compaction: int = 0
        self._compaction_count: int = 0

    def record_tool_round(self, tool_round: ToolRound) -> LoopGuardVerdict:
        """记录一轮工具执行并返回 L0/L1/L2 判定。"""
        round_fp = tuple(canonical_call_fingerprint(call) for call in tool_round.calls)
        results = list(tool_round.results())
        self._rounds_since_compaction += 1

        # 1. 完全重复调用检测
        if round_fp == self._last_round_fp:
            self._repeat_streak += 1
        else:
            self._last_round_fp = round_fp
            self._repeat_streak = 1

        # 2. 连续工具全失败检测
        all_failed = bool(results) and all(res.outcome == "failed" for res in results)
        if all_failed:
            self._fail_streak += 1
        else:
            self._fail_streak = 0

        # 3. 记录近期指纹以检测 A↔B 乒乓
        self._recent_round_fps.append(round_fp)

        # 优先判 L2 熔断
        if self._repeat_streak >= self._config.repeat_stop:
            tool_names = ", ".join(fp[0] for fp in round_fp)
            return LoopGuardVerdict(
                action="trip",
                reason="repeated_identical_call",
                reminder=f"LoopGuard tripped: identical tool call ({tool_names}) repeated {self._repeat_streak} times.",
            )
        if self._fail_streak >= self._config.fail_stop:
            return LoopGuardVerdict(
                action="trip",
                reason="consecutive_tool_failures",
                reminder=f"LoopGuard tripped: {self._fail_streak} consecutive tool rounds all failed.",
            )
        if self._is_pingpong(self._config.pingpong_cycles + 1):
            return LoopGuardVerdict(
                action="trip",
                reason="pingpong_loop",
                reminder="LoopGuard tripped: persistent A<->B ping-pong tool loop did not resolve after reminder.",
            )

        # 次之判 L1 队尾纠偏（绝不修改前缀历史）
        if self._repeat_streak == self._config.repeat_warn:
            tool_names = ", ".join(fp[0] for fp in round_fp)
            return LoopGuardVerdict(
                action="nudge",
                reason="repeated_identical_call",
                reminder=(
                    "<system-reminder>\n"
                    f"You have invoked the exact same tool call ({tool_names}) {self._repeat_streak} times in a row. "
                    "Stop repeating the same call; inspect the output carefully and choose a different approach.\n"
                    "</system-reminder>"
                ),
            )
        if self._fail_streak == self._config.fail_warn:
            return LoopGuardVerdict(
                action="nudge",
                reason="consecutive_tool_failures",
                reminder=(
                    "<system-reminder>\n"
                    f"The last {self._fail_streak} consecutive tool rounds all failed. "
                    "Pause and diagnose the root cause before running another tool call; do not blindly retry.\n"
                    "</system-reminder>"
                ),
            )
        if self._is_pingpong(self._config.pingpong_cycles) and not self._pingpong_nudged:
            self._pingpong_nudged = True
            return LoopGuardVerdict(
                action="nudge",
                reason="pingpong_loop",
                reminder=(
                    "<system-reminder>\n"
                    "You are oscillating in an A<->B tool call cycle without making forward progress. "
                    "Step back, verify your assumptions, and try a genuinely different strategy.\n"
                    "</system-reminder>"
                ),
            )
        return LoopGuardVerdict(action="ok")

    def record_compaction(self) -> LoopGuardVerdict:
        """记录一次 Compaction；若连续两次压缩之间净推进不足则直接 L2 熔断。"""
        self._compaction_count += 1
        if self._compaction_count >= 2 and self._rounds_since_compaction < self._config.compaction_min_progress:
            return LoopGuardVerdict(
                action="trip",
                reason="compaction_stall",
                reminder=(
                    f"LoopGuard tripped: only {self._rounds_since_compaction} tool round(s) progressed "
                    f"between consecutive compactions (minimum {self._config.compaction_min_progress})."
                ),
            )
        self._rounds_since_compaction = 0
        return LoopGuardVerdict(action="ok")

    def _is_pingpong(self, cycles: int) -> bool:
        needed = cycles * 2
        if len(self._recent_round_fps) < needed:
            return False
        tail = list(self._recent_round_fps)[-needed:]
        first, second = tail[0], tail[1]
        if first == second:
            return False
        return all(tail[idx] == (first if idx % 2 == 0 else second) for idx in range(needed))
