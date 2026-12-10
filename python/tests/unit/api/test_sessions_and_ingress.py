# pyright: strict
"""FastAPI Sessions Router ASGI 集成测试：统一 CRUD、409 乐观锁、游标分页、D8 多 @bot 入站、幂等回放与 SSE 流。"""

from __future__ import annotations

import asyncio
from collections.abc import MutableMapping
from datetime import UTC, datetime, timedelta
from pathlib import Path
from typing import Any

from fastapi import FastAPI
from httpx import ASGITransport, AsyncClient

from ello.api.errors import register_exception_handlers
from ello.api.v1.sessions import router as sessions_router
from ello.core.database import Database
from ello.core.lifespan import RunTaskRegistry
from ello.models import ContextBreakdown
from ello.services.bots import BotRepository
from ello.services.realtime.hub import RealtimeHub, RealtimeHubConfig
from ello.services.realtime.session_bus import HarnessId, SessionEventType
from ello.services.runs import (
    HarnessCapabilitiesView,
    HarnessExecutionRequest,
    HarnessRunOutcome,
    HarnessUsage,
    RunExecutionContext,
    RunInputItem,
    RunScheduler,
    SessionJournal,
)
from ello.services.sessions import SessionManager
from ello.services.workspace.repository import ProjectRepository
from ello_agent.session import DagJsonlSessionStore
from tests.runtime_helpers import mount_test_runtime


class _InstantHandle:
    def __init__(self, outcome: HarnessRunOutcome) -> None:
        self.pid: int | None = None
        self._outcome = outcome

    async def wait(self) -> HarnessRunOutcome:
        return self._outcome

    async def steer(self, item: RunInputItem) -> bool:
        del item
        return True

    async def cancel(self) -> None:
        return None

    async def force_kill(self) -> None:
        return None


class _AsgiTestRunner:
    def __init__(self) -> None:
        self.requests: list[HarnessExecutionRequest] = []
        self.next_outcome: HarnessRunOutcome | None = None

    def capabilities(self, harness_id: HarnessId) -> HarnessCapabilitiesView:
        return HarnessCapabilitiesView(
            live_steer=True,
            native_rewind_any_node=(harness_id == "native"),
            exact_context_breakdown=True,
        )

    async def start(
        self,
        request: HarnessExecutionRequest,
        ctx: RunExecutionContext,
    ) -> _InstantHandle:
        self.requests.append(request)
        ctx.emit(SessionEventType.TEXT_DELTA, {"delta": "ok"})
        outcome = self.next_outcome or HarnessRunOutcome(
            status="completed",
            assistant_text="Ack",
            harness_ref="cl_ref_777" if request.harness_id == "claude" else None,
            usage=HarnessUsage(requests=1, prompt_tokens=100, completion_tokens=20, cost_usd_est=0.01),
            context_tokens=69240,
            context_window=1_000_000,
            context_breakdown=ContextBreakdown(
                precision="exact",
                system_prompt=4120,
                system_tools=11840,
                skills=2350,
                memory_files=3180,
                messages=47750,
                autocompact_buffer=48000,
                free_space=882760,
            ),
            last_suggestion="Check remaining unit tests",
        )
        self.next_outcome = None
        return _InstantHandle(outcome)


class _StepClock:
    def __init__(self) -> None:
        self._now = datetime(2026, 12, 1, 10, 0, tzinfo=UTC)

    def __call__(self) -> datetime:
        self._now += timedelta(seconds=1)
        return self._now


async def _wait_idle(registry: RunTaskRegistry) -> None:
    async def _drain() -> None:
        while pending := registry.active_tasks():
            await asyncio.gather(*pending, return_exceptions=True)

    await asyncio.wait_for(_drain(), timeout=3.0)


