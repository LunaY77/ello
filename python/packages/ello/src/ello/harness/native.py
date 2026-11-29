"""以持久化 Session 执行原生运行。"""

import asyncio
import json
from collections.abc import Callable
from dataclasses import replace
from functools import partial
from typing import Literal
from uuid import uuid4

from loguru import logger

from ello.core.hooks import SessionHook
from ello.services.permissions import ApprovalExecution
from ello_agent import AgentDefinition, AgentEvent, AgentRuntime, UsageTotals
from ello_agent.environment import Environment, LocalEnvironment
from ello_agent.errors import ElloError, ImageInputUnsupportedError, SessionNotFoundError, ToolTimeoutError
from ello_agent.events import ModelCompleted, ModelRetrying, ModelStream, RunCancelled, RunCompleted, RunFailed
from ello_agent.images import IMAGE_OMITTED
from ello_agent.messages import JsonObject, is_image_part, text_part
from ello_agent.session import Session, SessionDeps, SessionObserver, SessionRecord
from ello_agent.tools import AnyTool, FileReadState, ToolContext, ToolGate

from . import HarnessRequest, HarnessResult, ModelEvent, RunInput


class _Observer:
    def __init__(self, tick: Callable[[], None], trace: SessionObserver | None = None):
        self.tick = tick
        self.trace = trace

    def record(self, record: SessionRecord) -> None:
        self.tick()
        if self.trace is not None:
            self.trace.record(record)

    def emit(self, event: AgentEvent) -> None:
        if self.trace is not None:
            self.trace.emit(event)


class NativeHarness:
    name: Literal["native", "claude-code", "antigravity"] = "native"

    def __init__(
        self,
        deps: SessionDeps,
        record: Callable[[str], None],
        tools: Callable[[HarnessRequest], tuple[AnyTool, ...]],
        gate: Callable[[HarnessRequest], ToolGate],
        tracing: SessionHook | None = None,
    ):
        self.tools, self.gate = tools, gate
        self.deps, self.record = deps, record
        self.tracing = tracing

    def _session_deps(self, request: HarnessRequest) -> SessionDeps:
        extra = self.tools(request)
        names = tuple(dict.fromkeys([*(request.definition.tools or ()), *(t.name for t in extra)]))

        async def runtime(environment: Environment) -> AgentRuntime:
            base = await self.deps.runtime(environment)
            return replace(base, tools=(*base.tools, *extra), tool_gate=self.gate(request))

        class Catalog:
            def load(self, ref: str) -> AgentDefinition:
                return request.definition.model_copy(update={"tools": names}) if extra else request.definition

        return replace(
            self.deps,
            definitions=Catalog(),
            runtime=runtime,
            environment=partial(LocalEnvironment, env=request.boundary.env, roots=request.boundary.roots),
        )

    async def execute(self, request: HarnessRequest, call: JsonObject, read_version: str | None) -> ApprovalExecution:
        """在会话自己的工具目录和执行边界内执行；后台 bash 按原命令的前台超时执行。"""
        deps = self._session_deps(request)
        await deps.store.get_session(request.session_id)
        env = deps.environment(request.cwd)
        try:
            runtime = await deps.runtime(env)
            definition = deps.definitions.load(request.definition.name).with_defaults(runtime.defaults)
            tool_name = call.get("name")
            call_id = call.get("call_id")
            raw_args = call.get("arguments")
            if not isinstance(tool_name, str) or not isinstance(call_id, str):
                return ApprovalExecution(False, "执行失败：审批调用缺少工具名称或调用编号。")
            tool = runtime.select_tools(definition.tools or ()).get(tool_name)
            if tool is None:
                return ApprovalExecution(False, "执行失败：当前会话不再提供这个工具。")
            ctx = ToolContext(
                uuid4().hex,
                runtime.task_registry,
                FileReadState(json.loads(read_version) if read_version else None),
                env,
                session_id=request.session_id,
                library=runtime.library,
                web_search=runtime.web_search,
                call_id=call_id,
            )
            args = tool.args_type.model_validate_json(raw_args if isinstance(raw_args, str) and raw_args else "{}")
            # 后台任务和进程句柄属于发起它们的 Agent，不能交给下一次运行接管。
            if tool.name == "bash" and bool(getattr(args, "run_in_background", False)):
                try:
                    result = tool.to_content(await tool.call(args, ctx))
                    return ApprovalExecution(True, f"按前台执行：{result}")
                except ElloError as exc:
                    return ApprovalExecution(False, f"按前台执行失败（{exc.code.value}）：{exc.message}")
            work = await tool.start(args, ctx, uuid4().hex)
            deadline = asyncio.timeout(tool.timeout)
            try:
                async with deadline:
                    if work is not None:
                        return ApprovalExecution(True, await work())
                    result = tool.to_content(await tool.call(args, ctx))
                    return ApprovalExecution(
                        True, result if isinstance(result, str) else json.dumps(result, ensure_ascii=False)
                    )
            except TimeoutError:
                if deadline.expired():
                    raise ToolTimeoutError() from None
                raise
        finally:
            await env.aclose()

    async def start(self, request: HarnessRequest) -> "NativeRun":
        deps = self._session_deps(request)
        observer = _Observer(lambda: self.record(request.session_id))
        try:
            session = await Session.resume(deps, request.session_id, observer=observer)
        except SessionNotFoundError:
            session = await Session.create(
                deps, cwd=request.cwd, agent=request.definition.name, session_id=request.session_id, observer=observer
            )
            observer.tick()
        if self.tracing is not None:
            observer.trace = self.tracing.attach(request.session_id, session.definition)
        return NativeRun(session, request, tracing=self.tracing)


