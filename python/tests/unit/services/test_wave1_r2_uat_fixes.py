# pyright: strict
"""Wave 1 R2 UAT 4 项修复回归单测：跨 Bot 工作项归属/作用域、队列 source_kind、Swarm/Mail meta.event。"""

from __future__ import annotations

import json
from pathlib import Path
from types import SimpleNamespace
from typing import Any

import pytest
from httpx import ASGITransport, AsyncClient

from ello.api.internal import (
    InternalBridgeDependencies,
    RunTokenRegistry,
    create_internal_bridge_app,
)
from ello.core.database import Database
from ello.core.lifespan import RunTaskRegistry
from ello.models import (
    ID_PREFIX_BOT,
    ID_PREFIX_SESSION,
    BotMessageRow,
    BotRow,
    RunQueueItemRow,
    SessionRow,
    SwarmDispatchRow,
    SwarmTaskRow,
    generate_id,
)
from ello.services.harness.native_control_tools import NativeControlPlanePorts, build_native_control_tools
from ello.services.items import (
    CreateWorkItemInput,
    UpdateWorkItemInput,
    WorkItemScopeForbiddenError,
    WorkItemService,
)
from ello.services.realtime.hub import RealtimeHub
from ello.services.runs import RunInputItem
from ello.services.runs.journal import SessionJournal
from ello.services.runs.ports import HarnessCapabilitiesView, HarnessRunOutcome
from ello.services.runs.scheduler import RunScheduler
from ello.services.runs.state import build_user_message
from ello.services.sessions.ingress import format_queue_item
from ello.services.swarm.guard import format_task_dispatch_input
from ello.services.swarm.service import SwarmService
from ello.services.swarm.wakeup import format_mailbox_input
from ello_agent.session import DagJsonlSessionStore
from ello_agent.tools import ToolContext


class _NoopHarnessRunner:
    """最小离线 Harness 桩（仅验证 dispatch/meta 构造，不启动子进程）。"""

    def capabilities(self, harness_id: str) -> HarnessCapabilitiesView:
        return HarnessCapabilitiesView()

    async def start(self, request: Any, ctx: Any) -> Any:
        class _Handle:
            pid = None

            async def wait(self) -> HarnessRunOutcome:
                return HarnessRunOutcome(status="completed", assistant_text="ok")

            async def steer(self, item: RunInputItem) -> bool:
                return False

            async def cancel(self) -> None:
                return None

        return _Handle()


async def _seed_bot(db: Database, name: str) -> BotRow:
    bot_id = generate_id(ID_PREFIX_BOT)
    now = db.now()
    row = BotRow(
        id=bot_id,
        name=name,
        name_key=name.casefold(),
        default_harness_id="native",
        created_at=now,
        updated_at=now,
    )
    async with db.uow() as uow:
        uow.session.add(row)
    return row


async def _seed_session(db: Database, bot_id: str, title: str = "Test Session") -> SessionRow:
    sid = generate_id(ID_PREFIX_SESSION)
    now = db.now()
    row = SessionRow(
        id=sid,
        bot_id=bot_id,
        session_kind="home",
        harness_id="native",
        title=title,
        created_at=now,
        updated_at=now,
    )
    async with db.uow() as uow:
        uow.session.add(row)
    return row


