# pyright: strict
"""Internal Agent Bridge 记忆与 Ask 人工决策子路由（`/internal/v1/memory/*`、`/internal/v1/ask`）。"""

from __future__ import annotations

import asyncio
from typing import cast

from fastapi import APIRouter, status
from pydantic import JsonValue

from ello.core.logging import log
from ello.services.realtime.redaction import redact_tool_output

from .deps import InternalBridgeHttpError, InternalDepsDep, RunScopeDep
from .models import (
    InternalAskRequest,
    InternalAskResponse,
    InternalMemoryReadRequest,
    InternalMemoryReadResponse,
    InternalMemorySearchRequest,
    InternalMemorySearchResponse,
    InternalMemoryWriteRequest,
    InternalMemoryWriteResponse,
)
from .ports import AskInboxPort, SlotReleaser
from .tokens import RunTokenScope

router = APIRouter(tags=["internal-bridge"])


@router.post("/memory/search", response_model=InternalMemorySearchResponse)
async def handle_memory_search(
    body: InternalMemorySearchRequest,
    scope: RunScopeDep,
    deps: InternalDepsDep,
) -> InternalMemorySearchResponse:
    """检索当前 Run 作用域可见的 Bot 或 Project 记忆条目。"""
    if deps.memory_port is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "MEMORY_PORT_UNAVAILABLE",
            "Memory backend port is not configured.",
        )
    rows = await deps.memory_port.search(
        bot_id=scope.bot_id,
        project_id=scope.project_id,
        query=body.query,
        limit=body.limit,
        scope=body.scope,
    )
    raw_items: list[JsonValue] = [dict(row) for row in rows]
    safe_items = redact_tool_output("memory_search", raw_items, redactor=deps.redactor)
    items_list = cast(list[dict[str, JsonValue]], safe_items)
    log.debug(
        "内部桥接记忆检索完成",
        event_name="internal_memory_search",
        run_id=scope.run_id,
        bot_id=scope.bot_id,
        scope=body.scope,
        count=len(items_list),
    )
    return InternalMemorySearchResponse(scope=body.scope, items=items_list)


@router.post("/memory/read", response_model=InternalMemoryReadResponse)
async def handle_memory_read(
    body: InternalMemoryReadRequest,
    scope: RunScopeDep,
    deps: InternalDepsDep,
) -> InternalMemoryReadResponse:
    """读取当前 Run 作用域下指定主题的完整记忆。"""
    if deps.memory_port is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "MEMORY_PORT_UNAVAILABLE",
            "Memory backend port is not configured.",
        )
    entry = await deps.memory_port.read(
        bot_id=scope.bot_id,
        project_id=scope.project_id,
        topic=body.topic,
        scope=body.scope,
    )
    safe_dict = redact_tool_output("memory_read", dict(entry), redactor=deps.redactor)
    log.debug(
        "内部桥接记忆读取完成",
        event_name="internal_memory_read",
        run_id=scope.run_id,
        bot_id=scope.bot_id,
        scope=body.scope,
        topic=body.topic,
    )
    return InternalMemoryReadResponse(scope=body.scope, topic=body.topic, data=safe_dict)


@router.post("/memory/write", response_model=InternalMemoryWriteResponse)
async def handle_memory_write(
    body: InternalMemoryWriteRequest,
    scope: RunScopeDep,
    deps: InternalDepsDep,
) -> InternalMemoryWriteResponse:
    """写入或更新当前 Run 作用域下的记忆主题。"""
    if deps.memory_port is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "MEMORY_PORT_UNAVAILABLE",
            "Memory backend port is not configured.",
        )
    written = await deps.memory_port.write(
        bot_id=scope.bot_id,
        project_id=scope.project_id,
        topic=body.topic,
        content=body.content,
        expected_revision=body.expected_revision,
        scope=body.scope,
    )
    safe_dict = redact_tool_output("memory_write", dict(written), redactor=deps.redactor)
    log.info(
        "内部桥接记忆写入完成",
        event_name="internal_memory_write",
        run_id=scope.run_id,
        bot_id=scope.bot_id,
        scope=body.scope,
        topic=body.topic,
    )
    return InternalMemoryWriteResponse(scope=body.scope, topic=body.topic, data=safe_dict)


