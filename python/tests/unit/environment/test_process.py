"""后台进程：增量读取、stdin、缓冲上限、进程组清理、kill、取消与 Environment 关闭。"""

import asyncio
import os
import signal
import sys
from collections.abc import Awaitable, Callable
from pathlib import Path
from uuid import uuid4

import pytest

from ello_agent.environment import PROCESS_BUFFER_CHARS, LocalEnvironment, Process
from ello_agent.environment import _process as process_module  # pyright: ignore[reportPrivateUsage]
from tests.support import delay_pipe_connection, kill_markers, marker_pids, wait_gone, wait_marker

_POSIX_ONLY = pytest.mark.skipif(sys.platform == "win32", reason="requires POSIX bash/signals semantics")


def _read_pids(path: Path) -> list[int]:
    if not path.exists():
        return []
    return [int(line) for line in path.read_text(encoding="utf-8").split()]


async def pids(path: Path, count: int) -> list[int]:
    """等待命令把 count 个 pid 写入 path（每行一个）。"""
    for _ in range(200):
        if len(lines := await asyncio.to_thread(_read_pids, path)) >= count:
            return lines
        await asyncio.sleep(0.02)
    raise AssertionError(f"{path} did not get {count} pids")


async def alive_for(process: Process, seconds: float) -> bool:
    """seconds 秒内进程没有结束。"""
    try:
        await asyncio.wait_for(asyncio.shield(process.wait()), seconds)
    except TimeoutError:
        return True
    return False


@_POSIX_ONLY
async def test_incremental_reads_with_offsets(env: LocalEnvironment) -> None:
    process = await env.commands.spawn("echo a; sleep 0.2; echo b >&2")
    first = await process.read(0, timeout=5)
    assert (first.text, first.next_offset, first.dropped) == ("a\n", 2, 0)
    second = await process.read(first.next_offset, timeout=5)
    assert (second.text, second.next_offset) == ("b\n", 4)
    assert await process.wait() == 0
    final = await process.read(4)
    assert (final.text, final.exit_code) == ("", 0)
    assert (await process.read(0)).text == "a\nb\n"


@_POSIX_ONLY
async def test_write_and_close_stdin(env: LocalEnvironment) -> None:
    reader = await env.commands.spawn("read x; echo got:$x")
    await reader.write_stdin("hi\n")
    assert await reader.wait() == 0
    assert (await reader.read()).text == "got:hi\n"

    cat = await env.commands.spawn("cat")
    await cat.write_stdin("partial")
    await cat.close_stdin()
    await cat.close_stdin()
    assert await cat.wait() == 0
    assert (await cat.read()).text == "partial"


@_POSIX_ONLY
async def test_buffer_keeps_the_most_recent_characters(env: LocalEnvironment) -> None:
    process = await env.commands.spawn("head -c 1500000 /dev/zero | tr '\\0' a; printf END")
    assert await process.wait() == 0
    output = await process.read(0)
    assert output.dropped == 500_003 and len(output.text) == PROCESS_BUFFER_CHARS
    assert output.next_offset == 1_500_003 and output.text.endswith("aEND")
    assert (await process.read(600_000)).dropped == 0


@_POSIX_ONLY
async def test_read_timeout_waits_for_output_or_exit(env: LocalEnvironment) -> None:
    loop = asyncio.get_running_loop()
    quiet = await env.commands.spawn("sleep 100")
    started = loop.time()
    output = await quiet.read(0, timeout=0.2)
    assert 0.15 < loop.time() - started < 2 and (output.text, output.exit_code) == ("", None)
    assert (await quiet.read(0)).exit_code is None
    await quiet.kill()

    exiting = await env.commands.spawn("sleep 0.1")
    started = loop.time()
    assert (await exiting.read(0, timeout=10)).exit_code == 0
    assert loop.time() - started < 5


@_POSIX_ONLY
async def test_unread_output_does_not_block_the_process(env: LocalEnvironment) -> None:
    process = await env.commands.spawn("yes | head -c 5000000")
    assert await asyncio.wait_for(process.wait(), 30) == 0


@_POSIX_ONLY
async def test_group_members_end_with_bash(env: LocalEnvironment, tmp_path: Path) -> None:
    process = await env.commands.spawn("sleep 100 & echo $! > child.pid; echo started")
    assert await asyncio.wait_for(process.wait(), 10) == 0
    assert (await process.read()).text == "started\n"
    await wait_gone((await pids(tmp_path / "child.pid", 1))[0])


@_POSIX_ONLY
@pytest.mark.parametrize("disappears", [True, False])
async def test_wait_after_group_cleanup_denied(
    env: LocalEnvironment, monkeypatch: pytest.MonkeyPatch, disappears: bool
) -> None:
    if sys.platform == "win32":
        return
    process = await env.commands.spawn("cat")
    killpg = os.killpg

    def retiring_group(pid: int, sig: int) -> None:
        if pid != process.pid:
            return killpg(pid, sig)
        if sig == signal.SIGKILL:
            raise PermissionError("group cleanup denied")
        return killpg(pid, sig)

    async def fake_wait_gone(pgid: int, timeout: float) -> bool:
        return disappears

    monkeypatch.setattr(os, "killpg", retiring_group)
    monkeypatch.setattr(process_module, "_wait_group_gone", fake_wait_gone)
    await process.close_stdin()
    async with asyncio.timeout(5):
        if disappears:
            assert await process.wait() == 0
        else:
            with pytest.raises(PermissionError, match="group cleanup denied"):
                await process.wait()
            with pytest.raises(PermissionError, match="group cleanup denied"):
                await process.kill()


