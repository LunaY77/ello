# pyright: strict
"""PTY 子进程环境变量凭据过滤器、工作目录安全边界校验、Shell 解析与 termios 初始化。"""

from __future__ import annotations

import base64
import contextlib
import os
import shutil
import struct
import sys
from collections.abc import Iterable, Mapping, Sequence
from pathlib import Path
from typing import cast

from ello.core.errors import HardBlockedL3Error
from ello.services.realtime import SecretRegistry
from ello.services.workspace._paths import (
    has_ntfs_ads_syntax,
    is_stat_symlink_or_reparse,
    is_windows_drive_relative_path,
    is_windows_root_relative_path,
    is_within_roots,
    strip_windows_extended_prefix,
)
from ello.services.workspace.pty.models import PtyInvalidCwdError, PtyInvalidShellError

_LOGIN_CAPABLE_SHELLS: frozenset[str] = frozenset({"zsh", "bash", "sh", "fish", "ksh", "dash"})
_WINDOWS_POWERSHELL_NAMES: frozenset[str] = frozenset({"pwsh.exe", "powershell.exe", "pwsh", "powershell"})
_WINDOWS_CMD_NAMES: frozenset[str] = frozenset({"cmd.exe", "cmd"})
_WINDOWS_NON_LOGIN_SHELLS: frozenset[str] = _WINDOWS_POWERSHELL_NAMES | _WINDOWS_CMD_NAMES

_EXACT_BLOCKED_ENV_NAMES: frozenset[str] = frozenset(
    {
        "ELLO_API_TOKEN",
        "ELLO_AUTH_TOKEN",
        "ELLO_SERVER_TOKEN",
        "ELLO_TOKEN",
        "ELLO_BRIDGE_TOKEN",
        "ELLO_BRIDGE_URL",
        "ELLO_RUN_TOKEN",
        "ELLO_SECRET",
        "ELLO_SECRET_KEY",
        "ELLO_ENCRYPTION_KEY",
        "ELLO_MASTER_KEY",
        "ELLO_KEYRING_SECRET",
        "ELLO_STREAM_TICKET_SECRET",
        "ELLO_RUN_ID",
        "ELLO_SESSION_ID",
        "ELLO_BOT_ID",
        "ELLO_DISPATCH_ID",
        "LARK_APP_SECRET",
        "LARK_ENCRYPT_KEY",
        "LARK_VERIFICATION_TOKEN",
        "LARK_APP_TOKEN",
        "ONEBOT_ACCESS_TOKEN",
        "QQ_ONEBOT_TOKEN",
        "QQ_ACCESS_TOKEN",
        "CONNECTOR_SECRET",
        "CONNECTOR_TOKEN",
    }
)

_SCOPED_SECRET_PREFIXES: tuple[str, ...] = (
    "ELLO_",
    "LARK_",
    "ONEBOT_",
    "QQ_ONEBOT_",
    "CONNECTOR_",
)

_CONNECTOR_SECRET_SUFFIXES: tuple[str, ...] = (
    "_APP_SECRET",
    "_APP_TOKEN",
    "_ENCRYPT_KEY",
    "_VERIFICATION_TOKEN",
    "_TENANT_ACCESS_TOKEN",
)

_SENSITIVE_NAME_TOKENS: tuple[str, ...] = (
    "TOKEN",
    "SECRET",
    "KEY",
    "PASSWORD",
    "PASSWD",
    "CREDENTIAL",
    "AUTH",
    "COOKIE",
    "SIGNING",
    "PRIVATE",
)


