# `read`

读取文本文件，按行返回带行号的内容；读取 PNG、JPEG、GIF、WebP 图片时，将图片作为多模态内容块返回给模型查看。

## 参数

| 参数 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `file_path` | `str` | 必填 | 文件路径（绝对路径或相对执行目录的路径） |
| `offset` | `int >= 1` | `1` | 起始行号（从 1 开始）；读取图片时忽略 |
| `limit` | `int >= 1` | `2000` | 最多返回的行数；读取图片时忽略 |

## 模型可见描述

```text
Read a text file and return its lines in `cat -n` format (line number, tab, content). Reads up to 2000 lines from `offset`; use `offset` and `limit` to page through long files. Images (PNG, JPEG, GIF, WebP) are returned as images for you to view. A file must be read before it can be edited or overwritten.
```

## 行为

工具属性：`read_only = True`、`concurrent_safe = True`。

1. 通过 `env.files.get_info(file_path)` 获取条目信息（路径受 `LocalFileSystem` 的 `roots` 授权边界校验）；目标是目录时抛 `ToolError`，提示使用 `glob` 或 `bash ls`；
2. 文件体积超过 `MAX_READ_BYTES = 20 * 1024 * 1024`（20 MiB）时抛 `ToolError`，提示改用 `grep` 或 `bash` 的 `head`/`sed -n`；
3. 以 `format="bytes"` 读取完整字节；
4. 调用 `sniff_image_type(data)`（`ello_agent/images.py`）按文件头识别图片（PNG `89 50 4E 47 0D 0A 1A 0A`、JPEG `FF D8 FF`、GIF `GIF87a`/`GIF89a`、WebP `RIFF....WEBP`），按内容而非扩展名判定：
   - 识别为图片时：若超过 `MAX_IMAGE_BYTES = 3_932_160`（3.75 MB），抛 `ToolError` 提示先缩放；否则在 `FileReadState` 记录 `modified_time` 并返回图片输出；
   - 非图片时：检查前 8 KiB（`_BINARY_PROBE_BYTES = 8192`）是否包含 NUL 字节，包含则视为二进制文件抛 `ToolError`；
5. 文本按 UTF-8 解码（`errors="replace"`）并按 `splitlines()` 切行，在 `FileReadState` 记录 `modified_time`；非空文件且 `offset > len(lines)` 时抛 `ToolError`；截取 `[offset - 1 : offset - 1 + limit]` 返回。

当当前模型配置声明 `image_input = False` 时，`read` 仍正常返回图片并写入历史，由 `ContextManager` 在请求视图阶段将 `input_image` 替换为占位文本 `[image omitted: the current model does not accept images]`。

## 输出

结构化输出 `ReadOutput`：

| 字段 | 类型 | 文本 | 图片 | 写入 metadata |
| --- | --- | --- | --- | --- |
| `path` | `str` | 展示路径 | 展示路径 | 是 |
| `start_line`、`num_lines`、`total_lines` | `int` | 行范围与总行数 | 均为 `0` | 是 |
| `media_type` | `str \| None` | `None` | 如 `"image/png"` | 是 |
| `size` | `int` | 字节数 | 字节数 | 是 |
| `lines` | `list[str]` | 正文行 | 空列表 | 否（`exclude=True`） |
| `image` | `bytes \| None` | `None` | 图片原始字节 | 否（`exclude=True`） |

模型内容 `to_content(output)`：

- **文本**：`cat -n` 格式（行号右对齐 6 位 + 制表符 + 行内容），空文件返回 `(File is empty)`；
  ```text
       1	import asyncio
       2	
       3	async def main() -> None:
  ```
- **图片**：OpenAI Responses 内容块列表 `[text_part("Image <path> (<media_type>, <size> bytes)"), image_part(image, media_type)]`，其中图片块为 `{"type": "input_image", "image_url": "data:<media_type>;base64,..."}`；

通用展示：`display` 为 `Read` / `<path>`（非默认范围时附加 ` · lines <start>-<end>`）；`result_summary` 文本为 `<N> lines` 或 `<N> of <M> lines`，图片为 `image, <size> bytes`。

## 截断与上限

- 单行超过 `MAX_LINE_CHARS = 2000` 字符时截断并追加 `… [line truncated]`；
- 仍有未读行时，在末尾追加 `[Showing lines <start>-<end> of <total>. Use offset to read more.]`；
- 图片不做缩放或截断，超过 3.75 MB 直接报错；
- 较早的大 `read` 结果在后续请求视图中可能被[请求级工具输出裁剪](../modules/context-pruning.md)截断。

## 错误

见[通用约定](README.md#错误)，另包括：目录、超大文件（> 20 MiB）、超大图片（> 3.75 MB）、二进制文件、`offset` 越界以及 `roots` 越界权限错误。
