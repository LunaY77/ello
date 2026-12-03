# pyright: strict
"""Workflows FastAPI 路由 ASGI 测试：CRUD、202 + Idempotency-Key、游标分页、事件触发、CLI 合规与 401/409/422/503。"""

from __future__ import annotations

import shlex
import sys
from datetime import UTC, datetime, timedelta
from pathlib import Path
from types import SimpleNamespace
from typing import Any

import httpx
from fastapi import APIRouter, FastAPI

from ello.api.deps import require_auth
from ello.api.errors import register_exception_handlers
from ello.api.v1.workflows import router as default_workflows_router
from ello.core.database import Database
from ello.core.lifespan import LifespanCoordinator
from ello.services.bots import BotRepository
from ello.services.realtime.hub import RealtimeHub, RealtimeHubConfig
from ello.services.workflows import (
    WorkflowEngine,
    WorkflowExecutionOutcome,
    WorkflowExecutionRequest,
)


def _py_cmd(code: str) -> str:
    return f"{shlex.quote(sys.executable)} -c {shlex.quote(code)}"


class _StepClock:
    def __init__(self) -> None:
        self._now = datetime(2026, 12, 1, 15, 0, 0, tzinfo=UTC)

    def __call__(self) -> datetime:
        self._now += timedelta(seconds=1)
        return self._now


class _StubExecutor:
    def __init__(self) -> None:
        self.calls: list[WorkflowExecutionRequest] = []

    async def execute(self, request: WorkflowExecutionRequest) -> WorkflowExecutionOutcome:
        self.calls.append(request)
        return WorkflowExecutionOutcome(
            status="completed",
            summary=f"Completed {request.workflow_run_id}",
            tokens_used=50,
        )


def _build_authenticated_app(
    engine: WorkflowEngine,
    *,
    lifespan: LifespanCoordinator | None = None,
    token: bytes = b"wf-secret-token",
) -> FastAPI:
    app = FastAPI()
    register_exception_handlers(app)
    v1 = APIRouter(prefix="/v1")
    v1.include_router(default_workflows_router)
    app.include_router(v1)
    app.state.workflow_engine = engine
    app.state.token = token
    app.state.shell = SimpleNamespace(worker=SimpleNamespace(stopping=False))
    if lifespan is not None:
        app.state.lifespan = lifespan
    return app


async def test_workflows_api_auth_401_draining_503_and_extra_forbid_422(tmp_path: Path) -> None:
    """默认 `router` 强制 Bearer 鉴权（401）、排水写拒绝（503）与 `extra='forbid'`/`jsonable_encoder`（422）。"""
    db = Database(tmp_path, clock=_StepClock())
    lifespan = LifespanCoordinator(shutdown_grace_sec=2.0)
    executor = _StubExecutor()
    try:
        await db.init()
        bot = await BotRepository(db).create(
            handle="api-native",
            display_name="API Native",
            default_harness_id="native",
        )
        engine = WorkflowEngine(db=db, executor=executor, lifespan=lifespan)
        app = _build_authenticated_app(engine, lifespan=lifespan)

        async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://test") as anon:
            assert (await anon.get("/v1/workflows")).status_code == 401
            assert (await anon.get("/v1/workflows", headers={"Authorization": "Bearer wrong"})).status_code == 401

        auth_headers = {"Authorization": "Bearer wf-secret-token"}
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=app),
            base_url="http://test",
            headers=auth_headers,
        ) as client:
            # extra="forbid" 拒绝未知字段并返回 422 JSON 错误信封
            bad_create = await client.post(
                "/v1/workflows",
                json={
                    "name": "Bad WF",
                    "bot_id": bot.id,
                    "trigger_kind": "manual",
                    "prompt": "hi",
                    "last_status": "completed",  # 只读禁止字段
                },
            )
            assert bad_create.status_code == 422
            body_422 = bad_create.json()
            assert body_422["error"]["code"] == "VALIDATION_ERROR"
            assert isinstance(body_422["error"]["details"]["errors"], list)

            # 正常创建
            created = await client.post(
                "/v1/workflows",
                json={
                    "name": "Healthy WF",
                    "bot_id": bot.id,
                    "trigger_kind": "manual",
                    "prompt": "Check status",
                },
            )
            assert created.status_code == 201
            wf = created.json()

            # 进入 LifespanCoordinator draining -> 写接口全部返回 503 SERVER_DRAINING，读接口仍可用
            await lifespan.shutdown()
            draining_post = await client.post(
                "/v1/workflows",
                json={
                    "name": "Blocked During Drain",
                    "bot_id": bot.id,
                    "trigger_kind": "manual",
                    "prompt": "hi",
                },
            )
            assert draining_post.status_code == 503
            assert draining_post.json()["error"]["code"] == "SERVER_DRAINING"

            draining_run = await client.post(f"/v1/workflows/{wf['id']}/run")
            assert draining_run.status_code == 503
            assert draining_run.json()["error"]["code"] == "SERVER_DRAINING"

            still_readable = await client.get(f"/v1/workflows/{wf['id']}")
            assert still_readable.status_code == 200
    finally:
        await db.close()


