# `memory_delete`

按当前 `expected_revision` 删除一条持久化记忆（见 [Memory](../modules/memory.md)）。在服务配置中仅允许主助手 `ello` 与后台记忆抽取 Agent 使用，非主助手被分派 Agent 禁止配置本工具。

## 参数

| 参数 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `name` | `str`（`min_length=1`） | 必填 | 记忆名称（**保留名 `memory` 禁止删除**） |
| `expected_revision` | `str`（`min_length=1`） | 必填 | `memory_read` 返回的当前 revision |

## 模型可见描述

```text
Delete a memory that is wrong, outdated or no longer useful, or that the user asked you to forget. Call memory_read first and pass the memory's current revision as expected_revision. To correct a memory, prefer memory_write over deleting and recreating it.
```

## 行为

工具属性：`read_only = False`、`concurrent_safe = False`。

1. 取得 `MemoryStore`（无记忆目录时抛 `ToolError`）；
2. 对 `name` 去除首尾空白；若存在 `ctx.environment` 且同名有效记忆限定到其他项目，按不存在抛 `MemoryNotFoundError`；
3. 调用 `store.delete(name, expected_revision=...)`：
   - 先通过 `valid_name(name)` 校验（保留名 `memory` 或不合法名称直接抛 `MemoryNotFoundError`）；
   - 在 `<memory>/.lock` 排他锁内比对 `expected_revision` 后删除文件（支持删除无效的 topic 文件）、重建 `MEMORY.md` 并触发 `store.on_change`。

## 输出

- 模型文本：`Deleted memory <name>.`；
- 结构化输出 `MemoryChange(name, operation="deleted", revision=None)` 写入 metadata；
- 通用展示：`display` 为 `Delete memory` / `<name>`；`result_summary` 为 `deleted <name>`。

## 错误

| 情况 | 结果 |
| --- | --- |
| 参数缺失或为空 | `outcome = "retry"` 的工具结果 |
| 无记忆目录 | `ToolError`：`Memory is not available for this agent.` |
| 不存在、名称不合法（含保留名 `memory`）或属于其他项目 | `MemoryNotFoundError`（`B2301`）：`Memory <name> does not exist.` |
| `expected_revision` 不一致 | `MemoryConflictError`（`B2302`）：`Memory <name> has changed (revision <r>). Read it again before deleting.` |