async def test_sessions_crud_patch_optimistic_lock_pagination_and_a9_cli_resume(tmp_path: Path) -> None:
    """ASGI 覆盖：统一 Session CRUD、home 保护、PATCH extra='forbid'/409 乐观锁、游标分页与 A9 命令。"""
    db = Database(tmp_path, clock=_StepClock())
    await db.init()
    journal = SessionJournal(db, DagJsonlSessionStore(tmp_path / "sessions"))
    registry = RunTaskRegistry()
    realtime = RealtimeHub(config=RealtimeHubConfig(sse_heartbeat_interval=None))
    runner = _AsgiTestRunner()
    scheduler = RunScheduler(
        db=db,
        journal=journal,
        runner=runner,
        realtime=realtime,
        task_registry=registry,
    )
    manager = SessionManager(db=db, journal=journal, scheduler=scheduler, runner=runner)

    app = FastAPI()
    mount_test_runtime(app, token=b"test-sessions-token", session_manager=manager, realtime_hub=realtime)
    register_exception_handlers(app)
    app.include_router(sessions_router, prefix="/v1")

    try:
        bot = await BotRepository(db).create(
            handle="architect",
            display_name="Architect",
            default_harness_id="claude",
            default_model="claude-opus-4-6",
            fallback_model="claude-sonnet-4-6",
        )

        # 0) 验证默认路由 fail-closed 鉴权：缺 Bearer 或错误 Token 返回 401
        async with AsyncClient(transport=ASGITransport(app=app), base_url="http://test") as anon_client:
            assert (await anon_client.get("/v1/sessions")).status_code == 401
            assert (
                await anon_client.get("/v1/sessions", headers={"Authorization": "Bearer wrong-token"})
            ).status_code == 401

        async with AsyncClient(
            transport=ASGITransport(app=app),
            base_url="http://test",
            headers={"Authorization": "Bearer test-sessions-token"},
        ) as client:
            # 1) 创建 Home Chat 并验证不可删除、不可归档
            home_resp = await client.post(
                "/v1/sessions",
                json={"bot_id": bot.id, "session_kind": "home", "title": "Architect Home"},
            )
            assert home_resp.status_code == 201
            home = home_resp.json()
            assert (await client.delete(f"/v1/sessions/{home['id']}")).status_code == 409
            arch_resp = await client.patch(
                f"/v1/sessions/{home['id']}",
                json={"expected_revision": home["revision"], "archived": True},
            )
            assert arch_resp.status_code == 409
            assert arch_resp.json()["error"]["code"] == "HOME_SESSION_PROTECTED"

            # 2) 创建 4 个项目会话验证统一 PATCH、extra="forbid" 拒绝只读字段、409 乐观锁与游标分页
            created_ids: list[str] = [home["id"]]
            for idx in range(4):
                r = await client.post(
                    "/v1/sessions",
                    json={"bot_id": bot.id, "session_kind": "project", "title": f"Task {idx}"},
                )
                assert r.status_code == 201
                created_ids.append(r.json()["id"])

            target_id = created_ids[1]
            # 试图 PATCH 只读字段 context_tokens -> extra="forbid" 拒绝 (422)
            bad_patch = await client.patch(
                f"/v1/sessions/{target_id}",
                json={"expected_revision": 1, "context_tokens": 999},
            )
            assert bad_patch.status_code == 422

            # 正常 PATCH 置顶 + 切模型 + 权限
            ok_patch = await client.patch(
                f"/v1/sessions/{target_id}",
                json={
                    "expected_revision": 1,
                    "title": "Pinned Task",
                    "pinned": True,
                    "effort_override": "high",
                    "permission_mode_override": "accept_edits",
                },
            )
            assert ok_patch.status_code == 200
            patched = ok_patch.json()
            assert patched["revision"] == 2
            assert patched["pinned"] is True
            assert patched["effective_config"]["effort"] == "high"
            assert patched["effective_config"]["permission_mode"] == "accept_edits"

            # 过期 expected_revision=1 -> 409 REVISION_CONFLICT
            stale_patch = await client.patch(
                f"/v1/sessions/{target_id}",
                json={"expected_revision": 1, "title": "Stale"},
            )
            assert stale_patch.status_code == 409
            assert stale_patch.json()["error"]["code"] == "REVISION_CONFLICT"
            assert stale_patch.json()["error"]["details"]["current_revision"] == 2

            # 游标分页遍历全部 5 条会话（每次 2 条，无重复无遗漏，置顶项排最前）
            seen: list[str] = []
            cursor: str | None = None
            while True:
                params: dict[str, str | int] = {"limit": 2}
                if cursor is not None:
                    params["cursor"] = cursor
                page = (await client.get("/v1/sessions", params=params)).json()
                seen.extend(item["id"] for item in page["items"])
                if not page["has_more"]:
                    assert page["next_cursor"] is None
                    break
                cursor = page["next_cursor"]
            assert seen[0] == target_id
            assert len(seen) == 5 and len(set(seen)) == 5

            # 触发一次 Run 验证 7 行精确整型 Context 明细、last_suggestion 与 A9 cli_resume_command
            send_resp = await client.post(
                f"/v1/sessions/{target_id}/messages",
                json={"segments": [{"type": "text", "text": "Analyze architecture"}]},
            )
            assert send_resp.status_code == 202
            await _wait_idle(registry)

            detail = (await client.get(f"/v1/sessions/{target_id}")).json()
            assert detail["cli_resume_command"] == "claude --resume cl_ref_777"
            assert detail["harness_ref_valid"] is True
            assert detail["last_suggestion"] == "Check remaining unit tests"
            assert detail["context"]["tokens"] == 69240
            assert detail["context"]["window"] == 1_000_000
            assert detail["context"]["breakdown"]["system_prompt"] == 4120
            assert detail["context"]["breakdown"]["free_space"] == 882760
            assert isinstance(detail["context"]["tokens"], int)
    finally:
        await realtime.close()
        await db.close()


