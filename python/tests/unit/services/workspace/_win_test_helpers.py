# pyright: strict
"""跨平台工作区测试辅助原语（兼容无 Developer Mode 的 Windows NTFS Directory Junction 与软链探测）。"""

from __future__ import annotations

import os
import subprocess
import sys
from pathlib import Path

_WINERROR_PRIVILEGE_NOT_HELD = 1314
_CREATE_NO_WINDOW: int = int(getattr(subprocess, "CREATE_NO_WINDOW", 0x08000000))


def create_dir_link_or_junction(link: Path, target: Path) -> None:
    """创建目录符号链接；在无 `SeCreateSymbolicLinkPrivilege` 的 Windows 上回退为真实 NTFS Directory Junction。"""
    try:
        os.symlink(target, link, target_is_directory=True)
    except OSError as exc:
        if sys.platform != "win32" or getattr(exc, "winerror", None) != _WINERROR_PRIVILEGE_NOT_HELD:
            raise
        target.mkdir(parents=True, exist_ok=True)
        comspec = os.environ.get("COMSPEC", "cmd.exe")
        res = subprocess.run(  # noqa: S603 — 测试夹具仅调用系统 cmd mklink /J 创建本地目录联接
            [comspec, "/d", "/c", "mklink", "/J", str(link), str(target)],
            capture_output=True,
            text=True,
            check=False,
            creationflags=_CREATE_NO_WINDOW,
        )
        if res.returncode != 0:
            raise OSError(f"mklink /J failed ({res.returncode}): {res.stdout} {res.stderr}") from exc


def try_create_file_symlink(link: Path, target: Path) -> bool:
    """尝试创建文件符号链接；Windows 无特权（WinError 1314）时返回 False，其余平台/错误原样抛出。"""
    try:
        os.symlink(target, link)
    except OSError as exc:
        if sys.platform == "win32" and getattr(exc, "winerror", None) == _WINERROR_PRIVILEGE_NOT_HELD:
            return False
        raise
    else:
        return True