@_POSIX_ONLY
async def test_invalid_reads_and_closed_stdin(env: LocalEnvironment) -> None:
    process = await env.commands.spawn("echo abc; cat")
    total = (await process.read(0, timeout=5)).next_offset
    with pytest.raises(ValueError):
        await process.read(-1)
    with pytest.raises(ValueError):
        await process.read(total + 1)
    await process.close_stdin()
    with pytest.raises(BrokenPipeError):
        await process.write_stdin("x")
    assert await process.wait() == 0

    exited = await env.commands.spawn("true")
    await exited.wait()
    with pytest.raises(BrokenPipeError):
        await exited.write_stdin("x")
    await exited.close_stdin()


@_POSIX_ONLY
async def test_spawn_failures(env: LocalEnvironment) -> None:
    with pytest.raises(FileNotFoundError):
        await env.commands.spawn("true", cwd="missing")
    await env.aclose()
    with pytest.raises(RuntimeError, match="Environment is closed"):
        await env.commands.spawn("true")
    assert (await env.commands.run("echo still")).stdout == "still\n"


@_POSIX_ONLY
async def test_kill_terminates_members_that_ignore_sigterm(env: LocalEnvironment, tmp_path: Path) -> None:
    process = await env.commands.spawn("trap '' TERM; sleep 100 & echo $! > pids; echo $$ >> pids; sleep 100")
    members = await pids(tmp_path / "pids", 2)
    loop = asyncio.get_running_loop()
    started = loop.time()
    await process.kill()
    assert 1.5 < loop.time() - started < 5
    for pid in members:
        await wait_gone(pid)
    assert await process.wait() == -9


@_POSIX_ONLY
async def test_kill_is_shared_idempotent_and_survives_caller_cancellation(
    env: LocalEnvironment, monkeypatch: pytest.MonkeyPatch
) -> None:
    calls: list[int] = []
    terminate = process_module.terminate_group

    async def counting(pid: int, exited: Callable[[], Awaitable[object]]) -> None:
        calls.append(pid)
        await terminate(pid, exited)

    monkeypatch.setattr(process_module, "terminate_group", counting)
    process = await env.commands.spawn("sleep 100")
    await asyncio.gather(process.kill(), process.kill())
    await process.kill()
    assert calls == [process.pid]
    assert await process.wait() == -15

    cancelled = await env.commands.spawn("trap '' TERM; echo ready; sleep 100")
    assert (await cancelled.read(0, timeout=5)).text == "ready\n"
    killer = asyncio.create_task(cancelled.kill())
    await asyncio.sleep(0.1)
    killer.cancel()
    with pytest.raises(asyncio.CancelledError):
        await killer
    assert await asyncio.wait_for(cancelled.wait(), 5) == -9


@_POSIX_ONLY
async def test_cancelling_waiters_leaves_the_process_running(env: LocalEnvironment) -> None:
    process = await env.commands.spawn("sleep 100")
    for waiter in (process.wait(), process.read(0, timeout=60)):
        task = asyncio.ensure_future(waiter)
        await asyncio.sleep(0.05)
        task.cancel()
        with pytest.raises(asyncio.CancelledError):
            await task
    assert await alive_for(process, 0.2)
    await process.kill()


@_POSIX_ONLY
async def test_aclose_ends_every_spawned_process(env: LocalEnvironment, tmp_path: Path) -> None:
    plain = await env.commands.spawn("sleep 100 & echo $! > a.pid; wait")
    stubborn = await env.commands.spawn("trap '' TERM; sleep 100 & echo $! > b.pid; wait")
    members = [*await pids(tmp_path / "a.pid", 1), *await pids(tmp_path / "b.pid", 1)]
    await env.aclose()
    assert (await plain.read()).exit_code == -15
    assert (await stubborn.read()).exit_code == -9
    for pid in members:
        await wait_gone(pid)
    loop = asyncio.get_running_loop()
    started = loop.time()
    await env.aclose()
    assert loop.time() - started < 0.1


@_POSIX_ONLY
async def test_aclose_during_spawn_kills_the_new_process(env: LocalEnvironment) -> None:
    marker = f"ello-spawn-{uuid4().hex}"
    spawning = asyncio.create_task(env.commands.spawn(f"exec -a {marker} sleep 100"))
    await asyncio.sleep(0)
    await env.aclose()
    with pytest.raises(RuntimeError, match="Environment is closed"):
        await spawning
    assert marker_pids(marker) == []


@_POSIX_ONLY
async def test_cancelled_spawn_kills_the_whole_group(env: LocalEnvironment, monkeypatch: pytest.MonkeyPatch) -> None:
    main, child = f"ello-main-{uuid4().hex}", f"ello-child-{uuid4().hex}"
    delay_pipe_connection(monkeypatch, 1.0)
    spawning = asyncio.create_task(env.commands.spawn(f"(exec -a {child} sleep 100) & exec -a {main} sleep 100"))
    try:
        pids = [await wait_marker(main), await wait_marker(child)]
        spawning.cancel()
        with pytest.raises(asyncio.CancelledError):
            await spawning
        for pid in pids:
            await wait_gone(pid)
    finally:
        kill_markers(main, child)


def test_buffer_since_fast_path_and_tail_slice() -> None:
    buf = process_module._Buffer(limit=10)  # pyright: ignore[reportPrivateUsage]
    buf.append("abc")
    buf.append("def")
    buf.append("ghi")
    assert buf.since(buf.total) == ""
    assert buf.since(buf.total + 5) == ""
    assert buf.since(4) == "efghi"
    assert buf.since(0) == "abcdefghi"
    buf.append("jklm")
    assert buf.start == 3
    assert buf.since(5) == "fghijklm"
