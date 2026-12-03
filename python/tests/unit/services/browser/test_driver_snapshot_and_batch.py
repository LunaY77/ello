# pyright: strict
"""AgentBrowserDriver（--cdp / --profile / batch / --delta）、HeadlessBrowserPool 与进程组清理单元测试。"""

from __future__ import annotations

import asyncio
import json
import sys
from collections.abc import Mapping, Sequence
from pathlib import Path

import pytest

from ello.services.browser import (
    FIXED_PASSWORD_MASK,
    AgentBrowserDriver,
    AsyncSubprocessCommandRunner,
    BrowserActionRequest,
    BrowserDriverError,
    HeadlessBrowserPool,
    InvalidProfileIdError,
    SnapshotDeltaTracker,
    SubprocessResult,
    compact_snapshot_text,
    normalize_password_masks,
)
from ello.services.realtime import InMemorySecretRegistry, SecretRedactor
from ello_agent.secrets import ResolvedSecret, SecretRef

from ._fakes import FakeCommandRunner


async def test_driver_cdp_vs_headless_profile_argv_and_redaction(tmp_path: Path) -> None:
    """验证 --cdp 桌面模式与 --headless --profile 无头池参数构造，以及全量输出脱敏与密码定长遮罩。"""
    registry = InMemorySecretRegistry(["top-secret-password-999"])
    redactor = SecretRedactor(registry=registry)
    runner = FakeCommandRunner()
    driver = AgentBrowserDriver(runner=runner, redactor=redactor)

    # 1. 桌面模式走 --cdp <ws_url> --pin-tab
    runner.enqueue_json(
        {
            "ok": True,
            "url": "https://app.example.com/callback?token=eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.sig123456",
            "title": "Dashboard",
            "output": (
                'Authorization: Bearer super_secret_bearer_token_12345\ntextbox "Password" [ref=e5]: •••••••••••••••'
            ),
            "console_errors": ["Failed with api_key=sk-proj-1234567890abcdefghijklmnop"],
        }
    )
    out = await driver.execute_action(
        BrowserActionRequest(action="goto", url="https://app.example.com/"),
        cdp_ws_url="ws://127.0.0.1:9222/devtools/browser/1",
        headless=False,
    )
    assert out.ok is True
    assert "--cdp" in runner.calls[0].argv
    assert "ws://127.0.0.1:9222/devtools/browser/1" in runner.calls[0].argv
    assert "--pin-tab" in runner.calls[0].argv
    assert "--headless" not in runner.calls[0].argv
    # URL query token、Bearer、API Key 与可变长密码圆点均已脱敏/定长遮罩
    assert "eyJhbGciOiJIUzI1NiJ9" not in out.url
    assert "[REDACTED]" in out.url
    assert "super_secret_bearer_token_12345" not in out.output
    assert FIXED_PASSWORD_MASK in out.output
    assert "•••••••••••••••" not in out.output
    assert "sk-proj-1234567890abcdefghijklmnop" not in out.console_errors[0]

    # 2. 无头池模式走 --headless --profile $ELLO_HOME/browser/profiles/<id>
    pool = HeadlessBrowserPool(ello_home=tmp_path, driver=driver)
    runner.enqueue_json({"ok": True, "url": "http://localhost:5173", "title": "Local"})
    out2 = await pool.execute_action(
        "bprof_01JTEST",
        BrowserActionRequest(action="click", ref="@e3"),
    )
    assert out2.ok is True
    expected_dir = tmp_path / "browser" / "profiles" / "bprof_01JTEST"
    assert expected_dir.is_dir()
    assert "--headless" in runner.calls[1].argv
    assert "--profile" in runner.calls[1].argv
    assert str(expected_dir) in runner.calls[1].argv
    assert "--cdp" not in runner.calls[1].argv

    # 3. 路径穿越 Profile ID 被拒
    with pytest.raises(InvalidProfileIdError):
        await pool.execute_action("../escape", BrowserActionRequest(action="click", ref="@e1"))


