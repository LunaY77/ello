"""skill 工具：按名称加载 skill 的正文和目录。"""

from pathlib import Path

from pydantic import BaseModel, Field

from ello_agent.errors import ToolError
from ello_agent.skills import LoadedSkill, SkillLevel, find_skill, list_skills

from ..base import Tool, ToolContext, ToolDisplay
from ._fs import display_path

_PREFIXES = ("/", "$")


class SkillArgs(BaseModel):
    """skill 参数。"""

    skill: str = Field(min_length=1, description='Name of the skill, for example "commit-message"')


class SkillOutput(BaseModel):
    """加载到的 skill；目录与正文只用于模型文本，不写入 metadata。"""

    level: SkillLevel
    directory: str = Field(default="", exclude=True)
    body: str = Field(default="", exclude=True)


class SkillTool(Tool[SkillArgs, SkillOutput]):
    """按名称加载 skill：项目级优先，其次用户级，每次调用都读取当前文件。"""

    name = "skill"
    description = (
        "Load a skill: task-specific instructions stored in a SKILL.md file. "
        "The available skills are listed in the system prompt under <available-skills>. "
        "When the task matches a skill's description, load the skill before starting the task "
        "and follow its instructions. If the user names a skill, load it by that name even if it is not listed. "
        "Paths mentioned in a skill are relative to the skill directory shown in the result; "
        "read or run those files with the other tools only when the instructions call for them. "
        "Do not load a skill again while its instructions are still in the conversation."
    )
    args_type = SkillArgs
    output_type = SkillOutput
    read_only = True
    concurrent_safe = True

    async def call(self, args: SkillArgs, ctx: ToolContext) -> SkillOutput:
        """读取 skill；找不到或无效时抛出说明原因的 ToolError。"""
        env = ctx.env
        name = _skill_name(args.skill)
        match await find_skill(env, ctx.library, name, allowed_skills=ctx.allowed_skills):
            case LoadedSkill(skill=skill, body=body):
                return SkillOutput(level=skill.level, directory=display_path(skill.path.parent, env.cwd), body=body)
            case None:
                raise ToolError(await _unknown(ctx, name))
            case problem:
                raise ToolError(f"Skill {name} is invalid: {display_path(problem.path, env.cwd)}: {problem.message}")

    def to_content(self, output: SkillOutput) -> str:
        """skill 目录一行，空一行后是正文。"""
        return f"Base directory for this skill: {output.directory}\n\n{output.body}"

    def display(self, args: SkillArgs, cwd: Path | None) -> ToolDisplay:
        """skill 名称。"""
        return ToolDisplay(title="Skill", summary=_skill_name(args.skill))

    def result_summary(self, output: SkillOutput) -> str:
        """加载的 skill 级别。"""
        return f"Loaded {output.level} skill"


def _skill_name(raw: str) -> str:
    # 用户常用 `/name`、`$name` 指代 skill，模型会照抄这个前缀。
    name = raw.strip()
    return name[1:] if name.startswith(_PREFIXES) else name


async def _unknown(ctx: ToolContext, name: str) -> str:
    names = [
        skill.name for skill in (await list_skills(ctx.env, ctx.library, allowed_skills=ctx.allowed_skills)).skills
    ]
    if not names:
        return f"Unknown skill: {name}. No skills are available."
    return f"Unknown skill: {name}. Available skills: {', '.join(names)}"
