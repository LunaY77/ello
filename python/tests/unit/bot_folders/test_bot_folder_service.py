# pyright: strict
"""左侧栏 Bot 文件夹服务、Bot 归属更新与 `/v1/bot-folders` HTTP 路由单元测试。"""

from __future__ import annotations

from datetime import UTC, datetime, timedelta
from pathlib import Path

import pytest
from fastapi import FastAPI
from httpx import ASGITransport, AsyncClient
from sqlalchemy import update

from ello.api.deps import require_auth
from ello.api.errors import register_exception_handlers
from ello.api.v1 import v1_router
from ello.core.database import Database
from ello.core.errors import InvalidRequestError, ResourceNotFoundError, RevisionConflictError
from ello.core.settings import TracingConfig
from ello.models import SessionRow
from ello.services.bootstrap import BootstrapService
from ello.services.bot_folders import (
    BotFolderService,
    CreateBotFolderInput,
    ReorderBotFoldersInput,
    UpdateBotFolderInput,
)
from ello.services.bots import BotRegistry, CreateBotInput, UpdateBotInput
from ello.services.settings import AppSettingsService
from ello.tracing.health import TracingExportHealth
from tests.runtime_helpers import mount_test_runtime


class _Clock:
    def __init__(self) -> None:
        self.current = datetime(2026, 12, 12, 12, 0, 0, tzinfo=UTC)

    def __call__(self) -> datetime:
        ts = self.current
        self.current = ts + timedelta(seconds=1)
        return ts


async def _make_stack(tmp_path: Path) -> tuple[Database, BotRegistry, BotFolderService]:
    db = Database(tmp_path, _Clock())
    await db.init()
    registry = BotRegistry(db, tmp_path)
    folder_service = BotFolderService(db)
    return db, registry, folder_service


@pytest.mark.asyncio
async def test_bot_folder_crud_reorder_atomic_assign_and_safe_ungroup(tmp_path: Path) -> None:
    """覆盖文件夹创建、原子归入 Bot、重命名、乐观锁冲突、排序与安全解散（零删 Bot）。"""
    db, registry, folders = await _make_stack(tmp_path)
    try:
        lead = await registry.create(CreateBotInput(name="lead"))
        designer = await registry.create(CreateBotInput(name="designer"))
        ops = await registry.create(CreateBotInput(name="ops"))

        # 1. 创建文件夹并原子归入两个 Bot
        core = await folders.create_folder(CreateBotFolderInput(name="研发主力", bot_ids=(lead.id, designer.id)))
        assert core.id.startswith("bfld_")
        assert core.position == 0
        assert core.revision == 1

        lead_after = await registry.get(lead.id)
        designer_after = await registry.get(designer.id)
        assert lead_after.folder_id == core.id
        assert lead_after.folder_position == 0
        assert designer_after.folder_id == core.id
        assert designer_after.folder_position == 1

        # 2. 在顶部插入第二个文件夹（position=0），自动推移旧文件夹位序
        top = await folders.create_folder(CreateBotFolderInput(name="运维巡检", position=0))
        listed = await folders.list_folders()
        assert [(f.id, f.position) for f in listed.items] == [(top.id, 0), (core.id, 1)]

        # 3. 重命名与乐观锁冲突校验
        renamed = await folders.update_folder(
            top.id,
            UpdateBotFolderInput(name="日常运维", expected_revision=top.revision),
        )
        assert renamed.name == "日常运维"
        assert renamed.revision == top.revision + 1

        with pytest.raises(RevisionConflictError):
            await folders.update_folder(
                top.id,
                UpdateBotFolderInput(name="Stale", expected_revision=1),
            )

        # 4. 批量重排文件夹顺序
        reordered = await folders.reorder_folders(ReorderBotFoldersInput(ordered_ids=(core.id, top.id)))
        assert [(f.id, f.position) for f in reordered.items] == [(core.id, 0), (top.id, 1)]

        with pytest.raises(InvalidRequestError):
            await folders.reorder_folders(ReorderBotFoldersInput(ordered_ids=(core.id, core.id)))

        # 5. 通过 BotRegistry.update 移动 Bot 进出文件夹
        ops_moved = await registry.update(
            ops.id,
            UpdateBotInput(expected_revision=ops.revision, folder_id=top.id, folder_position=0),
        )
        assert ops_moved.folder_id == top.id
        ops_removed = await registry.update(
            ops.id,
            UpdateBotInput(expected_revision=ops_moved.revision, folder_id=None),
        )
        assert ops_removed.folder_id is None
        assert ops_removed.folder_position == 0

        # 非法 folder_id 拒绝
        with pytest.raises(ResourceNotFoundError):
            await registry.update(
                ops.id,
                UpdateBotInput(expected_revision=ops_removed.revision, folder_id="bfld_missing"),
            )

        # 6. 解散文件夹：组内 Bot 完好无损释放回未分组
        await folders.delete_folder(core.id)
        remaining = await folders.list_folders()
        assert [(f.id, f.position) for f in remaining.items] == [(top.id, 0)]

        lead_released = await registry.get(lead.id)
        designer_released = await registry.get(designer.id)
        assert lead_released.folder_id is None
        assert lead_released.folder_position == 0
        assert designer_released.folder_id is None
        assert designer_released.folder_position == 0
    finally:
        await db.close()


