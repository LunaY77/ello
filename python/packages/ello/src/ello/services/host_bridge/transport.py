# pyright: strict
"""HostBridge 传输层极薄抽象（`BridgeTransport`）与一期直连 WebSocket 实现（`DirectWsTransport`）。

二期 E2E 加密中继（`relay_e2ee_v1`）可按相同协议零重构接入，本期仅落地直连 WebSocket。
"""

from __future__ import annotations

import contextlib
from collections.abc import Awaitable, Callable, Mapping
from typing import Any, Protocol
from urllib.parse import urlsplit, urlunsplit

from ello.services.realtime.ws import WS_CLOSE_NORMAL, WS_CLOSE_UNAUTHORIZED

from .models import HostTransportKind


class BridgeCloseError(Exception):
    """底层桥接传输关闭异常，携带规范 WebSocket 关闭码（如 `4401` 表示设备被吊销）。"""

    def __init__(self, code: int, reason: str = "") -> None:
        super().__init__(f"Bridge transport closed (code={code}, reason={reason!r})")
        self.code = code
        self.reason = reason

    @property
    def is_revoked(self) -> bool:
        """是否为服务端以 `4401` 吊销或拒绝的凭据错误（节点必须立即停止重连）。"""
        return self.code == WS_CLOSE_UNAUTHORIZED


class BridgeTransport(Protocol):
    """节点侧连接主脑 `HostBridge` 的极薄传输抽象（一期 `direct`，二期预留 `relay`）。"""

    @property
    def transport_kind(self) -> HostTransportKind:
        """当前传输通道类型标识（`direct` | `relay`）。"""
        ...

    @property
    def is_connected(self) -> bool:
        """当前传输连接是否处于已连接状态。"""
        ...

    async def connect(self) -> None:
        """建立到主脑的控制面双向文本通道。"""
        ...

    async def send_text(self, data: str) -> None:
        """发送单条 UTF-8 JSON 文本帧。"""
        ...

    async def receive_text(self) -> str:
        """接收下一条 UTF-8 文本帧；对端关闭时抛出 `BridgeCloseError`。"""
        ...

    async def close(self, code: int = WS_CLOSE_NORMAL, reason: str = "") -> None:
        """幂等关闭传输通道。"""
        ...


class _RawWsConnectionProtocol(Protocol):
    """兼容 `websockets.asyncio.client.ClientConnection` 与测试替身的最小异步 WS 连接协议。"""

    async def send(self, message: str) -> Any: ...
    async def recv(self) -> str | bytes: ...
    async def close(self, code: int = 1000, reason: str = "") -> Any: ...


type WsConnectFn = Callable[[str, Mapping[str, str]], Awaitable[_RawWsConnectionProtocol]]


def build_bridge_ws_url(endpoint: str, *, path: str = "/v1/hosts/bridge") -> str:
    """将主脑 HTTP/HTTPS/WS/WSS 端点规范化为 `WS /v1/hosts/bridge` 完整连接地址。"""
    cleaned = endpoint.strip()
    if not cleaned:
        raise ValueError("Bridge endpoint must not be empty.")
    parts = urlsplit(cleaned)
    scheme_map = {
        "http": "ws",
        "https": "wss",
        "ws": "ws",
        "wss": "wss",
    }
    ws_scheme = scheme_map.get(parts.scheme.lower())
    if ws_scheme is None or not parts.netloc:
        raise ValueError(f"Unsupported bridge endpoint URL: {endpoint!r}")
    normalized_path = parts.path.rstrip("/")
    target_path = normalized_path if normalized_path.endswith(path) else f"{normalized_path}{path}"
    return urlunsplit((ws_scheme, parts.netloc, target_path, parts.query, ""))


async def _default_ws_connect(url: str, headers: Mapping[str, str]) -> _RawWsConnectionProtocol:
    """使用 `websockets.asyncio.client.connect` 建立直连 WebSocket（支持 `Authorization: Bearer` 鉴权头）。"""
    import websockets.asyncio.client as ws_client

    conn: Any = await ws_client.connect(
        url,
        additional_headers=dict(headers),
        ping_interval=None,  # 由 HostBridge 应用层 ping/pong 与 host.heartbeat 统一管理保活
        max_size=2 * 1024 * 1024,
    )
    return conn  # type: ignore[no-any-return]


