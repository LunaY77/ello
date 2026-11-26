"""同一事件循环内的外壳资源与生命周期。"""

import asyncio
import sqlite3
from collections.abc import Callable
from datetime import UTC, datetime
from functools import partial
from pathlib import Path
from typing import Any

from loguru import logger

from ello import __version__
from ello.assembly import Assembly
from ello.channels import ChannelSender, ChannelSource
from ello.channels.feishu import register as register_feishu
from ello.core.settings import FileResolver, ModelFile
from ello.core.timezone import owner_zone
from ello.db import Database, utc
from ello.harness.claude_code import ClaudeCodeHarness
from ello.harness.native import NativeHarness
from ello_agent.models import CatalogResolver, StaticResolver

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
    def __init__(
        self,
        assembly: Assembly,
        clock: Callable[[], datetime] = lambda: datetime.now(UTC),
        *,
        system_etc: Path = Path("/etc"),
    ):
        self.assembly = assembly
        self.home, self.config = assembly.paths.home, assembly.config
        for folder in ("sessions", "workspace/inbox", "logs", "run", "agents", "skills", "memory"):
            (self.home / folder).mkdir(parents=True, exist_ok=True)
        self.zone = owner_zone(self.config.timezone, system_etc)
        self.db = Database(self.home, clock)
        assembly.library.memory().on_change = lambda change: self.db.notify("memory", change.name)
        self.started = self.db.now()
        self.inbox, self.outbox, self.drafts = (
            Inbox(self.db),
            Outbox(self.db, self.config.outbox, self.config.quiet_hours, self.zone),
            Drafts(),
        )
        self.timers = Timers(self.inbox, self.config.timers, self.zone)

        def tools(request):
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

        def with_memory(harness):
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
        self.loops: list[asyncio.Task] = []
        self.sources: list[ChannelSource] = []
        self.receivers: list[asyncio.Task] = []
        self.health_fields: dict[str, Callable[[], Any]] = {}
        self.feishu = register_feishu(self)

    async def _execute_approval(self, row: sqlite3.Row) -> ApprovalExecution:
        session = self.db.sql.execute("SELECT * FROM sessions WHERE id=?", (row["session_id"],)).fetchone()
        if not session:
            return ApprovalExecution(False, "执行失败：会话已不存在。")
        path = self.assembly.agents.paths.get(session["agent"])
        if not path or not path.is_file():
            return ApprovalExecution(False, "执行失败：Agent 定义已不存在。")
        if session["harness"] != "native":
            return ApprovalExecution(False, "执行失败：会话不是原生 Harness。")
        req = self.worker.request(session, row["run_id"], [])
        return await self.native.execute(
            req, dict(name=row["tool"], call_id=row["call_id"], arguments=row["arguments"]), row["read_version"]
        )

    def register_channel(self, sender: ChannelSender, source: ChannelSource | None = None) -> None:
        if self.loops or sender.name in self.outbox.senders:
            raise ValueError("渠道须在启动前注册且不能重名")
        self.outbox.senders[sender.name] = sender
        if source is not None:
            self.sources.append(source)

    def touch(self, sid: str) -> None:
        with self.db.transaction() as sql:
            sql.execute("UPDATE sessions SET updated_at=utc_now() WHERE id=?", (sid,))

    def _probe_models(self, prev_stamp: object) -> tuple[object, dict[str, Any] | None]:
        """探测模型来源文件并解析模型目录视图；不访问数据库，可在工作线程执行。"""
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
        except Exception as exc:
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
            self.db.notify("models", self.config.models.source)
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

    def health(self) -> dict[str, Any]:
        def count(table, status):
            return self.db.sql.execute(f"SELECT count(*) FROM {table} WHERE status=?", (status,)).fetchone()[0]

        counts = dict(
            running_runs=count("runs", "running"),
            pending_events=count("events", "pending"),
            outbox_pending=count("outbox", "pending"),
            outbox_dead=count("outbox", "dead"),
            outbox_uncertain=count("outbox", "uncertain"),
            approvals_pending=count("approvals", "pending"),
        )
        degraded = (
            not self.models["ok"]
            or counts["outbox_dead"]
            or counts["outbox_uncertain"]
            or (self.feishu is not None and not self.feishu.connected)
        )
        until = self.outbox.quiet_until(self.db.clock())
        return dict(
            status="degraded" if degraded else "ok",
            version=__version__,
            started_at=self.started,
            timezone=str(self.zone),
            channels={
                "feishu": self.feishu.health() if self.feishu else dict(enabled=False, connected=False, error=None)
            },
            counts=counts,
            quiet_hours=dict(active=until is not None, until=utc(until) if until else None),
            model_source={k: self.models[k] for k in ("source", "ok", "error", "primary")},
        ) | {k: f() for k, f in self.health_fields.items()}

    async def start(self) -> None:
        stamp, view = await asyncio.to_thread(self._probe_models, self._stamp)
        self._apply_models(stamp, view, notify=False)
        try:
            self.timers.ensure_dream(self.config.memory.enabled, self.config.memory.dream_cron, DREAM_PROMPT)
        except Exception as exc:
            logger.error("系统日程 dream 同步失败（{}），外壳继续启动", type(exc).__name__)
        if self.assembly.memory:
            await self.assembly.memory.start()
        await recover(self.worker, self.config.recovery.max_resumes)
        self.approvals.recover()
        self.loops = [asyncio.create_task(f()) for f in (self.worker.run, self.outbox.run, self._monitor)]

        self.loops.append(asyncio.create_task(self.approvals.run(self._execute_approval)))
        self.receivers = [asyncio.create_task(source.run(self.inbox)) for source in self.sources]
        self.receivers.append(asyncio.create_task(self.timers.run()))

    def drain(self) -> None:
        for task in self.receivers:
            task.cancel()
        self.worker.stopping = True
        self.inbox.wake.set()

    async def close(self) -> None:
        self.drain()
        await self.worker.stop_external()
        await asyncio.gather(*self.receivers, return_exceptions=True)
        await self.loops[0]
        for job in [*self.loops[1:], *self.worker.titles]:
            job.cancel()
        await asyncio.gather(*self.loops[1:], *self.worker.titles, return_exceptions=True)
        if self.assembly.memory:
            await self.assembly.memory.drain(5)
        await self.assembly.close()
        self.db.sql.close()
