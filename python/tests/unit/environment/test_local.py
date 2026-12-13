"""LocalEnvironment：路径解析、文件读写与变更、目录列举、环境变量与 PATH、命令执行、截断、超时与取消。"""

import asyncio
import os
import sys
import sysconfig
from pathlib import Path

import pytest

from ello_agent.environment import EntryInfo, FileType, LocalEnvironment, link_bundled_tools
from tests.support import symlinks_supported, wait_gone, wait_pid_file

_POSIX_ONLY = pytest.mark.skipif(sys.platform == "win32", reason="requires POSIX bash/signals semantics")
_SYMLINK_ONLY = pytest.mark.skipif(not symlinks_supported(), reason="requires symlink creation privilege")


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


@_SYMLINK_ONLY
async def test_get_info_of_symlink_uses_target_metadata(env: LocalEnvironment, tmp_path: Path) -> None:
    (tmp_path / "target.txt").write_text("12345")
    (tmp_path / "link").symlink_to("target.txt")
    info = await env.files.get_info("link")
    assert info.type == FileType.SYMLINK and info.symlink_target == Path("target.txt") and info.size == 5
    assert info.modified_time.tzinfo is not None


@_SYMLINK_ONLY
async def test_list_respects_depth_and_does_not_follow_symlinked_dirs(env: LocalEnvironment, tmp_path: Path) -> None:
    (tmp_path / "a/b").mkdir(parents=True)
    (tmp_path / "a/b/deep.txt").write_text("x")
    (tmp_path / "a/top.txt").write_text("x")
    (tmp_path / "linked").symlink_to("a", target_is_directory=True)

    def names(entries: list[EntryInfo]) -> list[str]:
        return [entry.path.relative_to(tmp_path).as_posix() for entry in entries]

    assert names(await env.files.list(".")) == ["a", "linked"]
    assert names(await env.files.list(".", depth=2)) == ["a", "a/b", "a/top.txt", "linked"]
    assert names(await env.files.list(".", depth=5)) == ["a", "a/b", "a/b/deep.txt", "a/top.txt", "linked"]
    with pytest.raises(ValueError):
        await env.files.list(".", depth=0)
    with pytest.raises(NotADirectoryError):
        await env.files.list("a/top.txt")


@_POSIX_ONLY
async def test_run_returns_output_and_nonzero_exit(env: LocalEnvironment, tmp_path: Path) -> None:
    result = await env.commands.run("pwd; echo oops >&2; exit 3")
    assert (result.stdout, result.stderr, result.exit_code) == (f"{tmp_path}\n", "oops\n", 3)


@_POSIX_ONLY
async def test_run_cwd_envs_and_empty_stdin(env: LocalEnvironment, tmp_path: Path) -> None:
    (tmp_path / "sub").mkdir()
    result = await env.commands.run("pwd; echo $FOO; cat", cwd="sub", envs={"FOO": "bar"}, timeout=5)
    assert result.stdout == f"{tmp_path / 'sub'}\nbar\n" and result.exit_code == 0


@_POSIX_ONLY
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


@_POSIX_ONLY
async def test_output_is_decoded_incrementally_with_replacement(env: LocalEnvironment) -> None:
    errors: list[str] = []
    result = await env.commands.run("printf '\\xe4\\xbd\\xa0\\xff' >&2", on_stderr=errors.append)
    assert result.stderr == "你�" and "".join(errors) == "你�"


@_POSIX_ONLY
async def test_timeout_kills_the_whole_process_group(env: LocalEnvironment, tmp_path: Path) -> None:
    with pytest.raises(TimeoutError):
        await env.commands.run("sleep 30 & echo $! > child.pid; wait", timeout=0.5)
    await wait_gone(int((tmp_path / "child.pid").read_text()))


@_POSIX_ONLY
async def test_processes_ignoring_sigterm_are_killed(env: LocalEnvironment, tmp_path: Path) -> None:
    loop = asyncio.get_running_loop()
    started = loop.time()
    with pytest.raises(TimeoutError):
        await env.commands.run("trap '' TERM; sleep 30 & echo $! > child.pid; wait", timeout=0.3)
    assert loop.time() - started < 5
    await wait_gone(int((tmp_path / "child.pid").read_text()))


@_POSIX_ONLY
async def test_cancel_kills_the_process_group_and_propagates(env: LocalEnvironment, tmp_path: Path) -> None:
    task = asyncio.create_task(env.commands.run("sleep 30 & echo $! > child.pid; wait"))
    pid = await wait_pid_file(tmp_path / "child.pid")
    task.cancel()
    with pytest.raises(asyncio.CancelledError):
        await task
    await wait_gone(pid)


