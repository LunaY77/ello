# pyright: strict
"""装配包：导出目录布局 ``Paths`` 与进程级组合根 ``AppRuntime``。"""

from __future__ import annotations

from typing import TYPE_CHECKING, Any

from .paths import Paths

if TYPE_CHECKING:
    from ello.core.runtime import AppRuntime, bind_runtime_state, build_runtime


def __getattr__(name: str) -> Any:
    if name == "AppRuntime":
        from ello.core.runtime import AppRuntime

        return AppRuntime
    if name == "bind_runtime_state":
        from ello.core.runtime import bind_runtime_state

        return bind_runtime_state
    if name == "build_runtime":
        from ello.core.runtime import build_runtime

        return build_runtime
    raise AttributeError(f"module {__name__!r} has no attribute {name!r}")


__all__ = [
    "AppRuntime",
    "Paths",
    "bind_runtime_state",
    "build_runtime",
]
