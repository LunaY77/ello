"""异步 SQLAlchemy 2.0 引擎、Alembic 迁移与真 BEGIN IMMEDIATE UnitOfWork（含嵌套 SAVEPOINT）。"""

from __future__ import annotations

import asyncio
import time
from collections.abc import AsyncGenerator, Callable, Coroutine
from contextlib import asynccontextmanager
from contextvars import ContextVar
from datetime import UTC, datetime
from pathlib import Path
from typing import Any

from alembic import command
from alembic.config import Config as AlembicConfig
from loguru import logger
from sqlalchemy import Connection, event
from sqlalchemy.ext.asyncio import AsyncEngine, AsyncSession, async_sessionmaker, create_async_engine
from sqlalchemy.pool import NullPool

from .event_bus import ChangeEvent, EventBus
from .models import Change

DEFAULT_BUSY_TIMEOUT_MS = 5000
DEFAULT_SLOW_TX_THRESHOLD_MS = 100.0


class SlowTransactionError(RuntimeError):
    """写事务持有 SQLite 写锁时间超过阈值时在严格断言模式下抛出的异常。"""

    def __init__(self, duration_ms: float, threshold_ms: float) -> None:
        super().__init__(f"Write transaction held lock for {duration_ms:.1f}ms (threshold {threshold_ms:.1f}ms)")
        self.duration_ms = duration_ms
        self.threshold_ms = threshold_ms


def utc(value: datetime) -> str:
    """将时间格式化为控制面统一的 UTC 毫秒 ISO 8601 字符串。"""
    return value.astimezone(UTC).isoformat(timespec="milliseconds").replace("+00:00", "Z")


def _run_alembic_upgrade(connection: Connection, ini_path: Path) -> None:
    cfg = AlembicConfig(str(ini_path))
    cfg.attributes["connection"] = connection
    command.upgrade(cfg, "head")


class UnitOfWork:
    """封装单次异步写事务及其关联的实体变更记录。"""

    def __init__(self, session: AsyncSession, clock_now: Callable[[], str]) -> None:
        self.session = session
        self._clock_now = clock_now
        self._tracked: dict[tuple[str, str], None] = {}
        self.pending_events: list[ChangeEvent] = []

    def track(self, entity: str, entity_id: str | int) -> None:
        """登记本事务内发生变更的实体，提交时统一写入 changes 表并广播。"""
        self._tracked[(entity, str(entity_id))] = None

    def fork(self) -> UnitOfWork:
        """为嵌套 SAVEPOINT 事务创建独立的暂存视图。"""
        return UnitOfWork(self.session, self._clock_now)

    def merge(self, child: UnitOfWork) -> None:
        """将已提交 SAVEPOINT 内的变更记录并入外层事务。"""
        for key in child._tracked:
            self._tracked[key] = None

    async def flush_changes(self) -> None:
        """在当前事务提交前将登记的实体变更写入 changes 表。"""
        if not self._tracked:
            return
        at = self._clock_now()
        events = [ChangeEvent(entity=entity, entity_id=entity_id, at=at) for entity, entity_id in self._tracked]
        self.session.add_all([Change(entity=e.entity, entity_id=e.entity_id, at=e.at) for e in events])
        await self.session.flush()
        self.pending_events = events


