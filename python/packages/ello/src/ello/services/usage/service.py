# pyright: strict
"""全局 Usage FinOps 聚合服务：基于 SQLite `runs` 表免锁 WAL 快照聚合费用、Token、趋势、热力图与限额。"""

from __future__ import annotations

import json
from collections.abc import Callable, Sequence
from dataclasses import dataclass, field
from datetime import UTC, date, datetime, timedelta
from typing import cast

from ello.core.database import Database, utc
from ello.core.logging import log
from ello.models import BotRow, RunRow
from ello.services.harness.agy_quota import AgyQuotaSnapshot, get_active_agy_quota_snapshot
from ello.services.realtime.session_bus import HARNESS_IDS, HarnessId
from ello.services.runs.gate import ConcurrencySnapshot
from ello.services.runs.policy import HarnessConcurrencyPolicy

from .models import (
    HeatmapLevel,
    UsageByBotItem,
    UsageByHarnessItem,
    UsageDailyPoint,
    UsageHeatmapDay,
    UsageLimitItem,
    UsageReportResponse,
    UsageWindow,
)
from .repository import UsageRepository

_HEATMAP_DAYS = 44 * 7  # 44 周 = 308 天，直接匹配前端 UsageDialog 44x7 活跃度热力图
_USD_ROUND_DIGITS = 6
_SHARE_ROUND_DIGITS = 6
_WINDOW_DELTAS: dict[UsageWindow, timedelta] = {
    "24h": timedelta(hours=24),
    "7d": timedelta(days=7),
    "30d": timedelta(days=30),
    "90d": timedelta(days=90),
}
_WINDOW_SERIES_DAYS: dict[UsageWindow, int] = {
    "24h": 1,
    "7d": 7,
    "30d": 30,
    "90d": 90,
}
_CANONICAL_HARNESS_ORDER: tuple[HarnessId, ...] = ("native", "claude", "codex", "agy")


@dataclass(frozen=True, slots=True)
class _ParsedTokens:
    input_tokens: int
    output_tokens: int
    cache_read_tokens: int
    cache_write_tokens: int

    @property
    def total(self) -> int:
        return self.input_tokens + self.output_tokens + self.cache_read_tokens + self.cache_write_tokens


@dataclass(slots=True)
class _BucketAcc:
    run_count: int = 0
    sessions: set[str] = field(default_factory=lambda: set[str]())
    cost_usd_est: float = 0.0
    cache_savings_usd_est: float = 0.0
    input_tokens: int = 0
    output_tokens: int = 0
    cache_read_tokens: int = 0
    cache_write_tokens: int = 0

    def add(self, run: RunRow, tokens: _ParsedTokens) -> None:
        self.run_count += 1
        self.sessions.add(run.session_id)
        self.cost_usd_est += max(0.0, float(run.cost_usd_est or 0.0))
        self.cache_savings_usd_est += max(0.0, float(run.cache_savings_usd_est or 0.0))
        self.input_tokens += tokens.input_tokens
        self.output_tokens += tokens.output_tokens
        self.cache_read_tokens += tokens.cache_read_tokens
        self.cache_write_tokens += tokens.cache_write_tokens

    @property
    def total_tokens(self) -> int:
        return self.input_tokens + self.output_tokens + self.cache_read_tokens + self.cache_write_tokens


@dataclass(slots=True)
class _DayAcc:
    bucket: _BucketAcc = field(default_factory=_BucketAcc)
    cost_by_harness: dict[str, float] = field(default_factory=lambda: dict[str, float]())
    tokens_by_harness: dict[str, int] = field(default_factory=lambda: dict[str, int]())

    def add(self, run: RunRow, harness: HarnessId, tokens: _ParsedTokens) -> None:
        self.bucket.add(run, tokens)
        cost = max(0.0, float(run.cost_usd_est or 0.0))
        self.cost_by_harness[harness] = self.cost_by_harness.get(harness, 0.0) + cost
        self.tokens_by_harness[harness] = self.tokens_by_harness.get(harness, 0) + tokens.total


