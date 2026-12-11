# pyright: strict
"""PR #136 一轮审查 8 项硬阻塞必败回归测试套件。"""

from __future__ import annotations

import asyncio
import json
import shutil
import subprocess
from pathlib import Path
from typing import Any

import httpx
import pytest
from typer.testing import CliRunner

from ello.api.internal.app import create_internal_bridge_app
from ello.api.internal.deps import InternalBridgeDependencies
from ello.api.internal.tokens import RunTokenRegistry
from ello.cli.items_cli import items_app
from ello.cli.worktree_cli import worktree_app
from ello.core.database import Database
from ello.core.lifespan import RunTaskRegistry
from ello.models import (
    ID_PREFIX_BOT_MESSAGE,
    ID_PREFIX_RUN,
    ID_PREFIX_SWARM_TASK,
    ID_PREFIX_VERIFICATION_RECEIPT,
    BotMessageRow,
    RunQueueItemRow,
    RunRow,
    SwarmTaskRow,
    VerificationReceiptRow,
    WorkItemRow,
    generate_id,
)
from ello.services.bots.repository import BotRepository
from ello.services.items import (
    CreateWorkItemInput,
    UpdateWorkItemInput,
    WorkItemService,
)
from ello.services.items.errors import WorkItemGateFailedError
from ello.services.realtime.hub import RealtimeHub
from ello.services.realtime.session_bus import HarnessId
from ello.services.runs import RunScheduler
from ello.services.runs.executor import MAX_RATE_LIMIT_RETRIES, RunExecutor
from ello.services.runs.journal import SessionJournal
from ello.services.runs.ports import (
    HarnessCapabilitiesView,
    HarnessExecutionRequest,
    HarnessRunHandle,
    HarnessRunOutcome,
    HarnessUsage,
    RunInputItem,
)
from ello.services.runs.recovery import RunRecoveryService
from ello.services.runs.repository import RunRepository
from ello.services.runs.state import ActiveRun
from ello.services.sessions.repository import SessionRepository
from ello.services.swarm import SwarmInvalidStateError, SwarmScopeError, SwarmService
from ello.services.swarm.verifier import SwarmVerifierGate, VerificationPolicy
from ello.services.workspace.errors import WorkspaceConflictError
from ello.services.workspace.git.service import GitService
from ello.tracing.telemetry_v1 import SwarmTelemetryService, resolve_server_git_sha_async
from ello_agent.session import DagJsonlSessionStore


class _StubRunHandle:
    @property
    def pid(self) -> int | None:
        return None

    async def wait(self) -> HarnessRunOutcome:
        return HarnessRunOutcome(status="completed", usage=HarnessUsage())

    async def steer(self, item: RunInputItem) -> bool:
        _ = item
        return False

    async def cancel(self) -> None:
        return None

    async def force_kill(self) -> None:
        return None


class _StubRunner:
    def capabilities(self, harness_id: HarnessId) -> HarnessCapabilitiesView:
        _ = harness_id
        return HarnessCapabilitiesView(live_steer=False)

    async def start(
        self,
        request: HarnessExecutionRequest,
        ctx: Any,
    ) -> HarnessRunHandle:
        _ = (request, ctx)
        return _StubRunHandle()


def _init_git_repo(repo_dir: Path) -> None:
    git_bin = shutil.which("git")
    assert git_bin is not None
    repo_dir.mkdir(parents=True, exist_ok=True)
    subprocess.run([git_bin, "init", "-b", "main"], cwd=repo_dir, check=True, capture_output=True)  # noqa: S603
    subprocess.run([git_bin, "config", "user.email", "test@ello.local"], cwd=repo_dir, check=True, capture_output=True)  # noqa: S603
    subprocess.run([git_bin, "config", "user.name", "Ello Test"], cwd=repo_dir, check=True, capture_output=True)  # noqa: S603
    (repo_dir / "README.md").write_text("# demo\n", encoding="utf-8")
    subprocess.run([git_bin, "add", "README.md"], cwd=repo_dir, check=True, capture_output=True)  # noqa: S603
    subprocess.run([git_bin, "commit", "-m", "init"], cwd=repo_dir, check=True, capture_output=True)  # noqa: S603


async def _make_swarm_stack(
    tmp_path: Path,
) -> tuple[Database, GitService, RunScheduler, SwarmService, RunTaskRegistry]:
    db = Database(tmp_path / "home")
    await db.init()
    hub = RealtimeHub()
    git_svc = GitService(db, worktrees_base_dir=tmp_path / "wts")
    journal = SessionJournal(db, DagJsonlSessionStore(tmp_path / "home" / "sessions"))
    task_registry = RunTaskRegistry()
    scheduler = RunScheduler(
        db=db,
        journal=journal,
        runner=_StubRunner(),
        realtime=hub,
        task_registry=task_registry,
    )
    swarm = SwarmService(db=db, scheduler=scheduler, realtime=hub, git_service=git_svc)
    return db, git_svc, scheduler, swarm, task_registry


