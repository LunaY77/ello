"""以持久化 Session 执行原生运行。"""

import asyncio
from collections.abc import Callable
from dataclasses import replace
from functools import partial
from typing import Literal

from ello_agent import AgentDefinition, AgentEvent, UsageTotals
from ello_agent.environment import Environment, LocalEnvironment
from ello_agent.errors import ElloError, ImageInputUnsupportedError, SessionNotFoundError
from ello_agent.events import ModelCompleted, ModelRetrying, ModelStream, RunCancelled, RunCompleted, RunFailed
from ello_agent.images import IMAGE_OMITTED
from ello_agent.messages import text_part
from ello_agent.session import Session, SessionDeps, SessionRecord
from ello_agent.tools import AnyTool

from . import HarnessRequest, HarnessResult, ModelEvent, RunInput


class _Observer:
    def __init__(self, tick: Callable[[], None]):
        self.tick = tick

    def record(self, record: SessionRecord) -> None:
        self.tick()

    def emit(self, event: AgentEvent) -> None:
        pass


class NativeHarness:
    name: Literal["native", "claude-code"] = "native"

    def __init__(
        self, deps: SessionDeps, record: Callable[[str], None], tools: Callable[[HarnessRequest], tuple[AnyTool, ...]]
    ):
        self.tools = tools
        self.deps, self.record = deps, record

    async def start(self, request: HarnessRequest) -> "NativeRun":
        extra = self.tools(request)
        names = tuple(dict.fromkeys([*(request.definition.tools or ()), *(t.name for t in extra)]))

        async def runtime(environment: Environment):
            base = await self.deps.runtime(environment)
            return replace(base, tools=(*base.tools, *extra))

        class Catalog:
            def load(self, ref: str) -> AgentDefinition:
                return request.definition.model_copy(update={"tools": names}) if extra else request.definition

        deps = replace(
            self.deps,
            definitions=Catalog(),
            runtime=runtime,
            environment=partial(LocalEnvironment, env=request.boundary.env, roots=request.boundary.roots),
        )
        observer = _Observer(lambda: self.record(request.session_id))
        try:
            session = await Session.resume(deps, request.session_id, observer=observer)
        except SessionNotFoundError:
            session = await Session.create(
                deps, cwd=request.cwd, agent=request.definition.name, session_id=request.session_id, observer=observer
            )
            observer.tick()
        run = NativeRun(session, request)
        return run


class NativeRun:
    def __init__(self, session: Session, request: HarnessRequest):
        self.session, self.request = session, request
        self.started = asyncio.Event()
        self.task = asyncio.create_task(self._drive())

    async def steer(self, item: RunInput) -> bool:
        if self.task.done():
            return False
        await self._enqueue(item)
        return True

    async def _enqueue(self, item: RunInput) -> None:
        try:
            await self.session.steer(item.content, idempotency_id=item.input_id)
        except ImageInputUnsupportedError:
            assert not isinstance(item.content, str)
            parts = [text_part(IMAGE_OMITTED) if p["type"] == "input_image" else p for p in item.content]
            await self.session.steer(parts, idempotency_id=item.input_id)

    async def cancel(self) -> None:
        await self.started.wait()
        await self.session.cancel()

    async def result(self) -> HarnessResult:
        return await self.task

    async def _drive(self) -> HarnessResult:
        req = self.request
        draft = False
        result = HarnessResult("failed", None, req.session_id, UsageTotals(), "A0001", "Internal error")
        try:
            for item in req.inputs:
                await self._enqueue(item)
            async for event in self.session.stream(None, run_id=req.run_id):
                self.started.set()
                if req.model:
                    if isinstance(event, ModelStream):
                        req.model(ModelEvent(event.kind, event.item_index, event.text))
                        draft = True
                    elif isinstance(event, ModelRetrying):
                        req.model(ModelEvent("retry"))
                        draft = False
                    elif isinstance(event, ModelCompleted):
                        req.model(ModelEvent("end"))
                        draft = False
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
            result = HarnessResult("failed", None, req.session_id, UsageTotals(), exc.code.value, exc.default_message)
        except Exception:
            pass
        finally:
            self.started.set()
            self.session.withdraw_inputs()
            await self.session.close()
            if draft and req.model:
                req.model(ModelEvent("end"))
        return result
