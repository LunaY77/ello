# pyright: strict
"""`ello swarm` 与 `ello mail` CLI 单元测试：Unix 管道批量扇出、Pydantic 错参自愈提示、回环与 UDS 传输。"""

from __future__ import annotations

import asyncio
import json
import sys
import tempfile
from collections.abc import Mapping, Sequence
from datetime import UTC, datetime
from pathlib import Path
from typing import Any

import httpx
from pydantic import JsonValue
from typer.testing import CliRunner

from ello.api.internal import (
    InternalBridgeDependencies,
    LocalInternalBridgeServer,
    RunTokenRegistry,
    create_internal_bridge_app,
)
from ello.cli import app, bridge_transport_override
from ello.core.database import Database
from ello.core.lifespan import LifespanCoordinator, RunTaskRegistry
from ello.services.bots import BotRepository
from ello.services.realtime.hub import RealtimeHub, RealtimeHubConfig
from ello.services.realtime.session_bus import HarnessId
from ello.services.runs import (
    HarnessCapabilitiesView,
    HarnessExecutionRequest,
    HarnessRunOutcome,
    RunExecutionContext,
    RunInputItem,
    RunScheduler,
    SessionJournal,
)
from ello.services.sessions import SessionRepository
from ello.services.swarm import (
    BotMessageView,
    MailAskResult,
    MailboxService,
    MailSendResult,
    ResolvedPeerTarget,
    StaleDispatchError,
    SwarmDispatchView,
    SwarmService,
    SwarmSpawnResult,
    SwarmSpawnSpec,
    SwarmStatusSnapshot,
    SwarmTaskView,
)
from ello_agent.session import DagJsonlSessionStore

runner = CliRunner()


