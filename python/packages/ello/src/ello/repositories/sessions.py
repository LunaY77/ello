"""会话（Session）数据访问仓储。"""

from typing import Any

from sqlalchemy import RowMapping, func, select, tuple_, update

from ello.db import Database, Event, Route, Run, Session, Timer


class SessionRepository:
    """封装 sessions 表的异步查询与受追踪的变更写入。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def get(self, sid: str) -> Session | None:
        """按主键查询会话。"""
        async with self.db.read_session() as session:
            return await session.get(Session, sid)

    async def get_child(self, parent_id: str, sid: str) -> Session | None:
        """查询指定父会话下的子会话。"""
        async with self.db.read_session() as session:
            stmt = select(Session).where(Session.parent_id == parent_id, Session.id == sid)
            return (await session.execute(stmt)).scalar_one_or_none()

    async def is_dream(self, sid: str) -> bool:
        """判断会话是否由系统 dream 日程创建。"""
        async with self.db.read_session() as session:
            stmt = (
                select(Session.id)
                .join(Timer, Timer.id == Session.timer_id)
                .where(Session.id == sid, Timer.created_by == "system", Timer.name == "dream")
                .limit(1)
            )
            return (await session.execute(stmt)).scalar_one_or_none() is not None

    async def create(
        self,
        *,
        sid: str,
        agent: str,
        harness: str,
        cwd: str,
        parent_id: str | None = None,
        parent_call_id: str | None = None,
        timer_id: int | None = None,
        title: str | None = None,
        track: bool = True,
    ) -> Session:
        """创建会话记录；当 track=True 时同时登记 session 变更。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            row = Session(
                id=sid,
                agent=agent,
                harness=harness,
                parent_id=parent_id,
                parent_call_id=parent_call_id,
                timer_id=timer_id,
                title=title,
                cwd=cwd,
                created_at=now,
                updated_at=now,
            )
            uow.session.add(row)
            await uow.session.flush()
            if track:
                uow.track("session", sid)
            return row

    async def update_title(self, sid: str, title: str, *, only_if_null: bool = False) -> bool:
        """更新会话标题并登记 session 变更。"""
        async with self.db.uow() as uow:
            stmt = update(Session).where(Session.id == sid)
            if only_if_null:
                stmt = stmt.where(Session.title.is_(None))
            result = await uow.session.execute(stmt.values(title=title, updated_at=self.db.now()))
            changed = bool((result.rowcount or 0) > 0)  # type: ignore[attr-defined]
            if changed:
                uow.track("session", sid)
            return changed

    async def update_harness_ref(self, sid: str, harness_ref: str | None, *, touch: bool = True) -> None:
        """更新外部 Harness 会话引用（仅在非空时覆盖）。"""
        async with self.db.uow() as uow:
            values: dict[str, Any] = {}
            if harness_ref is not None:
                values["harness_ref"] = harness_ref
            if touch:
                values["updated_at"] = self.db.now()
            if not values:
                return
            await uow.session.execute(update(Session).where(Session.id == sid).values(**values))
            uow.track("session", sid)

    async def touch(self, sid: str) -> None:
        """刷新会话 updated_at 时间戳并登记变更。"""
        async with self.db.uow() as uow:
            await uow.session.execute(update(Session).where(Session.id == sid).values(updated_at=self.db.now()))
            uow.track("session", sid)

    async def mark_raw_format(self, sid: str, raw_format: str) -> None:
        """标记会话原始输出格式并刷新 updated_at。"""
        async with self.db.uow() as uow:
            await uow.session.execute(
                update(Session).where(Session.id == sid).values(raw_format=raw_format, updated_at=self.db.now())
            )
            uow.track("session", sid)

    @staticmethod
    def _view_select() -> Any:
        from sqlalchemy.orm import aliased

        child_session = aliased(Session)
        is_feishu = select(Route.channel).where(Route.channel == "feishu", Route.session_id == Session.id).exists()
        running_run_id = (
            select(Run.id).where(Run.session_id == Session.id, Run.status == "running").limit(1).scalar_subquery()
        )
        latest_run_status = (
            select(Run.status)
            .where(Run.session_id == Session.id)
            .order_by(Run.started_at.desc(), Run.id.desc())
            .limit(1)
            .scalar_subquery()
        )
        cancelled_delegation = (
            select(Event.status)
            .where(
                Event.session_id == Session.id,
                Event.kind == "delegation.task",
                Event.status == "done",
                Event.run_id.is_(None),
            )
            .limit(1)
            .scalar_subquery()
        )
        # 与旧 SQL 保持一致：无 run 记录且存在未关联 run 的已完成 delegation.task 时视作 'cancelled'。
        from sqlalchemy import case, literal

        cancelled_literal = case((cancelled_delegation.is_not(None), literal("cancelled")), else_=None)
        last_run_status = func.coalesce(latest_run_status, cancelled_literal)
        child_count = (
            select(func.count())
            .select_from(child_session)
            .where(child_session.parent_id == Session.id)
            .scalar_subquery()
        )
        running_child_count = (
            select(func.count(func.distinct(child_session.id)))
            .select_from(child_session)
            .join(Run, (Run.session_id == child_session.id) & (Run.status == "running"))
            .where(child_session.parent_id == Session.id)
            .scalar_subquery()
        )
        is_system_timer = case((Timer.created_by == "system", True), else_=False)
        return select(
            Session.id,
            Session.agent,
            Session.harness,
            Session.parent_id,
            Session.parent_call_id,
            Session.timer_id,
            Session.title,
            Session.cwd,
            Session.raw_format,
            Session.created_at,
            Session.updated_at,
            Timer.name.label("timer_name"),
            is_system_timer.label("is_system_timer"),
            is_feishu.label("is_feishu_current"),
            running_run_id.label("running_run_id"),
            last_run_status.label("last_run_status"),
            child_count.label("child_count"),
            running_child_count.label("running_child_count"),
        ).outerjoin(Timer, Timer.id == Session.timer_id)

    @staticmethod
    def _row_to_view(row: RowMapping) -> dict[str, Any]:
        mapping = dict(row)
        mapping["is_feishu_current"] = bool(mapping["is_feishu_current"])
        mapping["is_system_timer"] = bool(mapping["is_system_timer"])
        return mapping

    async def get_view(self, sid: str) -> dict[str, Any] | None:
        """查询单个会话的 API 聚合视图。"""
        async with self.db.read_session() as session:
            stmt = self._view_select().where(Session.id == sid)
            row = (await session.execute(stmt)).mappings().one_or_none()
            return self._row_to_view(row) if row is not None else None

    async def list_views(
        self,
        *,
        parent: str | None = "root",
        timer_id: int | None = None,
        agent: str | None = None,
        cursor: tuple[str, str] | None = None,
        limit: int = 50,
    ) -> list[dict[str, Any]]:
        """按条件分页查询会话聚合视图。"""
        async with self.db.read_session() as session:
            stmt = self._view_select()
            if parent == "root":
                stmt = stmt.where(Session.parent_id.is_(None))
            elif parent is not None:
                stmt = stmt.where(Session.parent_id == parent)
            if timer_id is not None:
                stmt = stmt.where(Session.timer_id == timer_id)
            if agent is not None:
                stmt = stmt.where(Session.agent == agent)
            if cursor is not None:
                stmt = stmt.where(tuple_(Session.updated_at, Session.id) < cursor)
            stmt = stmt.order_by(Session.updated_at.desc(), Session.id.desc()).limit(limit + 1)
            rows = (await session.execute(stmt)).mappings().all()
            return [self._row_to_view(row) for row in rows]