async def test_workflows_api_cli_compliance_rejects_sub_15m_and_parallel_but_allows_native(tmp_path: Path) -> None:
    """HTTP 接口硬拒绝 `agy`/`claude`/`codex` 的 `<15 min` cron/interval 与 `parallel`，同时放行 `native`。"""
    db = Database(tmp_path, clock=_StepClock())
    executor = _StubExecutor()
    try:
        await db.init()
        bot_repo = BotRepository(db)
        native_bot = await bot_repo.create(handle="native-ok", display_name="Native", default_harness_id="native")
        agy_bot = await bot_repo.create(handle="agy-cli", display_name="AGY", default_harness_id="agy")
        claude_bot = await bot_repo.create(handle="claude-cli", display_name="Claude", default_harness_id="claude")
        codex_bot = await bot_repo.create(handle="codex-cli", display_name="Codex", default_harness_id="codex")

        engine = WorkflowEngine(db=db, executor=executor)
        app = FastAPI()
        register_exception_handlers(app)
        app.dependency_overrides[require_auth] = lambda: None
        app.state.workflow_engine = engine
        app.include_router(default_workflows_router, prefix="/v1")

        async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://test") as client:
            # 1. native 允许 1 分钟 cron + parallel
            ok_native = await client.post(
                "/v1/workflows",
                json={
                    "name": "Native 1m Parallel",
                    "bot_id": native_bot.id,
                    "trigger_kind": "cron",
                    "schedule_expr": "* * * * *",
                    "timezone": "Asia/Shanghai",
                    "overlap_policy": "parallel",
                    "prompt": "Watch CI",
                },
            )
            assert ok_native.status_code == 201
            assert ok_native.json()["overlap_policy"] == "parallel"

            # 2. agy / claude / codex 全部硬拒绝 <15 min cron/interval 与 parallel
            for bot_id, payload in (
                (
                    agy_bot.id,
                    {"trigger_kind": "cron", "schedule_expr": "*/5 * * * *", "overlap_policy": "skip"},
                ),
                (
                    claude_bot.id,
                    {"trigger_kind": "interval", "schedule_expr": "300", "overlap_policy": "skip"},
                ),
                (
                    codex_bot.id,
                    {"trigger_kind": "cron", "schedule_expr": "*/10 * * * *", "overlap_policy": "skip"},
                ),
                (
                    agy_bot.id,
                    {"trigger_kind": "cron", "schedule_expr": "0 * * * *", "overlap_policy": "parallel"},
                ),
            ):
                rej = await client.post(
                    "/v1/workflows",
                    json={"name": "Blocked CLI", "bot_id": bot_id, "prompt": "check", **payload},
                )
                assert rej.status_code == 422
                err = rej.json()["error"]
                assert err["code"] == "WORKFLOW_CLI_COMPLIANCE_VIOLATION"
                assert err["details"]["recommended_harness"] == "native"

            # 3. agy 合规配置（*/15 + skip）允许创建，随后尝试 PATCH 改为 parallel 或 */5 均被 422 拒绝
            ok_agy = await client.post(
                "/v1/workflows",
                json={
                    "name": "Safe AGY Patrol",
                    "bot_id": agy_bot.id,
                    "trigger_kind": "cron",
                    "schedule_expr": "*/15 * * * *",
                    "overlap_policy": "skip",
                    "prompt": "Safe check",
                },
            )
            assert ok_agy.status_code == 201
            agy_wf = ok_agy.json()

            patch_parallel = await client.patch(
                f"/v1/workflows/{agy_wf['id']}",
                json={"expected_revision": agy_wf["revision"], "overlap_policy": "parallel"},
            )
            assert patch_parallel.status_code == 422
            assert patch_parallel.json()["error"]["code"] == "WORKFLOW_CLI_COMPLIANCE_VIOLATION"

            patch_fast = await client.patch(
                f"/v1/workflows/{agy_wf['id']}",
                json={"expected_revision": agy_wf["revision"], "schedule_expr": "*/5 * * * *"},
            )
            assert patch_fast.status_code == 422
            assert patch_fast.json()["error"]["code"] == "WORKFLOW_CLI_COMPLIANCE_VIOLATION"
    finally:
        await db.close()


