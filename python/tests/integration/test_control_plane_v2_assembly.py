# pyright: strict
"""W1-5 后端总装配端到端集成测试：ControlPlaneV2、Usage FinOps、Bootstrap/Settings/Events/Compact 与全仓静态红线。"""

from __future__ import annotations

import ast
import asyncio
import json
from collections.abc import MutableMapping
from datetime import UTC, datetime, timedelta
from pathlib import Path
from typing import Any

import httpx
import pytest
from fastapi import FastAPI

from ello.api import create_app, create_openapi_app
from ello.assembly import ControlPlaneV2, Paths, build_control_plane
from ello.assembly.bridges import _InboxApprovalBridge  # pyright: ignore[reportPrivateUsage]
from ello.core.lifespan import ShutdownPhase
from ello.core.settings import ElloConfig, LangfuseExporter, TracingConfig
from ello.db.uow import utc
from ello.db.v2_models import RunRow
from ello.harness.v2 import ApprovalRequest
from ello.realtime import RealtimeHubConfig, SessionEventType
from ello.realtime.session_bus import HarnessId
from ello.repositories.v2 import ChangeEventRepository
from ello.services.bots import CreateBotInput
from ello.services.permissions_v2 import PermissionPolicy
from ello.services.sessions import SessionCreateRequest
from ello_agent.messages import Message
from ello_agent.models import ResolvedModel, StaticResolver

_REPO_ROOT = Path(__file__).resolve().parents[3]
_ELLO_SRC = _REPO_ROOT / "python" / "packages" / "ello" / "src" / "ello"
_OPENAPI_PATH = _REPO_ROOT / "docs" / "openapi.json"
_TEST_TOKEN = "ello-v2-integration-secret-token"  # noqa: S105


def _dummy_resolver() -> StaticResolver:
    async def _empty_completion(**_kwargs: Any):
        if False:
            yield {}

    return StaticResolver(
        ResolvedModel(
            params={"model": "test-model", "base_url": "https://example.invalid/v1"},
            context_window=200_000,
            completion=_empty_completion,
        )
    )


def _auth_headers() -> dict[str, str]:
    return {"Authorization": f"Bearer {_TEST_TOKEN}"}


async def _capture_sse_lines(
    app: FastAPI,
    *,
    path: str,
    query_string: bytes = b"",
    headers: list[tuple[bytes, bytes]],
    min_data_frames: int = 1,
    timeout: float = 3.0,
) -> tuple[int, list[str]]:
    """通过原生 ASGI receive/send 采集流式 SSE 帧，避免 httpx ASGITransport 对无限流全量缓冲。"""
    status_code = 0
    chunks: list[bytes] = []
    data_count = 0
    done = asyncio.Event()

    async def _receive() -> MutableMapping[str, Any]:
        await done.wait()
        return {"type": "http.disconnect"}

    async def _send(message: MutableMapping[str, Any]) -> None:
        nonlocal status_code, data_count
        msg_type = message.get("type")
        if msg_type == "http.response.start":
            raw_status = message.get("status", 0)
            status_code = int(raw_status) if isinstance(raw_status, int) else 0
            if status_code >= 400:
                done.set()
        elif msg_type == "http.response.body":
            body = message.get("body", b"")
            if isinstance(body, bytes) and body:
                chunks.append(body)
                data_count += body.count(b"data:")
                if data_count >= min_data_frames:
                    done.set()

    scope: MutableMapping[str, Any] = {
        "type": "http",
        "asgi": {"version": "3.0"},
        "http_version": "1.1",
        "method": "GET",
        "scheme": "http",
        "path": path,
        "raw_path": path.encode("utf-8"),
        "query_string": query_string,
        "headers": headers,
        "client": ("127.0.0.1", 12345),
        "server": ("testserver", 80),
    }
    await asyncio.wait_for(app(scope, _receive, _send), timeout=timeout)
    decoded = b"".join(chunks).decode("utf-8")
    return status_code, [line for line in decoded.splitlines() if line]


