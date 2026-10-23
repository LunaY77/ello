# bash_output

读取后台 bash 命令自上次读取以来的新输出；可以先向它的 stdin 写入。

命名和职责参考 Claude Code 的 `BashOutput`（按任务读增量输出）；写 stdin 参考 codex 的 `write_stdin`（写入后返回新输出）。两者合并为一个工具：写入 stdin 后几乎总是要看响应，一次调用完成。终止进程使用 `task_cancel`（见 [bash](bash.md#后台执行)）。

## 参数

| 参数 | 类型 | 默认 | 说明 |
| --- | --- | --- | --- |
| `task_id` | `str` | 必填 | 后台 bash 返回的任务 ID |
| `stdin` | `str \| None` | `None` | 读取前原样写入 stdin 的文本，不自动追加换行 |
| `close_stdin` | `bool` | `false` | 写入（如有）之后关闭 stdin，进程读到 EOF |
| `timeout` | `int`，0–600 | `0` | 没有新输出时最多等待的秒数；出现新输出或进程退出时立即返回 |

字段描述（模型可见）：

- `task_id`：`ID returned by bash with run_in_background`
- `stdin`：`Text written to the command's stdin before reading; include "\n" to send a line`
- `close_stdin`：`Close stdin after writing, sending EOF`
- `timeout`：`Seconds to wait for new output when there is none yet`

## 模型可见描述

```text
Read the new output of a background bash command (started with run_in_background) since the last read,
optionally writing to its stdin first. The result ends with [running] or [exit code: N];
only the last 30000 characters of new output are shown. Use task_cancel to stop the command.
```

## 行为

按顺序：

1. `owned_task(task_id, ctx)`：任务不存在或属于其他 Agent 时 `ToolError`（与 `task_*` 工具同一检查）。
2. `ctx.shells.process(task_id)`：不是后台 bash 任务时 `ToolError`。
3. 给出 `stdin` 时，在 5 秒期限内 `process.write_stdin(stdin)`。
4. `close_stdin=true` 时 `process.close_stdin()`。
5. `ctx.shells.read_new(task_id, timeout=timeout)`，返回新输出并推进游标。

`read_only = False`、`concurrent_safe = False`：写 stdin 和推进游标都是状态变化。

### 游标与完成通知

每个后台 bash 任务只有一个游标，由 `BackgroundShells` 保存。bash_output 与任务体的完成内容都经 `read_new` 读取并推进同一个游标，因此每段输出只交给模型一次：先用 bash_output 读过的内容不会在完成通知中重复，完成通知已交付的内容 bash_output 也不会再返回。进程已退出且输出已读完时，bash_output 返回 `(no new output)` 和退出码。

### BackgroundShells

```python
# agent/tools/shells.py
class BackgroundShells:
    """一个 Agent 的后台 bash 进程及其读取游标，按 task_id 索引。"""

    def add(self, task_id: str, process: Process) -> None: ...
    def process(self, task_id: str) -> Process: ...          # KeyError：不是后台 bash 任务
    async def read_new(self, task_id: str, *, timeout: float = 0) -> ProcessOutput: ...
```

| 成员 | 消费方 |
| --- | --- |
| `add` | `BashTool.start` |
| `process` | bash_output（stdin） |
| `read_new` | bash_output；bash 任务体的完成内容 |

- `ToolContext.shells: BackgroundShells`（`field(default_factory=BackgroundShells)`），每个 Agent 一个，与 `FileReadState` 同理；放在 `agent/tools/` 而不是 `builtin/`，因为 `ToolContext` 持有它。
- `read_new` 在每个任务一把 `asyncio.Lock` 内调用 `process.read(cursor, timeout=timeout)`，把游标推进到 `next_offset`。两个读者因此不会读到同一段输出。等待中被取消时游标不变。
- 条目在 Agent 生命周期内保留，进程结束后仍可读取最后的输出；进程的缓冲上限见 [Environment](../modules/environment.md#process)。

## 输出

```text
<新输出>
[running]
```

```text
[... 120000 characters omitted ...]
<新输出的最后 30 000 字符>
[exit code: 0]
```

- 新输出为空时第一段为 `(no new output)`。
- 状态行：进程仍在运行为 `[running]`，已结束为 `[exit code: N]`（总是出现，包括 0）。
- 截断：新输出只保留最后 30 000 字符（`MAX_OUTPUT_CHARS`）。省略数等于 `ProcessOutput.dropped` 加上本次截掉的字符数，两者合并为一行标记。后台命令的输出是日志，尾部比头部有用，与前台 bash 保留头尾不同。

格式化由 `builtin/_shell.py` 提供，bash 的完成内容与 bash_output 共用：`new_output(output: ProcessOutput) -> str` 截断新输出并生成省略标记；`shell_content(text, exit_code) -> str` 是 bash_output 的文本，补上空输出文案和状态行（`to_content` 只依赖 `ShellOutput`，所以与截断分开）；`completion_content(output) -> str` 是 bash 的完成内容（进程结束后读取，`exit_code` 已非 None），没有未读输出时只有退出码行。

结构化输出 `ShellOutput`：`task_id`、`output`（截断后的新输出，含截断标记）、`exit_code: int | None`。展示：`Bash output` / `task_id`，给出 `stdin` 时加 ` · stdin`；结果摘要：`running` 或 `exit code N`。

## 错误

| 情况 | 结果 |
| --- | --- |
| 任务不存在或属于其他 Agent | `ToolError`：`Task <id> not found` / `Task <id> belongs to another agent` |
| 任务不是后台 bash | `ToolError`：`Task <id> is not a background bash command` |
| stdin 已关闭或进程已退出（`BrokenPipeError`） | `ToolError`：`stdin of task <id> is closed` |
| 进程 5 秒内不接收 stdin | `ToolError`：`Command did not accept stdin within 5s; part of the input may have been written` |
| `timeout` 超出 0–600 | 参数校验生成 `outcome = "retry"` 的 tool 消息 |
| 调用被取消 | 游标不变，ToolScheduler 补齐取消结果 |

只有 `close_stdin=true` 而 stdin 已关闭时不报错（`close_stdin` 幂等）。

## 测试要点

- 正常：`bash(run_in_background)` 运行 `echo a; sleep 0.3; echo b`，`bash_output(timeout=0)` 得到 `a` 与 `[running]`；`bash_output(timeout=5)` 得到 `b` 与 `[exit code: 0]`；再调用得到 `(no new output)` 与 `[exit code: 0]`。
- stdin：`read x; echo got:$x` 经 `bash_output(stdin="hi\n", timeout=5)` 返回 `got:hi`；`cat` 经 `bash_output(close_stdin=true, timeout=5)` 后退出码 0。
- 边界：产生 100 000 字符的命令，输出以 `[... 70000 characters omitted ...]` 开头且只含最后 30 000 字符；`timeout=1` 且没有新输出时约 1 秒后返回 `(no new output)` 与 `[running]`。
- 游标共享：bash_output 读完全部输出后，完成通知只含 `[exit code: 0]`。
- 非法输入：未知 `task_id`、其他 Agent 的任务、`task_*` 之外的非 bash 任务（例如测试中提交的后台工具）都返回对应 `ToolError`；`timeout=601` 生成 `outcome = "retry"` 的 tool 消息。
- 下游失败：stdin 已关闭后再写返回 `stdin of task <id> is closed`；不读 stdin 的 `sleep 100` 被写入超过管道容量的数据时 5 秒后返回超时 `ToolError`。
- 取消：`bash_output(timeout=60)` 被取消后，下一次调用仍能读到等待期间产生的输出。

## 不做

- 列出后台进程：模型从 bash 的调用结果和完成通知得知任务 ID；`task_status` 可查状态。
- 按正则过滤输出：模型可以在命令里把输出 `tee` 到文件后用 grep。
- 非终止信号（Ctrl-C 等）：见 [Environment](../modules/environment.md#不做)。