@pytest.mark.asyncio
async def test_bot_folder_mark_all_read_and_bootstrap_snapshot(tmp_path: Path) -> None:
    """验证文件夹批量标已读与 `/v1/bootstrap` 同步下发文件夹列表和 Bot `folder_id`。"""
    db, registry, folders = await _make_stack(tmp_path)
    try:
        bot_a = await registry.create(CreateBotInput(name="alpha"))
        bot_b = await registry.create(CreateBotInput(name="beta"))
        folder = await folders.create_folder(CreateBotFolderInput(name="核心组", bot_ids=(bot_a.id,)))

        # 给 alpha 与 beta 的 Home Session 写入未读序号
        async with db.uow() as uow:
            await uow.session.execute(
                update(SessionRow)
                .where(SessionRow.bot_id.in_((bot_a.id, bot_b.id)))
                .values(latest_seq=5, last_read_seq=1)
            )

        bootstrap = await BootstrapService(db).get_bootstrap(
            settings_service=AppSettingsService(db),
            harness_registry=None,
            tracing_config=TracingConfig(),
            export_health=TracingExportHealth(),
        )
        assert len(bootstrap.bot_folders) == 1
        assert bootstrap.bot_folders[0].id == folder.id
        by_id = {b.id: b for b in bootstrap.bots}
        assert by_id[bot_a.id].folder_id == folder.id
        assert by_id[bot_a.id].unread_session_count == 1
        assert by_id[bot_b.id].folder_id is None
        assert by_id[bot_b.id].unread_session_count == 1

        # 仅将核心组内 alpha 的未读会话标为已读，不影响组外 beta
        res = await folders.mark_all_read(folder.id)
        assert res.folder_id == folder.id
        assert res.marked_session_count == 1

        bootstrap_after = await BootstrapService(db).get_bootstrap(
            settings_service=AppSettingsService(db),
            harness_registry=None,
            tracing_config=TracingConfig(),
            export_health=TracingExportHealth(),
        )
        by_id_after = {b.id: b for b in bootstrap_after.bots}
        assert by_id_after[bot_a.id].unread_session_count == 0
        assert by_id_after[bot_b.id].unread_session_count == 1
    finally:
        await db.close()


@pytest.mark.asyncio
async def test_bot_folders_http_routes_and_group_routes_removed(tmp_path: Path) -> None:
    """端到端验证 `/v1/bot-folders` 全套 HTTP 路由，并确认 `/v1/bot-groups` 返回 404。"""
    db, registry, folders = await _make_stack(tmp_path)
    try:
        app = FastAPI()
        register_exception_handlers(app)
        app.dependency_overrides[require_auth] = lambda: None
        app.include_router(v1_router)
        mount_test_runtime(
            app,
            database=db,
            bot_registry=registry,
            bot_folder_service=folders,
        )

        transport = ASGITransport(app=app)
        async with AsyncClient(transport=transport, base_url="http://test") as client:
            # 旧群聊端点已彻底移除
            assert (await client.get("/v1/bot-groups")).status_code == 404

            # 创建文件夹与 Bot
            f1 = (await client.post("/v1/bot-folders", json={"name": "研发主力"})).json()
            f2 = (await client.post("/v1/bot-folders", json={"name": "运维巡检"})).json()
            assert str(f1["id"]).startswith("bfld_")

            # 列表与排序
            r_list = await client.get("/v1/bot-folders")
            assert r_list.status_code == 200
            assert [item["id"] for item in r_list.json()["items"]] == [f1["id"], f2["id"]]

            r_reorder = await client.post("/v1/bot-folders/reorder", json={"ordered_ids": [f2["id"], f1["id"]]})
            assert r_reorder.status_code == 200
            assert [item["id"] for item in r_reorder.json()["items"]] == [f2["id"], f1["id"]]

            # 重命名与 mark-read
            r_patch = await client.patch(f"/v1/bot-folders/{f1['id']}", json={"name": "核心研发"})
            assert r_patch.status_code == 200
            assert r_patch.json()["name"] == "核心研发"

            r_read = await client.post(f"/v1/bot-folders/{f1['id']}/mark-read")
            assert r_read.status_code == 200
            assert r_read.json() == {"folder_id": f1["id"], "marked_session_count": 0}

            # 解散删除
            r_del = await client.delete(f"/v1/bot-folders/{f1['id']}")
            assert r_del.status_code == 204
            assert [item["id"] for item in (await client.get("/v1/bot-folders")).json()["items"]] == [f2["id"]]
    finally:
        await db.close()


