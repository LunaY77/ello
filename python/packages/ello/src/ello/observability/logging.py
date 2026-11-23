"""集中配置 Loguru；业务模块只使用 logger，不自行添加 sink。"""

import sys
from pathlib import Path
from typing import TextIO

from loguru import logger


def configure_logging(target: Path | TextIO, *, level: str = "INFO") -> int:
    """替换全部 handler 并返回新 handler 的标识；可重复调用。

    `target` 是日志文件时以 JSON 写入，按 10 MB 轮转，保留 5 份的压缩历史；是流时以 JSON
    写入该流。异常日志只带调用栈，不带局部变量的值（`diagnose=False`）：局部变量里可能有 API key。

    Raises:
        OSError: 日志目录无法创建。
    """
    logger.remove()
    if not isinstance(target, Path):
        return logger.add(target, serialize=True, diagnose=False, level=level)
    target.parent.mkdir(parents=True, exist_ok=True)
    logger.add(sys.stdout, serialize=True, diagnose=False, level=level)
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
