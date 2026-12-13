"""确定性工作区账本（WorkingLedger）：基于工具成功钩子、真实 git 状态与失败测试尾部断言维护工程事实。"""

import asyncio
import contextlib
import json
import os
from collections import deque
from collections.abc import Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import TYPE_CHECKING, Literal, cast

from loguru import logger

if TYPE_CHECKING:
    from ello_agent.tools import ToolRound

_MAX_RECENT_FAILURES = 3
_FAILURE_TAIL_LINES = 20
_GIT_CMD_TIMEOUT = 3.0
_MAX_DIFF_STAT_CHARS = 1_500

type PlanStatus = Literal["pending", "in_progress", "done", "blocked"]


@dataclass(frozen=True)
class PlanStep:
    """工作计划中的单条步骤。"""

    title: str
    status: PlanStatus = "pending"


@dataclass(frozen=True)
class FailedCommandRecord:
    """近期失败命令的精确命令、退出码与尾部断言摘录。"""

    command: str
    exit_code: int | None
    tail: str


class WorkingLedger:
    """机器维护的确定性工作区事实账本，压缩时强制注入 Checkpoint 以杜绝传话失真。"""

    def __init__(
        self,
        *,
        read_files: Sequence[str] = (),
        modified_files: Sequence[str] = (),
    ) -> None:
        self._read_files: list[str] = list(dict.fromkeys(read_files))
        self._modified_files: list[str] = list(dict.fromkeys(modified_files))
        self._recent_failures: deque[FailedCommandRecord] = deque(maxlen=_MAX_RECENT_FAILURES)
        self._plan: list[PlanStep] = []
        self._git_diff_stat: str = ""
        self._git_head_sha: str | None = None

    @property
    def read_files(self) -> tuple[str, ...]:
        """已成功读取且未在修改清单中的文件路径。"""
        modified = set(self._modified_files)
        return tuple(path for path in self._read_files if path not in modified)

    @property
    def modified_files(self) -> tuple[str, ...]:
        """真实已修改的文件路径清单。"""
        return tuple(self._modified_files)

    @property
    def git_head_sha(self) -> str | None:
        """最近一次刷新采集到的 git HEAD 短哈希。"""
        return self._git_head_sha

    @property
    def recent_failures(self) -> tuple[FailedCommandRecord, ...]:
        """最近最多 3 条失败命令记录。"""
        return tuple(self._recent_failures)

    @property
    def plan(self) -> tuple[PlanStep, ...]:
        """当前步骤计划清单。"""
        return tuple(self._plan)

    def update_plan(self, steps: Sequence[PlanStep]) -> None:
        """整体替换当前步骤计划。"""
        self._plan = list(steps)

    def record_tool_round(self, tool_round: "ToolRound", *, cwd: Path | None = None) -> None:
        """根据本轮工具真实执行结果更新账本：只认成功的 edit/write/read，并摘录失败 bash 尾部。"""
        for call, result in zip(tool_round.calls, tool_round.results(), strict=True):
            args = _parse_args(call.arguments)
            if call.name in ("edit", "write") and result.outcome == "success":
                if isinstance(path := args.get("file_path"), str):
                    shown = _display_path(path, cwd)
                    if shown not in self._modified_files:
                        self._modified_files.append(shown)
            elif call.name == "read" and result.outcome == "success":
                if isinstance(path := args.get("file_path"), str):
                    shown = _display_path(path, cwd)
                    if shown not in self._read_files:
                        self._read_files.append(shown)
            elif call.name == "bash":
                exit_code = _extract_exit_code(result.metadata)
                failed = result.outcome == "failed" or (exit_code is not None and exit_code != 0)
                if failed:
                    cmd = str(args.get("command", "")).strip()
                    tail = _tail_lines(result.text, _FAILURE_TAIL_LINES)
                    self._recent_failures.append(FailedCommandRecord(command=cmd, exit_code=exit_code, tail=tail))

    async def refresh_git(self, cwd: Path | None) -> None:
        """用真实 `git status --porcelain` 与 `git diff --stat` 对齐修改清单并采集 HEAD SHA。"""
        if cwd is None or not await asyncio.to_thread(cwd.is_dir):
            return
        status_out = await _run_git(cwd, "status", "--porcelain")
        if status_out is None:
            return
        git_modified = _parse_git_porcelain(status_out)
        self._modified_files = git_modified
        diff_stat = await _run_git(cwd, "diff", "--stat")
        if diff_stat is not None:
            text = diff_stat.strip()
            self._git_diff_stat = text[:_MAX_DIFF_STAT_CHARS]
        head_sha = await _run_git(cwd, "rev-parse", "--short", "HEAD")
        if head_sha is not None and head_sha.strip():
            self._git_head_sha = head_sha.strip()

    def render(self) -> str:
        """渲染确定性 `<working-ledger>` 区块（严格控制体积 <1.5k tokens）。"""
        sections: list[str] = ["## Working Ledger (Deterministic Workspace State)"]
        if self._git_head_sha:
            sections.append(f"Git HEAD: `{self._git_head_sha}`")
        if self._plan:
            sections.append("\n".join(["### Current Plan", *(f"- [{s.status}] {s.title}" for s in self._plan)]))
        if self._modified_files:
            sections.append("\n".join(["### Modified Files", *(f"- {path}" for path in self._modified_files)]))
        if self._git_diff_stat:
            sections.append(f"### Git Diff Stat\n```\n{self._git_diff_stat}\n```")
        if self._recent_failures:
            sections.append(self._render_failures())
        if read_section := self._render_read_files():
            sections.append(read_section)
        return "\n\n".join(sections)

    def _render_failures(self) -> str:
        lines = ["### Recent Failed Commands"]
        for failure in self._recent_failures:
            code_str = f"exit={failure.exit_code}" if failure.exit_code is not None else "failed"
            lines.append(f"- `{failure.command}` ({code_str}):")
            if failure.tail:
                lines.append(f"```\n{failure.tail}\n```")
        return "\n".join(lines)

    def _render_read_files(self) -> str:
        read_only = self.read_files
        if not read_only:
            return ""
        lines = ["### Read Files", *(f"- {path}" for path in read_only[:30])]
        if len(read_only) > 30:
            lines.append(f"- ... (+{len(read_only) - 30} more)")
        return "\n".join(lines)


