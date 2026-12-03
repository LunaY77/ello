# pyright: strict
"""工作流调度表达式解析：5 段标准 Cron（最小 1 分钟）、显式 IANA 时区、间隔与事件模式。"""

from __future__ import annotations

import fnmatch
import re
from datetime import UTC, datetime, timedelta
from zoneinfo import ZoneInfo, ZoneInfoNotFoundError

from cronsim import CronSim, CronSimError

from ello.models import WorkflowTriggerKind

from .errors import WorkflowScheduleError

MAX_INTERVAL_SECONDS = 365 * 86_400
_INTERVAL_RE = re.compile(r"^(\d+)([smhd])?$", re.IGNORECASE)
_INTERVAL_MULTIPLIERS: dict[str, int] = {
    "s": 1,
    "m": 60,
    "h": 3600,
    "d": 86_400,
}
_EVENT_NAME_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._:*?-]{0,127}$")
# 纯日历壁钟间隔分析基准（先构造带 UTC 时区再剥离 tzinfo 以满足纯日历算术且不触发 DTZ001）
_CRON_ANALYSIS_EPOCH = datetime(2026, 1, 1, 0, 0, tzinfo=UTC).replace(tzinfo=None)


def validate_timezone(timezone: str) -> ZoneInfo:
    """校验并返回显式 IANA 时区对象；非法时抛出 `WorkflowScheduleError`。"""
    normalized = timezone.strip()
    if not normalized:
        raise WorkflowScheduleError("Timezone must not be empty.", details={"timezone": timezone})
    try:
        return ZoneInfo(normalized)
    except (ZoneInfoNotFoundError, ValueError, KeyError) as exc:
        raise WorkflowScheduleError(
            f"Invalid IANA timezone '{timezone}'.",
            details={"timezone": timezone},
        ) from exc


def validate_cron_expr(expr: str) -> str:
    """校验标准 5 段 Cron 表达式（支持最小 1 分钟粒度）并返回规范化字符串。"""
    normalized = " ".join(expr.strip().split())
    parts = normalized.split(" ") if normalized else []
    if len(parts) != 5:
        raise WorkflowScheduleError(
            "Cron expression must have exactly 5 fields (minute hour day-of-month month day-of-week).",
            details={"schedule_expr": expr},
        )
    try:
        iterator = CronSim(normalized, _CRON_ANALYSIS_EPOCH)
        next(iterator)
    except (CronSimError, StopIteration, OverflowError, ValueError) as exc:
        raise WorkflowScheduleError(
            f"Invalid 5-field cron expression '{expr}': {exc}",
            details={"schedule_expr": expr},
        ) from exc
    return normalized


def next_cron_fire(expr: str, timezone: str, after: datetime) -> datetime:
    """在指定 IANA 时区日历上求取 `after` 之后的下一次 UTC 触发时刻（跳过不存在夏令时分钟，重复分钟仅触发一次）。"""
    normalized = validate_cron_expr(expr)
    zone = validate_timezone(timezone)
    after_utc = after.astimezone(UTC) if after.tzinfo is not None else after.replace(tzinfo=UTC)
    local_anchor = after_utc.astimezone(zone).replace(tzinfo=None, second=0, microsecond=0)
    try:
        times = CronSim(normalized, local_anchor)
        for wall in times:
            instant = wall.replace(tzinfo=zone, fold=0).astimezone(UTC)
            if instant > after_utc and instant.astimezone(zone).replace(tzinfo=None) == wall:
                return instant
    except (CronSimError, StopIteration, OverflowError, ValueError) as exc:
        raise WorkflowScheduleError(
            f"Cron expression '{expr}' has no valid next fire time.",
            details={"schedule_expr": expr, "timezone": timezone},
        ) from exc
    raise WorkflowScheduleError(
        f"Cron expression '{expr}' has no valid next fire time.",
        details={"schedule_expr": expr, "timezone": timezone},
    )


def min_cron_interval_seconds(
    expr: str,
    *,
    early_stop_below: int | None = None,
    max_samples: int = 2000,
) -> int | None:
    """计算 5 段 Cron 表达式连续触发时刻之间的最小间隔秒数（用于识别 `<15 min` 高频调度）。"""
    normalized = validate_cron_expr(expr)
    iterator = CronSim(normalized, _CRON_ANALYSIS_EPOCH)
    try:
        prev = next(iterator)
    except (CronSimError, StopIteration, OverflowError):
        return None

    min_gap: int | None = None
    horizon = _CRON_ANALYSIS_EPOCH + timedelta(days=366)
    samples = 1
    while samples < max_samples:
        try:
            curr = next(iterator)
        except (CronSimError, StopIteration, OverflowError):
            break
        gap = int((curr - prev).total_seconds())
        if gap > 0 and (min_gap is None or gap < min_gap):
            min_gap = gap
            if early_stop_below is not None and min_gap < early_stop_below:
                return min_gap
        prev = curr
        samples += 1
        if curr >= horizon and min_gap is not None:
            break
    return min_gap