@pytest.mark.asyncio
async def test_cross_bot_work_item_owner_and_scope_delegation(tmp_path: Path) -> None:
    """验证 --owner 按名称/ID 委派、spawn_task 自动移交归属、子项读写与父项只读上下文权限。"""
    db = Database(tmp_path / "db_uat_fix2")
    await db.init()
    realtime = RealtimeHub()
    try:
        lead = await _seed_bot(db, "克劳德 工程师")
        reviewer = await _seed_bot(db, "小安 审查员")
        qa = await _seed_bot(db, "原生 质检员")
        outsider = await _seed_bot(db, "路人甲")

        lead_sess = await _seed_session(db, lead.id, "Lead Home")
        reviewer_sess = await _seed_session(db, reviewer.id, "Reviewer Home")
        qa_sess = await _seed_session(db, qa.id, "QA Home")
        outsider_sess = await _seed_session(db, outsider.id, "Outsider Home")

        journal = SessionJournal(db, DagJsonlSessionStore(tmp_path / "sessions"))
        scheduler = RunScheduler(
            db=db,
            journal=journal,
            runner=_NoopHarnessRunner(),
            realtime=realtime,
            task_registry=RunTaskRegistry(),
        )
        swarm = SwarmService(db=db, scheduler=scheduler, realtime=realtime)
        item_svc = WorkItemService(db)

        registry = RunTokenRegistry()
        lead_tok = registry.issue(run_id="r_lead", session_id=lead_sess.id, bot_id=lead.id).token
        rev_tok = registry.issue(run_id="r_rev", session_id=reviewer_sess.id, bot_id=reviewer.id).token
        qa_tok = registry.issue(run_id="r_qa", session_id=qa_sess.id, bot_id=qa.id).token
        out_tok = registry.issue(run_id="r_out", session_id=outsider_sess.id, bot_id=outsider.id).token

        app = create_internal_bridge_app(
            InternalBridgeDependencies(
                token_registry=registry,
                work_item_service=item_svc,
                swarm_port=swarm,
            )
        )
        async with AsyncClient(transport=ASGITransport(app=app), base_url="http://internal.local") as client:
            # 1) Lead 创建父项
            resp_parent = await client.post(
                "/internal/v1/items",
                headers={"Authorization": f"Bearer {lead_tok}"},
                json={"title": "整理本周阅读清单"},
            )
            assert resp_parent.status_code == 201
            parent = resp_parent.json()
            assert parent["owner_bot_id"] == lead.id

            # 2) Lead 创建子项 1 并通过 owner=精确名称 显式委派给 小安 审查员
            resp_c1 = await client.post(
                "/internal/v1/items",
                headers={"Authorization": f"Bearer {lead_tok}"},
                json={
                    "title": "收集技术博客",
                    "parent_item_id": parent["id"],
                    "owner": "小安 审查员",
                },
            )
            assert resp_c1.status_code == 201
            c1 = resp_c1.json()
            assert c1["owner_bot_id"] == reviewer.id
            assert c1["origin_bot_id"] == lead.id

            # 不存在的 owner 返回清晰 404
            resp_missing = await client.post(
                "/internal/v1/items",
                headers={"Authorization": f"Bearer {lead_tok}"},
                json={"title": "Bad owner", "owner": "不存在的Bot"},
            )
            assert resp_missing.status_code == 404

            # 3) Lead 创建子项 2（先默认归属 Lead），然后通过 spawn_task 的 spec.work_item_id 派给 原生 质检员
            resp_c2 = await client.post(
                "/internal/v1/items",
                headers={"Authorization": f"Bearer {lead_tok}"},
                json={"title": "校对摘要质量", "parent_item_id": parent["id"]},
            )
            assert resp_c2.status_code == 201
            c2 = resp_c2.json()
            assert c2["owner_bot_id"] == lead.id

            spawned_qa = await swarm.spawn_task(
                coordinator_session_id=lead_sess.id,
                coordinator_bot_id=lead.id,
                to=qa.name,
                title="执行校对摘要",
                spec={"work_item_id": c2["id"], "instruction": "请核查并推进到 in_progress"},
                dispatch_run=False,
            )
            c2_after = await item_svc.get_item(c2["id"])
            assert c2_after.swarm_task_id == spawned_qa.task.id
            assert c2_after.owner_bot_id == qa.id
            assert c2_after.origin_bot_id == lead.id

            # 父项（有子项）即使被传给 spawn_task 也不得被误移交归属
            await swarm.spawn_task(
                coordinator_session_id=lead_sess.id,
                coordinator_bot_id=lead.id,
                swarm_id=spawned_qa.task.swarm_id,
                to=reviewer.name,
                title="复核父项",
                work_item_id=parent["id"],
                dispatch_run=False,
            )
            parent_after = await item_svc.get_item(parent["id"])
            assert parent_after.owner_bot_id == lead.id

            # 4) 小安 审查员 与 原生 质检员 都能 show 自己子项、update 到 in_progress，且能只读 show 父项
            for tok, child_id, rev in (
                (rev_tok, c1["id"], c1["revision"]),
                (qa_tok, c2["id"], c2_after.revision),
            ):
                r_show_child = await client.get(
                    f"/internal/v1/items/{child_id}",
                    headers={"Authorization": f"Bearer {tok}"},
                )
                assert r_show_child.status_code == 200

                r_upd_child = await client.patch(
                    f"/internal/v1/items/{child_id}",
                    headers={"Authorization": f"Bearer {tok}"},
                    json={"expected_revision": rev, "status": "in_progress"},
                )
                assert r_upd_child.status_code == 200
                assert r_upd_child.json()["status"] == "in_progress"

                r_show_parent = await client.get(
                    f"/internal/v1/items/{parent['id']}",
                    headers={"Authorization": f"Bearer {tok}"},
                )
                assert r_show_parent.status_code == 200

            # 未加入父项 Swarm 的子项负责人（此处单独建独立父子项测纯父项只读隔离）不得写父项
            solo_parent = await item_svc.create_item(
                CreateWorkItemInput(owner_bot_id=lead.id, origin_bot_id=lead.id, title="Solo Parent")
            )
            solo_child = await item_svc.create_item(
                CreateWorkItemInput(
                    owner_bot_id=reviewer.id,
                    origin_bot_id=lead.id,
                    parent_item_id=solo_parent.id,
                    title="Solo Child",
                )
            )
            assert (
                await item_svc.internal_get_item(
                    solo_parent.id,
                    caller_bot_id=reviewer.id,
                    caller_session_id=reviewer_sess.id,
                    token_swarm_id=None,
                )
            ).id == solo_parent.id
            with pytest.raises(WorkItemScopeForbiddenError):
                await item_svc.internal_update_item(
                    solo_parent.id,
                    UpdateWorkItemInput(expected_revision=solo_parent.revision, status="in_progress"),
                    caller_bot_id=reviewer.id,
                    caller_session_id=reviewer_sess.id,
                    token_swarm_id=None,
                )
            assert solo_child.owner_bot_id == reviewer.id

            # 5) 协调方查询 --parent 返回全部子项（即便各自已归属不同子 Bot）
            r_children = await client.get(
                f"/internal/v1/items?parent_item_id={parent['id']}",
                headers={"Authorization": f"Bearer {lead_tok}"},
            )
            assert r_children.status_code == 200
            child_ids = {item["id"] for item in r_children.json()["items"]}
            assert child_ids == {c1["id"], c2["id"]}

            # 6) 协调方 PATCH --owner 移交归属
            r_reassign = await client.patch(
                f"/internal/v1/items/{c1['id']}",
                headers={"Authorization": f"Bearer {lead_tok}"},
                json={"expected_revision": 2, "owner": qa.name},
            )
            assert r_reassign.status_code == 200
            assert r_reassign.json()["owner_bot_id"] == qa.id
            assert r_reassign.json()["origin_bot_id"] == lead.id

            # 7) 路人甲仍被 403 WORK_ITEM_SCOPE_FORBIDDEN 严防死守
            r_out = await client.get(
                f"/internal/v1/items/{parent['id']}",
                headers={"Authorization": f"Bearer {out_tok}"},
            )
            assert r_out.status_code == 403
            assert r_out.json()["error_code"] == "WORK_ITEM_SCOPE_FORBIDDEN"
    finally:
        await realtime.close()
        await db.close()