async def test_complete_task_bypass_blocked_and_work_item_fail_closed(tmp_path: Path) -> None:
    """阻塞项 #1：配置 verification_policy 禁止 complete_task 直通绕过，WorkItem 关单严格 Fail-Closed。"""
    db, git_svc, _scheduler, swarm, task_registry = await _make_swarm_stack(tmp_path)
    try:
        repo_dir = tmp_path / "repo"
        _init_git_repo(repo_dir)
        project = await git_svc.register_project(root_path=str(repo_dir), name="demo")

        bot_repo = BotRepository(db)
        sess_repo = SessionRepository(db)
        coord_bot = await bot_repo.create(handle="lead", display_name="Lead")
        worker_bot = await bot_repo.create(handle="worker", display_name="Worker")
        coord_sess = await sess_repo.create(
            session_kind="project",
            bot_id=coord_bot.id,
            harness_id="native",
            project_id=project.id,
        )

        # 1) 配置了 verification_policy 的任务禁止通过 complete_task 直通 completed
        t1 = await swarm.spawn_task(
            coordinator_session_id=coord_sess.id,
            coordinator_bot_id=coord_bot.id,
            to=f"@{worker_bot.handle}",
            title="Guarded task",
            worktree_mode="new_child",
            verification_policy={"require_clean_git": True, "require_independent_review": True},
            dispatch_run=False,
        )
        with pytest.raises(SwarmInvalidStateError):
            await swarm.complete_task(
                task_id=t1.task.id,
                dispatch_id=t1.dispatch.id,
                caller_session_id=t1.target.session_id,
                caller_bot_id=worker_bot.id,
                caller_dispatch_id=t1.dispatch.id,
            )

        # 2) 同一次 PATCH 同时绑定未完成 swarm_task_id + status="done" 必须被拦截
        item_svc = WorkItemService(db)
        item = await item_svc.create_item(CreateWorkItemInput(owner_bot_id=coord_bot.id, title="Deliverable"))
        with pytest.raises(WorkItemGateFailedError):
            await item_svc.update_item(
                item.id,
                UpdateWorkItemInput(
                    expected_revision=item.revision,
                    swarm_task_id=t1.task.id,
                    status="done",
                ),
            )

        # 3) 即使任务在 DB 中为 completed，但策略要求验证而无 receipt，仍必须 Fail-Closed 拦住
        async with db.uow() as uow:
            task_row = await uow.session.get(SwarmTaskRow, t1.task.id)
            assert task_row is not None
            task_row.status = "completed"
            item_row = await uow.session.get(WorkItemRow, item.id)
            assert item_row is not None
            item_row.swarm_task_id = t1.task.id
            await uow.session.flush()

        with pytest.raises(WorkItemGateFailedError) as exc_no_receipt:
            await item_svc.update_item(item.id, UpdateWorkItemInput(expected_revision=item.revision, status="done"))
        assert "no verification receipt" in str(exc_no_receipt.value)

        # 4) 有 exit_code=0 回执但 require_independent_review=True 且 review_verdict=None，仍必须拦截
        async with db.uow() as uow:
            uow.session.add(
                VerificationReceiptRow(
                    id=generate_id(ID_PREFIX_VERIFICATION_RECEIPT),
                    task_id=t1.task.id,
                    dispatch_id=t1.dispatch.id,
                    head_sha="no-worktree",
                    command="git-clean-check",
                    exit_code=0,
                    stdout_tail="ok",
                    review_verdict=None,
                    verified_at=db.now(),
                )
            )
            await uow.session.flush()

        with pytest.raises(WorkItemGateFailedError) as exc_unreviewed:
            await item_svc.update_item(item.id, UpdateWorkItemInput(expected_revision=item.revision, status="done"))
        assert "independent review approval" in str(exc_unreviewed.value)

        task_registry.begin_draining()
        await asyncio.gather(*task_registry.active_tasks(), return_exceptions=True)
    finally:
        await db.close()


async def test_internal_routes_permissions_and_review_validation(tmp_path: Path) -> None:
    """阻塞项 #2：内部路由禁止 Bot force 绕过、禁止跨项目/他人 Worktree 越权，强校验 swarm/review 四重边界。"""
    db, git_svc, _scheduler, swarm, task_registry = await _make_swarm_stack(tmp_path)
    try:
        repo_a = tmp_path / "repo_a"
        repo_b = tmp_path / "repo_b"
        _init_git_repo(repo_a)
        _init_git_repo(repo_b)
        proj_a = await git_svc.register_project(root_path=str(repo_a), name="proj_a")
        proj_b = await git_svc.register_project(root_path=str(repo_b), name="proj_b")

        bot_repo = BotRepository(db)
        sess_repo = SessionRepository(db)
        lead_bot = await bot_repo.create(handle="lead", display_name="Lead")
        worker_bot = await bot_repo.create(handle="worker", display_name="Worker")
        reviewer_bot = await bot_repo.create(handle="reviewer", display_name="Reviewer")
        intruder_bot = await bot_repo.create(handle="intruder", display_name="Intruder")

        lead_sess = await sess_repo.create(
            session_kind="project", bot_id=lead_bot.id, harness_id="native", project_id=proj_a.id
        )
        intruder_sess = await sess_repo.create(
            session_kind="project", bot_id=intruder_bot.id, harness_id="native", project_id=proj_b.id
        )
        reviewer_sess = await sess_repo.create(
            session_kind="project", bot_id=reviewer_bot.id, harness_id="native", project_id=proj_a.id
        )

        item_svc = WorkItemService(db)
        item = await item_svc.create_item(CreateWorkItemInput(owner_bot_id=lead_bot.id, title="Item A"))

        tokens = RunTokenRegistry()
        lead_token = tokens.issue(
            run_id="run_lead",
            session_id=lead_sess.id,
            bot_id=lead_bot.id,
            project_id=proj_a.id,
        ).token
        intruder_token = tokens.issue(
            run_id="run_intruder",
            session_id=intruder_sess.id,
            bot_id=intruder_bot.id,
            project_id=proj_b.id,
        ).token

        deps = InternalBridgeDependencies(
            token_registry=tokens,
            work_item_service=item_svc,
            git_service=git_svc,
            swarm_port=swarm,
        )
        app = create_internal_bridge_app(deps)

        async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://internal") as client:
            # 1) Bot 端 PATCH /internal/v1/items/{id} 传 force=true 必须被拒绝（422）
            res_force_item = await client.patch(
                f"/internal/v1/items/{item.id}",
                headers={"Authorization": f"Bearer {lead_token}"},
                json={"expected_revision": item.revision, "status": "done", "force": True, "force_reason": "hack"},
            )
            assert res_force_item.status_code == 422

            # 2) Lead 在 proj_a 创建 Worktree
            res_create_wt = await client.post(
                "/internal/v1/worktree/create",
                headers={"Authorization": f"Bearer {lead_token}"},
                json={"branch": "feat/wt-a", "acquire_lease": True},
            )
            assert res_create_wt.status_code == 201
            wt_id = res_create_wt.json()["data"]["worktrees"][0]["id"]

            # 3) Intruder 跨项目列举/创建/释放/移交均返回 403；传 force=true 被 422 拒绝
            res_force_wt = await client.post(
                "/internal/v1/worktree/release",
                headers={"Authorization": f"Bearer {intruder_token}"},
                json={"worktree_id": wt_id, "delete_worktree": True, "force": True},
            )
            assert res_force_wt.status_code == 422

            res_cross_list = await client.get(
                f"/internal/v1/worktree?project_id={proj_a.id}",
                headers={"Authorization": f"Bearer {intruder_token}"},
            )
            assert res_cross_list.status_code == 403

            res_cross_handover = await client.post(
                "/internal/v1/worktree/handover",
                headers={"Authorization": f"Bearer {intruder_token}"},
                json={"worktree_id": wt_id, "target_bot_id": intruder_bot.id},
            )
            assert res_cross_handover.status_code == 403

            # 4) /internal/v1/swarm/review 四重校验（指定 reviewer / 失败回执 / 跨任务回执）
            t1 = await swarm.spawn_task(
                coordinator_session_id=lead_sess.id,
                coordinator_bot_id=lead_bot.id,
                to=f"@{worker_bot.handle}",
                title="Need designated reviewer",
                worktree_mode="new_child",
                verification_policy={
                    "require_clean_git": True,
                    "require_independent_review": True,
                    "reviewer_bot_id": reviewer_bot.id,
                },
                dispatch_run=False,
            )
            sub = await swarm.submit_task(
                task_id=t1.task.id,
                dispatch_id=t1.dispatch.id,
                handoff_payload={"task_id": t1.task.id, "dispatch_id": t1.dispatch.id, "summary": "done"},
                caller_session_id=t1.target.session_id,
                caller_bot_id=worker_bot.id,
                caller_dispatch_id=t1.dispatch.id,
            )
            assert sub["verdict"] == "awaiting_independent_review"
            receipt_id = str(sub["receipt"]["id"])  # type: ignore[index]

            # 非指定 Reviewer（lead_bot）尝试签核必须被 403 拦截
            res_wrong_reviewer = await client.post(
                "/internal/v1/swarm/review",
                headers={"Authorization": f"Bearer {lead_token}"},
                json={"task_id": t1.task.id, "receipt_id": receipt_id, "verdict": "approved"},
            )
            assert res_wrong_reviewer.status_code == 403

            # 伪造一条 exit_code=1 失败回执，即使指定 Reviewer 签核 approved 也必须被 409 拦截
            failed_receipt_id = generate_id(ID_PREFIX_VERIFICATION_RECEIPT)
            async with db.uow() as uow:
                uow.session.add(
                    VerificationReceiptRow(
                        id=failed_receipt_id,
                        task_id=t1.task.id,
                        dispatch_id=t1.dispatch.id,
                        head_sha="abc123",
                        command="pytest",
                        exit_code=1,
                        stdout_tail="failed",
                        verified_at=db.now(),
                    )
                )
                await uow.session.flush()

            reviewer_token = tokens.issue(
                run_id="run_rev",
                session_id=reviewer_sess.id,
                bot_id=reviewer_bot.id,
                project_id=proj_a.id,
                swarm_id=t1.task.swarm_id,
            ).token
            res_approve_failed = await client.post(
                "/internal/v1/swarm/review",
                headers={"Authorization": f"Bearer {reviewer_token}"},
                json={"task_id": t1.task.id, "receipt_id": failed_receipt_id, "verdict": "approved"},
            )
            assert res_approve_failed.status_code == 409

            # 指定 Reviewer 签核正确且 exit_code=0 的回执 → 200 通过
            res_ok = await client.post(
                "/internal/v1/swarm/review",
                headers={"Authorization": f"Bearer {reviewer_token}"},
                json={"task_id": t1.task.id, "receipt_id": receipt_id, "verdict": "approved", "notes": "ok"},
            )
            assert res_ok.status_code == 200
            assert res_ok.json()["data"]["verdict"] == "verified_completed"

        task_registry.begin_draining()
        await asyncio.gather(*task_registry.active_tasks(), return_exceptions=True)
    finally:
        await db.close()


