"""集中配置 Loguru；业务模块只使用 logger，不自行添加 sink。"""

from pathlib import Path
from typing import TextIO

from loguru import logger


def configure_logging(target: Path | TextIO) -> int:
    """替换全部 handler 并返回新 handler 的标识；可重复调用。

    `target` 是日志文件时以 JSON 写入，按 20 MB 轮转，保留 7 天的压缩历史；是流时以 JSON
    写入该流。目标由装配根按部署 profile 给出。

    Raises:
        OSError: 日志目录无法创建。
    """
    logger.remove()
    if not isinstance(target, Path):
        return logger.add(target, serialize=True)
    target.parent.mkdir(parents=True, exist_ok=True)
    return logger.add(target, serialize=True, enqueue=True, rotation="20 MB", retention="7 days", compression="gz")