class CredentialFilter:
    """PTY 子进程环境变量凭据过滤器：剥离 Ello 服务端认证 Token 与连接器密钥。"""

    def __init__(
        self,
        *,
        secret_registry: SecretRegistry | None = None,
        extra_blocked_names: Iterable[str] = (),
        extra_blocked_prefixes: Iterable[str] = (),
        extra_blocked_values: Iterable[str] = (),
        min_value_length: int = 4,
    ) -> None:
        if min_value_length < 1:
            raise ValueError("min_value_length must be >= 1")
        self._secret_registry = secret_registry
        self._blocked_names = _EXACT_BLOCKED_ENV_NAMES | frozenset(
            name.strip().upper() for name in extra_blocked_names if name.strip()
        )
        self._blocked_prefixes = tuple(
            dict.fromkeys(
                [
                    *_SCOPED_SECRET_PREFIXES,
                    *(prefix.strip().upper() for prefix in extra_blocked_prefixes if prefix.strip()),
                ]
            )
        )
        self._extra_blocked_values = tuple(val for val in extra_blocked_values if len(val) >= min_value_length)
        self._min_value_length = min_value_length

    def _collect_blocked_values(self) -> tuple[str, ...]:
        registered: tuple[str, ...] = ()
        if self._secret_registry is not None:
            registered = tuple(val for val in self._secret_registry.get_secrets() if len(val) >= self._min_value_length)
        if not registered:
            return self._extra_blocked_values
        if not self._extra_blocked_values:
            return registered
        return (*registered, *self._extra_blocked_values)

    def is_blocked_name(self, key: str) -> bool:
        """判断指定环境变量名是否属于应剥离的 Ello 服务端凭据或连接器密钥。"""
        upper = key.strip().upper()
        if not upper:
            return True
        if upper in self._blocked_names or upper.endswith(_CONNECTOR_SECRET_SUFFIXES):
            return True
        if any(upper.startswith(prefix) for prefix in self._blocked_prefixes):
            return any(marker in upper for marker in _SENSITIVE_NAME_TOKENS)
        return False

    def _is_safe_pair(self, key: str, value: str, blocked_values: tuple[str, ...]) -> bool:
        if "\x00" in key or "\x00" in value:
            return False
        if self.is_blocked_name(key):
            return False
        return not any(secret in value for secret in blocked_values)

    def sanitize_env(
        self,
        base_env: Mapping[str, str] | None = None,
        *,
        overrides: Mapping[str, str] | None = None,
        cwd: str | None = None,
        term: str = "xterm-256color",
    ) -> dict[str, str]:
        """构造剥离全部敏感凭据后的全新子进程环境变量字典（绝不修改原字典）。"""
        source: Mapping[str, str] = os.environ if base_env is None else base_env
        blocked_values = self._collect_blocked_values()
        cleaned: dict[str, str] = {
            key: value for key, value in source.items() if self._is_safe_pair(key, value, blocked_values)
        }
        if overrides is not None:
            cleaned.update(
                {key: value for key, value in overrides.items() if self._is_safe_pair(key, value, blocked_values)}
            )

        cleaned.pop("SHLVL", None)
        cleaned.setdefault("TERM", term)
        cleaned.setdefault("COLORTERM", "truecolor")
        if "LANG" not in cleaned and "LC_ALL" not in cleaned:
            cleaned["LANG"] = "en_US.UTF-8"
        if cwd is not None:
            cleaned["PWD"] = cwd
        return cleaned


def _assert_inside_worktree_root(root_real: Path, candidate_real: Path, requested_cwd: str) -> None:
    root_norm = os.path.normcase(strip_windows_extended_prefix(str(root_real)))
    target_norm = os.path.normcase(strip_windows_extended_prefix(str(candidate_real)))
    try:
        common = os.path.commonpath([root_norm, target_norm])
    except ValueError as exc:
        raise HardBlockedL3Error(
            "Requested terminal cwd escapes worktree boundary.",
            details={"worktree_root": str(root_real), "requested_cwd": requested_cwd},
        ) from exc
    if common != root_norm:
        raise HardBlockedL3Error(
            "Requested terminal cwd escapes worktree boundary via traversal or symlink.",
            details={"worktree_root": str(root_real), "requested_cwd": requested_cwd},
        )