async def test_startup_recovery_no_silent_drop_and_dep_guard_and_resume_context(tmp_path: Path) -> None:
    """阻塞项 #3：未注入投递回调绝不吞邮件，不误唤醒 pending 依赖任务，resume_session 透传 swarm_id/dispatch_id。"""
    db, git_svc, scheduler, swarm, task_registry = await _make_swarm_stack(tmp_path)
    try:
        repo_dir = tmp_path / "repo"
        _init_git_repo(repo_dir)
        project = await git_svc.register_project(root_path=str(repo_dir), name="demo")

        bot_repo = BotRepository(db)
        sess_repo = SessionRepository(db)
        lead_bot = await bot_repo.create(handle="lead", display_name="Lead")
        worker_bot = await bot_repo.create(handle="worker", display_name="Worker")
        lead_sess = await sess_repo.create(
            session_kind="project", bot_id=lead_bot.id, harness_id="native", project_id=project.id
        )

        # T1(running) 与依赖 T1 的 T2(pending)
        t1 = await swarm.spawn_task(
            coordinator_session_id=lead_sess.id,
            coordinator_bot_id=lead_bot.id,
            to=f"@{worker_bot.handle}",
            title="Upstream T1",
            worktree_mode="new_child",
            dispatch_run=False,
        )
        t2 = await swarm.spawn_task(
            coordinator_session_id=lead_sess.id,
            coordinator_bot_id=lead_bot.id,
            swarm_id=t1.task.swarm_id,
            to=f"@{worker_bot.handle}",
            title="Downstream T2",
            depends_on_task_ids=(t1.task.id,),
            worktree_mode="new_child",
            dispatch_run=False,
        )
        assert t2.task.status == "pending"

        # 写入一条 pending 邮件
        msg_id = generate_id(ID_PREFIX_BOT_MESSAGE)
        async with db.uow() as uow:
            uow.session.add(
                BotMessageRow(
                    id=msg_id,
                    swarm_id=t1.task.swarm_id,
                    from_session_id=lead_sess.id,
                    from_bot_id=lead_bot.id,
                    to_session_id=t1.target.session_id,
                    to_bot_id=worker_bot.id,
                    kind="status",
                    payload_json='{"text":"ping"}',
                    status="pending",
                    created_at=db.now(),
                )
            )
            await uow.session.flush()

        # 1) recover_on_startup 未传 deliver_pending_message 时绝不能将 pending 邮件误标 delivered
        resumed_sids: list[str] = []

        async def _fake_resume(sid: str) -> RunRow:
            resumed_sids.append(sid)
            return await RunRepository(db).create(
                session_id=sid,
                bot_id=worker_bot.id,
                harness_id="native",
                trigger_kind="delegation",
                status="completed",
            )

        def _noop_publish(session_id: str, harness: HarnessId, run_id: str, run_status: str) -> None:
            _ = (session_id, harness, run_id, run_status)

        rec = RunRecoveryService(
            db=db,
            journal=scheduler.journal,
            run_repo=RunRepository(db),
            publish_run_state=_noop_publish,
        )
        report = await rec.recover_on_startup(resume_session=_fake_resume, deliver_pending_message=None)
        assert msg_id not in report.redelivered_message_ids
        assert t1.target.session_id in resumed_sids
        assert t2.target.session_id not in resumed_sids  # pending 下游绝不能被抢跑

        async with db.read_session() as session:
            msg_after = await session.get(BotMessageRow, msg_id)
            assert msg_after is not None and msg_after.status == "pending"

        # 2) resume_session 续跑活跃 dispatch 时必须恢复 trigger_kind="delegation"、swarm_id、dispatch_id
        await RunRepository(db).create(
            session_id=t1.target.session_id,
            bot_id=worker_bot.id,
            harness_id="native",
            trigger_kind="delegation",
            status="interrupted",
            swarm_id=t1.task.swarm_id,
            dispatch_id=t1.dispatch.id,
        )
        resumed_run = await scheduler.resume_session(t1.target.session_id)
        assert resumed_run.trigger_kind == "delegation"
        assert resumed_run.swarm_id == t1.task.swarm_id
        assert resumed_run.dispatch_id == t1.dispatch.id

        task_registry.begin_draining()
        await asyncio.gather(*task_registry.active_tasks(), return_exceptions=True)
    finally:
        await db.close()