class _SwarmStub:
    def __init__(self) -> None:
        self.spawned: list[SwarmSpawnSpec] = []
        self.stale_dispatches: set[str] = {"sdsp_stale_old"}

    async def spawn_task(
        self,
        *,
        coordinator_session_id: str,
        coordinator_bot_id: str,
        to: str,
        title: str,
        swarm_id: str | None = None,
        spec: Mapping[str, JsonValue] | None = None,
        worktree_id: str | None = None,
        worktree_mode: Any = "new_child",
        work_item_id: str | None = None,
        depends_on_task_ids: Sequence[str] = (),
        verification_policy: Mapping[str, JsonValue] | None = None,
        max_attempts: int = 3,
        depth: int = 1,
        traceparent: str | None = None,
        tracestate: str | None = None,
        dispatch_run: bool = True,
    ) -> SwarmSpawnResult:
        _ = (
            worktree_mode,
            work_item_id,
            depends_on_task_ids,
            verification_policy,
            max_attempts,
            depth,
            dispatch_run,
        )
        _ = (coordinator_bot_id, traceparent, tracestate, dispatch_run)
        item = SwarmSpawnSpec(to=to, title=title, spec=dict(spec or {}), worktree_id=worktree_id)
        self.spawned.append(item)
        sid = swarm_id or "swarm_cli_1"
        idx = len(self.spawned)
        return SwarmSpawnResult(
            task=SwarmTaskView(
                id=f"stask_{idx}",
                swarm_id=sid,
                coordinator_session_id=coordinator_session_id,
                title=title,
                spec=dict(spec or {}),
                status="running",
                active_dispatch_id=f"sdsp_{idx}",
                assigned_bot_id="bot_worker",
                assigned_session_id=f"sess_w_{idx}",
                worktree_id=worktree_id,
                revision=1,
                created_at="2026-12-02T00:00:00.000Z",
                updated_at="2026-12-02T00:00:00.000Z",
            ),
            dispatch=SwarmDispatchView(
                id=f"sdsp_{idx}",
                task_id=f"stask_{idx}",
                run_id=f"run_{idx}",
                session_id=f"sess_w_{idx}",
                bot_id="bot_worker",
                attempt=1,
                status="running",
                started_at="2026-12-02T00:00:00.000Z",
            ),
            target=ResolvedPeerTarget(
                bot_id="bot_worker",
                bot_name=to.lstrip("@"),
                session_id=f"sess_w_{idx}",
                swarm_id=sid,
                created_session=True,
                resolution_scope="swarm_created",
            ),
            woke_run_id=f"run_{idx}",
            delivery_disposition="started",
        )

    async def spawn_batch(
        self,
        *,
        coordinator_session_id: str,
        coordinator_bot_id: str,
        items: Sequence[SwarmSpawnSpec],
        swarm_id: str | None = None,
        traceparent: str | None = None,
        tracestate: str | None = None,
        dispatch_run: bool = True,
    ) -> list[SwarmSpawnResult]:
        sid = swarm_id or "swarm_batch_1"
        return [
            await self.spawn_task(
                coordinator_session_id=coordinator_session_id,
                coordinator_bot_id=coordinator_bot_id,
                to=spec.to,
                title=spec.title,
                swarm_id=sid,
                spec=spec.spec,
                worktree_id=spec.worktree_id,
                traceparent=traceparent,
                tracestate=tracestate,
                dispatch_run=dispatch_run,
            )
            for spec in items
        ]

    async def get_status(
        self,
        *,
        swarm_id: str | None,
        caller_session_id: str | None = None,
        status: Any = None,
        limit: int = 100,
    ) -> SwarmStatusSnapshot:
        _ = (caller_session_id, status, limit)
        return SwarmStatusSnapshot(
            swarm_id=swarm_id or "swarm_cli_1",
            tasks=[],
            dispatches=[],
            counts_by_status={"running": len(self.spawned)},
        )

    async def reassign_task(
        self,
        *,
        task_id: str,
        to: str,
        caller_session_id: str,
        caller_bot_id: str,
        expected_swarm_id: str | None = None,
        worktree_id: str | None = None,
        reason: str | None = None,
        traceparent: str | None = None,
        tracestate: str | None = None,
        dispatch_run: bool = True,
    ) -> SwarmSpawnResult:
        _ = (caller_bot_id, reason, traceparent, tracestate, dispatch_run)
        return SwarmSpawnResult(
            task=SwarmTaskView(
                id=task_id,
                swarm_id=expected_swarm_id or "swarm_cli_1",
                coordinator_session_id=caller_session_id,
                title="Reassigned task",
                status="running",
                active_dispatch_id="sdsp_attempt_2",
                assigned_bot_id="bot_new",
                assigned_session_id="sess_new",
                worktree_id=worktree_id,
                revision=2,
                created_at="2026-12-02T00:00:00.000Z",
                updated_at="2026-12-02T00:00:01.000Z",
            ),
            dispatch=SwarmDispatchView(
                id="sdsp_attempt_2",
                task_id=task_id,
                run_id="run_new",
                session_id="sess_new",
                bot_id="bot_new",
                attempt=2,
                status="running",
                started_at="2026-12-02T00:00:01.000Z",
            ),
            target=ResolvedPeerTarget(
                bot_id="bot_new",
                bot_name=to.lstrip("@"),
                session_id="sess_new",
                swarm_id=expected_swarm_id or "swarm_cli_1",
                created_session=False,
                resolution_scope="swarm_existing",
            ),
            woke_run_id="run_new",
            delivery_disposition="started",
        )

    async def update_progress(
        self,
        *,
        task_id: str,
        dispatch_id: str,
        status: Any,
        caller_session_id: str,
        caller_bot_id: str,
        caller_dispatch_id: str | None = None,
        result: Mapping[str, JsonValue] | None = None,
        expected_swarm_id: str | None = None,
    ) -> tuple[SwarmTaskView, SwarmDispatchView]:
        _ = (caller_dispatch_id, expected_swarm_id)
        if dispatch_id in self.stale_dispatches:
            raise StaleDispatchError(
                task_id=task_id,
                dispatch_id=dispatch_id,
                active_dispatch_id="sdsp_attempt_2",
            )
        return (
            SwarmTaskView(
                id=task_id,
                swarm_id="swarm_cli_1",
                coordinator_session_id=caller_session_id,
                title="Done task",
                status=status,
                active_dispatch_id=dispatch_id,
                assigned_bot_id=caller_bot_id,
                assigned_session_id=caller_session_id,
                result=dict(result) if result is not None else None,
                revision=3,
                created_at="2026-12-02T00:00:00.000Z",
                updated_at="2026-12-02T00:00:02.000Z",
            ),
            SwarmDispatchView(
                id=dispatch_id,
                task_id=task_id,
                run_id="run_cur",
                session_id=caller_session_id,
                bot_id=caller_bot_id,
                attempt=2,
                status="completed",
                started_at="2026-12-02T00:00:01.000Z",
                ended_at="2026-12-02T00:00:02.000Z",
            ),
        )

    async def submit_task(
        self,
        *,
        task_id: str,
        dispatch_id: str,
        handoff_payload: Mapping[str, JsonValue],
        caller_session_id: str,
        caller_bot_id: str,
        caller_dispatch_id: str | None = None,
        expected_swarm_id: str | None = None,
    ) -> dict[str, JsonValue]:
        _ = (handoff_payload, caller_session_id, caller_bot_id, caller_dispatch_id, expected_swarm_id)
        return {"task_id": task_id, "dispatch_id": dispatch_id, "verdict": "verified_completed"}

    async def review_task(
        self,
        *,
        task_id: str,
        receipt_id: str,
        reviewer_bot_id: str,
        verdict: Any,
        notes: str | None = None,
        caller_session_id: str | None = None,
        expected_swarm_id: str | None = None,
    ) -> dict[str, JsonValue]:
        _ = (reviewer_bot_id, notes, caller_session_id, expected_swarm_id)
        return {"task_id": task_id, "receipt_id": receipt_id, "verdict": str(verdict)}


