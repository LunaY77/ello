# `skill`

按名称加载一个 [Skill](../modules/skills.md)，返回其所在目录与 `SKILL.md` 正文。可用 skill 的名称与描述通过系统指令 `<available-skills>` 呈现，工具定义本身保持固定。

## 参数

| 参数 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `skill` | `str`（`min_length=1`） | 必填 | skill 名称，例如 `"commit-message"` |

## 模型可见描述

```text
Load a skill: task-specific instructions stored in a SKILL.md file. The available skills are listed in the system prompt under <available-skills>. When the task matches a skill's description, load the skill before starting the task and follow its instructions. If the user names a skill, load it by that name even if it is not listed. Paths mentioned in a skill are relative to the skill directory shown in the result; read or run those files with the other tools only when the instructions call for them. Do not load a skill again while its instructions are still in the conversation.
```

## 行为

工具属性：`read_only = True`、`concurrent_safe = True`。

1. 对 `args.skill` 去除首尾空白，并剥离单个前导 `/` 或 `$`（兼容用户习惯写法 `/name`、`$name`）；
2. 调用 `find_skill(ctx.env, ctx.library, name)`（见 [Skill 加载函数](../modules/skills.md#32-加载函数)）：优先项目级 `<项目根>/.ello/skills/<name>/SKILL.md`，其次用户级 `<ELLO_HOME>/skills/<name>/SKILL.md`，每次实时读盘；
3. `disable-model-invocation: true` 的 skill 同样可按名称加载；
4. 找不到或文件无效时抛出 `ToolError`。

## 输出

模型文本：

```text
Base directory for this skill: .ello/skills/commit-message

Every commit message must start with `[fixture]`, followed by a summary in the imperative mood.
```

- 首行目录路径按[通用约定](README.md#路径)显示（执行目录内为相对路径，否则为绝对路径）；
- 空一行后原样输出 `SKILL.md` 正文（不含 frontmatter，不加行号）；
- 结构化输出 `SkillOutput(level: SkillLevel, directory: str [exclude=True], body: str [exclude=True])`；
- 通用展示：`display` 为 `Skill` / `<name>`；`result_summary` 为 `Loaded <level> skill`。

## 截断与上限

不截断。单个 `SKILL.md` 文件上限为 `64 KiB`（见 [Skill 格式与校验](../modules/skills.md#22-skillmd-格式与校验)），超出视为无效 skill。

## 错误

| 情况 | 结果 |
| --- | --- |
| `skill` 为空或缺失 | 参数校验失败，返回 `outcome = "retry"` |
| 未找到且存在其他 skill | `ToolError`：`Unknown skill: <name>. Available skills: <a>, <b>, ...` |
| 未找到且无任何可用 skill | `ToolError`：`Unknown skill: <name>. No skills are available.` |
| 存在同名 skill 但无效 | `ToolError`：`Skill <name> is invalid: <path>: <message>` |
| Agent 无执行环境 | `ToolError`：`This agent has no execution environment` |

不符合名称规则（如包含 `/` 或 `..`）的 `name` 不会拼接路径，按未找到处理。
