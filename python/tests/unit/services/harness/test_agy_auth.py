# pyright: strict
"""Antigravity 客户端内 `agy acp --login` Google 登录状态机与 URL 安全白名单离线测试。"""

from __future__ import annotations

import asyncio
import sys
from pathlib import Path

import pytest

from ello.services.harness.agy_auth import (
    AgySignInManager,
    classify_sign_in_failure,
    extract_agy_login_answer,
    validate_agy_oauth_url,
)


def _write_script(path: Path, body: str) -> Path:
    path.write_text(f"#!{sys.executable}\n{body}", encoding="utf-8")
    path.chmod(0o700)
    return path


VALID_OAUTH_URL = (
    "https://accounts.google.com/o/oauth2/v2/auth"
    "?client_id=12345&response_type=code"
    "&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback"
    "&state=abc123XYZ"
)


def test_validate_agy_oauth_url_whitelist_blocks_phishing() -> None:
    assert validate_agy_oauth_url(VALID_OAUTH_URL) == VALID_OAUTH_URL

    invalid_urls = [
        "http://accounts.google.com/o/oauth2/v2/auth?response_type=code&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback&state=ok",
        "https://accounts.google.com.evil.com/o/oauth2/v2/auth?response_type=code&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback&state=ok",
        "https://accounts.google.com/o/oauth2/v2/auth?response_type=token&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback&state=ok",
        "https://accounts.google.com/o/oauth2/v2/auth?response_type=code&redirect_uri=https%3A%2F%2Fevil.example%2Fcb&state=ok",
        "https://accounts.google.com/o/oauth2/v2/auth?response_type=code&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback",
        "https://user:pass@accounts.google.com/o/oauth2/v2/auth?response_type=code&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback&state=ok",
        "https://accounts.google.com/o/oauth2/v2/auth?response_type=code&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback&state=ok#frag",
        "https://accounts.google.com/evil/path?response_type=code&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback&state=ok",
    ]
    for bad in invalid_urls:
        assert validate_agy_oauth_url(bad) is None


def test_extract_agy_login_answer_and_failure_classification() -> None:
    assert extract_agy_login_answer("4/0AeanS0_valid_code") == "4/0AeanS0_valid_code"
    cb_url = "https://antigravity.google/oauth-callback?code=4/0AeanS0&state=abc"
    assert extract_agy_login_answer(cb_url) == cb_url

    with pytest.raises(ValueError, match=r"控制字符|换行"):
        extract_agy_login_answer("abc\ndef")
    with pytest.raises(ValueError, match="回调链接域名"):
        extract_agy_login_answer("https://evil.example/oauth-callback?code=123")
    with pytest.raises(ValueError, match="code"):
        extract_agy_login_answer("https://antigravity.google/oauth-callback?state=123")

    assert "订阅" in classify_sign_in_failure("Error: SUBSCRIPTION_REQUIRED")
    assert "无效或已过期" in classify_sign_in_failure("oauth error: invalid_grant")
    assert "取消" in classify_sign_in_failure("access_denied by user")


async def test_agy_sign_in_manager_manual_code_completion_and_post_hook(tmp_path: Path) -> None:
    captured = tmp_path / "answer.txt"
    script = _write_script(
        tmp_path / "fake_agy_login.py",
        f"""
import os, sys
assert "AGY_ADC_AUTH" not in os.environ
assert os.environ.get("AGY_CLI_DISABLE_AUTO_UPDATE") == "true"
print("Please visit: {VALID_OAUTH_URL}", flush=True)
answer = sys.stdin.readline().strip()
with open({str(captured)!r}, "w", encoding="utf-8") as fp:
    fp.write(answer)
sys.exit(0 if answer == "4/0GOOD_CODE" else 1)
""",
    )
    signed_in_event = asyncio.Event()

    async def _on_signed_in() -> None:
        signed_in_event.set()

    manager = AgySignInManager(binary=str(script), deadline_seconds=5.0, on_signed_in=_on_signed_in)
    try:
        started = await manager.start(intent="sign_in")
        assert started.phase == "starting"

        for _ in range(50):
            if manager.current_flow and manager.current_flow.phase == "waiting":
                break
            await asyncio.sleep(0.02)
        assert manager.current_flow is not None
        assert manager.current_flow.phase == "waiting"
        assert manager.current_flow.url == VALID_OAUTH_URL

        verifying = await manager.complete(started.flow_id, "4/0GOOD_CODE")
        assert verifying.phase == "verifying"

        await asyncio.wait_for(signed_in_event.wait(), timeout=3.0)
        assert manager.current_flow.phase == "signedIn"
        assert captured.read_text(encoding="utf-8") == "4/0GOOD_CODE"
    finally:
        await manager.aclose()


async def test_agy_sign_in_manager_timeout_and_cancel(tmp_path: Path) -> None:
    script = _write_script(
        tmp_path / "fake_agy_login_hang.py",
        f"""
import sys, time
print("Visit {VALID_OAUTH_URL}", flush=True)
time.sleep(30)
""",
    )
    # 1. 超时自动置为 expired
    mgr_timeout = AgySignInManager(binary=str(script), deadline_seconds=0.15)
    try:
        await mgr_timeout.start()
        await asyncio.sleep(0.35)
        assert mgr_timeout.current_flow is not None
        assert mgr_timeout.current_flow.phase == "expired"
    finally:
        await mgr_timeout.aclose()

    # 2. 手动 cancel 置为 cancelled
    mgr_cancel = AgySignInManager(binary=str(script), deadline_seconds=5.0)
    try:
        flow = await mgr_cancel.start()
        cancelled = await mgr_cancel.cancel(flow.flow_id)
        assert cancelled is not None
        assert cancelled.phase == "cancelled"
    finally:
        await mgr_cancel.aclose()
