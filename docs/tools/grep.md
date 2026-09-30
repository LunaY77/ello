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
rg --hidden --no-require-git
   [-i] [-U --multiline-dotall] [--type T] [--glob G ...]
   --glob '!.git' --glob '!.hg' --glob '!.svn' --glob '!.jj' -e <pattern> <target>
```

VCS 排除规则放在用户 `glob` 之后，理由同 [glob](glob.md#行为)。

与 [glob](glob.md#行为) 相同，rg 在搜索根目录（`path` 为文件时取其所在目录）下运行，`<target>` 为 `.` 或该文件名，`--glob` 因此相对搜索根目录匹配。

| 模式 | 追加参数 | 处理 |
| --- | --- | --- |
| `files_with_matches` | `--files-with-matches` | rg 多线程搜索；对匹配文件并发调用 `files.get_info`（并发上限 64）取 `modified_time`，按降序排序后分页 |
| `content` | `--json` 与上下文参数 | 通过 `on_stdout` 逐行解析 rg JSON 事件，只保留 `offset + head_limit` 范围内的行，其余只计数 |
| `count` | `--count` | 每个文件的匹配行数，按路径排序后分页 |

- 遵守 `.gitignore` 等忽略规则，包含隐藏文件，排除 VCS 元数据目录；与 [glob](glob.md) 一致，给出 `glob` 参数时同样适用 rg 的覆盖语义。
- `content` 使用 JSON 输出，避免路径或内容中的冒号导致解析错误。
- `multiline` 为 false 时，模式中不能出现字面换行（`\n`），rg 以退出码 2 报错，作为 `ToolError` 返回。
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
- `content` 中超过 500 个字符的行只保留前 500 个字符，并追加 `… [line truncated]`；rg 的 `--max-columns` 在 `--json` 输出下不生效，因此截断由工具完成。

结构化输出按 `mode` 判别：`GrepFilesOutput(paths)`、`GrepContentOutput(lines: [{path, line, text, is_match}])`、`GrepCountOutput(counts: [{path, count}], total_matches)`，都带分页前的 `total`、本页起点 `offset` 和 `warning`（rg stderr 提示）。`--` 分隔由模型文本生成，Client 按行号是否连续自行判断。展示：`Grep` / `"<pattern>"`（附非默认的路径和模式）；摘要：`N files`、`N lines` 或 `N matches in M files`。

## 错误

- rg 退出码 1：无匹配，不是错误。
- rg 退出码 2 且有结果（部分文件不可读）：正常返回结果，末尾附 stderr 第一行。
- rg 退出码 2 且无结果（例如正则语法错误）：`ToolError`，带 stderr 第一行。
- 有结果但 `offset` 不小于结果总数：`ToolError`：`offset 300 is beyond the 120 results`（与 read 的 `offset` 越界一致）。
- 找不到 `rg`、超时：同 [glob](glob.md#错误)。

## 为什么用 ripgrep

对比了 claude-code（调用随包分发的 rg 二进制）、codex（删除 grep 工具，让模型在 shell 中运行 rg）和 ya-mono（经 FileOperator 逐个读取文件，再用 Rust 做内存匹配）：

- rg 多线程遍历，正确处理嵌套 `.gitignore`，取消时直接结束进程；
- 搜索在 Environment 内以一条命令执行，本机和远端 sandbox 行为一致、只需一次往返；逐文件读取在远端会退化为每个文件一次 RPC；
- Server 依赖 PyPI 的 `ripgrep-bin`（官方二进制的 wheel）；本机 profile 把只含 `rg` 链接的目录追加到 PATH 末尾，系统已安装的 `rg` 优先（[Environment](../modules/environment.md#path-与-bundled-rg)）；不提供纯 Python 降级实现；
- 保留结构化工具而不只依赖 bash：参数、分页和截断稳定，中小模型更容易正确使用。

## 测试要点

三种输出模式、上下文行与 `--` 分隔、`-i`、`multiline`、`glob` 多模式与花括号、`type`、`head_limit`/`offset` 分页与提示、`head_limit=0`、长行截断、mtime 排序、忽略规则、无匹配、正则错误、部分文件不可读、超时。
