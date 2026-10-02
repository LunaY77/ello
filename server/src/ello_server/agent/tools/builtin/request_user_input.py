"""request_user_input 工具：在运行中向用户提出一到三个问题，等到回答后继续。"""

from pathlib import Path

from pydantic import Field

from ..base import Tool, ToolContext, ToolDisplay
from ..user_input import UserInputQuestion, UserInputRequest, UserInputResponse

_SUMMARY_MAX = 80

DESCRIPTION = """\
Ask the user one to three questions and wait for the answers. Use it when a decision materially changes the result \
and you cannot settle it by reading the code, running commands or following the instructions you were given: an \
ambiguous requirement, a choice between approaches with different trade-offs, or a preference only the user can \
state. Do not use it to ask for permission, to confirm that you should continue, or for anything you can find out \
yourself.

- Ask everything you need in one call; the run pauses until the user answers.
- For a choice, give 2-4 distinct options. Put the option you recommend first and add " (Recommended)" to its label. \
Do not add an "Other" option: the user can always type their own answer instead.
- Leave options empty for an open question that needs a typed answer.
- Set multi_select when several options can apply together.
- The result lists each question with the user's answer: an option label, or text the user typed."""


class UserInputResult(UserInputResponse):
    """工具输出：回答，加上只用于生成模型文本的问题。"""

    questions: list[UserInputQuestion] = Field(default=[], exclude=True)


class RequestUserInputTool(Tool[UserInputRequest, UserInputResult]):
    """向用户提问并等待回答；没有超时。"""

    name = "request_user_input"
    description = DESCRIPTION
    args_type = UserInputRequest
    output_type = UserInputResult
    read_only = True
    concurrent_safe = False
    requires_user = True

    async def call(self, args: UserInputRequest, ctx: ToolContext) -> UserInputResult:
        """登记请求并等待第一个有效回答。"""
        if ctx.user_input is None or ctx.call_id is None or ctx.emit is None:
            raise RuntimeError("request_user_input must be called through the ToolScheduler of an Agent")
        response = await ctx.user_input.ask(ctx.call_id, args, ctx.emit)
        return UserInputResult(answers=response.answers, questions=args.questions)

    def to_content(self, output: UserInputResult) -> str:
        """每题两行：问题与回答。"""
        lines = ["The user answered your questions:"]
        for index, (question, answers) in enumerate(zip(output.questions, output.answers, strict=False), start=1):
            lines.append(f"{index}. [{question.header}] {question.question}")
            lines.append(f"   Answer: {', '.join(answers)}")
        lines.append("Continue the task with these answers.")
        return "\n".join(lines)

    def display(self, args: UserInputRequest, cwd: Path | None) -> ToolDisplay:
        """第一题的问题首行；多题时注明其余题数。"""
        first = args.questions[0].question.strip().splitlines()[0] if args.questions[0].question.strip() else ""
        summary = _clip(first)
        if len(args.questions) > 1:
            summary += f" (+{len(args.questions) - 1} more)"
        return ToolDisplay(title="Question", summary=summary)

    def result_summary(self, output: UserInputResult) -> str:
        """各题的回答。"""
        return _clip("; ".join(", ".join(answers) for answers in output.answers))


def _clip(text: str) -> str:
    return text if len(text) <= _SUMMARY_MAX else text[: _SUMMARY_MAX - 1] + "…"
