# pyright: strict
"""调度解析（5 段 Cron + IANA 时区 + DST + 间隔/事件）与 CLI 防封号合规硬门禁测试。"""

from __future__ import annotations

from datetime import UTC, datetime

import pytest

from ello.services.workflows import (
    CLI_MIN_CADENCE_SECONDS,
    WorkflowComplianceError,
    WorkflowScheduleError,
    compute_next_fire_at,
    enforce_workflow_cli_compliance,
    is_personal_subscription_cli,
    matches_event_pattern,
    min_cron_interval_seconds,
    next_cron_fire,
    parse_interval_seconds,
    validate_schedule_for_trigger,
)


def test_cron_min_one_minute_resolution_and_iana_timezones() -> None:
    """支持标准 5 段 Cron 最小 1 分钟粒度与显式 IANA 时区换算。"""
    anchor = datetime(2026, 12, 1, 0, 59, 30, tzinfo=UTC)
    # Asia/Shanghai (UTC+8): 00:59:30Z -> 08:59:30+08:00; 下一分钟 09:00:00+08:00 == 01:00:00Z
    nxt = next_cron_fire("* * * * *", "Asia/Shanghai", anchor)
    assert nxt == datetime(2026, 12, 1, 1, 0, 0, tzinfo=UTC)

    # 仅在上海时间 09:00 触发 -> 对应 UTC 01:00
    morning = next_cron_fire("0 9 * * *", "Asia/Shanghai", datetime(2026, 12, 1, 0, 0, 0, tzinfo=UTC))
    assert morning == datetime(2026, 12, 1, 1, 0, 0, tzinfo=UTC)

    # America/New_York (EST UTC-5): 09:00 对应 UTC 14:00
    ny_morning = next_cron_fire("0 9 * * *", "America/New_York", datetime(2026, 12, 1, 13, 0, 0, tzinfo=UTC))
    assert ny_morning == datetime(2026, 12, 1, 14, 0, 0, tzinfo=UTC)


def test_cron_skips_nonexistent_dst_spring_forward_and_fires_once_on_fallback() -> None:
    """夏令时春跳跳过不存在的本地壁钟分钟；秋退重复分钟仅在首次（fold=0）触发。"""
    # 2026-03-08 America/New_York 在 02:00 跳过到 03:00，02:30 不存在，应跳至 2026-03-09 02:30 EDT (UTC-4 -> 06:30Z)
    before_spring = datetime(2026, 3, 8, 6, 0, 0, tzinfo=UTC)  # 01:00 EST
    spring_fire = next_cron_fire("30 2 * * *", "America/New_York", before_spring)
    assert spring_fire == datetime(2026, 3, 9, 6, 30, 0, tzinfo=UTC)

    # 2026-11-01 America/New_York 在 02:00 回拨到 01:00；01:30 发生两次（05:30Z EDT 与 06:30Z EST）
    before_fall = datetime(2026, 11, 1, 5, 0, 0, tzinfo=UTC)  # 01:00 EDT (fold=0)
    first_fire = next_cron_fire("30 1 * * *", "America/New_York", before_fall)
    assert first_fire == datetime(2026, 11, 1, 5, 30, 0, tzinfo=UTC)

    # 在首次 01:30 EDT 之后求下一次，不得在 06:30Z EST 重复触发，应跳至次日 2026-11-02 01:30 EST (06:30Z)
    second_fire = next_cron_fire("30 1 * * *", "America/New_York", first_fire)
    assert second_fire == datetime(2026, 11, 2, 6, 30, 0, tzinfo=UTC)


def test_schedule_validation_rejects_invalid_cron_timezone_and_interval() -> None:
    """非法 5 段 Cron、无效 IANA 时区、非正间隔与手动触发携带调度表达式一律拒绝。"""
    with pytest.raises(WorkflowScheduleError):
        validate_schedule_for_trigger("cron", "* * * *", "UTC")
    with pytest.raises(WorkflowScheduleError):
        validate_schedule_for_trigger("cron", "99 * * * *", "UTC")
    with pytest.raises(WorkflowScheduleError):
        validate_schedule_for_trigger("cron", "0 9 * * *", "Mars/Olympus_Mons")
    with pytest.raises(WorkflowScheduleError):
        parse_interval_seconds("0")
    with pytest.raises(WorkflowScheduleError):
        parse_interval_seconds("-30")
    with pytest.raises(WorkflowScheduleError):
        parse_interval_seconds("every-5-min")
    with pytest.raises(WorkflowScheduleError):
        validate_schedule_for_trigger("manual", "*/5 * * * *", "UTC")

    assert parse_interval_seconds("60") == 60
    assert parse_interval_seconds("15m") == 900
    assert parse_interval_seconds("4h") == 14_400
    assert matches_event_pattern("pr.ci_failed", "pr.ci_failed")
    assert matches_event_pattern("git.*", "git.push")
    assert not matches_event_pattern("git.*", "pr.ci_failed")

    due = compute_next_fire_at(
        trigger_kind="interval",
        schedule_expr="900",
        timezone="UTC",
        after=datetime(2026, 12, 1, 12, 0, 0, tzinfo=UTC),
        enabled=True,
    )
    assert due == datetime(2026, 12, 1, 12, 15, 0, tzinfo=UTC)
    assert (
        compute_next_fire_at(
            trigger_kind="event",
            schedule_expr="pr.ci_failed",
            timezone="UTC",
            after=datetime(2026, 12, 1, 12, 0, 0, tzinfo=UTC),
            enabled=True,
        )
        is None
    )


