"""门面的异步委派工具；一次调用只提交一个任务事件。"""

from pathlib import Path
from typing import Literal, Self

from loguru import logger
from pydantic import BaseModel, ConfigDict, Field, model_validator

from ello.agents import AgentCatalog
from ello_agent import new_session_id
from ello_agent.errors import ToolError
from ello_agent.tools import Tool, ToolContext

from .boundary import resolve_boundary
from .worker import Worker


class DelegateArgs(BaseModel):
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


class Delegate(Tool[DelegateArgs, dict]):
    name = "delegate"
    description = "委派后台任务，立即返回，完成后收到回执。"
    args_type = DelegateArgs
    output_type = dict

    def __init__(self, worker: Worker, agents: AgentCatalog, parent: str):
        self.worker, self.agents, self.parent = worker, agents, parent
        self.roles = "；".join(f"{d.name}: {d.description}" for d in agents.definitions.values() if d.delegable)

    def definition(self):
        return super().definition() | {"description": self.description + "可用角色：" + self.roles}

    async def call(self, args: DelegateArgs, ctx: ToolContext) -> dict:
        assert ctx.call_id
        db = self.worker.db
        sid = args.session_id if args.action == "cancel" else args.continue_session
        child = db.sql.execute("SELECT * FROM sessions WHERE parent_id=? AND id=?", (self.parent, sid)).fetchone()
        if sid is not None and not child:
            raise ToolError("不是本会话的子会话")
        if args.action == "cancel":
            if not child or any(v is not None for v in (args.agent, args.task, args.cwd, args.continue_session)):
                raise ToolError("取消需要 session_id")
            outcome = await self.worker.cancel_session(child["id"], clear_pending=True)
            logger.info("委派取消 parent={} child={} outcome={}", self.parent, child["id"], outcome)
            if outcome is not None:
                return {"session_id": sid, "cancelled": True, "was": outcome}
            return {"session_id": sid, "cancelled": False, "was": "already_ended"}
        d = self.agents.definitions.get(args.agent or "")
        if not d or not d.delegable or not args.task or not args.task.strip() or args.session_id is not None:
            raise ToolError("需要可委派的 Agent 和非空任务")
        if child and (d.name != child["agent"] or d.harness != child["harness"]):
            raise ToolError("续接的 Agent 不符")
        try:
            cwd = resolve_boundary(
                db.home,
                self.worker.config,
                d,
                Path(args.cwd) if args.cwd is not None else Path(child["cwd"]) if child else None,
                known=self.worker.credentials,
            ).cwd
        except (OSError, RuntimeError, ValueError) as exc:
            raise ToolError("执行目录不存在或不在授权目录内") from exc
        if child and cwd != Path(child["cwd"]):
            raise ToolError("续接不能更改执行目录")
        key = f"task:{self.parent}:{ctx.call_id}"
        with db.transaction() as sql:
            previous = sql.execute(
                "SELECT session_id FROM events WHERE source='delegation' AND external_id=?", (key,)
            ).fetchone()
            if previous:
                sid = previous[0]
            elif not child:
                sid = new_session_id(db.clock())
                sql.execute(
                    "INSERT INTO "
                    "sessions(id,agent,harness,parent_id,parent_call_id,title,cwd,created_at,updated_at) "
                    "VALUES(?,?,?,?,?,?,?,utc_now(),utc_now())",
                    (sid, d.name, d.harness, self.parent, ctx.call_id, args.task[:40], str(cwd)),
                )
                db.notify("session", self.parent)
            assert sid
            self.worker.inbox.write(
                "delegation",
                key,
                "delegation.task",
                sid,
                dict(parent_session_id=self.parent, call_id=ctx.call_id, task=args.task, continuation=bool(child)),
            )
            queue = [
                r[0]
                for r in sql.execute(
                    "SELECT session_id FROM events WHERE status='pending' AND kind='delegation.task' AND "
                    "session_id NOT IN (SELECT session_id FROM runs WHERE status='running') GROUP BY "
                    "session_id ORDER BY min(id)"
                )
            ]
            running = sql.execute("SELECT count(*) FROM runs WHERE status='running' AND agent!='ello'").fetchone()[0]
            behind = (
                max(0, running + queue.index(sid) + 1 - self.worker.config.delegation.max_parallel)
                if sid in queue
                else 0
            )
        return dict(child_session_id=sid, status="accepted", queued_behind=behind)