async def test_verifier_three_rejections_circuit_broken_and_fail_closed_errors(tmp_path: Path) -> None:
    """阻塞项 #4：连续 3 次打回触发 circuit_broken 并释放租约；verifier 遇缺失目录/非法命令 Fail-Closed 不抛 500。"""
    db, git_svc, _scheduler, swarm, task_registry = await _make_swarm_stack(tmp_path)
    try:
        repo_dir = tmp_path / "repo"
        _init_git_repo(repo_dir)
        project = await git_svc.register_project(root_path=str(repo_dir), name="demo")

        bot_repo = BotRepository(db)
        sess_repo = SessionRepository(db)
        lead_bot = await bot_repo.create(handle="lead", display_name="Lead")
        worker_bot = await bot_repo.create(handle="worker", display_name="Worker")
        lead_sess = await sess_repo.create(
            session_kind="project", bot_id=lead_bot.id, harness_id="native", project_id=project.id
        )

        # 1) 连续 3 次门禁失败 → 第 3 次触发 circuit_broken 并释放排他租约
        t1 = await swarm.spawn_task(
            coordinator_session_id=lead_sess.id,
            coordinator_bot_id=lead_bot.id,
            to=f"@{worker_bot.handle}",
            title="Always fail task",
            worktree_mode="new_child",
            verification_policy={"command": "python3 -c 'import sys; sys.exit(1)'", "require_clean_git": True},
            max_attempts=3,
            dispatch_run=False,
        )
        assert t1.task.worktree_id is not None

        curr_dispatch_id = t1.dispatch.id
        curr_session_id = t1.target.session_id
        for attempt_idx in (1, 2):
            res = await swarm.submit_task(
                task_id=t1.task.id,
                dispatch_id=curr_dispatch_id,
                handoff_payload={
                    "task_id": t1.task.id,
                    "dispatch_id": curr_dispatch_id,
                    "summary": f"try {attempt_idx}",
                },
                caller_session_id=curr_session_id,
                caller_bot_id=worker_bot.id,
                caller_dispatch_id=curr_dispatch_id,
            )
            assert res["verdict"] == "rework_dispatched"
            curr_dispatch_id = str(res["dispatch"]["id"])  # type: ignore[index]
            curr_session_id = str(res["dispatch"]["session_id"])  # type: ignore[index]

        res_third = await swarm.submit_task(
            task_id=t1.task.id,
            dispatch_id=curr_dispatch_id,
            handoff_payload={"task_id": t1.task.id, "dispatch_id": curr_dispatch_id, "summary": "try 3"},
            caller_session_id=curr_session_id,
            caller_bot_id=worker_bot.id,
            caller_dispatch_id=curr_dispatch_id,
        )
        assert res_third["verdict"] == "circuit_broken"
        assert res_third["task"]["status"] == "failed"  # type: ignore[index]
        assert await git_svc.get_worktree_lease(t1.task.worktree_id) is None

        # 2) verifier.py Fail-Closed：缺失目录、非法引号、不存在的可执行文件均签发失败回执而非抛 500
        gate = SwarmVerifierGate(db)
        missing_dir = tmp_path / "does-not-exist"
        r_missing, ok_missing = await gate.run_deterministic_gate(
            task_id=t1.task.id,
            dispatch_id=curr_dispatch_id,
            worktree_path=missing_dir,
            policy=VerificationPolicy(command=None, require_clean_git=True),
        )
        assert not ok_missing and r_missing.exit_code == 1

        r_syntax, ok_syntax = await gate.run_deterministic_gate(
            task_id=t1.task.id,
            dispatch_id=curr_dispatch_id,
            worktree_path=repo_dir,
            policy=VerificationPolicy(command="python3 -c 'unterminated", require_clean_git=True),
        )
        assert not ok_syntax and r_syntax.exit_code == 1

        r_not_found, ok_not_found = await gate.run_deterministic_gate(
            task_id=t1.task.id,
            dispatch_id=curr_dispatch_id,
            worktree_path=repo_dir,
            policy=VerificationPolicy(command="nonexistent_binary_xyz_12345", require_clean_git=True),
        )
        assert not ok_not_found and r_not_found.exit_code == 127

        task_registry.begin_draining()
        await asyncio.gather(*task_registry.active_tasks(), return_exceptions=True)
    finally:
        await db.close()