async def test_driver_fill_with_secret_ref_uses_stdin_not_argv_and_scrubs_echo() -> None:
    """验证 SecretRef 仅在最终 fill 通过 stdin 传递（绝不出现在 argv），且若回显也被彻底擦除。"""
    runner = FakeCommandRunner()
    driver = AgentBrowserDriver(runner=runner)
    resolved = ResolvedSecret(SecretRef.parse("keyring:github_pass"), "UltraSecret!Pass#2026")

    runner.enqueue_json(
        {
            "ok": True,
            "output": "Filled textbox with UltraSecret!Pass#2026 successfully",
            "snapshot": '- textbox "Password" [ref=e9]: UltraSecret!Pass#2026',
        }
    )
    out = await driver.execute_action(
        BrowserActionRequest(action="fill", ref="@e9", secret_ref=resolved.ref),
        cdp_ws_url="ws://127.0.0.1:9222/cdp",
        resolved_secret=resolved,
    )
    recorded = runner.calls[0]
    assert "--value-stdin" in recorded.argv
    assert all("UltraSecret!Pass#2026" not in arg for arg in recorded.argv)
    assert recorded.stdin_data == b"UltraSecret!Pass#2026"
    assert "UltraSecret!Pass#2026" not in out.output
    assert out.snapshot is not None
    assert "UltraSecret!Pass#2026" not in out.snapshot


async def test_driver_batch_bail_and_continue_on_error() -> None:
    """验证 `agent-browser batch --bail` 与 continue-on-error 的 stdin JSON 编码与逐步骤解析。"""
    runner = FakeCommandRunner()
    driver = AgentBrowserDriver(runner=runner)

    steps = (
        BrowserActionRequest(action="fill", ref="@e1", value="alice@example.com"),
        BrowserActionRequest(action="click", ref="@e2"),
        BrowserActionRequest(action="snapshot", delta=True),
    )

    runner.enqueue_json(
        {
            "results": [
                {"index": 0, "ok": True, "output": "filled"},
                {"index": 1, "ok": False, "error_code": "ELEMENT_NOT_FOUND", "error": "ref @e2 detached"},
            ]
        }
    )
    res_bail = await driver.execute_batch(steps, bail=True, cdp_ws_url="ws://127.0.0.1:9222/cdp")
    assert "--bail" in runner.calls[0].argv
    assert "batch" in runner.calls[0].argv
    assert runner.calls[0].stdin_data is not None
    wire = json.loads(runner.calls[0].stdin_data.decode("utf-8"))
    assert wire == [["fill", "@e1", "alice@example.com"], ["click", "@e2"], ["snapshot", "-i", "-c", "--delta"]]
    assert len(res_bail) == 2
    assert res_bail[0].ok is True
    assert res_bail[1].ok is False
    assert res_bail[1].error_code == "ELEMENT_NOT_FOUND"

    # bail=False 不传 --bail
    runner.enqueue_json(
        {
            "results": [
                {"index": 0, "ok": True, "output": "filled"},
                {"index": 1, "ok": False, "error": "click failed"},
                {"index": 2, "ok": True, "snapshot": '- button "Retry" [ref=e8]'},
            ]
        }
    )
    res_continue = await driver.execute_batch(steps, bail=False, cdp_ws_url="ws://127.0.0.1:9222/cdp")
    assert "--bail" not in runner.calls[1].argv
    assert len(res_continue) == 3
    assert res_continue[2].ok is True


