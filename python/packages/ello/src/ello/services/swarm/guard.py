# pyright: strict
"""Swarm 作用域鉴权、派发输入构造与调度器提交辅助模块。"""

from __future__ import annotations

import json
import re
from collections.abc import Mapping

from pydantic import JsonValue

from ello.core.errors import ServerDrainingError
from ello.core.logging import log
from ello.models import ID_PREFIX_SWARM, SwarmDispatchRow, SwarmTaskRow, generate_id
from ello.services.runs import RunInputItem, RunScheduler

from .errors import SwarmScopeError, SwarmTargetNotFoundError
from .message_repository import SwarmDispatchRepository
from .models import parse_json_object
from .task_repository import SwarmTaskRepository

_SPEC_TEXT_KEYS: tuple[str, ...] = (
    "instruction",
    "instructions",
    "description",
    "prompt",
    "task",
    "objective",
    "goal",
    "body",
    "message",
    "details",
    "notes",
)
_SPEC_META_KEYS: frozenset[str] = frozenset(
    {"work_item_id", "item_id", "parent_item_id", "task_id", "dispatch_id", "swarm_id"}
)
_MACHINE_TAIL_RE = re.compile(
    r"(?:^|\n)\s*(?:Complete with:\s*ello swarm complete\b.*|Reply using:\s*ello mail reply\b.*)\s*$",
    re.IGNORECASE,
)


def _strip_machine_tail(text: str) -> str:
    cleaned = text.strip()
    while True:
        updated = _MACHINE_TAIL_RE.sub("", cleaned).strip()
        if updated == cleaned:
            return cleaned
        cleaned = updated


def _format_spec_kv_line(key: str, val: JsonValue) -> str | None:
    if key in _SPEC_META_KEYS or val is None:
        return None
    if isinstance(val, str):
        trimmed = _strip_machine_tail(val)
        return f"{key}: {trimmed}" if trimmed else None
    if isinstance(val, (int, float, bool)):
        return f"{key}: {val}"
    if val:
        return f"{key}: {json.dumps(val, ensure_ascii=False)}"
    return None


def _extract_human_spec_body(spec_obj: Mapping[str, JsonValue], fallback_title: str) -> str:
    """从 Swarm 任务 `spec` 对象中提取人类可读说明正文，剥离机器命令尾巴。"""
    text_parts = [
        _strip_machine_tail(val)
        for key in _SPEC_TEXT_KEYS
        if isinstance((val := spec_obj.get(key)), str) and val.strip()
    ]
    if text_parts:
        return "\n\n".join(dict.fromkeys(text_parts))

    kv_lines = [line for key, val in spec_obj.items() if (line := _format_spec_kv_line(key, val)) is not None]
    if kv_lines:
        return "\n".join(kv_lines)
    return fallback_title.strip()


