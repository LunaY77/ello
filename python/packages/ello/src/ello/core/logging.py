# pyright: strict
"""集中配置结构化日志入口、Loguru 与标准库 logging 桥接。

业务与基础设施模块统一使用本模块导出的 ``log``，不直接操作底层 Loguru sink。
每条结构化日志强制携带小写蛇形 ``event_name``，并自动注入活跃的 Trace 与请求关联上下文。
"""

from __future__ import annotations

import logging
import os
import re
import sys
from collections.abc import Generator
from contextlib import contextmanager
from contextvars import Token
from pathlib import Path
from types import FrameType
from typing import Any, Literal, TextIO

from loguru import logger

from ello.observability.context import (
    LogCorrelationContext,
    bind_log_context,
    get_log_context,
    log_context_scope,
    reset_log_context,
)
from ello.observability.loguru import install_loguru_trace_patcher

type LogFormat = Literal["dev", "json"]

_EVENT_NAME_RE = re.compile(r"^[a-z][a-z0-9_]*$")

_INTERCEPTED_LOGGERS = (
    "uvicorn",
    "uvicorn.error",
    "uvicorn.access",
    "sqlalchemy",
    "sqlalchemy.engine",
    "httpx",
    "openai",
)

_DEV_FORMAT = (
    "<green>{time:YYYY-MM-DD HH:mm:ss.SSS}</green> | "
    "<level>{level: <8}</level> | "
    "<cyan>{name}</cyan>:<cyan>{function}</cyan>:<cyan>{line}</cyan> | "
    "{extra} - <level>{message}</level>"
)


def _validate_event_name(event_name: str) -> str:
    """校验结构化日志事件名为非空小写蛇形命名。"""
    if not _EVENT_NAME_RE.match(event_name):
        raise ValueError(f"event_name must be lowercase snake_case, got {event_name!r}")
    return event_name


def _active_otel_trace_fields() -> dict[str, str]:
    """若当前进程已加载 OpenTelemetry API 且存在有效 Span，提取 trace_id 与 span_id。"""
    otel_trace = sys.modules.get("opentelemetry.trace")
    if otel_trace is None:
        return {}
    get_current_span = getattr(otel_trace, "get_current_span", None)
    if not callable(get_current_span):
        return {}
    span = get_current_span()
    get_span_context = getattr(span, "get_span_context", None)
    if not callable(get_span_context):
        return {}
    ctx = get_span_context()
    if not getattr(ctx, "is_valid", False):
        return {}
    trace_id = getattr(ctx, "trace_id", 0)
    span_id = getattr(ctx, "span_id", 0)
    if not isinstance(trace_id, int) or not isinstance(span_id, int):
        return {}
    return {
        "trace_id": f"{trace_id:032x}",
        "span_id": f"{span_id:016x}",
    }


