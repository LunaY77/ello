# bash

在执行目录运行一条 shell 命令并返回输出。

## 参数

| 参数 | 类型 | 默认 | 说明 |
| --- | --- | --- | --- |
| `command` | `str` | 必填 | 交给 `bash -c` 执行的命令 |
| `timeout` | `int`，1–600 | `120` | 秒 |

## 行为

- 每次调用都在执行目录启动新的 `bash -c`，调用之间不保留 shell 状态：`cd`、`export`、shell 变量不会延续到下一次调用。
- stdin 为 `/dev/null`，交互式命令会立即得到 EOF。
- 额外环境变量：`PAGER=cat`、`GIT_PAGER=cat`，避免分页器等待输入。
- 以 `max_output_bytes=30_000` 调用 `env.commands.run`，每个流保留头尾各 15 KB（见 [Environment](../modules/environment.md#commands)）。
- 非零退出码不是错误：返回输出和退出码，由模型判断。
- 不支持后台进程（dev server、watch 等）；需要时另行设计。

## 输出

```text
<stdout>
[stderr]
<stderr>
[exit code: 1]
```

- 空的部分省略；`[exit code: N]` 只在非零时出现。
- 两个流都为空且退出码为 0：`(no output)`。

结构化输出 `BashOutput`：`stdout`、`stderr`、`exit_code`，两路输出分开保存（截断标记在文本中）。展示：`Bash` / 命令（多行合并为一行）；摘要：`exit code N`。

## 错误

| 情况 | 结果 |
| --- | --- |
| 超时 | `ToolTimeoutError`：`Command timed out after 120s`；进程组已被终止 |
| 无法启动 bash | `ToolError` |
| 调用被取消 | 进程组被终止，ToolScheduler 补齐取消结果 |

`timeout` 超出 1–600 由参数校验生成 `RetryPromptPart`。Tool 类级 `timeout` 保持 `None`，期限由 Environment 执行，避免与 ToolScheduler 的超时重复。

## 测试要点

stdout/stderr/退出码格式、`(no output)`、调用间不保留 `cd`、stdin 为空、输出截断标记、超时终止整个进程组（含子进程）、取消终止进程组、`timeout` 越界。