async def _make_control_plane(
    tmp_path: Path,
    *,
    tracing: TracingConfig | None = None,
    start_internal_bridge: bool = True,
) -> tuple[ControlPlaneV2, httpx.AsyncClient, FastAPI]:
    config = ElloConfig(tracing=tracing or TracingConfig())
    cp = build_control_plane(
        Paths(tmp_path),
        config=config,
        resolver=_dummy_resolver(),
        api_token=_TEST_TOKEN,
        realtime_config=RealtimeHubConfig(sse_heartbeat_interval=0.2),
        shutdown_grace_sec=5.0,
        allowed_browse_roots=(tmp_path,),
        configure_logs=False,
        environ={"LANGFUSE_SECRET_KEY": "sk-lf-super-secret-value"},
    )
    await cp.start(
        start_internal_bridge=start_internal_bridge,
        start_workflows=False,
        start_connectors=False,
    )
    app = create_app(cp, _TEST_TOKEN)
    transport = httpx.ASGITransport(app=app)
    client = httpx.AsyncClient(transport=transport, base_url="http://testserver", headers=_auth_headers())
    return cp, client, app


async def test_control_plane_v2_full_lifecycle_recovery_and_five_step_shutdown(tmp_path: Path) -> None:
    """验证完整装配启动、`recover_on_startup()` 恢复、Internal Bridge、Trace 回传与 5 步 0 游离停机。"""
    cp1, client1, _ = await _make_control_plane(tmp_path, start_internal_bridge=True)
    try:
        assert cp1.internal_bridge_url is not None
        assert cp1.internal_bridge_url.startswith("http://127.0.0.1:")

        # 验证健康检查与 TraceContextMiddleware 回传 x-trace-id
        health = await client1.get("/v1/health")
        assert health.status_code == 200
        assert health.headers.get("x-trace-id")
        body = health.json()
        assert body["api_schema_version"] == 2
        assert body["status"] == "ok"
        assert body["db_ok"] is True

        # 造一个 Bot + Session + 未终态 queued Run，模拟重启崩溃恢复
        bot = await cp1.bot_registry.create(CreateBotInput(handle="alpha", display_name="Alpha"))
        sess = await cp1.session_manager.create_session(SessionCreateRequest(bot_id=bot.id, title="Crash test"))
        await cp1.run_repo.create(
            session_id=sess.id,
            bot_id=bot.id,
            harness_id="native",
            trigger_kind="user",
            status="queued",
        )
    finally:
        await client1.aclose()
        report1 = await cp1.close()

    assert report1.phases_executed == (
        ShutdownPhase.DRAINING,
        ShutdownPhase.CANCELLING_RUNS,
        ShutdownPhase.FLUSHING_PERSISTENCE,
        ShutdownPhase.CLOSING_SUBSYSTEMS,
        ShutdownPhase.CLOSING_DATABASE,
        ShutdownPhase.STOPPED,
    )
    assert report1.db_closed is True
    assert report1.remaining_tasks == 0
    assert report1.errors == ()

    # 二次启动：验证 recover_on_startup 自动纳管遗留 queued Run
    cp2, client2, _ = await _make_control_plane(tmp_path, start_internal_bridge=False)
    try:
        assert cp2.recovery_report is not None
        assert len(cp2.recovery_report.interrupted_run_ids) == 1
    finally:
        await client2.aclose()
        report2 = await cp2.close()
        assert report2.remaining_tasks == 0
        assert report2.db_closed is True


