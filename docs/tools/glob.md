# glob

按 glob 模式查找文件，最近修改的排在前面。

## 参数

| 参数 | 类型 | 默认 | 说明 |
| --- | --- | --- | --- |
| `pattern` | `str` | 必填 | glob 模式，例如 `**/*.py`、`src/**/test_*.ts` |
| `path` | `str \| None` | 执行目录 | 搜索根目录 |

## 行为

通过 `env.commands.run` 执行 ripgrep（选型理由见 [grep](grep.md#为什么用-ripgrep)）：

```text
rg --files --hidden --no-require-git --sortr=modified
   --glob <pattern>
   --glob '!.git' --glob '!.hg' --glob '!.svn' --glob '!.jj' .
```

VCS 排除规则放在模式之后：rg 中后出现的 `--glob` 优先，否则 `**/*` 这类模式会重新包含 `.git` 下的文件。

命令在搜索根目录下运行（`cwd=<path>`）：rg 的 `--glob` 相对进程工作目录匹配，这样模式才相对搜索根目录生效；输出路径相对搜索根目录，由工具还原后按通用约定显示。

- 遵守 `.gitignore`、`.ignore`、`.rgignore`（包括嵌套目录中的规则），不要求所在目录是 git 仓库；包含隐藏文件，排除 VCS 元数据目录。
- rg 的 `--glob` 是覆盖规则：被忽略的文件或目录若与模式匹配，会被重新包含。`*.py`、`**/*.py` 不匹配目录名，被忽略的目录（如 `node_modules/`、`build/`）因此仍被跳过；`**/*` 这类也匹配目录名的模式会进入被忽略的目录。这与 Claude Code 一致，是有意接受的 rg 语义。
- 模式语义是 ripgrep glob：相对于搜索根目录匹配；不含 `/` 的模式匹配任意深度的文件名（`*.py` 等价于 `**/*.py`）。
- `--sortr=modified` 让 rg 单线程按修改时间降序输出；只列文件、不读内容，速度足够。
- 超时 20 秒。

## 输出

每行一个路径（按[通用约定](README.md#路径)显示），最多 100 行。

- 超过 100 个：末尾追加 `[Showing 100 of 2341 files. Use a more specific pattern or path.]`
- 无结果：`No files found`

结构化输出 `GlobOutput`：`paths`（最多 100 条）、`total`；`total > len(paths)` 表示已截断。展示：`Glob` / `<pattern>`（指定目录时附 `in <path>`）；摘要：`N files`。

## 错误

- `path` 不存在或不是目录：`ToolError`。
- rg 退出码 2 且无输出（例如非法 glob）：`ToolError`，带 stderr 第一行。
- 找不到 `rg`：`ToolError`：`ripgrep (rg) is not available in this environment`。
- 超时：`ToolTimeoutError`，提示缩小 `path`。

## 测试要点

基本匹配、嵌套 `.gitignore`、隐藏文件、`.git` 排除、mtime 排序、100 条截断、无结果、非法模式、`path` 不存在、执行目录外的绝对路径。
