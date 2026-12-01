"""M3 FastAPI 路由、中间件、SSE、OpenAPI 与 FE-020 聚合契约回归测试。"""

import asyncio
import json
from datetime import UTC, datetime
from pathlib import Path
from uuid import uuid4

import httpx
import pytest
from loguru import logger
from starlette.routing import Route

from ello.api import create_app, create_openapi_app
from ello.db import Approval, Run, Session
from ello.harness import ModelEvent
from ello.repositories import RunRepository
from ello_agent.memory import MemoryType
from ello_agent.session import (
    HeaderRecord,
    MessageRecord,
    RunEndedData,
    RunEndedRecord,
    RunStartedData,
    RunStartedRecord,
    SessionHeader,
)
from tests.test_shell import client_for, setup


async def test_request_id_and_body_limit_middleware(tmp_path):
    shell = setup(tmp_path)
    shell.refresh_models(notify=False)
    async with client_for(shell) as c:
        res = await c.get("health")
        assert res.status_code == 200
        assert res.headers.get("x-request-id")
        health_body = res.json()
        assert "connectors" in health_body
        assert "feishu" in health_body["connectors"] and "qq" in health_body["connectors"]
        assert "channels" not in health_body

        echoed = await c.get("health", headers={"X-Request-ID": "req-abc-123"})
        assert echoed.headers.get("x-request-id") == "req-abc-123"

        too_large = await c.post("sessions", headers={"Content-Length": str(30 * 1024 * 1024)}, content=b"{}")
        assert too_large.status_code == 413
        assert too_large.json()["error"]["code"] == "A0004"

        bad_len = await c.post("sessions", headers={"Content-Length": "not-an-int"}, content=b"{}")
        assert bad_len.status_code == 400
        assert bad_len.json()["error"]["code"] == "A0004"
    await shell.db.close()


async def test_unhandled_500_logs_exception_and_returns_safe_payload(tmp_path):
    shell = setup(tmp_path)

    async def boom(_request):
        raise RuntimeError("secret-db-password")

    app = create_app(shell, "test", extra_routes=(Route("/v1/_boom", boom),))
    logged: list[str] = []
    sink_id = logger.add(lambda msg: logged.append(str(msg)), level="ERROR")
    try:
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=app, raise_app_exceptions=False),
            base_url="http://shell/v1/",
            headers={"Authorization": "Bearer test"},
        ) as c:
            res = await c.get("_boom")
            assert res.status_code == 500
            assert res.json() == {"error": {"code": "A0001", "message": "Internal error", "details": {}}}
            assert "secret-db-password" not in res.text
            assert any("Unhandled HTTP error on GET /v1/_boom" in entry for entry in logged)
    finally:
        logger.remove(sink_id)
    await shell.db.close()


@pytest.mark.parametrize("bad_cursor", ["not-base64!", "YWJj", "aW52YWxpZA=="])
async def test_strict_cursor_validation(tmp_path, bad_cursor):
    shell = setup(tmp_path)
    async with client_for(shell) as c:
        for endpoint in ("sessions", "runs", "timers", "outbox", "approvals", "dream/runs"):
            res = await c.get(f"{endpoint}?cursor={bad_cursor}")
            assert res.status_code == 400
            assert res.json()["error"]["code"] == "A0004"
    await shell.db.close()


async def test_agents_reuses_resolver_once(tmp_path, monkeypatch):
    shell = setup(tmp_path)
    calls = 0
    original = type(shell.config.models).resolver

    def counting_resolver(self_model_source, home):
        nonlocal calls
        calls += 1
        return original(self_model_source, home)

    monkeypatch.setattr(type(shell.config.models), "resolver", counting_resolver)
    async with client_for(shell) as c:
        res = await c.get("agents")
        assert res.status_code == 200
        assert len(res.json()["items"]) >= 1
        assert calls == 1
    await shell.db.close()