async def test_rate_limit_finite_backoff_and_work_item_recovery(tmp_path: Path) -> None:
    """阻塞项 #5：429 退避计数跨 Run 继承并触发 3 次上限，到期续跑时 WorkItem 自动从 waiting 切回 in_progress。"""
    db, _git_svc, scheduler, _swarm, task_registry = await _make_swarm_stack(tmp_path)
    try:
        bot = await BotRepository(db).create(handle="worker", display_name="Worker")
        sess = await SessionRepository(db).create(session_kind="delegation", bot_id=bot.id, harness_id="native")
        item_svc = WorkItemService(db)
        item = await item_svc.create_item(
            CreateWorkItemInput(
                owner_bot_id=bot.id, session_id=sess.id, title="Rate-limited work", status="in_progress"
            )
        )

        run_repo = RunRepository(db)
        executor: RunExecutor = scheduler._executor  # type: ignore[attr-defined]  # 白盒验证限流跨 Run 计数

        # 连续 3 次 429 限流，每次新建 RunRow，计数必须严格 1 -> 2 -> 3，第 4 次被上限拦截返回 False
        for expected_retry in range(1, MAX_RATE_LIMIT_RETRIES + 1):
            run_row = await run_repo.create(
                session_id=sess.id,
                bot_id=bot.id,
                harness_id="native",
                trigger_kind="user",
                status="running",
            )
            active = ActiveRun(
                run_id=run_row.id,
                session_id=sess.id,
                bot_id=bot.id,
                harness_id="native",
                priority=100,
                is_background=False,
                expected_head_node_id=None,
                initial_harness_ref_stale=False,
                initial_rewind_id=None,
                track_consistency=False,
            )
            deferred = await executor._defer_rate_limited_run(  # type: ignore[attr-defined]
                active,
                inputs=(RunInputItem(input_id=f"inp_{expected_retry}", text="continue"),),
                error_code="C1003",
                error_message="429 Too Many Requests",
            )
            assert deferred is True
            async with db.read_session() as session:
                refreshed_run = await session.get(RunRow, run_row.id)
                assert refreshed_run is not None and refreshed_run.infra_retry_count == expected_retry
                refreshed_item = await session.get(WorkItemRow, item.id)
                assert refreshed_item is not None and refreshed_item.status == "waiting"

        # 第 4 次限流：已达上限 MAX_RATE_LIMIT_RETRIES=3，必须返回 False 终止循环
        fourth_run = await run_repo.create(
            session_id=sess.id,
            bot_id=bot.id,
            harness_id="native",
            trigger_kind="user",
            status="running",
        )
        fourth_active = ActiveRun(
            run_id=fourth_run.id,
            session_id=sess.id,
            bot_id=bot.id,
            harness_id="native",
            priority=100,
            is_background=False,
            expected_head_node_id=None,
            initial_harness_ref_stale=False,
            initial_rewind_id=None,
            track_consistency=False,
        )
        assert (
            await executor._defer_rate_limited_run(  # type: ignore[attr-defined]
                fourth_active,
                inputs=(RunInputItem(input_id="inp_4", text="continue"),),
                error_code="C1003",
                error_message="429 Too Many Requests",
            )
            is False
        )

        # 模拟队列到期续跑：_restore_rate_limited_session_state 应将 WorkItem 恢复为 in_progress 并继承计数
        scheduler.cancel_pending_timers()
        async with db.uow() as uow:
            q_items = list(
                (
                    await uow.session.execute(
                        RunQueueItemRow.__table__.select().where(RunQueueItemRow.session_id == sess.id)
                    )
                ).all()
            )
            assert len(q_items) == MAX_RATE_LIMIT_RETRIES

        inherited = await scheduler._spawner._restore_rate_limited_session_state(sess.id)  # type: ignore[attr-defined]
        assert inherited >= 0
        async with db.read_session() as session:
            restored_item = await session.get(WorkItemRow, item.id)
            assert restored_item is not None
            assert restored_item.status == "in_progress"
            assert restored_item.waiting_note is None

        task_registry.begin_draining()
        await asyncio.gather(*task_registry.active_tasks(), return_exceptions=True)
    finally:
        await db.close()


async def test_telemetry_v1_harness_usage_keys_and_git_sha(tmp_path: Path) -> None:
    """阻塞项 #6：telemetry.v1 正确聚合 HarnessUsage 标准字段（prompt_tokens 等）产出真实非零指标。"""
    db = Database(tmp_path / "home")
    await db.init()
    try:
        bot_repo = BotRepository(db)
        sess_repo = SessionRepository(db)
        lead_bot = await bot_repo.create(handle="lead", display_name="Lead")
        worker_bot = await bot_repo.create(handle="worker", display_name="Worker")
        lead_sess = await sess_repo.create(session_kind="project", bot_id=lead_bot.id, harness_id="native")
        worker_sess = await sess_repo.create(session_kind="delegation", bot_id=worker_bot.id, harness_id="native")

        swarm_id = "swarm_usage_test"
        now = db.now()
        async with db.uow() as uow:
            uow.session.add(
                SwarmTaskRow(
                    id=generate_id(ID_PREFIX_SWARM_TASK),
                    swarm_id=swarm_id,
                    coordinator_session_id=lead_sess.id,
                    origin_bot_id=lead_bot.id,
                    title="Token accounting task",
                    status="completed",
                    assigned_bot_id=worker_bot.id,
                    assigned_session_id=worker_sess.id,
                    created_at=now,
                    updated_at=now,
                )
            )
            # 按 HarnessUsage 真实落盘字段写入 usage_json
            coord_usage = HarnessUsage(
                prompt_tokens=1200,
                completion_tokens=300,
                cache_read_tokens=800,
                cache_write_tokens=100,
            )
            worker_usage = HarnessUsage(
                prompt_tokens=2500,
                completion_tokens=600,
                cache_read_tokens=1500,
                cache_write_tokens=200,
                reasoning_tokens=150,
            )
            uow.session.add(
                RunRow(
                    id=generate_id(ID_PREFIX_RUN),
                    session_id=lead_sess.id,
                    bot_id=lead_bot.id,
                    harness_id="native",
                    status="completed",
                    trigger_kind="user",
                    swarm_id=swarm_id,
                    usage_json=coord_usage.model_dump_json(),
                    cost_usd_est=0.05,
                    created_at=now,
                )
            )
            uow.session.add(
                RunRow(
                    id=generate_id(ID_PREFIX_RUN),
                    session_id=worker_sess.id,
                    bot_id=worker_bot.id,
                    harness_id="native",
                    status="completed",
                    trigger_kind="delegation",
                    swarm_id=swarm_id,
                    usage_json=worker_usage.model_dump_json(),
                    cost_usd_est=0.12,
                    created_at=now,
                )
            )
            await uow.session.flush()

        tel_svc = SwarmTelemetryService(db)
        summary = await tel_svc.compute_and_persist_summary(swarm_id)
        assert summary.total_tokens == (1200 + 800 + 100 + 300) + (2500 + 1500 + 200 + 600 + 150)
        assert summary.coordinator_tokens == 2400
        assert summary.coordinator_peak_context_tokens == 2100
        assert summary.worker_peak_context_tokens == 4200
        assert summary.cache_hit_ratio > 0.3
        assert summary.cost_usd_est == pytest.approx(0.17)
        git_sha = await resolve_server_git_sha_async()
        assert git_sha and git_sha != "unknown"
    finally:
        await db.close()


