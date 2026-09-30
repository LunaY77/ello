# edit

在已读取的文件中做精确字符串替换。

## 参数

| 参数 | 类型 | 默认 | 说明 |
| --- | --- | --- | --- |
| `file_path` | `str` | 必填 | 文件路径 |
| `old_string` | `str` | 必填 | 要替换的原文，非空 |
| `new_string` | `str` | 必填 | 替换后的文本，必须与 `old_string` 不同 |
| `replace_all` | `bool` | `false` | 替换全部出现；为 false 时 `old_string` 必须恰好出现一次 |

## 行为

1. 检查 [FileReadState](README.md#filereadstate)：未读过或读取后已变化，返回 `ToolError`。
2. 读取当前内容，统计 `old_string` 出现次数。
3. 若未找到，且文件使用 CRLF 换行而 `old_string` 只含 LF，则把 `old_string` 与 `new_string` 中的 LF 转为 CRLF 后再匹配一次；其余情况不做模糊匹配。
4. 次数为 0：`ToolError`；次数大于 1 且 `replace_all` 为 false：`ToolError`，给出次数。
5. 执行替换并写回，更新 FileReadState。

## 输出

```text
Edited <path>: replaced 1 occurrence.
   41	    for item in items:
   42	        total += item.price
   43	    return total
```

附上第一处替换位置前后各 4 行的新内容（`cat -n` 格式），让模型直接确认结果，不必再 read。

结构化输出 `EditOutput`：`path`、`replacements`、`patch`（`DiffHunk` 列表：`old_start`、`old_lines`、`new_start`、`new_lines`、带 ` `/`-`/`+` 前缀的 `lines`）；带行号片段只给模型。展示：`Edit` / `<path>`；摘要：`+a -r`。

## 错误

| 情况 | 文案 |
| --- | --- |
| 未读 / 已变化 | 同 [write](write.md#错误) |
| `old_string` 为空 | `old_string must not be empty. Use write to create a file.` |
| `old_string == new_string` | `new_string must differ from old_string` |
| 未找到 | `old_string not found in <path>. Read the file again and copy the exact text, including whitespace.` |
| 多处匹配 | `old_string appears 3 times in <path>. Add surrounding context to make it unique, or set replace_all.` |
| 文件不存在 | `File not found: <path>` |

## 测试要点

唯一替换、`replace_all`、多处匹配被拒、未找到、CRLF 文件、空 `old_string`、相同字符串、未读被拒、外部修改后被拒、连续两次 edit、输出片段行号正确。