async def test_fe020_session_running_child_count_and_is_system_timer(tmp_path):
    shell = setup(tmp_path)
    sys_timer = await shell.timers.schedule(None, "dream", "整理", "0 3 * * *", "Asia/Shanghai", created_by="system")
    agent_timer = await shell.timers.schedule(None, "custom", "提醒", "0 4 * * *", "Asia/Shanghai", created_by="agent")
    parent_sid = await shell.inbox.create_session("父会话")
    child_sid = uuid4().hex
    sys_sid = uuid4().hex
    agent_sid = uuid4().hex
    now = shell.db.now()

    async with shell.db.uow() as uow:
        uow.session.add_all(
            [
                Session(
                    id=child_sid,
                    agent="explorer",
                    harness="native",
                    parent_id=parent_sid,
                    parent_call_id="call-1",
                    cwd=str(tmp_path),
                    created_at=now,
                    updated_at=now,
                ),
                Session(
                    id=sys_sid,
                    agent="ello",
                    harness="native",
                    timer_id=sys_timer["timer_id"],
                    cwd=str(tmp_path),
                    created_at=now,
                    updated_at=now,
                ),
                Session(
                    id=agent_sid,
                    agent="ello",
                    harness="native",
                    timer_id=agent_timer["timer_id"],
                    cwd=str(tmp_path),
                    created_at=now,
                    updated_at=now,
                ),
            ]
        )
        await uow.session.flush()
        uow.session.add(
            Run(
                id="run-child-1",
                session_id=child_sid,
                agent="explorer",
                harness="native",
                status="running",
                started_at=now,
            )
        )

    async with client_for(shell) as c:
        parent_dto = (await c.get(f"sessions/{parent_sid}")).json()
        assert parent_dto["child_count"] == 1
        assert parent_dto["running_child_count"] == 1
        assert parent_dto["is_system_timer"] is False

        sys_dto = (await c.get(f"sessions/{sys_sid}")).json()
        assert sys_dto["is_system_timer"] is True

        agent_dto = (await c.get(f"sessions/{agent_sid}")).json()
        assert agent_dto["is_system_timer"] is False

        await RunRepository(shell.db).mark_ended(
            "run-child-1", status="completed", error_code=None, error_message=None, usage="{}"
        )
        parent_after = (await c.get(f"sessions/{parent_sid}")).json()
        assert parent_after["running_child_count"] == 0
    await shell.db.close()


async def test_fe020_timers_multi_status_and_approvals_exclude_status(tmp_path):
    shell = setup(tmp_path)
    t1 = await shell.timers.schedule(None, "t1", "p1", "0 1 * * *", "Asia/Shanghai", created_by="agent")
    t2 = await shell.timers.schedule(None, "t2", "p2", "0 2 * * *", "Asia/Shanghai", created_by="agent")
    t3 = await shell.timers.schedule(None, "t3", "p3", "0 3 * * *", "Asia/Shanghai", created_by="agent")
    await shell.timers.change(t1["timer_id"], "paused")
    await shell.timers.change(t2["timer_id"], "cancelled")

    sid = await shell.inbox.create_session("审批测试")
    now = shell.db.now()
    async with shell.db.uow() as uow:
        uow.session.add(
            Run(
                id="r1",
                session_id=sid,
                agent="ello",
                harness="native",
                status="completed",
                started_at=now,
                ended_at=now,
            )
        )
        await uow.session.flush()
        uow.session.add_all(
            [
                Approval(
                    session_id=sid,
                    run_id="r1",
                    call_id="c1",
                    tool="bash",
                    arguments="{}",
                    args_hash="h1",
                    summary="pending item",
                    status="pending",
                    created_at=now,
                    updated_at=now,
                ),
                Approval(
                    session_id=sid,
                    run_id="r1",
                    call_id="c2",
                    tool="bash",
                    arguments="{}",
                    args_hash="h2",
                    summary="executed item",
                    status="executed",
                    created_at=now,
                    updated_at=now,
                ),
            ]
        )

    async with client_for(shell) as c:
        comma = (await c.get("timers?status=paused,cancelled")).json()["items"]
        assert {item["id"] for item in comma} == {t1["timer_id"], t2["timer_id"]}

        repeated = (await c.get("timers?status=active&status=cancelled")).json()["items"]
        assert {item["id"] for item in repeated} == {t2["timer_id"], t3["timer_id"]}

        assert (await c.get("timers?status=active,bogus")).status_code == 400

        non_pending = (await c.get("approvals?exclude_status=pending")).json()["items"]
        assert [item["call_id"] for item in non_pending] == ["c2"]

        assert (await c.get("approvals?exclude_status=bogus")).status_code == 400
    await shell.db.close()


