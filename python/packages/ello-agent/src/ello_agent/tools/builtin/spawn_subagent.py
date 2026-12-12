"""spawn_subagent 工具：激活 TaskRef.kind='agent' 的进程内轻量隔离 Subagent。"""

from pathlib import Path
from typing import Literal
from uuid import uuid4

from pydantic import BaseModel, Field

from ello_agent.errors import ToolError
from ello_agent.messages import UsageTotals
from ello_agent.tasks import TaskExecutor

from ..base import Tool, ToolContext, ToolDisplay

MAX_SUBAGENT_DEPTH = 1
MAX_SUBAGENT_CONCURRENCY = 3

type SubagentRole = Literal["explore", "verify", "review"]
type SubagentModelTier = Literal["same", "fast"]

SUBAGENT_ROLE_TOOLS: dict[SubagentRole, tuple[str, ...]] = {
    "explore": ("read", "grep", "glob"),
    "verify": ("read", "grep", "glob", "bash"),
    "review": ("read", "grep", "glob"),
}

SUBAGENT_ROLE_PROMPTS: dict[SubagentRole, str] = {
    "explore": (
        "You are a focused read-only codebase exploration subagent. "
        "Locate relevant files, symbols, and call paths concisely. "
        "Return a dense structured summary with exact file paths and line numbers."
    ),
    "verify": (
        "You are a focused verification subagent. "
        "Run targeted checks or tests, diagnose failures, and return a concise summary with exact commands, "
        "exit codes, and failing assertions."
    ),
    "review": (
        "You are a focused read-only code review subagent. "
        "Audit the requested code for bugs, edge cases, and contract violations, and return a concise findings list."
    ),
}


class SpawnSubagentArgs(BaseModel):
    """spawn_subagent 参数。"""

    role: SubagentRole = Field(
        default="explore",
        description=(
            "Subagent role: `explore` (read-only search), `verify` (read + bash tests), or `review` (read-only audit)"
        ),
    )
    prompt: str = Field(min_length=1, description="Self-contained task prompt for the subagent")
    max_turns: int = Field(default=15, ge=1, le=40, description="Maximum reasoning turns for the subagent")
    model_tier: SubagentModelTier = Field(
        default="fast",
        description="Model tier: `fast` (default) or `same` as parent",
    )
    background: bool = Field(
        default=False,
        description="Run asynchronously via TaskRegistry (kind='agent') and return task_id immediately",
    )


class SpawnSubagentOutput(BaseModel):
    """子智能体精炼汇总输出（过程噪音留在独立子上下文，绝不污染主窗口）。"""

    subagent_id: str
    role: SubagentRole
    status: Literal["completed", "failed", "cancelled"]
    turns: int
    summary: str
    usage: UsageTotals = Field(default_factory=UsageTotals)


class SpawnSubagentTool(Tool[SpawnSubagentArgs, SpawnSubagentOutput]):
    """在进程内启动上下文隔离的轻量 Subagent（explore/verify/review），仅回传精炼摘要。"""

    name = "spawn_subagent"
    description = (
        "Spawn a lightweight in-process subagent with an isolated context window to keep search/test noise out "
        "of the main conversation. Supports `explore` (read-only, safe for parallel calls), `verify` (read + bash), "
        "and `review` (read-only). Enforces max_subagent_depth=1 and max 3 concurrent subagents per run."
    )
    args_type = SpawnSubagentArgs
    output_type = SpawnSubagentOutput
    read_only = True
    concurrent_safe = True
    task_kind = "agent"

    async def start(self, args: SpawnSubagentArgs, ctx: ToolContext, task_id: str) -> TaskExecutor | None:
        """`background=True` 时经 `TaskRegistry(kind='agent')` 提交后台子智能体任务。"""
        if not args.background:
            return None
        _validate_subagent_context(ctx)

        async def work() -> str:
            output = await self._execute(args, ctx, subagent_id=task_id)
            return self.to_content(output)

        return work

    async def call(self, args: SpawnSubagentArgs, ctx: ToolContext) -> SpawnSubagentOutput:
        """同步等待子智能体完成并返回精炼摘要与用量。"""
        _validate_subagent_context(ctx)
        return await self._execute(args, ctx, subagent_id=f"sub_{uuid4().hex[:12]}")

    async def _execute(
        self,
        args: SpawnSubagentArgs,
        ctx: ToolContext,
        *,
        subagent_id: str,
    ) -> SpawnSubagentOutput:
        runner = ctx.subagent_runner
        if runner is None:
            raise ToolError("Subagent runner is not available in this context")
        async with ctx.subagent_semaphore:
            result = await runner(
                subagent_id=subagent_id,
                role=args.role,
                prompt=args.prompt,
                max_turns=args.max_turns,
                model_tier=args.model_tier,
                allowed_tools=SUBAGENT_ROLE_TOOLS[args.role],
                system_prompt=SUBAGENT_ROLE_PROMPTS[args.role],
            )
        if not isinstance(result, SpawnSubagentOutput):
            raise ToolError("Subagent runner returned unexpected output type")
        return result

    def to_content(self, output: SpawnSubagentOutput) -> str:
        """将子智能体精炼结论渲染为紧凑文本交还主 Agent。"""
        return (
            f"[Subagent {output.subagent_id} ({output.role}) {output.status} in {output.turns} turn(s)]\n"
            f"{output.summary}"
        )

    def display(self, args: SpawnSubagentArgs, cwd: Path | None) -> ToolDisplay:
        """角色与简短提示预览。"""
        preview = " ".join(args.prompt.split())
        if len(preview) > 60:
            preview = preview[:57] + "..."
        return ToolDisplay(title=f"Subagent ({args.role})", summary=preview)

    def result_summary(self, output: SpawnSubagentOutput) -> str:
        """终态与轮数。"""
        return f"{output.role} {output.status} ({output.turns} turns)"


def _validate_subagent_context(ctx: ToolContext) -> None:
    if ctx.subagent_depth >= MAX_SUBAGENT_DEPTH:
        raise ToolError(f"Subagent nesting depth limit ({MAX_SUBAGENT_DEPTH}) reached; nested subagents are forbidden.")
    if ctx.subagent_runner is None:
        raise ToolError("Subagent runner is not available in this context")