def _coerce_non_neg_int(raw: object) -> int:
    if isinstance(raw, bool):
        return 0
    if isinstance(raw, int):
        return max(0, raw)
    if isinstance(raw, float):
        return max(0, int(raw))
    return 0


def _parse_usage_tokens(usage_json: str | None) -> _ParsedTokens:
    """从 `runs.usage_json` 解析 4 类精确非负整型 Token（兼容 input/prompt 与 output/completion 命名）。"""
    if not usage_json:
        return _ParsedTokens(0, 0, 0, 0)
    try:
        loaded = json.loads(usage_json)
    except ValueError:
        return _ParsedTokens(0, 0, 0, 0)
    if not isinstance(loaded, dict):
        return _ParsedTokens(0, 0, 0, 0)
    data = cast(dict[str, object], loaded)
    raw_input = data.get("input_tokens") if "input_tokens" in data else data.get("prompt_tokens")
    raw_output = data.get("output_tokens") if "output_tokens" in data else data.get("completion_tokens")
    raw_cache_read = data.get("cache_read_tokens")
    raw_cache_write = data.get("cache_write_tokens")
    return _ParsedTokens(
        input_tokens=_coerce_non_neg_int(raw_input),
        output_tokens=_coerce_non_neg_int(raw_output),
        cache_read_tokens=_coerce_non_neg_int(raw_cache_read),
        cache_write_tokens=_coerce_non_neg_int(raw_cache_write),
    )


def _as_harness_id(raw: str) -> HarnessId:
    if raw in HARNESS_IDS:
        return cast(HarnessId, raw)
    return "native"


def _extract_utc_day(iso_ts: str) -> str:
    """提取 UTC ISO 8601 时间戳对应的 `YYYY-MM-DD` 日期键。"""
    if len(iso_ts) >= 10 and iso_ts[4] == "-" and iso_ts[7] == "-":
        return iso_ts[:10]
    try:
        parsed = datetime.fromisoformat(iso_ts.replace("Z", "+00:00"))
        return parsed.astimezone(UTC).date().isoformat()
    except ValueError:
        return datetime.now(UTC).date().isoformat()


def _heatmap_level(value: int, max_value: int) -> HeatmapLevel:
    if value <= 0 or max_value <= 0:
        return 0
    ratio = value / max_value
    if ratio <= 0.25:
        return 1
    if ratio <= 0.50:
        return 2
    if ratio <= 0.75:
        return 3
    return 4


def _compute_streak(days_ordered: Sequence[UsageHeatmapDay]) -> int:
    streak = 0
    for idx, item in enumerate(reversed(days_ordered)):
        if item.run_count > 0:
            streak += 1
        elif idx == 0:
            # 仅宽容今天尚未产生 Run，从昨天起遇到零活跃天立即终止连击
            continue
        else:
            break
    return streak


def _build_limit_items(
    policy: HarnessConcurrencyPolicy,
    snapshot: ConcurrencySnapshot | None,
    *,
    agy_quota: AgyQuotaSnapshot | None = None,
) -> tuple[UsageLimitItem, ...]:
    global_used = snapshot.active_global if snapshot is not None else 0
    global_pct = round(min(100.0, (global_used / policy.max_global_runs) * 100.0), 2)
    items: list[UsageLimitItem] = [
        UsageLimitItem(
            id="global_runs",
            harness=None,
            label="Global concurrent runs",
            used=global_used,
            limit=policy.max_global_runs,
            used_percent=global_pct,
            unit="concurrent_runs",
            resets_at=None,
        )
    ]
    per_harness_active: dict[str, int] = dict(snapshot.active_by_harness) if snapshot is not None else {}
    for harness_id in _CANONICAL_HARNESS_ORDER:
        limit = policy.limit_for_harness(harness_id)
        used = per_harness_active.get(harness_id, 0)
        pct = round(min(100.0, (used / limit) * 100.0), 2)
        items.append(
            UsageLimitItem(
                id=f"harness_{harness_id}",
                harness=harness_id,
                label=f"{harness_id} concurrent runs",
                used=used,
                limit=limit,
                used_percent=pct,
                unit="concurrent_runs",
                resets_at=None,
            )
        )
    if agy_quota is not None and agy_quota.buckets:
        items.extend(
            UsageLimitItem(
                id=f"agy:{bucket.id}",
                harness="agy",
                label=f"{bucket.group} · {bucket.label}",
                used=bucket.used_percent,
                limit=100,
                used_percent=float(bucket.used_percent),
                unit="quota_percent",
                resets_at=bucket.resets_at,
            )
            for bucket in agy_quota.buckets
        )
    return tuple(items)


