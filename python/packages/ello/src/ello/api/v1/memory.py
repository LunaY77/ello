"""记忆主题、用户指令文件与 Dream 整理摘要路由。"""

import asyncio
import errno
import hashlib
import json
import os
import stat
import threading
from collections.abc import Sequence
from pathlib import Path
from tempfile import NamedTemporaryFile
from typing import Annotated, Any, cast

from fastapi import APIRouter, Body, Depends, Query, Response
from pydantic import ValidationError

from ello.repositories import SessionRepository, TimerRepository
from ello.services.shell import Shell
from ello_agent.errors import MemoryConflictError, MemoryInvalidError, MemoryLimitError, MemoryNotFoundError
from ello_agent.memory import LoadedTopic, MemoryType, TopicDraft, valid_name
from ello_agent.session import SessionRecord

from ..deps import get_session_repo, get_shell, get_timer_repo, require_auth
from ..errors import ErrorResponse, Fault
from ..pagination import decode_pair_cursor, encode_cursor
from ..schemas import (
    DreamRunListResponse,
    InstructionFile,
    InstructionPutRequest,
    InstructionsResponse,
    MemoryListResponse,
    MemoryTopicPutRequest,
    MemoryTopicResponse,
)

router = APIRouter(tags=["memory"], dependencies=[Depends(require_auth)])

_INSTRUCTION_FILES = {"agents_md": "AGENTS.md", "ello_md": "ELLO.md"}
_INSTRUCTION_LOCK = threading.Lock()


def _read_instruction(path: Path) -> dict[str, Any]:
    try:
        fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
    except FileNotFoundError:
        return {"text": "", "revision": None}
    except OSError as exc:
        if exc.errno == errno.ELOOP:
            raise Fault(400, "B2303", "Not a regular instruction file") from exc
        raise
    with os.fdopen(fd, "rb") as file:
        if not stat.S_ISREG(os.fstat(fd).st_mode):
            raise Fault(400, "B2303", "Not a regular instruction file")
        data = file.read()
    return {"text": data.decode(errors="replace"), "revision": hashlib.sha256(data).hexdigest()[:12]}


def _serialize_loaded_topic(value: LoadedTopic) -> dict[str, Any]:
    return value.topic.model_dump(mode="json", exclude={"project"}) | {"body": value.body}


def _ensure_memory_enabled(shell: Shell) -> None:
    if not shell.config.memory.enabled:
        raise Fault(409, "B2306", "Memory is disabled")


def _translate_memory_error(exc: Exception) -> Fault:
    if isinstance(exc, MemoryNotFoundError):
        return Fault(404, exc.code.value, exc.default_message)
    if isinstance(exc, MemoryConflictError):
        return Fault(409, exc.code.value, exc.default_message)
    if isinstance(exc, (MemoryInvalidError, MemoryLimitError)):
        return Fault(400, exc.code.value, exc.default_message)
    return Fault(400, "B2303", "Invalid topic")


def _parse_memory_name(name: str) -> str:
    if not valid_name(name):
        raise Fault(400, "B2303", "Invalid or reserved topic name")
    return name


def _extract_name_arg(arguments: str) -> str | None:
    try:
        parsed = json.loads(arguments)
    except ValueError:
        return None
    if isinstance(parsed, dict):
        mapping = cast(dict[str, Any], parsed)
        name = mapping.get("name")
        if isinstance(name, str) and name:
            return name
    return None


def _extract_write_operation(metadata: Any, output: Any) -> str | None:
    if isinstance(metadata, dict):
        mapping = cast(dict[str, Any], metadata)
        operation = mapping.get("operation")
        if isinstance(operation, str):
            return operation
    if isinstance(output, str):
        lowered = output.lower()
        if lowered.startswith("created memory"):
            return "created"
        if lowered.startswith("updated memory"):
            return "updated"
    return None


