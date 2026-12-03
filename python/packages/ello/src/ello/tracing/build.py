# pyright: strict
"""build_tracing：按 `[tracing]` 构造进程的 trace 管线。exporter 为 none 时不导入 opentelemetry.sdk。"""

from __future__ import annotations

import os
from collections.abc import Mapping
from pathlib import Path
from typing import TYPE_CHECKING

from ello.core.settings import TracingConfig
from ello.services.realtime.redaction import InMemorySecretRegistry, SecretRedactor

from .health import TracingExportHealth

if TYPE_CHECKING:
    from .pipeline import Tracing


def build_tracing(
    config: TracingConfig,
    *,
    traces_dir: Path,
    environ: Mapping[str, str] = os.environ,
    redactor: SecretRedactor | None = None,
    export_health: TracingExportHealth | None = None,
) -> Tracing | None:
    """`none` 返回 None；`file` 写 `traces_dir`；`langfuse` 导出到它的 OTLP 端点。

    Raises:
        ValueError: 未安装 `tracing` extra；Langfuse 配置缺失或其 secret 环境变量不存在/为空。
    """
    if config.exporter == "none":
        return None
    try:
        from .exporters import InstrumentedSpanExporter, JsonlSpanExporter, langfuse_exporter
        from .pipeline import Tracing
    except ImportError as exc:
        raise ValueError(f"[tracing] needs the tracing extra: pip install 'ello[tracing]' ({exc.name})") from exc

    if config.exporter == "file":
        exporter = InstrumentedSpanExporter(
            JsonlSpanExporter(traces_dir),
            health=export_health,
            redactor=redactor,
            name="jsonl_file",
        )
        return Tracing(exporter, content=config.content, redactor=redactor, export_health=exporter.health)

    settings = config.langfuse
    if settings is None:
        raise ValueError('tracing.exporter = "langfuse" requires [tracing.langfuse]')
    secret = environ.get(settings.secret_key_env, "")
    if not secret:
        raise ValueError(f"[tracing.langfuse] secret: environment variable {settings.secret_key_env} is not set")
    active_redactor = _ensure_langfuse_redactor(redactor, secret=secret, public_key=settings.public_key)
    lf_exporter = langfuse_exporter(
        settings,
        secret,
        health=export_health,
        redactor=active_redactor,
    )
    return Tracing(lf_exporter, content=config.content, redactor=active_redactor, export_health=lf_exporter.health)


def _ensure_langfuse_redactor(
    redactor: SecretRedactor | None,
    *,
    secret: str,
    public_key: str,
) -> SecretRedactor:
    if redactor is None:
        return SecretRedactor(InMemorySecretRegistry([secret, public_key]))
    registry = redactor.registry
    if isinstance(registry, InMemorySecretRegistry):
        registry.register(secret)
        registry.register(public_key)
        return redactor
    extra = list(registry.get_secrets()) if registry is not None else []
    extra.extend((secret, public_key))
    return SecretRedactor(InMemorySecretRegistry(extra))


__all__ = ["build_tracing"]
