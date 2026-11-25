# `grep`

基于 `ripgrep` 搜索文件内容，支持文件列表、匹配行内容（含上下文）和按文件计数三种输出模式。

## 参数

| 参数 | JSON 参数名 / 别名 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- | --- |
| `pattern` | `pattern` | `str` | 必填 | Rust 正则表达式（ripgrep 语法） |
| `path` | `path` | `str \| None` | 执行目录 | 搜索的文件或目录 |
| `glob` | `glob` | `str \| None` | `None` | 文件过滤，例如 `*.ts`、`*.{ts,tsx}`；可用逗号或空白分隔多个，花括号内不拆分 |
| `type` | `type` | `str \| None` | `None` | ripgrep 文件类型（如 `py`、`rust`），比 `glob` 更高效 |
| `output_mode` | `output_mode` | `"files_with_matches" \| "content" \| "count"` | `"files_with_matches"` | 输出模式 |
| `after` | **`-A`** | `int >= 0 \| None` | `None` | 匹配后上下文行数（仅 `content` 模式） |
| `before` | **`-B`** | `int >= 0 \| None` | `None` | 匹配前上下文行数（仅 `content` 模式） |
| `context` | **`-C`** | `int >= 0 \| None` | `None` | 匹配前后上下文行数（仅 `content` 模式） |
| `ignore_case` | **`-i`** | `bool` | `false` | 忽略大小写 |
| `multiline` | `multiline` | `bool` | `false` | 允许跨行匹配（`-U --multiline-dotall`） |
| `head_limit` | `head_limit` | `int >= 0` | `250` | 最多返回的条目数（`content` 为行，其余为文件；`0` 表示不限制） |
| `offset` | `offset` | `int >= 0` | `0` | 跳过前 N 个条目，用于分页 |

注意：`-A`、`-B`、`-C`、`-i` 是 `GrepArgs` 的 Pydantic 字段 `alias`，工具 JSON Schema、模型传参以及 `ToolScheduler` 入闸规范化（`by_alias=True`）均使用这四个别名。

## 行为

工具属性：`read_only = True`、`concurrent_safe = True`。

先经 `env.files.get_info` 检查 `path`（支持单个文件或目录，受 `roots` 边界校验），再通过 `env.commands.run` 执行 `rg`（超时 `SEARCH_TIMEOUT = 20` 秒）：

```text
rg --hidden --no-require-git
   [-i] [-U --multiline-dotall] [--type T] [--glob G ...]
   --glob '!.git' --glob '!.hg' --glob '!.svn' --glob '!.jj' -e <pattern> <target>
```

| 模式 | 追加参数 | 处理方式 |
| --- | --- | --- |
| `files_with_matches` | `--files-with-matches` | 对匹配文件并发调用 `files.get_info`（并发上限 `_STAT_CONCURRENCY = 64`）取 `modified_time`，按降序排列后分页 |
| `content` | `--json` 及 `-A`/`-B`/`-C` | 通过 `on_stdout` 逐行解析 `rg --json` 事件（兼容非 UTF-8 base64 `bytes` 字段），仅保留 `[offset, offset + head_limit)` 范围内的行，其余只计数 |
| `count` | `--count` | 统计每文件匹配行数，按路径升序排列后分页 |

遵守 `.gitignore` 等忽略规则，包含隐藏文件，排除 VCS 目录。`rg` 二进制可通过系统 PATH 或随包附带的 bundled `rg` 提供（见 [Environment](../modules/environment.md#bundled-rglink_bundled_tools)）。

## 输出

- **`files_with_matches`**：每行一个路径；
- **`content`**：匹配行用 `path:line:text`，上下文行用 `path-line-text`，不相邻的组之间用 `--` 分隔；单行超过 `MAX_MATCH_CHARS = 500` 字符时截断并追加 `… [line truncated]`；
- **`count`**：每行 `path:N`，末尾追加 `Found <total_matches> matches across <total> files`；
- 无匹配：`No matches found`；
- 分页截断：末尾追加 `[Showing results <offset+1>-<end> of <total>. Use offset=<end> to see more.]`；
- 部分文件不可读（退出码 2 但已有结果）：在结果末尾附加 stderr 首行作为警告。

结构化输出 `GrepOutput` 按 `mode` 判别：`GrepFilesOutput(paths, total, offset, warning)`、`GrepContentOutput(lines: list[GrepLine], total, offset, warning)`、`GrepCountOutput(counts: list[GrepCount], total_matches, total, offset, warning)`。

通用展示：`display` 为 `Grep` / `"<pattern>"`（非默认路径附 ` in <path>`，非默认模式附 ` (<mode>)`）；`result_summary` 分别为 `<total> files`、`<total> lines`、`<total_matches> matches in <total> files`。

## 错误

- `rg` 退出码 1：无匹配，返回 `No matches found`（非错误）；
- `rg` 退出码 2 且无结果（如正则语法错误）：`ToolError`，带 stderr 首行；
- 有结果但 `offset >= total`：`ToolError("offset <offset> is beyond the <total> results")`；
- `rg` 不可用或超时：同 [`glob`](glob.md#错误)。
