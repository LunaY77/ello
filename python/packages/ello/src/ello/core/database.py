# pyright: strict
"""异步 SQLite WAL 数据库引擎：真 BEGIN IMMEDIATE 写锁、免锁快照读与慢事务守卫。"""

from __future__ import annotations

import asyncio
import contextlib
import importlib
import json
import time
from collections.abc import AsyncGenerator, Callable, Coroutine, Generator, Sequence
from contextlib import asynccontextmanager, contextmanager
from contextvars import ContextVar
from dataclasses import dataclass
from datetime import UTC, datetime
from pathlib import Path
from typing import Any, Literal

from alembic import command
from alembic.config import Config as AlembicConfig
from sqlalchemy import Connection, event
from sqlalchemy.ext.asyncio import AsyncEngine, AsyncSession, async_sessionmaker, create_async_engine
from sqlalchemy.orm import DeclarativeBase
from sqlalchemy.pool import NullPool

from ello.core.logging import log

DEFAULT_BUSY_TIMEOUT_MS = 5000
DEFAULT_SLOW_TX_THRESHOLD_MS = 100.0

type ChangeAction = Literal["created", "updated", "deleted", "state_changed"]

_MAX_SUBSCRIBER_QUEUE = 512


class SlowTransactionError(RuntimeError):
    """写事务持有 SQLite 写锁时间超过阈值时在严格断言模式下抛出的异常。"""

    def __init__(self, duration_ms: float, threshold_ms: float) -> None:
        super().__init__(f"Write transaction held lock for {duration_ms:.1f}ms (threshold {threshold_ms:.1f}ms)")
        self.duration_ms = duration_ms
        self.threshold_ms = threshold_ms


def utc(value: datetime) -> str:
    """将时间格式化为控制面统一的 UTC 毫秒 ISO 8601 字符串。"""
    return value.astimezone(UTC).isoformat(timespec="milliseconds").replace("+00:00", "Z")


def resolve_orm_base() -> type[DeclarativeBase]:
    """解析控制面 ORM 基类：优先加载 ``ello.models.base.Base``，缺失时回退到 ``ello.db.v2_models.V2Base``。"""
    for module_name, attr_name in (
        ("ello.models.base", "Base"),
        ("ello.db.v2_models", "V2Base"),
    ):
        try:
            module = importlib.import_module(module_name)
        except ModuleNotFoundError:
            continue
        candidate = getattr(module, attr_name, None)
        if isinstance(candidate, type) and issubclass(candidate, DeclarativeBase):
            return candidate
    raise RuntimeError("Unable to locate SQLAlchemy DeclarativeBase (tried ello.models.base and ello.db.v2_models)")


def _resolve_change_event_row() -> type[Any]:
    """解析 `change_events` ORM 映射类，优先使用 `ello.models.system.ChangeEventRow`。"""
    for module_name in ("ello.models.system", "ello.models", "ello.db.v2_models"):
        try:
            module = importlib.import_module(module_name)
        except ModuleNotFoundError:
            continue
        candidate = getattr(module, "ChangeEventRow", None)
        if isinstance(candidate, type):
            return candidate
    raise RuntimeError("Unable to locate ChangeEventRow ORM model")


def resolve_alembic_ini_path(*, package_root: Path | None = None) -> Path:
    """解析 Alembic 配置文件路径：优先探测 ``ello/migrations/alembic.ini``，缺失时回退到 ``ello/db/v2_alembic.ini``。"""
    root = package_root if package_root is not None else Path(__file__).resolve().parents[1]
    primary = root / "migrations" / "alembic.ini"
    if primary.is_file():
        return primary
    fallback = root / "db" / "v2_alembic.ini"
    if fallback.is_file():
        return fallback
    raise FileNotFoundError(f"Alembic configuration not found under {primary} or {fallback}")


def run_alembic_upgrade(connection: Connection, ini_path: Path) -> None:
    """在既有同步连接上下文中执行 Alembic ``upgrade head``。"""
    cfg = AlembicConfig(str(ini_path))
    cfg.attributes["connection"] = connection
    command.upgrade(cfg, "head")


_run_alembic_upgrade = run_alembic_upgrade


@dataclass(frozen=True, slots=True)
class _TrackedChange:
    entity: str
    action: ChangeAction
    entity_id: str
    scope: dict[str, Any]
    revision: int | None
    patch: dict[str, Any] | None


