# `bash_output`

读取后台 `bash` 命令自上次读取以来的新输出，并可在读取前向其 `stdin` 写入内容或关闭 `stdin`。终止后台进程请使用 `task_cancel`。

## 参数

| 参数 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `task_id` | `str` | 必填 | `bash(run_in_background=true)` 返回的任务 ID |
| `stdin` | `str \| None` | `None` | 读取前原样写入 `stdin` 的文本，不自动追加换行（如需换行须包含 `\n`） |
| `close_stdin` | `bool` | `false` | 写入（如有）后关闭 `stdin`，向进程发送 EOF |
| `timeout` | `int`（`0..600`） | `0` | 无新输出时最多等待的秒数；一旦有新输出或进程退出立即返回 |

## 模型可见描述

```text
Read the new output of a background bash command (started with run_in_background) since the last read, optionally writing to its stdin first. The result ends with [running] or [exit code: N]; only the last 30000 characters of new output are shown. Use task_cancel to stop the command.
```

## 行为

工具属性：`read_only = False`、`concurrent_safe = False`（写 `stdin` 与推进读取游标均改变状态）。

按以下顺序执行：

1. `owned_task(task_id, ctx)`：校验任务存在且归属于当前 Agent；
2. `ctx.shells.process(task_id)`：确认该任务为后台 `bash` 任务；
3. 若传入 `stdin`，在 `STDIN_TIMEOUT_SECONDS = 5` 秒期限内调用 `process.write_stdin(stdin)`；
4. 若 `close_stdin = True`，调用 `process.close_stdin()`（幂等）；
5. 调用 `ctx.shells.read_new(task_id, timeout=timeout)` 读取新输出并推进游标。

### 游标与 `BackgroundShells`

`BackgroundShells`（`ello_agent/tools/shells.py`）挂在 `ToolContext.shells`，为当前 Agent 维护每个后台 `bash` 进程的唯一读取游标（受单任务 `asyncio.Lock` 保护）：

- `bash_output` 与后台任务完成通知共用 `read_new`，每段输出只交付一次不重复；
- 等待输出期间被取消时游标不变；
- 进程结束后仍可调用 `bash_output` 读取残留输出；全部读完后返回 `(no new output)` 与 `[exit code: N]`。

## 输出

```text
[... 120000 characters omitted ...]
<新输出的最后 30000 字符>
[exit code: 0]
```

- 无新输出时正文为 `(no new output)`；
- 末尾状态行：运行中为 `[running]`，已结束为 `[exit code: N]`（总是出现，包括 `0`）；
- **截断上限**：单次新输出最多保留末尾 `MAX_OUTPUT_CHARS = 30_000` 字符（`ello_agent/tools/builtin/_shell.py`），总省略数等于 `ProcessOutput.dropped` 加上本次截掉的前缀长度，以 `[... <omitted> characters omitted ...]` 标注在开头；
- 结构化输出 `ShellOutput(task_id, output, exit_code)`；
- 通用展示：`display` 为 `Bash output` / `<task_id>`（传入 `stdin` 时附 ` · stdin`）；`result_summary` 为 `running` 或 `exit code <N>`。

## 错误

| 情况 | 结果 |
| --- | --- |
| 任务不存在或不属于当前 Agent | `ToolError`：`Task <id> not found` / `Task <id> belongs to another agent` |
| 任务不是后台 `bash` | `ToolError`：`Task <id> is not a background bash command` |
| `stdin` 已关闭或进程已退出 | `ToolError`：`stdin of task <id> is closed` |
| 进程 5 秒内未接收 `stdin` | `ToolError`：`Command did not accept stdin within 5s; part of the input may have been written` |
| `timeout` 超出 `0..600` | 参数校验失败，生成 `outcome = "retry"` 的工具结果 |
| 调用被取消 | 游标不变，`ToolScheduler` 补齐取消结果 |