def _assert_cwd_syntax_safe(requested_cwd: str) -> None:
    """触盘前阻断 Windows 驱动器相对路径、无盘符根相对路径与 NTFS 备用数据流（ADS）语法。"""
    if (
        is_windows_drive_relative_path(requested_cwd)
        or is_windows_root_relative_path(requested_cwd)
        or has_ntfs_ads_syntax(requested_cwd)
    ):
        raise HardBlockedL3Error(
            "Requested terminal cwd uses forbidden drive-relative, root-relative, or NTFS ADS syntax.",
            details={"requested_cwd": requested_cwd},
        )


def _step_checked_cwd_segment(
    cursor: Path,
    segment: str,
    root_real: Path,
    requested_cwd: str,
    *,
    enforce_boundary: bool,
) -> Path:
    """单步推进 cwd 路径段，在词法折叠前先用 `os.lstat` 检查 symlink / NTFS Junction。"""
    if segment == "..":
        if not enforce_boundary:
            raise HardBlockedL3Error(
                "Requested terminal cwd attempts parent traversal outside worktree root.",
                details={"worktree_root": str(root_real), "requested_cwd": requested_cwd},
            )
        parent_real = Path(os.path.realpath(cursor.parent))
        _assert_inside_worktree_root(root_real, parent_real, requested_cwd)
        return parent_real

    step_path = cursor / segment
    try:
        st = os.lstat(step_path)
    except OSError:
        if enforce_boundary:
            _assert_inside_worktree_root(root_real, step_path, requested_cwd)
        return step_path

    if is_stat_symlink_or_reparse(st):
        resolved = Path(os.path.realpath(step_path))
        if enforce_boundary:
            _assert_inside_worktree_root(root_real, resolved, requested_cwd)
            if not resolved.exists():
                raise HardBlockedL3Error(
                    "Requested terminal cwd traverses a dangling symlink or reparse point.",
                    details={"worktree_root": str(root_real), "requested_cwd": requested_cwd},
                )
        return resolved

    if enforce_boundary:
        _assert_inside_worktree_root(root_real, step_path, requested_cwd)
    return step_path


def _walk_relative_cwd_sync(root_real: Path, requested_cwd: str) -> Path:
    """逐段 `lstat` 校验并解引用相对路径，阻断 `escape_junc\\..` 词法折叠绕过边界检查。"""
    cursor = root_real
    for segment in requested_cwd.replace("\\", "/").split("/"):
        if not segment or segment == ".":
            continue
        cursor = _step_checked_cwd_segment(cursor, segment, root_real, requested_cwd, enforce_boundary=True)
    target_real = Path(os.path.realpath(cursor))
    _assert_inside_worktree_root(root_real, target_real, requested_cwd)
    return target_real


def _walk_absolute_cwd_sync(root_real: Path, cleaned_abs: str, requested_cwd: str) -> Path:
    """逐段校验绝对路径（不预先词法折叠 `..`），兼容系统根目录别名（如 `/var` -> `/private/var`）。"""
    candidate = Path(cleaned_abs)
    anchor = candidate.anchor
    tail = cleaned_abs[len(anchor) :]
    cursor = Path(anchor)
    root_str = str(root_real)
    entered_root = is_within_roots(os.path.realpath(cursor), (root_str,))
    for segment in tail.replace("\\", "/").split("/"):
        if not segment or segment == ".":
            continue
        cursor = _step_checked_cwd_segment(cursor, segment, root_real, requested_cwd, enforce_boundary=entered_root)
        if not entered_root and is_within_roots(os.path.realpath(cursor), (root_str,)):
            entered_root = True
    target_real = Path(os.path.realpath(cursor))
    _assert_inside_worktree_root(root_real, target_real, requested_cwd)
    return target_real


