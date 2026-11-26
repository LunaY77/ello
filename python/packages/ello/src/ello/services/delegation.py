"""门面的异步委派工具；一次调用只提交一个任务事件。"""

from pathlib import Path
from typing import Any, Literal, Self

from loguru import logger
from pydantic import BaseModel, ConfigDict, Field, model_validator

from ello.agents import AgentCatalog
from ello.repositories import EventRepository, RunRepository, SessionRepository
from ello_agent import new_session_id
from ello_agent.errors import ToolError
from ello_agent.tools import Tool, ToolContext

from .boundary import resolve_boundary
from .worker import Worker


class DelegateArgs(BaseModel):
    """委派工具入参模型。"""

    model_config = ConfigDict(extra="forbid", frozen=True, strict=True)
    action: Literal["start", "cancel"] = "start"
    agent: str | None = None
    task: str | None = Field(default=None, min_length=1, max_length=20000)
    cwd: str | None = None
    continue_session: str | None = None
    session_id: str | None = None

    @model_validator(mode="after")
    def _validate_fields(self) -> Self:
        if self.action == "start":
            if (
                not (self.agent and self.agent.strip())
                or not (self.task and self.task.strip())
                or self.session_id is not None
            ):
                raise ValueError("start 必填非空的 agent 和 task，且不能填 session_id")
        elif not (self.session_id and self.session_id.strip()) or any(
            v is not None for v in (self.agent, self.task, self.cwd, self.continue_session)
        ):
            raise ValueError("cancel 必填非空的 session_id，且不能填 agent、task、cwd 或 continue_session")
        return self


class Delegate(Tool[DelegateArgs, dict[str, Any]]):
    """向子 Agent 委派后台任务或取消进行中的子任务。"""

    name = "delegate"
    description = "委派后台任务，立即返回，完成后收到回执。"
    args_type = DelegateArgs
    output_type = dict[str, Any]

    def __init__(self, worker: Worker, agents: AgentCatalog, parent: str) -> None:
        self.worker, self.agents, self.parent = worker, agents, parent
        self.sessions = SessionRepository(worker.db)
        self.events = EventRepository(worker.db)
        self.runs = RunRepository(worker.db)
        self.roles = "；".join(f"{d.name}: {d.description}" for d in agents.definitions.values() if d.delegable)

    def definition(self):
        return super().definition() | {"description": self.description + "可用角色：" + self.roles}

    async def call(self, args: DelegateArgs, ctx: ToolContext) -> dict[str, Any]:
        """执行委派创建、续接或取消。"""
        assert ctx.call_id
        db = self.worker.db
        sid = args.session_id if args.action == "cancel" else args.continue_session
        child = await self.sessions.get_child(self.parent, sid) if sid is not None else None
        if sid is not None and child is None:
            raise ToolError("不是本会话的子会话")
        if args.action == "cancel":
            if child is None or any(v is not None for v in (args.agent, args.task, args.cwd, args.continue_session)):
                raise ToolError("取消需要 session_id")
            outcome = await self.worker.cancel_session(child.id, clear_pending=True)
            logger.info("委派取消 parent={} child={} outcome={}", self.parent, child.id, outcome)
            if outcome is not None:
                return {"session_id": sid, "cancelled": True, "was": outcome}
            return {"session_id": sid, "cancelled": False, "was": "already_ended"}
        d = self.agents.definitions.get(args.agent or "")
        if not d or not d.delegable or not args.task or not args.task.strip() or args.session_id is not None:
            raise ToolError("需要可委派的 Agent 和非空任务")
        if child is not None and (d.name != child.agent or d.harness != child.harness):
            raise ToolError("续接的 Agent 不符")
        try:
            cwd = resolve_boundary(
                db.home,
                self.worker.config,
                d,
                Path(args.cwd) if args.cwd is not None else Path(child.cwd) if child is not None else None,
                known=self.worker.credentials,
            ).cwd
        except (OSError, RuntimeError, ValueError) as exc:
            raise ToolError("执行目录不存在或不在授权目录内") from exc
        if child is not None and cwd != Path(child.cwd):
            raise ToolError("续接不能更改执行目录")
        key = f"task:{self.parent}:{ctx.call_id}"
        async with db.uow() as uow:
            previous = await self.events.get_by_source_external("delegation", key)
            if previous is not None:
                sid = previous.session_id
            elif child is None:
                sid = new_session_id(db.clock())
                await self.sessions.create(
                    sid=sid,
                    agent=d.name,
                    harness=d.harness,
                    parent_id=self.parent,
                    parent_call_id=ctx.call_id,
                    title=args.task[:40],
                    cwd=str(cwd),
                    track=False,
                )
                uow.track("session", self.parent)
            if sid is None:
                raise ToolError("未能解析子会话 ID")
            await self.worker.inbox.write(
                "delegation",
                key,
                "delegation.task",
                sid,
                {
                    "parent_session_id": self.parent,
                    "call_id": ctx.call_id,
                    "task": args.task,
                    "continuation": bool(child),
                },
            )
            queue = await self.events.list_pending_delegation_sessions()
            running = await self.runs.count_running_children()
            behind = (
                max(0, running + queue.index(sid) + 1 - self.worker.config.delegation.max_parallel)
                if sid in queue
                else 0
            )
        return {"child_session_id": sid, "status": "accepted", "queued_behind": behind}