async def test_four_parallel_new_child_worktrees_nested_depth_and_shared_readonly_leases(tmp_path: Path) -> None:
    """阻塞项 #7：4 Worker 并发 new_child 零冲突、嵌套深度超过 4 层硬拦截、shared_readonly 多只读持有者。"""
    db, git_svc, _scheduler, swarm, task_registry = await _make_swarm_stack(tmp_path)
    try:
        repo_dir = tmp_path / "repo"
        _init_git_repo(repo_dir)
        project = await git_svc.register_project(root_path=str(repo_dir), name="demo")

        bot_repo = BotRepository(db)
        sess_repo = SessionRepository(db)
        lead_bot = await bot_repo.create(handle="lead", display_name="Lead")
        worker_bot = await bot_repo.create(handle="worker", display_name="Worker")
        lead_sess = await sess_repo.create(
            session_kind="project", bot_id=lead_bot.id, harness_id="native", project_id=project.id
        )

        # 1) 4 Worker 并发 new_child 建子 Worktree，零 .git/index.lock 冲突
        results = await asyncio.gather(
            *[
                swarm.spawn_task(
                    coordinator_session_id=lead_sess.id,
                    coordinator_bot_id=lead_bot.id,
                    to=f"@{worker_bot.handle}",
                    title=f"Parallel task {idx}",
                    worktree_mode="new_child",
                    dispatch_run=False,
                )
                for idx in range(4)
            ]
        )
        wt_ids = {r.task.worktree_id for r in results}
        assert len(wt_ids) == 4 and None not in wt_ids

        # 2) 嵌套深度逐层自动递增：1 -> 2 -> 3 -> 4，第 5 层被硬拦截
        ro_wt = (await git_svc.create_worktree(project.id, branch="feat/depth-ro"))[0]
        curr_sess = results[0].target.session_id  # depth=1
        for expected_depth in (2, 3, 4):
            child = await swarm.spawn_task(
                coordinator_session_id=curr_sess,
                coordinator_bot_id=worker_bot.id,
                swarm_id=results[0].task.swarm_id,
                to=f"@{worker_bot.handle}",
                title=f"Nested depth {expected_depth}",
                worktree_mode="existing_shared_readonly",
                worktree_id=ro_wt.id,
                dispatch_run=False,
            )
            async with db.read_session() as session:
                row = await session.get(SwarmTaskRow, child.task.id)
                assert row is not None and row.depth == expected_depth
            curr_sess = child.target.session_id

        with pytest.raises(SwarmScopeError):
            await swarm.spawn_task(
                coordinator_session_id=curr_sess,
                coordinator_bot_id=worker_bot.id,
                swarm_id=results[0].task.swarm_id,
                to=f"@{worker_bot.handle}",
                title="Nested depth 5 forbidden",
                worktree_mode="existing_shared_readonly",
                worktree_id=ro_wt.id,
                dispatch_run=False,
            )

        # 3) shared_readonly 多持有者并发申请与独立释放
        wt_info = (await git_svc.create_worktree(project.id, branch="feat/shared-ro"))[0]
        await git_svc.acquire_worktree_lease(wt_info.id, holder_session_id=lead_sess.id, mode="shared_readonly")
        await git_svc.acquire_worktree_lease(
            wt_info.id, holder_session_id=results[0].target.session_id, mode="shared_readonly"
        )
        assert len(await git_svc.list_worktree_leases(wt_info.id)) == 2

        # 存在只读租约时申请排他写租约必报 409
        with pytest.raises(WorkspaceConflictError):
            await git_svc.acquire_worktree_lease(
                wt_info.id, holder_session_id=results[1].target.session_id, mode="exclusive"
            )

        # 释放持有者 1 不影响持有者 2
        assert await git_svc.release_worktree_lease(wt_info.id, holder_session_id=lead_sess.id) is True
        remaining = await git_svc.list_worktree_leases(wt_info.id)
        assert len(remaining) == 1 and remaining[0].holder_session_id == results[0].target.session_id

        # 释放持有者 2 后彻底清空
        assert await git_svc.release_worktree_lease(wt_info.id, holder_session_id=results[0].target.session_id) is True
        assert await git_svc.list_worktree_leases(wt_info.id) == []

        task_registry.begin_draining()
        await asyncio.gather(*task_registry.active_tasks(), return_exceptions=True)
    finally:
        await db.close()


def test_items_and_worktree_cli_e2e_with_urlencode(monkeypatch: pytest.MonkeyPatch) -> None:
    """阻塞项 #8：ello items / ello worktree CLI 端到端参数编码与路由调用验证。"""
    recorded: list[tuple[str, str, Any]] = []

    class _FakeBridgeClient:
        def request(self, method: str, path: str, payload: Any = None) -> dict[str, Any]:
            recorded.append((method, path, payload))
            if method == "GET" and path.startswith("/internal/v1/items/"):
                return {"item": {"id": "witem_1", "revision": 3}}
            return {"ok": True, "path": path}

        def post_json(self, path: str, payload: Any) -> dict[str, Any]:
            recorded.append(("POST", path, payload))
            return {"ok": True, "path": path}

    monkeypatch.setattr("ello.cli.items_cli.InternalBridgeClient.from_env", lambda: _FakeBridgeClient())
    monkeypatch.setattr("ello.cli.worktree_cli.InternalBridgeClient.from_env", lambda: _FakeBridgeClient())

    runner = CliRunner()

    # items list 含特殊字符 & 空格 中文 必须被安全 urlencode
    res_list = runner.invoke(items_app, ["list", "--q", "a&b 中文", "--status", "in_progress"])
    assert res_list.exit_code == 0, res_list.output
    assert "q=a%26b+%E4%B8%AD%E6%96%87" in recorded[-1][1]

    # items done 自动查询 revision 并 PATCH status=done（不含 force）
    res_done = runner.invoke(items_app, ["done", "witem_1"])
    assert res_done.exit_code == 0, res_done.output
    assert recorded[-1] == ("PATCH", "/internal/v1/items/witem_1", {"expected_revision": 3, "status": "done"})

    # worktree list 含特殊 project_id 被安全 urlencode
    res_wt_list = runner.invoke(worktree_app, ["list", "--project", "proj&1"])
    assert res_wt_list.exit_code == 0, res_wt_list.output
    assert "project_id=proj%261" in recorded[-1][1]

    # worktree handover 使用正确的 switch_on_next_turn 枚举
    res_wt_handover = runner.invoke(
        worktree_app,
        ["handover", "wt_1", "--to", "bot_2", "--harness-policy", "switch_on_next_turn"],
    )
    assert res_wt_handover.exit_code == 0, res_wt_handover.output
    assert recorded[-1][1] == "/internal/v1/worktree/handover"
    assert json.loads(res_wt_handover.output)["ok"] is True


