# grep

用 ripgrep 搜索文件内容。

## 参数

| 参数 | 类型 | 默认 | 说明 |
| --- | --- | --- | --- |
| `pattern` | `str` | 必填 | Rust 正则表达式（rg 语法） |
| `path` | `str \| None` | 执行目录 | 搜索的文件或目录 |
| `glob` | `str \| None` | — | 文件过滤，例如 `*.ts`、`*.{ts,tsx}`；可用逗号或空格分隔多个，花括号内不拆分 |
| `type` | `str \| None` | — | rg 文件类型，例如 `py`、`rust`；比 `glob` 更高效 |
| `output_mode` | `"files_with_matches" \| "content" \| "count"` | `files_with_matches` | 输出形态 |
| `-A` / `-B` / `-C` | `int ≥ 0 \| None` | — | 匹配后 / 前 / 前后的上下文行数，仅 `content` |
| `-i` | `bool` | `false` | 忽略大小写 |
| `multiline` | `bool` | `false` | 允许跨行匹配（`-U --multiline-dotall`） |
| `head_limit` | `int` | `250` | 最多返回的条目数：`content` 为行，其他模式为文件；`0` 表示不限制 |
| `offset` | `int ≥ 0` | `0` | 跳过前 N 个条目，用于分页 |

## 行为

通过 `env.commands.run` 执行 rg，公共参数：

```text
rg --hidden --no-require-git --max-columns 500 --max-columns-preview
   --glob '!.git' --glob '!.hg' --glob '!.svn' --glob '!.jj'
   [-i] [-U --multiline-dotall] [--type T] [--glob G ...] -e <pattern> <path>
```

| 模式 | 追加参数 | 处理 |
| --- | --- | --- |
| `files_with_matches` | `--files-with-matches` | rg 多线程搜索；对匹配文件并发调用 `files.get_info`（并发上限 64）取 `modified_time`，按降序排序后分页 |
| `content` | `--json` 与上下文参数 | 通过 `on_stdout` 逐行解析 rg JSON 事件，只保留 `offset + head_limit` 范围内的行，其余只计数 |
| `count` | `--count` | 每个文件的匹配行数，按路径排序后分页 |

- 遵守 `.gitignore` 等忽略规则，包含隐藏文件，排除 VCS 元数据目录；与 [glob](glob.md) 一致。
- `content` 使用 JSON 输出，避免路径或内容中的冒号导致解析错误。
- 超时 20 秒。

## 输出

`files_with_matches`：每行一个路径。

`content`：

```text
src/app.py:12:    config = load_config()
src/app.py-13-    return config
--
src/cli.py:40:config = load_config(path)
```

匹配行用 `path:line:text`，上下文行用 `path-line-text`，不相邻的组之间用 `--` 分隔。

`count`：每行 `path:N`，末尾 `Found 57 matches across 9 files`。

- 结果被截断：末尾追加 `[Showing results {offset+1}-{end} of {total}. Use offset={end} to see more.]`
- 无结果：`No matches found`
- rg 省略的超长行显示为 rg 自带的 `[Omitted long line ...]` 预览。

## 错误

- rg 退出码 1：无匹配，不是错误。
- rg 退出码 2 且有结果（部分文件不可读）：正常返回结果，末尾附 stderr 第一行。
- rg 退出码 2 且无结果（例如正则语法错误）：`ToolError`，带 stderr 第一行。
- 找不到 `rg`、超时：同 [glob](glob.md#错误)。

## 为什么用 ripgrep

对比了 claude-code（调用随包分发的 rg 二进制）、codex（删除 grep 工具，让模型在 shell 中运行 rg）和 ya-mono（经 FileOperator 逐个读取文件，再用 Rust 做内存匹配）：

- rg 多线程遍历，正确处理嵌套 `.gitignore`，取消时直接结束进程；
- 搜索在 Environment 内以一条命令执行，本机和远端 sandbox 行为一致、只需一次往返；逐文件读取在远端会退化为每个文件一次 RPC；
- Server 依赖 PyPI 的 `ripgrep-bin`（官方二进制的 wheel），`LocalEnvironment` 把它放到 PATH 前面；不提供纯 Python 降级实现；
- 保留结构化工具而不只依赖 bash：参数、分页和截断稳定，中小模型更容易正确使用。

## 测试要点

三种输出模式、上下文行与 `--` 分隔、`-i`、`multiline`、`glob` 多模式与花括号、`type`、`head_limit`/`offset` 分页与提示、`head_limit=0`、mtime 排序、忽略规则、无匹配、正则错误、部分文件不可读、超时。
