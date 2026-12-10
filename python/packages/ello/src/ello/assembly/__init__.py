# pyright: strict
"""顶层装配根包：导出目录布局 ``Paths``、三阶段容器与进程级组合根 ``AppRuntime``。"""

from __future__ import annotations

from typing import TYPE_CHECKING, Any

from .paths import Paths

if TYPE_CHECKING:
    from .modules import RuntimeModules
    from .registries import RuntimeRegistries
    from .resources import (
        DEFAULT_MAX_STREAM_TICKETS,
        DEFAULT_STREAM_TICKET_TTL_SEC,
        RuntimeResources,
        StreamTicketStore,
        make_ws_token_verifier,
    )
    from .runtime import AppRuntime, RuntimeState, build_runtime

_RUNTIME_EXPORTS = frozenset(
    {
        "DEFAULT_MAX_STREAM_TICKETS",
        "DEFAULT_STREAM_TICKET_TTL_SEC",
        "AppRuntime",
        "RuntimeModules",
        "RuntimeRegistries",
        "RuntimeResources",
        "RuntimeState",
        "StreamTicketStore",
        "build_runtime",
        "make_ws_token_verifier",
    }
)


def __getattr__(name: str) -> Any:
    if name in _RUNTIME_EXPORTS:
        from . import runtime as runtime_module

        return getattr(runtime_module, name)
    raise AttributeError(f"module {__name__!r} has no attribute {name!r}")


__all__ = [
    "DEFAULT_MAX_STREAM_TICKETS",
    "DEFAULT_STREAM_TICKET_TTL_SEC",
    "AppRuntime",
    "Paths",
    "RuntimeModules",
    "RuntimeRegistries",
    "RuntimeResources",
    "RuntimeState",
    "StreamTicketStore",
    "build_runtime",
    "make_ws_token_verifier",
]