def _summarize_dream_records(records: Sequence[SessionRecord]) -> tuple[list[dict[str, Any]], list[str]]:
    calls: dict[str, tuple[str, str]] = {}
    writes: dict[str, str | None] = {}
    deletes: set[str] = set()

    for record in records:
        dumped = record.model_dump(mode="json", exclude_none=True)
        if dumped.get("kind") != "item":
            continue
        data = dumped.get("data", {})
        item = data.get("item", {})
        meta = data.get("meta", {})
        item_type = item.get("type")
        if item_type == "function_call":
            tool_name = item.get("name")
            call_id = item.get("call_id")
            if tool_name in ("memory_write", "memory_delete") and isinstance(call_id, str):
                target = _extract_name_arg(str(item.get("arguments", "")))
                if target:
                    calls[call_id] = ("write" if tool_name == "memory_write" else "delete", target)
        elif item_type == "function_call_output":
            call_id = item.get("call_id")
            call = calls.get(call_id) if isinstance(call_id, str) else None
            outcome = meta.get("outcome")
            if call is None or (outcome and outcome != "success"):
                continue
            kind, target = call
            if kind == "write":
                deletes.discard(target)
                writes[target] = _extract_write_operation(meta.get("metadata"), item.get("output"))
            else:
                writes.pop(target, None)
                deletes.add(target)

    return [{"name": name, "operation": op} for name, op in writes.items()], sorted(deletes)


@router.get(
    "/memory",
    response_model=MemoryListResponse,
    responses={409: {"model": ErrorResponse}},
)
async def list_memory(shell: Annotated[Shell, Depends(get_shell)]) -> dict[str, Any]:
    """列出全部记忆 topic 与损坏文件列表。"""
    _ensure_memory_enabled(shell)
    store = shell.assembly.library.memory()
    result = await store.list()
    return result.model_dump(mode="json", exclude={"topics": {"__all__": {"project"}}})


@router.get(
    "/memory/{name:path}",
    response_model=MemoryTopicResponse,
    responses={400: {"model": ErrorResponse}, 404: {"model": ErrorResponse}, 409: {"model": ErrorResponse}},
)
async def get_memory_topic(name: str, shell: Annotated[Shell, Depends(get_shell)]) -> dict[str, Any]:
    """读取单条记忆 topic 详情。"""
    _ensure_memory_enabled(shell)
    topic_name = _parse_memory_name(name)
    store = shell.assembly.library.memory()
    try:
        return _serialize_loaded_topic(await store.read(topic_name))
    except (MemoryNotFoundError, MemoryConflictError, MemoryInvalidError, MemoryLimitError) as exc:
        raise _translate_memory_error(exc) from exc


@router.put(
    "/memory/{name:path}",
    response_model=MemoryTopicResponse,
    responses={400: {"model": ErrorResponse}, 409: {"model": ErrorResponse}},
    openapi_extra={
        "requestBody": {
            "required": True,
            "content": {"application/json": {"schema": MemoryTopicPutRequest.model_json_schema()}},
        }
    },
)
async def put_memory_topic(
    name: str,
    raw_body: Annotated[dict[str, Any], Body()],
    shell: Annotated[Shell, Depends(get_shell)],
) -> dict[str, Any]:
    """创建或更新单条记忆 topic（强制校验 expected_revision 乐观锁）。"""
    _ensure_memory_enabled(shell)
    topic_name = _parse_memory_name(name)
    try:
        payload = MemoryTopicPutRequest.model_validate(raw_body)
        draft = TopicDraft(
            name=topic_name,
            description=payload.description,
            type=MemoryType(payload.type),
            body=payload.body,
        )
        store = shell.assembly.library.memory()
        return _serialize_loaded_topic(await store.write_topic(draft, expected_revision=payload.expected_revision))
    except (MemoryNotFoundError, MemoryConflictError, MemoryInvalidError, MemoryLimitError) as exc:
        raise _translate_memory_error(exc) from exc
    except (ValidationError, ValueError, UnicodeError) as exc:
        raise Fault(400, "B2303", "Invalid topic") from exc


@router.delete(
    "/memory/{name:path}",
    status_code=204,
    responses={400: {"model": ErrorResponse}, 404: {"model": ErrorResponse}, 409: {"model": ErrorResponse}},
)
async def delete_memory_topic(
    name: str,
    shell: Annotated[Shell, Depends(get_shell)],
    expected_revision: Annotated[str | None, Query()] = None,
) -> Response:
    """删除单条记忆 topic（强制校验 expected_revision）。"""
    _ensure_memory_enabled(shell)
    topic_name = _parse_memory_name(name)
    if expected_revision is None:
        raise Fault(400, "B2303", "Missing expected_revision")
    store = shell.assembly.library.memory()
    try:
        await store.delete(topic_name, expected_revision=expected_revision)
    except (MemoryNotFoundError, MemoryConflictError, MemoryInvalidError, MemoryLimitError) as exc:
        raise _translate_memory_error(exc) from exc
    return Response(status_code=204)


