# read

读取文本文件，按行返回带行号的内容；读取 PNG、JPEG、GIF、WebP 图片时，把图片交给模型查看。

## 参数

| 参数 | 类型 | 默认 | 说明 |
| --- | --- | --- | --- |
| `file_path` | `str` | 必填 | 文件路径 |
| `offset` | `int ≥ 1` | `1` | 起始行号（从 1 开始）；读取图片时忽略 |
| `limit` | `int ≥ 1` | `2000` | 最多返回的行数；读取图片时忽略 |

## 描述

模型可见的工具描述（`description`）在原有文案后追加一句：

```text
Read a text file and return its lines in `cat -n` format (line number, tab, content). Reads up to 2000 lines from `offset`; use `offset` and `limit` to page through long files. Images (PNG, JPEG, GIF, WebP) are returned as images for you to view. A file must be read before it can be edited or overwritten.
```

内置工具只有一份描述，不随当前模型是否支持图片变化：工具定义是 prompt cache 前缀的一部分，也在 Agent 创建时固定。

## 行为

1. `get_info` 取得文件信息；目录返回 `ToolError`，提示使用 glob 或 bash `ls`。
2. 文件超过 20 MB 时返回 `ToolError`，提示用 grep 或 bash 的 `head`/`sed -n` 定位片段。
3. 以 bytes 读取。
4. `sniff_image_type(data)`（`agent/images.py`）按文件头识别图片：PNG `89 50 4E 47 0D 0A 1A 0A`、JPEG `FF D8 FF`、GIF `GIF87a`/`GIF89a`、WebP `RIFF....WEBP`。按内容而不是扩展名判断，扩展名错误的图片也能识别，扩展名为 `.png` 的文本文件仍按文本读取。
5. 是图片时：
   - 超过 `MAX_IMAGE_BYTES`（3.75 MB）返回 `ToolError`：`{path} is an image of {size} bytes, larger than the 3.75 MB image limit. Resize it first, for example with bash.`；
   - 否则在 FileReadState 中记录路径和 `modified_time`，返回图片输出（见下）。
6. 不是图片时：前 8 KB 含 NUL 字节视为二进制，返回 `ToolError`（文案不变）。
7. 文本按 UTF-8 解码（`errors="replace"`），按 `splitlines()` 切分，取 `[offset, offset + limit)` 行，在 FileReadState 中记录路径和 `modified_time`。

读取图片不做缩放或重新编码：Server 不引入图像处理依赖，provider 会自行缩放过大的尺寸；字节上限覆盖了 provider 的请求体上限。BMP、SVG 等其他格式按原有规则处理（BMP 含 NUL 字节，返回二进制错误；SVG 是文本）。

模型档案 `image_input = false` 时 `read` 仍返回图片输出；图片保存在历史中，请求视图把它替换为占位文本（[Agent 架构 §5.4](../design/agent.md#54-用户输入与图片)），模型因此知道读到的是图片但看不到内容。工具不感知当前模型，结果不随模型切换而改变。

## 输出

`ReadOutput` 增加两个字段，文本输出的现有字段不变：

| 字段 | 类型 | 文本 | 图片 | 写入 metadata |
| --- | --- | --- | --- | --- |
| `path` | `str` | 展示路径 | 展示路径 | 是 |
| `start_line`、`num_lines`、`total_lines` | `int` | 行范围 | 均为 `0` | 是 |
| `media_type` | `str \| None`，缺省 `None` | `None` | 如 `image/png` | 是 |
| `size` | `int`，缺省 `0` | 字节数 | 字节数 | 是 |
| `lines` | `list[str]` | 正文行 | 空 | 否（`exclude=True`） |
| `image` | `bytes \| None` | `None` | 图片字节 | 否（`exclude=True`） |

两个新字段都有缺省值，旧会话中的 metadata 仍能通过 `describe_result` 校验并得到摘要。

- 文本：`to_content` 返回 `cat -n` 格式字符串，与现有行为逐字节一致（行号右对齐到 6 位，后接制表符和行内容）。

  ```text
       1	import asyncio
       2	
       3	async def main() -> None:
  ```

- 图片：`to_content` 返回内容块列表 `[text_part(f"Image {path} ({media_type}, {size} bytes)"), image_part(image, media_type)]`，图片是 base64 data URL 的 `image_url` 块。tool 消息的 `content` 因此是多模态工具结果（LiteLLM 对不支持的 provider 把图片移到随后的 user 消息），metadata 不含图片字节，Client 从 `content` 中的 `image_url` 块取图渲染。
- 空文件：`(File is empty)`。
- `offset` 超过总行数：`ToolError`：`offset 120 is beyond end of file (80 lines)`。

展示：`Read` / `<path>`（指定范围时附 `· lines a-b`，图片同样按参数显示）。摘要：文本为 `N lines` 或 `N of M lines`；图片为 `image, {size} bytes`（按 `media_type` 是否为空区分）。

codegen 的 `tools.schema.json` 中 `read` 的 output schema 随之增加 `media_type`、`size`，运行 `make schema`。

## 截断与上限

- 单行超过 2000 个字符时截断，并在行尾追加 `… [line truncated]`。
- 文件剩余行数超过 `limit` 时，末尾追加 `[Showing lines {start}-{end} of {total}. Use offset to read more.]`。
- 图片不截断；超过 `MAX_IMAGE_BYTES` 直接报错。
- 较早的大 `read` 结果在请求视图中可能被裁剪，见[请求级工具输出裁剪](../modules/context-pruning.md)。

## 错误

见[通用约定](README.md#错误)。

## 测试要点

完整读取、offset/limit 分段、末尾提示、长行截断、空文件、offset 越界、目录、二进制、非 UTF-8、超大文件、文件不存在、读取后 FileReadState 已记录。

图片：四种格式各一例，tool 消息的 `content` 为 `[str, image_url 内容块]` 且 `media_type` 正确；扩展名为 `.txt` 的 PNG 按图片返回；扩展名为 `.png` 的文本按文本返回；超过 3.75 MB 的图片报错；metadata 不含图片字节；`result_summary` 为 `image, N bytes`；FileReadState 已记录；文本输出与改动前逐字节一致。
