"""运行 Claude Code，按持久化顺序记录输入、原始输出和结束状态。"""

import asyncio
import json
import re
from typing import Literal, cast

from loguru import logger

from ello.db import Database
from ello.repositories import RunRepository, SessionRepository
from ello_agent import UsageTotals
from ello_agent.environment import stop_process_group
from ello_agent.errors import ErrorCode, SessionNotFoundError
from ello_agent.messages import AssistantMessageItem, InputTextPart, ItemMeta, Message, OutputTextPart
from ello_agent.session import (
    JsonlSessionStore,
    RunEndedData,
    RunStartedData,
    SessionHeader,
    SessionWriter,
    interruption_repairs,
)

from . import HarnessRequest, HarnessResult, RunInput
from .raw import RawWriter

_deadline = asyncio.timeout
GRACE = 10


def _text(item: RunInput) -> str:
    if isinstance(item.content, str):
        return item.content
    lines: list[str] = []
    for part in item.content:
        if isinstance(part, InputTextPart):
            lines.append(part.text)
        elif isinstance(part, dict) and part.get("type") == "input_text":
            lines.append(str(part.get("text", "")))
        elif isinstance(part, dict):
            lines.append("[image] " + str(part.get("path", "")))
        else:
            lines.append("[image]")
    return "\n".join(lines)


def _int_field(mapping: dict[str, object], key: str) -> int:
    val = mapping.get(key)
    return val if isinstance(val, int) and not isinstance(val, bool) else 0


class ClaudeCodeHarness:
    """外部 Claude Code Harness 适配器。"""

    name: Literal["native", "claude-code", "antigravity"] = "claude-code"

    def __init__(self, db: Database, store: JsonlSessionStore, binary: str) -> None:
        self.db, self.store, self.binary = db, store, binary

    async def start(self, request: HarnessRequest) -> "ClaudeRun":
        """打开或创建会话并启动 Claude Code 子进程运行。"""
        sid = request.session_id
        try:
            writer, records = await self.store.open(sid)
        except SessionNotFoundError:
            writer = await self.store.create(
                SessionHeader(
                    id=sid,
                    created_at=self.db.clock(),
                    cwd=str(request.cwd),
                    agent=request.definition.name,
                    model="claude-code",
                    harness="claude-code",
                )
            )
        else:
            for ended in interruption_repairs(records, at=self.db.clock()).runs:
                writer.write(ended)
        try:
            writer.write(RunStartedData(run_id=request.run_id, at=self.db.clock()))
            await writer.sync()
            return ClaudeRun(self, request, writer)
        except BaseException:
            await writer.close()
            raise