def test_min_cron_interval_detects_sub_15m_and_hour_wrap_gaps() -> None:
    """精确识别 `* * * * *`、`*/5`、`*/10`、跨整点折返 `*/16`（48->0 仅 12 分钟）与 `*/15` 合规边界。"""
    assert min_cron_interval_seconds("* * * * *") == 60
    assert min_cron_interval_seconds("*/5 * * * *") == 300
    assert min_cron_interval_seconds("*/10 * * * *") == 600
    assert min_cron_interval_seconds("0,10 9 * * 1") == 600
    assert min_cron_interval_seconds("*/16 * * * *") == 720  # 48 -> 00 跨整点仅 12 分钟
    assert min_cron_interval_seconds("*/15 * * * *") == 900
    assert min_cron_interval_seconds("0 * * * *") == 3600


@pytest.mark.parametrize("harness_id", ["agy", "claude", "codex"])
@pytest.mark.parametrize(
    ("trigger_kind", "schedule_expr"),
    [
        ("interval", "60"),
        ("interval", "300"),
        ("interval", "899"),
        ("cron", "* * * * *"),
        ("cron", "*/5 * * * *"),
        ("cron", "*/10 * * * *"),
        ("cron", "*/16 * * * *"),
        ("cron", "0,14 * * * *"),
    ],
)
def test_cli_compliance_hard_rejects_sub_15m_schedules(
    harness_id: str,
    trigger_kind: str,
    schedule_expr: str,
) -> None:
    """个人订阅制 CLI（agy/claude/codex）硬拒绝所有 `< 15 分钟` 的 interval 与 cron 调度。"""
    with pytest.raises(WorkflowComplianceError) as exc_info:
        enforce_workflow_cli_compliance(
            harness_id=harness_id,
            auth_mode="personal_subscription",
            trigger_kind=trigger_kind,  # type: ignore[arg-type]
            schedule_expr=schedule_expr,
            overlap_policy="skip",
        )
    err = exc_info.value
    assert err.http_status == 422
    assert err.error_code == "WORKFLOW_CLI_COMPLIANCE_VIOLATION"
    assert err.violation == "cadence_too_frequent"
    assert err.min_interval_seconds == CLI_MIN_CADENCE_SECONDS
    assert err.details["recommended_harness"] == "native"
    assert "native" in err.message.lower()


@pytest.mark.parametrize("harness_id", ["agy", "claude", "codex"])
def test_cli_compliance_hard_rejects_parallel_overlap_and_allows_safe_cadence(harness_id: str) -> None:
    """个人订阅制 CLI 硬拒绝 `overlap_policy='parallel'`；允许 `>= 15 min` 且 `skip`/`queue`。"""
    with pytest.raises(WorkflowComplianceError) as exc_info:
        enforce_workflow_cli_compliance(
            harness_id=harness_id,
            auth_mode="unknown",  # fail-closed: 未知认证模式按个人订阅管控
            trigger_kind="cron",
            schedule_expr="0 * * * *",
            overlap_policy="parallel",
        )
    assert exc_info.value.violation == "parallel_overlap_forbidden"
    assert exc_info.value.details["recommended_harness"] == "native"

    # 合规配置（>=15min + skip/queue）放行
    enforce_workflow_cli_compliance(
        harness_id=harness_id,
        auth_mode="personal_subscription",
        trigger_kind="cron",
        schedule_expr="*/15 * * * *",
        overlap_policy="skip",
    )
    enforce_workflow_cli_compliance(
        harness_id=harness_id,
        auth_mode="personal_subscription",
        trigger_kind="interval",
        schedule_expr="900",
        overlap_policy="queue",
    )


def test_native_and_explicit_api_key_harness_allow_high_freq_and_parallel() -> None:
    """官方 API Key `native` Harness 与显式 `api_key`/`enterprise_adc` 模式放行分钟级与 `parallel`。"""
    assert not is_personal_subscription_cli("native", "api_key")
    assert not is_personal_subscription_cli("agy", "api_key")
    assert not is_personal_subscription_cli("agy", "enterprise_adc")
    assert is_personal_subscription_cli("agy", "unknown")
    assert is_personal_subscription_cli("claude", "personal_subscription")

    enforce_workflow_cli_compliance(
        harness_id="native",
        auth_mode="api_key",
        trigger_kind="cron",
        schedule_expr="* * * * *",
        overlap_policy="parallel",
    )
    enforce_workflow_cli_compliance(
        harness_id="native",
        auth_mode="api_key",
        trigger_kind="interval",
        schedule_expr="30",
        overlap_policy="parallel",
    )
