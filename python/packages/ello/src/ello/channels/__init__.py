from dataclasses import dataclass
from datetime import timedelta
from typing import Literal, Protocol

from ello.services.inbox import Inbox


class ChannelSource(Protocol):
    name: str  # "feishu" | "app"

    async def run(self, inbox: "Inbox") -> None:
        """一直运行到被取消；收到的每条消息校验后调用 inbox.write(...)，写完立即返回渠道侧的确认。"""
        ...


@dataclass(frozen=True)
class Delivery:
    outbox_id: int
    part: int
    idem_key: str
    session_id: str
    kind: str
    text: str
    reply_to: str | None


class DeliveryError(Exception):
    def __init__(self, outcome: Literal["rejected", "unknown"], retryable: bool = True):
        super().__init__(outcome)
        self.outcome, self.retryable = outcome, retryable

    outcome: Literal["rejected", "unknown"]
    # rejected：渠道明确声明没有受理这一次请求，或者请求根本没有发出去；只证明这一次没送达
    # unknown：请求可能已经到了渠道
    retryable: bool  # 只对 rejected 有意义：同一个幂等键再试一次有没有可能成功


class ChannelSender(Protocol):
    name: str
    dedupe_window: timedelta | None  # 渠道按幂等键去重的时长；None 表示发送没有副作用（App）

    def split(self, text: str) -> list[str]:
        """把一行 outbox 的文字拆成分片；写入 outbox 时调用一次（§2.6）。"""
        ...

    async def send(self, delivery: Delivery) -> str | None:
        """投递一个分片；返回渠道侧的消息 ID（没有就返回 None）。失败抛 DeliveryError。"""
        ...


class AppSender:
    name = "app"
    dedupe_window: timedelta | None = None

    def split(self, text: str) -> list[str]:
        return [text]

    async def send(self, delivery: Delivery) -> str | None:
        return None


def split_paragraphs(text: str, limit: int = 4000) -> list[str]:
    parts, current = [], ""
    for line in text.splitlines(keepends=True):
        if current and len(current) + len(line) > limit:
            parts.append(current)
            current = ""
        for start in range(0, len(line), limit):
            piece = line[start : start + limit]
            if len(piece) == limit:
                parts.append(piece)
            else:
                current += piece
    return [*parts, current] if current or not parts else parts
