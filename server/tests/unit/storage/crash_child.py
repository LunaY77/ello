"""故障注入子进程：投影存储运行一轮带交付输入的记录，在内层 sync 成功之后、apply 之前退出。

用法：python crash_child.py <state 目录> <sessions 目录> <session id 输出文件>
"""

import asyncio
import os
import sys
from collections.abc import Sequence
from pathlib import Path

from ello_server.engine import QueuedInput
from ello_server.session import JsonlSessionStore, RunStartedData, SessionRecord
from ello_server.storage import Database, ProjectedSessionStore, SqliteStateRepository, migrate
from tests.unit.storage.builders import delivery, header, later, response


class CrashingRepository(SqliteStateRepository):
    """建行之后的第一次 apply（即 sync 的提交）之前直接退出进程。"""

    armed = False

    async def apply(self, session_id: str, records: Sequence[SessionRecord], *, writer_open: bool) -> None:
        if self.armed:
            os._exit(17)
        await super().apply(session_id, records, writer_open=writer_open)


async def main(state: Path, sessions: Path, out: Path) -> None:
    migrate(state / "ello.sqlite")
    repository = CrashingRepository(Database.open(state / "ello.sqlite"))
    store = ProjectedSessionStore(JsonlSessionStore(sessions), repository)
    h = header()
    writer = await store.create(h)
    await repository.enqueue(h.id, QueuedInput(id="in-1", kind="steer", content="hi"))
    await repository.enqueue(h.id, QueuedInput(id="in-2", kind="steer", content="later"))
    out.write_text(h.id)
    writer.write(RunStartedData(run_id="r", at=later(1)))
    writer.append(delivery("in-1"))
    writer.append(response())
    repository.armed = True
    await writer.sync()


if __name__ == "__main__":
    asyncio.run(main(Path(sys.argv[1]), Path(sys.argv[2]), Path(sys.argv[3])))