async def test_reverse_work_item_closing_gate_on_spawn_with_work_item_id(tmp_path: Path) -> None:
    """W1-E2 追补回归：先建 WorkItem 再 spawn_task(work_item_id=...)，反向全集关单门禁严防绕过。"""
    db, git_svc, _scheduler, swarm, task_registry = await _make_swarm_stack(tmp_path)
    try:
        repo_dir = tmp_path / "repo"
        _init_git_repo(repo_dir)
        project = await git_svc.register_project(root_path=str(repo_dir), name="demo")

        bot_repo = BotRepository(db)
        sess_repo = SessionRepository(db)
        lead_bot = await bot_repo.create(handle="lead", display_name="Lead")
        worker_bot = await bot_repo.create(handle="worker", display_name="Worker")
        reviewer_bot = await bot_repo.create(handle="reviewer", display_name="Reviewer")
        lead_sess = await sess_repo.create(
            session_kind="project", bot_id=lead_bot.id, harness_id="native", project_id=project.id
        )

        # 1) 先建 WorkItem（不预设 swarm_task_id）
        item_svc = WorkItemService(db)
        item = await item_svc.create_item(
            CreateWorkItemInput(owner_bot_id=lead_bot.id, project_id=project.id, title="Feature via reverse spawn")
        )
        assert item.swarm_task_id is None

        tokens = RunTokenRegistry()
        lead_token = tokens.issue(
            run_id="run_lead_rev",
            session_id=lead_sess.id,
            bot_id=lead_bot.id,
            project_id=project.id,
        ).token
        app = create_internal_bridge_app(
            InternalBridgeDependencies(
                token_registry=tokens,
                work_item_service=item_svc,
                git_service=git_svc,
                swarm_port=swarm,
            )
        )

        # 2) 再通过 swarm.spawn_task 传入 work_item_id + require_independent_review=True
        t1 = await swarm.spawn_task(
            coordinator_session_id=lead_sess.id,
            coordinator_bot_id=lead_bot.id,
            to=f"@{worker_bot.handle}",
            title="Subtask 1",
            worktree_mode="new_child",
            work_item_id=item.id,
            verification_policy={"require_clean_git": True, "require_independent_review": True},
            dispatch_run=False,
        )
        # create_task_with_dispatch 应自动回填空的 WorkItemRow.swarm_task_id
        refreshed = await item_svc.get_item(item.id)
        assert refreshed.swarm_task_id == t1.task.id

        # 再派发第 2 个关联同一 work_item_id 的任务，并故意清空 WorkItemRow.swarm_task_id 测试纯反向反查路径
        t2 = await swarm.spawn_task(
            coordinator_session_id=lead_sess.id,
            coordinator_bot_id=lead_bot.id,
            swarm_id=t1.task.swarm_id,
            to=f"@{worker_bot.handle}",
            title="Subtask 2",
            worktree_mode="new_child",
            work_item_id=item.id,
            verification_policy={"require_clean_git": True, "require_independent_review": True},
            dispatch_run=False,
        )
        async with db.uow() as uow:
            item_row = await uow.session.get(WorkItemRow, item.id)
            assert item_row is not None
            item_row.swarm_task_id = None
            await uow.session.flush()

        async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://internal") as client:
            # 3) 任务处于 running 阶段：控制面 Service 与内部路由关单均必返 409 WORK_ITEM_GATE_FAILED
            with pytest.raises(WorkItemGateFailedError) as exc_running:
                await item_svc.update_item(item.id, UpdateWorkItemInput(expected_revision=item.revision, status="done"))
            assert exc_running.value.http_status == 409
            res_running = await client.patch(
                f"/internal/v1/items/{item.id}",
                headers={"Authorization": f"Bearer {lead_token}"},
                json={"expected_revision": item.revision, "status": "done"},
            )
            assert res_running.status_code == 409
            assert res_running.json()["error_code"] == "WORK_ITEM_GATE_FAILED"

            # 4) T1 提交进入 awaiting_verification（独立审查尚未通过）：关单仍必返 409
            sub1 = await swarm.submit_task(
                task_id=t1.task.id,
                dispatch_id=t1.dispatch.id,
                handoff_payload={"task_id": t1.task.id, "dispatch_id": t1.dispatch.id, "summary": "t1 ready"},
                caller_session_id=t1.target.session_id,
                caller_bot_id=worker_bot.id,
                caller_dispatch_id=t1.dispatch.id,
            )
            assert sub1["verdict"] == "awaiting_independent_review"
            receipt1_id = str(sub1["receipt"]["id"])  # type: ignore[index]

            res_awaiting = await client.patch(
                f"/internal/v1/items/{item.id}",
                headers={"Authorization": f"Bearer {lead_token}"},
                json={"expected_revision": item.revision, "status": "done"},
            )
            assert res_awaiting.status_code == 409

            # 5) 仅 T1 通过独立审查，T2 仍未完成：反向全集校验仍必返 409
            rev1 = await swarm.review_task(
                task_id=t1.task.id,
                receipt_id=receipt1_id,
                reviewer_bot_id=reviewer_bot.id,
                verdict="approved",
                notes="T1 LGTM",
            )
            assert rev1["verdict"] == "verified_completed"
            res_partial = await client.patch(
                f"/internal/v1/items/{item.id}",
                headers={"Authorization": f"Bearer {lead_token}"},
                json={"expected_revision": item.revision, "status": "done"},
            )
            assert res_partial.status_code == 409

            # 6) T2 提交并由独立 Reviewer 批准后，关单返回 200 done
            sub2 = await swarm.submit_task(
                task_id=t2.task.id,
                dispatch_id=t2.dispatch.id,
                handoff_payload={"task_id": t2.task.id, "dispatch_id": t2.dispatch.id, "summary": "t2 ready"},
                caller_session_id=t2.target.session_id,
                caller_bot_id=worker_bot.id,
                caller_dispatch_id=t2.dispatch.id,
            )
            assert sub2["verdict"] == "awaiting_independent_review"
            receipt2_id = str(sub2["receipt"]["id"])  # type: ignore[index]
            rev2 = await swarm.review_task(
                task_id=t2.task.id,
                receipt_id=receipt2_id,
                reviewer_bot_id=reviewer_bot.id,
                verdict="approved",
                notes="T2 LGTM",
            )
            assert rev2["verdict"] == "verified_completed"

            res_done = await client.patch(
                f"/internal/v1/items/{item.id}",
                headers={"Authorization": f"Bearer {lead_token}"},
                json={"expected_revision": item.revision, "status": "done"},
            )
            assert res_done.status_code == 200
            assert res_done.json()["status"] == "done"

        task_registry.begin_draining()
        await asyncio.gather(*task_registry.active_tasks(), return_exceptions=True)
    finally:
        await db.close()


