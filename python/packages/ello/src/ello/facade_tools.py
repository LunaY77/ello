"""绑定门面运行的进程内工具。"""

from typing import Literal

from pydantic import BaseModel, ConfigDict, Field

from ello_agent.errors import ToolError
from ello_agent.tools import AnyTool, Tool, ToolContext

from .harness import HarnessRequest
from .outbox import Outbox
from .timers import Timers


class ScheduleArgs(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid", strict=True)
    action: Literal["followup", "schedule", "list", "cancel"]
    at: str | None = None
    cron: str | None = None
    name: str | None = None
    timezone: str | None = None
    prompt: str | None = None
    timer_id: int | None = Field(default=None, gt=0, le=2**63 - 1)


class Schedule(Tool[ScheduleArgs, dict | list[dict]]):
    name = "schedule"
    description = (
        "管理定时器。followup 需要 at（ISO 8601，晚于现在至少 60 秒）和 prompt；"
        "schedule 需要五段 cron、name、prompt，可选 timezone；list 列出；cancel 需要 timer_id。"
    )
    args_type = ScheduleArgs
    output_type = dict | list[dict]

    def __init__(self, timers: Timers, sid: str):
        self.timers, self.sid = timers, sid

    async def call(self, args: ScheduleArgs, ctx: ToolContext) -> dict | list[dict]:
        fields = args.model_dump(exclude_none=True).keys() - {"action"}
        try:
            if args.action == "followup" and fields == {"at", "prompt"} and args.at and args.prompt:
                return self.timers.followup(self.sid, args.at, args.prompt)
            if (
                args.action == "schedule"
                and not fields - {"name", "cron", "prompt", "timezone"}
                and args.name
                and args.cron
                and args.prompt
            ):
                return self.timers.schedule(self.sid, args.name, args.prompt, args.cron, args.timezone)
            if args.action == "list" and not fields:
                return self.timers.list_active()
            if args.action == "cancel" and fields == {"timer_id"} and args.timer_id:
                self.timers.change(args.timer_id, "cancelled")
                return dict(timer_id=args.timer_id, status="cancelled")
        except (ValueError, KeyError, OverflowError) as exc:
            raise ToolError(str(exc)) from exc
        raise ToolError("参数与定时器动作不匹配")


class MessageArgs(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")
    text: str = Field(min_length=1, max_length=8000)


class SendMessage(Tool[MessageArgs, dict]):
    name = "send_message"
    description = (
        "给主人发一条消息。无人等待的运行只有用此工具才能通知主人；不需要通知时保持沉默。"
        "有人在等时，最终回答会照常发给主人，不要用此工具重复同样的话。"
    )
    args_type = MessageArgs
    output_type = dict

    def __init__(self, outbox: Outbox, rid: str):
        self.outbox, self.rid = outbox, rid

    async def call(self, args: MessageArgs, ctx: ToolContext) -> dict:
        assert ctx.call_id
        try:
            return self.outbox.send_message(self.rid, ctx.call_id, args.text)
        except ValueError as exc:
            raise ToolError(str(exc)) from exc


def facade_tools(timers: Timers, outbox: Outbox, request: HarnessRequest) -> tuple[AnyTool, ...]:
    return (
        (Schedule(timers, request.session_id), SendMessage(outbox, request.run_id))
        if request.definition.name == "ello"
        else ()
    )
