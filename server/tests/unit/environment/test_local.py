"""LocalEnvironment：路径解析、文件读写、目录列举、命令执行、截断、超时与取消。"""

import asyncio
import os
import sysconfig
from pathlib import Path

import pytest

from ello_server.environment import FileType, LocalEnvironment


@pytest.fixture
def env(tmp_path: Path) -> LocalEnvironment:
    """以 tmp_path 为执行目录的本机环境。"""
    return LocalEnvironment(tmp_path)


async def wait_gone(pid: int) -> None:
    """等待进程消失；超过 5 秒则失败。"""
    for _ in range(100):
        try:
            os.kill(pid, 0)
        except ProcessLookupError:
            return
        await asyncio.sleep(0.05)
    pytest.fail(f"process {pid} still alive")


def test_cwd_must_be_an_existing_directory(tmp_path: Path) -> None:
    assert LocalEnvironment(tmp_path / ".").cwd == tmp_path.resolve()
    with pytest.raises(FileNotFoundError):
        LocalEnvironment(tmp_path / "missing")
    (tmp_path / "file").write_text("x")
    with pytest.raises(NotADirectoryError):
        LocalEnvironment(tmp_path / "file")


async def test_relative_and_absolute_paths(env: LocalEnvironment, tmp_path: Path) -> None:
    info = await env.files.write("a/b/c.txt", "hello")
    assert info.path == tmp_path / "a/b/c.txt" and info.type == FileType.FILE and info.size == 5
    assert await env.files.read(tmp_path / "a/b/c.txt") == "hello"
    outside = tmp_path.parent / f"{tmp_path.name}-outside.txt"
    try:
        await env.files.write(outside, "out")
        assert outside.read_text() == "out"
    finally:
        outside.unlink()


async def test_write_overwrites_without_touching_newlines(env: LocalEnvironment, tmp_path: Path) -> None:
    await env.files.write("f.txt", "one\r\ntwo\n")
    await env.files.write("f.txt", "a\r\nb")
    assert (tmp_path / "f.txt").read_bytes() == b"a\r\nb"


async def test_read_formats_and_invalid_utf8(env: LocalEnvironment, tmp_path: Path) -> None:
    (tmp_path / "bin").write_bytes(b"ok\xff\xfe")
    assert await env.files.read("bin", format="bytes") == b"ok\xff\xfe"
    assert await env.files.read("bin") == "ok��"


async def test_file_errors_are_builtin_exceptions(env: LocalEnvironment, tmp_path: Path) -> None:
    (tmp_path / "dir").mkdir()
    with pytest.raises(FileNotFoundError):
        await env.files.read("missing")
    with pytest.raises(FileNotFoundError):
        await env.files.get_info("missing")
    with pytest.raises(IsADirectoryError):
        await env.files.read("dir")
    with pytest.raises(IsADirectoryError):
        await env.files.write("dir", "x")
    assert not await env.files.exists("missing") and await env.files.exists("dir")


async def test_get_info_of_symlink_uses_target_metadata(env: LocalEnvironment, tmp_path: Path) -> None:
    (tmp_path / "target.txt").write_text("12345")
    (tmp_path / "link").symlink_to("target.txt")
    info = await env.files.get_info("link")
    assert info.type == FileType.SYMLINK and info.symlink_target == Path("target.txt") and info.size == 5
    assert info.modified_time.tzinfo is not None


async def test_list_respects_depth_and_does_not_follow_symlinked_dirs(env: LocalEnvironment, tmp_path: Path) -> None:
    (tmp_path / "a/b").mkdir(parents=True)
    (tmp_path / "a/b/deep.txt").write_text("x")
    (tmp_path / "a/top.txt").write_text("x")
    (tmp_path / "linked").symlink_to("a", target_is_directory=True)

    def names(entries: list) -> list[str]:
        return [str(entry.path.relative_to(tmp_path)) for entry in entries]

    assert names(await env.files.list(".")) == ["a", "linked"]
    assert names(await env.files.list(".", depth=2)) == ["a", "a/b", "a/top.txt", "linked"]
    assert names(await env.files.list(".", depth=5)) == ["a", "a/b", "a/b/deep.txt", "a/top.txt", "linked"]
    with pytest.raises(ValueError):
        await env.files.list(".", depth=0)
    with pytest.raises(NotADirectoryError):
        await env.files.list("a/top.txt")


async def test_run_returns_output_and_nonzero_exit(env: LocalEnvironment, tmp_path: Path) -> None:
    result = await env.commands.run("pwd; echo oops >&2; exit 3")
    assert (result.stdout, result.stderr, result.exit_code) == (f"{tmp_path}\n", "oops\n", 3)


async def test_run_cwd_envs_and_empty_stdin(env: LocalEnvironment, tmp_path: Path) -> None:
    (tmp_path / "sub").mkdir()
    result = await env.commands.run("pwd; echo $FOO; cat", cwd="sub", envs={"FOO": "bar"}, timeout=5)
    assert result.stdout == f"{tmp_path / 'sub'}\nbar\n" and result.exit_code == 0


async def test_output_is_truncated_head_and_tail_but_callbacks_get_everything(env: LocalEnvironment) -> None:
    chunks: list[str] = []

    async def collect(text: str) -> None:
        chunks.append(text)

    result = await env.commands.run(
        "printf 'H%.0s' $(seq 100); printf 'M%.0s' $(seq 1000); printf 'T%.0s' $(seq 100)",
        max_output_bytes=200,
        on_stdout=collect,
    )
    assert result.stdout == "H" * 100 + "\n[... 1000 bytes omitted ...]\n" + "T" * 100
    assert "".join(chunks) == "H" * 100 + "M" * 1000 + "T" * 100


async def test_output_is_decoded_incrementally_with_replacement(env: LocalEnvironment) -> None:
    errors: list[str] = []
    result = await env.commands.run("printf '\\xe4\\xbd\\xa0\\xff' >&2", on_stderr=errors.append)
    assert result.stderr == "你�" and "".join(errors) == "你�"


async def test_timeout_kills_the_whole_process_group(env: LocalEnvironment, tmp_path: Path) -> None:
    with pytest.raises(TimeoutError):
        await env.commands.run("sleep 30 & echo $! > child.pid; wait", timeout=0.5)
    await wait_gone(int((tmp_path / "child.pid").read_text()))


async def test_processes_ignoring_sigterm_are_killed(env: LocalEnvironment, tmp_path: Path) -> None:
    loop = asyncio.get_running_loop()
    started = loop.time()
    with pytest.raises(TimeoutError):
        await env.commands.run("trap '' TERM; sleep 30 & echo $! > child.pid; wait", timeout=0.3)
    assert loop.time() - started < 5
    await wait_gone(int((tmp_path / "child.pid").read_text()))


async def test_cancel_kills_the_process_group_and_propagates(env: LocalEnvironment, tmp_path: Path) -> None:
    task = asyncio.create_task(env.commands.run("sleep 30 & echo $! > child.pid; wait"))
    while not (tmp_path / "child.pid").exists() or not (tmp_path / "child.pid").read_text():
        await asyncio.sleep(0.02)
    task.cancel()
    with pytest.raises(asyncio.CancelledError):
        await task
    await wait_gone(int((tmp_path / "child.pid").read_text()))


async def test_ripgrep_from_server_dependencies_is_on_path(env: LocalEnvironment) -> None:
    result = await env.commands.run("command -v rg && rg --version")
    assert result.exit_code == 0
    assert result.stdout.splitlines()[0] == os.path.join(sysconfig.get_path("scripts"), "rg")
    assert "ripgrep" in result.stdout