async def test_bot_registry_maps_concurrent_deleted_folder_fk_violation_to_404(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """并发删除文件夹导致写入期外键失效时，应映射为领域 404（ResourceNotFoundError）且不遗留目录。"""
    from sqlalchemy.exc import IntegrityError

    db, registry, folders = await _make_stack(tmp_path)
    try:
        folder = await folders.create_folder(CreateBotFolderInput(name="并发目标"))
        bot = await registry.create(CreateBotInput(name="Beta", role="Dev"))

        # 1. 模拟 create 预检后文件夹在写事务前被并发删除（写事务内检查直接拦截并清理磁盘目录）
        async def _noop_ensure(_folder_id: str | None) -> None:
            return None

        monkeypatch.setattr(registry, "_ensure_folder_exists", _noop_ensure)
        await folders.delete_folder(folder.id)

        with pytest.raises(ResourceNotFoundError) as create_exc:
            await registry.create(CreateBotInput(name="Gamma", role="QA", folder_id=folder.id))
        assert create_exc.value.details["entity"] == "bot_folder"
        assert create_exc.value.details["entity_id"] == folder.id

        # 2. 模拟 update 在写事务内遭遇底层 SQLite 外键 IntegrityError -> 映射为 ResourceNotFoundError(404)
        async def _raise_fk_error(*_args: object, **_kwargs: object) -> object:
            raise IntegrityError(
                "UPDATE bots SET folder_id = ?",
                {"folder_id": folder.id},
                Exception("FOREIGN KEY constraint failed"),
            )

        folder2 = await folders.create_folder(CreateBotFolderInput(name="瞬时夹"))
        monkeypatch.setattr("ello.services.bots.service.update_bot_with_revision_in_tx", _raise_fk_error)

        with pytest.raises(ResourceNotFoundError) as update_exc:
            await registry.update(
                bot.id,
                UpdateBotInput(expected_revision=bot.revision, folder_id=folder2.id),
            )
        assert update_exc.value.details["entity"] == "bot_folder"
        assert update_exc.value.details["entity_id"] == folder2.id
    finally:
        await db.close()


def test_0008_offline_sql_upgrade_and_downgrade_are_symmetric(tmp_path: Path) -> None:
    """验证 0008 迁移在 Alembic 离线 --sql 模式下 upgrade 与 downgrade 的 DDL 严格对称。"""
    import io

    from alembic import command
    from alembic.config import Config

    import ello.migrations as migrations_pkg

    cfg = Config()
    cfg.set_main_option("script_location", str(Path(migrations_pkg.__file__).resolve().parent))
    cfg.set_main_option("sqlalchemy.url", f"sqlite:///{tmp_path / 'offline.db'}")

    up_buf = io.StringIO()
    cfg.output_buffer = up_buf
    command.upgrade(cfg, "0007_unify_bot_single_name:0008_bot_folders_replace_bot_groups", sql=True)
    up_sql = up_buf.getvalue()
    assert "DROP TABLE IF EXISTS bot_group_messages" in up_sql
    assert "DROP TABLE IF EXISTS bot_group_members" in up_sql
    assert "DROP TABLE IF EXISTS bot_groups" in up_sql
    assert "CREATE TABLE bot_folders" in up_sql
    assert "ADD COLUMN folder_id" in up_sql
    assert "ADD COLUMN folder_position" in up_sql

    down_buf = io.StringIO()
    cfg.output_buffer = down_buf
    command.downgrade(cfg, "0008_bot_folders_replace_bot_groups:0007_unify_bot_single_name", sql=True)
    down_sql = down_buf.getvalue()
    assert "DROP TABLE IF EXISTS bot_folders" in down_sql
    assert "DROP COLUMN folder_id" in down_sql
    assert "DROP COLUMN folder_position" in down_sql
    assert "CREATE TABLE bot_groups" in down_sql
    assert "CREATE TABLE bot_group_members" in down_sql
    assert "CREATE TABLE bot_group_messages" in down_sql