def validate_cwd_sync(worktree_root: str | Path, requested_cwd: str | None) -> Path:
    """在工作线程中执行逐段 reparse point / realpath 校验，阻断 `../`、驱动器相对路径、ADS 与 Junction 逃逸。"""
    root_text = str(worktree_root)
    if not root_text or "\x00" in root_text:
        raise PtyInvalidCwdError("Worktree root path is empty or contains null bytes.")

    root_real = Path(os.path.realpath(root_text))
    if not root_real.exists() or not root_real.is_dir():
        raise PtyInvalidCwdError(
            f"Worktree directory does not exist: {root_real}",
            details={"worktree_root": str(root_real)},
        )

    if requested_cwd is None or not requested_cwd.strip():
        return root_real
    if "\x00" in requested_cwd:
        raise PtyInvalidCwdError("Requested cwd contains null bytes.")

    stripped_cwd = requested_cwd.strip()
    _assert_cwd_syntax_safe(stripped_cwd)

    expanded = os.path.expanduser(strip_windows_extended_prefix(stripped_cwd))
    _assert_cwd_syntax_safe(expanded)

    if Path(expanded).is_absolute():
        target_real = _walk_absolute_cwd_sync(root_real, expanded, requested_cwd)
    else:
        target_real = _walk_relative_cwd_sync(root_real, expanded)

    if not target_real.exists() or not target_real.is_dir():
        raise PtyInvalidCwdError(
            f"Requested terminal cwd does not exist or is not a directory: {requested_cwd}",
            details={"requested_cwd": requested_cwd},
        )
    return target_real


def _default_shell_candidates(config_default: str | None) -> list[str]:
    """按宿主操作系统生成默认 Shell 探测优先级列表。"""
    candidates: list[str] = []
    if config_default and config_default.strip():
        candidates.append(config_default.strip())

    if sys.platform == "win32":
        # Windows 优先探测 PowerShell 7 -> Windows PowerShell 5.1 -> COMSPEC/cmd.exe
        candidates.extend(["pwsh.exe", "powershell.exe"])
        comspec = os.environ.get("COMSPEC", "").strip()
        if comspec:
            candidates.append(comspec)
        candidates.append("cmd.exe")
        return list(dict.fromkeys(candidates))

    env_shell = os.environ.get("SHELL", "").strip()
    if env_shell:
        candidates.append(env_shell)
    candidates.extend(["/bin/zsh", "/bin/bash", "/bin/sh"])
    return list(dict.fromkeys(candidates))


def _has_path_separator(candidate: str) -> bool:
    return "/" in candidate or "\\" in candidate


def _locate_executable(candidate: str) -> str | None:
    if "\x00" in candidate:
        return None
    if _has_path_separator(candidate):
        if os.path.isfile(candidate) and (sys.platform == "win32" or os.access(candidate, os.X_OK)):
            return os.path.realpath(candidate)
        return None
    found = shutil.which(candidate)
    if found and os.path.isfile(found) and (sys.platform == "win32" or os.access(found, os.X_OK)):
        return os.path.realpath(found)
    return None


def resolve_shell_sync(requested_shell: str | None, config_default: str | None) -> str:
    """解析并校验待启动的跨平台 Shell 可执行路径（POSIX 与 Windows 自动探测）。"""
    if requested_shell is not None:
        trimmed = requested_shell.strip()
        if not trimmed or "\x00" in trimmed:
            raise PtyInvalidShellError("Shell path must be non-empty and free of null bytes.")
        found = _locate_executable(trimmed)
        if found is None:
            raise PtyInvalidShellError(
                f"Shell executable not found or not executable: {requested_shell}",
                details={"shell": requested_shell},
            )
        return found

    for candidate in _default_shell_candidates(config_default):
        found = _locate_executable(candidate)
        if found is not None:
            return found

    hint = "Windows" if sys.platform == "win32" else "POSIX"
    raise PtyInvalidShellError(f"No usable {hint} shell executable found on host.")


def _shell_basename(shell_path: str) -> str:
    """提取跨平台 Shell 可执行文件名（兼容在 POSIX 上解析 Windows 反斜杠路径）。"""
    return shell_path.replace("\\", "/").rsplit("/", 1)[-1]


