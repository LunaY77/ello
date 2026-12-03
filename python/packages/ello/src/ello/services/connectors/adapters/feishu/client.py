# pyright: strict
"""飞书开放平台异步客户端：纯 httpx 连接池、按 peer_id 投递与结构化探针。"""

from __future__ import annotations

import asyncio
import hashlib
import json
import time
from collections.abc import Callable, Mapping
from typing import Any, cast
from urllib.parse import quote

import httpx

from ello.core.logging import log

from ...errors import ConnectorError, DeliveryError
from ...protocol import AdapterProbeResult, DeliveryReceipt, OutboundPayload, utc_now_iso

FEISHU_DEFAULT_BASE_URL = "https://open.feishu.cn/open-apis/"

CONTENT_ERROR_CODES: frozenset[int] = frozenset({230001, 230025, 99992402})

REFUSED_ERROR_CODES: frozenset[int] = frozenset(
    {
        99991672,
        230002,
        230006,
        230011,
        230013,
        230015,
        230017,
        230018,
        230019,
        230022,
        230027,
        230028,
        230029,
        230034,
        230035,
        230036,
        230038,
        230050,
        230053,
        230054,
        230055,
        230071,
        230072,
        230075,
        230099,
        230111,
        232009,
    }
)

RATE_LIMIT_CODES: frozenset[int] = frozenset({230020, 99991400})
TOKEN_INVALID_CODES: frozenset[int] = frozenset({99991661, 99991663, 99991664})


class ResourceTooLargeError(ConnectorError):
    """下载飞书消息附件超过配置大小上限时抛出。"""

    error_code = "FEISHU_RESOURCE_TOO_LARGE"
    http_status = 413
    retryable = False
    default_message = "Feishu resource exceeds configured size limit."


