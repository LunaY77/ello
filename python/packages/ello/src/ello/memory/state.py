"""`.state.json`：每个会话的抽取游标，以及停止时尚未完成的抽取。服务私有。

更新在记忆目录的 `.lock` 内读取、修改、以临时文件加 `os.replace` 写回；读取不加锁。文件无法解析时按默认值
处理并记 warning：丢失游标的代价只是下一次抽取重新看一遍窗口。
"""

import asyncio
import os
import uuid
from collections.abc import Callable
from datetime import UTC, datetime
from typing import Literal

from loguru import logger
from pydantic import BaseModel, ConfigDict, ValidationError

from ello_agent.memory import MemoryStore

STATE_FILE = ".state.json"


class SessionCursor(BaseModel):
    """`extracted_seq`：已处理到的会话记录 seq 的下一个值。"""

    model_config = ConfigDict(extra="forbid")

    extracted_seq: int
    updated_at: datetime


class MemoryState(BaseModel):
    model_config = ConfigDict(extra="forbid")

    version: Literal[1] = 1
    sessions: dict[str, SessionCursor] = {}
    pending: list[str] = []
    """停止时尚未完成的抽取的会话 ID；下次启动时重新调度。"""


def _read(store: MemoryStore) -> MemoryState:
    path = store.root / STATE_FILE
    try:
        return MemoryState.model_validate_json(path.read_bytes())
    except FileNotFoundError:
        return MemoryState()
    except (ValidationError, ValueError) as exc:
        logger.warning("Ignoring invalid {}: {}", path, str(exc).splitlines()[0])
        return MemoryState()


def _update(store: MemoryStore, change: Callable[[MemoryState], None]) -> MemoryState:
    with store.locked():
        state = _read(store)
        change(state)
        tmp = store.root / f".tmp-{uuid.uuid4().hex}"
        fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
        try:
            os.write(fd, state.model_dump_json(indent=2).encode())
            os.fsync(fd)
        finally:
            os.close(fd)
        os.replace(tmp, store.root / STATE_FILE)
        return state


async def read_state(store: MemoryStore) -> MemoryState:
    """当前状态；文件不存在或无效时为默认值。"""
    return await asyncio.to_thread(_read, store)


async def update_state(store: MemoryStore, change: Callable[[MemoryState], None]) -> MemoryState:
    """在锁内读取、调用 change 原地修改、写回，返回写回的状态。"""
    return await asyncio.to_thread(_update, store, change)


async def set_cursor(store: MemoryStore, session_id: str, extracted_seq: int) -> None:
    """把会话的游标写为 extracted_seq。"""

    def change(state: MemoryState) -> None:
        state.sessions[session_id] = SessionCursor(extracted_seq=extracted_seq, updated_at=datetime.now(UTC))

    await update_state(store, change)


async def drop_cursor(store: MemoryStore, session_id: str) -> None:
    """删除会话的游标与 pending 中的记录；会话被删除时调用。"""

    def change(state: MemoryState) -> None:
        state.sessions.pop(session_id, None)
        state.pending = [item for item in state.pending if item != session_id]

    await update_state(store, change)
