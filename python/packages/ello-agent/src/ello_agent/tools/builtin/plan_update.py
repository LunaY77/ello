"""plan_update 工具：将 Agent 的结构化步骤计划写入确定性 WorkingLedger。"""

from pathlib import Path
from typing import Literal

from pydantic import BaseModel, Field

from ello_agent.context.ledger import PlanStep

from ..base import Tool, ToolContext, ToolDisplay


class PlanStepInput(BaseModel):
    """单条计划步骤输入。"""

    title: str = Field(min_length=1, description="Short imperative description of the step")
    status: Literal["pending", "in_progress", "done", "blocked"] = Field(
        default="pending",
        description="Current status of this step",
    )


class PlanUpdateArgs(BaseModel):
    """plan_update 参数。"""

    steps: list[PlanStepInput] = Field(description="Complete ordered checklist of steps for the current task")


class PlanUpdateOutput(BaseModel):
    """计划更新回执。"""

    total: int
    done: int
    in_progress: int
    summary: str = Field(default="", exclude=True)


class PlanUpdateTool(Tool[PlanUpdateArgs, PlanUpdateOutput]):
    """更新当前会话的确定性工作计划，压缩后自动保留在 WorkingLedger 中。"""

    name = "plan_update"
    description = (
        "Update the structured step-by-step plan in the deterministic WorkingLedger. "
        "The plan survives context compaction automatically."
    )
    args_type = PlanUpdateArgs
    output_type = PlanUpdateOutput
    read_only = False
    concurrent_safe = False

    async def call(self, args: PlanUpdateArgs, ctx: ToolContext) -> PlanUpdateOutput:
        """将步骤列表写入 WorkingLedger 并返回摘要。"""
        steps = [PlanStep(title=step.title, status=step.status) for step in args.steps]
        if ctx.ledger is not None:
            ctx.ledger.update_plan(steps)
        done = sum(1 for step in steps if step.status == "done")
        in_progress = sum(1 for step in steps if step.status == "in_progress")
        lines = [f"- [{step.status}] {step.title}" for step in steps]
        return PlanUpdateOutput(
            total=len(steps),
            done=done,
            in_progress=in_progress,
            summary="\n".join(lines) if lines else "(empty plan)",
        )

    def to_content(self, output: PlanUpdateOutput) -> str:
        """返回可读的计划进度摘要。"""
        return f"Plan updated ({output.done}/{output.total} done):\n{output.summary}"

    def display(self, args: PlanUpdateArgs, cwd: Path | None) -> ToolDisplay:
        """计划步骤数。"""
        return ToolDisplay(title="Plan", summary=f"{len(args.steps)} steps")

    def result_summary(self, output: PlanUpdateOutput) -> str:
        """完成进度。"""
        return f"{output.done}/{output.total} done"
