# `write`

创建新文件，或整体覆盖已读取过的文件。修改已有文件的局部内容优先使用 [`edit`](edit.md)。

## 参数

| 参数 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `file_path` | `str` | 必填 | 文件路径（绝对路径或相对执行目录的路径） |
| `content` | `str` | 必填 | 完整文件内容 |

## 行为

工具属性：`read_only = False`、`concurrent_safe = False`。

1. 检查目标文件是否已存在（路径受 `LocalFileSystem` 的 `roots` 授权边界校验）：
   - 若为目录，抛 `ToolError`；
   - 若为已有文件，调用 [`ctx.file_state.check`](README.md#filereadstate) 校验该文件已在当前 Agent 读取过且 `modified_time` 未变化，否则抛 `ToolError`；随后读取旧内容用于计算 diff；
   - 若文件不存在，允许直接新建，无需先读；
2. 调用 `env.files.write(file_path, content)` 自动创建父目录并原样写入（不转换换行符）；
3. 用写入后的 `EntryInfo` 更新 `FileReadState`，支持后续连续编辑或覆写。

**审批与 `read_version`**：当服务权限规则要求人工审批此次 `write` 时，`Approvals.gate` 会在入闸时调用 `ctx.file_state.snapshot(path)`，仅保存目标文件最后读取时间戳到审批记录的 `read_version`。用户批准后，`NativeHarness.execute` 用该 `read_version` 恢复 `FileReadState` 再执行写入；若审批等待期间文件被外部修改，`FileReadState.check` 仍会拒绝覆盖。

## 输出

- 模型文本：新建为 `Created <path> (<n> lines)`，覆盖为 `Updated <path> (<n> lines)`；
- 结构化输出 `WriteOutput`：`path`、`created`、`num_lines`、`patch`（覆盖时为相对旧内容的 `DiffHunk` 列表，新建时为 `None`）；
- 通用展示：`display` 为 `Write` / `<path>`；`result_summary` 新建为 `created, <N> lines`，覆盖为 `+<added> -<removed>`。

## 错误

| 情况 | 文案 |
| --- | --- |
| 已存在但未读 | `<path> exists but has not been read. Read it first before overwriting.` |
| 读取后被修改 | `<path> has been modified since it was last read. Read it again before overwriting.` |
| 目标是目录 | `<path> is a directory` |
| 超出 `roots` 授权边界或权限不足 | `路径不在授权目录内` / `Permission denied: <path>` |
