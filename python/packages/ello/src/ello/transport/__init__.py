"""传输层：把 WebSocket 连接（本机 Unix socket、远端 TCP）接到协议层。"""

from .server import CLOSE_TIMEOUT, KEEPALIVE_INTERVAL, WRITE_TIMEOUT, TransportServer
from .static import WS_PATH

__all__ = ["CLOSE_TIMEOUT", "KEEPALIVE_INTERVAL", "WRITE_TIMEOUT", "WS_PATH", "TransportServer"]
