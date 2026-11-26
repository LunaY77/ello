# `bash`

在执行目录运行一条 shell 命令并返回输出；`run_in_background = true` 时在后台运行并立即返回任务 ID。

## 参数

| 参数 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `command` | `str` | 必填 | 交给 `bash -c` 执行的命令 |
| `timeout` | `int`（`1..600`） | `120` | 前台执行超时（秒）；后台执行直接运行时忽略，但审批执行时生效 |
| `run_in_background` | `bool` | `false` | 是否作为后台进程启动（适合 dev server、watch、长测试） |

## 模型可见描述

```text
Run a shell command with `bash -c` in the working directory and return stdout, stderr and the exit code. Each call starts a fresh shell: `cd`, `export` and shell variables do not persist between calls. stdin is empty, so interactive commands get EOF. Output is truncated to the first and last 15 KB of each stream. Set run_in_background to start long-running commands such as dev servers or watchers: the call returns a task_id immediately, you are notified when the command exits, bash_output reads new output and writes stdin, and task_cancel stops it. Do not append `&` to background commands. Prefer read, edit, write, glob and grep for file operations.
```

## 行为

工具属性：`read_only = False`、`concurrent_safe = False`。

- 每次调用均以独立进程组启动全新 `bash -c`（不保留前一次调用的 `cd`、`export` 或 shell 变量），附加环境变量 `PAGER=cat`、`GIT_PAGER=cat`；
- 非零退出码不是错误：返回输出与退出码交由模型判断；
- **无 OS 级文件系统沙箱**：`bash` 直接在宿主文件系统运行，不受 `LocalFileSystem` 的 `roots` 限制；风险由服务环境变量过滤（`ello.boundary`）与权限审批规则（`[permissions].ask_bash` 等）控制。

### 前台执行（`run_in_background = false`）

- stdin 绑定 `/dev/null`；
- 以 `max_output_bytes = 30_000` 调用 `env.commands.run`，stdout 与 stderr 各保留头尾 15 KB（见 [Environment](../modules/environment.md#commands)）。

### 后台执行（`run_in_background = true`）

1. `ToolScheduler` 生成 `task_id` 并调用 `BashTool.start(args, ctx, task_id)`；
2. `start` 调用 `env.commands.spawn(command, envs={"PAGER": "cat", "GIT_PAGER": "cat"})`，将 `Process` 登记至 `ctx.shells`（`BackgroundShells`，见 [`bash_output`](bash_output.md#游标与-backgroundshells)），返回等待 `process.wait()` 的任务体；
3. `ToolScheduler` 提交任务体后立即向模型返回 `TaskAccepted`：`{"status": "accepted", "task_id": "<id>"}`；
4. 后台进程 stdin 为管道（可经 [`bash_output`](bash_output.md) 写入），stderr 合并进 stdout，无固定超时；命令末尾不要追加 `&`；
5. 进程退出后，任务体通过 `ctx.shells.read_new(task_id)` 读出剩余未读输出，生成完成通知（`Background task <id> completed: ...`）写入 `SteerQueue`；若被 `task_cancel` 取消，任务体先调用 `await process.kill()` 终止整个进程组再传播 `CancelledError`；会话关闭时 `Environment.aclose()` 终止全部后台进程组。

### 审批后的前台执行

当服务权限规则（如 `[permissions].ask_bash` 或 `ask_tools`）对一条 `run_in_background = true` 的 `bash` 调用触发用户审批并获批准时，由 `NativeHarness.execute` 在独立执行上下文中运行：

- 由于后台任务与进程句柄归属于发起它的 Agent 而无法移交给下一次任务接管，`NativeHarness.execute` 会改用 `tool.call(args, ctx)` **按原命令的 `timeout` 参数前台执行**；
- 成功时审批结果文本以 `按前台执行：<输出>` 返回；抛 `ElloError` 时以 `按前台执行失败（<code>）：<message>` 返回并记为 `failed`。

## 输出

### 前台输出

```text
<stdout>
[stderr]
<stderr>
[exit code: 1]
```

- 空段省略；`[exit code: N]` 仅在非零时出现；全空且退出码为 0 时返回 `(no output)`；
- 结构化输出 `BashOutput(stdout, stderr, exit_code)`；`result_summary` 为 `exit code <N>`。

### 后台输出

- 调用结果：`TaskAccepted(status="accepted", task_id=...)`；`describe_result` 摘要为 `Running in background (task <id>)`；
- 完成通知正文：与 [`bash_output`](bash_output.md#输出) 共用尾部 30,000 字符截断规则，总是包含 `[exit code: N]`（含 `0`）；若输出已全部被 `bash_output` 读完则仅含 `[exit code: N]` 一行。

通用展示：`display` 为 `Bash` / 单行化命令（后台执行时末尾追加 ` · background`）。

## 错误

| 情况 | 结果 |
| --- | --- |
| 前台超时 | `ToolTimeoutError("Command timed out after <timeout>s")`（`B2102`），进程组已终止 |
| 无法启动 `bash` 或 `Environment` 已关闭 | `ToolError("Cannot start bash: <原因>")`（`B2101`），后台模式不创建任务 |
| `timeout` 超出 `1..600` | 参数校验失败，生成 `outcome = "retry"` 的工具结果 |
| 调用被取消 | 终止整个进程组，`ToolScheduler` 补齐取消结果 |