class ClaudeRun:
    """单次 Claude Code 子进程运行句柄。"""

    def __init__(self, harness: ClaudeCodeHarness, req: HarnessRequest, writer: SessionWriter) -> None:
        self.harness, self.req, self.writer = harness, req, writer
        self.db = harness.db
        self.sessions = SessionRepository(self.db)
        self.runs = RunRepository(self.db)
        self.proc: asyncio.subprocess.Process | None = None
        self.ref = req.harness_ref
        self.stop_task: asyncio.Task[None] | None = None
        self.cancelled = False
        self.stderr = ""
        self.task = asyncio.create_task(self._drive())

    async def steer(self, item: RunInput) -> bool:
        """外部 Harness 不支持运行中插话。"""
        return False

    async def _stop(self) -> None:
        p = self.proc
        if p is None or p.returncode is not None:
            return
        if self.stop_task is None:
            self.stop_task = asyncio.create_task(stop_process_group(p.pid, GRACE))
        await asyncio.shield(self.stop_task)
        await p.wait()

    async def cancel(self) -> None:
        """取消当前外部运行并终止子进程组。"""
        self.cancelled = True
        await self._stop()

    async def result(self) -> HarnessResult:
        """等待运行结束并返回结果。"""
        return await self.task

    async def _errors(self, stream: asyncio.StreamReader) -> None:
        while chunk := await stream.read(8192):
            self.stderr = (self.stderr + chunk.decode(errors="replace"))[-4000:]

    _MIN_SECRET_LEN = 6

    def _safe(self, text: str) -> str:
        text = re.sub(r"sk-[A-Za-z0-9_-]+", "sk-***", text)
        secrets = [
            value
            for key, value in self.req.boundary.env.items()
            if len(value) >= self._MIN_SECRET_LEN
            and any(marker in key.upper() for marker in ("KEY", "TOKEN", "SECRET", "PASSWORD"))
        ]
        for secret in sorted(secrets, key=len, reverse=True):
            text = text.replace(secret, "***")
        return text

    def _build_argv(self) -> list[str]:
        req = self.req
        argv = [
            self.harness.binary,
            "-p",
            "--output-format",
            "stream-json",
            "--verbose",
            "--input-format",
            "text",
            "--permission-mode",
            "bypassPermissions",
        ]
        if self.ref:
            argv += ["--resume", self.ref]
        for root in req.boundary.roots:
            if root != req.cwd:
                argv += ["--add-dir", str(root)]
        argv += ["--append-system-prompt", req.definition.prompt]
        return argv

    async def _consume_stdout(self, stdout: asyncio.StreamReader, raw: RawWriter) -> dict[str, object] | None:
        req = self.req
        result: dict[str, object] | None = None
        async for line in stdout:
            text = line.decode(errors="replace").rstrip("\r\n")
            try:
                parsed: object = json.loads(text)
            except ValueError:
                parsed = None
            if not isinstance(parsed, dict):
                await raw.append(text)
                continue
            obj = cast(dict[str, object], parsed)
            await raw.append(obj)
            if req.raw:
                req.raw(obj)
            if obj.get("type") == "system" and obj.get("subtype") == "init":
                sid_ref = obj.get("session_id")
                if isinstance(sid_ref, str):
                    self.ref = sid_ref
                    await self.sessions.update_harness_ref(req.session_id, self.ref, touch=False)
            elif obj.get("type") == "result":
                result = obj
        return result

    async def _exchange(self, p: asyncio.subprocess.Process, raw: RawWriter) -> HarnessResult:
        req = self.req
        if p.stdin is None or p.stdout is None:
            raise RuntimeError("Claude Code 子进程管道未就绪")
        inputs = [_text(i) for i in req.inputs]
        p.stdin.write("\n\n".join(inputs).encode())
        await p.stdin.drain()
        p.stdin.close()
        await p.stdin.wait_closed()
        for item, text in zip(req.inputs, inputs, strict=True):
            self.writer.append(Message.user(text, input_id=item.input_id, run_id=req.run_id))
        await self.writer.sync()
        await self.db.notify("session", req.session_id)
        result = await self._consume_stdout(p.stdout, raw)
        code = await p.wait()
        if result is None:
            return HarnessResult(
                "failed", None, self.ref, UsageTotals(), "B2201", f"退出码 {code}: {self._safe(self.stderr)[-500:]}"
            )
        raw_usage = result.get("usage")
        usage_map = cast(dict[str, object], raw_usage) if isinstance(raw_usage, dict) else {}
        usage = UsageTotals(
            requests=_int_field(result, "num_turns"),
            prompt_tokens=_int_field(usage_map, "input_tokens"),
            completion_tokens=_int_field(usage_map, "output_tokens"),
            cache_read_tokens=_int_field(usage_map, "cache_read_input_tokens"),
            cache_write_tokens=_int_field(usage_map, "cache_creation_input_tokens"),
        )
        final = str(result.get("result") or "")
        if result.get("subtype") == "success" and not result.get("is_error"):
            return HarnessResult("completed", final or None, self.ref, usage)
        return HarnessResult(
            "failed", None, self.ref, usage, "B2201", f"{result.get('subtype')}: {self._safe(final)[:500]}"
        )

    async def _launch_and_run(self, raw: RawWriter) -> tuple[HarnessResult, asyncio.Task[None] | None]:
        req = self.req
        argv = self._build_argv()
        p = self.proc = await asyncio.create_subprocess_exec(
            *argv,
            start_new_session=True,
            cwd=req.cwd,
            env=dict(req.boundary.env, ELLO_SESSION_ID=req.session_id, ELLO_RUN_ID=req.run_id),
            stdin=asyncio.subprocess.PIPE,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.PIPE,
            limit=32 * 1024 * 1024,
        )
        await self.runs.set_harness_pid(req.run_id, p.pid)
        logger.info("Claude Code 子进程已启动 (run_id={}, session_id={}, pid={})", req.run_id, req.session_id, p.pid)
        if p.stderr is None:
            return (
                HarnessResult("failed", None, self.ref, UsageTotals(), "B2201", "Claude Code stderr 管道未就绪"),
                None,
            )
        errors = asyncio.create_task(self._errors(p.stderr))
        if self.cancelled:
            await self._stop()
            return HarnessResult("cancelled", None, self.ref, UsageTotals()), errors
        async with _deadline(req.definition.max_runtime if req.definition.max_runtime > 0 else None):
            outcome = await self._exchange(p, raw)
        return outcome, errors

    async def _drive(self) -> HarnessResult:
        req = self.req
        raw: RawWriter | None = None
        errors: asyncio.Task[None] | None = None
        try:
            if self.cancelled:
                logger.info("Claude Code 运行启动前已取消 (run_id={}, session_id={})", req.run_id, req.session_id)
                outcome = HarnessResult("cancelled", None, self.ref, UsageTotals())
            else:
                raw_path = self.harness.store.path(req.session_id).with_suffix(".raw.jsonl")
                raw = await asyncio.to_thread(RawWriter, raw_path, self.db, req.session_id, req.run_id)
                outcome, errors = await self._launch_and_run(raw)
        except TimeoutError:
            logger.warning("Claude Code run {} timed out", req.run_id)
            outcome = HarnessResult("failed", None, self.ref, UsageTotals(), "B2004", "运行超时")
        except Exception:  # 外部进程异常统一收敛为运行失败结果
            logger.exception("Claude Code run {} failed", req.run_id)
            outcome = HarnessResult(
                "failed", None, self.ref, UsageTotals(), "B2201", "无法执行 Claude Code 或读取其输出"
            )
        finally:
            await self._cleanup_run(errors, raw)
        if self.cancelled:
            outcome = HarnessResult("cancelled", None, self.ref, UsageTotals())
        self._record_outcome(outcome)
        await self.writer.close()
        return outcome

    async def _cleanup_run(self, errors: asyncio.Task[None] | None, raw: RawWriter | None) -> None:
        async def drain() -> None:
            if self.proc and self.proc.stdout:
                while await self.proc.stdout.read(65536):
                    pass

        await asyncio.gather(self._stop(), drain())
        if errors:
            await errors
        if self.stderr:
            logger.warning("Claude Code stderr (run_id={}): {}", self.req.run_id, self._safe(self.stderr))
        if raw:
            await raw.close()

    def _record_outcome(self, outcome: HarnessResult) -> None:
        req = self.req
        if outcome.final_text:
            self.writer.append(
                Message(
                    item=AssistantMessageItem(content=[OutputTextPart(text=outcome.final_text)]),
                    meta=ItemMeta(run_id=req.run_id),
                )
            )
        self.writer.write(
            RunEndedData(
                run_id=req.run_id,
                at=self.db.clock(),
                status=outcome.status,
                usage=outcome.usage if outcome.status == "completed" else None,
                error_code=ErrorCode(outcome.error_code) if outcome.error_code else None,
                error_message=outcome.error_message,
            )
        )
