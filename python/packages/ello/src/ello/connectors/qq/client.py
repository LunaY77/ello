"""QQ OneBot v11 WebSocket 客户端与反向服务端传输层。"""

from __future__ import annotations

import asyncio
import contextlib
import hashlib
import hmac
import json
import os
import re
import time
from collections import OrderedDict
from collections.abc import Awaitable, Callable, Mapping
from typing import Any, Literal, cast
from uuid import uuid4

import httpx
from loguru import logger
from starlette.websockets import WebSocket, WebSocketDisconnect
from websockets.asyncio.client import connect as ws_connect
from websockets.exceptions import WebSocketException

from ello.connectors import DeliveryError
from ello.core.connectors import QQConfig
from ello.core.settings import resolve_env_ref

_QQ_ID_RE = re.compile(r"^[1-9][0-9]{4,14}$")
_BEARER_SECRET_RE = re.compile(r"(?i)(Bearer\s+)[^\s,'\"&]+")
_QUERY_TOKEN_RE = re.compile(r"(?i)([?&]access_token=)[^&\s,'\"]+")
_API_KEY_RE = re.compile(r"sk-[A-Za-z0-9_-]+")
_PERMANENT_RETCODES = frozenset({100, 102, 1400, 1401, 1403, 1404})
_RETRYABLE_RETCODES = frozenset({1200, 1429})
_MIN_SECRET_LEN = 6
_MAX_PENDING_ACTIONS = 256
_MAX_INBOUND_QUEUE = 256
_MAX_REPLY_TARGETS = 1024


class TooLarge(Exception):
    """下载资源超过配置或图片大小上限。"""


class QQCredentials:
    """QQ 访问令牌与白名单 QQ 号解析结果。"""

    def __init__(self, config: QQConfig, environ: Mapping[str, str] = os.environ) -> None:
        self.token = environ.get(config.access_token_env, "")
        self.owners = tuple(resolve_env_ref(item, environ) for item in config.owner_qq_ids)
        missing: list[str] = []
        if not self.token:
            missing.append(config.access_token_env)
        for raw, owner in zip(config.owner_qq_ids, self.owners, strict=True):
            if raw.startswith("${") and not _QQ_ID_RE.fullmatch(owner):
                env_name = raw[2:-1]
                if env_name not in missing:
                    missing.append(env_name)
        self.missing = missing
        self.ready = not self.missing

    def __repr__(self) -> str:
        return f"QQCredentials(ready={self.ready!r}, owners={len(self.owners)}, missing={self.missing!r})"


def admitted_private_message(event: Mapping[str, Any], owners: tuple[str, ...]) -> bool:
    """仅受理白名单用户的私聊消息，严格拦截群聊与陌生人事件。"""
    if event.get("post_type") != "message" or event.get("message_type") != "private":
        return False
    uid = event.get("user_id")
    if isinstance(uid, bool) or not isinstance(uid, (int, str)):
        return False
    return str(uid) in owners


def log_ignored_event(event: Mapping[str, Any]) -> None:
    """以不可逆哈希记录被拦截事件，绝不输出原始 QQ 号、群号或正文。"""
    uid = event.get("user_id")
    gid = event.get("group_id")
    uid_str = "" if uid is None or isinstance(uid, bool) else str(uid)
    gid_str = "" if gid is None or isinstance(gid, bool) else str(gid)
    uid_hash = hashlib.sha256(uid_str.encode()).hexdigest()[:12]
    gid_hash = hashlib.sha256(gid_str.encode()).hexdigest()[:12]
    logger.debug(
        "忽略 QQ 事件 post_type={} message_type={} user_id#={} group_id#={}",
        event.get("post_type"),
        event.get("message_type"),
        uid_hash,
        gid_hash,
    )


def sanitize_qq_text(text: str, credentials: QQCredentials) -> str:
    """对日志和异常文本中的 QQ 访问令牌及常见密钥片段脱敏。"""
    cleaned = _BEARER_SECRET_RE.sub(r"\1***", text)
    cleaned = _QUERY_TOKEN_RE.sub(r"\1***", cleaned)
    cleaned = _API_KEY_RE.sub("sk-***", cleaned)
    if len(credentials.token) >= _MIN_SECRET_LEN:
        cleaned = cleaned.replace(credentials.token, "***")
    return cleaned


def _extract_bearer(header: str) -> str:
    scheme, _, token = header.strip().partition(" ")
    if scheme.lower() == "bearer":
        return token.strip()
    return ""


async def _ws_send_text(ws: Any, payload: str) -> None:
    if hasattr(ws, "send_text"):
        await ws.send_text(payload)
    else:
        await ws.send(payload)


