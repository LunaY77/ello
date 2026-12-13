# pyright: strict
"""工作区活跃监听 TCP 端口发现器（lsof 解析、TTL 缓存、跨平台降级与真实 TCP 套接字）测试。"""

from __future__ import annotations

import asyncio
import sys
from collections.abc import Mapping, Sequence
from pathlib import Path

import pytest

from ello.services.workspace.ports import (
    CommandOutput,
    PortScanConfig,
    PortScanner,
    RawListeningSocket,
    build_port_url,
    parse_lsof_output,
)
from ello.services.workspace.pty import PtyConfig, PtyManager


class _StaticPidProvider:
    def __init__(self, mapping: Mapping[str, list[tuple[str | None, int]]]) -> None:
        self._mapping = {wid: list(items) for wid, items in mapping.items()}

    def get_worktree_root_pids(self, worktree_id: str) -> Sequence[tuple[str | None, int]]:
        return self._mapping.get(worktree_id, [])


def test_build_port_url_normalizes_ipv4_ipv6_wildcard_and_https() -> None:
    unspecified_ipv4 = ".".join(["0"] * 4)
    assert build_port_url("127.0.0.1", 3000) == "http://127.0.0.1:3000"
    assert build_port_url("*", 5173) == "http://localhost:5173"
    assert build_port_url(unspecified_ipv4, 8080) == "http://localhost:8080"
    assert build_port_url("::", 4000) == "http://localhost:4000"
    assert build_port_url("[::1]", 8000) == "http://[::1]:8000"
    assert build_port_url("fe80::1%en0", 9000) == "http://[fe80::1]:9000"
    assert build_port_url("*", 443) == "https://localhost:443"


def test_parse_lsof_output_handles_field_and_table_formats() -> None:
    field_out = "\n".join(
        [
            "p4100",
            "cnode",
            "f17",
            "n127.0.0.1:5173",
            "f18",
            "n*:5173",
            "f19",
            "n127.0.0.1:54321->127.0.0.1:5173",
            "f20",
            "n/tmp/not-a-socket:8080",
            "p4200",
            "cpython3.12",
            "f21",
            "n[::1]:8000",
        ]
    )
    parsed_field = parse_lsof_output(field_out)
    assert parsed_field == [
        RawListeningSocket(pid=4100, process_name="node", host="127.0.0.1", port=5173),
        RawListeningSocket(pid=4100, process_name="node", host="*", port=5173),
        RawListeningSocket(pid=4200, process_name="python3.12", host="::1", port=8000),
    ]

    table_out = "\n".join(
        [
            "COMMAND     PID      USER   FD   TYPE             DEVICE SIZE/OFF NODE NAME",
            r"Vite\x20Dev 4100 alandchen 17u IPv4 0x12345 0t0 TCP 127.0.0.1:5173 (LISTEN)",
            "python3     4200 alandchen 21u IPv6 0x67890 0t0 TCP [::1]:8000 (LISTEN)",
            "node        4100 alandchen 22u IPv4 0x99999 0t0 TCP 127.0.0.1:5173->127.0.0.1:55000 (ESTABLISHED)",
        ]
    )
    parsed_table = parse_lsof_output(table_out)
    assert parsed_table == [
        RawListeningSocket(pid=4100, process_name="Vite Dev", host="127.0.0.1", port=5173),
        RawListeningSocket(pid=4200, process_name="python3", host="::1", port=8000),
    ]


async def test_port_scanner_scopes_pids_deduplicates_and_respects_5s_ttl_cache() -> None:
    now = 100.0
    calls: list[list[str]] = []

    async def _fake_resolve(roots: Sequence[tuple[str | None, int]]) -> dict[int, str | None]:
        assert list(roots) == [("term_1", 1000)]
        return {1000: "term_1", 1001: "term_1", 1002: "term_1"}

    async def _fake_runner(argv: Sequence[str], _timeout: float) -> CommandOutput:
        calls.append(list(argv))
        # 返回包含工作区后代 PID（1001/1002）、重复项以及一个不属于工作区的无关 PID（9999）
        stdout = "\n".join(
            [
                "p1001",
                "cnode",
                "f12",
                "n*:5173",
                "f13",
                "n*:5173",
                "p1002",
                "cpython3",
                "f15",
                "n127.0.0.1:8000",
                "p9999",
                "cpostgres",
                "f8",
                "n127.0.0.1:5432",
            ]
        )
        return CommandOutput(returncode=0, stdout=stdout)

    scanner = PortScanner(
        pid_providers=[_StaticPidProvider({"wt_1": [("term_1", 1000)]})],
        config=PortScanConfig(cache_ttl_sec=5.0),
        command_runner=_fake_runner,
        pid_tree_resolver=_fake_resolve,
        monotonic_clock=lambda: now,
    )

    first, concurrent = await asyncio.gather(
        scanner.scan_worktree("wt_1"),
        scanner.scan_worktree("wt_1"),
    )
    assert len(calls) == 1
    assert calls[0][:5] == ["lsof", "-nP", "-iTCP", "-sTCP:LISTEN", "-a"]
    assert first == concurrent
    assert len(first) == 2
    assert first[0].port == 5173
    assert first[0].url == "http://localhost:5173"
    assert first[0].terminal_id == "term_1"
    assert first[0].worktree_id == "wt_1"
    assert first[1].port == 8000
    assert first[1].url == "http://127.0.0.1:8000"
    assert all(item.pid != 9999 for item in first)

    # 4.9s 内命中 TTL 缓存
    now = 104.9
    cached = await scanner.scan_worktree("wt_1")
    assert len(calls) == 1
    assert cached == first

    # 超过 5s 后自动刷新
    now = 105.1
    refreshed = await scanner.scan_worktree("wt_1")
    assert len(calls) == 2
    assert refreshed == first

    # force_refresh 强制穿透缓存
    await scanner.scan_worktree("wt_1", force_refresh=True)
    assert len(calls) == 3

    # invalidate 立即失效缓存
    scanner.invalidate("wt_1")
    await scanner.scan_worktree("wt_1")
    assert len(calls) == 4