@pytest.mark.asyncio
async def test_native_control_tools_item_create_and_update() -> None:
    """验证 NativeControlPlanePorts 新增的 item_create / item_update 工具协议与参数转发。"""
    captured: list[tuple[str, dict[str, Any]]] = []

    async def _create(payload: dict[str, Any], ctx: ToolContext) -> dict[str, Any]:
        captured.append(("create", payload))
        return {
            "item_id": "witem_test1",
            "title": payload["title"],
            "status": payload.get("status", "planned"),
            "owner_bot_id": "bot_target",
            "revision": 1,
        }

    async def _update(payload: dict[str, Any], ctx: ToolContext) -> dict[str, Any]:
        captured.append(("update", payload))
        return {
            "item_id": payload["item_id"],
            "title": "Updated",
            "status": payload.get("status", "in_progress"),
            "owner_bot_id": "bot_target",
            "revision": 2,
        }

    tools = {
        tool.name: tool
        for tool in build_native_control_tools(NativeControlPlanePorts(item_create=_create, item_update=_update))
    }
    assert "item_create" in tools and "item_update" in tools
    ctx = SimpleNamespace(session_id="sess_1", agent_id="bot_lead")
    create_out = await tools["item_create"].call(
        tools["item_create"].args_type(title="子任务", owner="原生 质检员", parent_item_id="witem_parent"),
        ctx,  # type: ignore[arg-type]
    )
    assert create_out.item_id == "witem_test1"
    assert captured[0][1]["owner"] == "原生 质检员"

    update_out = await tools["item_update"].call(
        tools["item_update"].args_type(item_id="witem_test1", status="in_progress", owner="小安 审查员"),
        ctx,  # type: ignore[arg-type]
    )
    assert update_out.status == "in_progress"
    assert captured[1][1]["owner"] == "小安 审查员"