async def test_bootstrap_is_lightweight_and_includes_sanitized_observability(tmp_path: Path) -> None:
    """验证 `GET /v1/bootstrap` 仅含轻量摘要与脱敏 Observability，绝不夹带源码/Diff/PR/全量消息。"""
    tracing_cfg = TracingConfig(
        exporter="langfuse",
        content="metadata",
        langfuse=LangfuseExporter(
            base_url="http://user:topsecret@127.0.0.1:3000/sub?token=abc",  # type: ignore[arg-type]
            public_key="pk-lf-sensitive",
        ),
    )
    cp, client, _ = await _make_control_plane(tmp_path, tracing=tracing_cfg, start_internal_bridge=False)
    try:
        bot = await cp.bot_registry.create(CreateBotInput(handle="dev-lead", display_name="Dev Lead"))
        repo_dir = tmp_path / "sample-repo"
        repo_dir.mkdir()
        await cp.git_service.register_project(root_path=str(repo_dir), name="sample-repo", default_bot_id=bot.id)

        resp = await client.get("/v1/bootstrap")
        assert resp.status_code == 200
        data = resp.json()
        assert data["api_schema_version"] == 2
        assert len(data["bots"]) == 1
        assert data["bots"][0]["handle"] == "dev-lead"
        assert len(data["projects"]) == 1
        assert data["projects"][0]["name"] == "sample-repo"
        assert len(data["projects"][0]["worktrees"]) == 1
        assert data["inbox_pending_count"] == 0
        assert "settings" in data
        assert [h["harness_id"] for h in data["harnesses"]] == ["native", "claude", "codex", "agy"]

        # 严格校验绝不夹带源码/Diff/PR/全量消息
        for forbidden_key in ("files", "tree", "diffs", "prs", "messages", "records"):
            assert forbidden_key not in data

        # 校验 Observability 摘要脱敏（不含密码/query/密钥）
        obs = data["observability"]
        assert obs["enabled"] is True
        assert obs["exporter"] == "langfuse"
        assert obs["langfuse_configured"] is True
        assert obs["langfuse_base_url"] == "http://127.0.0.1:3000/sub"
        assert obs["trace_url_template"] == "http://127.0.0.1:3000/sub/trace/{trace_id}"
        raw_text = json.dumps(data)
        assert "topsecret" not in raw_text
        assert "sk-lf-super-secret-value" not in raw_text
        assert "pk-lf-sensitive" not in raw_text
    finally:
        await client.aclose()
        await cp.close()