def test_snapshot_delta_compression_and_password_masking() -> None:
    """验证 `--delta` 增量切片省 Token、保留 `[ref=eN]`、净化空容器与定长密码遮罩。"""
    tracker = SnapshotDeltaTracker()
    base_rows = "\n".join(f'- row "PR #{i}" [ref=e{i}] loc=unstable' for i in range(1, 36))
    full_v1 = f'- generic\n- container ""\n- textbox "API Secret" [ref=e99]: SuperSecretPassword123!\n{base_rows}\n'

    # 1. 首次快照返回全量紧凑视图：空容器与 loc=unstable 已清除，密码已遮罩为定长 8 点
    diff1 = tracker.compute_delta("btab_snap1", full_v1, delta=True)
    assert diff1.is_delta is False
    assert "loc=unstable" not in diff1.text
    assert "- generic" not in diff1.text
    assert "SuperSecretPassword123!" not in diff1.text
    assert FIXED_PASSWORD_MASK in diff1.text
    assert "[ref=e1]" in diff1.preserved_refs

    # 2. 单行新增变更 -> 返回极小增量切片，显著节省字符数
    full_next = full_v1 + '- row "PR #36 Live" [ref=e36]\n'
    diff2 = tracker.compute_delta("btab_snap1", full_next, delta=True)
    assert diff2.is_delta is True
    assert '+ - row "PR #36 Live" [ref=e36]' in diff2.text
    assert diff2.output_char_count < diff2.full_char_count * 0.2
    assert diff2.savings_ratio > 0.8
    assert "[ref=e36]" in diff2.preserved_refs

    # 3. 再次无变更 -> 返回极短占位
    diff3 = tracker.compute_delta("btab_snap1", full_next, delta=True)
    assert diff3.is_delta is True
    assert diff3.changed_lines == 0
    assert diff3.text == "[delta: no changes]"

    # 4. 长行截断必须保留 [ref=eN]
    long_line = f'- button "{"A" * 300}" [ref=e77]'
    compacted, refs = compact_snapshot_text(long_line, max_line_chars=80)
    assert len(compacted) <= 85
    assert "[ref=e77]" in compacted
    assert "[ref=e77]" in refs

    # 5. 不同长度圆点密码统一归一为定长 8 字符
    assert normalize_password_masks("short •••• vs long •••••••••••••••••••") == (
        f"short {FIXED_PASSWORD_MASK} vs long {FIXED_PASSWORD_MASK}"
    )


async def test_async_subprocess_runner_process_group_timeout_cleanup() -> None:
    """验证真实子进程在独立进程组启动，超时后按精确 PGID 清理（无残余进程、绝不用 pkill）。"""
    runner = AsyncSubprocessCommandRunner()
    # 1. 正常命令执行
    ok_res = await runner.run([sys.executable, "-c", "print('hello-pg')"], timeout=5.0)
    assert ok_res.returncode == 0
    assert ok_res.stdout.strip() == "hello-pg"
    assert runner.active_process_count == 0

    # 2. 超时触发精确 PGID 终止并清理活跃表
    with pytest.raises(BrowserDriverError):
        await runner.run([sys.executable, "-c", "import time; time.sleep(30)"], timeout=0.15)
    assert runner.active_process_count == 0
    await runner.close()


class _GatedHeadlessBrowserPool(HeadlessBrowserPool):
    """在 `ensure_profile_dir` 处按事件门控挂起的测试子类，用于确定性复现异步 TOCTOU 竞态。"""

    def __init__(
        self,
        *,
        ello_home: Path,
        driver: AgentBrowserDriver,
        expected_entries: int,
    ) -> None:
        super().__init__(ello_home=ello_home, driver=driver)
        self._expected_entries = expected_entries
        self._entries = 0
        self.all_entered = asyncio.Event()
        self.release_mkdir = asyncio.Event()

    async def ensure_profile_dir(self, profile_id: str) -> Path:
        self._entries += 1
        if self._entries >= self._expected_entries:
            self.all_entered.set()
        await self.release_mkdir.wait()
        return await super().ensure_profile_dir(profile_id)

    async def acquire_lease_for_test(self, profile_id: str) -> tuple[object, asyncio.Lock]:
        lease = await self._acquire_lease(profile_id)
        return lease, lease.lock