class _MailboxStub:
    async def send_message(
        self,
        *,
        from_bot_id: str,
        from_session_id: str,
        to: str,
        kind: Any = "status",
        payload: Mapping[str, JsonValue],
        swarm_id: str | None = None,
        thread_id: str | None = None,
        dispatch_id: str | None = None,
        worktree_id: str | None = None,
        traceparent: str | None = None,
        tracestate: str | None = None,
        wake_target: bool = True,
    ) -> MailSendResult:
        _ = (to, worktree_id, traceparent, tracestate, wake_target)
        return MailSendResult(
            message=BotMessageView(
                id="bmsg_send_1",
                swarm_id=swarm_id or "swarm_cli_1",
                from_session_id=from_session_id,
                from_bot_id=from_bot_id,
                to_session_id="sess_peer",
                to_bot_id="bot_peer",
                thread_id=thread_id,
                kind=kind,
                payload=dict(payload),
                status="delivered",
                dispatch_id=dispatch_id,
                created_at="2026-12-02T00:00:00.000Z",
            ),
            woke_session_id="sess_peer",
            woke_run_id="run_peer_1",
            delivery_disposition="started",
        )

    async def ask_peer(
        self,
        *,
        from_bot_id: str,
        from_session_id: str,
        to: str,
        question: str,
        payload: Mapping[str, JsonValue] | None = None,
        swarm_id: str | None = None,
        thread_id: str | None = None,
        dispatch_id: str | None = None,
        worktree_id: str | None = None,
        wait: bool = False,
        timeout_seconds: float | None = None,
        caller_run_id: str | None = None,
        traceparent: str | None = None,
        tracestate: str | None = None,
    ) -> MailAskResult:
        _ = (to, payload, worktree_id, timeout_seconds, caller_run_id, traceparent, tracestate)
        q_view = BotMessageView(
            id="bmsg_ask_1",
            swarm_id=swarm_id or "swarm_cli_1",
            from_session_id=from_session_id,
            from_bot_id=from_bot_id,
            to_session_id="sess_peer",
            to_bot_id="bot_peer",
            thread_id=thread_id or "mthd_1",
            kind="question",
            payload={"question": question},
            status="consumed" if wait else "delivered",
            dispatch_id=dispatch_id,
            created_at="2026-12-02T00:00:00.000Z",
        )
        if not wait:
            return MailAskResult(message=q_view, status="pending", reply=None, wake_mode="none")
        reply_view = BotMessageView(
            id="bmsg_reply_1",
            swarm_id=q_view.swarm_id,
            from_session_id="sess_peer",
            from_bot_id="bot_peer",
            to_session_id=from_session_id,
            to_bot_id=from_bot_id,
            thread_id=q_view.thread_id,
            reply_to_msg_id=q_view.id,
            kind="reply",
            payload={"body": "Answer from peer"},
            status="consumed",
            created_at="2026-12-02T00:00:01.000Z",
        )
        return MailAskResult(message=q_view, status="replied", reply=reply_view, wake_mode="hot")

    async def reply_message(
        self,
        *,
        from_bot_id: str,
        from_session_id: str,
        reply_to_msg_id: str,
        body: str,
        payload: Mapping[str, JsonValue] | None = None,
        expected_swarm_id: str | None = None,
        dispatch_id: str | None = None,
        traceparent: str | None = None,
        tracestate: str | None = None,
    ) -> MailSendResult:
        _ = (payload, traceparent, tracestate)
        return MailSendResult(
            message=BotMessageView(
                id="bmsg_rep_2",
                swarm_id=expected_swarm_id or "swarm_cli_1",
                from_session_id=from_session_id,
                from_bot_id=from_bot_id,
                to_session_id="sess_origin",
                to_bot_id="bot_origin",
                reply_to_msg_id=reply_to_msg_id,
                kind="reply",
                payload={"body": body},
                status="delivered",
                dispatch_id=dispatch_id,
                created_at="2026-12-02T00:00:02.000Z",
            ),
            woke_session_id="sess_origin",
            delivery_disposition="hot_woken",
        )

    async def read_inbox(
        self,
        *,
        session_id: str,
        bot_id: str,
        swarm_id: str | None = None,
        statuses: Sequence[Any] = ("pending", "delivered"),
        mark_consumed: bool = False,
        limit: int = 50,
    ) -> list[BotMessageView]:
        _ = (statuses, limit)
        return [
            BotMessageView(
                id="bmsg_in_1",
                swarm_id=swarm_id or "swarm_cli_1",
                from_session_id="sess_other",
                from_bot_id="bot_other",
                to_session_id=session_id,
                to_bot_id=bot_id,
                kind="question",
                payload={"question": "Need help"},
                status="consumed" if mark_consumed else "delivered",
                created_at="2026-12-02T00:00:00.000Z",
            )
        ]