async def test_fe020_dream_runs_aggregation(tmp_path):
    shell = setup(tmp_path)
    async with client_for(shell) as c:
        assert (await c.get("dream/runs")).json() == {"items": [], "next_cursor": None}

    dream_timer = await shell.timers.schedule(
        None, "dream", "整理记忆", "0 3 * * *", "Asia/Shanghai", created_by="system"
    )
    dream_sid = uuid4().hex
    now = shell.db.now()
    async with shell.db.uow() as uow:
        uow.session.add(
            Session(
                id=dream_sid,
                agent="ello",
                harness="native",
                timer_id=dream_timer["timer_id"],
                title="整理记忆 · 2026-11-26",
                cwd=str(tmp_path),
                created_at=now,
                updated_at=now,
            )
        )
        await uow.session.flush()
        uow.session.add(
            Run(
                id="dream-run-1",
                session_id=dream_sid,
                agent="ello",
                harness="native",
                status="completed",
                started_at=now,
                ended_at=now,
            )
        )

    store = shell.assembly.sessions
    created_at = datetime(2026, 11, 26, tzinfo=UTC)
    header = HeaderRecord(
        seq=0,
        data=SessionHeader(id=dream_sid, created_at=created_at, agent="ello", cwd=str(tmp_path), model="auxiliary"),
    )
    records = [
        RunStartedRecord(seq=1, data=RunStartedData(run_id="dream-run-1", at=created_at)),
        MessageRecord.model_validate(
            {
                "seq": 2,
                "data": {
                    "item": {
                        "type": "function_call",
                        "name": "memory_write",
                        "call_id": "call_1",
                        "arguments": json.dumps({"name": "alpha", "type": MemoryType.PROJECT.value}),
                    },
                    "meta": {"run_id": "dream-run-1"},
                },
            }
        ),
        MessageRecord.model_validate(
            {
                "seq": 3,
                "data": {
                    "item": {"type": "function_call_output", "call_id": "call_1", "output": "Created memory alpha."},
                    "meta": {"run_id": "dream-run-1", "outcome": "success", "metadata": {"operation": "created"}},
                },
            }
        ),
        MessageRecord.model_validate(
            {
                "seq": 4,
                "data": {
                    "item": {
                        "type": "function_call",
                        "name": "memory_delete",
                        "call_id": "call_2",
                        "arguments": json.dumps({"name": "obsolete"}),
                    },
                    "meta": {"run_id": "dream-run-1"},
                },
            }
        ),
        MessageRecord.model_validate(
            {
                "seq": 5,
                "data": {
                    "item": {"type": "function_call_output", "call_id": "call_2", "output": "Deleted"},
                    "meta": {"run_id": "dream-run-1", "outcome": "success"},
                },
            }
        ),
        RunEndedRecord(seq=6, data=RunEndedData(run_id="dream-run-1", status="completed", at=created_at)),
    ]
    jsonl_path = store.path(dream_sid)
    jsonl_path.parent.mkdir(parents=True, exist_ok=True)
    jsonl_path.write_text(
        "\n".join([header.model_dump_json(), *(rec.model_dump_json() for rec in records)]) + "\n",
        encoding="utf-8",
    )

    async with client_for(shell) as c:
        res = await c.get("dream/runs")
        assert res.status_code == 200
        data = res.json()
        assert data["next_cursor"] is None
        [item] = data["items"]
        assert item["session_id"] == dream_sid
        assert item["running"] is False
        assert item["last_run_status"] == "completed"
        assert item["writes"] == [{"name": "alpha", "operation": "created"}]
        assert item["deletes"] == ["obsolete"]
    await shell.db.close()


async def test_sse_stream_endpoint(tmp_path):
    shell = setup(tmp_path)
    sid = await shell.inbox.create_session("流式测试")

    async def publish_soon():
        await asyncio.sleep(0.05)
        shell.drafts.publish(sid, "run-1", ModelEvent(kind="text", item_index=0, text="你好"))
        await asyncio.sleep(0.05)
        shell.drafts.publish(sid, "run-1", ModelEvent(kind="end", item_index=0, text=""))
        shell.worker.stopping = True

    task = asyncio.create_task(publish_soon())
    try:
        async with client_for(shell) as c, c.stream("GET", f"sessions/{sid}/stream") as response:
            assert response.status_code == 200
            assert response.headers["content-type"].startswith("text/event-stream")
            assert response.headers["x-accel-buffering"] == "no"
            lines = [line async for line in response.aiter_lines() if line]
            assert any("event: delta" in line for line in lines)
            assert any("你好" in line for line in lines)
    finally:
        await task
        await shell.db.close()


def test_openapi_schema_matches_committed_artifact():
    schema = create_openapi_app().openapi()
    assert schema["openapi"].startswith("3.1.")
    assert "/v1/dream/runs" in schema["paths"]
    session_props = schema["components"]["schemas"]["SessionItem"]["properties"]
    assert "running_child_count" in session_props
    assert "is_system_timer" in session_props
    assert "ConnectorsHealth" in schema["components"]["schemas"]
    assert "ChannelsHealth" not in schema["components"]["schemas"]
    health_props = schema["components"]["schemas"]["HealthResponse"]["properties"]
    assert "connectors" in health_props and "channels" not in health_props

    repo_root = Path(__file__).resolve().parents[2]
    committed = json.loads((repo_root / "docs" / "openapi.json").read_text(encoding="utf-8"))
    assert committed == schema