async def test_usage_finops_aggregation_filters_tokens_savings_daily_and_heatmap(tmp_path: Path) -> None:
    """验证 `GET /v1/usage` 的窗口/Bot/Harness 过滤、4 类精确整型 Token、缓存节省 USD、日趋势与 44 周热力图。"""
    cp, client, _ = await _make_control_plane(tmp_path, start_internal_bridge=False)
    try:
        bot_a = await cp.bot_registry.create(CreateBotInput(handle="bot-a", display_name="Bot A"))
        bot_b = await cp.bot_registry.create(CreateBotInput(handle="bot-b", display_name="Bot B"))
        sess_a = await cp.session_manager.create_session(SessionCreateRequest(bot_id=bot_a.id, title="S-A"))
        sess_b = await cp.session_manager.create_session(SessionCreateRequest(bot_id=bot_b.id, title="S-B"))

        now = datetime.now(UTC)
        old_40d = now - timedelta(days=40)
        recent_2h = now - timedelta(hours=2)
        recent_3d = now - timedelta(days=3)

        async with cp.db.uow() as uow:
            uow.session.add_all(
                [
                    RunRow(
                        id="run_u1",
                        session_id=sess_a.id,
                        bot_id=bot_a.id,
                        harness_id="claude",
                        status="completed",
                        trigger_kind="user",
                        priority=100,
                        usage_json=json.dumps(
                            {
                                "prompt_tokens": 1000,
                                "completion_tokens": 400,
                                "cache_read_tokens": 2000,
                                "cache_write_tokens": 300,
                            }
                        ),
                        cost_usd_est=0.12,
                        cache_savings_usd_est=0.05,
                        created_at=utc(recent_2h),
                    ),
                    RunRow(
                        id="run_u2",
                        session_id=sess_b.id,
                        bot_id=bot_b.id,
                        harness_id="codex",
                        status="completed",
                        trigger_kind="user",
                        priority=100,
                        usage_json=json.dumps(
                            {
                                "input_tokens": 500,
                                "output_tokens": 250,
                                "cache_read_tokens": 100,
                                "cache_write_tokens": 50,
                            }
                        ),
                        cost_usd_est=0.04,
                        cache_savings_usd_est=0.01,
                        created_at=utc(recent_3d),
                    ),
                    RunRow(
                        id="run_u3_old",
                        session_id=sess_a.id,
                        bot_id=bot_a.id,
                        harness_id="native",
                        status="completed",
                        trigger_kind="user",
                        priority=100,
                        usage_json=json.dumps(
                            {
                                "prompt_tokens": 9000,
                                "completion_tokens": 1000,
                                "cache_read_tokens": 0,
                                "cache_write_tokens": 0,
                            }
                        ),
                        cost_usd_est=0.50,
                        cache_savings_usd_est=0.0,
                        created_at=utc(old_40d),
                    ),
                ]
            )
            await uow.session.flush()

        # 30d 窗口应包含 run_u1 + run_u2，不包含 40 天前的 run_u3_old；但 heatmap_days(308天) 应全部包含
        resp_30d = await client.get("/v1/usage", params={"window": "30d"})
        assert resp_30d.status_code == 200
        u30 = resp_30d.json()
        assert u30["run_count"] == 2
        assert u30["session_count"] == 2
        assert u30["input_tokens"] == 1500
        assert u30["output_tokens"] == 650
        assert u30["cache_read_tokens"] == 2100
        assert u30["cache_write_tokens"] == 350
        assert u30["total_tokens"] == 4600
        token_fields = ("input_tokens", "output_tokens", "cache_read_tokens", "cache_write_tokens")
        assert all(isinstance(u30[k], int) for k in token_fields)
        assert u30["cost_usd_est"] == pytest.approx(0.16)
        assert u30["cache_savings_usd_est"] == pytest.approx(0.06)
        assert len(u30["by_bot"]) == 2
        assert len(u30["by_harness"]) == 2
        assert len(u30["daily_series"]) == 30
        assert len(u30["heatmap_days"]) == 44 * 7
        assert u30["active_days"] >= 2
        assert len(u30["limits"]) == 5  # global + 4 harnesses

        # 24h 窗口仅含 run_u1
        resp_24h = await client.get("/v1/usage", params={"window": "24h"})
        assert resp_24h.status_code == 200
        assert resp_24h.json()["run_count"] == 1

        # 90d 窗口包含全部 3 条 Run
        resp_90d = await client.get("/v1/usage", params={"window": "90d"})
        assert resp_90d.status_code == 200
        assert resp_90d.json()["run_count"] == 3

        # bot_id + harness 联合过滤
        resp_filtered = await client.get("/v1/usage", params={"window": "90d", "bot_id": bot_b.id, "harness": "codex"})
        assert resp_filtered.status_code == 200
        uf = resp_filtered.json()
        assert uf["run_count"] == 1
        assert uf["input_tokens"] == 500
        assert uf["by_harness"][0]["harness"] == "codex"
    finally:
        await client.aclose()
        await cp.close()