@dataclass(frozen=True, slots=True)
class ChangeEvent:
    """事务提交后发布的结构化增量变更事件。"""

    seq: int
    entity: str
    action: ChangeAction
    entity_id: str
    scope: dict[str, Any]
    revision: int | None
    patch: dict[str, Any] | None
    created_at: str


class EventBus:
    """进程内变更事件广播总线，支持有界队列订阅与唤醒通知。"""

    def __init__(self) -> None:
        self._changed = asyncio.Event()
        self._subscribers: set[asyncio.Queue[ChangeEvent]] = set()

    @property
    def changed(self) -> asyncio.Event:
        """当前轮次的变更唤醒事件，每次发布后轮换。"""
        return self._changed

    async def wait(self) -> None:
        """挂起等待下一次任意提交事件。"""
        await self._changed.wait()

    def open_subscription(self) -> asyncio.Queue[ChangeEvent]:
        """同步创建并注册增量变更队列（适用于后台任务启动前的零窗口预订阅）。"""
        queue: asyncio.Queue[ChangeEvent] = asyncio.Queue(maxsize=_MAX_SUBSCRIBER_QUEUE)
        self._subscribers.add(queue)
        return queue

    def close_subscription(self, queue: asyncio.Queue[ChangeEvent]) -> None:
        """注销由 ``open_subscription()`` 创建的变更队列。"""
        self._subscribers.discard(queue)

    @contextmanager
    def subscribe(self) -> Generator[asyncio.Queue[ChangeEvent]]:
        """订阅已提交的增量变更流，退出上下文自动注销。"""
        queue = self.open_subscription()
        try:
            yield queue
        finally:
            self.close_subscription(queue)

    def publish(self, events: Sequence[ChangeEvent]) -> None:
        """在写事务提交后向全部订阅者广播增量事件。"""
        if not events:
            return
        for queue in self._subscribers:
            for item in events:
                if queue.full():
                    with contextlib.suppress(asyncio.QueueEmpty):
                        queue.get_nowait()
                with contextlib.suppress(asyncio.QueueFull):
                    queue.put_nowait(item)
        self._changed.set()
        self._changed = asyncio.Event()


class UnitOfWork:
    """封装单次 ``BEGIN IMMEDIATE`` 写事务与 ``change_events`` 原子登记。"""

    def __init__(self, session: AsyncSession, clock_now: Callable[[], str]) -> None:
        self.session = session
        self._clock_now = clock_now
        self._tracked: list[_TrackedChange] = []
        self.pending_events: list[ChangeEvent] = []

    def track(
        self,
        entity: str,
        action: ChangeAction,
        entity_id: str,
        *,
        scope: dict[str, Any] | None = None,
        revision: int | None = None,
        patch: dict[str, Any] | None = None,
    ) -> None:
        """登记当前事务内的实体变更，提交前统一写入 ``change_events`` 表。"""
        self._tracked.append(
            _TrackedChange(
                entity=entity,
                action=action,
                entity_id=entity_id,
                scope=dict(scope) if scope is not None else {},
                revision=revision,
                patch=dict(patch) if patch is not None else None,
            )
        )

    def fork(self) -> UnitOfWork:
        """为嵌套 SAVEPOINT 创建独立暂存视图。"""
        return UnitOfWork(self.session, self._clock_now)

    def merge(self, child: UnitOfWork) -> None:
        """将已提交 SAVEPOINT 的变更记录按序并入外层事务。"""
        self._tracked.extend(child._tracked)

    async def flush_changes(self) -> None:
        """在事务提交前将已登记变更写入 ``change_events`` 并采集自增 ``seq``。"""
        if not self._tracked:
            return
        change_row_cls = _resolve_change_event_row()
        now = self._clock_now()
        rows: list[tuple[Any, _TrackedChange]] = []
        for item in self._tracked:
            row = change_row_cls(
                entity=item.entity,
                action=item.action,
                entity_id=item.entity_id,
                scope_json=json.dumps(item.scope, ensure_ascii=False, separators=(",", ":")),
                revision=item.revision,
                patch_json=(
                    json.dumps(item.patch, ensure_ascii=False, separators=(",", ":"))
                    if item.patch is not None
                    else None
                ),
                created_at=now,
            )
            self.session.add(row)
            rows.append((row, item))
        await self.session.flush()
        self.pending_events = [
            ChangeEvent(
                seq=int(row.seq),
                entity=item.entity,
                action=item.action,
                entity_id=item.entity_id,
                scope=item.scope,
                revision=item.revision,
                patch=item.patch,
                created_at=now,
            )
            for row, item in rows
        ]


