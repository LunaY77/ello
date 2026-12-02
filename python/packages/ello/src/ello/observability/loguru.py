# pyright: strict
"""Loguru `patcher`：自动将 `trace_id`/`span_id`/`run_id`/`session_id`/`bot_id` 注入结构化日志 `extra`。"""

from __future__ import annotations

from typing import Any

from loguru import logger

from .context import get_log_context


def trace_log_patcher(record: Any) -> None:
    """Loguru record patcher：按活跃日志与 tracing 上下文补齐 `record["extra"]` 中的关联字段。"""
    ctx = get_log_context(include_active_trace=True)
    extra = record["extra"]
    for key, value in ctx.to_extra().items():
        existing = extra.get(key)
        if existing is None or existing == "":
            extra[key] = value


def install_loguru_trace_patcher() -> None:
    """幂等安装 Loguru `trace_log_patcher`，使进程内全部结构化日志自动携带 Trace/Run 关联字段。"""
    logger.configure(patcher=trace_log_patcher)


__all__ = [
    "install_loguru_trace_patcher",
    "trace_log_patcher",
]