async def test_settings_optimistic_locking_strict_patch_and_scheduler_sync(tmp_path: Path) -> None:
    """验证 `GET/PATCH /v1/settings` 的严格 `extra='forbid'`、409 乐观锁冲突及同步至 `app_settings`。"""
    cp, client, _ = await _make_control_plane(tmp_path, start_internal_bridge=False)
    try:
        r0 = await client.get("/v1/settings")
        assert r0.status_code == 200
        s0 = r0.json()
        assert s0["revision"] == 1
        assert s0["continue_threads_after_restart"] is False
        assert s0["strip_agent_coauthors"] is True

        # 合法 PATCH 推进 revision 并同步偏好项
        r1 = await client.patch(
            "/v1/settings",
            json={
                "expected_revision": 1,
                "continue_threads_after_restart": True,
                "ghost_suggestions_enabled": False,
                "suppress_notifications_while_focused": False,
                "default_delivery_mode": "queue",
                "noise_reduction_mode": "strict",
                "keep_awake": True,
                "quit_hold": True,
                "strip_agent_coauthors": False,
            },
        )
        assert r1.status_code == 200
        s1 = r1.json()
        assert s1["revision"] == 2
        assert s1["continue_threads_after_restart"] is True
        assert s1["default_delivery_mode"] == "queue"
        assert s1["noise_reduction_mode"] == "strict"
        assert s1["keep_awake"] is True
        assert s1["quit_hold"] is True
        assert s1["strip_agent_coauthors"] is False

        # 旧版本号返回 409 REVISION_CONFLICT
        r_conflict = await client.patch(
            "/v1/settings",
            json={"expected_revision": 1, "keep_awake": False},
        )
        assert r_conflict.status_code == 409
        assert r_conflict.json()["error"]["code"] == "REVISION_CONFLICT"

        # 未知字段触发 extra="forbid" 返回 422 VALIDATION_ERROR
        r_extra = await client.patch(
            "/v1/settings",
            json={"expected_revision": 2, "unknown_pref": True},
        )
        assert r_extra.status_code == 422
        assert r_extra.json()["error"]["code"] == "VALIDATION_ERROR"
    finally:
        await client.aclose()
        await cp.close()


async def test_session_compact_and_sse_global_and_session_streams(tmp_path: Path) -> None:
    """验证 `/sessions/{sid}/compact`、`/events/stream`（Last-Event-ID）与 `/sessions/{sid}/stream`。"""
    cp, client, app = await _make_control_plane(tmp_path, start_internal_bridge=False)
    try:
        bot = await cp.bot_registry.create(CreateBotInput(handle="compactor", display_name="Compactor"))
        sess = await cp.session_manager.create_session(SessionCreateRequest(bot_id=bot.id, title="Compact Me"))

        # 写入两条 DAG 消息节点并手动触发压缩
        await cp.session_journal.append_message(
            sess.id,
            Message.user("First long message " * 40),
        )
        await cp.session_journal.append_message(
            sess.id,
            Message.user("Second follow-up question " * 20),
        )
        compact_resp = await client.post(
            f"/v1/sessions/{sess.id}/compact",
            json={"instructions": "Keep only key architectural decisions."},
        )
        assert compact_resp.status_code == 200
        cdata = compact_resp.json()
        assert cdata["compacted"] is True
        assert cdata["tokens_before"] > 0
        assert cdata["tokens_after"] <= cdata["tokens_before"]
        assert cdata["saved_tokens"] == cdata["tokens_before"] - cdata["tokens_after"]
        assert cdata["checkpoint_node_id"]

        # 校验持久化增量拉取兜底端点 `/v1/events/changes`
        latest_before = await ChangeEventRepository(cp.db).latest_seq()
        assert latest_before >= 1
        changes_resp = await client.get("/v1/events/changes", params={"after": 0})
        assert changes_resp.status_code == 200
        assert len(changes_resp.json()["items"]) >= 1

        # 测试一次性短票据签发（消费后再次复用必须 401）
        ticket_resp = await client.post("/v1/auth/stream-ticket")
        assert ticket_resp.status_code == 200
        ticket = ticket_resp.json()["ticket"]
        assert ticket.startswith("stk_")

        # 等待后台 DB change 桥接刷新至 RealtimeHub
        await asyncio.sleep(0.05)

        # 校验 Global SSE 断点续传（Last-Event-ID: 0 重放实体增量帧）
        status_global, replayed_frames = await _capture_sse_lines(
            app,
            path="/v1/events/stream",
            query_string=f"ticket={ticket}".encode(),
            headers=[(b"last-event-id", b"0")],
            min_data_frames=1,
        )
        assert status_global == 200
        assert any(line.startswith("event: entity.changed") for line in replayed_frames)

        # 一次性票据再次使用应返回 401
        reuse_status, _ = await _capture_sse_lines(
            app,
            path="/v1/events/stream",
            query_string=f"ticket={ticket}".encode(),
            headers=[(b"last-event-id", b"0")],
            min_data_frames=1,
        )
        assert reuse_status == 401

        # 校验单会话 SSE 覆盖全部 4 种 Harness（native/claude/codex/agy）
        harnesses: tuple[HarnessId, ...] = ("native", "claude", "codex", "agy")
        for hid in harnesses:
            cp.realtime_hub.publish_session(
                sess.id,
                SessionEventType.TEXT_DELTA,
                harness=hid,
                run_id=f"run_{hid}",
                payload={"delta": f"hello-{hid}"},
            )

        status_sess, sess_lines = await _capture_sse_lines(
            app,
            path=f"/v1/sessions/{sess.id}/stream",
            headers=[
                (b"authorization", f"Bearer {_TEST_TOKEN}".encode()),
                (b"last-event-id", b"0"),
            ],
            min_data_frames=4,
        )
        assert status_sess == 200
        data_lines = [line for line in sess_lines if line.startswith("data:")][:4]
        payloads = [json.loads(line.removeprefix("data:").strip()) for line in data_lines]
        assert [p["harness"] for p in payloads] == list(harnesses)
    finally:
        await client.aclose()
        await cp.close()