def build_shell_argv(shell_path: str, args: Sequence[str] | None, *, login_shell: bool) -> list[str]:
    """构造 Shell 启动参数数组（Windows Shell 不追加 POSIX `-l` 登录标志）。"""
    if args is not None:
        for arg in args:
            if "\x00" in arg:
                raise PtyInvalidShellError("Shell arguments must not contain null bytes.")
        return [shell_path, *args]
    basename = _shell_basename(shell_path)
    lower_name = basename.lower()
    if sys.platform == "win32" or lower_name in _WINDOWS_NON_LOGIN_SHELLS or lower_name.endswith(".exe"):
        return [shell_path]
    if login_shell and basename in _LOGIN_CAPABLE_SHELLS:
        return [shell_path, "-l"]
    return [shell_path]


def build_shell_command_args(shell_path: str, command: str) -> list[str]:
    """按目标 Shell 类型构造非交互式单条命令执行参数，规避 Windows 引号转义差异。"""
    lower_name = _shell_basename(shell_path).lower()
    if lower_name in _WINDOWS_POWERSHELL_NAMES:
        # 使用 UTF-16LE Base64 -EncodedCommand 规避复杂单双引号转义；
        # 同时核查 $LASTEXITCODE（原生可执行文件退出码）与 $?（PowerShell cmdlet 报错状态），
        # 避免先执行 `cmd /c exit 0` 后紧跟失败 cmdlet 时误返回 0。
        script = (
            "$global:LASTEXITCODE = 0\n"
            f"{command}\n"
            "$__ello_ok = $?\n"
            "$__ello_code = $LASTEXITCODE\n"
            "if ($null -ne $__ello_code -and $__ello_code -ne 0) { exit $__ello_code }\n"
            "if (-not $__ello_ok) { exit 1 }\n"
            "exit 0"
        )
        encoded = base64.b64encode(script.encode("utf-16-le")).decode("ascii")
        return ["-NoLogo", "-NoProfile", "-EncodedCommand", encoded]
    if lower_name in _WINDOWS_CMD_NAMES:
        return ["/d", "/c", command]
    return ["-c", command]


def configure_pty_termios(slave_fd: int, cols: int, rows: int) -> None:
    """为新分配的 POSIX PTY 从设备配置交互式 termios 属性与初始窗口尺寸（Windows 下为空操作）。"""
    if sys.platform == "win32":
        return
    import fcntl
    import termios

    with contextlib.suppress(termios.error, OSError):
        raw_attrs = cast(list[object], termios.tcgetattr(slave_fd))
        iflag = cast(int, raw_attrs[0]) | termios.ICRNL
        iutf8 = getattr(termios, "IUTF8", 0)
        if isinstance(iutf8, int) and iutf8:
            iflag |= iutf8
        oflag = cast(int, raw_attrs[1]) | termios.OPOST | termios.ONLCR
        lflag = cast(int, raw_attrs[3]) | termios.ICANON | termios.ECHO | termios.ECHOE | termios.ECHOK | termios.ISIG
        raw_attrs[0] = iflag
        raw_attrs[1] = oflag
        raw_attrs[3] = lflag
        termios.tcsetattr(slave_fd, termios.TCSANOW, cast(list[int | list[bytes | int]], raw_attrs))

    winsize = struct.pack("HHHH", rows, cols, 0, 0)
    fcntl.ioctl(slave_fd, termios.TIOCSWINSZ, winsize)


def attach_controlling_tty() -> None:
    """POSIX 子进程 preexec 钩子：建会话后将 stdin(fd 0) 设为控制终端（Windows 下为空操作）。"""
    if sys.platform == "win32":
        return
    import fcntl
    import termios

    with contextlib.suppress(OSError):
        fcntl.ioctl(0, termios.TIOCSCTTY, 0)


__all__ = [
    "CredentialFilter",
    "attach_controlling_tty",
    "build_shell_argv",
    "build_shell_command_args",
    "configure_pty_termios",
    "resolve_shell_sync",
    "validate_cwd_sync",
]
