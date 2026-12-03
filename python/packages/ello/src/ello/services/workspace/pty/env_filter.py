# pyright: strict
"""PTY 子进程环境变量凭据过滤器、工作目录安全边界校验、Shell 解析与 termios 初始化。"""

from __future__ import annotations

import contextlib
import fcntl
import os
import shutil
import struct
import termios
from collections.abc import Iterable, Mapping, Sequence
from pathlib import Path
from typing import cast

from ello.core.errors import HardBlockedL3Error
from ello.services.realtime import SecretRegistry
from ello.services.workspace.pty.models import PtyInvalidCwdError, PtyInvalidShellError

_LOGIN_CAPABLE_SHELLS: frozenset[str] = frozenset({"zsh", "bash", "sh", "fish", "ksh", "dash"})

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


def validate_cwd_sync(worktree_root: str | Path, requested_cwd: str | None) -> Path:
    """在工作线程中执行 realpath 解析与严格前缀包含校验，阻断 `../` 与符号链接逃逸。"""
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

    raw_candidate = Path(requested_cwd).expanduser()
    candidate = raw_candidate if raw_candidate.is_absolute() else (root_real / raw_candidate)
    target_real = Path(os.path.realpath(candidate))

    try:
        common = os.path.commonpath([str(root_real), str(target_real)])
    except ValueError as exc:
        raise HardBlockedL3Error(
            "Requested terminal cwd escapes worktree boundary.",
            details={"worktree_root": str(root_real), "requested_cwd": requested_cwd},
        ) from exc

    if common != str(root_real):
        raise HardBlockedL3Error(
            "Requested terminal cwd escapes worktree boundary via traversal or symlink.",
            details={"worktree_root": str(root_real), "requested_cwd": requested_cwd},
        )

    if not target_real.exists() or not target_real.is_dir():
        raise PtyInvalidCwdError(
            f"Requested terminal cwd does not exist or is not a directory: {requested_cwd}",
            details={"requested_cwd": requested_cwd},
        )
    return target_real


def resolve_shell_sync(requested_shell: str | None, config_default: str | None) -> str:
    """解析并校验待启动的 Shell 可执行路径。"""
    candidates: list[str] = []
    explicit = requested_shell is not None
    if requested_shell is not None:
        if not requested_shell.strip() or "\x00" in requested_shell:
            raise PtyInvalidShellError("Shell path must be non-empty and free of null bytes.")
        candidates.append(requested_shell.strip())
    else:
        if config_default:
            candidates.append(config_default.strip())
        env_shell = os.environ.get("SHELL", "").strip()
        if env_shell:
            candidates.append(env_shell)
        candidates.extend(["/bin/zsh", "/bin/bash", "/bin/sh"])

    for candidate in candidates:
        if "\x00" in candidate:
            continue
        found = shutil.which(candidate) if os.sep not in candidate else candidate
        if found and os.path.isfile(found) and os.access(found, os.X_OK):
            return os.path.realpath(found)
        if explicit:
            raise PtyInvalidShellError(
                f"Shell executable not found or not executable: {requested_shell}",
                details={"shell": requested_shell or ""},
            )
    raise PtyInvalidShellError("No usable POSIX shell executable found on host.")


def build_shell_argv(shell_path: str, args: Sequence[str] | None, *, login_shell: bool) -> list[str]:
    """构造 Shell 启动参数数组。"""
    if args is not None:
        for arg in args:
            if "\x00" in arg:
                raise PtyInvalidShellError("Shell arguments must not contain null bytes.")
        return [shell_path, *args]
    basename = os.path.basename(shell_path)
    if login_shell and basename in _LOGIN_CAPABLE_SHELLS:
        return [shell_path, "-l"]
    return [shell_path]


def configure_pty_termios(slave_fd: int, cols: int, rows: int) -> None:
    """为新分配的 PTY 从设备配置交互式 termios 属性与初始窗口尺寸。"""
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
    """子进程 preexec 钩子：在 start_new_session=True 建会话后将 stdin(fd 0) 设为控制终端。"""
    with contextlib.suppress(OSError):
        fcntl.ioctl(0, termios.TIOCSCTTY, 0)


__all__ = [
    "CredentialFilter",
    "attach_controlling_tty",
    "build_shell_argv",
    "configure_pty_termios",
    "resolve_shell_sync",
    "validate_cwd_sync",
]
