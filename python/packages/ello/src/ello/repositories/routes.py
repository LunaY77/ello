"""渠道路由（Route）数据访问仓储。"""

from sqlalchemy import select
from sqlalchemy.dialects.sqlite import insert as sqlite_insert

from ello.db import Database, Route


class RouteRepository:
    """封装 routes 表的读取与切换更新。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def get_session_id(self, channel: str) -> str | None:
        """查询渠道当前绑定的会话 ID。"""
        async with self.db.read_session() as session:
            stmt = select(Route.session_id).where(Route.channel == channel)
            return (await session.execute(stmt)).scalar_one_or_none()

    async def set_route(self, channel: str, session_id: str) -> None:
        """设置或替换渠道当前绑定的会话 ID。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            stmt = (
                sqlite_insert(Route)
                .values(channel=channel, session_id=session_id, updated_at=now)
                .on_conflict_do_update(
                    index_elements=["channel"],
                    set_={"session_id": session_id, "updated_at": now},
                )
            )
            await uow.session.execute(stmt)
