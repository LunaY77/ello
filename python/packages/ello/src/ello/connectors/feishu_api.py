"""飞书开放平台的请求边界；基于官方 lark-oapi 与连接池管理令牌与响应分类。"""

import asyncio
import hashlib
import importlib
import json
import os
import time
from collections.abc import Callable, Mapping
from datetime import timedelta
from typing import Any, cast
from urllib.parse import quote

import httpx
from loguru import logger

from ello.core.connectors import FeishuConfig
from ello.core.settings import resolve_env_ref

from . import Delivery, DeliveryError, split_paragraphs

# https://open.feishu.cn/document/server-docs/im-v1/message/create.md 和同目录 reply.md
# 参数非法、富文本大小超限：只有这两种拒绝值得换用纯文本。
CONTENT = {230001, 230025, 99992402}
# 接收人或会话无效、机器人或租户无权限、资源不可见、内容审查不通过等明确拒绝。
REFUSED = {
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
RATE = {230020, 99991400}
# tenant_access_token 缺失、过期或失效错误码，触发清缓存刷新重试。
TOKEN_INVALID_CODES = {99991661, 99991663, 99991664}
BASE = "https://open.feishu.cn/open-apis/"


class Credentials:
    """飞书应用凭据与用户白名单解析结果。"""

    def __init__(self, config: FeishuConfig, environ: Mapping[str, str] = os.environ) -> None:
        self.app = resolve_env_ref(f"${{{config.app_id_env}}}", environ)
        self.secret = resolve_env_ref(f"${{{config.app_secret_env}}}", environ)
        self.owners = tuple(resolve_env_ref(s, environ) for s in config.owner_open_ids)
        self.missing = [
            name for name, value in ((config.app_id_env, self.app), (config.app_secret_env, self.secret)) if not value
        ]
        self.missing.extend(
            s[2:-1]
            for s, owner in zip(config.owner_open_ids, self.owners, strict=True)
            if s.startswith("${") and not owner.startswith("ou_")
        )
        self.ready = not self.missing


class TooLarge(Exception):
    """下载资源超过配置或图片大小上限。"""


class FeishuAPI:
    """飞书开放平台异步客户端：复用连接池、自动刷新令牌并分类错误。"""

    def __init__(
        self,
        credentials: Credentials,
        transport: httpx.AsyncBaseTransport | None = None,
        clock: Callable[[], float] = time.monotonic,
    ) -> None:
        self.credentials = credentials
        self.transport = transport
        self.clock = clock
        lark: Any = importlib.import_module("lark_oapi")
        self.sdk_client: Any = (
            lark.Client.builder()
            .app_id(credentials.app or "")
            .app_secret(credentials.secret or "")
            .log_level(lark.LogLevel.ERROR)
            .build()
        )
        self._lock = asyncio.Lock()
        self._token = ""
        self._expires = 0.0
        self._client: httpx.AsyncClient | None = None

    def _get_client(self) -> httpx.AsyncClient:
        if self._client is None or self._client.is_closed:
            self._client = httpx.AsyncClient(
                base_url=BASE,
                transport=self.transport,
                timeout=15,
                trust_env=False,
            )
        return self._client

    async def aclose(self) -> None:
        """关闭复用的异步 HTTP 连接池。"""
        if self._client is not None and not self._client.is_closed:
            await self._client.aclose()
        self._client = None

    async def _invalidate_token(self, stale_token: str) -> None:
        async with self._lock:
            if self._token == stale_token:
                self._token = ""
                self._expires = 0.0

    async def token(self, *, force_refresh: bool = False) -> str:
        """获取有效 tenant_access_token；支持过期提前刷新与强制刷新。"""
        async with self._lock:
            if not self.credentials.ready:
                raise DeliveryError("rejected")
            if not force_refresh and self._token and self.clock() < self._expires:
                return self._token
            self._token = ""
            self._expires = 0.0
            try:
                response = await self._get_client().post(
                    "auth/v3/tenant_access_token/internal",
                    json={"app_id": self.credentials.app, "app_secret": self.credentials.secret},
                )
                raw_data: object = response.json()
            except (httpx.HTTPError, ValueError) as exc:
                logger.warning("飞书获取 tenant_access_token 失败: {}", type(exc).__name__)
                # 此时消息请求一定还没有发出。
                raise DeliveryError("rejected") from exc
            if not isinstance(raw_data, dict):
                logger.warning("飞书获取 tenant_access_token 失败: 响应非对象")
                raise DeliveryError("rejected")
            data = cast(dict[str, object], raw_data)
            token_val = data.get("tenant_access_token")
            expire_val = data.get("expire")
            if response.status_code != 200 or data.get("code") != 0 or not isinstance(token_val, str) or not token_val:
                logger.warning(
                    "飞书获取 tenant_access_token 失败 (status={}, code={})", response.status_code, data.get("code")
                )
                raise DeliveryError("rejected")
            expire_sec = expire_val if isinstance(expire_val, int) else 0
            self._expires = self.clock() + max(0, expire_sec - 60)
            self._token = token_val
            logger.debug("飞书 tenant_access_token 已刷新 (expires_in={}s)", expire_sec)
            return self._token

    async def _post_once(
        self, path: str, body: Mapping[str, object], params: Mapping[str, str] | None, token: str
    ) -> tuple[int, dict[str, Any]] | None:
        try:
            response = await self._get_client().post(
                path,
                params=params,
                json=body,
                headers={"Authorization": f"Bearer {token}"},
            )
        except (httpx.ConnectError, httpx.ConnectTimeout, httpx.PoolTimeout) as exc:
            logger.warning("飞书请求连接失败 ({}): {}", path, type(exc).__name__)
            raise DeliveryError("rejected") from exc
        except httpx.HTTPError as exc:
            logger.warning("飞书请求传输异常 ({}): {}", path, type(exc).__name__)
            raise DeliveryError("unknown") from exc

        status = response.status_code
        if status == 401:
            return None
        if status == 429:
            raise DeliveryError("rejected")
        if status >= 500:
            raise DeliveryError("unknown")

        try:
            raw_data: object = response.json()
        except ValueError as exc:
            logger.warning("飞书响应 JSON 解析失败 ({}): {}", path, exc)
            raise DeliveryError("unknown") from exc
        if not isinstance(raw_data, dict):
            logger.warning("飞书响应结构非对象 ({})", path)
            raise DeliveryError("unknown")

        data = cast(dict[str, Any], raw_data)
        code = data.get("code")
        if isinstance(code, int) and code in TOKEN_INVALID_CODES:
            return None
        return status, data

    async def post(
        self, path: str, body: Mapping[str, object], params: Mapping[str, str] | None = None
    ) -> tuple[int, dict[str, Any]]:
        """向飞书开放平台发送 POST 请求；遇令牌失效自动清缓存并重试一次。"""
        for attempt in range(2):
            token = await self.token(force_refresh=attempt > 0)
            result = await self._post_once(path, body, params, token)
            if result is not None:
                return result
            if attempt == 0:
                logger.warning("飞书 tenant_access_token 已失效，刷新后重试 ({})", path)
                await self._invalidate_token(token)
        raise DeliveryError("rejected")

    async def reaction(self, mid: str, emoji: str) -> None:
        """为消息添加表情回应。"""
        status, data = await self.post(
            f"im/v1/messages/{quote(mid, safe='')}/reactions",
            {"reaction_type": {"emoji_type": emoji}},
        )
        if status != 200 or data.get("code") != 0:
            raise ValueError("表情回应失败")

    @staticmethod
    async def _read_resource(r: httpx.Response, limit: int) -> bytes:
        is_json_err = "application/json" in r.headers.get("content-type", "") and "content-disposition" not in r.headers
        if r.status_code != 200 or is_json_err:
            raise ValueError(f"飞书资源下载状态异常: {r.status_code}")
        if int(r.headers.get("content-length", 0)) > limit:
            raise TooLarge
        buf = bytearray()
        async for chunk in r.aiter_bytes(65536):
            if len(buf) + len(chunk) > limit:
                raise TooLarge
            buf.extend(chunk)
        return bytes(buf)

    async def resource(self, mid: str, key: str, kind: str, limit: int) -> bytes:
        """流式下载飞书消息资源，按字节上限拦截超限附件。"""
        path = f"im/v1/messages/{quote(mid, safe='')}/resources/{quote(key, safe='')}"
        for attempt in range(2):
            token = await self.token(force_refresh=attempt > 0)
            headers = {"Authorization": f"Bearer {token}"}
            try:
                async with self._get_client().stream("GET", path, params={"type": kind}, headers=headers) as r:
                    if r.status_code == 401 and attempt == 0:
                        logger.warning("飞书资源下载返回 401，刷新 tenant_access_token 后重试 (mid={})", mid)
                        await self._invalidate_token(token)
                        continue
                    return await self._read_resource(r, limit)
            except TooLarge:
                raise
            except (httpx.HTTPError, ValueError) as exc:
                logger.warning("飞书资源下载失败 (mid={}, kind={}): {}", mid, kind, exc)
                raise ValueError("飞书资源下载失败") from exc
        raise ValueError("飞书资源下载失败")


class FeishuSender:
    """飞书出站连接器：支持分片、富文本降级纯文本与幂等发送。"""

    name = "feishu"

    def __init__(self, config: FeishuConfig, api: FeishuAPI) -> None:
        self.api = api
        self.limit = config.chunk_chars
        self.dedupe_window: timedelta | None = timedelta(minutes=config.dedupe_window_minutes)

    def split(self, text: str) -> list[str]:
        """按段落与字符上限切分出站文本。"""
        return split_paragraphs(text, self.limit)

    async def send(self, delivery: Delivery) -> str:
        """发送单条分片消息，优先使用富文本 post 并在内容受限时降级 text。"""
        uuid = hashlib.sha256(delivery.idem_key.encode()).hexdigest()[:32]
        reply = delivery.kind in {"reply", "message"}
        if reply and not delivery.reply_to:
            raise DeliveryError("rejected", False)
        path = f"im/v1/messages/{quote(delivery.reply_to or '', safe='')}/reply" if reply else "im/v1/messages"
        for kind in ("post", "text"):
            text = delivery.text
            content: dict[str, object] = (
                {"zh_cn": {"title": "", "content": [[{"tag": "md", "text": text}]]}}
                if kind == "post"
                else {"text": text}
            )
            body: dict[str, object] = {
                "msg_type": kind,
                "content": json.dumps(content, ensure_ascii=False),
                "uuid": uuid,
            }
            if not reply:
                body["receive_id"] = self.api.credentials.owners[0]
            status, data = await self.api.post(path, body, None if reply else {"receive_id_type": "open_id"})
            code = data.get("code")
            if status == 200 and code == 0:
                receipt = data.get("data")
                mid = cast(dict[str, object], receipt).get("message_id") if isinstance(receipt, dict) else None
                if isinstance(mid, str) and mid:
                    return mid
            if status in {200, 400, 403} and isinstance(code, int):
                if code in RATE:
                    raise DeliveryError("rejected")
                if kind == "post" and code in CONTENT:
                    continue
                if code in CONTENT | REFUSED:
                    raise DeliveryError("rejected", False)
            raise DeliveryError("unknown")
        raise DeliveryError("unknown")
