"""运行 Antigravity（agy CLI），按持久化顺序记录输入、原始输出和结束状态。"""

import asyncio
import json
import os
import re
import shutil
from dataclasses import dataclass, field
from pathlib import Path
from typing import Literal, cast

from loguru import logger

from ello.core.antigravity_config import AntigravityConfig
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
from .raw import ANTIGRAVITY_FORMAT, RawWriter

_deadline = asyncio.timeout
GRACE = 10
_FEEDBACK_RE = re.compile(r"<feedback>.*?</feedback>", re.DOTALL)


def resolve_antigravity_bin(binary: str, path: str | None = None) -> str:
    """解析 agy 可执行文件路径；未在 PATH 找到默认 agy 时回退检查 ~/.local/bin/agy。"""
    resolved = shutil.which(binary, path=path)
    if resolved:
        return resolved
    if binary == "agy":
        candidate = Path.home() / ".local" / "bin" / "agy"
        if candidate.is_file() and os.access(candidate, os.X_OK):
            return str(candidate)
    return binary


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


def _empty_str_list() -> list[str]:
    return []


def _empty_int_set() -> set[int]:
    return set()


@dataclass
class _StreamState:
    result_payload: dict[str, object] | None = None
    text_chunks: list[str] = field(default_factory=_empty_str_list)
    tool_steps: set[int] = field(default_factory=_empty_int_set)
    requests: int = 0
    prompt_tokens: int = 0
    completion_tokens: int = 0
    cache_read_tokens: int = 0
    cache_write_tokens: int = 0

    def add_usage(self, raw_usage: object) -> None:
        if not isinstance(raw_usage, dict):
            return
        usage_map = cast(dict[str, object], raw_usage)
        self.requests += 1
        self.prompt_tokens += _int_field(usage_map, "input_tokens")
        self.completion_tokens += _int_field(usage_map, "output_tokens")
        self.cache_read_tokens += _int_field(usage_map, "cache_read_tokens") or _int_field(
            usage_map, "cache_read_input_tokens"
        )
        self.cache_write_tokens += _int_field(usage_map, "cache_creation_input_tokens")

    def to_usage(self, fallback_payload: dict[str, object]) -> UsageTotals:
        if self.requests > 0:
            return UsageTotals(
                requests=self.requests,
                tool_calls=len(self.tool_steps),
                prompt_tokens=self.prompt_tokens,
                completion_tokens=self.completion_tokens,
                cache_read_tokens=self.cache_read_tokens,
                cache_write_tokens=self.cache_write_tokens,
            )
        raw_usage = fallback_payload.get("usage")
        usage_map = cast(dict[str, object], raw_usage) if isinstance(raw_usage, dict) else {}
        return UsageTotals(
            requests=_int_field(fallback_payload, "num_turns"),
            tool_calls=len(self.tool_steps),
            prompt_tokens=_int_field(usage_map, "input_tokens"),
            completion_tokens=_int_field(usage_map, "output_tokens"),
            cache_read_tokens=_int_field(usage_map, "cache_read_tokens")
            or _int_field(usage_map, "cache_read_input_tokens"),
            cache_write_tokens=_int_field(usage_map, "cache_creation_input_tokens"),
        )


class AntigravityHarness:
    """外部 Antigravity（agy CLI）Harness 适配器。"""

    name: Literal["native", "claude-code", "antigravity"] = "antigravity"

    def __init__(self, db: Database, store: JsonlSessionStore, config: AntigravityConfig) -> None:
        self.db, self.store, self.config = db, store, config

    async def start(self, request: HarnessRequest) -> "AntigravityRun":
        """打开或创建会话并启动 Antigravity 子进程运行。"""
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
                    model=self.config.model or "antigravity",
                    harness="antigravity",
                )
            )
        else:
            for ended in interruption_repairs(records, at=self.db.clock()).runs:
                writer.write(ended)
        try:
            writer.write(RunStartedData(run_id=request.run_id, at=self.db.clock()))
            await writer.sync()
            return AntigravityRun(self, request, writer)
        except BaseException:
            await writer.close()
            raise