def format_task_dispatch_input(
    task: SwarmTaskRow,
    dispatch: SwarmDispatchRow,
    *,
    from_bot_name: str | None = None,
    to_bot_name: str | None = None,
) -> RunInputItem:
    """将 Swarm 任务与派发记录渲染为 Worker 会话的调度输入（正文保完整 CLI 指引，meta.event 存干净结构化委派）。"""
    spec_obj = parse_json_object(task.spec_json)
    spec_text = json.dumps(spec_obj, ensure_ascii=False)
    lines = [
        f"[swarm:task] task_id={task.id} dispatch_id={dispatch.id} attempt={dispatch.attempt} swarm_id={task.swarm_id}",
        f"Title: {task.title}",
        f"Spec: {spec_text}",
        f"Complete with: ello swarm complete --task {task.id} --dispatch {dispatch.id} --result-json '<json>' --json",
    ]
    human_body = _extract_human_spec_body(spec_obj, task.title)
    clean_title = task.title.strip()
    first_body_line = (human_body.splitlines() or [clean_title or "Swarm task"])[0].strip()
    summary_line = clean_title or first_body_line[:140] or "Swarm task"
    from_bot_id = task.origin_bot_id
    sender_label = from_bot_name or from_bot_id or "Coordinator"
    event_payload: dict[str, JsonValue] = {
        "event_type": "task",
        "from_bot_id": from_bot_id,
        "from_bot_name": sender_label,
        "from_session_id": task.coordinator_session_id,
        "origin_bot_handle": sender_label,
        "origin_session_id": task.coordinator_session_id,
        "to_bot_id": dispatch.bot_id,
        "to_bot_name": to_bot_name or dispatch.bot_id,
        "title": task.title,
        "subject": summary_line,
        "summary": summary_line,
        "task": human_body,
        "body": human_body,
        "task_id": task.id,
        "dispatch_id": dispatch.id,
        "work_item_id": task.work_item_id,
        "swarm_id": task.swarm_id,
        "continuation": dispatch.attempt > 1,
    }
    return RunInputItem(
        input_id=f"sdsp:{dispatch.id}",
        text="\n".join(lines),
        source_kind="swarm",
        event={
            "id": dispatch.id,
            "kind": "delegation.task",
            "source": "swarm",
            "external_id": f"sdsp:{dispatch.id}",
            "payload": event_payload,
        },
    )


async def verify_dispatch_report_scope(
    *,
    task_repo: SwarmTaskRepository,
    dispatch_repo: SwarmDispatchRepository,
    task_id: str,
    dispatch_id: str,
    caller_session_id: str,
    caller_bot_id: str,
    caller_dispatch_id: str | None,
    expected_swarm_id: str | None,
) -> None:
    """校验调用者令牌、Swarm 归属与派发所有权，拒绝越权或冒充写回。"""
    if caller_dispatch_id is not None and caller_dispatch_id != dispatch_id:
        log.warning(
            "拒绝冒充他人 dispatch_id 写回任务",
            event_name="swarm_dispatch_spoofing_rejected",
            task_id=task_id,
            caller_dispatch_id=caller_dispatch_id,
            requested_dispatch_id=dispatch_id,
        )
        raise SwarmScopeError(
            f"Run token is scoped to dispatch '{caller_dispatch_id}', cannot report for '{dispatch_id}'.",
            details={
                "task_id": task_id,
                "caller_dispatch_id": caller_dispatch_id,
                "requested_dispatch_id": dispatch_id,
            },
        )

    existing_task = await task_repo.get(task_id)
    if existing_task is None:
        raise SwarmTargetNotFoundError(entity="swarm_task", target=task_id)

    if expected_swarm_id is not None and existing_task.swarm_id != expected_swarm_id:
        raise SwarmScopeError(
            f"Task '{task_id}' belongs to swarm '{existing_task.swarm_id}', not '{expected_swarm_id}'.",
            details={"task_id": task_id, "task_swarm_id": existing_task.swarm_id},
        )

    existing_dispatch = await dispatch_repo.get(dispatch_id)
    # 找不到 dispatch 或归属其他 task 时放行至 fenced_update_task，统一按 409 STALE_DISPATCH 拒收，
    # 避免将过期/无效 Fencing Token 误报为 403 越权而误导调用方重试策略。
    if existing_dispatch is None or existing_dispatch.task_id != task_id:
        return
    is_owner = existing_dispatch.bot_id == caller_bot_id and existing_dispatch.session_id == caller_session_id
    is_coordinator = existing_task.coordinator_session_id == caller_session_id
    if not is_owner and not is_coordinator:
        log.warning(
            "拒绝非归属 Worker 写回任务",
            event_name="swarm_unauthorized_report_rejected",
            task_id=task_id,
            dispatch_id=dispatch_id,
            caller_bot_id=caller_bot_id,
            caller_session_id=caller_session_id,
        )
        raise SwarmScopeError(
            f"Caller session '{caller_session_id}' is not authorized to report dispatch '{dispatch_id}'.",
            details={"task_id": task_id, "dispatch_id": dispatch_id, "caller_session_id": caller_session_id},
        )