def test_queue_item_response_exposes_source_kind() -> None:
    """验证 format_queue_item 准确透出 app / mailbox / swarm 的 source_kind 字段。"""
    for src in ("app", "mailbox", "swarm"):
        payload = RunInputItem(input_id=f"in_{src}", text="hello", source_kind=src).model_dump_json()
        row = RunQueueItemRow(
            id=f"rq_{src}",
            session_id="sess_1",
            input_id=f"in_{src}",
            delivery_mode="queue",
            status="queued",
            payload_json=payload,
            position=1,
            created_at="2026-12-12T00:00:00Z",
            updated_at="2026-12-12T00:00:00Z",
        )
        view = format_queue_item(row)
        assert view.source_kind == src


def test_swarm_and_mailbox_inputs_emit_structured_meta_event() -> None:
    """验证 Swarm 任务与 Mailbox 唤醒保留 LLM CLI 原文，同时在 meta.event 中写入干净结构化委派载荷。"""
    task = SwarmTaskRow(
        id="stsk_1",
        swarm_id="swm_1",
        coordinator_session_id="sess_lead",
        origin_bot_id="bot_lead",
        title="整理本周 AI 论文",
        spec_json=json.dumps(
            {
                "work_item_id": "witem_child1",
                "instruction": "请先推进工作项到 in_progress 并汇总 3 篇论文",
            },
            ensure_ascii=False,
        ),
        status="running",
        active_dispatch_id="sdsp_1",
        assigned_bot_id="bot_qa",
        assigned_session_id="sess_qa",
        work_item_id="witem_child1",
        created_at="2026-12-12T00:00:00Z",
        updated_at="2026-12-12T00:00:00Z",
    )
    dispatch = SwarmDispatchRow(
        id="sdsp_1",
        task_id="stsk_1",
        session_id="sess_qa",
        bot_id="bot_qa",
        attempt=1,
        status="running",
        started_at="2026-12-12T00:00:00Z",
    )
    swarm_item = format_task_dispatch_input(
        task,
        dispatch,
        from_bot_name="克劳德 工程师",
        to_bot_name="原生 质检员",
    )
    assert "[swarm:task]" in swarm_item.text
    assert "Complete with: ello swarm complete" in swarm_item.text
    assert swarm_item.event is not None
    assert swarm_item.event["kind"] == "delegation.task"
    swarm_payload = swarm_item.event["payload"]
    assert isinstance(swarm_payload, dict)
    assert swarm_payload["from_bot_id"] == "bot_lead"
    assert swarm_payload["from_bot_name"] == "克劳德 工程师"
    assert swarm_payload["from_session_id"] == "sess_lead"
    assert swarm_payload["title"] == "整理本周 AI 论文"
    assert "Complete with:" not in str(swarm_payload["body"])
    assert "请先推进工作项到 in_progress" in str(swarm_payload["body"])

    # 验证 build_user_message 将 event 透传至 Message.meta.event
    msg = build_user_message(swarm_item, run_id="run_1")
    assert msg.meta.event is not None
    assert msg.meta.event["kind"] == "delegation.task"

    # Mailbox 结算回复
    mail_row = BotMessageRow(
        id="bmsg_1",
        swarm_id="swm_1",
        from_session_id="sess_qa",
        from_bot_id="bot_qa",
        to_session_id="sess_lead",
        to_bot_id="bot_lead",
        kind="reply",
        payload_json=json.dumps(
            {
                "task_id": "stsk_1",
                "dispatch_id": "sdsp_1",
                "title": "整理本周 AI 论文",
                "status": "completed",
                "result": {"summary": "已推进到 in_progress 并完成初稿"},
                "body": (
                    "Swarm task '整理本周 AI 论文' (task_id=stsk_1, dispatch_id=sdsp_1) "
                    "settled with status=completed.\n"
                    'Result: {"summary": "已推进到 in_progress 并完成初稿"}'
                ),
            },
            ensure_ascii=False,
        ),
        dispatch_id="sdsp_1",
        status="pending",
        created_at="2026-12-12T00:01:00Z",
    )
    mail_item = format_mailbox_input(mail_row, from_name="原生 质检员", to_name="克劳德 工程师")
    assert "[mail:reply] from=原生 质检员" in mail_item.text
    assert mail_item.event is not None
    mail_payload = mail_item.event["payload"]
    assert isinstance(mail_payload, dict)
    assert mail_payload["event_type"] == "result"
    assert mail_payload["from_bot_id"] == "bot_qa"
    assert mail_payload["from_bot_name"] == "原生 质检员"
    assert mail_payload["body"] == "已推进到 in_progress 并完成初稿"
    assert "task_id=" not in str(mail_payload["body"])
