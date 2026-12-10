# pyright: strict
"""P0 回归：`MemoryCoordinatorInternalPort` 严格校验 `scope` 与 `project_id`，禁止静默越界写入 Bot 记忆。"""

from __future__ import annotations

from datetime import UTC, datetime
from pathlib import Path

import httpx
import pytest

from ello.api.internal import InternalBridgeDependencies, RunTokenRegistry, create_internal_bridge_app
from ello.assembly.bridges import MemoryCoordinatorInternalPort
from ello.core.database import Database
from ello.core.errors import DomainErrorCode, InvalidRequestError
from ello.services.bots import BotRepository
from ello.services.memory import MemoryCoordinator
from ello.services.workspace.repository import ProjectRepository


async def _setup_memory_port(
    tmp_path: Path,
) -> tuple[Database, MemoryCoordinator, MemoryCoordinatorInternalPort, str, str]:
    db = Database(tmp_path, clock=lambda: datetime(2026, 12, 10, 12, 0, tzinfo=UTC))
    await db.init()
    bot = await BotRepository(db).create(handle="mem-bot", display_name="Mem Bot", default_harness_id="native")
    proj = await ProjectRepository(db).create(
        name="mem-proj",
        root_path=str(tmp_path / "repo"),
        is_git_repo=True,
        default_branch="main",
        default_bot_id=bot.id,
    )
    coordinator = MemoryCoordinator(db, tmp_path)
    port = MemoryCoordinatorInternalPort(coordinator)
    return db, coordinator, port, bot.id, proj.id


async def test_memory_port_rejects_personal_scope_without_touching_bot_memory(tmp_path: Path) -> None:
    db, coordinator, port, bot_id, project_id = await _setup_memory_port(tmp_path)
    try:
        with pytest.raises(InvalidRequestError) as write_exc:
            await port.write(
                bot_id=bot_id,
                project_id=project_id,
                topic="user_prefs",
                content="Should never fall back to bot memory",
                scope="personal",
            )
        assert write_exc.value.code == DomainErrorCode.INVALID_REQUEST
        assert "personal" in write_exc.value.message

        with pytest.raises(InvalidRequestError):
            await port.search(bot_id=bot_id, project_id=project_id, query="", limit=10, scope="personal")

        with pytest.raises(InvalidRequestError):
            await port.read(bot_id=bot_id, project_id=project_id, topic="user_prefs", scope="personal")

        bot_listing = await coordinator.list_bot_memory(bot_id, limit=50)
        assert bot_listing.items == ()
    finally:
        await db.close()


@pytest.mark.parametrize("missing_project_id", [None, "", "   "])
async def test_memory_port_rejects_project_scope_without_project_id(
    tmp_path: Path,
    missing_project_id: str | None,
) -> None:
    db, coordinator, port, bot_id, _project_id = await _setup_memory_port(tmp_path)
    try:
        with pytest.raises(InvalidRequestError) as write_exc:
            await port.write(
                bot_id=bot_id,
                project_id=missing_project_id,
                topic="arch_notes",
                content="Must not leak into bot memory",
                scope="project",
            )
        assert write_exc.value.code == DomainErrorCode.INVALID_REQUEST
        assert "project_id" in write_exc.value.message

        with pytest.raises(InvalidRequestError):
            await port.search(bot_id=bot_id, project_id=missing_project_id, query="", limit=10, scope="project")

        with pytest.raises(InvalidRequestError):
            await port.read(bot_id=bot_id, project_id=missing_project_id, topic="arch_notes", scope="project")

        bot_listing = await coordinator.list_bot_memory(bot_id, limit=50)
        assert bot_listing.items == ()
    finally:
        await db.close()


async def test_memory_port_isolates_bot_and_project_scopes(tmp_path: Path) -> None:
    db, _coordinator, port, bot_id, project_id = await _setup_memory_port(tmp_path)
    try:
        proj_written = await port.write(
            bot_id=bot_id,
            project_id=project_id,
            topic="architecture",
            content="Project architecture notes",
            scope="project",
        )
        assert proj_written["scope"] == "project"
        assert f"projects/{project_id}/memory/" in str(proj_written["uri"])

        bot_written = await port.write(
            bot_id=bot_id,
            project_id=project_id,
            topic="preferences",
            content="Bot working preferences",
            scope="bot",
        )
        assert bot_written["scope"] == "bot"
        assert f"bots/{bot_id}/memory/" in str(bot_written["uri"])

        proj_items = await port.search(bot_id=bot_id, project_id=project_id, query="", limit=10, scope="project")
        assert [item["topic"] for item in proj_items] == ["architecture"]
        assert all(item["scope"] == "project" for item in proj_items)

        bot_items = await port.search(bot_id=bot_id, project_id=project_id, query="", limit=10, scope="bot")
        assert [item["topic"] for item in bot_items] == ["preferences"]
        assert all(item["scope"] == "bot" for item in bot_items)

        proj_detail = await port.read(bot_id=bot_id, project_id=project_id, topic="architecture", scope="project")
        assert proj_detail["scope"] == "project"
        assert proj_detail["body"] == "Project architecture notes"
    finally:
        await db.close()


async def test_internal_bridge_memory_routes_return_400_for_invalid_scope(tmp_path: Path) -> None:
    db, coordinator, port, bot_id, _project_id = await _setup_memory_port(tmp_path)
    tokens = RunTokenRegistry()
    issued = tokens.issue(run_id="run_mem_1", session_id="sess_mem_1", bot_id=bot_id, project_id=None)
    app = create_internal_bridge_app(InternalBridgeDependencies(token_registry=tokens, memory_port=port))
    headers = {"Authorization": f"Bearer {issued.token}"}
    try:
        async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://internal") as client:
            r_personal = await client.post(
                "/internal/v1/memory/write",
                json={"topic": "secret", "content": "personal note", "scope": "personal"},
                headers=headers,
            )
            assert r_personal.status_code == 400
            assert r_personal.json()["error_code"] == "INVALID_REQUEST"

            r_missing_proj = await client.post(
                "/internal/v1/memory/write",
                json={"topic": "arch", "content": "project note", "scope": "project"},
                headers=headers,
            )
            assert r_missing_proj.status_code == 400
            assert r_missing_proj.json()["error_code"] == "INVALID_REQUEST"

        assert (await coordinator.list_bot_memory(bot_id, limit=50)).items == ()
    finally:
        await db.close()