async def dispatch_task_to_scheduler(
    scheduler: RunScheduler,
    dispatch_repo: SwarmDispatchRepository,
    task_row: SwarmTaskRow,
    dispatch_row: SwarmDispatchRow,
    *,
    dispatch_run: bool,
    from_bot_name: str | None = None,
    to_bot_name: str | None = None,
) -> tuple[str | None, str | None, SwarmDispatchRow]:
    """向调度器提交 Worker 执行请求并回填 `run_id`。"""
    if not dispatch_run:
        return None, "skipped", dispatch_row
    input_item = format_task_dispatch_input(
        task_row,
        dispatch_row,
        from_bot_name=from_bot_name,
        to_bot_name=to_bot_name,
    )
    try:
        submission = await scheduler.submit_message(
            dispatch_row.session_id,
            input_item,
            delivery_mode="auto",
            trigger_kind="delegation",
            traceparent=dispatch_row.traceparent,
            tracestate=dispatch_row.tracestate,
            swarm_id=task_row.swarm_id,
            dispatch_id=dispatch_row.id,
        )
    except ServerDrainingError:
        log.warning(
            "服务排水中，Swarm 派发暂缓调度",
            event_name="swarm_dispatch_deferred_draining",
            task_id=task_row.id,
            dispatch_id=dispatch_row.id,
        )
        return None, "deferred_draining", dispatch_row

    # 仅在立即起跑（disposition == "started"）时绑定 run_id，避免将排队任务误绑定到前一个活跃任务的 run_id
    if submission.disposition == "started" and submission.run_id is not None:
        dispatch_row = await dispatch_repo.attach_run(dispatch_row.id, submission.run_id)
    return submission.run_id, submission.disposition, dispatch_row


async def resolve_caller_swarm_id(
    task_repo: SwarmTaskRepository,
    caller_session_id: str,
    *,
    explicit_swarm_id: str | None,
    create_if_missing: bool,
) -> str:
    """校验调用者会话归属并解析有效 `swarm_id`。"""
    bound = await task_repo.find_swarm_id_for_session(caller_session_id)
    if explicit_swarm_id is not None:
        if bound is not None and bound != explicit_swarm_id:
            raise SwarmScopeError(
                f"Session '{caller_session_id}' belongs to swarm '{bound}', cannot write to '{explicit_swarm_id}'.",
                details={
                    "session_id": caller_session_id,
                    "bound_swarm_id": bound,
                    "requested_swarm_id": explicit_swarm_id,
                },
            )
        return explicit_swarm_id
    if bound is not None:
        return bound
    if create_if_missing:
        return generate_id(ID_PREFIX_SWARM)
    raise SwarmTargetNotFoundError(entity="swarm", target=caller_session_id)


async def verify_task_mutation_scope(
    task_repo: SwarmTaskRepository,
    task: SwarmTaskRow,
    *,
    caller_session_id: str,
    expected_swarm_id: str | None,
) -> None:
    """校验调用者有权对目标 Swarm 任务执行改派等变更操作。"""
    if expected_swarm_id is not None and task.swarm_id != expected_swarm_id:
        raise SwarmScopeError(
            f"Task '{task.id}' belongs to swarm '{task.swarm_id}', not '{expected_swarm_id}'.",
            details={"task_id": task.id, "task_swarm_id": task.swarm_id},
        )
    if task.coordinator_session_id == caller_session_id:
        return
    caller_swarm = await task_repo.find_swarm_id_for_session(caller_session_id)
    if caller_swarm != task.swarm_id:
        raise SwarmScopeError(
            f"Session '{caller_session_id}' does not belong to swarm '{task.swarm_id}'.",
            details={"task_id": task.id, "caller_session_id": caller_session_id, "task_swarm_id": task.swarm_id},
        )


__all__ = [
    "dispatch_task_to_scheduler",
    "format_task_dispatch_input",
    "resolve_caller_swarm_id",
    "verify_dispatch_report_scope",
    "verify_task_mutation_scope",
]
