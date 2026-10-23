"""SqlInputQueue：InputQueue 的 SQL 实现；未交付的输入存 `session_queue`，交付即删除。"""

from collections.abc import Collection

from sqlalchemy import delete, insert, select

from ello.runtime import QueuedInput

from .database import Database
from .schema import session_queue


class SqlInputQueue:
    """每行一条未交付的输入，按自增 `id` 排序即接收顺序。"""

    def __init__(self, database: Database) -> None:
        self._database = database

    async def enqueue(self, session_id: str, item: QueuedInput) -> bool:
        """入队；同一 id 已在队列中时返回 False。

        Raises:
            ValueError: 同一 id 的输入内容不同。
        """
        data = item.model_dump_json()
        where = (session_queue.c.session_id == session_id) & (session_queue.c.input_id == item.id)
        async with self._database.write() as connection:
            existing = await connection.scalar(select(session_queue.c.item).where(where))
            if existing is not None:
                if QueuedInput.model_validate_json(existing) != item:
                    raise ValueError(f"Input id {item.id!r} was already used for a different input")
                return False
            await connection.execute(insert(session_queue).values(session_id=session_id, input_id=item.id, item=data))
        return True

    async def pending(self, session_id: str) -> list[QueuedInput]:
        """未交付的输入，按接收顺序。"""
        query = select(session_queue.c.item).where(session_queue.c.session_id == session_id)
        async with self._database.read() as connection:
            items = (await connection.scalars(query.order_by(session_queue.c.id))).all()
        return [QueuedInput.model_validate_json(item) for item in items]

    async def remove(self, session_id: str, input_ids: Collection[str]) -> None:
        """移除这些 id。"""
        if not input_ids:
            return
        async with self._database.write() as connection:
            await connection.execute(
                delete(session_queue).where(
                    session_queue.c.session_id == session_id, session_queue.c.input_id.in_(list(input_ids))
                )
            )

    async def withdraw(self, session_id: str) -> list[QueuedInput]:
        """移除并返回全部未交付的输入。"""
        query = select(session_queue.c.item).where(session_queue.c.session_id == session_id)
        async with self._database.write() as connection:
            items = (await connection.scalars(query.order_by(session_queue.c.id))).all()
            await connection.execute(delete(session_queue).where(session_queue.c.session_id == session_id))
        return [QueuedInput.model_validate_json(item) for item in items]

    async def sessions_with_pending(self) -> list[str]:
        """有未交付输入的会话。"""
        async with self._database.read() as connection:
            return list((await connection.scalars(select(session_queue.c.session_id).distinct())).all())

    async def delete(self, session_id: str) -> None:
        """删除该会话的队列。"""
        async with self._database.write() as connection:
            await connection.execute(delete(session_queue).where(session_queue.c.session_id == session_id))