def _make_sync_asgi_transport(asgi_app: Any) -> httpx.BaseTransport:
    class _SyncBridgeTransport(httpx.BaseTransport):
        def handle_request(self, request: httpx.Request) -> httpx.Response:
            body_bytes = request.read()

            async def _send() -> httpx.Response:
                async with httpx.AsyncClient(
                    transport=httpx.ASGITransport(app=asgi_app, raise_app_exceptions=False),
                    base_url="http://127.0.0.1",
                ) as client:
                    return await client.request(
                        method=request.method,
                        url=str(request.url.raw_path, "ascii"),
                        headers=dict(request.headers),
                        content=body_bytes,
                    )

            resp = asyncio.run(_send())
            return httpx.Response(
                status_code=resp.status_code,
                headers=resp.headers,
                content=resp.content,
            )

    return _SyncBridgeTransport()


def test_swarm_and_mail_cli_commands_pipe_fanout_and_validation() -> None:
    """覆盖单次/管道扇出 spawn、status/reassign/complete、409 STALE_DISPATCH、mail 全部原语与错参 JSON 提示。"""
    registry = RunTokenRegistry()
    swarm_stub = _SwarmStub()
    mail_stub = _MailboxStub()
    deps = InternalBridgeDependencies(
        token_registry=registry,
        swarm_port=swarm_stub,
        mailbox_port=mail_stub,
    )
    bridge_app = create_internal_bridge_app(deps)
    issued = registry.issue(run_id="run_cli_s", session_id="sess_cli_s", bot_id="bot_cli_s")
    env = {
        "ELLO_BRIDGE_URL": "http://127.0.0.1:18999",
        "ELLO_RUN_TOKEN": issued.token,
        "ELLO_RUN_ID": "run_cli_s",
        "ELLO_SESSION_ID": "sess_cli_s",
        "ELLO_BOT_ID": "bot_cli_s",
    }

    with bridge_transport_override(_make_sync_asgi_transport(bridge_app)):
        # 1. 单次 spawn
        res_single = runner.invoke(
            app,
            [
                "swarm",
                "spawn",
                "--to",
                "@reviewer",
                "--title",
                "Audit auth",
                "--spec-json",
                '{"file":"auth.py"}',
                "--json",
            ],
            env=env,
        )
        assert res_single.exit_code == 0, res_single.output
        body = json.loads(res_single.output)
        assert body["ok"] is True
        assert body["task"]["title"] == "Audit auth"

        # 2. Unix 管道 JSONL 扇出 (--stdin-jsonl)
        jsonl_input = (
            '{"to":"@fe","title":"Build modal"}\n{"to":"@be","title":"Add endpoint","spec":{"path":"/v1/x"}}\n'
        )
        res_jsonl = runner.invoke(
            app,
            ["swarm", "spawn", "--stdin-jsonl", "--swarm-id", "swarm_pipe_1", "--json"],
            input=jsonl_input,
            env=env,
        )
        assert res_jsonl.exit_code == 0, res_jsonl.output
        pipe_body = json.loads(res_jsonl.output)
        assert pipe_body["swarm_id"] == "swarm_pipe_1"
        assert len(pipe_body["items"]) == 2

        # 3. Unix 管道纯文本行扇出 (--stdin-lines，模拟 `git diff --name-only | ...`)
        res_lines = runner.invoke(
            app,
            [
                "swarm",
                "spawn",
                "--stdin-lines",
                "--to",
                "@reviewer",
                "--title-template",
                "Review {item}",
                "--json",
            ],
            input="src/a.py\nsrc/b.py\n",
            env=env,
        )
        assert res_lines.exit_code == 0, res_lines.output
        lines_body = json.loads(res_lines.output)
        assert len(lines_body["items"]) == 2
        assert lines_body["items"][0]["task"]["title"] == "Review src/a.py"

        # 4. swarm status / reassign / complete (成功 + 409 STALE_DISPATCH)
        res_status = runner.invoke(app, ["swarm", "status", "--swarm-id", "swarm_cli_1", "--json"], env=env)
        assert res_status.exit_code == 0
        assert json.loads(res_status.output)["counts_by_status"]["running"] == 5

        res_reassign = runner.invoke(
            app,
            ["swarm", "reassign", "--task", "stask_1", "--to", "@backup", "--reason", "stuck", "--json"],
            env=env,
        )
        assert res_reassign.exit_code == 0
        assert json.loads(res_reassign.output)["dispatch"]["attempt"] == 2

        res_stale = runner.invoke(
            app,
            ["swarm", "complete", "--task", "stask_1", "--dispatch", "sdsp_stale_old", "--summary", "late", "--json"],
            env=env,
        )
        assert res_stale.exit_code != 0
        stale_err = json.loads(res_stale.output)
        assert stale_err["ok"] is False
        assert stale_err["error_code"] == "STALE_DISPATCH"
        assert "ello swarm complete" in stale_err["usage_hint"]

        res_comp = runner.invoke(
            app,
            [
                "swarm",
                "complete",
                "--task",
                "stask_1",
                "--dispatch",
                "sdsp_attempt_2",
                "--result-json",
                '{"passed":true}',
                "--json",
            ],
            env=env,
        )
        assert res_comp.exit_code == 0
        assert json.loads(res_comp.output)["task"]["status"] == "completed"

        # 5. mail send / ask --wait / inbox --consume / reply
        res_msend = runner.invoke(
            app,
            ["mail", "send", "--to", "@be", "--body", "API ready", "--kind", "status", "--json"],
            env=env,
        )
        assert res_msend.exit_code == 0
        assert json.loads(res_msend.output)["message"]["id"] == "bmsg_send_1"

        res_mask = runner.invoke(
            app,
            ["mail", "ask", "--to", "@be", "--question", "Schema ready?", "--wait", "--timeout", "10", "--json"],
            env=env,
        )
        assert res_mask.exit_code == 0
        ask_body = json.loads(res_mask.output)
        assert ask_body["status"] == "replied"
        assert ask_body["wake_mode"] == "hot"
        assert ask_body["reply"]["payload"]["body"] == "Answer from peer"

        res_minbox = runner.invoke(app, ["mail", "inbox", "--consume", "--json"], env=env)
        assert res_minbox.exit_code == 0
        assert json.loads(res_minbox.output)["items"][0]["status"] == "consumed"

        res_mreply = runner.invoke(
            app,
            ["mail", "reply", "--to-msg", "bmsg_in_1", "--body", "Confirmed", "--json"],
            env=env,
        )
        assert res_mreply.exit_code == 0
        assert json.loads(res_mreply.output)["delivery_disposition"] == "hot_woken"

        # 6. Pydantic 错参 / 拼写错误返回 {ok: false, error_code: INVALID_ARGS, usage_hint}
        bad_sub = runner.invoke(app, ["swarm", "spwan"], env=env)
        assert bad_sub.exit_code == 2
        bad_sub_body = json.loads(bad_sub.output)
        assert bad_sub_body["ok"] is False
        assert bad_sub_body["error_code"] == "INVALID_ARGS"
        assert "ello swarm" in bad_sub_body["usage_hint"]

        bad_missing_disp = runner.invoke(app, ["swarm", "complete", "--task", "stask_1"], env=env)
        assert bad_missing_disp.exit_code == 2
        bad_disp_body = json.loads(bad_missing_disp.output)
        assert bad_disp_body["ok"] is False
        assert bad_disp_body["error_code"] == "INVALID_ARGS"
        assert "--dispatch" in bad_disp_body["usage_hint"]

        bad_mail_kind = runner.invoke(
            app,
            ["mail", "send", "--to", "@be", "--body", "hi", "--kind", "invalid_kind"],
            env=env,
        )
        assert bad_mail_kind.exit_code == 2
        bad_kind_body = json.loads(bad_mail_kind.output)
        assert bad_kind_body["ok"] is False
        assert bad_kind_body["error_code"] == "INVALID_ARGS"
        assert "ello mail send" in bad_kind_body["usage_hint"]


