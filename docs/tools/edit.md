# `edit`

在已读取的文件中执行精确字符串替换。

## 参数

| 参数 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `file_path` | `str` | 必填 | 文件路径（绝对路径或相对执行目录的路径） |
| `old_string` | `str` | 必填 | 要替换的原文（含空白与缩进），非空 |
| `new_string` | `str` | 必填 | 替换后的文本，必须与 `old_string` 不同 |
| `replace_all` | `bool` | `false` | 是否替换全部出现；为 `false` 时 `old_string` 必须恰好出现一次 |

## 行为

工具属性：`read_only = False`、`concurrent_safe = False`。

1. 校验 `old_string` 非空且 `old_string != new_string`；
2. 获取文件信息（受 `roots` 授权边界校验）并经 [`ctx.file_state.check`](README.md#filereadstate) 确认文件已读取且 `modified_time` 未变化；
3. 读取文件全文并匹配 `old_string`：若未找到且文件内容含 CRLF（`\r\n`）而 `old_string` 仅含 LF（`\n`），自动将 `old_string` 与 `new_string` 中的 LF 转为 CRLF 后再匹配；不做其他模糊匹配；
4. 出现次数为 0 抛 `ToolError`；出现次数大于 1 且 `replace_all = False` 时抛 `ToolError` 并报告次数；
5. 执行替换并写回文件，以新的 `EntryInfo` 更新 `FileReadState`。

**审批与 `read_version`**：当服务权限规则要求审批此次 `edit` 时，`Approvals.gate` 通过 `ctx.file_state.snapshot(path)` 记录目标文件的读取版本至 `approvals.read_version`；用户批准后由 `NativeHarness.execute` 还原 `FileReadState` 执行替换，确保审批等待期间若文件发生外部变更不会被静默覆盖。

## 输出

模型文本（附第一处替换位置前后各 4 行 `cat -n` 格式新内容）：

```text
Edited <path>: replaced 1 occurrence.
   41	    for item in items:
   42	        total += item.price
   43	    return total
```

- 结构化输出 `EditOutput`：`path`、`replacements`、`patch`（`DiffHunk` 列表：`old_start`、`old_lines`、`new_start`、`new_lines`、`lines`）、`snippet`（`exclude=True`，不写入 metadata）；
- 通用展示：`display` 为 `Edit` / `<path>`；`result_summary` 为 `+<added> -<removed>`。

## 错误

| 情况 | 文案 |
| --- | --- |
| 未读 / 已变化 | 同 [`write`](write.md#错误) |
| `old_string` 为空 | `old_string must not be empty. Use write to create a file.` |
| `old_string == new_string` | `new_string must differ from old_string` |
| 未找到 | `old_string not found in <path>. Read the file again and copy the exact text, including whitespace.` |
| 多处匹配 | `old_string appears <N> times in <path>. Add surrounding context to make it unique, or set replace_all.` |
| 文件不存在 | `File not found: <path>` |
| 超出 `roots` 授权边界或权限不足 | `路径不在授权目录内` / `Permission denied: <path>` |
