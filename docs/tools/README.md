# 工具参考

本目录是 Ello 全部内置工具与服务主助手工具的权威参考。所有工具均实现内核 `Tool[Args, Output]` 契约（`ello_agent/tools/base.py`），文件与命令类工具通过 [Environment](../modules/environment.md) 执行，记忆工具通过 `UserLibrary.memory()` 访问用户记忆目录，主助手工具由 Ello 服务在启动主助手会话时动态注入。

## 内置工具（`ello_agent/tools/builtin/`）

`BUILTIN_TOOLS` 注册以下内核内置工具，Agent 定义通过 `tools` 字段显式选择可见集合（服务中非主助手 Agent 禁止选择 `memory_write` 与 `memory_delete`）：

| 工具 | 作用 | `read_only` + `concurrent_safe` |
| --- | --- | --- |
| [`read`](read.md) | 按行读取文本文件；读取 PNG/JPEG/GIF/WebP 图片交给模型查看 | 是 |
| [`write`](write.md) | 创建新文件或整体覆盖已读取文件 | 否 |
| [`edit`](edit.md) | 在已读取文件中做精确字符串替换 | 否 |
| [`glob`](glob.md) | 基于 ripgrep 按 glob 模式查找文件（按 mtime 降序） | 是 |
| [`grep`](grep.md) | 基于 ripgrep 搜索文件内容（`files_with_matches` / `content` / `count`） | 是 |
| [`bash`](bash.md) | 在执行目录运行 shell 命令，支持 `run_in_background` 后台模式 | 否 |
| [`bash_output`](bash_output.md) | 读取后台 `bash` 的增量输出，并可写入或关闭 `stdin` | 否 |
| [`skill`](skill.md) | 按名称加载 [Skill](../modules/skills.md) 正文与目录 | 是 |
| [`memory_read`](memory_read.md) | 列出当前项目可见记忆，或读取单条记忆正文与 revision（见 [Memory](../modules/memory.md)） | 是 |
| [`memory_write`](memory_write.md) | 创建或按 `expected_revision` 覆盖一条记忆 | 否 |
| [`memory_delete`](memory_delete.md) | 按 `expected_revision` 删除一条记忆 | 否 |
| [`web_search`](web_search.md) | 实时联网检索（优先 Gemini Grounding，自动降级 DeepSeek 联网搜索） | 是 |
| `task_status` / `task_wait` / `task_cancel` | 查询、等待与取消当前 Agent 提交的后台任务（如后台 `bash`） | `task_status` / `task_wait` 为是；`task_cancel` 为否 |

## 主助手工具（服务动态注入）

以下工具仅由 Ello 服务（`ello/shell.py` → `NativeHarness`）在运行主助手 Agent（`name == "ello"`）时动态注入，不在内核 `BUILTIN_TOOLS` 中，非主助手 Agent 不可使用：

| 工具 | 实现位置 | 作用 | `read_only` + `concurrent_safe` |
| --- | --- | --- | --- |
| [`timer`](timer.md) | `ello/facade_tools.py` | 创建、列出与取消一次性提醒（`once`）与周期重复日程（`recurring`） | 否 |
| [`delegate`](delegate.md) | `ello/delegation.py` | 向可分派 Agent 异步派发后台子任务、续接或取消子会话 | 否 |
| [`send_message`](send_message.md) | `ello/facade_tools.py` | 经外发队列向用户发送消息（支持 `attended` 直发与 `proactive` 免打扰时段顺延） | 否 |

## 文件布局

```text
ello_agent/tools/
├── base.py               # Tool[Args, Output]、ToolContext、ToolDisplay、TaskAccepted
├── file_state.py         # FileReadState（防过期覆盖与审批快照）
├── registry.py           # ToolRegistry（按名查找、JSON Schema 导出、回放展示）
├── scheduler.py          # ToolScheduler、ToolRound、ToolGate
├── shells.py             # BackgroundShells（后台 bash 进程与游标）
└── builtin/
    ├── __init__.py       # BUILTIN_TOOLS 与全部参数/输出类型导出
    ├── _diff.py          # 结构化 DiffHunk 计算
    ├── _fs.py            # 路径解析与展示、异常转 ToolError、cat -n 格式化
    ├── _memory.py        # 记忆工具共享的项目根与可见性 helper
    ├── _ripgrep.py       # ripgrep 命令执行、超时、VCS 排除与 JSON 解码
    ├── _search.py        # 联网搜索配置、SearchProvider 协议与 Google / DeepSeek 实现
    ├── _shell.py         # 后台输出尾部截断与完成文案格式
    ├── _tasks.py         # 后台任务归属校验
    ├── read.py / write.py / edit.py / glob.py / grep.py / web_search.py
    ├── bash.py / bash_output.py / skill.py
    ├── memory_read.py / memory_write.py / memory_delete.py
    └── task_status.py / task_wait.py / task_cancel.py

ello/
├── facade_tools.py       # 主助手工具 Timer、SendMessage 与 facade_tools()
└── delegation.py         # 主助手工具 Delegate
```

