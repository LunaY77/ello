"""SessionStore 端口：会话事实记录的存储；Session 只经它读写，不知道记录保存在哪里。"""

import re
import secrets
from collections.abc import Callable
from datetime import datetime
from typing import Protocol

from loguru import logger

from ello_agent.context import MessageLog

from .records import RunEndedData, RunStartedData, SessionHeader, SessionRecord, SessionUpdatedData
from .summary import SessionPage, SessionSummary

type WriterData = RunStartedData | RunEndedData | SessionUpdatedData


class SessionWriter(MessageLog, Protocol):
    """一个已打开会话的追加端；实现 Agent 的 MessageLog。"""

    def write(self, data: WriterData) -> None:
        """按序接收一条运行记录或会话参数更新；失败直接抛出。"""
        ...

    async def close(self) -> None:
        """持久化此前接收的全部记录并释放会话；之后不能再写入。"""
        ...


class SessionStore(Protocol):
    """会话事实记录与会话列表的存储端口。seq 由实现按接收顺序分配，从 0 开始连续。

    列表中的摘要由记录派生（`Fold`）；同一个存储同时只能有一个进程写入，未结束的运行在没有 writer
    时显示为 `interrupted`。

    `create`、`open` 被取消时不留下会话，也不占用会话：
    - 取消一次：先关闭已打开的句柄（`create` 还删除头记录），再传播取消；调用方随即重试 `open` 能成功。
    - 清理期间再次被取消：立即传播，清理在后台完成；在此之前对同一会话的 `open` 可能抛 `SessionLockedError`。
    清理本身失败（例如删除文件时的 `OSError`）时会话可能留下，失败写入诊断日志（装配根启用日志后可见）。
    """

    async def create(self, header: SessionHeader) -> SessionWriter:
        """写入头记录（seq 0）并持久化，独占该会话。

        Raises:
            FileExistsError: 已存在该 id 的会话。
        """
        ...

    async def open(self, session_id: str) -> tuple[SessionWriter, list[SessionRecord]]:
        """独占打开已有会话以继续追加，返回全部有效记录；丢弃写入中途留下的尾行。

        Raises:
            SessionNotFoundError: 没有该会话（含 id 格式不合法）。
            SessionInvalidError: 缺少头记录、版本不受支持、seq 不连续或记录不合法。
            SessionLockedError: 会话已被其他写入者占用。
        """
        ...

    async def read(self, session_id: str) -> list[SessionRecord]:
        """只读取全部有效记录：不独占、不截断、不修补，忽略写入中途留下的尾行。

        Raises:
            SessionNotFoundError: 没有该会话（含 id 格式不合法）。
            SessionInvalidError: 缺少头记录、版本不受支持、seq 不连续或记录不合法。
        """
        ...

    async def delete(self, session_id: str) -> None:
        """删除会话。调用方必须先关闭它的 writer。

        Raises:
            SessionNotFoundError: 没有该会话。
            SessionLockedError: 会话被另一个写入者占用；不删除。
        """
        ...

    async def ids(self) -> list[str]:
        """全部会话 id，无序。"""
        ...

    async def get_session(self, session_id: str) -> SessionSummary:
        """一个会话的摘要。

        Raises:
            SessionNotFoundError: 没有该会话。
            SessionInvalidError: 会话记录不合法。
        """
        ...

    async def list_sessions(
        self, *, cwd: str | None = None, agent: str | None = None, cursor: str | None = None, limit: int = 50
    ) -> SessionPage:
        """按 updated_at、id 降序分页列出会话；cwd、agent 为可选的精确匹配过滤。记录不合法的会话不列出。

        Raises:
            ValueError: limit 不在 1..200 之间，或 cursor 不是本方法返回的值。
        """
        ...

    def subscribe(self, listener: Callable[[str], None]) -> Callable[[], None]:
        """登记摘要变化的监听器，返回取消函数；writer sync、close 与 delete 之后以 session_id 同步调用。

        监听器不得阻塞或抛出异常。
        """
        ...


def valid_id(value: str) -> bool:
    """会话与运行 ID 都是 32 位小写十六进制。"""
    return re.fullmatch(r"[0-9a-f]{32}", value) is not None


def new_session_id(at: datetime) -> str:
    """32 位小写十六进制的时间有序 ID：前 12 位是 `at` 的 Unix 毫秒，后 20 位随机。"""
    return f"{int(at.timestamp() * 1000):012x}{secrets.token_hex(10)}"


class Listeners:
    """`SessionStore.subscribe` 的登记表；三个实现共用。"""

    def __init__(self) -> None:
        self._listeners: list[Callable[[str], None]] = []

    def subscribe(self, listener: Callable[[str], None]) -> Callable[[], None]:
        """登记监听器，返回取消函数；取消可以重复调用。"""
        self._listeners.append(listener)
        cancelled = False

        def cancel() -> None:
            nonlocal cancelled
            if cancelled:
                return
            cancelled = True
            if listener in self._listeners:
                self._listeners.remove(listener)

        return cancel

    def notify(self, session_id: str) -> None:
        """依次调用全部监听器；单个监听器的异常只记日志。"""
        for listener in list(self._listeners):
            try:
                listener(session_id)
            except Exception:  # noqa: BLE001  # 监听器异常隔离，不得阻断其他订阅者
                logger.exception("Session listener failed for {}", session_id)