def test_repo_wide_zero_mcp_zero_feishu_and_clean_openapi_v2() -> None:
    """全仓静态红线断言：0 处 MCP 路由/注入、`adapters/feishu/` 外 0 处 feishu、0 遗留 v1 与权威 OpenAPI v2。"""
    feishu_adapter_dir = _ELLO_SRC / "connectors" / "v2" / "adapters" / "feishu"
    forbidden_feishu = "fei" + "shu"
    forbidden_mcp_tokens = (
        "ello-mcp-bridge",
        "mcp_bridge",
        "mcp_config_path",
        "--mcp-config",
        "mcp_servers.ello",
        "ELLO_MCP_TOKEN",
    )

    feishu_hits: list[str] = []
    mcp_hits: list[str] = []
    for py_file in sorted(_ELLO_SRC.rglob("*.py")):
        rel = str(py_file.relative_to(_ELLO_SRC))
        source = py_file.read_text(encoding="utf-8")
        if feishu_adapter_dir not in py_file.parents and forbidden_feishu in source.lower():
            feishu_hits.append(rel)
        mcp_hits.extend(f"{rel}:{tok}" for tok in forbidden_mcp_tokens if tok in source)
        # AST 校验无遗留单主 Agent `ello.agents` / `ello.services.shell` 导入
        tree = ast.parse(source, filename=rel)
        for node in ast.walk(tree):
            if isinstance(node, ast.ImportFrom) and node.module:
                assert not node.module.startswith("ello.agents"), f"Legacy import in {rel}"
                assert node.module != "ello.services.shell", f"Legacy Shell import in {rel}"

    assert feishu_hits == [], f"Found forbidden feishu outside adapters/feishu/: {feishu_hits}"
    assert mcp_hits == [], f"Found forbidden MCP residue: {mcp_hits}"

    # 遗留 v1 目录与文件必须彻底不存在
    for removed in (
        _ELLO_SRC / "agents",
        _ELLO_SRC / "services" / "shell.py",
        _ELLO_SRC / "services" / "worker.py",
        _ELLO_SRC / "api" / "v1" / "system.py",
        _ELLO_SRC / "api" / "v1" / "approvals.py",
        _ELLO_SRC / "api" / "v1" / "delegations.py",
        _ELLO_SRC / "db" / "models.py",
        _ELLO_SRC / "db" / "migrations",
    ):
        assert not removed.exists(), f"Legacy v1 path still exists: {removed}"

    # OpenAPI 3.1 权威契约断言
    live_schema = create_openapi_app().openapi()
    exported_schema = json.loads(_OPENAPI_PATH.read_text(encoding="utf-8"))
    assert live_schema == exported_schema, "docs/openapi.json is out of sync; run `make openapi`"

    paths = set(exported_schema["paths"].keys())
    schema_names = set(exported_schema.get("components", {}).get("schemas", {}).keys())
    assert "LocalizedText" not in schema_names
    assert "#/components/schemas/LocalizedText" not in json.dumps(exported_schema)
    assert "/v1/workbench" not in paths
    assert "/v1/approvals" not in paths
    assert "/v1/timers" not in paths
    assert "/v1/delegations" not in paths
    assert not any("mcp" in p.lower() for p in paths)

    required_v2_paths = {
        "/v1/health",
        "/v1/auth/stream-ticket",
        "/v1/bootstrap",
        "/v1/usage",
        "/v1/settings",
        "/v1/events/stream",
        "/v1/events/changes",
        "/v1/bots",
        "/v1/projects",
        "/v1/sessions",
        "/v1/sessions/{sid}/stream",
        "/v1/sessions/{sid}/compact",
        "/v1/inbox",
        "/v1/harnesses",
        "/v1/skills",
        "/v1/connectors",
        "/v1/workflows",
        "/v1/browser/tabs",
        "/v1/swarms/{swarm_id}/tasks",
        "/v1/swarms/{swarm_id}/messages",
        "/v1/observability/status",
        "/v1/runs/{run_id}/score",
    }
    missing = required_v2_paths - paths
    assert not missing, f"Missing required v2 OpenAPI paths: {sorted(missing)}"