## 调度、权限门禁（`ToolGate`）与参数规范化

`ToolScheduler`（`ello_agent/tools/scheduler.py`）是工具调用的唯一执行边界：

1. **并发分批**：连续相邻且满足 `read_only and concurrent_safe and execution_mode == "blocking"` 的调用在同一 `TaskGroup` 中并发执行，其余调用按序串行；
2. **先校验后入闸**：先查找工具并用 `tool.args_type.model_validate_json(arguments)` 校验参数；未知工具或校验失败直接返回 `outcome = "retry"` 的 `function_call_output`（附结构化校验错误与修正提示），不经过 `ToolGate`；
3. **入闸参数规范化**：若配置了 `gate: ToolGate`，调度器在调用 `gate(normalized_call, ctx)` 之前，将参数统一重序列化为：
   ```python
   args.model_dump_json(exclude_unset=True, by_alias=True)
   ```
   - `exclude_unset=True`：只保留模型显式传入的字段，不混入未传默认值；
   - `by_alias=True`：保留如 `grep` 的 `-A`、`-B`、`-C`、`-i` 等外部别名；
   - 审批摘要、`args_hash`、权限规则匹配（`ello/permissions.py`）以及用户批准后的执行回放都基于同一份规范化 JSON；
   - 若 `gate` 返回 `Message`（如被规则拒绝或已提交用户审批），`ToolScheduler` 直接将其作为本次调用结果，不执行 `start`/`call`；返回 `None` 时继续正常执行。

## 路径

- 参数中的路径可为绝对路径或相对执行目录的路径；路径解析与授权目录（`roots`）检查由 `Environment.files` 完成；
- 输出中的路径位于执行目录内时显示为相对路径，否则显示绝对路径。

## 输出

- `call` 返回类型化输出对象；模型看到的是 `to_content(output)` 返回的内容（`ToolContent`）：通常为纯文本，`read` 读取图片时为 `[input_text, input_image]` 内容块列表（图片为内联 base64 data URL）；
- 结构化输出序列化为 JSON 写入工具消息的 `meta.metadata` 供上层展示；标记 `exclude=True` 的大字段（如 `read` 正文与图片字节、`edit` 片段、`skill` 正文、`memory_read` 正文）不写入 metadata；
- 各工具通过 `display(args, cwd)` 提供标题与单行参数摘要，通过 `result_summary(output)` 提供结果摘要；
- 单次调用的截断由工具自行完成，截断标记统一使用方括号行（如 `[Showing lines 1-2000 of 5231. Use offset to read more.]`）；较早的大工具输出在后续请求视图中可进一步被[请求级工具输出裁剪](../modules/context-pruning.md)截断。

## FileReadState

`FileReadState`（`ello_agent/tools/file_state.py`）挂在 `ToolContext.file_state`，防止模型基于过期内容覆盖文件：

- `read` 成功后记录文件绝对路径与 `modified_time`（部分读取与图片读取均记录）；
- `write` 覆盖已有文件、`edit` 修改文件前调用 `check(info, display)`：文件未读过或读取后被修改则抛出 `ToolError`；
- `write`、`edit` 成功后以写入后的 `modified_time` 更新状态，支持连续修改；`write` 新建文件不要求先读；
- **审批 `read_version` 快照**：当 `edit` 或 `write` 触发服务人工审批时，`Approvals.gate` 通过 `ctx.file_state.snapshot(path)` 仅导出目标文件的最后读取版本，存入 `approvals.read_version`；用户批准后 `NativeHarness.execute` 用该 `read_version` 重建 `FileReadState` 再执行，避免审批等待期间外部修改被覆盖；
- 会话恢复（resume）后 `FileReadState` 为空，模型需重新 `read` 后再修改。

## 错误

| 情况 | 结果 |
| --- | --- |
| `FileNotFoundError` | `ToolError`：`File not found: <path>` |
| `IsADirectoryError` / `NotADirectoryError` | `ToolError`：`<path> is a directory` / `Not a directory: <path>` |
| `PermissionError` | `ToolError`：无 errno 时保留原消息（如 `路径不在授权目录内`），否则 `Permission denied: <path>` |
| `FileExistsError` | `ToolError`：`File already exists: <path>` |
| `TimeoutError` | `ToolTimeoutError`（`B2102`） |
| 业务前置条件不满足 | `ToolError`（`B2101`）或记忆子类错误（`B2301`–`B2304`） |
| 未知工具或参数校验失败 | `ToolScheduler` 生成 `outcome = "retry"` 的工具结果 |
| 其他未预期异常 | `ToolScheduler` 记录日志并挂起 `InternalError`（`A0001`） |
