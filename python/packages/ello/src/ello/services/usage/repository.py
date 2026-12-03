# pyright: strict
"""全局 Usage FinOps 只读仓储：按时间窗口与筛选条件读取 Run 与 Bot 快照。"""

from __future__ import annotations

from sqlalchemy import select

from ello.core.database import Database
from ello.models import BotRow, RunRow
from ello.services.realtime.session_bus import HarnessId


class UsageRepository:
    """封装 FinOps 用量聚合所需的免锁 WAL 快照读查询。"""

    def __init__(self, db: Database) -> None:
        self._db = db

    async def load_runs_and_bots(
        self,
        *,
        since_iso: str,
        until_iso: str,
        bot_id: str | None,
        harness: HarnessId | None,
    ) -> tuple[list[RunRow], dict[str, BotRow]]:
        """按时间区间、Bot 与 Harness 读取有序 Run 列表及全量 Bot 映射。"""
        async with self._db.read_session() as session:
            stmt = select(RunRow).where(RunRow.created_at >= since_iso, RunRow.created_at <= until_iso)
            if bot_id is not None:
                stmt = stmt.where(RunRow.bot_id == bot_id)
            if harness is not None:
                stmt = stmt.where(RunRow.harness_id == harness)
            stmt = stmt.order_by(RunRow.created_at.asc(), RunRow.id.asc())
            runs = list((await session.execute(stmt)).scalars().all())
            bots = list((await session.execute(select(BotRow))).scalars().all())
        return runs, {bot.id: bot for bot in bots}


__all__ = ["UsageRepository"]