async def _wait_for_ask_with_slot_release(
    *,
    ask_port: AskInboxPort,
    slot_releaser: SlotReleaser | None,
    scope: RunTokenScope,
    inbox_item_id: str,
    timeout_seconds: float | None,
) -> InternalAskResponse:
    slot_released = False
    if slot_releaser is not None:
        await slot_releaser.release_llm_slot(
            run_id=scope.run_id,
            session_id=scope.session_id,
            bot_id=scope.bot_id,
            inbox_item_id=inbox_item_id,
        )
        slot_released = True
        log.info(
            "ask --wait 已释放 LLM 并发槽",
            event_name="internal_ask_slot_released",
            run_id=scope.run_id,
            session_id=scope.session_id,
            inbox_item_id=inbox_item_id,
        )
    try:
        resolution = await ask_port.wait_for_resolution(inbox_item_id, timeout_seconds=timeout_seconds)
    except TimeoutError:
        return InternalAskResponse(
            inbox_item_id=inbox_item_id,
            status="timeout",
            approved=False,
            choice=None,
            note="Timed out waiting for user decision.",
        )
    finally:
        if slot_released and slot_releaser is not None:
            await asyncio.shield(
                slot_releaser.reacquire_llm_slot(
                    run_id=scope.run_id,
                    session_id=scope.session_id,
                    bot_id=scope.bot_id,
                    inbox_item_id=inbox_item_id,
                )
            )
            log.info(
                "ask --wait 已重获 LLM 并发槽",
                event_name="internal_ask_slot_reacquired",
                run_id=scope.run_id,
                session_id=scope.session_id,
                inbox_item_id=inbox_item_id,
            )

    return InternalAskResponse(
        inbox_item_id=resolution.inbox_item_id,
        status=resolution.status,
        approved=resolution.approved,
        choice=resolution.choice,
        note=resolution.note,
    )


@router.post("/ask", response_model=InternalAskResponse)
async def handle_ask(
    body: InternalAskRequest,
    scope: RunScopeDep,
    deps: InternalDepsDep,
) -> InternalAskResponse:
    """创建人工决策收件箱条目，并在 `--wait` 模式下释放并发槽等待决议。"""
    if deps.ask_port is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "ASK_PORT_UNAVAILABLE",
            "Ask inbox port is not configured.",
        )
    created = await deps.ask_port.create_choice_item(
        session_id=scope.session_id,
        bot_id=scope.bot_id,
        run_id=scope.run_id,
        question=body.question,
        options=body.options,
        recommended=body.recommended,
        note=body.note,
        dispatch_id=scope.dispatch_id,
    )
    log.info(
        "内部桥接创建人工决策条目",
        event_name="internal_ask_created",
        run_id=scope.run_id,
        session_id=scope.session_id,
        inbox_item_id=created.inbox_item_id,
        wait=body.wait,
    )
    if not body.wait:
        discard_fn = getattr(deps.ask_port, "discard_waiter", None)
        if callable(discard_fn):
            discard_fn(created.inbox_item_id)
        return InternalAskResponse(inbox_item_id=created.inbox_item_id, status="pending")

    try:
        response = await _wait_for_ask_with_slot_release(
            ask_port=deps.ask_port,
            slot_releaser=deps.slot_releaser,
            scope=scope,
            inbox_item_id=created.inbox_item_id,
            timeout_seconds=body.timeout_seconds,
        )
    except BaseException:
        discard_fn = getattr(deps.ask_port, "discard_waiter", None)
        if callable(discard_fn):
            discard_fn(created.inbox_item_id)
        raise
    safe_choice = deps.redactor.redact_text(response.choice) if response.choice is not None else None
    safe_note = deps.redactor.redact_text(response.note) if response.note is not None else None
    return response.model_copy(update={"choice": safe_choice, "note": safe_note})


__all__ = ["router"]
