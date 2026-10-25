"""协议 v1：JSON-RPC 2.0 envelope、握手、方法表与通知表、每个连接的协议状态。"""

from .auth import MIN_TOKEN_LENGTH, StaticTokenAuthenticator
from .connection import FrameTooLargeError, Method, Peer, PeerClosedError, ProtocolConnection
from .envelope import (
    MAX_INBOUND_FRAME,
    MAX_OUTBOUND_FRAME,
    EmptyResult,
    ErrorResponse,
    Notification,
    ProtocolModel,
    Request,
    Response,
)
from .handshake import PROTOCOL_VERSION, Authenticator, Handshake, HandshakeParams
from .routes import HANDSHAKE, METHODS, NOTIFICATIONS
from .server import ProtocolServer, ServerContext, ShutdownRequester
from .stream_json import PrintResult, StreamHeader

__all__ = [
    "HANDSHAKE",
    "MAX_INBOUND_FRAME",
    "MAX_OUTBOUND_FRAME",
    "METHODS",
    "NOTIFICATIONS",
    "PROTOCOL_VERSION",
    "Authenticator",
    "MIN_TOKEN_LENGTH",
    "StaticTokenAuthenticator",
    "EmptyResult",
    "ErrorResponse",
    "FrameTooLargeError",
    "Handshake",
    "HandshakeParams",
    "Method",
    "Notification",
    "Peer",
    "PeerClosedError",
    "PrintResult",
    "ProtocolConnection",
    "ProtocolModel",
    "ProtocolServer",
    "Request",
    "Response",
    "ServerContext",
    "ShutdownRequester",
    "StreamHeader",
]