def _parse_args(raw: str) -> dict[str, object]:
    try:
        parsed: object = json.loads(raw or "{}")
    except ValueError:
        return {}
    if isinstance(parsed, dict):
        return cast(dict[str, object], parsed)
    return {}


def _extract_exit_code(metadata: object) -> int | None:
    if isinstance(metadata, dict):
        meta_dict = cast(dict[str, object], metadata)
        code = meta_dict.get("exit_code")
        if isinstance(code, int):
            return code
    return None


def _tail_lines(text: str, count: int) -> str:
    lines = text.strip().splitlines()
    return "\n".join(lines[-count:]) if lines else ""


def _display_path(path: str, cwd: Path | None) -> str:
    if cwd is None:
        return path
    absolute = Path(os.path.normpath(cwd / path))
    return str(absolute.relative_to(cwd)) if absolute.is_relative_to(cwd) else str(absolute)


def _parse_git_porcelain(output: str) -> list[str]:
    files: list[str] = []
    for raw_line in output.splitlines():
        if len(raw_line) < 4:
            continue
        entry = raw_line[3:].strip()
        if " -> " in entry:
            entry = entry.split(" -> ", 1)[1].strip()
        entry = entry.strip('"')
        if entry and entry not in files:
            files.append(entry)
    return files


async def _run_git(cwd: Path, *args: str) -> str | None:
    import shutil

    proc: asyncio.subprocess.Process | None = None
    git_bin = shutil.which("git") or "git"
    try:
        proc = await asyncio.create_subprocess_exec(
            git_bin,
            *args,
            cwd=cwd,
            stdin=asyncio.subprocess.DEVNULL,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.PIPE,
        )
        stdout, _ = await asyncio.wait_for(proc.communicate(), timeout=_GIT_CMD_TIMEOUT)
    except TimeoutError:
        if proc is not None and proc.returncode is None:
            with contextlib.suppress(ProcessLookupError):
                proc.kill()
            with contextlib.suppress(BaseException):
                await proc.wait()
        logger.debug("WorkingLedger git {} timed out in {}", " ".join(args), cwd)
        return None
    except OSError as exc:
        logger.debug("WorkingLedger git {} failed in {}: {}", " ".join(args), cwd, exc)
        return None
    if proc.returncode != 0:
        return None
    return stdout.decode("utf-8", errors="replace")