@_POSIX_ONLY
async def test_env_replaces_the_inherited_environment(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("ELLO_TEST_INHERITED", "yes")
    inherited = LocalEnvironment(tmp_path)
    explicit = LocalEnvironment(tmp_path, env={"PATH": "/usr/bin:/bin", "X": "1"})
    monkeypatch.setenv("ELLO_TEST_INHERITED", "changed")
    assert (await inherited.commands.run("echo $ELLO_TEST_INHERITED")).stdout == "yes\n"
    assert (await explicit.commands.run("echo ${ELLO_TEST_INHERITED:-unset} $X")).stdout == "unset 1\n"
    assert (await explicit.commands.run("echo $X", envs={"X": "2"})).stdout == "2\n"


@_POSIX_ONLY
async def test_local_environment_does_not_modify_path(tmp_path: Path) -> None:
    env = LocalEnvironment(tmp_path, env={"PATH": "/usr/bin:/bin"})
    assert (await env.commands.run("echo $PATH")).stdout == "/usr/bin:/bin\n"


@_POSIX_ONLY
async def test_spawn_uses_the_same_environment_as_run(tmp_path: Path) -> None:
    env = LocalEnvironment(tmp_path, env={"PATH": "/usr/bin:/bin", "X": "1"})
    process = await env.commands.spawn("echo $X $PATH; echo ${HOME:-nohome}", envs={"X": "2"})
    assert await process.wait() == 0
    assert (await process.read()).text == "2 /usr/bin:/bin\nnohome\n"


def test_link_bundled_tools_exposes_only_rg(tmp_path: Path) -> None:
    expected_name = "rg.exe" if sys.platform == "win32" else "rg"
    bin_dir = link_bundled_tools(tmp_path / "run/bin")
    assert [path.name for path in bin_dir.iterdir()] == [expected_name]
    link = bin_dir / expected_name
    assert link.is_file()
    if sys.platform != "win32":
        assert link.is_symlink() and link.resolve() == (Path(sysconfig.get_path("scripts")) / "rg").resolve()
        before = os.readlink(link)
        assert link_bundled_tools(tmp_path / "run/bin") == bin_dir
        assert os.readlink(link) == before and [path.name for path in bin_dir.iterdir()] == ["rg"]
    else:
        assert link_bundled_tools(tmp_path / "run/bin") == bin_dir
        assert [path.name for path in bin_dir.iterdir()] == [expected_name]


def test_link_bundled_tools_without_ripgrep_creates_an_empty_directory(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    def _missing_scripts(_name: str) -> str:
        return str(tmp_path / "no-scripts")

    monkeypatch.setattr(sysconfig, "get_path", _missing_scripts)
    assert list(link_bundled_tools(tmp_path / "bin").iterdir()) == []


@_POSIX_ONLY
async def test_bundled_rg_is_found_without_server_scripts(tmp_path: Path) -> None:
    bin_dir = link_bundled_tools(tmp_path / "bin")
    env = LocalEnvironment(tmp_path, env={"PATH": f"/usr/bin:/bin:{bin_dir}"})
    result = await env.commands.run("command -v rg && rg --version; command -v pytest")
    lines = result.stdout.splitlines()
    assert lines[0] == str(bin_dir / "rg") and "ripgrep" in lines[1]
    assert not any(line.startswith(sysconfig.get_path("scripts")) for line in lines[2:])


@_SYMLINK_ONLY
async def test_remove_files_symlinks_and_directories(env: LocalEnvironment, tmp_path: Path) -> None:
    outside = tmp_path / "outside"
    outside.mkdir()
    (outside / "keep.txt").write_text("x")
    (tmp_path / "file.txt").write_text("x")
    (tmp_path / "link").symlink_to("outside", target_is_directory=True)
    (tmp_path / "tree/sub").mkdir(parents=True)
    (tmp_path / "tree/sub/a.txt").write_text("x")
    (tmp_path / "tree/escape").symlink_to(outside, target_is_directory=True)

    await env.files.remove("file.txt")
    await env.files.remove("link")
    await env.files.remove(tmp_path / "tree")
    remaining = await asyncio.to_thread(lambda: sorted(path.name for path in tmp_path.iterdir()))
    assert remaining == ["outside"]
    assert (outside / "keep.txt").read_text() == "x"
    with pytest.raises(FileNotFoundError):
        await env.files.remove("file.txt")


@_SYMLINK_ONLY
async def test_rename_moves_entries_and_creates_parents(env: LocalEnvironment, tmp_path: Path) -> None:
    (tmp_path / "a.txt").write_text("hello")
    (tmp_path / "dir").mkdir()
    (tmp_path / "dir/inner.txt").write_text("x")
    (tmp_path / "link").symlink_to("a-moved.txt")

    info = await env.files.rename("a.txt", "deep/er/a-moved.txt")
    assert info.path == tmp_path / "deep/er/a-moved.txt" and info.type == FileType.FILE and info.size == 5
    assert not (tmp_path / "a.txt").exists()
    moved = await env.files.rename("dir", tmp_path / "dir2")
    assert moved.type == FileType.DIR and (tmp_path / "dir2/inner.txt").read_text() == "x"
    link = await env.files.rename("link", "link2")
    assert link.type == FileType.SYMLINK and link.symlink_target == Path("a-moved.txt")


@_SYMLINK_ONLY
async def test_rename_does_not_overwrite_and_requires_a_source(env: LocalEnvironment, tmp_path: Path) -> None:
    (tmp_path / "a.txt").write_text("a")
    (tmp_path / "b.txt").write_text("b")
    (tmp_path / "dangling").symlink_to("missing")
    with pytest.raises(FileExistsError):
        await env.files.rename("a.txt", "b.txt")
    with pytest.raises(FileExistsError):
        await env.files.rename("a.txt", "dangling")
    with pytest.raises(FileNotFoundError):
        await env.files.rename("missing.txt", "c.txt")
    assert (tmp_path / "a.txt").read_text() == "a" and (tmp_path / "b.txt").read_text() == "b"


async def test_make_dir(env: LocalEnvironment, tmp_path: Path) -> None:
    assert await env.files.make_dir("x/y/z") is True
    assert (tmp_path / "x/y/z").is_dir()
    assert await env.files.make_dir("x/y/z") is False
    (tmp_path / "file").write_text("x")
    with pytest.raises(FileExistsError):
        await env.files.make_dir("file")
    with pytest.raises(NotADirectoryError):
        await env.files.make_dir("file/sub")


async def test_commands_roots_rejects_traversal_outside_roots(tmp_path: Path) -> None:
    root = tmp_path / "root"
    outside = tmp_path / "outside"
    root.mkdir()
    outside.mkdir()
    bad_targets: list[str | Path] = ["../outside", outside]
    if symlinks_supported():
        (root / "link").symlink_to(outside)
        bad_targets.append("link")
    env = LocalEnvironment(root, roots=(root,))

    if sys.platform != "win32":
        assert (await env.commands.run("pwd")).stdout.strip() == str(root.resolve())
        assert (await env.commands.run("pwd", cwd=".")).stdout.strip() == str(root.resolve())
    else:
        resolved_root = await asyncio.to_thread(root.resolve)
        out1 = (await env.commands.run("(Get-Location).Path")).stdout.strip()
        out2 = (await env.commands.run("(Get-Location).Path", cwd=".")).stdout.strip()
        assert await asyncio.to_thread(Path(out1).resolve) == resolved_root
        assert await asyncio.to_thread(Path(out2).resolve) == resolved_root
    for bad in bad_targets:
        with pytest.raises(PermissionError):
            await env.commands.run("pwd", cwd=bad)
        with pytest.raises(PermissionError):
            await env.commands.spawn("sleep 1", cwd=bad)


async def test_rename_into_own_subpath_does_not_create_dirty_dir(env: LocalEnvironment, tmp_path: Path) -> None:
    (tmp_path / "dir").mkdir()
    (tmp_path / "dir/a.txt").write_text("x")
    with pytest.raises(OSError, match="Cannot move a directory into itself"):
        await env.files.rename("dir", "dir/sub/moved")
    assert not (tmp_path / "dir/sub").exists()


async def test_run_argv_without_shell(env: LocalEnvironment) -> None:
    if sys.platform != "win32":
        result = await env.commands.run(["echo", "$(echo injected)"])
        assert result.stdout == "$(echo injected)\n" and result.exit_code == 0
    else:
        result = await env.commands.run([sys.executable, "-c", "import sys; print(sys.argv[1])", "$(echo injected)"])
        assert result.stdout.strip() == "$(echo injected)" and result.exit_code == 0
    with pytest.raises(ValueError, match="empty"):
        await env.commands.run([])


@_POSIX_ONLY
async def test_run_normal_exit_cleans_up_background_group(env: LocalEnvironment, tmp_path: Path) -> None:
    result = await env.commands.run("sleep 30 & echo $! > child.pid; echo done")
    assert result.stdout == "done\n" and result.exit_code == 0
    await wait_gone(int((tmp_path / "child.pid").read_text()))


def test_local_environment_exposes_platform(env: LocalEnvironment) -> None:
    import platform

    assert env.platform == f"{platform.system()} {platform.release()}"


def test_link_bundled_tools_cleans_temp_on_replace_failure(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    def fail_replace(src: Path, dst: Path) -> None:
        raise OSError("replace failed")

    monkeypatch.setattr(os, "replace", fail_replace)
    target_dir = tmp_path / "bin"
    with pytest.raises(OSError, match="replace failed"):
        link_bundled_tools(target_dir)
    assert [p.name for p in target_dir.iterdir()] == []
