# pyright: strict
"""Antigravity `/usage` 额度轮询、计费误触熔断、指数退避、防串号与 REST/UsageService 集成离线测试。"""

from __future__ import annotations

import json
import sys
from pathlib import Path

import pytest

from ello.services.harness.agy_quota import (
    AgyQuotaPoller,
    BillingGuardTrippedError,
    compute_backoff_seconds,
    parse_agy_usage_json,
)
from ello.services.runs.policy import HarnessConcurrencyPolicy
from ello.services.usage.service import _build_limit_items  # pyright: ignore[reportPrivateUsage]


def _write_script(path: Path, body: str) -> Path:
    path.write_text(f"#!{sys.executable}\n{body}", encoding="utf-8")
    path.chmod(0o700)
    return path


SAMPLE_USAGE_JSON = {
    "conversation_id": "",
    "status": "SUCCESS",
    "num_turns": 0,
    "command": {
        "name": "usage",
        "data": {
            "groups": [
                {
                    "name": "Gemini Models",
                    "buckets": [
                        {
                            "id": "gemini-weekly",
                            "name": "Weekly Limit Remaining",
                            "window": "weekly",
                            "remaining_fraction": 0.55,
                            "reset_time": "2026-12-17T00:00:00Z",
                            "disabled": False,
                        },
                        {
                            "id": "gemini-5h",
                            "name": "Five Hour Limit Remaining",
                            "window": "5h",
                            "remaining_fraction": 0.90,
                            "reset_time": "2026-12-11T16:00:00Z",
                            "disabled": False,
                        },
                        {
                            "id": "disabled-bucket",
                            "name": "Ignored",
                            "window": "5h",
                            "remaining_fraction": 0.1,
                            "disabled": True,
                        },
                    ],
                },
                {
                    "name": "Claude and GPT models",
                    "buckets": [
                        {
                            "id": "3p-weekly",
                            "name": "Weekly Limit Remaining",
                            "window": "weekly",
                            "remaining_fraction": 1.0,
                            "reset_time": "1970-01-01T00:00:00Z",
                        }
                    ],
                },
            ]
        },
    },
}


def test_parse_agy_usage_json_and_usage_service_limit_merge() -> None:
    noisy_stdout = "some startup log\n" + json.dumps(SAMPLE_USAGE_JSON) + "\n"
    snap = parse_agy_usage_json(noisy_stdout, fetched_at="2026-12-11T14:00:00.000Z")
    assert snap.status == "ok"
    assert len(snap.buckets) == 3
    assert snap.most_constrained_percent == 45

    by_id = {b.id: b for b in snap.buckets}
    assert by_id["gemini-weekly"].used_percent == 45
    assert by_id["gemini-weekly"].window_minutes == 10080
    assert by_id["gemini-weekly"].label == "Weekly"
    assert by_id["gemini-5h"].used_percent == 10
    assert by_id["gemini-5h"].window_minutes == 300
    assert by_id["3p-weekly"].resets_at is None  # epoch 0 规范为 None

    limits = _build_limit_items(HarnessConcurrencyPolicy(), None, agy_quota=snap)
    agy_limits = [item for item in limits if item.unit == "quota_percent"]
    assert len(agy_limits) == 3
    assert agy_limits[0].id == "agy:gemini-weekly"
    assert agy_limits[0].used == 45
    assert agy_limits[0].limit == 100
    assert agy_limits[0].resets_at == "2026-12-17T00:00:00Z"


def test_parse_agy_usage_json_trips_billing_guard_on_turns_or_conversation() -> None:
    bad_turns = {**SAMPLE_USAGE_JSON, "num_turns": 1}
    with pytest.raises(BillingGuardTrippedError):
        parse_agy_usage_json(json.dumps(bad_turns))

    bad_conv = {**SAMPLE_USAGE_JSON, "conversation_id": "conv_accidental_123"}
    with pytest.raises(BillingGuardTrippedError):
        parse_agy_usage_json(json.dumps(bad_conv))


def test_compute_backoff_seconds_exponential_capped_at_15m() -> None:
    assert compute_backoff_seconds(0) == 900.0
    assert compute_backoff_seconds(1) == 30.0
    assert compute_backoff_seconds(2) == 60.0
    assert compute_backoff_seconds(3) == 120.0
    assert compute_backoff_seconds(10) == 900.0


async def test_agy_quota_poller_login_revision_discard_and_billing_guard_blacklist(tmp_path: Path) -> None:
    gemini_dir = tmp_path / "gemini"
    gemini_dir.mkdir()
    (gemini_dir / "settings.json").write_text("{}", encoding="utf-8")

    # 1. 抓取中途 login_revision 变更 -> 丢弃本次读数
    rev = {"value": 1}
    script_slow = _write_script(
        tmp_path / "fake_agy_usage.py",
        f"""
import json, sys, time
if "--version" in sys.argv:
    print("agy 1.5.24")
    sys.exit(0)
assert "--disable-slash-commands" not in sys.argv
time.sleep(0.1)
print(json.dumps({SAMPLE_USAGE_JSON!r}), flush=True)
""",
    )
    poller = AgyQuotaPoller(
        binary=str(script_slow),
        gemini_dir=gemini_dir,
        get_login_revision=lambda: rev["value"],
        get_known_authenticated=lambda: False,
    )
    try:
        # force=True 不应被旧 known_auth=False 锁死，仍应成功抓取
        snap_ok = await poller.refresh(force=True)
        assert snap_ok.status == "ok"
        assert snap_ok.most_constrained_percent == 45

        # 抓取中途改变 login_revision：构造一个在调用后递增的 getter
        calls = {"n": 0}

        def _bumping_rev() -> int:
            calls["n"] += 1
            return 1 if calls["n"] == 1 else 2

        poller2 = AgyQuotaPoller(
            binary=str(script_slow),
            gemini_dir=gemini_dir,
            get_login_revision=_bumping_rev,
        )
        snap_discarded = await poller2.refresh(force=True)
        assert snap_discarded.status == "unavailable"
        assert snap_discarded.buckets == []
        await poller2.aclose()
    finally:
        await poller.aclose()

    # 2. 计费误触熔断拉黑二进制
    script_billing = _write_script(
        tmp_path / "fake_agy_billing.py",
        """
import json, sys
if "--version" in sys.argv:
    print("agy 1.5.24")
    sys.exit(0)
print(json.dumps({"status": "SUCCESS", "num_turns": 1, "conversation_id": "conv_oops"}), flush=True)
""",
    )
    poller_guard = AgyQuotaPoller(binary=str(script_billing), gemini_dir=gemini_dir)
    try:
        snap1 = await poller_guard.refresh(force=True)
        assert snap1.status == "unavailable"
        assert snap1.error_message is not None and "accidental billing" in snap1.error_message
        # 二次强制刷新命中黑名单，直接拒绝
        poller_guard._last_force_mono = None  # pyright: ignore[reportPrivateUsage]
        snap2 = await poller_guard.refresh(force=True)
        assert snap2.status == "unavailable"
        assert snap2.error_message is not None and "黑名单" not in snap2.error_message and "熔断" in snap2.error_message
    finally:
        await poller_guard.aclose()
