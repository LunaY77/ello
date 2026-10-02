"""握手：连接建立后的第一条请求，协商协议版本并返回 Server 身份。"""

from typing import Literal, Protocol

from pydantic import SecretStr

from .envelope import ProtocolModel

PROTOCOL_VERSION = 1
HANDSHAKE_TIMEOUT = 10.0
"""连接建立后完成握手的期限（秒）。"""


class HandshakeParams(ProtocolModel):
    """Client 支持的协议版本，以及远端连接的 bearer token（本机连接忽略）。"""

    protocol_version: int
    token: SecretStr | None = None


class Handshake(ProtocolModel):
    """Server 身份：版本、构建 commit、本次进程的 daemon ID 与 ELLO_HOME（远端为 null）。"""

    protocol_version: Literal[1] = 1
    server_version: str
    git_commit: str | None
    daemon_id: str
    ello_home: str | None
    # TODO(memory)：capabilities 随 Memory 一起加入。


class Authenticator(Protocol):
    """远端连接的认证端口；远端认证实现 bearer token 版本。"""

    async def authenticate(self, token: str | None) -> None:
        """校验 token。

        Raises:
            UnauthorizedError: 缺少 token。
            TokenInvalidError: token 无效。
            TokenExpiredError: token 已过期。
        """
        ...
