# read

读取文本文件，按行返回带行号的内容。

## 参数

| 参数 | 类型 | 默认 | 说明 |
| --- | --- | --- | --- |
| `file_path` | `str` | 必填 | 文件路径 |
| `offset` | `int ≥ 1` | `1` | 起始行号（从 1 开始） |
| `limit` | `int ≥ 1` | `2000` | 最多返回的行数 |

## 行为

1. `get_info` 取得文件信息；目录返回 `ToolError`，提示使用 glob 或 bash `ls`。
2. 文件超过 20 MB 时返回 `ToolError`，提示用 grep 或 bash 的 `head`/`sed -n` 定位片段。
3. 以 bytes 读取；前 8 KB 含 NUL 字节视为二进制，返回 `ToolError`（图像读取在出现真实需要时通过 Pydantic AI `BinaryContent` 支持）。
4. 按 UTF-8 解码（`errors="replace"`），按 `splitlines()` 切分，取 `[offset, offset + limit)` 行。
5. 在 FileReadState 中记录路径和 `modified_time`。

## 输出

`cat -n` 格式：行号右对齐到 6 位，后接制表符和行内容。

```text
     1	import asyncio
     2	
     3	async def main() -> None:
```

- 空文件：`(File is empty)`。
- `offset` 超过总行数：`ToolError`：`offset 120 is beyond end of file (80 lines)`。

结构化输出 `ReadOutput`：`path`、`start_line`、`num_lines`、`total_lines`；正文 `lines` 只给模型，不写 metadata。展示：`Read` / `<path>`（指定范围时附 `· lines a-b`）；摘要：`N lines` 或 `N of M lines`。

## 截断与上限

- 单行超过 2000 个字符时截断，并在行尾追加 `… [line truncated]`。
- 文件剩余行数超过 `limit` 时，末尾追加 `[Showing lines {start}-{end} of {total}. Use offset to read more.]`。

## 错误

见[通用约定](README.md#错误)。

## 测试要点

完整读取、offset/limit 分段、末尾提示、长行截断、空文件、offset 越界、目录、二进制、非 UTF-8、超大文件、文件不存在、读取后 FileReadState 已记录。