def _extract_ws_close_error(exc: Exception) -> BridgeCloseError | None:
    """从 `websockets` 关闭或握手拒绝异常中提取规范关闭码（含 HTTP 401 -> `4401` 映射）。"""
    # websockets 15 ConnectionClosed 携带 rcvd.code / rcvd.reason 或 code / reason
    rcvd = getattr(exc, "rcvd", None)
    if rcvd is not None and isinstance(getattr(rcvd, "code", None), int):
        return BridgeCloseError(int(rcvd.code), str(getattr(rcvd, "reason", "") or ""))
    code_attr = getattr(exc, "code", None)
    if isinstance(code_attr, int):
        return BridgeCloseError(code_attr, str(getattr(exc, "reason", "") or ""))
    # 握手期 HTTP 401 / 403 拒绝（InvalidStatus）
    response = getattr(exc, "response", None)
    status_code = getattr(response, "status_code", None) if response is not None else getattr(exc, "status_code", None)
    if isinstance(status_code, int):
        if status_code == 401:
            return BridgeCloseError(WS_CLOSE_UNAUTHORIZED, "HTTP 401 Unauthorized")
        if status_code == 403:
            return BridgeCloseError(4403, "HTTP 403 Forbidden")
    return None


class DirectWsTransport:
    """一期直连 WebSocket 传输实现（Tailscale 内网或回环直连主脑 `WS /v1/hosts/bridge`）。"""

    def __init__(
        self,
        endpoint: str,
        *,
        device_token: str,
        connect_fn: WsConnectFn | None = None,
        extra_headers: Mapping[str, str] | None = None,
    ) -> None:
        if not device_token.strip():
            raise ValueError("device_token must not be empty.")
        self._url = build_bridge_ws_url(endpoint)
        self._device_token = device_token.strip()
        self._connect_fn = connect_fn if connect_fn is not None else _default_ws_connect
        self._extra_headers = dict(extra_headers) if extra_headers is not None else {}
        self._conn: _RawWsConnectionProtocol | None = None

    @property
    def url(self) -> str:
        """归一化后的 WebSocket 桥接目标 URL。"""
        return self._url

    @property
    def transport_kind(self) -> HostTransportKind:
        """直连传输类型固定为 `direct`。"""
        return "direct"

    @property
    def is_connected(self) -> bool:
        """底层 WebSocket 连接是否处于活跃状态。"""
        return self._conn is not None

    async def connect(self) -> None:
        """使用 `Authorization: Bearer <device_token>` 建立直连 WebSocket。"""
        if self._conn is not None:
            return
        headers = {
            **self._extra_headers,
            "Authorization": f"Bearer {self._device_token}",
        }
        try:
            self._conn = await self._connect_fn(self._url, headers)
        except BridgeCloseError:
            raise
        except Exception as exc:
            close_err = _extract_ws_close_error(exc)
            if close_err is not None:
                raise close_err from exc
            raise

    async def send_text(self, data: str) -> None:
        """发送 UTF-8 JSON 文本帧；断开时转为 `BridgeCloseError`。"""
        conn = self._conn
        if conn is None:
            raise BridgeCloseError(1006, "Transport is not connected")
        try:
            await conn.send(data)
        except BridgeCloseError:
            self._conn = None
            raise
        except Exception as exc:
            self._conn = None
            close_err = _extract_ws_close_error(exc)
            if close_err is not None:
                raise close_err from exc
            raise BridgeCloseError(1006, str(exc)) from exc

    async def receive_text(self) -> str:
        """接收下一条 UTF-8 文本帧；对端关闭或断流时统一抛出 `BridgeCloseError`。"""
        conn = self._conn
        if conn is None:
            raise BridgeCloseError(1006, "Transport is not connected")
        try:
            frame = await conn.recv()
        except BridgeCloseError:
            self._conn = None
            raise
        except Exception as exc:
            self._conn = None
            close_err = _extract_ws_close_error(exc)
            if close_err is not None:
                raise close_err from exc
            raise BridgeCloseError(1006, str(exc)) from exc
        if isinstance(frame, bytes):
            return frame.decode("utf-8")
        return frame

    async def close(self, code: int = WS_CLOSE_NORMAL, reason: str = "") -> None:
        """幂等关闭直连 WebSocket。"""
        conn = self._conn
        self._conn = None
        if conn is None:
            return
        with contextlib.suppress(Exception):
            await conn.close(code=code, reason=reason)


__all__ = [
    "BridgeCloseError",
    "BridgeTransport",
    "DirectWsTransport",
    "WsConnectFn",
    "build_bridge_ws_url",
]
