# pyright: strict
"""全局 Usage FinOps 聚合模型：精确整型 Token、费用与缓存节省估算、日趋势、热力图与并发限额视图。"""

from __future__ import annotations

from typing import Literal

from pydantic import BaseModel, ConfigDict, Field

from ello.services.realtime.session_bus import HarnessId

type UsageWindow = Literal["24h", "7d", "30d", "90d"]
type HeatmapLevel = Literal[0, 1, 2, 3, 4]


class UsageByBotItem(BaseModel):
    """按 Bot 维度的 FinOps 聚合条目。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    bot_id: str
    bot_handle: str
    bot_display_name: str
    run_count: int = Field(ge=0)
    session_count: int = Field(ge=0)
    cost_usd_est: float = Field(ge=0.0)
    cache_savings_usd_est: float = Field(ge=0.0)
    input_tokens: int = Field(ge=0)
    output_tokens: int = Field(ge=0)
    cache_read_tokens: int = Field(ge=0)
    cache_write_tokens: int = Field(ge=0)
    total_tokens: int = Field(ge=0)


class UsageByHarnessItem(BaseModel):
    """按 Harness 维度的 FinOps 聚合条目（含费用占比与 Token 占比）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    harness: HarnessId
    run_count: int = Field(ge=0)
    session_count: int = Field(ge=0)
    cost_usd_est: float = Field(ge=0.0)
    cache_savings_usd_est: float = Field(ge=0.0)
    cost_share: float = Field(ge=0.0, le=1.0)
    input_tokens: int = Field(ge=0)
    output_tokens: int = Field(ge=0)
    cache_read_tokens: int = Field(ge=0)
    cache_write_tokens: int = Field(ge=0)
    total_tokens: int = Field(ge=0)
    token_share: float = Field(ge=0.0, le=1.0)


class UsageDailyPoint(BaseModel):
    """按 UTC 日历日聚合的费用与 Token 趋势点。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    date: str
    run_count: int = Field(ge=0)
    session_count: int = Field(ge=0)
    cost_usd_est: float = Field(ge=0.0)
    cache_savings_usd_est: float = Field(ge=0.0)
    input_tokens: int = Field(ge=0)
    output_tokens: int = Field(ge=0)
    cache_read_tokens: int = Field(ge=0)
    cache_write_tokens: int = Field(ge=0)
    total_tokens: int = Field(ge=0)
    cost_by_harness: dict[str, float] = Field(default_factory=dict)
    tokens_by_harness: dict[str, int] = Field(default_factory=dict)


class UsageHeatmapDay(BaseModel):
    """按 UTC 日历日聚合的 GitHub 风格活跃度热力图单元格。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    date: str
    run_count: int = Field(ge=0)
    session_count: int = Field(ge=0)
    total_tokens: int = Field(ge=0)
    cost_usd_est: float = Field(ge=0.0)
    level: HeatmapLevel = 0


class UsageLimitItem(BaseModel):
    """全局与 Per-Harness 并发/配额限额概览条目。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str
    harness: HarnessId | None = None
    label: str
    used: int = Field(ge=0)
    limit: int = Field(ge=1)
    used_percent: float = Field(ge=0.0, le=100.0)
    unit: str = "concurrent_runs"
    resets_at: str | None = None


class UsageReportResponse(BaseModel):
    """`GET /v1/usage` 完整 FinOps 聚合响应模型。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    window: UsageWindow
    window_start: str
    window_end: str
    bot_id: str | None = None
    harness: HarnessId | None = None
    cost_usd_est: float = Field(ge=0.0)
    cache_savings_usd_est: float = Field(ge=0.0)
    input_tokens: int = Field(ge=0)
    output_tokens: int = Field(ge=0)
    cache_read_tokens: int = Field(ge=0)
    cache_write_tokens: int = Field(ge=0)
    total_tokens: int = Field(ge=0)
    run_count: int = Field(ge=0)
    session_count: int = Field(ge=0)
    by_bot: tuple[UsageByBotItem, ...] = ()
    by_harness: tuple[UsageByHarnessItem, ...] = ()
    daily_series: tuple[UsageDailyPoint, ...] = ()
    heatmap_days: tuple[UsageHeatmapDay, ...] = ()
    active_days: int = Field(default=0, ge=0)
    current_streak: int = Field(default=0, ge=0)
    limits: tuple[UsageLimitItem, ...] = ()


__all__ = [
    "HeatmapLevel",
    "UsageByBotItem",
    "UsageByHarnessItem",
    "UsageDailyPoint",
    "UsageHeatmapDay",
    "UsageLimitItem",
    "UsageReportResponse",
    "UsageWindow",
]
