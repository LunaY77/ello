# skill

按名称加载一个 [skill](../modules/skills.md)：返回 `SKILL.md` 的正文和 skill 目录，模型随后按正文指引用 read、bash 等工具使用同目录下的附属文件。可用 skill 的列表由 catalog 放在系统指令中，工具定义本身不包含列表。

## 参数

| 参数 | 类型 | 默认 | 说明 |
| --- | --- | --- | --- |
| `skill` | `str`，`min_length=1` | 必填 | skill 名称，例如 `commit-message` |

参数名与 Claude Code 的 Skill 工具一致。Claude Code 的 `args` 参数不提供（见[模块设计](../modules/skills.md#11-不做)）。

模型可见的描述（固定文本，不随 skill 集合变化）：

```text
Load a skill: task-specific instructions stored in a SKILL.md file. The available skills are listed in the system prompt under <available-skills>. When the task matches a skill's description, load the skill before starting the task and follow its instructions. If the user names a skill, load it by that name even if it is not listed. Paths mentioned in a skill are relative to the skill directory shown in the result; read or run those files with the other tools only when the instructions call for them. Do not load a skill again while its instructions are still in the conversation.
```

参数描述：`skill`：`Name of the skill, for example "commit-message"`。

## 行为

1. 名称去掉首尾空白，再去掉一个开头的 `/` 或 `$`（用户常用 `/name`、`$name` 指代 skill）。
2. 调用 `find_skill(ctx.env, ctx.user_dir, name)`（[按名称读取](../modules/skills.md#42-find_skill)）：项目级优先，其次用户级，每次调用都读取当前文件。
3. 找到有效的 skill 时返回输出；`disable-model-invocation: true` 的 skill 同样可以加载，它只是不出现在 catalog 中。
4. 两级都没有同名 skill，或都无效时，返回 `ToolError`（见[错误](#错误)）。

工具属性：`read_only = True`、`concurrent_safe = True`、`blocking`，没有单独的 `timeout`（只读取一个不超过 64 KiB 的文件）。

## 输出

模型文本：

```text
Base directory for this skill: .ello/skills/commit-message

Every commit message must start with `[fixture]`, followed by a summary in the imperative mood.
```

- 第一行给出 skill 目录，路径按[工具通用约定](README.md#路径)显示：位于执行目录内时为相对路径，否则为绝对路径（用户级 skill 总是绝对路径）；
- 空一行后是 `SKILL.md` 的正文（不含 frontmatter），原样给出，不加行号。

首行格式沿用 Claude Code 的 `Base directory for this skill: <dir>`，主流模型熟悉这种写法。

结构化输出 `SkillOutput`：

| 字段 | 类型 | 写入 metadata | 消费方 |
| --- | --- | --- | --- |
| `level` | `SkillLevel`（`user` / `project`） | 是 | `result_summary` |
| `directory` | `str`，展示路径，`exclude=True` | 否 | 模型文本首行 |
| `body` | `str`，`exclude=True` | 否 | 模型文本 |

skill 名称已经在调用参数中，不在输出里重复。展示：`display(args)` 为 `Skill` / `<name>`（去掉 `/`、`$` 前缀后的名称）；`result_summary(output)` 为 `Loaded <level> skill`，例如 `Loaded project skill`。Client 需要更多字段（例如点击打开 skill 目录）时再加入 metadata。

## 截断与上限

不截断。`SKILL.md` 超过 64 KiB 时视为无效 skill（[格式](../modules/skills.md#22-格式)），正文因此有上限。附属文件由模型用 read 读取，遵守 read 自己的上限。

## 错误

| 情况 | 结果 |
| --- | --- |
| `skill` 为空字符串或缺失 | 参数校验失败，ToolScheduler 生成 `outcome = "retry"` 的 tool 消息 |
| 两级都没有同名 skill，且存在其他 skill | `ToolError`：`Unknown skill: <name>. Available skills: <a>, <b>, ...`，列出 `list_skills` 得到的全部名称（包括不在 catalog 中的），按名称排序 |
| 两级都没有同名 skill，也没有任何 skill | `ToolError`：`Unknown skill: <name>. No skills are available.` |
| 同名 skill 存在但无效 | `ToolError`：`Skill <name> is invalid: <path>: <message>`，`message` 为[加载规则](../modules/skills.md#41-list_skills)中的文案，模型可以据此告诉用户如何修复 |
| Agent 没有执行环境 | `ToolError`：`This agent has no execution environment`（`ToolContext.env`） |
| 其他异常 | ToolScheduler 按未知异常处理（`InternalError`） |

所有 `ToolError` 都是 B2101。名称中含 `/` 或 `..` 时不满足名称规则，按"没有同名 skill"处理，不会读取 skill 目录之外的文件。

## 测试要点

项目级加载（目录显示为相对路径）、用户级加载（绝对路径）、同名时项目级优先、项目级无效时回退用户级、`/name` 和 `$name` 前缀、`disable-model-invocation` 的 skill 可以加载、会话中修改 `SKILL.md` 后再次加载得到新内容、未知名称列出可用名称、没有任何 skill、无效 skill 的文案、`../x` 这类名称不读取外部文件、空参数得到 `outcome = "retry"` 的 tool 消息、没有执行环境、metadata 只有 `level`、`display` 与 `result_summary`、工具描述与参数 schema 不随 skill 集合变化。