async def _ws_close(ws: Any, code: int = 1000) -> None:
    with contextlib.suppress(OSError, WebSocketException, RuntimeError):
        await ws.close(code=code)


def _classify_action_failure(resp: Mapping[str, Any]) -> DeliveryError:
    retcode = resp.get("retcode")
    if isinstance(retcode, int) and not isinstance(retcode, bool):
        if retcode in _PERMANENT_RETCODES:
            return DeliveryError("rejected", retryable=False)
        if retcode in _RETRYABLE_RETCODES:
            return DeliveryError("rejected", retryable=True)
    return DeliveryError("unknown")


def _action_data(action: str, resp: Mapping[str, Any]) -> dict[str, Any]:
    status = resp.get("status")
    retcode = resp.get("retcode")
    ok_status = status in {"ok", "async", None}
    ok_code = retcode in {0, 1, None}
    if not ok_status or not ok_code or (status is None and retcode is None):
        logger.warning("OneBot action 失败 action={} status={} retcode={}", action, status, retcode)
        raise _classify_action_failure(resp)
    data = resp.get("data")
    if isinstance(data, dict):
        return cast(dict[str, Any], data)
    return {}


class OneBotClient:
    """OneBot v11 双向 WebSocket 客户端：支持正向建连、反向接入、echo 复用与媒体下载。"""

    def __init__(
        self,
        config: QQConfig,
        credentials: QQCredentials,
        *,
        transport: httpx.AsyncBaseTransport | None = None,
        connect_fn: Callable[..., Any] = ws_connect,
        sleep_fn: Callable[[float], Awaitable[object]] = asyncio.sleep,
        clock_fn: Callable[[], float] = time.monotonic,
    ) -> None:
        self.config = config
        self.credentials = credentials
        self.transport = transport
        self.connect_fn = connect_fn
        self.sleep_fn = sleep_fn
        self.clock_fn = clock_fn
        self.connected = False
        self.error: str | None = None
        self.inbound_queue: asyncio.Queue[dict[str, Any]] = asyncio.Queue(maxsize=_MAX_INBOUND_QUEUE)
        self._ws: Any = None
        self._pending: dict[str, asyncio.Future[dict[str, Any]]] = {}
        self._reply_targets: OrderedDict[str, int] = OrderedDict()
        self._send_lock = asyncio.Lock()
        self._pace_lock = asyncio.Lock()
        self._last_send_at = 0.0
        self._http: httpx.AsyncClient | None = None
        self._reverse_gen = 0
        self._reverse_task: asyncio.Task[None] | None = None

    def remember_sender(self, message_id: str, user_id: int) -> None:
        """记录入站消息 ID 到发送者 QQ 号的映射（有界 LRU，用于多白名单回复路由）。"""
        self._reply_targets[message_id] = user_id
        self._reply_targets.move_to_end(message_id)
        while len(self._reply_targets) > _MAX_REPLY_TARGETS:
            self._reply_targets.popitem(last=False)

    def resolve_target(self, reply_to: str | None) -> int:
        """按回复原消息 ID 查找目标 QQ 号，未命中时回退首位白名单用户。"""
        if reply_to is not None and reply_to in self._reply_targets:
            return self._reply_targets[reply_to]
        return int(self.credentials.owners[0])

    def _get_http(self) -> httpx.AsyncClient:
        if self._http is None or self._http.is_closed:
            self._http = httpx.AsyncClient(
                timeout=self.config.action_timeout_seconds,
                trust_env=False,
                follow_redirects=True,
                max_redirects=3,
                transport=self.transport,
            )
        return self._http

    async def aclose(self) -> None:
        """幂等关闭活动 WebSocket 连接、清理挂起调用并释放 HTTP 连接池。"""
        ws = self._ws
        self._ws = None
        self.connected = False
        if ws is not None:
            await _ws_close(ws)
        task = self._reverse_task
        self._reverse_task = None
        if task is not None and not task.done():
            task.cancel()
        self._fail_pending()
        if self._http is not None and not self._http.is_closed:
            await self._http.aclose()
        self._http = None

    def _fail_pending(self) -> None:
        for echo in list(self._pending):
            fut = self._pending.pop(echo, None)
            if fut is not None and not fut.done():
                fut.set_exception(ConnectionError("OneBot WebSocket 已断开"))

    def _enqueue_inbound(self, frame: dict[str, Any]) -> None:
        if not admitted_private_message(frame, self.credentials.owners):
            log_ignored_event(frame)
            return
        try:
            self.inbound_queue.put_nowait(frame)
        except asyncio.QueueFull:
            logger.warning(
                "QQ 入站队列已满 (capacity={})，丢弃消息 mid={}",
                _MAX_INBOUND_QUEUE,
                frame.get("message_id"),
            )

    async def _handle_frame(self, raw: str | bytes) -> None:
        text = raw.decode("utf-8", errors="replace") if isinstance(raw, bytes) else raw
        try:
            parsed: object = json.loads(text)
        except ValueError:
            logger.warning("QQ 收到非法 JSON 帧，已忽略")
            return
        if not isinstance(parsed, dict):
            logger.warning("QQ 收到非对象 JSON 帧，已忽略")
            return
        frame = cast(dict[str, Any], parsed)
        echo = frame.get("echo")
        if "post_type" not in frame and isinstance(echo, str):
            fut = self._pending.pop(echo, None)
            if fut is not None and not fut.done():
                fut.set_result(frame)
            return
        post_type = frame.get("post_type")
        if post_type == "meta_event":
            logger.debug("收到 QQ meta_event: {}", frame.get("meta_event_type"))
            return
        if post_type == "message":
            self._enqueue_inbound(frame)
            return
        logger.debug("忽略 QQ 非消息事件 post_type={}", post_type)

    async def pace_send(self) -> None:
        """按 min_send_interval_ms 控制连续主动外发间隔。"""
        interval = self.config.min_send_interval_ms / 1000.0
        if interval <= 0:
            return
        async with self._pace_lock:
            now = self.clock_fn()
            if self._last_send_at > 0:
                remaining = interval - (now - self._last_send_at)
                if remaining > 0:
                    await self.sleep_fn(remaining)
                    now = self.clock_fn()
            self._last_send_at = now

    async def call_action(self, action: str, params: dict[str, Any]) -> dict[str, Any]:
        """发送 OneBot v11 Action 并按 echo 等待响应数据。"""
        if not self.connected or self._ws is None:
            raise DeliveryError("rejected", retryable=True)
        if len(self._pending) >= _MAX_PENDING_ACTIONS:
            logger.warning("OneBot 挂起调用数达上限 ({})，拒绝 action={}", _MAX_PENDING_ACTIONS, action)
            raise DeliveryError("rejected", retryable=True)

        echo = uuid4().hex
        fut: asyncio.Future[dict[str, Any]] = asyncio.get_running_loop().create_future()
        self._pending[echo] = fut
        payload = json.dumps({"action": action, "params": params, "echo": echo}, ensure_ascii=False)
        try:
            await self._send_action_payload(payload)
            resp = await self._await_action_response(action, fut)
        finally:
            self._pending.pop(echo, None)
            if fut.done() and not fut.cancelled():
                fut.exception()
        return _action_data(action, resp)

    async def _send_action_payload(self, payload: str) -> None:
        try:
            async with self._send_lock:
                current_ws = self._ws
                if not self.connected or current_ws is None:
                    raise ConnectionError("WebSocket 未就绪")
                await _ws_send_text(current_ws, payload)
        except (OSError, WebSocketException, RuntimeError) as exc:
            raise DeliveryError("rejected", retryable=True) from exc

    async def _await_action_response(self, action: str, fut: asyncio.Future[dict[str, Any]]) -> dict[str, Any]:
        try:
            async with asyncio.timeout(self.config.action_timeout_seconds):
                return await fut
        except (TimeoutError, OSError, WebSocketException, RuntimeError) as exc:
            logger.warning(
                "OneBot action 等待响应异常 action={} ({}): {}",
                action,
                type(exc).__name__,
                sanitize_qq_text(str(exc), self.credentials),
            )
            raise DeliveryError("unknown") from exc

    async def run_forward(self) -> None:
        """正向 WebSocket 常驻连接循环：携带 Bearer 鉴权并按指数退避重连。"""
        attempt = 0
        headers = {"Authorization": f"Bearer {self.credentials.token}"} if self.credentials.token else {}
        safe_url = sanitize_qq_text(self.config.ws_url, self.credentials)
        while True:
            try:
                async with self.connect_fn(
                    self.config.ws_url,
                    additional_headers=headers,
                    open_timeout=15,
                    ping_interval=20,
                    ping_timeout=20,
                    max_size=16 * 1024 * 1024,
                    proxy=None,
                ) as ws:
                    self._ws = ws
                    self.connected = True
                    self.error = None
                    attempt = 0
                    logger.info("QQ 正向 WebSocket 已连接 url={}", safe_url)
                    async for frame in ws:
                        await self._handle_frame(frame)
            except asyncio.CancelledError:
                raise
            except (OSError, WebSocketException, TimeoutError, RuntimeError, ValueError) as exc:
                logger.warning(
                    "QQ 正向 WebSocket 断开 ({}): {}",
                    type(exc).__name__,
                    sanitize_qq_text(str(exc), self.credentials),
                )
            finally:
                self.connected = False
                self.error = "reconnecting"
                self._ws = None
                self._fail_pending()
            delay = min(60.0, float(2 ** min(attempt, 6)))
            attempt += 1
            logger.info("QQ 正向 WebSocket 将在 {:.0f}s 后第 {} 次重连", delay, attempt)
            await self.sleep_fn(delay)

    def _is_authorized_ws(self, websocket: WebSocket) -> bool:
        if not self.credentials.ready:
            return False
        candidate = _extract_bearer(websocket.headers.get("authorization", ""))
        if not candidate:
            candidate = websocket.query_params.get("access_token", "").strip()
        return bool(candidate) and hmac.compare_digest(
            candidate.encode("utf-8"),
            self.credentials.token.encode("utf-8"),
        )

    async def _receive_reverse_loop(self, websocket: WebSocket) -> None:
        while True:
            message = await websocket.receive()
            if message["type"] == "websocket.disconnect":
                return
            if message["type"] != "websocket.receive":
                continue
            raw: str | bytes | None = message.get("text")
            if raw is None:
                raw = message.get("bytes")
            if raw is not None:
                await self._handle_frame(raw)

    async def handle_reverse_ws(self, websocket: WebSocket) -> None:
        """处理协议端发起的 OneBot v11 反向 WebSocket 接入与鉴权。"""
        if not self._is_authorized_ws(websocket):
            logger.warning("QQ 反向 WebSocket 鉴权失败，已拒绝连接 path={}", self.config.reverse_path)
            await websocket.close(code=1008)
            return
        await websocket.accept()
        self._reverse_gen += 1
        my_gen = self._reverse_gen
        old_ws = self._ws
        if old_ws is not None and old_ws is not websocket:
            self._fail_pending()
        self._ws = websocket
        self.connected = True
        self.error = None
        self._reverse_task = asyncio.current_task()
        if old_ws is not None and old_ws is not websocket:
            await _ws_close(old_ws, code=1000)
        logger.info("QQ 反向 WebSocket 已接入 path={}", self.config.reverse_path)
        try:
            await self._receive_reverse_loop(websocket)
        except WebSocketDisconnect:
            logger.warning("QQ 反向 WebSocket 连接已断开 path={}", self.config.reverse_path)
        except (OSError, RuntimeError, ValueError) as exc:
            logger.warning(
                "QQ 反向 WebSocket 读取异常 ({}): {}",
                type(exc).__name__,
                sanitize_qq_text(str(exc), self.credentials),
            )
        finally:
            await _ws_close(websocket)
            if self._reverse_gen == my_gen:
                self.connected = False
                self.error = "reconnecting"
                self._ws = None
                self._reverse_task = None
                self._fail_pending()

    @staticmethod
    async def _read_download_response(resp: httpx.Response, limit: int) -> bytes:
        if resp.url.scheme not in {"http", "https"}:
            raise ValueError("重定向协议非法")
        if resp.status_code != 200:
            raise ValueError(f"资源下载状态异常: {resp.status_code}")
        raw_len = resp.headers.get("content-length")
        if raw_len is not None and raw_len.isdigit() and int(raw_len) > limit:
            raise TooLarge
        buf = bytearray()
        async for chunk in resp.aiter_bytes(65536):
            if len(buf) + len(chunk) > limit:
                raise TooLarge
            buf.extend(chunk)
        return bytes(buf)

    async def download_url(self, url: str, limit: int) -> bytes:
        """流式下载 HTTP/HTTPS 资源并严格限制最大字节数。"""
        if not url.startswith(("http://", "https://")):
            raise ValueError("仅支持 HTTP/HTTPS 资源地址")
        try:
            async with self._get_http().stream("GET", url) as resp:
                return await self._read_download_response(resp, limit)
        except TooLarge:
            raise
        except (httpx.HTTPError, ValueError) as exc:
            logger.warning(
                "QQ 附件下载失败 ({}): {}",
                type(exc).__name__,
                sanitize_qq_text(str(exc), self.credentials),
            )
            raise ValueError("QQ 附件下载失败") from exc


def resolve_ws_mode_status(client: OneBotClient, mode: Literal["forward", "reverse"]) -> str:
    """生成连接器未连上时的可读状态标识。"""
    if not client.credentials.ready:
        return "missing_credentials: " + ", ".join(client.credentials.missing)
    if client.connected:
        return "connected"
    if mode == "reverse" and client.error is None:
        return "waiting_connection"
    return client.error or "reconnecting"
