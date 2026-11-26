"""主人经 HTTP 管理记忆和两份用户指令。"""

import asyncio
import errno
import hashlib
import os
import stat
import threading
from pathlib import Path
from tempfile import NamedTemporaryFile

from pydantic import ValidationError
from starlette.requests import Request
from starlette.responses import Response
from starlette.routing import Route

from ello.services.shell import Shell
from ello_agent.errors import MemoryConflictError, MemoryInvalidError, MemoryLimitError, MemoryNotFoundError
from ello_agent.memory import LoadedTopic, TopicDraft, valid_name

from .api import Fault, JSONResponse, body

_FILES = {"agents_md": "AGENTS.md", "ello_md": "ELLO.md"}


def _instruction(path: Path) -> dict:
    try:
        fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
    except FileNotFoundError:
        return {"text": "", "revision": None}
    except OSError as exc:
        if exc.errno == errno.ELOOP:
            raise Fault(400, "B2303", "Not a regular instruction file") from None
        raise
    with os.fdopen(fd, "rb") as file:
        if not stat.S_ISREG(os.fstat(fd).st_mode):
            raise Fault(400, "B2303", "Not a regular instruction file")
        data = file.read()
    return {"text": data.decode(errors="replace"), "revision": hashlib.sha256(data).hexdigest()[:12]}


def _loaded(value: LoadedTopic) -> dict:
    return value.topic.model_dump(mode="json", exclude={"project"}) | {"body": value.body}


def _revision(data: dict) -> str | None:
    if "expected_revision" not in data or not isinstance(data["expected_revision"], str | None):
        raise Fault(400, "B2303", "Invalid expected_revision")
    return data["expected_revision"]


def memory_routes(shell: Shell) -> tuple[Route, ...]:
    """复用外壳鉴权、停写检查和统一的变化通知。"""
    store = shell.assembly.library.memory()
    instruction_lock = threading.Lock()

    async def memory(r: Request):
        if not shell.config.memory.enabled:
            raise Fault(409, "B2306", "Memory is disabled")
        name = r.path_params.get("name")
        try:
            if name is None:
                result = await store.list()
                return JSONResponse(result.model_dump(mode="json", exclude={"topics": {"__all__": {"project"}}}))
            if not valid_name(name):
                raise Fault(400, "B2303", "Invalid or reserved topic name")
            if r.method in {"GET", "HEAD"}:
                return JSONResponse(_loaded(await store.read(name)))
            if r.method == "DELETE":
                expected = r.query_params.get("expected_revision")
                if expected is None:
                    raise Fault(400, "B2303", "Missing expected_revision")
                await store.delete(name, expected_revision=expected)
                return Response(status_code=204)
            data = await body(r)
            revision = _revision(data)
            if data.keys() != {"description", "type", "body", "expected_revision"}:
                raise Fault(400, "B2303", "Invalid topic fields")
            draft = TopicDraft(name=name, description=data["description"], type=data["type"], body=data["body"])
            return JSONResponse(_loaded(await store.write_topic(draft, expected_revision=revision)))
        except (MemoryNotFoundError, MemoryConflictError, MemoryInvalidError, MemoryLimitError) as exc:
            status = (
                404 if isinstance(exc, MemoryNotFoundError) else 409 if isinstance(exc, MemoryConflictError) else 400
            )
            raise Fault(status, exc.code.value, exc.default_message) from None
        except (ValidationError, UnicodeError):
            raise Fault(400, "B2303", "Invalid topic") from None

    async def instructions(r: Request):
        if r.method in {"GET", "HEAD"}:
            return JSONResponse(
                await asyncio.to_thread(lambda: {k: _instruction(shell.home / v) for k, v in _FILES.items()})
            )
        key = r.path_params["name"]
        if key not in _FILES:
            raise Fault(404, "A0007", "Unknown instruction file")
        path = shell.home / _FILES[key]
        data = await body(r)
        expected = _revision(data)
        if data.keys() != {"text", "expected_revision"} or not isinstance(data["text"], str):
            raise Fault(400, "B2303", "Invalid instruction fields")
        try:
            content = data["text"].encode()
        except UnicodeError:
            raise Fault(400, "B2303", "Invalid instruction text") from None

        def update():
            with instruction_lock:
                if _instruction(path)["revision"] != expected:
                    raise Fault(409, "B2302", "Instruction revision conflict")
                with NamedTemporaryFile(dir=shell.home, delete=False) as tmp:
                    try:
                        tmp.write(content)
                        tmp.flush()
                        os.fsync(tmp.fileno())
                        os.replace(tmp.name, path)
                    finally:
                        Path(tmp.name).unlink(missing_ok=True)
                return {"text": data["text"], "revision": hashlib.sha256(content).hexdigest()[:12]}

        result = await asyncio.to_thread(update)
        if result["revision"] != expected:
            await shell.db.notify("memory", key)
        return JSONResponse(result)

    return (
        Route("/v1/memory", memory),
        Route("/v1/memory/{name:path}", memory, methods=["GET", "PUT", "DELETE"]),
        Route("/v1/instructions", instructions),
        Route("/v1/instructions/{name}", instructions, methods=["PUT"]),
    )
