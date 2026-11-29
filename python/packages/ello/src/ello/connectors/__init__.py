"""外部平台连接器抽象端口、消息分片与投递错误语义。"""

from dataclasses import dataclass
from datetime import timedelta
from typing import Literal, Protocol

from ello.services.inbox import Inbox


class ConnectorSource(Protocol):
    """外部连接器入站接收端口。"""

    name: str  # "feishu" | "qq" | "app"

    async def run(self, inbox: "Inbox") -> None:
        """一直运行到被取消；收到的每条消息校验后调用 inbox.write(...)，写完立即返回连接器侧确认。"""
        ...


@dataclass(frozen=True)
class Delivery:
    """单个待投递分片的数据载体。"""

    outbox_id: int
    part: int
    idem_key: str
    session_id: str
    kind: str
    text: str
    reply_to: str | None


class DeliveryError(Exception):
    """连接器投递失败异常，区分明确拒绝与不确定结果。"""

    def __init__(self, outcome: Literal["rejected", "unknown"], retryable: bool = True) -> None:
        super().__init__(outcome)
        self.outcome, self.retryable = outcome, retryable

    outcome: Literal["rejected", "unknown"]
    # rejected：连接器明确声明没有受理这一次请求，或者请求根本没有发出去；只证明这一次没送达
    # unknown：请求可能已经到达连接器
    retryable: bool  # 只对 rejected 有意义：同一个幂等键再试一次有没有可能成功


class ConnectorSender(Protocol):
    """外部连接器出站投递端口。"""

    name: str
    dedupe_window: timedelta | None  # 连接器按幂等键去重的时长；None 表示发送没有副作用（App）

    def split(self, text: str) -> list[str]:
        """把一行 outbox 的文字拆成分片；写入 outbox 时调用一次。"""
        ...

    async def send(self, delivery: Delivery) -> str | None:
        """投递一个分片；返回连接器侧的消息 ID（没有就返回 None）。失败抛 DeliveryError。"""
        ...


class AppSender:
    """App 内置外发连接器（无外部副作用，由控制面变更通知前端）。"""

    name = "app"
    dedupe_window: timedelta | None = None

    def split(self, text: str) -> list[str]:
        """App 端不分片，原样返回单元素列表。"""
        return [text]

    async def send(self, delivery: Delivery) -> str | None:
        """App 消息持久化即完成投递，无需外部发送。"""
        return None


def split_paragraphs(text: str, limit: int = 4000) -> list[str]:
    """按段落与字符上限切分出站文本，确保至少返回一个分片。"""
    parts: list[str] = []
    current = ""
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
