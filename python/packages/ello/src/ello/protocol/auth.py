"""远端连接的 bearer token 认证：单一静态 token。"""

import hmac

from ello_agent.errors import TokenInvalidError, UnauthorizedError

MIN_TOKEN_LENGTH = 16
"""访问 token 的最短长度；更短的 token 在启动时拒绝。"""


class StaticTokenAuthenticator:
    """握手中的 token 与配置的 token 逐字节相同时通过；比较耗时与内容无关。"""

    def __init__(self, token: str) -> None:
        """Raises:
        ValueError: token 短于 MIN_TOKEN_LENGTH。
        """
        if len(token) < MIN_TOKEN_LENGTH:
            raise ValueError(f"The remote access token must be at least {MIN_TOKEN_LENGTH} characters")
        self._token = token.encode()

    async def authenticate(self, token: str | None) -> None:
        """Raises:
        UnauthorizedError: 握手没有带 token。
        TokenInvalidError: token 不匹配。
        """
        if not token:
            raise UnauthorizedError("A token is required for remote connections")
        if not hmac.compare_digest(token.encode(), self._token):
            raise TokenInvalidError("The token is invalid")
