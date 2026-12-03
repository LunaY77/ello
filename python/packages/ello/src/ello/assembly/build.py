# pyright: strict
"""进程级装配快捷入口：封装 ``AppRuntime`` 构造与配置/日志初始化。"""

from __future__ import annotations

from collections.abc import Mapping
from pathlib import Path
from typing import TYPE_CHECKING, Any

from .paths import Paths

if TYPE_CHECKING:
    from ello.core.runtime import AppRuntime, build_runtime
    from ello.core.settings import ElloConfig
    from ello.services.realtime import RealtimeHubConfig
    from ello_agent.models import ModelResolver

    Assembly = AppRuntime
    ControlPlaneV2 = AppRuntime
    build_control_plane = build_runtime


def build(
    paths: Paths,
    *,
    config: ElloConfig | None = None,
    resolver: ModelResolver | None = None,
    api_token: str | None = None,
    internal_bridge_host: str | None = "127.0.0.1",
    internal_bridge_port: int = 0,
    internal_bridge_uds_path: Path | None = None,
    realtime_config: RealtimeHubConfig | None = None,
    shutdown_grace_sec: float | None = None,
    configure_logs: bool = True,
    environ: Mapping[str, str] | None = None,
) -> AppRuntime:
    """进程级装配：加载配置、启用日志并构造完整 ``AppRuntime`` 组合根。"""
    from ello.core.runtime import build_runtime

    return build_runtime(
        paths,
        config=config,
        resolver=resolver,
        api_token=api_token,
        internal_bridge_host=internal_bridge_host,
        internal_bridge_port=internal_bridge_port,
        internal_bridge_uds_path=internal_bridge_uds_path,
        realtime_config=realtime_config,
        shutdown_grace_sec=shutdown_grace_sec,
        configure_logs=configure_logs,
        environ=environ,
    )


def __getattr__(name: str) -> Any:
    if name in ("AppRuntime", "Assembly", "ControlPlaneV2"):
        from ello.core.runtime import AppRuntime

        return AppRuntime
    if name in ("build_runtime", "build_control_plane"):
        from ello.core.runtime import build_runtime

        return build_runtime
    raise AttributeError(f"module {__name__!r} has no attribute {name!r}")


__all__ = ["AppRuntime", "Assembly", "ControlPlaneV2", "build", "build_control_plane", "build_runtime"]
