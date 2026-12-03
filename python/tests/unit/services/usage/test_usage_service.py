# pyright: strict
"""FinOps UsageService 单元测试：覆盖活跃连续天数 `_compute_streak` 边界行为。"""

from __future__ import annotations

from datetime import date, timedelta

from ello.services.usage.models import UsageHeatmapDay
from ello.services.usage.service import _compute_streak  # pyright: ignore[reportPrivateUsage]


def _build_days(run_counts: list[int], *, end_day: date = date(2026, 12, 3)) -> tuple[UsageHeatmapDay, ...]:
    start = end_day - timedelta(days=len(run_counts) - 1) if run_counts else end_day
    items: list[UsageHeatmapDay] = []
    for idx, count in enumerate(run_counts):
        day_str = (start + timedelta(days=idx)).isoformat()
        items.append(
            UsageHeatmapDay(
                date=day_str,
                run_count=count,
                session_count=1 if count > 0 else 0,
                total_tokens=count * 100,
                cost_usd_est=count * 0.01,
                level=1 if count > 0 else 0,
            )
        )
    return tuple(items)


def test_compute_streak_active_today_consecutive_days() -> None:
    """今日活跃且此前连续活跃多天时，准确累加至最近断档日。"""
    assert _compute_streak(_build_days([3, 0, 1, 2, 4])) == 3
    assert _compute_streak(_build_days([0, 0, 1])) == 1
    assert _compute_streak(_build_days([2])) == 1


def test_compute_streak_inactive_today_active_yesterday() -> None:
    """仅宽容今天尚未产生 Run（idx == 0），昨日活跃时延续昨日连击数。"""
    assert _compute_streak(_build_days([5, 0, 2, 1, 0])) == 2
    assert _compute_streak(_build_days([0, 1, 0])) == 1


def test_compute_streak_inactive_two_or_more_days_returns_zero() -> None:
    """近 2 天（今天与昨天）均无活跃时必须返回 0，绝不返回历史连击数。"""
    assert _compute_streak(_build_days([1, 2, 3, 0, 0])) == 0
    assert _compute_streak(_build_days([1, 2, 3, *([0] * 16)])) == 0
    assert _compute_streak(_build_days([4, *([0] * 100)])) == 0


def test_compute_streak_empty_and_all_zero_returns_zero() -> None:
    """空序列、单日零活跃与全零序列均返回 0。"""
    assert _compute_streak(()) == 0
    assert _compute_streak(_build_days([0])) == 0
    assert _compute_streak(_build_days([0, 0, 0, 0])) == 0
