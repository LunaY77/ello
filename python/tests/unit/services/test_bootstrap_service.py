# pyright: strict
"""`BootstrapService` 领域聚合、降级探活、脱敏与薄路由边界单元测试。"""

from __future__ import annotations

import ast
import inspect
from datetime import UTC, datetime
from pathlib import Path

from pydantic import SecretStr

from ello.api.v1 import bootstrap as bootstrap_route
from ello.core.database import Database
from ello.core.lifespan import LifespanCoordinator
from ello.core.settings import LangfuseExporter, TracingConfig
from ello.models import SessionRow
from ello.services.bootstrap import BootstrapService
from ello.services.bots import BotRepository
from ello.services.harness import HarnessRegistry, JsonlSessionStoreV4, NativeHarness
from ello.services.inbox import InboxRepository
from ello.services.runs import RunRepository
from ello.services.sessions import SessionRepository
from ello.services.settings import AppSettingsService
from ello.services.workspace.repository import ProjectRepository, WorktreeRepository
from ello.tracing.health import TracingExportHealth
from ello_agent.models import CatalogResolver, ModelProfile


def test_bootstrap_route_has_no_orm_sql_or_os_imports() -> None:
    """架构边界回归：路由层 `api/v1/bootstrap.py` 严禁直接导入 ORM、SQLAlchemy 或 `os`。"""
    source = inspect.getsource(bootstrap_route)
    tree = ast.parse(source)
    imported_roots: set[str] = set()
    for node in ast.walk(tree):
        if isinstance(node, ast.Import):
            for alias in node.names:
                imported_roots.add(alias.name)
        elif isinstance(node, ast.ImportFrom) and node.module:
            imported_roots.add(node.module)

    for module in imported_roots:
        assert module != "os"
        assert not module.startswith("sqlalchemy")
        assert not module.startswith("ello.models")


async def test_bootstrap_service_aggregates_entities_and_redacts_observability(tmp_path: Path) -> None:
    db = Database(tmp_path, clock=lambda: datetime(2026, 12, 10, 12, 0, tzinfo=UTC))
    await db.init()
    try:
        bot = await BotRepository(db).create(handle="arch-bot", display_name="Arch Bot", default_harness_id="native")
        sess = await SessionRepository(db).create(session_kind="project", bot_id=bot.id, harness_id="native")
        async with db.uow() as uow:
            sess_row = await uow.session.get(SessionRow, sess.id)
            assert sess_row is not None
            sess_row.latest_seq = 3
        await RunRepository(db).create(
            session_id=sess.id,
            bot_id=bot.id,
            harness_id="native",
            trigger_kind="user",
            status="running",
        )
        await InboxRepository(db).create(
            kind="cmd",
            bot_id=bot.id,
            session_id=sess.id,
            title="Approve command",
            payload={"tool": "bash", "cmd": "ls"},
        )
        proj = await ProjectRepository(db).create(
            name="demo-proj",
            root_path=str(tmp_path / "demo-proj"),
            is_git_repo=True,
            default_branch="main",
            default_bot_id=bot.id,
        )
        await WorktreeRepository(db).create(
            project_id=proj.id,
            branch="main",
            path=str(tmp_path / "demo-proj"),
            is_primary=True,
        )

        tracing_cfg = TracingConfig(
            exporter="langfuse",
            content="metadata",
            langfuse=LangfuseExporter(
                base_url="http://user:pw-secret@127.0.0.1:3000/lf?key=leaked",  # type: ignore[arg-type]
                public_key="pk-lf-secret",
            ),
        )
        service = BootstrapService(db, environ={"LANGFUSE_SECRET_KEY": "sk-lf-env-secret"})

        health = await service.get_health(
            lifespan=LifespanCoordinator(),
            host_bridge=None,
            tracing_config=tracing_cfg,
            export_health=TracingExportHealth(),
        )
        assert health.status == "ok"
        assert health.db_ok is True
        assert health.active_runs == 1
        assert health.connectors_connected == 0
        assert health.observability.langfuse_base_url == "http://127.0.0.1:3000/lf"

        boot = await service.get_bootstrap(
            settings_service=AppSettingsService(db),
            harness_registry=None,
            tracing_config=tracing_cfg,
            export_health=TracingExportHealth(),
        )
        assert boot.api_schema_version == 2
        assert boot.inbox_pending_count == 1
        assert len(boot.bots) == 1
        assert boot.bots[0].handle == "arch-bot"
        assert boot.bots[0].active_run_count == 1
        assert boot.bots[0].pending_inbox_count == 1
        assert boot.bots[0].unread_session_count == 1
        assert len(boot.projects) == 1
        assert boot.projects[0].name == "demo-proj"
        assert len(boot.projects[0].worktrees) == 1
        assert boot.observability.langfuse_configured is True
        assert boot.observability.trace_url_template == "http://127.0.0.1:3000/lf/trace/{trace_id}"
    finally:
        await db.close()


async def test_bootstrap_service_health_degrades_without_db_and_reports_draining() -> None:
    service = BootstrapService(None, environ={})
    degraded = await service.get_health(
        lifespan=None,
        host_bridge=None,
        tracing_config=TracingConfig(),
        export_health=TracingExportHealth(),
    )
    assert degraded.status == "degraded"
    assert degraded.db_ok is False
    assert degraded.active_runs == 0

    lifespan = LifespanCoordinator()
    await lifespan.shutdown()
    draining = await service.get_health(
        lifespan=lifespan,
        host_bridge=None,
        tracing_config=TracingConfig(),
        export_health=TracingExportHealth(),
    )
    assert draining.status == "draining"
    assert draining.draining is True


async def test_bootstrap_populates_native_model_count_before_harnesses_probe(tmp_path: Path) -> None:
    """回归 P1-1：首次调用 `get_bootstrap()` 即自动探测进程内 `native` 模型目录并回报准确 `model_count`。"""
    db = Database(tmp_path, clock=lambda: datetime(2026, 12, 10, 12, 0, tzinfo=UTC))
    await db.init()
    resolver = CatalogResolver(
        profiles={
            "primary-pro": ModelProfile(
                api_model="zai/glm-5.4",
                base_url="https://api.example.invalid/v1",
                api_key=SecretStr("sk-test-1"),
                context_window=1_000_000,
            ),
            "helper-mini": ModelProfile(
                api_model="gpt-5-mini",
                base_url="https://api.example.invalid/v1",
                api_key=SecretStr("sk-test-2"),
            ),
        },
        roles={"primary": "primary-pro", "auxiliary": "helper-mini"},
    )
    native = NativeHarness(model_resolver=resolver, session_store=JsonlSessionStoreV4(tmp_path / "sessions"))
    registry = HarnessRegistry((native,))
    try:
        service = BootstrapService(db, environ={})
        boot = await service.get_bootstrap(
            settings_service=AppSettingsService(db),
            harness_registry=registry,
            tracing_config=TracingConfig(),
            export_health=TracingExportHealth(),
        )
        assert len(boot.harnesses) == 1
        native_summary = boot.harnesses[0]
        assert native_summary.harness_id == "native"
        assert native_summary.installed is True
        assert native_summary.healthy is True
        assert native_summary.cli_version == "in-process"
        assert native_summary.model_count == 2
    finally:
        await registry.aclose()
        await db.close()