class UsageService:
    """基于 SQLite `runs` 表的全局 FinOps 用量与缓存节省聚合服务。"""

    def __init__(
        self,
        db: Database,
        *,
        repository: UsageRepository | None = None,
        policy_provider: Callable[[], HarnessConcurrencyPolicy] | None = None,
        concurrency_provider: Callable[[], ConcurrencySnapshot] | None = None,
        agy_quota_provider: Callable[[], AgyQuotaSnapshot | None] | None = None,
        clock: Callable[[], datetime] | None = None,
    ) -> None:
        self._db = db
        self._repo = repository or UsageRepository(db)
        self._policy_provider = policy_provider
        self._concurrency_provider = concurrency_provider
        self._agy_quota_provider = agy_quota_provider or get_active_agy_quota_snapshot
        self._clock = clock or db.clock

    async def get_usage(
        self,
        *,
        window: UsageWindow = "30d",
        bot_id: str | None = None,
        harness: HarnessId | None = None,
    ) -> UsageReportResponse:
        """按时间窗口、Bot 与 Harness 过滤并聚合全局 FinOps 用量报告。"""
        now_dt = self._clock().astimezone(UTC)
        window_start_dt = now_dt - _WINDOW_DELTAS[window]
        window_start_iso = utc(window_start_dt)
        window_end_iso = utc(now_dt)

        today_utc = now_dt.date()
        heatmap_start_date = today_utc - timedelta(days=_HEATMAP_DAYS - 1)
        heatmap_start_iso = utc(datetime.combine(heatmap_start_date, datetime.min.time(), tzinfo=UTC))
        query_since_iso = min(window_start_iso, heatmap_start_iso)

        runs, bots_by_id = await self._repo.load_runs_and_bots(
            since_iso=query_since_iso,
            until_iso=window_end_iso,
            bot_id=bot_id,
            harness=harness,
        )

        total_acc = _BucketAcc()
        by_bot_acc: dict[str, _BucketAcc] = {}
        by_harness_acc: dict[HarnessId, _BucketAcc] = {}
        daily_acc: dict[str, _DayAcc] = {}
        heatmap_acc: dict[str, _BucketAcc] = {}

        for run in runs:
            tokens = _parse_usage_tokens(run.usage_json)
            day_key = _extract_utc_day(run.created_at)
            harness_id = _as_harness_id(run.harness_id)

            if run.created_at >= heatmap_start_iso:
                heatmap_acc.setdefault(day_key, _BucketAcc()).add(run, tokens)

            if run.created_at >= window_start_iso:
                total_acc.add(run, tokens)
                by_bot_acc.setdefault(run.bot_id, _BucketAcc()).add(run, tokens)
                by_harness_acc.setdefault(harness_id, _BucketAcc()).add(run, tokens)
                daily_acc.setdefault(day_key, _DayAcc()).add(run, harness_id, tokens)

        by_bot = self._build_by_bot(by_bot_acc, bots_by_id)
        by_harness = self._build_by_harness(by_harness_acc, total_acc)
        daily_series = self._build_daily_series(window, today_utc, daily_acc)
        heatmap_days, active_days, current_streak = self._build_heatmap(heatmap_start_date, today_utc, heatmap_acc)

        policy = self._policy_provider() if self._policy_provider is not None else HarnessConcurrencyPolicy()
        snapshot = self._concurrency_provider() if self._concurrency_provider is not None else None
        agy_quota = self._agy_quota_provider() if self._agy_quota_provider is not None else None
        limits = _build_limit_items(policy, snapshot, agy_quota=agy_quota)

        log.debug(
            "完成全局用量聚合",
            event_name="usage_aggregated",
            window=window,
            bot_id=bot_id,
            harness=harness,
            run_count=total_acc.run_count,
            total_tokens=total_acc.total_tokens,
            cost_usd_est=round(total_acc.cost_usd_est, _USD_ROUND_DIGITS),
        )
        return UsageReportResponse(
            window=window,
            window_start=window_start_iso,
            window_end=window_end_iso,
            bot_id=bot_id,
            harness=harness,
            cost_usd_est=round(total_acc.cost_usd_est, _USD_ROUND_DIGITS),
            cache_savings_usd_est=round(total_acc.cache_savings_usd_est, _USD_ROUND_DIGITS),
            input_tokens=total_acc.input_tokens,
            output_tokens=total_acc.output_tokens,
            cache_read_tokens=total_acc.cache_read_tokens,
            cache_write_tokens=total_acc.cache_write_tokens,
            total_tokens=total_acc.total_tokens,
            run_count=total_acc.run_count,
            session_count=len(total_acc.sessions),
            by_bot=by_bot,
            by_harness=by_harness,
            daily_series=daily_series,
            heatmap_days=heatmap_days,
            active_days=active_days,
            current_streak=current_streak,
            limits=limits,
        )

    @staticmethod
    def _build_by_bot(
        by_bot_acc: dict[str, _BucketAcc],
        bots_by_id: dict[str, BotRow],
    ) -> tuple[UsageByBotItem, ...]:
        items: list[UsageByBotItem] = []
        for bid, acc in by_bot_acc.items():
            bot = bots_by_id.get(bid)
            items.append(
                UsageByBotItem(
                    bot_id=bid,
                    bot_handle=bot.handle if bot is not None else bid,
                    bot_display_name=bot.display_name if bot is not None else bid,
                    run_count=acc.run_count,
                    session_count=len(acc.sessions),
                    cost_usd_est=round(acc.cost_usd_est, _USD_ROUND_DIGITS),
                    cache_savings_usd_est=round(acc.cache_savings_usd_est, _USD_ROUND_DIGITS),
                    input_tokens=acc.input_tokens,
                    output_tokens=acc.output_tokens,
                    cache_read_tokens=acc.cache_read_tokens,
                    cache_write_tokens=acc.cache_write_tokens,
                    total_tokens=acc.total_tokens,
                )
            )
        items.sort(key=lambda item: (-item.cost_usd_est, -item.total_tokens, item.bot_id))
        return tuple(items)

    @staticmethod
    def _build_by_harness(
        by_harness_acc: dict[HarnessId, _BucketAcc],
        total_acc: _BucketAcc,
    ) -> tuple[UsageByHarnessItem, ...]:
        items: list[UsageByHarnessItem] = []
        for hid in _CANONICAL_HARNESS_ORDER:
            acc = by_harness_acc.get(hid)
            if acc is None:
                continue
            cost_share = (
                round(acc.cost_usd_est / total_acc.cost_usd_est, _SHARE_ROUND_DIGITS)
                if total_acc.cost_usd_est > 0
                else 0.0
            )
            token_share = (
                round(acc.total_tokens / total_acc.total_tokens, _SHARE_ROUND_DIGITS)
                if total_acc.total_tokens > 0
                else 0.0
            )
            items.append(
                UsageByHarnessItem(
                    harness=hid,
                    run_count=acc.run_count,
                    session_count=len(acc.sessions),
                    cost_usd_est=round(acc.cost_usd_est, _USD_ROUND_DIGITS),
                    cache_savings_usd_est=round(acc.cache_savings_usd_est, _USD_ROUND_DIGITS),
                    cost_share=min(1.0, max(0.0, cost_share)),
                    input_tokens=acc.input_tokens,
                    output_tokens=acc.output_tokens,
                    cache_read_tokens=acc.cache_read_tokens,
                    cache_write_tokens=acc.cache_write_tokens,
                    total_tokens=acc.total_tokens,
                    token_share=min(1.0, max(0.0, token_share)),
                )
            )
        items.sort(key=lambda item: (-item.cost_usd_est, -item.total_tokens, item.harness))
        return tuple(items)

    @staticmethod
    def _build_daily_series(
        window: UsageWindow,
        today_utc: date,
        daily_acc: dict[str, _DayAcc],
    ) -> tuple[UsageDailyPoint, ...]:
        num_days = _WINDOW_SERIES_DAYS[window]
        start_day = today_utc - timedelta(days=num_days - 1)
        points: list[UsageDailyPoint] = []
        for offset in range(num_days):
            day_str = (start_day + timedelta(days=offset)).isoformat()
            acc = daily_acc.get(day_str)
            if acc is None:
                points.append(
                    UsageDailyPoint(
                        date=day_str,
                        run_count=0,
                        session_count=0,
                        cost_usd_est=0.0,
                        cache_savings_usd_est=0.0,
                        input_tokens=0,
                        output_tokens=0,
                        cache_read_tokens=0,
                        cache_write_tokens=0,
                        total_tokens=0,
                    )
                )
            else:
                points.append(
                    UsageDailyPoint(
                        date=day_str,
                        run_count=acc.bucket.run_count,
                        session_count=len(acc.bucket.sessions),
                        cost_usd_est=round(acc.bucket.cost_usd_est, _USD_ROUND_DIGITS),
                        cache_savings_usd_est=round(acc.bucket.cache_savings_usd_est, _USD_ROUND_DIGITS),
                        input_tokens=acc.bucket.input_tokens,
                        output_tokens=acc.bucket.output_tokens,
                        cache_read_tokens=acc.bucket.cache_read_tokens,
                        cache_write_tokens=acc.bucket.cache_write_tokens,
                        total_tokens=acc.bucket.total_tokens,
                        cost_by_harness={
                            hid: round(val, _USD_ROUND_DIGITS) for hid, val in sorted(acc.cost_by_harness.items())
                        },
                        tokens_by_harness=dict(sorted(acc.tokens_by_harness.items())),
                    )
                )
        return tuple(points)

    @staticmethod
    def _build_heatmap(
        start_date: date,
        end_date: date,
        heatmap_acc: dict[str, _BucketAcc],
    ) -> tuple[tuple[UsageHeatmapDay, ...], int, int]:
        max_tokens = max((acc.total_tokens for acc in heatmap_acc.values()), default=0)
        max_runs = max((acc.run_count for acc in heatmap_acc.values()), default=0)
        total_days = (end_date - start_date).days + 1
        days: list[UsageHeatmapDay] = []
        active_days = 0
        for offset in range(total_days):
            day_str = (start_date + timedelta(days=offset)).isoformat()
            acc = heatmap_acc.get(day_str)
            if acc is None or acc.run_count == 0:
                days.append(
                    UsageHeatmapDay(
                        date=day_str,
                        run_count=0,
                        session_count=0,
                        total_tokens=0,
                        cost_usd_est=0.0,
                        level=0,
                    )
                )
                continue
            active_days += 1
            metric = acc.total_tokens if max_tokens > 0 else acc.run_count
            ceiling = max_tokens if max_tokens > 0 else max_runs
            days.append(
                UsageHeatmapDay(
                    date=day_str,
                    run_count=acc.run_count,
                    session_count=len(acc.sessions),
                    total_tokens=acc.total_tokens,
                    cost_usd_est=round(acc.cost_usd_est, _USD_ROUND_DIGITS),
                    level=_heatmap_level(metric, ceiling),
                )
            )
        streak = _compute_streak(days)
        return tuple(days), active_days, streak


__all__ = ["UsageService"]
