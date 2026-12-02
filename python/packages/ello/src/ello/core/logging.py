"""集中配置 Loguru 与标准库 logging 桥接；业务模块只使用 logger，不自行添加 sink。"""

from __future__ import annotations

import logging
import os
import sys
from pathlib import Path
from types import FrameType
from typing import Literal, TextIO

from loguru import logger

from ello.observability.loguru import install_loguru_trace_patcher

type LogFormat = Literal["dev", "json"]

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


def _install_stdlib_intercept(level: str) -> None:
    """将常见第三方库的标准库日志收编到 Loguru。"""
    handler = InterceptHandler()
    numeric_level = getattr(logging, level.upper(), logging.INFO)
    for name in _INTERCEPTED_LOGGERS:
        stdlib_logger = logging.getLogger(name)
        stdlib_logger.handlers = [handler]
        stdlib_logger.setLevel(numeric_level)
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
) -> int:
    """替换全部 handler 并返回新 handler 的标识；可重复调用。

    `target` 是日志文件时，stdout 按 `ELLO_LOG_FORMAT`（`dev` 彩色 / 默认 `json`）输出，
    文件固定以 JSON 写入，按 10 MB 轮转，保留 5 份压缩历史；是流时输出到该流。
    异常日志只带调用栈，不带局部变量的值（`diagnose=False`）：局部变量里可能有 API key。

    Raises:
        OSError: 日志目录无法创建。
    """
    fmt = resolve_log_format(log_format)
    use_json = fmt != "dev"
    logger.remove()
    install_loguru_trace_patcher()
    _install_stdlib_intercept(level)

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