def _read_all_instructions(home: Path) -> dict[str, Any]:
    return {key: _read_instruction(home / filename) for key, filename in _INSTRUCTION_FILES.items()}


@router.get(
    "/instructions",
    response_model=InstructionsResponse,
    responses={400: {"model": ErrorResponse}},
)
async def get_instructions(shell: Annotated[Shell, Depends(get_shell)]) -> dict[str, Any]:
    """读取 AGENTS.md 与 ELLO.md 内容及其 revision。"""
    return await asyncio.to_thread(_read_all_instructions, shell.home)


@router.put(
    "/instructions/{name}",
    response_model=InstructionFile,
    responses={400: {"model": ErrorResponse}, 404: {"model": ErrorResponse}, 409: {"model": ErrorResponse}},
    openapi_extra={
        "requestBody": {
            "required": True,
            "content": {"application/json": {"schema": InstructionPutRequest.model_json_schema()}},
        }
    },
)
async def put_instruction(
    name: str,
    raw_body: Annotated[dict[str, Any], Body()],
    shell: Annotated[Shell, Depends(get_shell)],
) -> dict[str, Any]:
    """原子更新 AGENTS.md 或 ELLO.md 并校验 expected_revision。"""
    filename = _INSTRUCTION_FILES.get(name)
    if filename is None:
        raise Fault(404, "A0007", "Unknown instruction file")
    try:
        payload = InstructionPutRequest.model_validate(raw_body)
        content = payload.text.encode()
    except (ValidationError, UnicodeError) as exc:
        raise Fault(400, "B2303", "Invalid instruction fields") from exc
    path = shell.home / filename

    def _update() -> dict[str, Any]:
        with _INSTRUCTION_LOCK:
            if _read_instruction(path)["revision"] != payload.expected_revision:
                raise Fault(409, "B2302", "Instruction revision conflict")
            with NamedTemporaryFile(dir=shell.home, delete=False) as tmp:
                try:
                    tmp.write(content)
                    tmp.flush()
                    os.fsync(tmp.fileno())
                    os.replace(tmp.name, path)
                finally:
                    Path(tmp.name).unlink(missing_ok=True)
            return {"text": payload.text, "revision": hashlib.sha256(content).hexdigest()[:12]}

    result = await asyncio.to_thread(_update)
    if result["revision"] != payload.expected_revision:
        await shell.db.notify("memory", name)
    return result


@router.get("/dream/runs", response_model=DreamRunListResponse)
async def list_dream_runs(
    shell: Annotated[Shell, Depends(get_shell)],
    timer_repo: Annotated[TimerRepository, Depends(get_timer_repo)],
    session_repo: Annotated[SessionRepository, Depends(get_session_repo)],
    cursor: Annotated[str | None, Query()] = None,
    limit: Annotated[int, Query(ge=1, le=200)] = 20,
) -> dict[str, Any]:
    """分页返回服务端聚合的 Dream 整理运行摘要与记忆增删记录。"""
    decoded_cursor = decode_pair_cursor(cursor)
    dream_timer = await timer_repo.get_dream()
    if dream_timer is None:
        return {"items": [], "next_cursor": None}
    rows = await session_repo.list_views(
        parent=None,
        timer_id=dream_timer.id,
        cursor=decoded_cursor,
        limit=limit,
    )
    items_rows = rows[:limit]
    dream_items: list[dict[str, Any]] = []
    for row in items_rows:
        records = await shell.worker.records(row["id"])
        writes, deletes = _summarize_dream_records(records)
        dream_items.append(
            {
                "session_id": row["id"],
                "title": row["title"],
                "created_at": row["created_at"],
                "updated_at": row["updated_at"],
                "running": row["running_run_id"] is not None,
                "running_run_id": row["running_run_id"],
                "last_run_status": row["last_run_status"],
                "writes": writes,
                "deletes": deletes,
            }
        )
    next_cur = encode_cursor(items_rows[-1]["updated_at"], items_rows[-1]["id"]) if len(rows) > limit else None
    return {"items": dream_items, "next_cursor": next_cur}
