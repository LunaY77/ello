# 内置工具

状态：已确认，Phase 2 实现。

本目录是每个内置工具的权威设计。所有工具遵循 [Agent 架构](../design/agent.md#6-tool-call-扩展点)中的 `Tool[Args, Output]` 契约，通过 [Environment](../modules/environment.md) 访问文件和进程；memory 工具例外，它们读写 Server 自己的用户目录，不经过 Environment。

| 工具 | 作用 | `read_only` + `concurrent_safe` |
| --- | --- | --- |
| [read](read.md) | 按行读取文本文件；读取图片交给模型查看 | 是 |
| [write](write.md) | 创建或整体覆盖文件 | 否 |
| [edit](edit.md) | 精确字符串替换 | 否 |
| [glob](glob.md) | 按 glob 模式查找文件 | 是 |
| [grep](grep.md) | 用 ripgrep 搜索文件内容 | 是 |
| [bash](bash.md) | 在执行目录运行 shell 命令，可在后台运行 | 否 |
| [bash_output](bash_output.md) | 读取后台 bash 的新输出，写入 stdin | 否 |
| [skill](skill.md) | 按名称加载 skill 的正文和目录（见 [Skill](../modules/skills.md)） | 是 |
| [schedule](schedule.md) | 创建、列出、暂停、恢复、删除当前会话的定时任务（见[定时任务](../modules/schedule.md)） | 否 |
| [request_user_input](request_user_input.md) | 向用户提出一到三个问题并等待回答；`requires_user`，非交互会话中不存在 | 否（`read_only`，但不并发：同一 Agent 至多一个挂起的问题） |
| [memory_read](memory_read.md) | 列出可见记忆，或读取一条记忆的正文和 revision（见 [Memory](../modules/memory.md)） | 是 |
| [memory_write](memory_write.md) | 创建或整体覆盖一条记忆，更新时校验 revision | 否 |
| [memory_delete](memory_delete.md) | 按 revision 删除一条记忆 | 否 |

Code Mode 的 `run_code` 不是内置工具：它只在工具模式为 `code` 时由 `create_agent` 装配，把定义选择的工具作为程序中的函数，见 [Code Mode](../modules/code-mode.md#run_code)。

`schedule` 需要构造时注入的 `ScheduleService`，不在 `BUILTIN_TOOLS` 中：代码位于 `schedule/tool.py`，由装配根放进 `AgentRuntime.tools`，定义的 `tools` 列出它时才对模型可见。

工具名和参数名与 Claude Code 对齐（`file_path`、`old_string`、`new_string`、`replace_all`、`head_limit` 等），主流模型在这套接口上调用错误最少。memory 工具没有 Claude Code 对应物（它用通用文件工具读写记忆目录），以 `memory_` 前缀命名。代码位于 `agent/tools/builtin/`，每个工具一个模块（`read.py`、`write.py`、`edit.py`、`glob.py`、`grep.py`、`bash.py`、`bash_output.py`、`skill.py`、`memory_read.py`、`memory_write.py`、`memory_delete.py`、`task_status.py`、`task_wait.py`、`task_cancel.py`、`request_user_input.py`）；共享代码按主题放在 `_fs.py`（路径解析与显示、文件异常转换、行号格式）、`_diff.py`（结构化 diff）、`_ripgrep.py`（rg 执行与解析）、`_tasks.py`（任务归属检查）、`_shell.py`（后台输出格式），`FileReadState` 位于 `agent/tools/file_state.py`，`BackgroundShells` 位于 `agent/tools/shells.py`，`UserInputBroker` 与问题、回答模型位于 `agent/tools/user_input.py`。工具模块之间不互相 import。内置工具是否可见仍由 `AgentDefinition.tools` 显式选择。

## 路径

- 参数中的路径可以是绝对路径或相对执行目录的路径；解析由 Environment 完成。
- 输出中的路径：位于执行目录内时显示为相对路径，否则显示绝对路径。

## 输出

- `call` 返回类型化输出（每个工具文档的"输出"一节列出字段）。模型看到的是 `to_content(output)` 生成的内容，不是 JSON：通常是纯文本；`read` 读取图片时是文本加 `image_url`（data URL）内容块 的列表（`ToolContent`，见 [Agent 架构 §6.2](../design/agent.md#62-ello-的工具对象)）。输出的 JSON 写入 tool 消息的 `metadata` 供 Client 渲染，标 `exclude` 的大字段（read 正文与图片字节、edit 片段）不写入。
- 所有输出中的 `path` 都是展示路径，与模型文本一致。
- 每个工具提供通用展示：`display(args)` 给出标题和一行参数摘要（如 `Read` / `src/a.py · lines 1-200`），`result_summary(output)` 给出一行结果摘要（如 `exit code 1`、`+3 -1`）。
- 每个工具自己决定截断方式，并在输出中明确写出截断了什么、如何取得更多（例如 `offset`）。截断标记统一用方括号行，例如 `[Showing lines 1-2000 of 5231. Use offset to read more.]`。
- 没有 ToolScheduler 层的统一兜底截断。较早的大工具结果只在请求视图中被裁剪，历史保持完整，见[请求级工具输出裁剪](../modules/context-pruning.md)。

## FileReadState

防止模型基于过期内容覆盖文件。每个 Agent 持有一个 `FileReadState`，经 `ToolContext.file_state` 提供给工具：

- `read` 成功后记录该文件的绝对路径和 `modified_time`（部分读取同样记录）；
- `write` 覆盖已有文件、`edit` 修改文件前，要求该文件已记录，且当前 `modified_time` 与记录一致；否则返回 `ToolError`，提示先 `read`；
- `write`、`edit` 成功后用写入后的 `modified_time` 更新记录，因此可以连续编辑；
- `write` 创建新文件不要求先读；
- 会话恢复后状态为空，模型需要重新读取文件后才能修改。bash 修改文件会使记录失效，这是预期行为。

## 错误

| 情况 | 结果 |
| --- | --- |
| `FileNotFoundError` | `ToolError`：`File not found: <path>` |
| `IsADirectoryError` | `ToolError`：`<path> is a directory` |
| `PermissionError` | `ToolError`：`Permission denied: <path>` |
| `TimeoutError` | `ToolTimeoutError`（B2102） |
| 业务前置条件不满足（未读、已变化、匹配不唯一等） | `ToolError`（B2101），文案给出下一步 |
| 参数校验失败 | ToolScheduler 生成 `outcome = "retry"` 的 tool 消息 |
| 其他异常 | ToolScheduler 按未知异常处理（`InternalError`） |

## 每个工具文档的结构

用途、参数、行为、输出、截断与上限、错误、测试要点。
