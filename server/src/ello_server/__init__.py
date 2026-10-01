"""Ello Server：版本号；作为库导入时不输出日志，只有装配根启用。"""

from loguru import logger

__version__ = "0.1.0"

# Loguru 推荐的库用法：SDK 嵌入时不向宿主进程的 handler 输出，装配根 build 时再 enable。
logger.disable("ello_server")
