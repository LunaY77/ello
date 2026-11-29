"""在会话记录旁保存可分页的原始输出。"""

import asyncio
import json
import os
from datetime import datetime, timedelta
from pathlib import Path
from typing import Any

from ello.db import Database
from ello.repositories import SessionRepository

FORMAT = "claude-code/stream-json"
ANTIGRAVITY_FORMAT = "antigravity/stream-json"
TOUCH_INTERVAL = timedelta(seconds=2)


class RawWriter:
    """将外部 Harness 原始输出逐行落盘，并节流更新会话索引。"""

    def __init__(
        self,
        path: Path,
        db: Database,
        sid: str,
        rid: str,
        *,
        raw_format: str = FORMAT,
    ) -> None:
        self.db, self.sid, self.rid = db, sid, rid
        self.raw_format = raw_format
        self.sessions = SessionRepository(db)
        self._marked_format = False
        self._last_touch: datetime | None = None
        self.file = path.open("a+b")
        self.file.seek(0)
        self.seq = 0
        while line := self.file.readline():
            if not line.endswith(b"\n"):
                self.file.truncate(self.file.tell() - len(line))
                break
            self.seq += 1

    def _write_line(self, payload: bytes) -> None:
        self.file.write(payload)
        self.file.flush()

    async def append(self, value: dict[str, Any] | str) -> None:
        """追加一行原始输出；仅首次标记 raw_format，并按时间窗口节流更新 updated_at。"""
        now = self.db.clock()
        envelope: dict[str, Any] = {"seq": self.seq, "at": self.db.now(), "run_id": self.rid}
        if isinstance(value, dict):
            envelope["format"] = self.raw_format
            envelope["line"] = value
        else:
            envelope["format"] = "text"
            envelope["text"] = value
        encoded = json.dumps(envelope, ensure_ascii=False).encode() + b"\n"
        await asyncio.to_thread(self._write_line, encoded)
        self.seq += 1
        if not self._marked_format:
            await self.sessions.mark_raw_format(self.sid, self.raw_format)
            self._marked_format = True
            self._last_touch = now
        elif self._last_touch is None or now - self._last_touch >= TOUCH_INTERVAL:
            await self.sessions.touch(self.sid)
            self._last_touch = now

    def _sync_close(self) -> None:
        try:
            os.fsync(self.file.fileno())
        finally:
            self.file.close()

    async def close(self) -> None:
        """将缓冲刷盘并关闭原始输出文件。"""
        await asyncio.to_thread(self._sync_close)


def page(path: Path, after: int, limit: int, *, raw_format: str | None = None) -> dict[str, Any]:
    """按序列号分页读取原始输出行。"""
    lines: list[dict[str, Any]] = []
    detected = raw_format
    with path.open("rb") as stream:
        for seq, line in enumerate(stream):
            if seq > after and line.endswith(b"\n"):
                parsed: dict[str, Any] = json.loads(line)
                lines.append(parsed)
                if detected is None:
                    fmt = parsed.get("format")
                    if isinstance(fmt, str) and fmt != "text":
                        detected = fmt
                if len(lines) > limit:
                    break
    return {
        "format": detected or FORMAT,
        "lines": lines[:limit],
        "last_seq": lines[min(limit, len(lines)) - 1]["seq"] if lines else after,
        "has_more_after": len(lines) > limit,
    }
