"""飞书开放平台的请求边界；不把响应原文和凭据带出边界。"""

import asyncio
import hashlib
import json
import os
import time
from collections.abc import Mapping
from datetime import timedelta
from urllib.parse import quote

import httpx
from loguru import logger

from ello.core.settings import FeishuConfig, resolve_env_ref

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
BASE = "https://open.feishu.cn/open-apis/"


class Credentials:
    def __init__(self, config: FeishuConfig, environ: Mapping[str, str] = os.environ):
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
    pass


class FeishuAPI:
    def __init__(
        self, credentials: Credentials, transport: httpx.AsyncBaseTransport | None = None, clock=time.monotonic
    ):
        self.credentials, self.transport, self.clock = credentials, transport, clock
        self._lock = asyncio.Lock()
        self._token = ""
        self._expires = 0.0

    def client(self):
        return httpx.AsyncClient(base_url=BASE, transport=self.transport, timeout=15, trust_env=False)

    async def token(self) -> str:
        async with self._lock:
            if not self.credentials.ready:
                raise DeliveryError("rejected")
            if self._token and self.clock() < self._expires:
                return self._token
            try:
                async with self.client() as client:
                    r = await client.post(
                        "auth/v3/tenant_access_token/internal",
                        json={"app_id": self.credentials.app, "app_secret": self.credentials.secret},
                    )
                data = r.json()
                if r.status_code != 200 or data.get("code") != 0 or not data.get("tenant_access_token"):
                    raise ValueError
                self._expires = self.clock() + max(0, int(data["expire"]) - 60)
                self._token = data["tenant_access_token"]
                return self._token
            except Exception as exc:
                logger.warning("飞书获取 tenant_access_token 失败: {}", type(exc).__name__)
            # 此时消息请求一定还没有发出。
            raise DeliveryError("rejected")

    async def post(self, path, body, params=None):
        token = await self.token()
        try:
            async with self.client() as client:
                response = await client.post(
                    path, params=params, json=body, headers={"Authorization": f"Bearer {token}"}
                )
            status = response.status_code
            if status == 429:
                raise DeliveryError("rejected")
            if status >= 500:
                raise DeliveryError("unknown")
            data = response.json()
            if not isinstance(data, dict):
                raise ValueError
            return status, data
        except DeliveryError:
            raise
        except (httpx.ConnectError, httpx.ConnectTimeout, httpx.PoolTimeout) as exc:
            logger.warning("飞书请求连接失败 ({}): {}", path, type(exc).__name__)
            error = DeliveryError("rejected")
        except Exception:
            logger.exception("飞书请求异常 ({})", path)
            error = DeliveryError("unknown")
        raise error

    async def reaction(self, mid: str, emoji: str):
        status, data = await self.post(
            f"im/v1/messages/{quote(mid, safe='')}/reactions", {"reaction_type": {"emoji_type": emoji}}
        )
        if status != 200 or data.get("code") != 0:
            raise ValueError("表情回应失败")

    async def resource(self, mid: str, key: str, kind: str, limit: int) -> bytes:
        path = f"im/v1/messages/{quote(mid, safe='')}/resources/{quote(key, safe='')}"
        headers = {"Authorization": f"Bearer {await self.token()}"}
        try:
            async with self.client() as client, client.stream("GET", path, params={"type": kind}, headers=headers) as r:
                if (
                    r.status_code != 200
                    or "application/json" in r.headers.get("content-type", "")
                    and "content-disposition" not in r.headers
                ):
                    raise ValueError
                if int(r.headers.get("content-length", 0)) > limit:
                    raise TooLarge
                buf = bytearray()
                async for chunk in r.aiter_bytes(65536):
                    if len(buf) + len(chunk) > limit:
                        raise TooLarge
                    buf.extend(chunk)
                return bytes(buf)
        except TooLarge:
            raise
        except Exception:
            logger.exception("飞书资源下载失败 (mid={}, kind={})", mid, kind)
        raise ValueError("飞书资源下载失败")


class FeishuSender:
    name = "feishu"

    def __init__(self, config: FeishuConfig, api: FeishuAPI):
        self.api = api
        self.limit = config.chunk_chars
        self.dedupe_window: timedelta | None = timedelta(minutes=config.dedupe_window_minutes)

    def split(self, text: str) -> list[str]:
        return split_paragraphs(text, self.limit)

    async def send(self, delivery: Delivery) -> str:
        uuid = hashlib.sha256(delivery.idem_key.encode()).hexdigest()[:32]
        reply = delivery.kind in {"reply", "message"}
        if reply and not delivery.reply_to:
            raise DeliveryError("rejected", False)
        path = f"im/v1/messages/{quote(delivery.reply_to or '', safe='')}/reply" if reply else "im/v1/messages"
        for kind in ("post", "text"):
            text = delivery.text
            content = (
                {"zh_cn": {"title": "", "content": [[{"tag": "md", "text": text}]]}}
                if kind == "post"
                else {"text": text}
            )
            body = dict(msg_type=kind, content=json.dumps(content, ensure_ascii=False), uuid=uuid)
            if not reply:
                body["receive_id"] = self.api.credentials.owners[0]
            status, data = await self.api.post(path, body, None if reply else {"receive_id_type": "open_id"})
            code = data.get("code")
            if status == 200 and code == 0:
                receipt = data.get("data")
                mid = receipt.get("message_id") if isinstance(receipt, dict) else None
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
        raise AssertionError
