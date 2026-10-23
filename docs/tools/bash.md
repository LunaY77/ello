# bash

在执行目录运行一条 shell 命令并返回输出；`run_in_background=true` 时在后台运行，立即返回任务 ID。

## 参数

| 参数 | 类型 | 默认 | 说明 |
| --- | --- | --- | --- |
| `command` | `str` | 必填 | 交给 `bash -c` 执行的命令 |
| `timeout` | `int`，1–600 | `120` | 秒；后台执行时忽略 |
| `run_in_background` | `bool` | `false` | 在后台运行，用于 dev server、watch、长测试 |

参数名与 Claude Code 的 `Bash` 一致。

## 行为

- 每次调用都在执行目录启动新的 `bash -c`，调用之间不保留 shell 状态：`cd`、`export`、shell 变量不会延续到下一次调用。
- 额外环境变量：`PAGER=cat`、`GIT_PAGER=cat`，避免分页器等待输入。
- 非零退出码不是错误：返回输出和退出码，由模型判断。

### 前台执行

- stdin 为 `/dev/null`，交互式命令会立即得到 EOF。
- 以 `max_output_bytes=30_000` 调用 `env.commands.run`，每个流保留头尾各 15 KB（见 [Environment](../modules/environment.md#commands)）。

### 后台执行

`run_in_background=true` 时，bash 经 [`Tool.start`](../design/agent.md#63-toolregistry-与-toolscheduler) 把命令作为 `kind="tool"` 的任务注册到 `TaskRegistry`：

1. ToolScheduler 生成 `task_id`，调用 `BashTool.start(args, ctx, task_id)`。
2. `start` 以 `envs={"PAGER": "cat", "GIT_PAGER": "cat"}` 调用 `env.commands.spawn(command)`，把返回的 `Process` 以 `task_id` 登记到 `ctx.shells`（`BackgroundShells`，见 [bash_output](bash_output.md#backgroundshells)），返回任务体。从 `spawn` 返回到返回任务体之间没有 `await`。
3. ToolScheduler 以同一个 `task_id` 提交任务体，模型立即收到 `{"status": "accepted", "task_id": "<id>"}`（`TaskAccepted`，同时作为 content 和 metadata）。
4. 任务体等待 `process.wait()`，然后经 `ctx.shells.read_new(task_id)` 取出模型尚未读过的输出，生成完成内容。被取消时先 `await process.kill()`，再让 `CancelledError` 传播。

后台进程的 stdin 是管道，可以经 [bash_output](bash_output.md) 写入；stderr 合并进 stdout。没有超时：进程运行到自行退出、被 `task_cancel` 取消或会话关闭为止。命令里不需要也不应该加 `&`。

任务状态：

| 事件 | 任务状态 | 完成通知内容 |
| --- | --- | --- |
| 进程自行退出（任何退出码） | `completed` | 未读输出（尾部 30 000 字符）与 `[exit code: N]` |
| `task_cancel` | `cancel_requested`，进程组终止后为 `cancelled` | 无正文；已有输出仍可经 bash_output 读取 |
| 会话关闭（`Environment.aclose`） | `completed`，退出码为 `-15` 或 `-9` | 同上 |
| `spawn` 失败 | 不创建任务 | 调用直接返回 `ToolError` |

非零退出码和自行退出都是 `completed`，与前台"非零退出不是错误"一致；退出码在正文里。完成通知沿用 ToolScheduler 的格式 `Background task <id> completed: <正文>`，在下一次模型请求前进入历史。`task_status`、`task_wait` 对 bash 任务照常可用；`task_wait` 返回的 `content` 就是完成通知正文。

不提供单独的终止工具：`task_cancel` 取消任务体，任务体的取消路径就是 `process.kill()`（SIGTERM，2 秒后 SIGKILL，作用于整个进程组），与 Claude Code 把 `KillShell` 合并进 `TaskStop` 的做法一致。

## 输出

前台：

```text
<stdout>
[stderr]
<stderr>
[exit code: 1]
```

- 空的部分省略；`[exit code: N]` 只在非零时出现。
- 两个流都为空且退出码为 0：`(no output)`。

结构化输出 `BashOutput`：`stdout`、`stderr`、`exit_code`，两路输出分开保存（截断标记在文本中）。

后台：调用结果是 `TaskAccepted`。完成通知正文与 [bash_output](bash_output.md#输出) 的文本格式相同（尾部截断与省略标记），`[exit code: N]` 总是出现（包括 0），因为 `completed` 本身不说明命令是否成功；区别是输出已被 bash_output 读完时正文只有 `[exit code: N]` 一行，不写 `(no new output)`。

展示：`Bash` / 命令（多行合并为一行），后台执行时摘要末尾加 ` · background`。结果摘要：前台为 `exit code N`；后台为 `ToolRegistry.describe_result` 的 `Running in background (task <id>)`。`describe_result` 先按 `BashOutput` 解析 metadata，失败时再按 `TaskAccepted` 解析，因此同一个工具的两种结果都能回放。

## 模型可见描述

```text
Run a shell command with `bash -c` in the working directory and return stdout, stderr and the exit code.
Each call starts a fresh shell: `cd`, `export` and shell variables do not persist between calls.
stdin is empty, so interactive commands get EOF. Output is truncated to the first and last 15 KB of each stream.
Set run_in_background to start long-running commands such as dev servers or watchers: the call returns a task_id
immediately, you are notified when the command exits, bash_output reads new output and writes stdin, and
task_cancel stops it. Do not append `&` to background commands.
Prefer read, edit, write, glob and grep for file operations.
```

`run_in_background` 的字段描述：`Run the command in the background and return a task_id; use bash_output to read its output`。描述中提到的 `bash_output`、`task_cancel` 由内置定义 `ello` 一并选用（`tools: [read, write, edit, glob, grep, bash, bash_output, task_cancel]`），系统提示中"background processes are not supported"一句改为指向 `run_in_background`。

## 错误

| 情况 | 结果 |
| --- | --- |
| 前台超时 | `ToolTimeoutError`：`Command timed out after 120s`；进程组已被终止 |
| 无法启动 bash（前台或后台） | `ToolError`：`Cannot start bash: <原因>` |
| 后台执行时 Environment 已关闭 | `ToolError`：`Cannot start bash: Environment is closed`；不创建任务 |
| 前台调用被取消 | 进程组被终止，ToolScheduler 补齐取消结果 |
| 后台 `start` 中 `spawn` 被取消 | 进程组被终止，不创建任务，ToolScheduler 补齐取消结果 |

`timeout` 超出 1–600 由参数校验生成 `outcome = "retry"` 的 tool 消息（后台执行同样校验）。Tool 类级 `timeout` 保持 `None`，前台期限由 Environment 执行，避免与 ToolScheduler 的超时重复。

## 测试要点

- 前台：stdout/stderr/退出码格式、`(no output)`、调用间不保留 `cd`、stdin 为空、输出截断标记、超时终止整个进程组（含子进程）、取消终止进程组、`timeout` 越界。
- 后台正常：`echo hi; exit 3` 的调用结果是 `TaskAccepted`，随后 SteerQueue 收到 `Background task <id> completed: hi\n[exit code: 3]`；`task_status` 为 `completed`。
- 后台与 bash_output 交替：先用 bash_output 读完输出，完成通知只含 `[exit code: 0]`。
- 后台取消：`sleep 100` 被 `task_cancel` 后任务为 `cancelled`，进程组不存在；忽略 SIGTERM 的子进程也被终止。
- 下游失败：`spawn` 抛 `OSError` 时调用结果为 `ToolError`，`TaskRegistry` 中没有新任务。
- 回放：`describe_result` 对后台结果返回 `Running in background (task <id>)`，对前台结果返回 `exit code N`。

live（`make test-live`）：真实模型以后台 bash 运行 `python -m http.server <port>`，用前台 `curl` 验证可访问，用 `task_cancel` 结束，再用 `curl` 确认连接被拒绝（端口已释放）。整个场景在一次 exec 运行内完成，因为 exec 结束时会话关闭会回收后台进程。
