# pyright: strict
"""装配包：导出目录布局 ``Paths`` 与进程级组合根 ``AppRuntime``。"""

from __future__ import annotations

from typing import TYPE_CHECKING, Any

from .build import build
from .paths import Paths

if TYPE_CHECKING:
    from ello.core.runtime import AppRuntime, bind_runtime_state, build_runtime

    Assembly = AppRuntime
    ControlPlaneV2 = AppRuntime
    bind_control_plane_state = bind_runtime_state
    build_control_plane = build_runtime


def __getattr__(name: str) -> Any:
    if name in ("AppRuntime", "ControlPlaneV2", "Assembly"):
        from ello.core.runtime import AppRuntime

        return AppRuntime
    if name in ("bind_runtime_state", "bind_control_plane_state"):
        from ello.core.runtime import bind_runtime_state

        return bind_runtime_state
    if name in ("build_runtime", "build_control_plane"):
        from ello.core.runtime import build_runtime

        return build_runtime
    raise AttributeError(f"module {__name__!r} has no attribute {name!r}")


__all__ = [
    "AppRuntime",
    "Assembly",
    "ControlPlaneV2",
    "Paths",
    "bind_control_plane_state",
    "bind_runtime_state",
    "build",
    "build_control_plane",
    "build_runtime",
]
