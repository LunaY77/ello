"""集中配置 Loguru；业务模块只使用 logger，不自行添加 sink。"""

from typing import TextIO

from loguru import logger

from ello_server.config import ello_home


def configure_logging(sink: TextIO | None = None) -> int:
    """替换全部 handler 并返回新 handler 的标识；可重复调用。

    传入 sink 时写入该流（测试用）；否则以 JSON 写入 `<ELLO_HOME>/logs/ello.log`，
    按 20 MB 轮转，保留 7 天的压缩历史，与会话 JSONL 分开存放。
    """
    logger.remove()
    if sink is not None:
        return logger.add(sink, serialize=True)
    path = ello_home() / "logs" / "ello.log"
    path.parent.mkdir(parents=True, exist_ok=True)
    return logger.add(path, serialize=True, enqueue=True, rotation="20 MB", retention="7 days", compression="gz")