class Database:
    """控制面读写分离 SQLite WAL 引擎：写路径真 ``BEGIN IMMEDIATE``，读路径免锁快照。"""

    def __init__(
        self,
        home: Path,
        clock: Callable[[], datetime] = lambda: datetime.now(UTC),
        *,
        db_filename: str = "ello.db",
        busy_timeout_ms: int = DEFAULT_BUSY_TIMEOUT_MS,
        slow_tx_threshold_ms: float = DEFAULT_SLOW_TX_THRESHOLD_MS,
        strict_slow_tx: bool = False,
        on_slow_tx: Callable[[float], None] | None = None,
        monotonic: Callable[[], float] = time.monotonic,
        alembic_ini_path: Path | None = None,
    ) -> None:
        if busy_timeout_ms <= 0:
            raise ValueError("busy_timeout_ms must be > 0")
        if slow_tx_threshold_ms <= 0:
            raise ValueError("slow_tx_threshold_ms must be > 0")
        self.home = home
        self.clock = clock
        self.db_path = home / db_filename
        self.busy_timeout_ms = busy_timeout_ms
        self.slow_tx_threshold_ms = float(slow_tx_threshold_ms)
        self.strict_slow_tx = strict_slow_tx
        self._on_slow_tx = on_slow_tx
        self._monotonic = monotonic
        self._alembic_ini_path = alembic_ini_path
        self._current_uow: ContextVar[UnitOfWork | None] = ContextVar(f"ello_uow_{id(self)}", default=None)
        self.event_bus = EventBus()
        self._tx_lock = asyncio.Lock()
        self._init_lock = asyncio.Lock()
        self._initialized = False
        self._bg_tasks: set[asyncio.Task[None]] = set()
        self._slow_tx_count = 0
        self._last_tx_duration_ms = 0.0

        timeout_sec = busy_timeout_ms / 1000.0
        self.write_engine: AsyncEngine = create_async_engine(
            f"sqlite+aiosqlite:///{self.db_path}",
            connect_args={"timeout": timeout_sec},
        )
        self.read_engine: AsyncEngine = create_async_engine(
            f"sqlite+aiosqlite:///{self.db_path}",
            connect_args={"timeout": timeout_sec},
        )
        event.listen(self.write_engine.sync_engine, "connect", self._configure_write_sqlite)
        event.listen(self.write_engine.sync_engine, "begin", self._begin_immediate)
        event.listen(self.read_engine.sync_engine, "connect", self._configure_read_sqlite)
        event.listen(self.read_engine.sync_engine, "begin", self._begin_deferred)

        self.write_session_factory = async_sessionmaker(self.write_engine, expire_on_commit=False)
        self.read_session_factory = async_sessionmaker(self.read_engine, expire_on_commit=False)

    def _configure_write_sqlite(self, dbapi_connection: Any, _connection_record: Any) -> None:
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

    def _configure_read_sqlite(self, dbapi_connection: Any, _connection_record: Any) -> None:
        dbapi_connection.isolation_level = None
        cursor = dbapi_connection.cursor()
        try:
            cursor.execute(f"PRAGMA busy_timeout = {self.busy_timeout_ms}")
            cursor.execute("PRAGMA foreign_keys = ON")
            cursor.execute("PRAGMA cache_size = -64000")
            cursor.execute("PRAGMA temp_store = MEMORY")
            cursor.execute("PRAGMA mmap_size = 268435456")
            cursor.execute("PRAGMA query_only = ON")
        finally:
            cursor.close()

    @staticmethod
    def _begin_immediate(conn: Connection) -> None:
        conn.exec_driver_sql("BEGIN IMMEDIATE")

    @staticmethod
    def _begin_deferred(conn: Connection) -> None:
        conn.exec_driver_sql("BEGIN")

    def now(self) -> str:
        """返回当前时钟对应的 UTC 毫秒 ISO 8601 字符串。"""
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
        """幂等执行 Alembic upgrade head，初始化控制面数据库并校验外键完整性。"""
        async with self._init_lock:
            if self._initialized:
                return
            await asyncio.to_thread(self.db_path.parent.mkdir, parents=True, exist_ok=True)
            ini_path = self._alembic_ini_path or resolve_alembic_ini_path()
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
                async with self.write_engine.connect() as check_conn:
                    violations = (await check_conn.exec_driver_sql("PRAGMA foreign_key_check")).all()
                    if violations:
                        raise RuntimeError(f"数据库迁移后外键校验失败: {violations}")
            finally:
                await mig_engine.dispose()
            self._initialized = True
            log.info(
                "控制面数据库初始化完成",
                event_name="db_initialized",
                db_path=str(self.db_path),
                alembic_ini=str(ini_path),
            )

    async def ensure_initialized(self) -> None:
        """确保数据库已完成迁移初始化。"""
        if not self._initialized:
            await self.init()

    def _record_tx_duration(self, elapsed_ms: float) -> bool:
        self._last_tx_duration_ms = elapsed_ms
        if elapsed_ms <= self.slow_tx_threshold_ms:
            return False
        self._slow_tx_count += 1
        log.warning(
            "写事务耗时超过阈值（禁止在 uow 内执行慢 IO/网络调用）",
            event_name="db_slow_transaction",
            duration_ms=round(elapsed_ms, 1),
            threshold_ms=round(self.slow_tx_threshold_ms, 1),
        )
        if self._on_slow_tx is not None:
            self._on_slow_tx(elapsed_ms)
        return True

    @asynccontextmanager
    async def uow(self) -> AsyncGenerator[UnitOfWork]:
        """进入显式 ``BEGIN IMMEDIATE`` 写事务；同一协程内嵌套调用自动使用 SAVEPOINT。"""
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
            try:
                async with self.write_session_factory() as session, session.begin():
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
                if started is not None:
                    elapsed_ms = (self._monotonic() - started) * 1000.0
                    is_slow = self._record_tx_duration(elapsed_ms)

        if unit.pending_events:
            self.event_bus.publish(unit.pending_events)

        if is_slow and not exc_occurred and self.strict_slow_tx:
            raise SlowTransactionError(elapsed_ms, self.slow_tx_threshold_ms)

    @asynccontextmanager
    async def read_session(self) -> AsyncGenerator[AsyncSession]:
        """获取免锁 WAL 快照读会话；若处于活跃 ``uow()`` 内则复用当前写会话保证读己之写。"""
        await self.ensure_initialized()
        current = self._current_uow.get(None)
        if current is not None:
            yield current.session
            return
        async with self.read_session_factory() as session:
            yield session

    async def notify(
        self,
        entity: str,
        action: ChangeAction,
        entity_id: str,
        *,
        scope: dict[str, Any] | None = None,
        revision: int | None = None,
        patch: dict[str, Any] | None = None,
    ) -> None:
        """在独立短事务中记录实体变更并在提交后广播。"""
        async with self.uow() as unit:
            unit.track(entity, action, entity_id, scope=scope, revision=revision, patch=patch)

    async def _run_bg(self, label: str, coro: Coroutine[Any, Any, None]) -> None:
        try:
            await coro
        except asyncio.CancelledError:
            raise
        except Exception:  # noqa: BLE001  # 后台任务隔离未知异常并记录完整堆栈
            log.exception("后台数据库任务失败", event_name="db_bg_task_failed", task_label=label)

    def schedule(self, label: str, coro: Coroutine[Any, Any, None]) -> None:
        """在同步回调中向当前事件循环调度异步数据库任务并纳入停机排空等待。"""
        try:
            loop = asyncio.get_running_loop()
        except RuntimeError:
            coro.close()
            log.warning("无运行中事件循环，跳过后台数据库任务", event_name="db_bg_task_skipped", task_label=label)
            return
        task = loop.create_task(self._run_bg(label, coro), name=f"db:{label}")
        self._bg_tasks.add(task)
        task.add_done_callback(self._bg_tasks.discard)

    async def drain_background_tasks(self) -> None:
        """等待全部后台数据库通知任务执行完毕（供 LifespanCoordinator 第 3 步调用）。"""
        while self._bg_tasks:
            pending = list(self._bg_tasks)
            await asyncio.gather(*pending, return_exceptions=True)

    async def close(self) -> None:
        """排空后台任务并释放读写双引擎连接池（供 LifespanCoordinator 第 5 步最后执行）。"""
        await self.drain_background_tasks()
        await self.read_engine.dispose()
        await self.write_engine.dispose()


__all__ = [
    "DEFAULT_BUSY_TIMEOUT_MS",
    "DEFAULT_SLOW_TX_THRESHOLD_MS",
    "ChangeAction",
    "ChangeEvent",
    "Database",
    "EventBus",
    "SlowTransactionError",
    "UnitOfWork",
    "_run_alembic_upgrade",
    "resolve_alembic_ini_path",
    "resolve_orm_base",
    "run_alembic_upgrade",
    "utc",
]
