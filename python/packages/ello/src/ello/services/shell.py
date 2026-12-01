"""同一事件循环内的 Ello 服务资源与生命周期。"""

import asyncio
from collections.abc import Callable, Coroutine
from datetime import UTC, datetime
from functools import partial
from pathlib import Path
from typing import Any

from loguru import logger
from starlette.routing import BaseRoute

from ello import __version__
from ello.assembly import Assembly
from ello.connectors import ConnectorSender, ConnectorSource
from ello.connectors.feishu import register as register_feishu
from ello.connectors.qq import register as register_qq
from ello.core.settings import FileResolver, ModelFile
from ello.core.supervisor import Supervisor
from ello.core.timezone import owner_zone
from ello.db import Approval, Database, utc
from ello.harness import Harness, HarnessRequest
from ello.harness.antigravity import AntigravityHarness
from ello.harness.claude_code import ClaudeCodeHarness
from ello.harness.native import NativeHarness
from ello.repositories import ChangeRepository, SessionRepository
from ello_agent.models import CatalogResolver, StaticResolver
from ello_agent.tools import AnyTool

from .delegation import Delegate
from .facade_tools import facade_tools
from .inbox import Inbox
from .memory.facade import DREAM_PROMPT, FacadeMemory
from .outbox import Outbox
from .permissions import ApprovalExecution, Approvals
from .recovery import recover
from .streams import Drafts
from .timers import Timers
from .worker import Worker


