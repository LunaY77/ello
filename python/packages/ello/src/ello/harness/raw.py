"""在会话记录旁保存可分页的原始输出。"""

import json
import os
from pathlib import Path

from ello.db import Database

FORMAT = "claude-code/stream-json"


class RawWriter:
    def __init__(self, path: Path, db: Database, sid: str, rid: str):
        self.db, self.sid, self.rid = db, sid, rid
        self.file = path.open("a+b")
        self.file.seek(0)
        self.seq = 0
        while line := self.file.readline():
            if not line.endswith(b"\n"):
                self.file.truncate(self.file.tell() - len(line))
                break
            self.seq += 1

    def append(self, value: dict | str) -> None:
        envelope: dict[str, object] = dict(seq=self.seq, at=self.db.now(), run_id=self.rid)
        envelope.update(dict(format=FORMAT, line=value) if isinstance(value, dict) else dict(format="text", text=value))
        self.file.write(json.dumps(envelope, ensure_ascii=False).encode() + b"\n")
        self.file.flush()
        with self.db.transaction() as sql:
            sql.execute("UPDATE sessions SET raw_format=?,updated_at=utc_now() WHERE id=?", (FORMAT, self.sid))
        self.seq += 1

    def close(self) -> None:
        try:
            os.fsync(self.file.fileno())
        finally:
            self.file.close()


def page(path: Path, after: int, limit: int) -> dict:
    lines = []
    with path.open("rb") as stream:
        for seq, line in enumerate(stream):
            if seq > after and line.endswith(b"\n"):
                lines.append(json.loads(line))
                if len(lines) > limit:
                    break
    return dict(
        format=FORMAT,
        lines=lines[:limit],
        last_seq=lines[min(limit, len(lines)) - 1]["seq"] if lines else after,
        has_more_after=len(lines) > limit,
    )