class StructuredLogger:
    """统一结构化日志入口，封装 Loguru、Trace 关联与小写蛇形 ``event_name`` 契约。"""

    def __init__(self, *, bound_fields: dict[str, Any] | None = None) -> None:
        self._bound_fields: dict[str, Any] = dict(bound_fields) if bound_fields else {}

    def bind(self, **fields: Any) -> StructuredLogger:
        """返回预绑定静态结构化字段的子日志器。"""
        merged = {**self._bound_fields, **fields}
        return StructuredLogger(bound_fields=merged)

    def _emit(
        self,
        level: str,
        message: str,
        *,
        event_name: str,
        exc_info: Any = None,
        fields: dict[str, Any],
    ) -> None:
        validated_event = _validate_event_name(event_name)
        extra: dict[str, Any] = {}
        extra.update(_active_otel_trace_fields())
        extra.update(get_log_context(include_active_trace=True).to_extra())
        extra.update(self._bound_fields)
        extra.update(fields)
        extra["event_name"] = validated_event
        logger.opt(depth=2, exception=exc_info).bind(**extra).log(level, message)

    def trace(self, message: str, *, event_name: str = "app_trace", **fields: Any) -> None:
        """输出 TRACE 级结构化日志。"""
        self._emit("TRACE", message, event_name=event_name, fields=fields)

    def debug(self, message: str, *, event_name: str = "app_debug", **fields: Any) -> None:
        """输出 DEBUG 级结构化日志。"""
        self._emit("DEBUG", message, event_name=event_name, fields=fields)

    def info(self, message: str, *, event_name: str = "app_info", **fields: Any) -> None:
        """输出 INFO 级结构化日志。"""
        self._emit("INFO", message, event_name=event_name, fields=fields)

    def success(self, message: str, *, event_name: str = "app_success", **fields: Any) -> None:
        """输出 SUCCESS 级结构化日志。"""
        self._emit("SUCCESS", message, event_name=event_name, fields=fields)

    def warning(self, message: str, *, event_name: str = "app_warning", **fields: Any) -> None:
        """输出 WARNING 级结构化日志。"""
        self._emit("WARNING", message, event_name=event_name, fields=fields)

    def error(
        self,
        message: str,
        *,
        event_name: str = "app_error",
        exc_info: Any = None,
        **fields: Any,
    ) -> None:
        """输出 ERROR 级结构化日志。"""
        self._emit("ERROR", message, event_name=event_name, exc_info=exc_info, fields=fields)

    def critical(
        self,
        message: str,
        *,
        event_name: str = "app_critical",
        exc_info: Any = None,
        **fields: Any,
    ) -> None:
        """输出 CRITICAL 级结构化日志。"""
        self._emit("CRITICAL", message, event_name=event_name, exc_info=exc_info, fields=fields)

    def exception(self, message: str, *, event_name: str = "app_exception", **fields: Any) -> None:
        """输出携带当前异常堆栈的 ERROR 级结构化日志。"""
        self._emit("ERROR", message, event_name=event_name, exc_info=True, fields=fields)


log = StructuredLogger()


class InterceptHandler(logging.Handler):
    """将标准库 logging 记录转发到 Loguru，保留原始调用栈深度与异常链。"""

    def emit(self, record: logging.LogRecord) -> None:
        """把标准库 LogRecord 映射为 Loguru 日志。"""
        try:
            level: str | int = logger.level(record.levelname).name
        except ValueError:
            level = record.levelno

        frame: FrameType | None = logging.currentframe()
        depth = 0
        while frame is not None:
            filename = frame.f_code.co_filename
            if filename != logging.__file__ and frame.f_code.co_name != "emit":
                break
            frame = frame.f_back
            depth += 1

        logger.opt(depth=depth, exception=record.exc_info).log(level, record.getMessage())


_SQL_LOGGERS = frozenset({"sqlalchemy", "sqlalchemy.engine"})


def _install_stdlib_intercept(level: str, *, sql_debug: bool = False) -> None:
    """将常见第三方库的标准库日志收编到 Loguru。

    默认将 `sqlalchemy` / `sqlalchemy.engine` 固定为至少 `WARNING` 级别，避免后台轮询
    每秒刷屏 SQL `INFO` 日志；仅当显式开启 `sql_debug=True` 时放开。
    """
    handler = InterceptHandler()
    numeric_level = getattr(logging, level.upper(), logging.INFO)
    sql_level = numeric_level if sql_debug else max(numeric_level, logging.WARNING)
    for name in _INTERCEPTED_LOGGERS:
        stdlib_logger = logging.getLogger(name)
        stdlib_logger.handlers = [handler]
        stdlib_logger.setLevel(sql_level if name in _SQL_LOGGERS else numeric_level)
        stdlib_logger.propagate = False


def resolve_log_format(log_format: LogFormat | None = None) -> LogFormat:
    """解析日志输出格式；仅 `ELLO_LOG_FORMAT=dev` 启用开发态彩色输出，其余均输出 JSON。"""
    if log_format is not None:
        return log_format
    raw = os.environ.get("ELLO_LOG_FORMAT", "json").strip().lower()
    return "dev" if raw == "dev" else "json"


