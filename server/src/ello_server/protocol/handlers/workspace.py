"""shell.run、fs.search 与 skill.list 的处理函数。"""

import os
from collections.abc import Iterable
from pathlib import Path

from ello_server.agent.skills import SkillList, list_skills
from ello_server.engine import ShellResult
from ello_server.environment import Environment, FileType

from ..connection import ProtocolConnection
from ..methods import CwdParams, FsSearchParams, FsSearchResult, ShellRunParams
from ._common import environment_at, open_session, resolve_cwd

FS_LIST_MAX_ENTRIES = 5000
FS_SEARCH_MAX_FILES = 50_000
FS_SEARCH_TIMEOUT = 5.0


async def shell_run(conn: ProtocolConnection, params: ShellRunParams) -> ShellResult:
    """在会话的执行环境中运行一条用户命令，按会话状态交付输出。"""
    active = await open_session(conn, params.session_id)
    return await active.run_shell(params.command, timeout=params.timeout)


async def skill_list(conn: ProtocolConnection, params: CwdParams) -> SkillList:
    """当前可用的 skill；没有执行目录时只列出用户级。"""
    context = conn.server.context
    if params.cwd is not None:
        cwd = resolve_cwd(conn, params.cwd)
    else:
        # 没有执行目录时在用户目录上构造执行环境：那里没有项目级 skill，结果只含用户级。
        cwd = context.default_cwd or context.ello_home
    async with environment_at(conn, cwd) as env:
        return await list_skills(env, context.user_dir)


async def fs_search(conn: ProtocolConnection, params: FsSearchParams) -> FsSearchResult:
    """`@file` 补全：列目录（query 为空、含 `/`、或为 `.`、`..`）或在执行目录下递归匹配。"""
    cwd = resolve_cwd(conn, params.cwd)
    async with environment_at(conn, cwd) as env:
        query = params.query
        if not query or "/" in query or query in (".", ".."):
            return await _list(conn, env, cwd, query, params.limit)
        if not _allowed(conn, cwd):
            return FsSearchResult(paths=[], truncated=False)
        return await _recursive(env, query, params.limit)


async def _list(conn: ProtocolConnection, env: Environment, cwd: Path, query: str, limit: int) -> FsSearchResult:
    if query in (".", ".."):
        query += "/"
    cut = query.rfind("/") + 1
    dir_part, name_part = query[:cut], query[cut:]
    base = Path(os.path.normpath(cwd / dir_part))
    if not _allowed(conn, base):
        return FsSearchResult(paths=[], truncated=False)
    try:
        entries = await env.files.list(base, depth=1)
    except (OSError, ValueError):
        return FsSearchResult(paths=[], truncated=False)
    truncated = len(entries) > FS_LIST_MAX_ENTRIES
    hidden = name_part.startswith(".")
    names = [
        (entry.name, entry.type == FileType.DIR)
        for entry in entries[:FS_LIST_MAX_ENTRIES]
        if entry.name != ".git" and (hidden or not entry.name.startswith("."))
    ]
    # 只在向上浏览时提供 `..`：`src/../` 这样的候选没有意义。
    upward = dir_part == "" or dir_part.endswith("../")
    if upward and base.parent != base and _allowed(conn, base.parent):
        names.append(("..", True))
    ranked = _rank(names, name_part)
    paths = [dir_part + name + ("/" if is_dir else "") for name, is_dir in ranked[:limit]]
    return FsSearchResult(paths=paths, truncated=truncated)


async def _recursive(env: Environment, query: str, limit: int) -> FsSearchResult:
    command = f"rg --files --hidden --glob '!.git' | head -n {FS_SEARCH_MAX_FILES + 1}"
    try:
        result = await env.commands.run(command, timeout=FS_SEARCH_TIMEOUT)
    except TimeoutError:
        return FsSearchResult(paths=[], truncated=True)
    files = result.stdout.splitlines()
    truncated = len(files) > FS_SEARCH_MAX_FILES
    files = files[:FS_SEARCH_MAX_FILES]
    candidates = set(files)
    for file in files:
        parts = file.split("/")[:-1]
        candidates.update("/".join(parts[: i + 1]) + "/" for i in range(len(parts)))
    needle = query.lower()
    name_hits: list[str] = []
    path_hits: list[str] = []
    fuzzy: list[str] = []
    for path in candidates:
        lowered = path.lower()
        name = lowered.rstrip("/").rsplit("/", 1)[-1]
        if needle in name:
            name_hits.append(path)
        elif needle in lowered:
            path_hits.append(path)
        elif _subsequence(needle, lowered):
            fuzzy.append(path)
    ordered = [p for group in (name_hits, path_hits, fuzzy) for p in sorted(group, key=lambda p: (len(p), p))]
    return FsSearchResult(paths=ordered[:limit], truncated=truncated)


def _rank(items: Iterable[tuple[str, bool]], needle: str) -> list[tuple[str, bool]]:
    """(名称, 是否目录) 按前缀、包含、子序列分三组（不区分大小写）；组内目录在前，再按字典序。"""
    needle = needle.lower()
    groups: tuple[list[tuple[str, bool]], ...] = ([], [], [])
    for item in items:
        name = item[0].lower()
        if name.startswith(needle):
            groups[0].append(item)
        elif needle in name:
            groups[1].append(item)
        elif _subsequence(needle, name):
            groups[2].append(item)
    return [item for group in groups for item in sorted(group, key=lambda i: (not i[1], i[0]))]


def _subsequence(needle: str, text: str) -> bool:
    chars = iter(text)
    return all(char in chars for char in needle)


def _allowed(conn: ProtocolConnection, path: Path) -> bool:
    """远端连接只能浏览 workspace 根（default_cwd）之内；因此位于根时不提供 `..`。"""
    root = conn.server.context.default_cwd
    if not conn.remote or root is None:
        return True
    return Path(os.path.realpath(path)).is_relative_to(os.path.realpath(root))