def parse_interval_seconds(expr: str) -> int:
    """解析固定周期触发间隔（支持正整数秒或 `s`/`m`/`h`/`d` 后缀，范围 1s..365d）。"""
    cleaned = expr.strip()
    match = _INTERVAL_RE.match(cleaned)
    if match is None:
        raise WorkflowScheduleError(
            f"Invalid interval expression '{expr}'; expected positive seconds (e.g. '60', '900') or suffix s/m/h/d.",
            details={"schedule_expr": expr},
        )
    amount = int(match.group(1))
    unit = (match.group(2) or "s").lower()
    seconds = amount * _INTERVAL_MULTIPLIERS[unit]
    if seconds < 1 or seconds > MAX_INTERVAL_SECONDS:
        raise WorkflowScheduleError(
            f"Interval must be between 1 and {MAX_INTERVAL_SECONDS} seconds, got {seconds}.",
            details={"schedule_expr": expr, "interval_seconds": seconds},
        )
    return seconds


def validate_event_pattern(expr: str) -> str:
    """校验事件触发名称或通配模式（如 `pr.ci_failed`、`git.push`、`webhook`、`git.*`）。"""
    cleaned = expr.strip()
    if not cleaned or _EVENT_NAME_RE.match(cleaned) is None:
        raise WorkflowScheduleError(
            f"Invalid event trigger pattern '{expr}'.",
            details={"schedule_expr": expr},
        )
    return cleaned


def matches_event_pattern(pattern: str, event_name: str) -> bool:
    """判断传入事件名是否命中工作流配置的事件模式（支持精确匹配与通配符）。"""
    return fnmatch.fnmatchcase(event_name, pattern)


def validate_schedule_for_trigger(
    trigger_kind: WorkflowTriggerKind,
    schedule_expr: str | None,
    timezone: str,
) -> tuple[str | None, str]:
    """按 `trigger_kind` 校验并规范化 `(schedule_expr, timezone)`。"""
    zone = validate_timezone(timezone)
    normalized_tz = zone.key

    if trigger_kind == "cron":
        if schedule_expr is None or not schedule_expr.strip():
            raise WorkflowScheduleError("Cron workflow requires a 5-field 'schedule_expr'.")
        return validate_cron_expr(schedule_expr), normalized_tz

    if trigger_kind == "interval":
        if schedule_expr is None or not schedule_expr.strip():
            raise WorkflowScheduleError("Interval workflow requires 'schedule_expr' (seconds).")
        seconds = parse_interval_seconds(schedule_expr)
        return str(seconds), normalized_tz

    if trigger_kind == "event":
        if schedule_expr is None or not schedule_expr.strip():
            raise WorkflowScheduleError("Event workflow requires an event name or pattern in 'schedule_expr'.")
        return validate_event_pattern(schedule_expr), normalized_tz

    if schedule_expr is not None and schedule_expr.strip():
        raise WorkflowScheduleError("Manual workflow must not specify 'schedule_expr'.")
    return None, normalized_tz


def compute_next_fire_at(
    *,
    trigger_kind: WorkflowTriggerKind,
    schedule_expr: str | None,
    timezone: str,
    after: datetime,
    enabled: bool = True,
) -> datetime | None:
    """计算启用状态工作流的下一次 UTC 触发时间；`event`/`manual` 或停用状态返回 `None`。"""
    if not enabled:
        return None
    after_utc = after.astimezone(UTC) if after.tzinfo is not None else after.replace(tzinfo=UTC)
    if trigger_kind == "cron":
        if not schedule_expr:
            raise WorkflowScheduleError("Cron workflow requires 'schedule_expr'.")
        return next_cron_fire(schedule_expr, timezone, after_utc)
    if trigger_kind == "interval":
        if not schedule_expr:
            raise WorkflowScheduleError("Interval workflow requires 'schedule_expr'.")
        seconds = parse_interval_seconds(schedule_expr)
        return after_utc + timedelta(seconds=seconds)
    return None


__all__ = [
    "MAX_INTERVAL_SECONDS",
    "compute_next_fire_at",
    "matches_event_pattern",
    "min_cron_interval_seconds",
    "next_cron_fire",
    "parse_interval_seconds",
    "validate_cron_expr",
    "validate_event_pattern",
    "validate_schedule_for_trigger",
    "validate_timezone",
]
