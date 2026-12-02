# pyright: strict
"""RunScheduler 并发配额与防封号护栏策略配置（Per-Harness 并发上限 + 300ms 启动错峰）。"""

from __future__ import annotations

from pydantic import BaseModel, ConfigDict, Field, field_validator

DEFAULT_MAX_GLOBAL_RUNS = 6
DEFAULT_MAX_RUNS_PER_BOT = 3
DEFAULT_MAX_BACKGROUND_RUNS = 2
DEFAULT_LAUNCH_STAGGER_MS = 300

DEFAULT_PER_HARNESS_LIMITS: dict[str, int] = {
    "agy": 2,
    "claude": 2,
    "codex": 3,
    "native": 8,
}

DEFAULT_STAGGERED_HARNESSES: tuple[str, ...] = ("agy", "claude", "codex")


class HarnessConcurrencyPolicy(BaseModel):
    """不可变并发调度与外部 CLI 防封号护栏策略。

    默认严格执行 `11-agy-integration-and-ban-risk-study.md` 护栏 2：
    - `agy <= 2`、`claude <= 2`、`codex <= 3`、`native <= 8`；
    - 外部订阅制 CLI 启动错峰 `300ms`，防止共享 Keyring / OAuth Token 并发刷新竞态；
    - 后台自动任务独立限额，防止定时巡检饿死前台交互。
    """

    model_config = ConfigDict(frozen=True, extra="forbid")

    max_global_runs: int = Field(default=DEFAULT_MAX_GLOBAL_RUNS, ge=1)
    max_runs_per_bot: int = Field(default=DEFAULT_MAX_RUNS_PER_BOT, ge=1)
    max_background_runs: int = Field(default=DEFAULT_MAX_BACKGROUND_RUNS, ge=1)
    per_harness_limits: dict[str, int] = Field(default_factory=lambda: dict(DEFAULT_PER_HARNESS_LIMITS))
    default_external_harness_limit: int = Field(default=2, ge=1)
    launch_stagger_ms: int = Field(default=DEFAULT_LAUNCH_STAGGER_MS, ge=0)
    staggered_harnesses: tuple[str, ...] = DEFAULT_STAGGERED_HARNESSES

    @field_validator("per_harness_limits")
    @classmethod
    def _validate_harness_limits(cls, value: dict[str, int]) -> dict[str, int]:
        for harness_id, limit in value.items():
            if not harness_id.strip():
                raise ValueError("Harness id in per_harness_limits must not be empty")
            if limit < 1:
                raise ValueError(f"Concurrency limit for harness '{harness_id}' must be >= 1, got {limit}")
        return dict(value)

    def limit_for_harness(self, harness_id: str) -> int:
        """返回指定 Harness 的最大并行执行上限。"""
        return self.per_harness_limits.get(harness_id, self.default_external_harness_limit)

    def requires_stagger(self, harness_id: str) -> bool:
        """判断目标 Harness 启动子进程前是否必须经过串行错峰保护。"""
        return self.launch_stagger_ms > 0 and harness_id in self.staggered_harnesses

    @property
    def launch_stagger_sec(self) -> float:
        """启动错峰间隔（秒）。"""
        return self.launch_stagger_ms / 1000.0


__all__ = [
    "DEFAULT_LAUNCH_STAGGER_MS",
    "DEFAULT_MAX_BACKGROUND_RUNS",
    "DEFAULT_MAX_GLOBAL_RUNS",
    "DEFAULT_MAX_RUNS_PER_BOT",
    "DEFAULT_PER_HARNESS_LIMITS",
    "DEFAULT_STAGGERED_HARNESSES",
    "HarnessConcurrencyPolicy",
]