class _ConcurrencyTrackingRunner:
    """追踪同一 Profile 并发执行数，并在首次调用处短暂挂起以暴露互斥锁失效。"""

    def __init__(self) -> None:
        self.in_flight = 0
        self.max_in_flight = 0
        self.total_calls = 0

    async def run(
        self,
        argv: Sequence[str],
        *,
        stdin_data: bytes | None = None,
        env: Mapping[str, str] | None = None,
        cwd: Path | None = None,
        timeout: float = 30.0,
    ) -> SubprocessResult:
        _ = (argv, stdin_data, env, cwd, timeout)
        self.in_flight += 1
        self.total_calls += 1
        self.max_in_flight = max(self.max_in_flight, self.in_flight)
        try:
            await asyncio.sleep(0.05)
        finally:
            self.in_flight -= 1
        return SubprocessResult(
            returncode=0,
            stdout=json.dumps({"ok": True, "url": "http://localhost:5173", "title": "Local"}),
            pid=4242,
        )

    async def close(self) -> None:
        return None


async def test_headless_pool_concurrent_cold_start_shares_lease_and_serializes(tmp_path: Path) -> None:
    """回归：同一冷启动 profile_id 并发进入 _acquire_lease 必须共享同一租约与同一把互斥锁并串行执行。"""
    tracking_runner = _ConcurrencyTrackingRunner()
    driver = AgentBrowserDriver(runner=tracking_runner)
    pool = _GatedHeadlessBrowserPool(ello_home=tmp_path, driver=driver, expected_entries=2)

    lease_task_1 = asyncio.create_task(pool.acquire_lease_for_test("bprof_race_lease"))
    lease_task_2 = asyncio.create_task(pool.acquire_lease_for_test("bprof_race_lease"))
    await asyncio.wait_for(pool.all_entered.wait(), timeout=2.0)
    pool.release_mkdir.set()
    (lease_1, lock_1), (lease_2, lock_2) = await asyncio.gather(lease_task_1, lease_task_2)
    assert lease_1 is lease_2
    assert lock_1 is lock_2
    assert pool.active_profile_count == 1

    # 再验证冷启动并发 execute_action 确实串行互斥（max_in_flight == 1）
    pool_exec = _GatedHeadlessBrowserPool(ello_home=tmp_path, driver=driver, expected_entries=2)
    req = BrowserActionRequest(action="click", ref="@e1")
    exec_task_1 = asyncio.create_task(pool_exec.execute_action("bprof_race_exec", req))
    exec_task_2 = asyncio.create_task(pool_exec.execute_action("bprof_race_exec", req))
    await asyncio.wait_for(pool_exec.all_entered.wait(), timeout=2.0)
    pool_exec.release_mkdir.set()
    out_1, out_2 = await asyncio.gather(exec_task_1, exec_task_2)
    assert out_1.ok is True
    assert out_2.ok is True
    assert tracking_runner.total_calls == 2
    assert tracking_runner.max_in_flight == 1
    assert pool_exec.active_profile_count == 1
    await pool.close()
    await pool_exec.close()


async def test_headless_pool_close_during_ensure_profile_dir_rejects_without_lease_leak(tmp_path: Path) -> None:
    """回归：在 ensure_profile_dir 挂起期间调用 close()，恢复后必须抛 RuntimeError 且不泄漏租约。"""
    runner = FakeCommandRunner()
    driver = AgentBrowserDriver(runner=runner)
    pool = _GatedHeadlessBrowserPool(ello_home=tmp_path, driver=driver, expected_entries=1)

    acquire_task = asyncio.create_task(pool.acquire_lease_for_test("bprof_closing"))
    await asyncio.wait_for(pool.all_entered.wait(), timeout=2.0)

    await pool.close()
    assert pool.is_closed is True
    pool.release_mkdir.set()

    with pytest.raises(RuntimeError, match="HeadlessBrowserPool is closed"):
        await acquire_task
    assert pool.active_profile_count == 0