async def test_port_scanner_graceful_fallback_when_lsof_missing_or_empty_exit_1() -> None:
    fallback_calls = 0

    async def _fake_resolve(roots: Sequence[tuple[str | None, int]]) -> dict[int, str | None]:
        return {pid: tid for tid, pid in roots}

    async def _missing_lsof(_argv: Sequence[str], _timeout: float) -> CommandOutput:
        raise FileNotFoundError("lsof not installed")

    async def _fallback(pid_map: Mapping[int, str | None]) -> list[RawListeningSocket]:
        nonlocal fallback_calls
        fallback_calls += 1
        assert 2001 in pid_map
        return [RawListeningSocket(pid=2001, process_name="uvicorn", host="127.0.0.1", port=8765)]

    scanner = PortScanner(
        pid_providers=[_StaticPidProvider({"wt_fb": [("term_fb", 2001)]})],
        command_runner=_missing_lsof,
        pid_tree_resolver=_fake_resolve,
        fallback_scanner=_fallback,
    )
    items = await scanner.scan_worktree("wt_fb")
    assert fallback_calls == 1
    assert len(items) == 1
    assert items[0].port == 8765
    assert items[0].process_name == "uvicorn"
    assert items[0].terminal_id == "term_fb"

    # lsof exit 1 且 stdout 为空代表正常“无监听套接字”，不得触发 fallback
    fallback_calls_2 = 0

    async def _empty_lsof(_argv: Sequence[str], _timeout: float) -> CommandOutput:
        return CommandOutput(returncode=1, stdout="", stderr="")

    async def _unused_fallback(_pid_map: Mapping[int, str | None]) -> list[RawListeningSocket]:
        nonlocal fallback_calls_2
        fallback_calls_2 += 1
        return []

    scanner_empty = PortScanner(
        pid_providers=[_StaticPidProvider({"wt_empty": [("term_e", 3001)]})],
        command_runner=_empty_lsof,
        pid_tree_resolver=_fake_resolve,
        fallback_scanner=_unused_fallback,
    )
    assert await scanner_empty.scan_worktree("wt_empty") == []
    assert fallback_calls_2 == 0


@pytest.mark.skipif(
    sys.platform == "win32",
    reason="POSIX /bin/sh background '&' syntax; Windows ConPTY port scan covered in test_win32_conpty_and_sandbox.py",
)
async def test_port_scanner_discovers_real_bound_tcp_socket_in_pty_descendant(tmp_path: Path) -> None:
    worktree = tmp_path / "wt_live_port"
    worktree.mkdir()
    port_file = worktree / "bound_port.txt"

    async with PtyManager(
        config=PtyConfig(
            default_shell="/bin/sh",
            login_shell=False,
            sighup_grace_sec=0.15,
            sigterm_grace_sec=0.15,
        )
    ) as manager:
        scanner = PortScanner(pid_providers=[manager], config=PortScanConfig(cache_ttl_sec=0.0))
        snap = await manager.create_terminal("wt_live_port", worktree_path=worktree, args=["-i"])
        session = manager.get_session(snap.id)

        # 在 PTY 子进程内绑定真实 127.0.0.1 临时 TCP 监听套接字
        server_script = (
            "import os, socket, time; "
            "s = socket.socket(socket.AF_INET, socket.SOCK_STREAM); "
            "s.bind(('127.0.0.1', 0)); "
            "s.listen(1); "
            f"open({str(port_file)!r}, 'w').write(f'{{os.getpid()}}:{{s.getsockname()[1]}}'); "
            "time.sleep(30)"
        )
        await session.write(f'"{sys.executable}" -c "{server_script}" &\n')

        deadline = asyncio.get_running_loop().time() + 5.0
        while not port_file.exists() or ":" not in port_file.read_text(encoding="utf-8"):
            if asyncio.get_running_loop().time() >= deadline:
                raise AssertionError("TCP listener child did not bind port in time")
            await asyncio.sleep(0.03)

        child_pid_str, bound_port_str = port_file.read_text(encoding="utf-8").strip().split(":", 1)
        child_pid = int(child_pid_str)
        bound_port = int(bound_port_str)

        discovered = await scanner.scan_worktree("wt_live_port", force_refresh=True)
        matched = [item for item in discovered if item.port == bound_port]
        assert len(matched) == 1
        assert matched[0].host == "127.0.0.1"
        assert matched[0].pid == child_pid
        assert matched[0].url == f"http://127.0.0.1:{bound_port}"
        assert matched[0].worktree_id == "wt_live_port"
        assert matched[0].terminal_id == snap.id

        # 销毁终端后端口发现立即归零
        await manager.delete_terminal(snap.id)
        assert await scanner.scan_worktree("wt_live_port", force_refresh=True) == []