class NativeRun:
    def __init__(self, session: Session, request: HarnessRequest, *, tracing: SessionHook | None = None):
        self.session, self.request = session, request
        self.tracing = tracing
        self.started = asyncio.Event()
        self._closing = False
        self.task = asyncio.create_task(self._drive())

    async def steer(self, item: RunInput) -> bool:
        if self._closing or self.task.done():
            return False
        await self._enqueue(item)
        return True

    async def _enqueue(self, item: RunInput) -> None:
        try:
            await self.session.steer(item.content, idempotency_id=item.input_id)
        except ImageInputUnsupportedError as exc:
            if isinstance(item.content, str):
                raise TypeError("Unexpected ImageInputUnsupportedError for string input") from exc
            parts = [text_part(IMAGE_OMITTED) if is_image_part(p) else p for p in item.content]
            await self.session.steer(parts, idempotency_id=item.input_id)

    async def cancel(self) -> None:
        await self.started.wait()
        await self.session.cancel()

    async def result(self) -> HarnessResult:
        return await self.task

    @staticmethod
    def _forward_model_event(event: AgentEvent, req: HarnessRequest, draft: bool) -> bool:
        if not req.model:
            return draft
        if isinstance(event, ModelStream):
            req.model(ModelEvent(event.kind, event.item_index, event.text))
            return True
        if isinstance(event, ModelRetrying):
            req.model(ModelEvent("retry"))
            return False
        if isinstance(event, ModelCompleted):
            req.model(ModelEvent("end"))
            return False
        return draft

    async def _drive(self) -> HarnessResult:
        req = self.request
        draft = False
        result = HarnessResult("failed", None, req.session_id, UsageTotals(), "A0001", "Internal error")
        try:
            for item in req.inputs:
                await self._enqueue(item)
            async for event in self.session.stream(None, run_id=req.run_id):
                self.started.set()
                draft = self._forward_model_event(event, req, draft)
                if isinstance(event, RunCompleted):
                    result = HarnessResult("completed", event.result.output, req.session_id, event.result.usage)
                elif isinstance(event, RunFailed):
                    result = HarnessResult(
                        "failed",
                        None,
                        req.session_id,
                        UsageTotals(),
                        event.error.code.value,
                        event.error.default_message,
                    )
                elif isinstance(event, RunCancelled):
                    result = HarnessResult("cancelled", None, req.session_id, UsageTotals())
        except ElloError as exc:
            logger.warning("Native run failed with {}: {}", exc.code.value, exc.message)
            result = HarnessResult("failed", None, req.session_id, UsageTotals(), exc.code.value, exc.default_message)
        except Exception:
            logger.exception("Native run failed with unexpected error")
        finally:
            self._closing = True
            self.started.set()
            self.session.withdraw_inputs()
            try:
                await self.session.close()
            finally:
                if self.tracing is not None:
                    self.tracing.closed(req.session_id, deleted=False)
                if draft and req.model:
                    req.model(ModelEvent("end"))
        return result
