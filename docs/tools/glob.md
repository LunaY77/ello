# `glob`

按 glob 模式查找文件，结果按修改时间降序排列（最近修改的在前）。

## 参数

| 参数 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `pattern` | `str` | 必填 | glob 模式，例如 `**/*.py`、`src/**/test_*.ts` |
| `path` | `str \| None` | 执行目录 | 搜索根目录（须为目录） |

## 行为

工具属性：`read_only = True`、`concurrent_safe = True`。

通过 `env.commands.run` 在搜索根目录（`cwd=<path>`）下执行 `ripgrep`：

```text
rg --files --hidden --no-require-git --sortr=modified
   --glob <pattern>
   --glob '!.git' --glob '!.hg' --glob '!.svn' --glob '!.jj' .
```

- `EXCLUDE_VCS` 排除规则置于用户 `--glob` 之后（`rg` 中后出现的 `--glob` 优先），避免 `**/*` 误入 `.git` 等 VCS 元数据目录；
- 遵守 `.gitignore`、`.ignore`、`.rgignore`（含嵌套目录），不要求所在目录是 git 仓库；包含隐藏文件；
- 不含 `/` 的模式匹配任意深度的文件名（`*.py` 等价于 `**/*.py`）；
- 超时 `SEARCH_TIMEOUT = 20` 秒，单次最多保留 `GLOB_LIMIT = 100` 条路径；
- `path` 会先经 `env.files.get_info` 检查（受 `roots` 授权边界与目录类型校验）。

## 输出

每行一个路径（按[通用约定](README.md#路径)显示），最多 100 行：

- 超过 100 条：末尾追加 `[Showing 100 of <total> files. Use a more specific pattern or path.]`；
- 无结果：`No files found`。

结构化输出 `GlobOutput`：`paths`（最多 100 条）、`total`（匹配总数）、`warning`（部分目录无权限等时的 stderr 首行提示，无告警时为 `None`）。通用展示：`display` 为 `Glob` / `<pattern>`（指定 `path` 时附 ` in <path>`）；`result_summary` 为 `<total> files`。

## 错误

- `path` 不存在、不是目录或不在授权目录内：`ToolError`；
- `rg` 退出码 2 且无输出（如非法 glob 语法）：`ToolError`，附 stderr 首行；
- `rg` 不可用（退出码 127 或启动失败）：`ToolError("ripgrep (rg) is not available in this environment")`；
- 超过 20 秒：`ToolTimeoutError("Search timed out after 20s. Narrow the path.")`。
