"""QQ OneBot v11 出站连接器：支持按段落分片、回复原消息与主动推送。"""

from __future__ import annotations

from datetime import timedelta
from typing import Any

from ello.connectors import Delivery, DeliveryError, split_paragraphs
from ello.core.connectors import QQConfig

from .client import OneBotClient


class QQSender:
    """QQ 出站投递器：将待发送分片转换为 OneBot v11 私聊消息并发送。"""

    name = "qq"

    def __init__(self, config: QQConfig, client: OneBotClient) -> None:
        self.config = config
        self.client = client
        self.limit = config.max_message_chars
        self.dedupe_window: timedelta | None = timedelta(minutes=config.dedupe_window_minutes)

    def split(self, text: str) -> list[str]:
        """按段落与字符上限切分出站文本。"""
        return split_paragraphs(text, self.limit)

    async def send(self, delivery: Delivery) -> str | None:
        """发送单条分片消息，回复类消息首片附带 reply 段，主动消息直接私聊推送。"""
        if not self.client.credentials.ready or not self.client.credentials.owners:
            raise DeliveryError("rejected", retryable=True)
        owner_id = self.client.resolve_target(delivery.reply_to)
        is_reply = delivery.kind in {"reply", "message"}
        if is_reply and not delivery.reply_to:
            raise DeliveryError("rejected", retryable=False)

        segments: list[dict[str, Any]] = []
        if is_reply and delivery.reply_to and delivery.part == 0:
            segments.append({"type": "reply", "data": {"id": str(delivery.reply_to)}})
        segments.append({"type": "text", "data": {"text": delivery.text}})

        await self.client.pace_send()
        data = await self.client.call_action("send_private_msg", {"user_id": owner_id, "message": segments})
        mid = data.get("message_id")
        if mid is None or isinstance(mid, bool) or not str(mid):
            raise DeliveryError("unknown")
        return str(mid)
