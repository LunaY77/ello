"""同一事件循环内的外壳资源与生命周期。"""

import asyncio
import os
from collections.abc import Callable
from datetime import UTC, datetime
from pathlib import Path
from typing import Any
from zoneinfo import ZoneInfo

from . import __version__
from .assembly import Assembly
from .config.settings import ModelFile
from .db import Database
from .harness import ExecutionBoundary
from .harness.native import NativeHarness
from .inbox import Inbox
from .outbox import Outbox
from .recovery import recover
from .streams import Drafts
from .worker import Worker


class Shell:
    def __init__(self, assembly: Assembly, clock: Callable[[], datetime] = lambda: datetime.now(UTC)):
        self.assembly = assembly
        self.home, self.config = assembly.paths.home, assembly.config
        for folder in ("sessions", "workspace/inbox", "logs", "run", "agents", "skills", "memory"):
            (self.home / folder).mkdir(parents=True, exist_ok=True)
        name = self.config.timezone or os.getenv("TZ")
        if name:
            self.zone = ZoneInfo(name)
        else:
            try:
                with Path("/etc/localtime").open("rb") as f:
                    self.zone = ZoneInfo.from_file(f, key=str(Path("/etc/localtime").resolve()).split("zoneinfo/")[-1])
            except OSError:
                self.zone = ZoneInfo("UTC")
        self.db = Database(self.home, clock)
        self.started = self.db.now()
        self.inbox, self.outbox, self.drafts = Inbox(self.db), Outbox(self.db, self.config.outbox), Drafts()
        cwd = self.home / "workspace"
        boundary = ExecutionBoundary(
            "workspace",
            cwd,
            (cwd,),
            {
                k: os.environ[k]
                for k in ("PATH", "HOME", "LANG", "LC_ALL", "TZ", "TERM", "USER", "SHELL", "TMPDIR")
                if k in os.environ
            },
        )
        self.worker = Worker(
            self.db,
            self.inbox,
            self.outbox,
            NativeHarness(assembly.deps, self.touch),
            assembly.deps,
            self.drafts,
            self.config.worker.merge_window_seconds,
            self.zone,
            boundary,
        )
        self.models: dict[str, Any] = {}
        self._stamp: object = object()
        self.loops: list[asyncio.Task] = []
        self.health_fields: dict[str, Callable[[], Any]] = {}

    def touch(self, sid: str) -> None:
        with self.db.transaction() as sql:
            sql.execute("UPDATE sessions SET updated_at=utc_now() WHERE id=?", (sid,))

    def refresh_models(self) -> None:
        source = self.config.models
        path = (
            (source.file or self.home / "models.json").expanduser()
            if source.source == "file"
            else self.assembly.paths.config
        )
        try:
            stamp = path.stat().st_mtime_ns
        except OSError:
            stamp = None
        if stamp == self._stamp:
            return
        self._stamp = stamp
        view = dict(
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
            primary, aux = (resolver.resolve(r).name for r in ("primary", "auxiliary"))
            entries = (
                [m.model_dump(mode="json") for m in ModelFile.model_validate_json(path.read_bytes()).models]
                if source.source == "file"
                else [{"id": k, "name": k, "api_model": p.api_model} for k, p in source.profiles.items()]
            )
            view.update(ok=True, error=None, primary=primary, auxiliary=aux, models=entries)
        except Exception:
            pass
        self.models = view

    async def _monitor(self) -> None:
        while True:
            await asyncio.sleep(5)
            await asyncio.to_thread(self.refresh_models)

    def health(self) -> dict[str, Any]:
        def count(table, status):
            return self.db.sql.execute(f"SELECT count(*) FROM {table} WHERE status=?", (status,)).fetchone()[0]

        counts = dict(
            running_runs=count("runs", "running"),
            pending_events=count("events", "pending"),
            outbox_pending=count("outbox", "pending"),
            outbox_dead=count("outbox", "dead"),
            outbox_uncertain=count("outbox", "uncertain"),
            approvals_pending=None,
        )
        return dict(
            status="degraded" if not self.models["ok"] or counts["outbox_dead"] or counts["outbox_uncertain"] else "ok",
            version=__version__,
            started_at=self.started,
            timezone=str(self.zone),
            channels={"feishu": None},
            counts=counts,
            quiet_hours=None,
            model_source={k: self.models[k] for k in ("source", "ok", "error", "primary")},
        ) | {k: f() for k, f in self.health_fields.items()}

    async def start(self) -> None:
        await asyncio.to_thread(self.refresh_models)
        await recover(self.worker, self.config.recovery.max_resumes)
        self.loops = [asyncio.create_task(f()) for f in (self.worker.run, self.outbox.run, self._monitor)]

    def drain(self) -> None:
        self.worker.stopping = True
        self.inbox.wake.set()

    async def close(self) -> None:
        self.drain()
        await self.loops[0]
        for job in [*self.loops[1:], *self.worker.titles]:
            job.cancel()
        await asyncio.gather(*self.loops[1:], *self.worker.titles, return_exceptions=True)
        await self.assembly.close()
        self.db.sql.close()