async def test_workflows_api_crud_optimistic_lock_202_idempotency_runs_pagination_and_events(
    tmp_path: Path,
) -> None:
    """端到端覆盖 CRUD、409 乐观锁、202 + Idempotency-Key、运行历史游标分页、precheck 短路与事件触发。"""
    db = Database(tmp_path, clock=_StepClock())
    hub = RealtimeHub(config=RealtimeHubConfig(sse_heartbeat_interval=None))
    executor = _StubExecutor()
    try:
        await db.init()
        bot = await BotRepository(db).create(handle="e2e-bot", display_name="E2E", default_harness_id="native")
        engine = WorkflowEngine(db=db, executor=executor, realtime=hub)
        app = FastAPI()
        register_exception_handlers(app)
        app.dependency_overrides[require_auth] = lambda: None
        app.state.workflow_engine = engine
        app.include_router(default_workflows_router, prefix="/v1")

        async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://test") as client:
            # 1) 创建 3 个工作流（manual / event / precheck-skip）并验证游标分页
            wf_manual = (
                await client.post(
                    "/v1/workflows",
                    json={
                        "name": "Manual Runner",
                        "bot_id": bot.id,
                        "trigger_kind": "manual",
                        "overlap_policy": "queue",
                        "prompt": "Run checks",
                    },
                )
            ).json()
            wf_event = (
                await client.post(
                    "/v1/workflows",
                    json={
                        "name": "Git Push Hook",
                        "bot_id": bot.id,
                        "trigger_kind": "event",
                        "schedule_expr": "git.push",
                        "prompt": "Inspect push",
                    },
                )
            ).json()
            wf_skip = (
                await client.post(
                    "/v1/workflows",
                    json={
                        "name": "Zero Token Precheck",
                        "bot_id": bot.id,
                        "trigger_kind": "manual",
                        "precheck_cmd": _py_cmd("import sys; sys.exit(1)"),
                        "prompt": "Should not run",
                    },
                )
            ).json()

            # 游标遍历全部 3 个工作流（每页 2 条）
            collected_wfs: list[str] = []
            cursor: str | None = None
            while True:
                params: dict[str, Any] = {"limit": 2, "bot_id": bot.id}
                if cursor is not None:
                    params["cursor"] = cursor
                page = (await client.get("/v1/workflows", params=params)).json()
                collected_wfs.extend(it["id"] for it in page["items"])
                if not page["has_more"]:
                    assert page["next_cursor"] is None
                    break
                cursor = page["next_cursor"]
            assert len(collected_wfs) == 3 and set(collected_wfs) == {
                wf_manual["id"],
                wf_event["id"],
                wf_skip["id"],
            }

            # 2) PATCH 乐观锁 + 409 REVISION_CONFLICT
            patched = await client.patch(
                f"/v1/workflows/{wf_manual['id']}",
                json={"expected_revision": 1, "name": "Manual Runner Updated"},
            )
            assert patched.status_code == 200
            assert patched.json()["revision"] == 2
            assert patched.json()["name"] == "Manual Runner Updated"

            stale = await client.patch(
                f"/v1/workflows/{wf_manual['id']}",
                json={"expected_revision": 1, "name": "Stale Update"},
            )
            assert stale.status_code == 409
            assert stale.json()["error"]["code"] == "REVISION_CONFLICT"
            assert stale.json()["error"]["details"]["current_revision"] == 2

            # 3) POST /run -> 202 Accepted + Idempotency-Key 重放与冲突 409
            run1 = await client.post(
                f"/v1/workflows/{wf_manual['id']}/run",
                headers={"Idempotency-Key": "idem-run-001"},
                json={"override_prompt": "Run #1"},
            )
            assert run1.status_code == 202
            run1_body = run1.json()
            assert run1_body["workflow_run_id"].startswith("wfr_")
            assert run1_body["status"] == "queued"

            replay = await client.post(
                f"/v1/workflows/{wf_manual['id']}/run",
                headers={"Idempotency-Key": "idem-run-001"},
                json={"override_prompt": "Run #1"},
            )
            assert replay.status_code == 202
            assert replay.json() == run1_body

            conflict = await client.post(
                f"/v1/workflows/{wf_manual['id']}/run",
                headers={"Idempotency-Key": "idem-run-001"},
                json={"override_prompt": "Different Prompt"},
            )
            assert conflict.status_code == 409
            assert conflict.json()["error"]["code"] == "IDEMPOTENCY_CONFLICT"

            # 再触发 2 次以测试 /runs 游标分页（共 3 条执行记录）
            run2 = await client.post(f"/v1/workflows/{wf_manual['id']}/run", json={"override_prompt": "Run #2"})
            run3 = await client.post(f"/v1/workflows/{wf_manual['id']}/run", json={"override_prompt": "Run #3"})
            assert run2.status_code == 202 and run3.status_code == 202
            await engine.wait_idle()
            assert len(executor.calls) == 3

            # 确认后台状态更新不会误递增用户配置的 revision
            after_runs_wf = (await client.get(f"/v1/workflows/{wf_manual['id']}")).json()
            assert after_runs_wf["revision"] == 2
            assert after_runs_wf["last_status"] == "completed"

            # 游标遍历 GET /v1/workflows/{id}/runs（每页 2 条）
            seen_runs: list[str] = []
            run_cursor: str | None = None
            while True:
                rparams: dict[str, Any] = {"limit": 2}
                if run_cursor is not None:
                    rparams["cursor"] = run_cursor
                rpage = (await client.get(f"/v1/workflows/{wf_manual['id']}/runs", params=rparams)).json()
                seen_runs.extend(item["id"] for item in rpage["items"])
                if not rpage["has_more"]:
                    assert rpage["next_cursor"] is None
                    break
                run_cursor = rpage["next_cursor"]
            assert seen_runs == [
                run3.json()["workflow_run_id"],
                run2.json()["workflow_run_id"],
                run1_body["workflow_run_id"],
            ]

            # 4) precheck 非 0 通过 HTTP 触发 -> 202 后落盘 skipped_precheck，executor 调用数仍为 3
            skip_resp = await client.post(f"/v1/workflows/{wf_skip['id']}/run")
            assert skip_resp.status_code == 202
            await engine.wait_idle()
            assert len(executor.calls) == 3
            skip_runs = (await client.get(f"/v1/workflows/{wf_skip['id']}/runs")).json()["items"]
            assert skip_runs[0]["status"] == "skipped_precheck"
            assert skip_runs[0]["precheck_exit"] == 1

            # 5) POST /v1/workflows/events/git.push -> 202 触发事件工作流
            ev_resp = await client.post(
                "/v1/workflows/events/git.push",
                json={"payload": {"ref": "refs/heads/dev"}},
            )
            assert ev_resp.status_code == 202
            assert ev_resp.json()["matched_count"] == 1
            await engine.wait_idle()
            assert len(executor.calls) == 4
            assert '"ref": "refs/heads/dev"' in executor.calls[3].prompt

            # 6) DELETE -> 204，随后 GET 返回 404
            deleted = await client.delete(f"/v1/workflows/{wf_skip['id']}")
            assert deleted.status_code == 204
            missing = await client.get(f"/v1/workflows/{wf_skip['id']}")
            assert missing.status_code == 404
            assert missing.json()["error"]["code"] == "RESOURCE_NOT_FOUND"
    finally:
        await hub.close()
        await db.close()