async def test_d8_ordered_multi_bot_segments_parts_and_idempotency_replay_conflict(tmp_path: Path) -> None:
    """ASGI 覆盖：D8 行内多 @bot/@file/@chat//cmd/$skill 保序混排、parts[]、reply 锚点与幂等回放/冲突。"""
    db = Database(tmp_path, clock=_StepClock())
    await db.init()
    journal = SessionJournal(db, DagJsonlSessionStore(tmp_path / "sessions"))
    registry = RunTaskRegistry()
    realtime = RealtimeHub(config=RealtimeHubConfig(sse_heartbeat_interval=None))
    runner = _AsgiTestRunner()
    scheduler = RunScheduler(
        db=db,
        journal=journal,
        runner=runner,
        realtime=realtime,
        task_registry=registry,
    )
    manager = SessionManager(db=db, journal=journal, scheduler=scheduler, runner=runner)

    app = FastAPI()
    mount_test_runtime(app, token=b"test-sessions-token", session_manager=manager, realtime_hub=realtime)
    register_exception_handlers(app)
    app.include_router(sessions_router, prefix="/v1")

    try:
        bot_a = await BotRepository(db).create(handle="alpha", display_name="Alpha", default_harness_id="native")
        bot_b = await BotRepository(db).create(handle="beta", display_name="Beta", default_harness_id="native")
        project = await ProjectRepository(db).create(name="ello", root_path="/workspace/ello", is_git_repo=True)

        async with AsyncClient(
            transport=ASGITransport(app=app),
            base_url="http://test",
            headers={"Authorization": "Bearer test-sessions-token"},
        ) as client:
            other_sess = (await client.post("/v1/sessions", json={"bot_id": bot_b.id, "title": "Ref Chat"})).json()
            main_sess = (
                await client.post(
                    "/v1/sessions",
                    json={"bot_id": bot_a.id, "project_id": project.id, "title": "Multi-Bot Chat"},
                )
            ).json()

            # 先发一条首轮消息以获得可引用的 reply_to_node_id
            first = (
                await client.post(
                    f"/v1/sessions/{main_sess['id']}/messages",
                    json={"segments": [{"type": "text", "text": "Initial context"}]},
                )
            ).json()
            await _wait_idle(registry)
            anchor_node_id = first["node_id"]

            # 发送含多 @bot / @file / @chat / $skill / /cmd 保序混排与结构化 parts[]（含 v3 未知块透传）
            payload = {
                "reply_to_node_id": anchor_node_id,
                "delivery_mode": "steer",
                "segments": [
                    {"type": "text", "text": "Ask "},
                    {"type": "bot", "handle": "alpha"},
                    {"type": "text", "text": " to audit "},
                    {"type": "file", "path": "src/main.py", "start_line": 10, "end_line": 25},
                    {"type": "text", "text": " then ask "},
                    {"type": "bot", "bot_id": bot_b.id},
                    {"type": "text", "text": " using "},
                    {"type": "chat", "session_id": other_sess["id"]},
                    {"type": "text", "text": " with "},
                    {"type": "skill", "name": "review-pr", "source": "project"},
                    {"type": "text", "text": " "},
                    {"type": "cmd", "name": "plan", "args": "--strict"},
                ],
                "parts": [
                    {
                        "type": "code_comment_batch",
                        "comments": [{"file_path": "src/main.py", "start_line": 12, "body": "Check lock"}],
                    },
                    {
                        "type": "kb_context_ref",
                        "uri": "ello://kb/personal/notes.md",
                        "level": "L1",
                    },
                ],
            }

            resp1 = await client.post(
                f"/v1/sessions/{main_sess['id']}/messages",
                headers={"Idempotency-Key": "idem-msg-001"},
                json=payload,
            )
            assert resp1.status_code == 202
            body1 = resp1.json()
            assert body1["replayed"] is False
            assert [b["handle"] for b in body1["mentioned_bots"]] == ["alpha", "beta"]
            assert [b["position"] for b in body1["mentioned_bots"]] == [1, 5]
            assert body1["file_mentions"][0]["uri"] == f"ello://projects/{project.id}/files/src/main.py#L10-L25"
            assert body1["chat_mentions"][0]["uri"] == f"ello://sessions/{other_sess['id']}"
            assert body1["skills"] == ["review-pr"]
            assert body1["commands"] == ["plan"]
            assert (
                body1["rendered_text"]
                == f"Ask @alpha to audit @src/main.py#L10-L25 then ask @beta using @chat:{other_sess['id']} "
                "with $review-pr /plan --strict"
            )
            await _wait_idle(registry)

            # 相同 Idempotency-Key + 相同载荷 -> 精确回放，绝不重复创建 Run 或节点
            run_count_before = len(runner.requests)
            resp2 = await client.post(
                f"/v1/sessions/{main_sess['id']}/messages",
                headers={"Idempotency-Key": "idem-msg-001"},
                json=payload,
            )
            assert resp2.status_code == 202
            body2 = resp2.json()
            assert body2["replayed"] is True
            assert body2["input_id"] == body1["input_id"]
            assert body2["run_id"] == body1["run_id"]
            assert len(runner.requests) == run_count_before

            # 相同 Idempotency-Key + 不同载荷 -> 409 IDEMPOTENCY_CONFLICT
            conflict_resp = await client.post(
                f"/v1/sessions/{main_sess['id']}/messages",
                headers={"Idempotency-Key": "idem-msg-001"},
                json={"segments": [{"type": "text", "text": "Different payload"}]},
            )
            assert conflict_resp.status_code == 409
            assert conflict_resp.json()["error"]["code"] == "IDEMPOTENCY_CONFLICT"

            # 触发自定义 @model_validator ValueError 时必须安全编码返回 422 VALIDATION_ERROR（绝不 500）
            empty_msg_resp = await client.post(f"/v1/sessions/{main_sess['id']}/messages", json={})
            assert empty_msg_resp.status_code == 422
            assert empty_msg_resp.json()["error"]["code"] == "VALIDATION_ERROR"
            bad_bot_seg = await client.post(
                f"/v1/sessions/{main_sess['id']}/messages",
                json={"segments": [{"type": "bot"}]},
            )
            assert bad_bot_seg.status_code == 422
            assert bad_bot_seg.json()["error"]["code"] == "VALIDATION_ERROR"

            # 验证 records 中持久化的 reply_to_node_id 与 v3 未知块透传
            records = (await client.get(f"/v1/sessions/{main_sess['id']}/records")).json()
            matching = [item for item in records["items"] if item["node_id"] == body1["node_id"]]
            assert len(matching) == 1
            assert matching[0]["reply_to_node_id"] == anchor_node_id
            part_types = [p["type"] for p in matching[0]["data"]["item"]["content"]]
            assert part_types == ["input_text", "code_comment_batch", "kb_context_ref"]

            # 验证 Session SSE 路由真增量推送与客户端断连自动清理订阅器（避免 ASGITransport 整包缓冲）
            received_chunks: list[bytes] = []
            got_frame = asyncio.Event()

            async def _receive() -> MutableMapping[str, Any]:
                await got_frame.wait()
                return {"type": "http.disconnect"}

            async def _send(message: MutableMapping[str, Any]) -> None:
                if message.get("type") == "http.response.body":
                    body = message.get("body", b"")
                    if isinstance(body, bytes) and body:
                        received_chunks.append(body)
                        if b"data:" in body:
                            got_frame.set()

            scope: MutableMapping[str, Any] = {
                "type": "http",
                "asgi": {"version": "3.0"},
                "http_version": "1.1",
                "method": "GET",
                "scheme": "http",
                "path": f"/v1/sessions/{main_sess['id']}/stream",
                "raw_path": f"/v1/sessions/{main_sess['id']}/stream".encode(),
                "query_string": b"",
                "headers": [
                    (b"authorization", b"Bearer test-sessions-token"),
                    (b"last-event-id", b"0"),
                ],
                "client": ("127.0.0.1", 12345),
                "server": ("test", 80),
            }
            await asyncio.wait_for(app(scope, _receive, _send), timeout=2.0)
            decoded = b"".join(received_chunks).decode("utf-8")
            assert "event:" in decoded and "data:" in decoded
            assert realtime.stats().session_subscribers == 0
    finally:
        await realtime.close()
        await db.close()