async def test_inbox_approval_bridge_hard_blocks_l3_without_touching_inbox(tmp_path: Path) -> None:
    """验证 `_InboxApprovalBridge` 严格拦截 A1 L3 不可绕过红线，绝不穿透创建 Inbox 审批项。"""
    cp, client, _ = await _make_control_plane(tmp_path, start_internal_bridge=False)
    try:
        bot = await cp.bot_registry.create(CreateBotInput(handle="l3-guard", display_name="L3 Guard"))
        sess = await cp.session_manager.create_session(SessionCreateRequest(bot_id=bot.id, title="L3 Test"))
        policy = PermissionPolicy(
            cwd=tmp_path,
            allowed_roots=(tmp_path,),
            ello_home=cp.paths.home,
            allow_full_access=True,
        )
        bridge = _InboxApprovalBridge(
            permission_engine=cp.permission_engine,
            inbox_service=cp.inbox_service,
            policy=policy,
        )
        decision = await bridge.request_approval(
            ApprovalRequest(
                request_id="req_l3_ssh",
                run_id="run_l3_ssh",
                session_id=sess.id,
                bot_id=bot.id,
                harness="native",
                tool_name="bash",
                arguments={"command": "cat ~/.ssh/id_rsa"},
                permission_mode="full_access",
                risk_meta={"cwd": str(tmp_path)},
            )
        )
        assert decision.approved is False
        # 绝不能穿透到 Inbox 创建待审批项
        pending = await cp.inbox_service.list_items(state="pending")
        assert pending.items == ()
    finally:
        await client.aclose()
        await cp.close()