async def test_block_worker_self_cancel_unbind_and_all_cancelled_done_poc(tmp_path: Path) -> None:
    """三轮对抗审计 PoC 1 & PoC 2 回归：禁 Worker 自取消、禁内部 Bot 解绑 swarm_task_id、禁全 cancelled 伪标 done。"""
    db, git_svc, _scheduler, swarm, task_registry = await _make_swarm_stack(tmp_path)
    try:
        repo_dir = tmp_path / "repo"
        _init_git_repo(repo_dir)
        project = await git_svc.register_project(root_path=str(repo_dir), name="demo")

        bot_repo = BotRepository(db)
        sess_repo = SessionRepository(db)
        lead_bot = await bot_repo.create(handle="lead", display_name="Lead")
        worker_bot = await bot_repo.create(handle="worker", display_name="Worker")
        reviewer_bot = await bot_repo.create(handle="reviewer", display_name="Reviewer")
        lead_sess = await sess_repo.create(
            session_kind="project", bot_id=lead_bot.id, harness_id="native", project_id=project.id
        )

        item_svc = WorkItemService(db)
        item1 = await item_svc.create_item(
            CreateWorkItemInput(owner_bot_id=lead_bot.id, project_id=project.id, title="PoC1 Item")
        )
        t_poc1 = await swarm.spawn_task(
            coordinator_session_id=lead_sess.id,
            coordinator_bot_id=lead_bot.id,
            to=f"@{worker_bot.handle}",
            title="PoC1 Task",
            worktree_mode="new_child",
            work_item_id=item1.id,
            verification_policy={"require_clean_git": True, "require_independent_review": True},
            dispatch_run=False,
        )

        tokens = RunTokenRegistry()
        lead_token = tokens.issue(
            run_id="run_lead_poc",
            session_id=lead_sess.id,
            bot_id=lead_bot.id,
            project_id=project.id,
            swarm_id=t_poc1.task.swarm_id,
        ).token
        worker_token = tokens.issue(
            run_id="run_worker_poc1",
            session_id=t_poc1.target.session_id,
            bot_id=worker_bot.id,
            project_id=project.id,
            swarm_id=t_poc1.task.swarm_id,
            dispatch_id=t_poc1.dispatch.id,
        ).token
        app = create_internal_bridge_app(
            InternalBridgeDependencies(
                token_registry=tokens,
                work_item_service=item_svc,
                git_service=git_svc,
                swarm_port=swarm,
            )
        )

        async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://internal") as client:
            # PoC 1a: Worker 通过 /internal/v1/swarm/complete {"status": "cancelled"} 自取消必被 422 拒收
            res_self_cancel = await client.post(
                "/internal/v1/swarm/complete",
                headers={"Authorization": f"Bearer {worker_token}"},
                json={"task_id": t_poc1.task.id, "dispatch_id": t_poc1.dispatch.id, "status": "cancelled"},
            )
            assert res_self_cancel.status_code == 422

            # PoC 1b: 即使绕过 HTTP Schema 直接调 SwarmService.update_progress(status="cancelled") 也必抛 403
            with pytest.raises(SwarmScopeError):
                await swarm.update_progress(
                    task_id=t_poc1.task.id,
                    dispatch_id=t_poc1.dispatch.id,
                    status="cancelled",
                    caller_session_id=t_poc1.target.session_id,
                    caller_bot_id=worker_bot.id,
                    caller_dispatch_id=t_poc1.dispatch.id,
                )

            # PoC 1c: 内部 Bot 企图传 swarm_task_id=null 清空解绑必被 403 WORK_ITEM_SCOPE_FORBIDDEN 拦下
            res_unbind = await client.patch(
                f"/internal/v1/items/{item1.id}",
                headers={"Authorization": f"Bearer {lead_token}"},
                json={"expected_revision": item1.revision, "swarm_task_id": None, "status": "done"},
            )
            assert res_unbind.status_code == 403
            assert res_unbind.json()["error_code"] == "WORK_ITEM_SCOPE_FORBIDDEN"

            # PoC 1d: 即使关联任务全部被管理员置为 cancelled，工作项仍禁止伪标 done（必返 409）
            async with db.uow() as uow:
                row_t = await uow.session.get(SwarmTaskRow, t_poc1.task.id)
                assert row_t is not None
                row_t.status = "cancelled"
                await uow.session.flush()

            res_all_cancelled = await client.patch(
                f"/internal/v1/items/{item1.id}",
                headers={"Authorization": f"Bearer {lead_token}"},
                json={"expected_revision": item1.revision, "status": "done"},
            )
            assert res_all_cancelled.status_code == 409
            assert res_all_cancelled.json()["error_code"] == "WORK_ITEM_GATE_FAILED"

            # PoC 2: 双任务 Ta 过审 completed，Tb 的 Worker 企图自取消后把 WorkItem 置 done 必被拦下
            item2 = await item_svc.create_item(
                CreateWorkItemInput(owner_bot_id=lead_bot.id, project_id=project.id, title="PoC2 Dual Task Item")
            )
            ta = await swarm.spawn_task(
                coordinator_session_id=lead_sess.id,
                coordinator_bot_id=lead_bot.id,
                swarm_id=t_poc1.task.swarm_id,
                to=f"@{worker_bot.handle}",
                title="PoC2 Ta",
                worktree_mode="new_child",
                work_item_id=item2.id,
                verification_policy={"require_clean_git": True, "require_independent_review": True},
                dispatch_run=False,
            )
            tb = await swarm.spawn_task(
                coordinator_session_id=lead_sess.id,
                coordinator_bot_id=lead_bot.id,
                swarm_id=t_poc1.task.swarm_id,
                to=f"@{worker_bot.handle}",
                title="PoC2 Tb",
                worktree_mode="new_child",
                work_item_id=item2.id,
                verification_policy={"require_clean_git": True, "require_independent_review": True},
                dispatch_run=False,
            )
            sub_a = await swarm.submit_task(
                task_id=ta.task.id,
                dispatch_id=ta.dispatch.id,
                handoff_payload={"task_id": ta.task.id, "dispatch_id": ta.dispatch.id, "summary": "Ta done"},
                caller_session_id=ta.target.session_id,
                caller_bot_id=worker_bot.id,
                caller_dispatch_id=ta.dispatch.id,
            )
            await swarm.review_task(
                task_id=ta.task.id,
                receipt_id=str(sub_a["receipt"]["id"]),  # type: ignore[index]
                reviewer_bot_id=reviewer_bot.id,
                verdict="approved",
                notes="Ta approved",
            )
            tb_token = tokens.issue(
                run_id="run_worker_tb",
                session_id=tb.target.session_id,
                bot_id=worker_bot.id,
                project_id=project.id,
                swarm_id=tb.task.swarm_id,
                dispatch_id=tb.dispatch.id,
            ).token
            res_tb_cancel = await client.post(
                "/internal/v1/swarm/complete",
                headers={"Authorization": f"Bearer {tb_token}"},
                json={"task_id": tb.task.id, "dispatch_id": tb.dispatch.id, "status": "cancelled"},
            )
            assert res_tb_cancel.status_code == 422

            res_item2_done = await client.patch(
                f"/internal/v1/items/{item2.id}",
                headers={"Authorization": f"Bearer {lead_token}"},
                json={"expected_revision": item2.revision, "status": "done"},
            )
            assert res_item2_done.status_code == 409
            assert res_item2_done.json()["error_code"] == "WORK_ITEM_GATE_FAILED"

        task_registry.begin_draining()
        await asyncio.gather(*task_registry.active_tasks(), return_exceptions=True)
    finally:
        await db.close()
