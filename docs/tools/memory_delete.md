# memory_delete

> 暂停：Memory 恢复时按 [Memory](../modules/memory.md) 顶部的说明修订，`ctx.user_dir` 改为经 `UserLibrary` 取得。

删除一条记忆（见 [Memory](../modules/memory.md)）。需要传入 `memory_read` 给出的当前 revision，避免删掉刚被其他会话更新过的内容。

## 参数

| 参数 | 类型 | 默认 | 说明 |
| --- | --- | --- | --- |
| `name` | `str`，`min_length=1` | 必填 | 记忆名称 |
| `expected_revision` | `str`，`min_length=1` | 必填 | `memory_read` 给出的当前 revision |

模型可见的描述（固定文本）：

```text
Delete a memory that is wrong, outdated or no longer useful, or that the user asked you to forget. Call memory_read first and pass the memory's current revision as expected_revision. To correct a memory, prefer memory_write over deleting and recreating it.
```

参数描述：`name`：`Name of the memory to delete`；`expected_revision`：`Revision from memory_read`。

## 行为

1. `ctx.user_dir` 为 None 时返回 `ToolError`。
2. 有项目根时（`ctx.environment` 不为 None），限定到其他项目的有效条目按不存在处理；没有项目根（dream）时全部可删。可见性按 `store.list()` 判断。
3. `store.delete(name, expected_revision=...)`：在锁内校验 revision 后删除文件并重新生成 `MEMORY.md`。无效文件同样可以用它的 revision 删除。

工具属性：`read_only = False`、`concurrent_safe = False`、`blocking`，没有单独的 `timeout`。

## 输出

模型文本：`Deleted memory <name>.`

结构化输出为 `MemoryChange`（`operation = "deleted"`、`revision = None`），全部写入 metadata，消费方与 [memory_write](memory_write.md#输出) 相同。

展示：`display(args)` 为 `Delete memory` / `<name>`；`result_summary` 为 `deleted <name>`。

## 截断与上限

无。

## 错误

| 情况 | 结果 |
| --- | --- |
| 参数缺失或为空 | `outcome = "retry"` 的 tool 消息 |
| 没有用户目录 | `ToolError`：`Memory is not available for this agent.` |
| 不存在、名称不合法，或属于其他项目 | `MemoryNotFoundError`（B2301）：`Memory <name> does not exist.` |
| revision 不一致 | `MemoryConflictError`（B2302）：`Memory <name> has changed (revision <r>). Read it again before deleting.` |
| 其他异常 | ToolScheduler 按未知异常处理（`InternalError`） |

## 测试要点

删除后文件与 `MEMORY.md` 条目消失；revision 过期时文件保留；不存在、`../x`、属于其他项目三种情况都是 not found；没有 Environment 时可以删除限定到任何项目的记忆；删除无效文件；缺少 `expected_revision` 得到 `outcome = "retry"` 的 tool 消息；没有用户目录；metadata 等于 `MemoryChange`；`display` 与 `result_summary`。
