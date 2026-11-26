"""glob 与 grep 共用的 ripgrep 执行和结果解析。

rg 在搜索根目录下运行，使 `--glob` 相对搜索根目录匹配；输出路径由工具还原并按通用约定显示。
"""

import base64
import os
import shlex
from collections.abc import Callable
from dataclasses import dataclass
from pathlib import Path

from ello_agent.environment import CommandResult, Environment, FileType
from ello_agent.errors import ToolError, ToolTimeoutError

from ._fs import display_path, file_errors, resolve

SEARCH_TIMEOUT = 20
_STDERR_BYTES = 16_384
# 放在用户 glob 之后：rg 中后出现的 --glob 优先。
EXCLUDE_VCS = ("--glob", "!.git", "--glob", "!.hg", "--glob", "!.svn", "--glob", "!.jj")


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
    if info.type == FileType.DIR or (info.type == FileType.SYMLINK and directory):
        return SearchRoot(absolute, ".")
    if directory:
        raise ToolError(f"Not a directory: {display}")
    return SearchRoot(absolute.parent, absolute.name)


async def run_rg(env: Environment, root: SearchRoot, args: list[str], on_line: Callable[[str], None]) -> CommandResult:
    """运行 rg，stdout 逐行交给 `on_line`；返回的结果只保留 stderr 与退出码。

    Raises:
        ToolTimeoutError: 超过 SEARCH_TIMEOUT。
        ToolError: rg 无法启动或不存在。
    """
    buffer = ""

    def feed(text: str) -> None:
        nonlocal buffer
        *lines, buffer = (buffer + text).split("\n")
        for line in lines:
            on_line(line)

    try:
        result = await env.commands.run(
            shlex.join(["rg", *args, "--", root.target]),
            cwd=root.cwd,
            timeout=SEARCH_TIMEOUT,
            max_output_bytes=_STDERR_BYTES,
            on_stdout=feed,
        )
    except TimeoutError:
        raise ToolTimeoutError(f"Search timed out after {SEARCH_TIMEOUT}s. Narrow the path.") from None
    except OSError as exc:
        raise ToolError(f"Cannot run ripgrep: {exc.strerror or exc}") from None
    if buffer:
        on_line(buffer)
    if result.exit_code == 127:
        raise ToolError("ripgrep (rg) is not available in this environment")
    return result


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
