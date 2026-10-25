"""build_tracing：按 `[tracing]` 构造进程的 trace 管线。exporter 为 none 时不导入 opentelemetry.sdk。"""

import os
from collections.abc import Mapping
from pathlib import Path
from typing import TYPE_CHECKING

from ello.config import TracingConfig

if TYPE_CHECKING:
    from .pipeline import Tracing


def build_tracing(
    config: TracingConfig, *, traces_dir: Path, profile: str, environ: Mapping[str, str] = os.environ
) -> "Tracing | None":
    """`none` 返回 None；`file` 写 `traces_dir`；`langfuse` 导出到它的 OTLP 端点。

    Raises:
        ValueError: 未安装 `tracing` extra；Langfuse 的 secret 环境变量不存在或为空。
    """
    if config.exporter == "none":
        return None
    try:
        from .exporters import JsonlSpanExporter, langfuse_exporter
        from .pipeline import Tracing
    except ImportError as exc:
        raise ValueError(f"[tracing] needs the tracing extra: pip install 'ello[tracing]' ({exc.name})") from exc
    if config.exporter == "file":
        return Tracing(JsonlSpanExporter(traces_dir), content=config.content, profile=profile)
    settings = config.langfuse
    assert settings is not None
    secret = environ.get(settings.secret_key_env, "")
    if not secret:
        raise ValueError(f"[tracing.langfuse] secret: environment variable {settings.secret_key_env} is not set")
    return Tracing(langfuse_exporter(settings, secret), content=config.content, profile=profile)
