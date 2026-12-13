# pyright: strict
"""跨平台工作区测试辅助原语（兼容无 Developer Mode 的 Windows NTFS Directory Junction 与软链探测）。"""

from __future__ import annotations

import os
import sys
from pathlib import Path

_WINERROR_PRIVILEGE_NOT_HELD = 1314


def create_dir_link_or_junction(link: Path, target: Path) -> None:
    """创建目录符号链接；在无 `SeCreateSymbolicLinkPrivilege` 的 Windows 上回退为真实 NTFS Directory Junction。"""
    try:
        os.symlink(target, link, target_is_directory=True)
    except OSError as exc:
        if sys.platform != "win32" or getattr(exc, "winerror", None) != _WINERROR_PRIVILEGE_NOT_HELD:
            raise
        target.mkdir(parents=True, exist_ok=True)
        import _winapi

        _winapi.CreateJunction(str(target), str(link))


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
