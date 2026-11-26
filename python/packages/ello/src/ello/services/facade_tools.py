"""绑定主助手任务的进程内工具。"""

from typing import Literal, Self

from pydantic import BaseModel, ConfigDict, Field, model_validator

from ello.harness import HarnessRequest
from ello_agent.errors import ToolError
from ello_agent.tools import AnyTool, Tool, ToolContext

from .outbox import Outbox
from .timers import Timers


class TimerArgs(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid", strict=True)
    action: Literal["once", "recurring", "list", "cancel"] = Field(
        description=(
            "定时器动作：once 设定一次性提醒（需要 at 和 prompt）；"
            "recurring 设定周期重复日程（需要 name、cron 和 prompt，可选 timezone）；"
            "list 列出当前活跃与暂停的定时器；cancel 取消指定定时器（需要 timer_id）。"
        )
    )
    at: str | None = Field(
        default=None,
        description=(
            "仅 once 使用：一次性提醒的触发时间（ISO 8601 格式，须晚于当前时间至少 60 秒；"
            "无时区偏移时按用户时区解释）。"
        ),
    )
    cron: str | None = Field(
        default=None,
        description="仅 recurring 使用：五段标准 cron 表达式（分 时 日 月 周）。",
    )
    name: str | None = Field(
        default=None,
        description="仅 recurring 使用：周期重复日程的名称（1 至 40 个字符）。",
    )
    timezone: str | None = Field(
        default=None,
        description="仅 recurring 可选：求值 Cron 的 IANA 时区名（如 Asia/Shanghai），默认使用用户时区。",
    )
    prompt: str | None = Field(
        default=None,
        description="once 与 recurring 必填：到期时交给模型执行的提醒或任务说明。",
    )
    timer_id: int | None = Field(
        default=None,
        gt=0,
        le=2**63 - 1,
        description="仅 cancel 使用：要取消的定时器编号。",
    )

    @model_validator(mode="after")
    def _validate_fields(self) -> Self:
        provided = self.model_dump(exclude_none=True).keys() - {"action"}
        if self.action == "once":
            if (
                provided != {"at", "prompt"}
                or not (self.at and self.at.strip())
                or not (self.prompt and self.prompt.strip())
            ):
                raise ValueError("once 仅允许且必填非空的 at 和 prompt")
        elif self.action == "recurring":
            if (
                provided - {"name", "cron", "prompt", "timezone"}
                or not (self.name and self.name.strip())
                or not (self.cron and self.cron.strip())
                or not (self.prompt and self.prompt.strip())
                or (self.timezone is not None and not self.timezone.strip())
            ):
                raise ValueError("recurring 必填非空的 name、cron、prompt，可选 timezone，且不能填 at 或 timer_id")
        elif self.action == "list":
            if provided:
                raise ValueError("list 不接受任何其他字段")
        elif provided != {"timer_id"} or self.timer_id is None:
            raise ValueError("cancel 仅允许且必填 timer_id")
        return self


class Timer(Tool[TimerArgs, dict | list[dict]]):
    name = "timer"
    description = (
        "管理定时器。once 设定一次性提醒，需要 at（ISO 8601，晚于现在至少 60 秒）和 prompt；"
        "recurring 设定周期重复日程，需要五段 cron、name、prompt，可选 timezone；"
        "list 列出当前定时器；cancel 取消定时器，需要 timer_id。"
    )
    args_type = TimerArgs
    output_type = dict | list[dict]

    def __init__(self, timers: Timers, sid: str):
        self.timers, self.sid = timers, sid

    async def call(self, args: TimerArgs, ctx: ToolContext) -> dict | list[dict]:
        try:
            if args.action == "once":
                assert args.at is not None and args.prompt is not None
                return await self.timers.followup(self.sid, args.at, args.prompt)
            if args.action == "recurring":
                assert args.name is not None and args.cron is not None and args.prompt is not None
                return await self.timers.schedule(self.sid, args.name, args.prompt, args.cron, args.timezone)
            if args.action == "list":
                return await self.timers.list_active()
            assert args.timer_id is not None
            await self.timers.change(args.timer_id, "cancelled")
            return dict(timer_id=args.timer_id, status="cancelled")
        except (ValueError, KeyError, OverflowError) as exc:
            raise ToolError(str(exc)) from exc


class MessageArgs(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")
    text: str = Field(min_length=1, max_length=8000)


class SendMessage(Tool[MessageArgs, dict]):
    name = "send_message"
    description = (
        "给用户发一条消息。无人等待的任务只有用此工具才能通知用户；不需要通知时保持沉默。"
        "有人在等时，最终回答会照常发给用户，不要用此工具重复同样的话。"
    )
    args_type = MessageArgs
    output_type = dict

    def __init__(self, outbox: Outbox, rid: str):
        self.outbox, self.rid = outbox, rid

    async def call(self, args: MessageArgs, ctx: ToolContext) -> dict:
        assert ctx.call_id
        try:
            return await self.outbox.send_message(self.rid, ctx.call_id, args.text)
        except ValueError as exc:
            raise ToolError(str(exc)) from exc


def facade_tools(timers: Timers, outbox: Outbox, request: HarnessRequest) -> tuple[AnyTool, ...]:
    return (
        (Timer(timers, request.session_id), SendMessage(outbox, request.run_id))
        if request.definition.name == "ello"
        else ()
    )