class Database:
    """控制面异步数据库连接池、Alembic 迁移与真 BEGIN IMMEDIATE 事务协调器。"""

    def __init__(
        self,
        home: Path,
        clock: Callable[[], datetime] = lambda: datetime.now(UTC),
        *,
        busy_timeout_ms: int = DEFAULT_BUSY_TIMEOUT_MS,
        slow_tx_threshold_ms: float = DEFAULT_SLOW_TX_THRESHOLD_MS,
        strict_slow_tx: bool = False,
        on_slow_tx: Callable[[float], None] | None = None,
        monotonic: Callable[[], float] = time.monotonic,
    ) -> None:
        self.home = home
        self.clock = clock
        self.db_path = home / "ello.db"
        self.busy_timeout_ms = busy_timeout_ms
        self.slow_tx_threshold_ms = float(slow_tx_threshold_ms)
        self.strict_slow_tx = strict_slow_tx
        self._on_slow_tx = on_slow_tx
        self._monotonic = monotonic
        self._current_uow: ContextVar[UnitOfWork | None] = ContextVar(f"ello_uow_{id(self)}", default=None)
        self._write_tx_active: ContextVar[bool] = ContextVar(f"ello_write_tx_{id(self)}", default=False)
        self.event_bus = EventBus()
        self._tx_lock = asyncio.Lock()
        self._init_lock = asyncio.Lock()
        self._initialized = False
        self._bg_tasks: set[asyncio.Task[None]] = set()
        self._slow_tx_count = 0
        self._last_tx_duration_ms = 0.0
        self.engine: AsyncEngine = create_async_engine(
            f"sqlite+aiosqlite:///{self.db_path}",
            connect_args={"timeout": busy_timeout_ms / 1000.0},
        )
        event.listen(self.engine.sync_engine, "connect", self._configure_sqlite)
        event.listen(self.engine.sync_engine, "begin", self._begin_sqlite)
        self.session_factory = async_sessionmaker(self.engine, expire_on_commit=False)

    def _configure_sqlite(self, dbapi_connection: Any, _connection_record: Any) -> None:
        # 关闭 sqlite3 隐式事务，由 begin 事件区分写事务 BEGIN IMMEDIATE 与读事务 BEGIN。
        dbapi_connection.isolation_level = None
        cursor = dbapi_connection.cursor()
        try:
            cursor.execute(f"PRAGMA busy_timeout = {self.busy_timeout_ms}")
            cursor.execute("PRAGMA journal_mode = WAL")
            cursor.execute("PRAGMA synchronous = NORMAL")
            cursor.execute("PRAGMA foreign_keys = ON")
            cursor.execute("PRAGMA cache_size = -64000")
            cursor.execute("PRAGMA temp_store = MEMORY")
            cursor.execute("PRAGMA mmap_size = 268435456")
        finally:
            cursor.close()

    def _begin_sqlite(self, conn: Connection) -> None:
        if self._write_tx_active.get(False):
            conn.exec_driver_sql("BEGIN IMMEDIATE")
        else:
            conn.exec_driver_sql("BEGIN")

    def now(self) -> str:
        """返回当前时钟对应的 UTC 毫秒字符串。"""
        return utc(self.clock())

    @property
    def slow_tx_count(self) -> int:
        """累计触发慢写事务告警的次数。"""
        return self._slow_tx_count

    @property
    def last_tx_duration_ms(self) -> float:
        """最近一次顶层写事务持锁耗时（毫秒）。"""
        return self._last_tx_duration_ms

    @property
    def changed(self) -> asyncio.Event:
        """当前变更唤醒事件（由 EventBus 在提交后轮换）。"""
        return self.event_bus.changed

    async def init(self) -> None:
        """幂等执行 Alembic upgrade head，初始化或升级控制面表结构。"""
        async with self._init_lock:
            if self._initialized:
                return
            ini_path = Path(__file__).with_name("alembic.ini")
            mig_engine = create_async_engine(
                f"sqlite+aiosqlite:///{self.db_path}",
                connect_args={"timeout": self.busy_timeout_ms / 1000.0},
                poolclass=NullPool,
            )

            busy_ms = self.busy_timeout_ms

            def _configure_migration(dbapi_connection: Any, _connection_record: Any) -> None:
                cursor = dbapi_connection.cursor()
                try:
                    cursor.execute(f"PRAGMA busy_timeout = {busy_ms}")
                    cursor.execute("PRAGMA journal_mode = WAL")
                    cursor.execute("PRAGMA synchronous = NORMAL")
                    cursor.execute("PRAGMA foreign_keys = OFF")
                finally:
                    cursor.close()

            event.listen(mig_engine.sync_engine, "connect", _configure_migration)
            try:
                async with mig_engine.begin() as conn:
                    await conn.run_sync(_run_alembic_upgrade, ini_path)
                async with self.engine.connect() as check_conn:
                    violations = (await check_conn.exec_driver_sql("PRAGMA foreign_key_check")).all()
                    if violations:
                        raise RuntimeError(f"数据库迁移后外键校验失败: {violations}")
            finally:
                await mig_engine.dispose()
            self._initialized = True
            logger.info("控制面数据库初始化完成 path={}", self.db_path)

    async def ensure_initialized(self) -> None:
        """确保数据库已完成迁移初始化。"""
        if not self._initialized:
            await self.init()

    def _record_tx_duration(self, elapsed_ms: float) -> bool:
        self._last_tx_duration_ms = elapsed_ms
        if elapsed_ms <= self.slow_tx_threshold_ms:
            return False
        self._slow_tx_count += 1
        logger.warning(
            "写事务耗时过长: {:.1f}ms 超过阈值 {:.1f}ms（禁止在 uow 内执行慢 IO/网络调用）",
            elapsed_ms,
            self.slow_tx_threshold_ms,
        )
        if self._on_slow_tx is not None:
            self._on_slow_tx(elapsed_ms)
        return True

    @asynccontextmanager
    async def uow(self) -> AsyncGenerator[UnitOfWork]:
        """进入显式 `BEGIN IMMEDIATE` 写事务；同一协程内嵌套调用自动使用 SAVEPOINT。"""
        await self.ensure_initialized()
        current = self._current_uow.get(None)
        if current is not None:
            nested = current.fork()
            async with current.session.begin_nested():
                token = self._current_uow.set(nested)
                try:
                    yield nested
                finally:
                    self._current_uow.reset(token)
            current.merge(nested)
            return

        unit: UnitOfWork | None = None
        exc_occurred = False
        is_slow = False
        elapsed_ms = 0.0

        async with self._tx_lock:
            started: float | None = None
            write_token = self._write_tx_active.set(True)
            try:
                async with self.session_factory() as session, session.begin():
                    started = self._monotonic()
                    unit = UnitOfWork(session, self.now)
                    token = self._current_uow.set(unit)
                    try:
                        yield unit
                        await unit.flush_changes()
                    finally:
                        self._current_uow.reset(token)
            except BaseException:
                exc_occurred = True
                raise
            finally:
                self._write_tx_active.reset(write_token)
                if started is not None:
                    elapsed_ms = (self._monotonic() - started) * 1000.0
                    is_slow = self._record_tx_duration(elapsed_ms)

        if unit.pending_events:
            self.event_bus.publish(unit.pending_events)

        if is_slow and not exc_occurred and self.strict_slow_tx:
            raise SlowTransactionError(elapsed_ms, self.slow_tx_threshold_ms)

    @asynccontextmanager
    async def read_session(self) -> AsyncGenerator[AsyncSession]:
        """获取免锁 WAL 快照读会话；若处于活跃事务内则复用当前事务会话以读取未提交变更。"""
        await self.ensure_initialized()
        current = self._current_uow.get(None)
        if current is not None:
            yield current.session
            return
        async with self.session_factory() as session:
            yield session

    async def notify(self, entity: str, entity_id: str) -> None:
        """显式记录实体变更并在提交后广播。"""
        async with self.uow() as uow:
            uow.track(entity, entity_id)

    async def _run_bg(self, label: str, coro: Coroutine[Any, Any, None]) -> None:
        try:
            await coro
        except asyncio.CancelledError:
            raise
        except Exception:  # noqa: BLE001  # 后台任务隔离未知异常并记录完整堆栈
            logger.exception("后台数据库任务失败 task={}", label)

    def schedule(self, label: str, coro: Coroutine[Any, Any, None]) -> None:
        """在同步回调中向当前事件循环调度异步数据库任务并纳入关闭等待。"""
        try:
            loop = asyncio.get_running_loop()
        except RuntimeError:
            coro.close()
            logger.warning("无运行中事件循环，跳过后台任务 task={}", label)
            return
        task = loop.create_task(self._run_bg(label, coro))
        self._bg_tasks.add(task)
        task.add_done_callback(self._bg_tasks.discard)

    def schedule_notify(self, entity: str, entity_id: str) -> None:
        """在同步回调中向当前事件循环调度异步变更通知。"""
        self.schedule(f"notify:{entity}:{entity_id}", self.notify(entity, entity_id))

    async def drain_background_tasks(self) -> None:
        """等待全部后台通知任务执行完成。"""
        while self._bg_tasks:
            pending = list(self._bg_tasks)
            await asyncio.gather(*pending, return_exceptions=True)

    async def close(self) -> None:
        """等待后台通知完成并释放异步引擎连接池。"""
        await self.drain_background_tasks()
        await self.engine.dispose()