async def test_run_score_resolves_db_trace_id_and_writes_cp_audit_store(tmp_path: Path) -> None:
    """验证 `POST /v1/runs/{run_id}/score` 命中 SQLite 真实 `runs.trace_id` 并写入 `cp.score_audit_store`。"""
    cp, client, _ = await _make_control_plane(tmp_path, start_internal_bridge=False)
    try:
        bot = await cp.bot_registry.create(CreateBotInput(handle="scorer", display_name="Scorer"))
        sess = await cp.session_manager.create_session(SessionCreateRequest(bot_id=bot.id, title="Score Run"))
        real_trace_id = "a" * 32
        run_id = "run_score_real_trace"
        async with cp.db.uow() as uow:
            uow.session.add(
                RunRow(
                    id=run_id,
                    session_id=sess.id,
                    bot_id=bot.id,
                    harness_id="native",
                    status="completed",
                    trigger_kind="user",
                    priority=100,
                    trace_id=real_trace_id,
                    created_at=utc(datetime.now(UTC)),
                )
            )
            await uow.session.flush()

        resp = await client.post(
            f"/v1/runs/{run_id}/score",
            json={"name": "quality", "value": 1, "comment": "accurate answer"},
        )
        assert resp.status_code == 200
        body = resp.json()
        assert body["run_id"] == run_id
        assert body["trace_id"] == real_trace_id

        entries = cp.score_audit_store.list_recent(run_id=run_id)
        assert len(entries) == 1
        assert entries[0].trace_id == real_trace_id
        assert entries[0].name == "quality"
    finally:
        await client.aclose()
        await cp.close()


async def test_five_step_shutdown_clears_run_tokens_and_closes_mailbox(tmp_path: Path) -> None:
    """验证 5 步优雅停机 Step 1 立即清空活跃单 Run 令牌并取消活跃 Mailbox 热路径等待者。"""
    cp, client, _ = await _make_control_plane(tmp_path, start_internal_bridge=False)
    issued = cp.token_registry.issue(
        run_id="run_shutdown_tok",
        session_id="sess_shutdown_tok",
        bot_id="bot_shutdown_tok",
    )
    assert cp.token_registry.verify(issued.token) is not None

    waiter = cp.mailbox_service._register_waiter(  # pyright: ignore[reportPrivateUsage]
        question_msg_id="msg_shutdown_wait",
        swarm_id="swarm_shutdown",
        caller_session_id="sess_shutdown_tok",
        caller_run_id="run_shutdown_tok",
    )
    assert cp.mailbox_service.pending_waiter_count == 1
    assert not waiter.future.done()

    await client.aclose()
    report = await cp.close()
    assert report.db_closed is True
    assert report.remaining_tasks == 0
    assert report.errors == ()
    assert cp.token_registry.verify(issued.token) is None
    assert cp.mailbox_service.pending_waiter_count == 0
    assert waiter.future.cancelled()


async def test_create_bot_and_send_message_to_home_session_succeeds(tmp_path: Path) -> None:
    """回归测试：POST /v1/bots 创建 Bot 后立刻向 home_session_id 发首条消息必须返回 202 且落盘 .v4.jsonl。"""
    cp, client, _ = await _make_control_plane(tmp_path, start_internal_bridge=False)
    try:
        create_resp = await client.post(
            "/v1/bots",
            json={
                "handle": "home-chat-bot",
                "display_name": "Home Chat Bot",
                "default_harness_id": "native",
            },
        )
        assert create_resp.status_code == 201
        created = create_resp.json()
        home_sid = created["home_session_id"]
        assert isinstance(home_sid, str) and home_sid.startswith("sess_")

        session_file = cp.session_store.path(home_sid)
        assert session_file.is_file()

        msg_resp = await client.post(
            f"/v1/sessions/{home_sid}/messages",
            json={"segments": [{"type": "text", "text": "Hello home chat"}]},
        )
        assert msg_resp.status_code == 202
        msg_body = msg_resp.json()
        assert msg_body["session_id"] == home_sid
        assert msg_body["disposition"] == "started"

        active_records = await cp.session_journal.read_active_records(home_sid)
        assert len(active_records) >= 1
    finally:
        await client.aclose()
        await cp.close()