class FeishuApiClient:
    """飞书开放平台纯异步 HTTP 客户端：复用连接池、自动刷新令牌并泛化支持任意 `peer_id` 路由。"""

    def __init__(
        self,
        *,
        app_id: str,
        app_secret: str,
        base_url: str = FEISHU_DEFAULT_BASE_URL,
        transport: httpx.AsyncBaseTransport | None = None,
        timeout_sec: float = 15.0,
        clock: Callable[[], float] = time.monotonic,
    ) -> None:
        self._app_id = app_id.strip()
        self._app_secret = app_secret.strip()
        self._base_url = base_url if base_url.endswith("/") else f"{base_url}/"
        self._transport = transport
        self._timeout_sec = timeout_sec
        self._clock = clock
        self._lock = asyncio.Lock()
        self._token = ""
        self._expires_at = 0.0
        self._client: httpx.AsyncClient | None = None

    @property
    def is_configured(self) -> bool:
        """凭据 `app_id` 与 `app_secret` 是否均已就绪。"""
        return bool(self._app_id and self._app_secret)

    @property
    def is_client_open(self) -> bool:
        """底层 `httpx.AsyncClient` 连接池当前是否处于打开状态。"""
        return self._client is not None and not self._client.is_closed

    def _get_client(self) -> httpx.AsyncClient:
        if self._client is None or self._client.is_closed:
            self._client = httpx.AsyncClient(
                base_url=self._base_url,
                transport=self._transport,
                timeout=self._timeout_sec,
                trust_env=False,
            )
        return self._client

    async def aclose(self) -> None:
        """幂等关闭底层异步 HTTP 连接池并清空缓存令牌。"""
        client = self._client
        self._client = None
        self._token = ""
        self._expires_at = 0.0
        if client is not None and not client.is_closed:
            await client.aclose()
            log.debug("FeishuApiClient 已关闭异步 HTTP 连接池", event_name="feishu_client_closed")

    async def _invalidate_token(self, stale_token: str) -> None:
        async with self._lock:
            if self._token == stale_token:
                self._token = ""
                self._expires_at = 0.0

    async def fetch_token(self, *, force_refresh: bool = False) -> str:
        """获取有效 `tenant_access_token`，支持提前 60 秒续期与并发互斥保护。"""
        async with self._lock:
            if not self.is_configured:
                raise DeliveryError(
                    "rejected",
                    retryable=False,
                    error_code="FEISHU_CREDENTIALS_MISSING",
                    message="Feishu app_id or app_secret is missing.",
                )
            if not force_refresh and self._token and self._clock() < self._expires_at:
                return self._token
            self._token = ""
            self._expires_at = 0.0
            try:
                response = await self._get_client().post(
                    "auth/v3/tenant_access_token/internal",
                    json={"app_id": self._app_id, "app_secret": self._app_secret},
                )
                raw_data: object = response.json()
            except (httpx.HTTPError, ValueError) as exc:
                log.warning(
                    "飞书获取 tenant_access_token 失败",
                    event_name="feishu_token_fetch_failed",
                    error_type=type(exc).__name__,
                )
                raise DeliveryError(
                    "rejected",
                    retryable=True,
                    error_code="FEISHU_TOKEN_ERROR",
                    message=f"Failed to fetch Feishu tenant_access_token ({type(exc).__name__}).",
                ) from exc

            if not isinstance(raw_data, dict):
                raise DeliveryError(
                    "rejected",
                    retryable=True,
                    error_code="FEISHU_TOKEN_INVALID_RESPONSE",
                    message="Feishu token endpoint returned a non-object response.",
                )
            data = cast(dict[str, object], raw_data)
            token_val = data.get("tenant_access_token")
            expire_val = data.get("expire")
            if response.status_code != 200 or data.get("code") != 0 or not isinstance(token_val, str) or not token_val:
                log.warning(
                    "飞书 tenant_access_token 请求被拒绝",
                    event_name="feishu_token_rejected",
                    status_code=response.status_code,
                    code=data.get("code"),
                )
                raise DeliveryError(
                    "rejected",
                    retryable=response.status_code >= 500 or response.status_code == 429,
                    error_code=f"FEISHU_AUTH_{data.get('code', response.status_code)}",
                    message="Feishu rejected tenant_access_token request.",
                )
            expire_sec = expire_val if isinstance(expire_val, int) else 0
            self._expires_at = self._clock() + max(0, expire_sec - 60)
            self._token = token_val
            log.debug("飞书 tenant_access_token 已刷新", event_name="feishu_token_refreshed", expires_in_s=expire_sec)
            return self._token

    async def _post_once(
        self,
        path: str,
        body: Mapping[str, object],
        params: Mapping[str, str] | None,
        token: str,
    ) -> tuple[int, dict[str, Any]] | None:
        try:
            response = await self._get_client().post(
                path,
                params=params,
                json=body,
                headers={"Authorization": f"Bearer {token}"},
            )
        except (httpx.ConnectError, httpx.ConnectTimeout, httpx.PoolTimeout) as exc:
            log.warning(
                "飞书连接失败",
                event_name="feishu_connect_error",
                path=path,
                error_type=type(exc).__name__,
            )
            raise DeliveryError(
                "rejected",
                retryable=True,
                error_code="FEISHU_CONNECT_ERROR",
                message=f"Feishu connection failed ({type(exc).__name__}).",
            ) from exc
        except httpx.HTTPError as exc:
            log.warning(
                "飞书传输异常",
                event_name="feishu_transport_error",
                path=path,
                error_type=type(exc).__name__,
            )
            raise DeliveryError(
                "unknown",
                retryable=True,
                error_code="FEISHU_TRANSPORT_ERROR",
                message=f"Feishu transport error ({type(exc).__name__}).",
            ) from exc

        status = response.status_code
        if status == 401:
            return None
        if status == 429:
            raise DeliveryError("rejected", retryable=True, error_code="FEISHU_RATE_LIMITED", message="Rate limited.")
        if status >= 500:
            raise DeliveryError("unknown", retryable=True, error_code=f"FEISHU_HTTP_{status}", message="Server error.")

        try:
            raw_data: object = response.json()
        except ValueError as exc:
            raise DeliveryError(
                "unknown",
                retryable=False,
                error_code="FEISHU_INVALID_JSON",
                message="Feishu returned malformed JSON.",
            ) from exc
        if not isinstance(raw_data, dict):
            raise DeliveryError("unknown", retryable=False, error_code="FEISHU_NON_OBJECT", message="Non-object JSON.")

        data = cast(dict[str, Any], raw_data)
        code = data.get("code")
        if isinstance(code, int) and code in TOKEN_INVALID_CODES:
            return None
        return status, data

    async def post(
        self,
        path: str,
        body: Mapping[str, object],
        params: Mapping[str, str] | None = None,
    ) -> tuple[int, dict[str, Any]]:
        """发送 POST 请求至飞书开放平台，遇令牌失效自动刷新并重试一次。"""
        for attempt in range(2):
            token = await self.fetch_token(force_refresh=attempt > 0)
            result = await self._post_once(path, body, params, token)
            if result is not None:
                return result
            if attempt == 0:
                log.warning("飞书令牌失效，刷新后重试", event_name="feishu_token_invalid_retry", path=path)
                await self._invalidate_token(token)
        raise DeliveryError("rejected", retryable=True, error_code="FEISHU_TOKEN_RETRY_EXHAUSTED")

    async def send_message(self, peer_id: str, payload: OutboundPayload) -> DeliveryReceipt:
        """按 `peer_id`（`open_id`）或 `reply_to` 幂等发送消息，富文本受限时自动降级纯文本。"""
        uuid = hashlib.sha256(payload.idem_key.encode("utf-8")).hexdigest()[:32]
        use_reply = payload.kind == "reply" and bool(payload.reply_to)
        if use_reply:
            path = f"im/v1/messages/{quote(payload.reply_to or '', safe='')}/reply"
            params: Mapping[str, str] | None = None
        else:
            if not peer_id.strip():
                raise DeliveryError(
                    "rejected",
                    retryable=False,
                    error_code="FEISHU_MISSING_PEER_ID",
                    message="Target peer_id (open_id) is required.",
                )
            path = "im/v1/messages"
            params = {"receive_id_type": "open_id"}

        for msg_type in ("post", "text"):
            content: dict[str, object] = (
                {"zh_cn": {"title": "", "content": [[{"tag": "md", "text": payload.text}]]}}
                if msg_type == "post"
                else {"text": payload.text}
            )
            body: dict[str, object] = {
                "msg_type": msg_type,
                "content": json.dumps(content, ensure_ascii=False),
                "uuid": uuid,
            }
            if not use_reply:
                body["receive_id"] = peer_id

            status, data = await self.post(path, body, params)
            receipt = self._interpret_send_response(status, data, msg_type=msg_type, peer_id=peer_id)
            if receipt is not None:
                return receipt

        raise DeliveryError("unknown", retryable=False, error_code="FEISHU_SEND_UNKNOWN")

    @staticmethod
    def _interpret_send_response(
        status: int,
        data: Mapping[str, Any],
        *,
        msg_type: str,
        peer_id: str,
    ) -> DeliveryReceipt | None:
        code = data.get("code")
        if status == 200 and code == 0:
            raw_receipt = data.get("data")
            message_id = (
                cast(dict[str, object], raw_receipt).get("message_id") if isinstance(raw_receipt, dict) else None
            )
            if isinstance(message_id, str) and message_id:
                return DeliveryReceipt(
                    external_message_id=message_id,
                    delivered_at=utc_now_iso(),
                    metadata={"msg_type": msg_type, "peer_id": peer_id},
                )
        if status in (200, 400, 403) and isinstance(code, int):
            if code in RATE_LIMIT_CODES:
                raise DeliveryError("rejected", retryable=True, error_code=f"FEISHU_{code}", message="Rate limited.")
            if msg_type == "post" and code in CONTENT_ERROR_CODES:
                return None
            if code in CONTENT_ERROR_CODES or code in REFUSED_ERROR_CODES:
                raise DeliveryError(
                    "rejected",
                    retryable=False,
                    error_code=f"FEISHU_{code}",
                    message=f"Feishu refused message (code={code}).",
                )
        raise DeliveryError(
            "unknown",
            retryable=False,
            error_code=f"FEISHU_UNEXPECTED_{code}",
            message=f"Unexpected Feishu response (status={status}, code={code}).",
        )

    async def reaction(self, message_id: str, emoji_type: str) -> None:
        """为指定飞书消息添加表情回应。"""
        status, data = await self.post(
            f"im/v1/messages/{quote(message_id, safe='')}/reactions",
            {"reaction_type": {"emoji_type": emoji_type}},
        )
        if status != 200 or data.get("code") != 0:
            raise ValueError(f"Feishu reaction failed (status={status}, code={data.get('code')})")

    async def probe(self) -> AdapterProbeResult:
        """通过换取 `tenant_access_token` 执行飞书凭据与连通性非破坏性自检。"""
        started = self._clock()
        if not self.is_configured:
            return AdapterProbeResult(
                ok=False,
                kind="feishu",
                latency_ms=0,
                error="missing_credentials: app_id and app_secret are required",
                capabilities=("dm", "reply", "rich_text", "reactions"),
            )
        try:
            await self.fetch_token(force_refresh=True)
        except DeliveryError as exc:
            elapsed_ms = max(0, int((self._clock() - started) * 1000))
            return AdapterProbeResult(
                ok=False,
                kind="feishu",
                latency_ms=elapsed_ms,
                error=f"{exc.error_code}: {exc.message}",
                capabilities=("dm", "reply", "rich_text", "reactions"),
            )
        elapsed_ms = max(0, int((self._clock() - started) * 1000))
        return AdapterProbeResult(
            ok=True,
            kind="feishu",
            latency_ms=elapsed_ms,
            detail="tenant_access_token_verified",
            capabilities=("dm", "reply", "rich_text", "reactions"),
        )


__all__ = [
    "CONTENT_ERROR_CODES",
    "FEISHU_DEFAULT_BASE_URL",
    "RATE_LIMIT_CODES",
    "REFUSED_ERROR_CODES",
    "TOKEN_INVALID_CODES",
    "FeishuApiClient",
    "ResourceTooLargeError",
]
