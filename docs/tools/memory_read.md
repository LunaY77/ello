# `memory_read`

列出当前可见的持久化记忆，或按名称读取单条记忆的正文与 `revision`（见 [Memory](../modules/memory.md)）。每次调用均直读磁盘现状。

## 参数

| 参数 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `name` | `str \| None` | `None` | 要读取的记忆名称；省略或为空白时列出全部可见记忆 |

## 模型可见描述

```text
Read your persistent memory. Without a name, list every memory visible in this project with its type, description, revision and last update. With a name, return that memory's full text and current revision. Read a memory before relying on its details, and always read it right before memory_write updates it or memory_delete removes it, so that you pass its current revision.
```

## 行为

工具属性：`read_only = True`、`concurrent_safe = True`。

1. 通过 `ctx.library.memory()` 取得 `MemoryStore`（不存在时抛 `ToolError`）；
2. 计算可见范围：`ctx.environment` 非 `None` 时取 `project_root(env)`（向上最近 git 根或 `env.cwd`），仅可见全局与限定到当前项目的记忆；`ctx.environment` 为 `None` 时全部可见；
3. 省略 `name`（或全空白）：调用 `store.list(project)` 返回全部可见 topic 与 `problems`；
4. 指定 `name`：去除首尾空白后调用 `store.read(name)`，再确认该 topic 属于当前可见集合（限定到其他项目的记忆按不存在处理，不泄露内容）。

## 输出

列表模式：

```text
2 memories:
- commit-prefix (feedback) rev 3f2a9c1b7d4e, updated 2026-09-30: Commit messages must start with [mem]
- user-role (user) rev 91c0de55a2f3, updated 2026-09-28, this project only: Backend engineer

[Skipped invalid memory files: notes.md: missing YAML frontmatter]
```

无可见记忆时输出 `No memories yet.`。

单条模式：

```text
Memory commit-prefix (feedback), rev 3f2a9c1b7d4e, updated 2026-09-30, all projects
Description: Commit messages must start with [mem]

Every commit message starts with `[mem]`, followed by an imperative summary.
```

结构化输出 `MemoryReadOutput(kind: "list" | "topic", topics, problems, body [exclude=True])`。通用展示：`display` 为 `Memory` / `<name>`（或 `list`）；`result_summary` 为 `Read <name>` 或 `<N> memory/memories`。

## 截断与上限

不截断。受存储上限约束：最多 `120` 份有效 topic、单文件不超过 `64 KiB`、单篇正文不超过 `8000` 字符（见 [topic 文件格式](../modules/memory.md#22-topic-文件格式)）。

## 错误

| 情况 | 结果 |
| --- | --- |
| 无记忆目录（`ctx.library` 或 `memory()` 为 `None`） | `ToolError`：`Memory is not available for this agent.` |
| 名称不存在、不合法（含保留名 `memory`）或限定到其他项目 | `MemoryNotFoundError`（`B2301`）：`Memory <name> does not exist. Call memory_read without a name to list memories.` |
| 文件存在但无效 | `MemoryInvalidError`（`B2303`）：`Memory file <file> is invalid: <message>. Overwrite it with memory_write using revision <r>, or delete it.` |