async def test_swarm_cli_over_real_loopback_and_uds_transport(tmp_path: Path) -> None:
    """验证 `ello swarm|mail` CLI 经真实回环 HTTP 与 Unix Domain Socket (`unix:///...`) 端到端贯通。"""
    db = Database(tmp_path / "home", clock=lambda: datetime(2026, 12, 2, 9, 0, tzinfo=UTC))
    await db.init()
    store = DagJsonlSessionStore(tmp_path / "home" / "sessions")
    journal = SessionJournal(db, store)
    hub = RealtimeHub(config=RealtimeHubConfig(sse_heartbeat_interval=None))
    reg = RunTaskRegistry()
    lifespan = LifespanCoordinator(shutdown_grace_sec=2.0, registry=reg)

    class _DummyHandle:
        pid: int | None = None

        async def wait(self) -> HarnessRunOutcome:
            return HarnessRunOutcome(status="completed")

        async def steer(self, item: RunInputItem) -> bool:
            _ = item
            return True

        async def cancel(self) -> None:
            return None

        async def force_kill(self) -> None:
            return None

    class _DummyRunner:
        def capabilities(self, harness_id: HarnessId) -> HarnessCapabilitiesView:
            _ = harness_id
            return HarnessCapabilitiesView(live_steer=True)

        async def start(self, request: HarnessExecutionRequest, ctx: RunExecutionContext) -> _DummyHandle:
            _ = (request, ctx)
            return _DummyHandle()

    scheduler = RunScheduler(db=db, journal=journal, runner=_DummyRunner(), realtime=hub, task_registry=reg)
    swarm_svc = SwarmService(db=db, scheduler=scheduler, realtime=hub)
    mail_svc = MailboxService(db=db, scheduler=scheduler, realtime=hub)
    tokens = RunTokenRegistry()
    bridge_app = create_internal_bridge_app(
        InternalBridgeDependencies(token_registry=tokens, swarm_port=swarm_svc, mailbox_port=mail_svc)
    )
    bot_repo = BotRepository(db)
    sess_repo = SessionRepository(db)

    try:
        coord = await bot_repo.create(name="coord-net")
        await bot_repo.create(name="peer-net")
        coord_sess = await sess_repo.create(session_kind="project", bot_id=coord.id, harness_id="native")
        issued = tokens.issue(run_id="run_net_cli", session_id=coord_sess.id, bot_id=coord.id)

        # 1. 真实 127.0.0.1 回环
        loopback_srv = LocalInternalBridgeServer(bridge_app, host="127.0.0.1", port=0)
        async with loopback_srv.running() as base_url:
            res_http = await asyncio.to_thread(
                runner.invoke,
                app,
                ["swarm", "spawn", "--to", "@peer-net", "--title", "Loopback task", "--no-dispatch-run", "--json"],
                env={"ELLO_BRIDGE_URL": base_url, "ELLO_RUN_TOKEN": issued.token},
            )
            assert res_http.exit_code == 0, res_http.output
            http_body = json.loads(res_http.output)
            assert http_body["ok"] is True
            swarm_id = http_body["swarm_id"]

        # 2. 真实 Unix Domain Socket (unix:///...)（Windows 内部桥接明确回退 loopback，仅在 POSIX 校验 UDS）
        if sys.platform != "win32":
            with tempfile.TemporaryDirectory(dir="/tmp", prefix="ello-swarm-uds-") as short_dir:
                uds_path = Path(short_dir) / "bridge.sock"
                uds_srv = LocalInternalBridgeServer(bridge_app, uds_path=uds_path)
                async with uds_srv.running() as uds_url:
                    res_uds = await asyncio.to_thread(
                        runner.invoke,
                        app,
                        ["swarm", "status", "--swarm-id", swarm_id, "--json"],
                        env={"ELLO_BRIDGE_URL": uds_url, "ELLO_RUN_TOKEN": issued.token},
                    )
                    assert res_uds.exit_code == 0, res_uds.output
                    uds_body = json.loads(res_uds.output)
                    assert uds_body["ok"] is True
                    assert len(uds_body["tasks"]) == 1
                    assert uds_body["tasks"][0]["title"] == "Loopback task"
    finally:
        mail_svc.close()
        await lifespan.shutdown()
        await hub.close()
        await db.close()