async def test_sessions_http_routes_rewind_btw_handover_queue_stop_resume_and_cli_formats(
    tmp_path: Path,
) -> None:
    """端到端 ASGI 覆盖队列/Stop/Resume/Rewind/Restore/Fork/Promote/Merge/Handover 路由与 CLI 接力命令。"""
    db = Database(tmp_path, clock=_StepClock())
    await db.init()
    journal = SessionJournal(db, DagJsonlSessionStore(tmp_path / "sessions"))
    registry = RunTaskRegistry()
    realtime = RealtimeHub(config=RealtimeHubConfig(sse_heartbeat_interval=None))

    hold_gate = asyncio.Event()
    started_ev = asyncio.Event()
    should_hold = False

    class _ControllableAsgiRunner(_AsgiTestRunner):
        async def start(
            self,
            request: HarnessExecutionRequest,
            ctx: RunExecutionContext,
        ) -> _InstantHandle:
            self.requests.append(request)
            ctx.emit(SessionEventType.TEXT_DELTA, {"delta": "streaming"})
            ref_by_harness = {
                "claude": "cl_ref_1",
                "codex": "cx_ref_2",
                "agy": "agy_ref_3",
                "native": None,
            }
            outcome = HarnessRunOutcome(
                status="completed",
                assistant_text=f"done:{request.inputs[0].text if request.inputs else 'resume'}",
                harness_ref=ref_by_harness[request.harness_id],
            )
            if should_hold:
                started_ev.set()

                class _HeldHandle(_InstantHandle):
                    def __init__(self) -> None:
                        super().__init__(outcome)
                        self._cancelled = False

                    async def wait(self) -> HarnessRunOutcome:
                        await hold_gate.wait()
                        if self._cancelled:
                            return HarnessRunOutcome(status="cancelled")
                        return outcome

                    async def cancel(self) -> None:
                        self._cancelled = True
                        hold_gate.set()

                return _HeldHandle()
            return _InstantHandle(outcome)

    runner = _ControllableAsgiRunner()
    scheduler = RunScheduler(
        db=db,
        journal=journal,
        runner=runner,
        realtime=realtime,
        task_registry=registry,
    )
    manager = SessionManager(db=db, journal=journal, scheduler=scheduler, runner=runner)

    app = FastAPI()
    mount_test_runtime(app, token=b"test-sessions-token", session_manager=manager, realtime_hub=realtime)
    register_exception_handlers(app)
    app.include_router(sessions_router, prefix="/v1")

    try:
        bot_codex = await BotRepository(db).create(handle="codex-bot", display_name="Codex", default_harness_id="codex")
        bot_agy = await BotRepository(db).create(handle="agy-bot", display_name="Agy", default_harness_id="agy")

        async with AsyncClient(
            transport=ASGITransport(app=app),
            base_url="http://test",
            headers={"Authorization": "Bearer test-sessions-token"},
        ) as client:
            # 1) 验证 codex 与 agy 的 A9 cli_resume_command 格式
            s_codex = (
                await client.post("/v1/sessions", json={"bot_id": bot_codex.id, "harness_id": "codex", "title": "CX"})
            ).json()
            s_agy = (
                await client.post("/v1/sessions", json={"bot_id": bot_agy.id, "harness_id": "agy", "title": "AGY"})
            ).json()
            await client.post(
                f"/v1/sessions/{s_codex['id']}/messages",
                json={"segments": [{"type": "text", "text": "hello codex"}]},
            )
            await client.post(
                f"/v1/sessions/{s_agy['id']}/messages",
                json={"segments": [{"type": "text", "text": "hello agy"}]},
            )
            await _wait_idle(registry)
            assert (await client.get(f"/v1/sessions/{s_codex['id']}")).json()["cli_resume_command"] == (
                "codex resume cx_ref_2"
            )
            assert (await client.get(f"/v1/sessions/{s_agy['id']}")).json()["cli_resume_command"] == (
                "agy --conversation agy_ref_3"
            )

            # 2) HTTP Rewind / Restore（且传 records 字段被 extra="forbid" 422 拒绝）
            recs = (await client.get(f"/v1/sessions/{s_codex['id']}/records")).json()["items"]
            first_user_id = next(item["node_id"] for item in recs if item["role"] == "user")
            rw = (
                await client.post(
                    f"/v1/sessions/{s_codex['id']}/rewind",
                    json={"before_node_id": first_user_id, "revert_files": False},
                )
            ).json()
            assert rw["prefill_text"] == "hello codex"
            bad_restore = await client.post(
                f"/v1/sessions/{s_codex['id']}/restore",
                json={"rewind_id": rw["rewind_id"], "records": []},
            )
            assert bad_restore.status_code == 422
            ok_restore = await client.post(
                f"/v1/sessions/{s_codex['id']}/restore",
                json={"rewind_id": rw["rewind_id"]},
            )
            assert ok_restore.status_code == 200
            assert ok_restore.json()["harness_ref_restored"] is True

            # 3) HTTP Fork(btw) -> Promote 与 Fork(btw) -> Merge + Handover
            btw_resp = await client.post(f"/v1/sessions/{s_codex['id']}/fork", json={"mode": "btw"})
            assert btw_resp.status_code == 201
            btw_id = btw_resp.json()["session"]["id"]
            assert (await client.post(f"/v1/sessions/{btw_id}/promote")).status_code == 200

            btw2_id = (await client.post(f"/v1/sessions/{s_codex['id']}/fork", json={"mode": "btw"})).json()["session"][
                "id"
            ]
            merge_resp = await client.post(
                f"/v1/sessions/{s_codex['id']}/side-chats/{btw2_id}/merge",
                json={"mode": "summary", "conclusion": "Use strict cursor pagination"},
            )
            assert merge_resp.status_code == 200
            assert merge_resp.json()["kv_cache_preserved"] is True

            ho_resp = await client.post(
                f"/v1/sessions/{s_codex['id']}/handover",
                json={"target_bot_id": bot_agy.id, "harness_policy": "keep_current"},
            )
            assert ho_resp.status_code == 200
            assert ho_resp.json()["active_run_interrupted"] is False
            assert ho_resp.json()["session"]["bot_id"] == bot_agy.id

            # 4) HTTP Queue CRUD + Promote + Interrupt + Stop/Cancel + Resume
            should_hold = True
            await client.post(
                f"/v1/sessions/{s_codex['id']}/messages",
                json={"segments": [{"type": "text", "text": "long run"}]},
            )
            await asyncio.wait_for(started_ev.wait(), timeout=2.0)

            q_resp = await client.post(
                f"/v1/sessions/{s_codex['id']}/messages",
                json={"delivery_mode": "queue", "segments": [{"type": "text", "text": "queued via http"}]},
            )
            assert q_resp.status_code == 202
            qid = q_resp.json()["queue_item_id"]
            assert len((await client.get(f"/v1/sessions/{s_codex['id']}/queue")).json()["items"]) == 1

            patch_q = await client.patch(
                f"/v1/sessions/{s_codex['id']}/queue/{qid}",
                json={"segments": [{"type": "text", "text": "edited via http"}]},
            )
            assert patch_q.status_code == 200 and patch_q.json()["text"] == "edited via http"

            prom_q = await client.post(f"/v1/sessions/{s_codex['id']}/queue/{qid}/promote")
            assert prom_q.status_code == 200 and prom_q.json()["status"] == "injected"

            # 再排队一条后取消，再执行 Stop
            q2_id = (
                await client.post(
                    f"/v1/sessions/{s_codex['id']}/messages",
                    json={"delivery_mode": "queue", "segments": [{"type": "text", "text": "to delete"}]},
                )
            ).json()["queue_item_id"]
            assert (await client.delete(f"/v1/sessions/{s_codex['id']}/queue/{q2_id}")).status_code == 204

            stop_resp = await client.post(f"/v1/sessions/{s_codex['id']}/stop")
            assert stop_resp.status_code == 200 and stop_resp.json()["stopped"] is True
            should_hold = False
            await _wait_idle(registry)

            # Resume 切换 fallback_model
            resume_resp = await client.post(
                f"/v1/sessions/{s_codex['id']}/resume",
                json={"fallback_model": "gpt-5-codex", "allow_in_place_handoff": True},
            )
            assert resume_resp.status_code == 202
            assert resume_resp.json()["model_override"] == "gpt-5-codex"
            await _wait_idle(registry)
    finally:
        await realtime.close()
        await db.close()