class AntigravityRun:
    """单次 Antigravity（agy CLI）子进程运行句柄。"""

    def __init__(self, harness: AntigravityHarness, req: HarnessRequest, writer: SessionWriter) -> None:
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

    def _build_prompt(self, user_text: str) -> str:
        prompt = self.req.definition.prompt.strip()
        if self.ref is None:
            if prompt and user_text:
                return f"{prompt}\n\n{user_text}"
            return prompt or user_text
        match = _FEEDBACK_RE.search(prompt)
        if match:
            feedback = match.group(0)
            return f"{feedback}\n\n{user_text}" if user_text else feedback
        return user_text

    def _build_argv(self, prompt_text: str) -> list[str]:
        req = self.req
        cfg = self.harness.config
        binary = resolve_antigravity_bin(cfg.bin, req.boundary.env.get("PATH"))
        argv = [
            binary,
            "--output-format",
            "stream-json",
            "--input-format",
            "text",
        ]
        if cfg.dangerously_skip_permissions:
            argv.append("--dangerously-skip-permissions")
        else:
            argv += ["--mode", cfg.mode]
        if cfg.model:
            argv += ["--model", cfg.model]
        if cfg.effort:
            argv += ["--effort", cfg.effort]
        if self.ref:
            argv += ["--conversation", self.ref]
        for root in req.boundary.roots:
            if root != req.cwd:
                argv += ["--add-dir", str(root)]
        argv.append(f"-p={prompt_text}")
        return argv

    async def _update_ref(self, conv_id: object) -> None:
        if isinstance(conv_id, str) and conv_id and conv_id != self.ref:
            self.ref = conv_id
            await self.sessions.update_harness_ref(self.req.session_id, self.ref, touch=False)

    def _record_step_update(self, obj: dict[str, object], state: _StreamState) -> None:
        raw_step = obj.get("step_update")
        if not isinstance(raw_step, dict):
            return
        step = cast(dict[str, object], raw_step)
        delta = step.get("text_delta")
        if isinstance(delta, str) and delta:
            state.text_chunks.append(delta)
        step_type = step.get("step_type")
        step_state = step.get("state")
        if step_type == "tool" and step_state in {"DONE", "ERROR"}:
            idx = step.get("step_index")
            if isinstance(idx, int) and not isinstance(idx, bool):
                state.tool_steps.add(idx)
        state.add_usage(step.get("usage"))

    async def _consume_stdout(self, stdout: asyncio.StreamReader, raw: RawWriter) -> _StreamState:
        req = self.req
        state = _StreamState()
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
            event = obj.get("event")
            if event == "init":
                await self._update_ref(obj.get("conversation_id"))
            elif event == "step_update":
                self._record_step_update(obj, state)
            elif event == "result":
                raw_result = obj.get("result")
                if isinstance(raw_result, dict):
                    state.result_payload = cast(dict[str, object], raw_result)
        return state

    async def _record_inputs(self) -> None:
        req = self.req
        for item in req.inputs:
            self.writer.append(Message.user(_text(item), input_id=item.input_id, run_id=req.run_id))
        await self.writer.sync()
        await self.db.notify("session", req.session_id)

    async def _exchange(self, p: asyncio.subprocess.Process, raw: RawWriter) -> HarnessResult:
        if p.stdout is None:
            raise RuntimeError("Antigravity 子进程 stdout 管道未就绪")
        await self._record_inputs()
        state = await self._consume_stdout(p.stdout, raw)
        code = await p.wait()
        payload = state.result_payload
        if payload is None:
            return HarnessResult(
                "failed", None, self.ref, UsageTotals(), "B2201", f"退出码 {code}: {self._safe(self.stderr)[-500:]}"
            )
        await self._update_ref(payload.get("conversation_id"))
        usage = state.to_usage(payload)
        status_val = payload.get("status")
        final = str(payload.get("response") or "") or "".join(state.text_chunks)
        if status_val == "SUCCESS" and code == 0:
            return HarnessResult("completed", final or None, self.ref, usage)
        err = str(payload.get("error") or final or self.stderr or "")
        reason = str(payload.get("finished_reason") or status_val or f"exit_{code}")
        return HarnessResult("failed", None, self.ref, usage, "B2201", f"{reason}: {self._safe(err)[:500]}")

    def _effective_timeout(self) -> float | None:
        limits = [v for v in (self.req.definition.max_runtime, self.harness.config.timeout) if v > 0]
        return min(limits) if limits else None

    async def _launch_and_run(self, raw: RawWriter) -> tuple[HarnessResult, asyncio.Task[None] | None]:
        req = self.req
        user_text = "\n\n".join(_text(item) for item in req.inputs)
        argv = self._build_argv(self._build_prompt(user_text))
        p = self.proc = await asyncio.create_subprocess_exec(
            *argv,
            start_new_session=True,
            cwd=req.cwd,
            env=dict(req.boundary.env, ELLO_SESSION_ID=req.session_id, ELLO_RUN_ID=req.run_id),
            stdin=asyncio.subprocess.DEVNULL,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.PIPE,
            limit=32 * 1024 * 1024,
        )
        await self.runs.set_harness_pid(req.run_id, p.pid)
        logger.info("Antigravity 子进程已启动 (run_id={}, session_id={}, pid={})", req.run_id, req.session_id, p.pid)
        if p.stderr is None:
            return (
                HarnessResult("failed", None, self.ref, UsageTotals(), "B2201", "Antigravity stderr 管道未就绪"),
                None,
            )
        errors = asyncio.create_task(self._errors(p.stderr))
        if self.cancelled:
            await self._stop()
            return HarnessResult("cancelled", None, self.ref, UsageTotals()), errors
        async with _deadline(self._effective_timeout()):
            outcome = await self._exchange(p, raw)
        return outcome, errors

    async def _drive(self) -> HarnessResult:
        req = self.req
        raw: RawWriter | None = None
        errors: asyncio.Task[None] | None = None
        try:
            if self.cancelled:
                logger.info("Antigravity 运行启动前已取消 (run_id={}, session_id={})", req.run_id, req.session_id)
                outcome = HarnessResult("cancelled", None, self.ref, UsageTotals())
            else:
                raw_path = self.harness.store.path(req.session_id).with_suffix(".raw.jsonl")
                raw = await asyncio.to_thread(
                    RawWriter, raw_path, self.db, req.session_id, req.run_id, raw_format=ANTIGRAVITY_FORMAT
                )
                outcome, errors = await self._launch_and_run(raw)
        except TimeoutError:
            logger.warning("Antigravity run {} timed out", req.run_id)
            outcome = HarnessResult("failed", None, self.ref, UsageTotals(), "B2004", "运行超时")
        except Exception:  # 外部进程异常统一收敛为运行失败结果
            logger.exception("Antigravity run {} failed", req.run_id)
            outcome = HarnessResult(
                "failed", None, self.ref, UsageTotals(), "B2201", "无法执行 Antigravity 或读取其输出"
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
            logger.warning("Antigravity stderr (run_id={}): {}", self.req.run_id, self._safe(self.stderr))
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
