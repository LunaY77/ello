# write

创建新文件，或整体覆盖已读取过的文件。修改已有文件的局部内容应使用 [edit](edit.md)。

## 参数

| 参数 | 类型 | 说明 |
| --- | --- | --- |
| `file_path` | `str` | 文件路径 |
| `content` | `str` | 完整文件内容 |

## 行为

1. 文件已存在时检查 [FileReadState](README.md#filereadstate)：未读过或读取后已变化，返回 `ToolError`。
2. `files.write` 写入内容，自动创建父目录；内容按原样写入，不改换行符。
3. 用写入后的 `modified_time` 更新 FileReadState。

## 输出

- 新建：`Created <path> (<n> lines)`
- 覆盖：`Updated <path> (<n> lines)`

结构化输出 `WriteOutput`：`path`、`created`、`num_lines`、`patch`（覆盖已有文件时为相对旧内容的 `DiffHunk` 列表，新建时为 null）。展示：`Write` / `<path>`；摘要：`created, N lines` 或 `+a -r`。

## 错误

| 情况 | 文案 |
| --- | --- |
| 已存在但未读 | `<path> exists but has not been read. Read it first before overwriting.` |
| 读取后被修改 | `<path> has been modified since it was last read. Read it again before overwriting.` |
| 目标是目录 | `<path> is a directory` |

## 测试要点

新建文件与父目录、覆盖已读文件、未读覆盖被拒、外部修改后覆盖被拒、连续两次 write、写入后 read 内容一致、FileReadState 更新。
