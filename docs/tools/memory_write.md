# `memory_write`

创建一条持久化记忆，或以乐观并发 `expected_revision` 整体覆盖一条已有记忆（见 [Memory](../modules/memory.md)）。在服务配置中仅允许主助手 `ello` 与后台记忆抽取 Agent 使用，非主助手被分派 Agent 禁止配置本工具。

## 参数

| 参数 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `name` | `TopicName`（`^[a-z0-9]+(-[a-z0-9]+)*$`，`max_length=64`） | 必填 | 记忆名称（对应 `<name>.md`）；**保留名 `memory` 禁止使用** |
| `description` | `TopicDescription`（去空白后单行，`1..120` 字符） | 必填 | 索引单行描述 |
| `type` | `"user" \| "feedback" \| "project" \| "reference"` | 必填 | 记忆分类 |
| `body` | `TopicBody`（去空白后 **`1..8000`** 字符） | 必填 | 记忆完整正文（更新时整篇替换） |
| `scope` | `"global" \| "project"` | `"global"` | 是否限定为仅当前项目可见 |
| `expected_revision` | `str \| None` | `None` | 更新时必填 `memory_read` 返回的当前 revision；省略表示新建 |

## 模型可见描述

```text
Save a memory that will help you in future sessions with this user, or update one. Memories are for facts that stay useful across conversations:
- user: who the user is, their role, expertise and how they like to communicate.
- feedback: corrections and explicit preferences about how to work, such as "always use English commit messages". Include a "**Why:**" line and a "**How to apply:**" line in the body.
- project: goals, constraints and deadlines of ongoing work that are not visible in the code. Include "**Why:**" and "**How to apply:**" lines.
- reference: where to find external information, such as dashboards, documents or issue trackers.
Do not save what can be read from the code, git history or project instructions, temporary state of the current task, guesses, or secrets such as tokens and passwords. Convert relative dates to absolute dates.
Before creating a memory, check the index in the system prompt; update an existing memory instead of creating a near-duplicate. To update, call memory_read first and pass its revision as expected_revision; the body you write replaces the old body entirely. Use scope "project" for conventions that only apply to the current repository, and "global" for facts that hold everywhere. When the user asks you to remember something, save it right away.
```

## 行为

工具属性：`read_only = False`、`concurrent_safe = False`。

1. 取得 `MemoryStore` 与当前 `project_root`（无 `ctx.environment` 时为 `None`）；
2. 判断作用域与可见性：
   - **更新（`expected_revision` 非 `None`）**：若目标记忆限定到其他项目，抛 `MemoryConflictError("Memory <name> no longer exists.")`；若无 `project_root` 且目标已存在，保留其原有 `project` 限定，否则按 `scope` 计算；
   - **新建（`expected_revision` 为 `None`）**：若同名记忆已存在于其他项目，抛 `MemoryConflictError("A memory named <name> already exists in another project. Choose a different name.")`（不泄露其 revision）；若 `scope = "project"` 但无项目根，抛 `ToolError`；
3. 调用 `store.write(TopicDraft(...), expected_revision=...)`：
   - 校验 `valid_name(name)`（拒绝保留名 `memory`，抛 `MemoryInvalidError`）；
   - 在 `<memory>/.lock` 排他锁内比对 `expected_revision`、检查 `MAX_TOPICS = 120` 上限、原子写盘并重新生成 `MEMORY.md`；
   - 若写入字节与原文件完全一致，不写盘且不触发 `on_change`，输出 `unchanged = True`；否则触发 `store.on_change`。

## 输出

模型文本（三选一）：

```text
Created memory commit-prefix (rev 3f2a9c1b7d4e).
Updated memory commit-prefix (rev 77b0e1a9c2d4).
Memory commit-prefix is unchanged (rev 3f2a9c1b7d4e).
```

结构化输出 `MemoryWriteOutput(name, operation, revision, unchanged)` 全部写入 metadata。通用展示：`display` 为 `Write memory` / `<name>`；`result_summary` 为 `created <name>` 或 `updated <name>`。

## 截断与上限

不截断。正文上限 **8000 字符**（超出在参数校验阶段返回 `outcome = "retry"`），有效 topic 数量上限 **120 份**。

## 错误

| 情况 | 结果 |
| --- | --- |
| 参数违反规则（名称格式、描述换行/超长、正文为空或超 8000 字） | `outcome = "retry"` 的工具结果 |
| 保留名 `memory` | `MemoryInvalidError`（`B2303`）：`Invalid or reserved topic name.` |
| 无记忆目录 | `ToolError`：`Memory is not available for this agent.` |
| `scope = "project"` 但无项目根 | `ToolError`：`This agent has no project; use scope "global".` |
| 新建时已存在（同项目/全局） | `MemoryConflictError`（`B2302`）：`Memory <name> already exists (revision <r>). Read it and pass expected_revision to update it.` |
| 新建时同名记忆属于其他项目 | `MemoryConflictError`（`B2302`）：`A memory named <name> already exists in another project. Choose a different name.` |
| 更新时不存在或属于其他项目 | `MemoryConflictError`（`B2302`）：`Memory <name> no longer exists.` |
| `expected_revision` 过期 | `MemoryConflictError`（`B2302`）：`Memory <name> has changed (revision <r>). Read it again before updating.` |
| 有效记忆已达 120 份 | `MemoryLimitError`（`B2304`）：`Memory is full (120 memories). Merge or delete memories before creating new ones.` |
