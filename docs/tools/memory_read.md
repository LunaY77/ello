# memory_read


列出当前可见的记忆，或按名称读取一条记忆的正文和 revision（见 [Memory](../modules/memory.md)）。记忆索引已在系统指令中；模型在某条记忆可能与任务相关时读取它的正文，在修改或删除之前读取它的 revision。

## 参数

| 参数 | 类型 | 默认 | 说明 |
| --- | --- | --- | --- |
| `name` | `str \| None` | None | 记忆名称；省略时列出全部可见记忆 |

模型可见的描述（固定文本）：

```text
Read your persistent memory. Without a name, list every memory visible in this project with its type, description, revision and last update. With a name, return that memory's full text and current revision. Read a memory before relying on its details, and always read it right before memory_write updates it or memory_delete removes it, so that you pass its current revision.
```

参数描述：`name`：`Name of the memory to read, for example "commit-prefix". Omit to list all memories.`

## 行为

1. store 为 `ctx.library.memory()`；`library` 或它为 None 时返回 `ToolError`。
2. 可见范围：`ctx.environment` 不为 None 时，项目根为 `await git_root(env) or env.cwd`，可见的是不限定的记忆和限定到该项目的记忆；为 None（dream）时全部可见。
3. 省略 `name`：`store.list(project)`，按可见范围输出列表与 `problems`。
4. 给出 `name`：先去掉首尾空白。`store.read(name)`；记忆限定到其他项目时按不存在处理，不读取正文。
5. 每次调用都读取磁盘现状，会话中由任何一方写入的记忆都能读到。

工具属性：`read_only = True`、`concurrent_safe = True`、`blocking`，没有单独的 `timeout`。

## 输出

列表：

```text
2 memories:
- commit-prefix (feedback) rev 3f2a9c1b7d4e, updated 2026-09-30: Commit messages must start with [mem]
- user-role (user) rev 91c0de55a2f3, updated 2026-09-28, this project only: Backend engineer, new to the frontend code

[Skipped invalid memory files: notes.md: missing YAML frontmatter]
```

- 首行为 `<n> memories:`（1 条时 `1 memory:`）；没有可见记忆时整段为 `No memories yet.`；
- 条目顺序与索引相同（§4.1），日期为 `updated_at` 的 UTC 日期；限定到当前项目的条目带 `, this project only`；
- 有 `problems` 时末尾空一行加一行 `[Skipped invalid memory files: <file>: <message>; ...]`。

单条：

```text
Memory commit-prefix (feedback), rev 3f2a9c1b7d4e, updated 2026-09-30, all projects
Description: Commit messages must start with [mem]

Every commit message starts with `[mem]`, followed by an imperative summary.
```

结构化输出 `MemoryReadOutput`：

| 字段 | 类型 | 写入 metadata | 消费方 |
| --- | --- | --- | --- |
| `kind` | `"list" \| "topic"` | 是 | `result_summary`（metadata 不含正文，靠它区分列表与单条）；Client 渲染 |
| `topics` | `tuple[MemoryTopic, ...]`：列表时为全部可见条目，单条时为一个 | 是 | `result_summary`；Client 渲染 |
| `problems` | `tuple[MemoryProblem, ...]`，单条时为空 | 是 | Client 渲染 |
| `body` | `str \| None`，`exclude=True` | 否 | 模型文本 |

展示：`display(args)` 为 `Memory` / `<name>` 或 `Memory` / `list`；`result_summary` 列表时为 `<n> memories`，单条时为 `Read <name>`。

## 截断与上限

不截断。条目最多 120 条、正文最多 8000 字符（[topic 文件](../modules/memory.md#22-topic-文件)），输出因此有上限。

## 错误

| 情况 | 结果 |
| --- | --- |
| 没有记忆目录（`ctx.library` 或 `memory()` 为 None） | `ToolError`：`Memory is not available for this agent.` |
| 名称不存在、不合法，或限定到其他项目 | `MemoryNotFoundError`（B2301）：`Memory <name> does not exist. Call memory_read without a name to list memories.` |
| 文件存在但无效 | `MemoryInvalidError`（B2303）：`Memory file <file> is invalid: <message>. Overwrite it with memory_write using revision <r>, or delete it.` |
| 其他异常 | ToolScheduler 按未知异常处理（`InternalError`） |

## 测试要点

列表（含单复数首行、`No memories yet.`、`this project only` 标记、`problems` 末行）；单条的头部与正文；其他项目限定的条目不出现、按名称读取为不存在；没有 Environment 时全部可见；会话中写入后再次读取得到新内容；`../x` 不访问目录外；无效文件的文案含 revision；没有记忆目录；metadata 不含正文；`display` 与 `result_summary`；工具描述与 schema 不随记忆变化。
