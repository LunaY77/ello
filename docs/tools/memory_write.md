# memory_write

> 暂停：Memory 恢复时按 [Memory](../modules/memory.md) 顶部的说明修订，`ctx.user_dir` 改为经 `UserLibrary` 取得。

创建一条记忆，或整体覆盖一条已有记忆（见 [Memory](../modules/memory.md)）。更新时必须传入 `memory_read` 给出的当前 revision；记忆在此期间被其他会话或后台抽取修改时，写入被拒绝，模型重新读取后合并。

## 参数

| 参数 | 类型 | 默认 | 说明 |
| --- | --- | --- | --- |
| `name` | `str`，`^[a-z0-9]+(-[a-z0-9]+)*$`，`max_length=64` | 必填 | 记忆名称，同时是文件名 |
| `description` | `str`，单行，去掉首尾空白后 1 到 120 个字符 | 必填 | 进入索引的一行描述 |
| `type` | `"user" \| "feedback" \| "project" \| "reference"` | 必填 | 记忆类型 |
| `body` | `str`，去掉首尾空白后 1 到 8000 个字符 | 必填 | 正文 |
| `scope` | `"global" \| "project"` | `"global"` | 是否只在当前项目中可见 |
| `expected_revision` | `str \| None` | None | 更新时为当前 revision；省略表示创建 |

字段规则与 [topic 文件](../modules/memory.md#22-topic-文件)相同，在参数模型中校验，违反时 ToolScheduler 生成 `outcome = "retry"` 的 tool 消息。`scope` 让模型只做"是否限定到当前项目"的选择，项目路径由工具填写。

模型可见的描述（固定文本）：

```text
Save a memory that will help you in future sessions with this user, or update one. Memories are for facts that stay useful across conversations:
- user: who the user is, their role, expertise and how they like to communicate.
- feedback: corrections and explicit preferences about how to work, such as "always use English commit messages". Include a "**Why:**" line and a "**How to apply:**" line in the body.
- project: goals, constraints and deadlines of ongoing work that are not visible in the code. Include "**Why:**" and "**How to apply:**" lines.
- reference: where to find external information, such as dashboards, documents or issue trackers.
Do not save what can be read from the code, git history or project instructions, temporary state of the current task, guesses, or secrets such as tokens and passwords. Convert relative dates to absolute dates.
Before creating a memory, check the index in the system prompt; update an existing memory instead of creating a near-duplicate. To update, call memory_read first and pass its revision as expected_revision; the body you write replaces the old body entirely. Use scope "project" for conventions that only apply to the current repository, and "global" for facts that hold everywhere. When the user asks you to remember something, save it right away.
```

参数描述：`name`：`Lowercase words joined by hyphens, for example "commit-prefix"`；`description`：`One line shown in the memory index`；`body`：`Full text of the memory`；`scope`：`"project" to limit the memory to the current project, "global" otherwise`；`expected_revision`：`Revision from memory_read when updating; omit when creating`。

## 行为

1. `ctx.user_dir` 为 None 时返回 `ToolError`。store 为 `MemoryStore(ctx.user_dir / "memory")`；项目根为 `await git_root(env) or env.cwd`（`ctx.environment` 为 None 时没有项目根）。
2. 确定 `project`：
   - **创建**（`expected_revision` 为 None）：`scope = "project"` 时为项目根，没有项目根时返回 `ToolError`；`"global"` 时为 None。
   - **更新**：先 `store.list()` 找到该名称（有效条目或 `problems` 中的文件）。限定到其他项目的有效条目按不存在处理。有项目根时按 `scope` 取值（可以借此放宽或收窄范围）；没有项目根（dream）时保留原有的 `project`，忽略 `scope`；目标是无效文件时按创建的规则取值。
3. `store.write(TopicDraft(...), expected_revision=...)`。revision 比较在 store 的锁内完成。
4. 创建时 store 报告目标已存在，而它限定到其他项目：改为返回 `A memory named <name> already exists in another project. Choose a different name.`，不泄露 revision。

工具属性：`read_only = False`、`concurrent_safe = False`、`blocking`，没有单独的 `timeout`。

## 输出

模型文本，按结果取其一：

```text
Created memory commit-prefix (rev 3f2a9c1b7d4e).
Updated memory commit-prefix (rev 77b0e1a9c2d4).
Memory commit-prefix is unchanged (rev 3f2a9c1b7d4e).
```

`unchanged` 表示写入的内容与当前文件逐字节相同（store 返回 `updated` 且 revision 等于 `expected_revision`）。

结构化输出为领域模型 `MemoryChange`（`name`、`operation`、`revision`），全部写入 metadata。消费方：Memory 的会话钩子据此发布 `memory.changed`（[会话挂接](../modules/memory.md#82-engine-的会话钩子)）；抽取与 dream 的 executor 据此收集变更；Client 渲染。

展示：`display(args)` 为 `Write memory` / `<name>`；`result_summary` 为 `created <name>` 或 `updated <name>`。

## 截断与上限

不截断。正文超过 8000 字符在参数校验时被拒绝；有效记忆达到 120 条时创建被拒绝（见错误）。

## 错误

| 情况 | 结果 |
| --- | --- |
| 参数不满足规则 | `outcome = "retry"` 的 tool 消息 |
| 没有用户目录 | `ToolError`：`Memory is not available for this agent.` |
| `scope = "project"` 但没有项目 | `ToolError`：`This agent has no project; use scope "global".` |
| 创建时已存在 | `MemoryConflictError`（B2302）：`Memory <name> already exists (revision <r>). Read it and pass expected_revision to update it.` |
| 创建时同名记忆属于其他项目 | `MemoryConflictError`（B2302）：见行为第 4 步 |
| 更新时已不存在，或属于其他项目 | `MemoryConflictError`（B2302）：`Memory <name> no longer exists.` |
| revision 不一致 | `MemoryConflictError`（B2302）：`Memory <name> has changed (revision <r>). Read it again before updating.` |
| 达到 120 条 | `MemoryLimitError`（B2304）：`Memory is full (120 memories). Merge or delete memories before creating new ones.` |
| 其他异常 | ToolScheduler 按未知异常处理（`InternalError`） |

## 测试要点

创建（文件内容逐字节符合固定格式、`MEMORY.md` 更新）；`scope = "project"` 写入当前项目根、`"global"` 不写 `project`；git 子目录中写入 git 根；更新放宽和收窄范围；没有 Environment 时更新保留原有 `project`、创建 `scope = "project"` 失败；内容相同时为 unchanged 且 mtime 不变；创建已存在、更新已删除、revision 过期三种冲突文案；同名记忆属于其他项目时不泄露 revision；用无效文件的 revision 覆盖修复；第 121 条被拒绝；名称、描述换行、正文过长得到 `outcome = "retry"` 的 tool 消息；没有用户目录；metadata 等于 `MemoryChange`；`display` 与 `result_summary`。
