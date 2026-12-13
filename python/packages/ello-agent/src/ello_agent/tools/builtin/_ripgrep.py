"""glob 与 grep 共用的 ripgrep 执行和结果解析。

rg 在搜索根目录下运行，使 `--glob` 相对搜索根目录匹配；输出路径由工具还原并按通用约定显示。
"""

import asyncio
import base64
import contextlib
import os
from collections.abc import Callable
from dataclasses import dataclass
from pathlib import Path

from loguru import logger

from ello_agent.environment import CommandResult, Environment, FileType
from ello_agent.errors import ToolError, ToolTimeoutError

from ._fs import display_path, file_errors, resolve

SEARCH_TIMEOUT = 20
_STDERR_BYTES = 16_384
# 放在用户 glob 之后：rg 中后出现的 --glob 优先。
EXCLUDE_VCS = (
    "--glob",
    "!.git",
    "--glob",
    "!.hg",
    "--glob",
    "!.svn",
    "--glob",
    "!.jj",
    "--glob",
    "!node_modules/**",
    "--glob",
    "!.venv/**",
    "--glob",
    "!.tox/**",
    "--glob",
    "!__pycache__/**",
    "--glob",
    "!.pytest_cache/**",
    "--glob",
    "!.mypy_cache/**",
    "--glob",
    "!dist/**",
    "--glob",
    "!build/**",
)


@dataclass(frozen=True)
class SearchRoot:
    """rg 的运行目录与搜索目标（`.` 或文件名）。"""

    cwd: Path
    target: str

    def absolute(self, printed: str) -> Path:
        """rg 输出的路径对应的绝对路径。"""
        return Path(os.path.normpath(self.cwd / printed))


async def search_root(env: Environment, path: str | None, *, directory: bool) -> SearchRoot:
    """解析搜索路径；`directory` 为真时要求是目录，否则也接受单个文件。

    Raises:
        ToolError: 路径不存在，或要求目录时给出了文件。
    """
    absolute = resolve(env, path or ".")
    display = display_path(absolute, env.cwd)
    with file_errors(display):
        info = await env.files.get_info(absolute)
    is_dir = info.type == FileType.DIR
    if info.type == FileType.SYMLINK:
        try:
            await env.files.list(absolute, depth=1)
            is_dir = True
        except NotADirectoryError:
            is_dir = False
        except FileNotFoundError as exc:
            raise ToolError(f"File not found: {display}") from exc
    if is_dir:
        return SearchRoot(absolute, ".")
    if directory:
        raise ToolError(f"Not a directory: {display}")
    return SearchRoot(absolute.parent, absolute.name)


async def run_rg(
    env: Environment,
    root: SearchRoot,
    args: list[str],
    on_line: Callable[[str], None],
    *,
    should_stop: Callable[[], bool] | None = None,
) -> CommandResult:
    """运行 rg，stdout 逐行交给 `on_line`；`should_stop` 返回真时提前终止 `rg` 子进程。

    Raises:
        ToolTimeoutError: 超过 SEARCH_TIMEOUT。
        ToolError: rg 无法启动、不存在或异常退出。
    """
    buffer = ""
    stopped_early = False
    run_task: asyncio.Task[CommandResult] | None = None

    def feed(text: str) -> None:
        nonlocal buffer, stopped_early
        if stopped_early:
            return
        *lines, buffer = (buffer + text).split("\n")
        for line in lines:
            on_line(line.rstrip("\r"))
            if should_stop is not None and should_stop():
                stopped_early = True
                if run_task is not None and not run_task.done():
                    run_task.cancel()
                return

    run_task = asyncio.create_task(
        env.commands.run(
            ["rg", *args, "--", root.target],
            cwd=root.cwd,
            timeout=SEARCH_TIMEOUT,
            max_output_bytes=_STDERR_BYTES,
            on_stdout=feed,
        )
    )
    result = await _await_rg_task(run_task, root=root, stopped_early=lambda: stopped_early)
    if buffer and not stopped_early:
        on_line(buffer.rstrip("\r"))
    _check_rg_exit(result)
    return result


async def _await_rg_task(
    run_task: asyncio.Task[CommandResult],
    *,
    root: SearchRoot,
    stopped_early: Callable[[], bool],
) -> CommandResult:
    try:
        return await run_task
    except asyncio.CancelledError:
        current = asyncio.current_task()
        if not stopped_early() or (current is not None and current.cancelling() > 0):
            raise
        with contextlib.suppress(BaseException):
            await run_task
        return CommandResult(stdout="", stderr="", exit_code=0)
    except TimeoutError as exc:
        logger.warning("ripgrep timed out after {}s in {}", SEARCH_TIMEOUT, root.cwd)
        raise ToolTimeoutError(f"Search timed out after {SEARCH_TIMEOUT}s. Narrow the path.") from exc
    except FileNotFoundError as exc:
        logger.warning("ripgrep (rg) not found in PATH for {}", root.cwd)
        raise ToolError("ripgrep (rg) is not available in this environment") from exc
    except OSError as exc:
        logger.warning("Failed to start ripgrep in {}: {}", root.cwd, exc)
        raise ToolError(f"Cannot run ripgrep: {exc.strerror or exc}") from exc


def _check_rg_exit(result: CommandResult) -> None:
    if result.exit_code == 127:
        raise ToolError("ripgrep (rg) is not available in this environment")
    if result.exit_code not in (0, 1, 2):
        detail = next((line for line in result.stderr.splitlines() if line.strip()), "")
        logger.warning("ripgrep exited abnormally with code={} stderr={}", result.exit_code, detail)
        message = f"ripgrep failed with exit code {result.exit_code}"
        raise ToolError(f"{message}: {detail}" if detail else message)


def stderr_note(result: CommandResult, found: bool) -> str | None:
    """退出码 2：没有结果时是错误，有结果时返回 stderr 第一行作为提示。

    Raises:
        ToolError: 退出码 2 且没有结果（例如正则或 glob 语法错误）。
    """
    if result.exit_code != 2:
        return None
    first = next((line for line in result.stderr.splitlines() if line.strip()), "ripgrep failed")
    if not found:
        raise ToolError(first)
    return first


def split_globs(value: str) -> list[str]:
    """按逗号或空白拆分多个 glob；花括号内不拆分。"""
    globs: list[str] = []
    current, depth = "", 0
    for char in value:
        if char == "{":
            depth += 1
        elif char == "}" and depth:
            depth -= 1
        elif depth == 0 and (char == "," or char.isspace()):
            if current:
                globs.append(current)
            current = ""
            continue
        current += char
    if current:
        globs.append(current)
    return globs


def rg_text(value: dict[str, str]) -> str:
    """rg JSON 中的文本字段；非 UTF-8 的路径或内容以 base64 的 `bytes` 字段给出。"""
    if "text" in value:
        return value["text"]
    return base64.b64decode(value["bytes"]).decode("utf-8", errors="replace")
