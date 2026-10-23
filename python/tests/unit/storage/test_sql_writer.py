"""SqlWriter：同步接收、按序写入、写入失败在 sync 抛出且之后的记录不再写入。"""

from contextlib import AbstractAsyncContextManager
from pathlib import Path

import pytest
from sqlalchemy.ext.asyncio import AsyncConnection

from ello.store.sql import Database, SqlSessionStore
from ello_agent.session import RunStartedData, SessionUpdatedData
from tests.unit.storage.builders import header, later


class FlakyDatabase(Database):
    """`failing` 置位后写事务抛出。"""

    failing = False

    def write(self) -> AbstractAsyncContextManager[AsyncConnection]:
        if self.failing:
            raise RuntimeError("disk gone")
        return super().write()


async def test_records_are_committed_in_order_by_sync(database: Database) -> None:
    store = SqlSessionStore(database)
    h = header()
    writer = await store.create(h)
    for i in range(20):
        writer.write(SessionUpdatedData(at=later(i), model="primary", title=f"t{i}"))
    await writer.sync()
    assert [r.seq for r in await store.read(h.id)] == list(range(21))
    await writer.close()
    assert (await SqlSessionStore(database).get_session(h.id)).title == "t19"


async def test_a_failed_write_is_raised_at_sync_and_breaks_the_chain(db_path: Path) -> None:
    database = FlakyDatabase.open(db_path)
    try:
        store = SqlSessionStore(database)
        h = header()
        writer = await store.create(h)
        writer.write(RunStartedData(run_id="r1", at=later(1)))
        await writer.sync()
        database.failing = True
        writer.write(RunStartedData(run_id="r2", at=later(2)))
        writer.write(RunStartedData(run_id="r3", at=later(3)))
        with pytest.raises(RuntimeError, match="disk gone"):
            await writer.sync()
        database.failing = False
        writer.write(RunStartedData(run_id="r4", at=later(4)))  # 链已断：不写，避免 seq 空洞
        with pytest.raises(RuntimeError, match="disk gone"):
            await writer.close()
        assert [r.seq for r in await store.read(h.id)] == [0, 1]
        with pytest.raises(ValueError, match="closed"):
            writer.write(RunStartedData(run_id="r5", at=later(5)))
        reopened, _ = await store.open(h.id)  # close 失败时会话仍被释放
        await reopened.close()
    finally:
        await database.dispose()
