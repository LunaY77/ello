"""TrajectoryRecorder：Session 的 TrajectorySink 的文件实现，以及文件位置。"""

import asyncio
import os
import re
import uuid
from pathlib import Path

from loguru import logger

from ello_agent import AgentDefinition
from ello_agent.session import RunEndedData, SessionHeader, SessionStore

from .build import build_trajectory

_ID = re.compile(r"[0-9a-f]{32}")


def trajectory_path(root: Path, session_id: str, run_id: str) -> Path:
    """`root/<session_id>/<run_id>.json`。

    Raises:
        ValueError: 任一 ID 不是 32 位小写十六进制（防路径穿越）。
    """
    for value in (session_id, run_id):
        if not _ID.fullmatch(value):
            raise ValueError(f"Not a 32-digit lowercase hex id: {value!r}")
    return root / session_id / f"{run_id}.json"


class TrajectoryRecorder:
    """在 run.ended 写入之前把这次运行写成一个 JSON 文件；失败只记日志，不影响运行。"""

    def __init__(self, store: SessionStore, root: Path, *, profile: str | None = None) -> None:
        self._store = store
        self._root = root
        self._profile = profile

    async def run_ended(self, header: SessionHeader, definition: AgentDefinition, ended: RunEndedData) -> None:
        """读取会话记录、构造并原子写入；同一路径已有文件时覆盖。"""
        try:
            records = await self._store.read(header.id)
            trajectory = build_trajectory(records, definition=definition, ended=ended, profile=self._profile)
            path = trajectory_path(self._root, header.id, ended.run_id)
            await asyncio.to_thread(_write_atomic, path, trajectory.model_dump_json().encode())
        except Exception:
            logger.exception("Trajectory capture failed for run {}", ended.run_id)


def _write_atomic(path: Path, content: bytes) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    tmp = path.parent / f".tmp-{uuid.uuid4().hex}"
    tmp.write_bytes(content)
    os.replace(tmp, path)
