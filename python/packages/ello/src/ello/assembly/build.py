# pyright: strict
"""进程级装配快捷入口：封装 `ControlPlaneV2` 构造与 v2 配置/日志初始化（零遗留 v1 依赖）。"""

from __future__ import annotations

from collections.abc import Mapping
from pathlib import Path

from ello.core.settings import ElloConfig
from ello.realtime import RealtimeHubConfig
from ello_agent.models import ModelResolver

from .control_plane import ControlPlaneV2, build_control_plane
from .paths import Paths

Assembly = ControlPlaneV2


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
) -> ControlPlaneV2:
    """进程级装配：加载配置、启用 Loguru Trace 补丁与文件日志并构造完整 `ControlPlaneV2`。"""
    return build_control_plane(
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


__all__ = ["Assembly", "ControlPlaneV2", "build", "build_control_plane"]