def configure_logging(
    target: Path | TextIO,
    *,
    level: str = "INFO",
    log_format: LogFormat | None = None,
    sql_debug: bool = False,
) -> int:
    """替换全部 handler 并返回新 handler 的标识；可重复调用。

    `target` 是日志文件时，stdout 按 `ELLO_LOG_FORMAT`（`dev` 彩色 / 默认 `json`）输出，
    文件固定以 JSON 写入，按 10 MB 轮转，保留 5 份压缩历史；是流时输出到该流。
    异常日志只带调用栈，不带局部变量的值（`diagnose=False`）：局部变量里可能有 API key。
    默认抑制 `sqlalchemy.engine` 的 `INFO` SQL 刷屏，仅在 `sql_debug=True` 时放开。

    Raises:
        OSError: 日志目录无法创建。
    """
    fmt = resolve_log_format(log_format)
    use_json = fmt != "dev"
    logger.remove()
    install_loguru_trace_patcher()
    _install_stdlib_intercept(level, sql_debug=sql_debug)

    if not isinstance(target, Path):
        if use_json:
            return logger.add(target, serialize=True, diagnose=False, level=level)
        return logger.add(target, colorize=False, diagnose=False, level=level, format=_DEV_FORMAT)

    target.parent.mkdir(parents=True, exist_ok=True)
    if use_json:
        logger.add(sys.stdout, serialize=True, diagnose=False, level=level)
    else:
        logger.add(sys.stdout, colorize=True, diagnose=False, level=level, format=_DEV_FORMAT)

    return logger.add(
        target,
        serialize=True,
        diagnose=False,
        enqueue=True,
        level=level,
        rotation="10 MB",
        retention=5,
        compression="gz",
    )


def enable_library_logging(*packages: str) -> None:
    """启用库级 Loguru 命名空间（默认开启 `ello_agent` 与 `ello`）。"""
    targets = packages if packages else ("ello_agent", "ello")
    for pkg in targets:
        logger.enable(pkg)


def shutdown_logging() -> None:
    """刷盘并移除所有 Loguru sink，释放异步队列与文件句柄。"""
    logger.complete()
    logger.remove()


def bind_request_context(
    *,
    request_id: str | None = None,
    trace_id: str | None = None,
    span_id: str | None = None,
    run_id: str | None = None,
    session_id: str | None = None,
    bot_id: str | None = None,
) -> Token[LogCorrelationContext]:
    """将当前请求关联字段绑定到协程日志上下文并返回还原 Token。"""
    return bind_log_context(
        request_id=request_id,
        trace_id=trace_id,
        span_id=span_id,
        run_id=run_id,
        session_id=session_id,
        bot_id=bot_id,
    )


def clear_request_context(token: Token[LogCorrelationContext] | None = None) -> None:
    """清理或还原当前协程的请求日志上下文。"""
    if token is not None:
        reset_log_context(token)
        return
    bind_log_context(replace=True)


@contextmanager
def log_context(
    *,
    request_id: str | None = None,
    trace_id: str | None = None,
    span_id: str | None = None,
    run_id: str | None = None,
    session_id: str | None = None,
    bot_id: str | None = None,
    replace: bool = False,
) -> Generator[LogCorrelationContext]:
    """在作用域内同时绑定协程关联上下文与 Loguru extra，退出时自动还原。"""
    with (
        log_context_scope(
            request_id=request_id,
            trace_id=trace_id,
            span_id=span_id,
            run_id=run_id,
            session_id=session_id,
            bot_id=bot_id,
            replace=replace,
        ) as ctx,
        logger.contextualize(**ctx.to_extra()),
    ):
        yield ctx


__all__ = [
    "InterceptHandler",
    "LogFormat",
    "StructuredLogger",
    "bind_request_context",
    "clear_request_context",
    "configure_logging",
    "enable_library_logging",
    "log",
    "log_context",
    "resolve_log_format",
    "shutdown_logging",
]