class Shell:
    """常驻 Ello 服务生命周期协调器：装配数据库、各领域服务与连接器循环。"""

    def __init__(
        self,
        assembly: Assembly,
        clock: Callable[[], datetime] = lambda: datetime.now(UTC),
        *,
        system_etc: Path = Path("/etc"),
    ) -> None:
        self.assembly = assembly
        self.home, self.config = assembly.paths.home, assembly.config
        for folder in ("sessions", "workspace/inbox", "logs", "run", "agents", "skills", "memory"):
            (self.home / folder).mkdir(parents=True, exist_ok=True)
        self.zone = owner_zone(self.config.timezone, system_etc)
        self.db = Database(self.home, clock)
        self.sessions = SessionRepository(self.db)
        self.changes = ChangeRepository(self.db)
        assembly.library.memory().on_change = lambda change: self.db.schedule_notify("memory", change.name)
        self.started = self.db.now()
        self.inbox, self.outbox, self.drafts = (
            Inbox(self.db),
            Outbox(
                self.db,
                self.config.outbox,
                self.config.quiet_hours,
                self.zone,
                self.config.connectors.proactive_targets,
            ),
            Drafts(),
        )
        self.timers = Timers(self.inbox, self.config.timers, self.zone)

        def tools(request: HarnessRequest) -> tuple[AnyTool, ...]:
            if request.definition.name != "ello":
                return ()
            return (
                *facade_tools(self.timers, self.outbox, request),
                Delegate(self.worker, assembly.agents, request.session_id),
            )

        self.approvals = Approvals(self.inbox, self.outbox, self.config.permissions)
        native = self.native = NativeHarness(
            assembly.deps,
            self.touch,
            tools,
            lambda req: partial(self.approvals.gate, req.session_id, req.run_id),
            tracing=assembly.tracing,
        )

        def with_memory(harness: Harness) -> Harness:
            if assembly.memory is None:
                return harness
            return FacadeMemory(harness, assembly.memory, self.db, self.config.memory.feedback_max_chars)

        self.worker = Worker(
            self.db,
            self.inbox,
            self.outbox,
            {
                "native": with_memory(native),
                "claude-code": with_memory(
                    ClaudeCodeHarness(self.db, assembly.sessions, self.config.harness.claude_code.bin)
                ),
                "antigravity": with_memory(
                    AntigravityHarness(self.db, assembly.sessions, self.config.harness.antigravity)
                ),
            },
            assembly.deps,
            self.drafts,
            self.config.worker.merge_window_seconds,
            self.zone,
            self.config,
            assembly.credentials,
        )
        self.models: dict[str, Any] = {}
        self._stamp: object = object()
        self._started = False
        self.on_fatal: Callable[[str, BaseException | None], None] | None = None
        self.supervisor = Supervisor(on_fatal=self._handle_fatal)
        self.sources: list[ConnectorSource] = []
        self.routes: list[BaseRoute] = []
        self.health_fields: dict[str, Callable[[], Any]] = {}
        self.feishu = register_feishu(self)
        self.qq = register_qq(self)

    def _handle_fatal(self, name: str, exc: BaseException | None) -> None:
        if self.on_fatal is not None:
            self.on_fatal(name, exc)

    async def _execute_approval(self, row: Approval) -> ApprovalExecution:
        session = await self.sessions.get(row.session_id)
        if session is None:
            return ApprovalExecution(False, "执行失败：会话已不存在。")
        path = self.assembly.agents.paths.get(session.agent)
        if not path or not path.is_file():
            return ApprovalExecution(False, "执行失败：Agent 定义已不存在。")
        if session.harness != "native":
            return ApprovalExecution(False, "执行失败：会话不是原生 Harness。")
        req = self.worker.request(session, row.run_id, [])
        return await self.native.execute(
            req, {"name": row.tool, "call_id": row.call_id, "arguments": row.arguments}, row.read_version
        )

    def register_connector(self, sender: ConnectorSender, source: ConnectorSource | None = None) -> None:
        """在启动前注册外发连接器与入站源。"""
        if self._started or sender.name in self.outbox.senders:
            raise ValueError("连接器须在启动前注册且不能重名")
        self.outbox.senders[sender.name] = sender
        if source is not None:
            self.sources.append(source)

    def touch(self, sid: str) -> None:
        """在记录落盘回调中异步刷新会话 updated_at。"""
        self.db.schedule(f"touch:{sid}", self.sessions.touch(sid))

    def _probe_models(self, prev_stamp: object) -> tuple[object, dict[str, Any] | None]:
        """探测配置来源文件并解析模型目录视图；不访问数据库，可在工作线程执行。"""
        source = self.config.models
        path = (
            (source.file or self.home / "models.json").expanduser()
            if source.source == "file"
            else self.assembly.paths.config
        )
        try:
            st = path.stat()
            stamp: object = (st.st_mtime_ns, st.st_size)
        except OSError:
            stamp = None
        if stamp == prev_stamp:
            return stamp, None
        view: dict[str, Any] = dict(
            source=source.source,
            path=str(path),
            ok=False,
            error="model_source_error",
            primary=None,
            auxiliary=None,
            models=[],
        )
        try:
            resolver = source.resolver(self.home)
            primary, aux = (
                (resolver.resolve_sync(r).name for r in ("primary", "auxiliary"))
                if isinstance(resolver, (CatalogResolver, FileResolver, StaticResolver))
                else (asyncio.run(resolver.resolve(r)).name for r in ("primary", "auxiliary"))
            )
            entries = (
                [m.model_dump(mode="json") for m in ModelFile.model_validate_json(path.read_bytes()).models]
                if source.source == "file"
                else [{"id": k, "name": k, "api_model": p.api_model} for k, p in source.profiles.items()]
            )
            view.update(ok=True, error=None, primary=primary, auxiliary=aux, models=entries)
        except Exception as exc:  # 模型探测失败时降级视图并记录告警
            logger.warning("模型目录探测失败 ({}): {}", type(exc).__name__, exc)
        return stamp, view

    def _apply_models(self, stamp: object, view: dict[str, Any] | None, *, notify: bool = True) -> bool:
        """在主事件循环线程更新模型视图；非首次加载且内容变化时写入 changes。"""
        if view is None:
            return False
        prev = self.models
        self._stamp = stamp
        self.models = view
        if notify and prev and view != prev:
            self.db.schedule_notify("models", self.config.models.source)
            return True
        return False

    def refresh_models(self, *, notify: bool = True) -> bool:
        """同步探测并刷新模型目录视图，仅在主线程调用。"""
        stamp, view = self._probe_models(self._stamp)
        return self._apply_models(stamp, view, notify=notify)

    async def _monitor(self) -> None:
        while True:
            await asyncio.sleep(5)
            stamp, view = await asyncio.to_thread(self._probe_models, self._stamp)
            self._apply_models(stamp, view)

    async def health(self) -> dict[str, Any]:
        """汇总 Ello 服务健康状态，使用单次聚合查询读取全部表计数。"""
        counts = await self.changes.health_counts()
        degraded = (
            not self.models["ok"]
            or counts["outbox_dead"]
            or counts["outbox_uncertain"]
            or (self.feishu is not None and not self.feishu.connected)
            or (self.qq is not None and not self.qq.connected)
        )
        until = self.outbox.quiet_until(self.db.clock())
        return {
            "status": "degraded" if degraded else "ok",
            "version": __version__,
            "started_at": self.started,
            "timezone": str(self.zone),
            "connectors": {
                "feishu": self.feishu.health()
                if self.feishu
                else {"enabled": False, "connected": False, "error": None},
                "qq": self.qq.health() if self.qq else {"enabled": False, "connected": False, "error": None},
            },
            "counts": counts,
            "quiet_hours": {"active": until is not None, "until": utc(until) if until else None},
            "model_source": {k: self.models[k] for k in ("source", "ok", "error", "primary")},
        } | {k: f() for k, f in self.health_fields.items()}

    async def start(self) -> None:
        """初始化数据库迁移、执行崩溃恢复并启动后台循环。"""
        await self.db.init()
        stamp, view = await asyncio.to_thread(self._probe_models, self._stamp)
        self._apply_models(stamp, view, notify=False)
        try:
            await self.timers.ensure_dream(self.config.memory.enabled, self.config.memory.dream_cron, DREAM_PROMPT)
        except Exception as exc:  # 系统日程同步失败不阻塞服务启动
            logger.error("系统日程 dream 同步失败（{}），服务继续启动", type(exc).__name__)
        if self.assembly.memory:
            await self.assembly.memory.start()
        await recover(self.worker, self.config.recovery.max_resumes)
        await self.approvals.recover()
        self._started = True
        self.supervisor.add("worker", self.worker.run, restart="never", fatal=True, group="core")
        self.supervisor.add("outbox", self.outbox.run, restart="always", group="core")
        self.supervisor.add("monitor", self._monitor, restart="always", group="core")
        self.supervisor.add(
            "approvals", lambda: self.approvals.run(self._execute_approval), restart="always", group="core"
        )
        self.supervisor.add("timers", self.timers.run, restart="always", group="receiver")
        for idx, source in enumerate(self.sources):
            self.supervisor.add(
                f"connector:{idx}", lambda s=source: s.run(self.inbox), restart="always", group="receiver"
            )
        self.supervisor.start()

    def drain(self) -> None:
        """停止接收新事件并通知 Worker 排空退出。"""
        self.supervisor.cancel_group("receiver")
        self.worker.stopping = True
        self.inbox.wake.set()

    async def _cleanup_step(self, name: str, coro: Coroutine[Any, Any, Any]) -> None:
        try:
            await coro
        except Exception:  # 关服清理各步骤彼此隔离，避免单步异常泄漏后续资源
            logger.exception("关服清理步骤 {} 失败", name)

    async def _cancel_titles(self) -> None:
        titles = list(self.worker.titles)
        for job in titles:
            job.cancel()
        if titles:
            await asyncio.gather(*titles, return_exceptions=True)

    async def close(self) -> None:
        """优雅关闭全部后台任务、记忆服务、装配资源与数据库连接池。"""
        self.drain()
        await self._cleanup_step(
            "stop_external",
            self.worker.stop_external(timeout=self.config.recovery.shutdown_grace_seconds),
        )
        await self._cleanup_step("wait_receivers", self.supervisor.wait_group("receiver"))
        worker_task = self.supervisor.task("worker")
        if worker_task is not None and not worker_task.done():
            done, _ = await asyncio.wait([worker_task], timeout=self.config.recovery.shutdown_grace_seconds)
            if not done:
                logger.warning(
                    "Worker 在宽限期 {}s 内未完成，将取消剩余任务",
                    self.config.recovery.shutdown_grace_seconds,
                )
        await self._cleanup_step("supervisor", self.supervisor.stop())
        if self.qq is not None:
            await self._cleanup_step("qq_client", self.qq.client.aclose())
        await self._cleanup_step("titles", self._cancel_titles())
        if self.assembly.memory:
            await self._cleanup_step("memory", self.assembly.memory.drain(5))
        await self._cleanup_step("assembly", self.assembly.close())
        await self._cleanup_step("db", self.db.close())
