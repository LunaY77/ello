# 内核 15 个内置工具参考

> **源码入口**：`python/packages/ello-agent/src/ello_agent/tools/builtin/__init__.py`（`BUILTIN_TOOLS`）、`tools/base.py`、`tools/registry.py`、`tools/scheduler.py`、`tools/file_state.py`
> **核心职责**：定义 `ello-agent` 内核全部 **15 个**真实注册的内置工具（文件读写搜索、Shell 执行、后台任务控制、Topic 记忆管理、Skill 加载与原生联网搜索）的契约、并发调度属性与返回规范。
> **不可违反的边界**：工具参数与输出均由 Pydantic 强类型声明；覆盖或编辑已存在文件前必须通过 `FileReadState` 校验（先读后改，防过期覆盖）；写工具与有副作用工具严格串行执行，只读并发安全工具才允许进入 `asyncio.TaskGroup` 并发批次。
> **相关文档**：[Agent 执行循环与并发调度](./agent-loop.md) · [会话存储、上下文与记忆](./session-context-and-memory.md) · [执行环境、Skills 与模型重试](./runtime-and-extensions.md)
> **验证命令**：`cd python && uv run pytest tests/unit/agent/tools tests/unit/agent/test_tools.py tests/unit/agent/test_tasks.py -q`

---

## 1. 全部 15 个内置工具总览矩阵

以下清单与 `ello_agent.tools.builtin.BUILTIN_TOOLS` 严格 1:1 对应（共 15 个工具；历史文档中的 `timer`、`delegate`、`send_message` 已移除）：

| # | 工具名 | 分组 | `read_only` | `concurrent_safe` | `parallel`（可并发） | 默认 `timeout` | 输出模型 |
| :-: | :--- | :--- | :-: | :-: | :-: | :--- | :--- |
| 1 | `read` | 文件读写与搜索 | `True` | `True` | **是** | 无 | `ReadOutput` |
| 2 | `write` | 文件读写与搜索 | `False` | `False` | 否（串行） | 无 | `WriteOutput` |
| 3 | `edit` | 文件读写与搜索 | `False` | `False` | 否（串行） | 无 | `EditOutput` |
| 4 | `glob` | 文件读写与搜索 | `True` | `True` | **是** | 无 | `GlobOutput` |
| 5 | `grep` | 文件读写与搜索 | `True` | `True` | **是** | 无 | `GrepOutput` |
| 6 | `bash` | Shell 执行 | `False` | `False` | 否（串行 / 后台） | 参数控制（默认 `120s`） | `BashOutput` |
| 7 | `bash_output` | Shell 执行 | `False` | `False` | 否（串行） | 参数控制（默认 `0s`） | `ShellOutput` |
| 8 | `task_status` | 后台任务控制 | `True` | `True` | **是** | 无 | `TaskState` |
| 9 | `task_wait` | 后台任务控制 | `True` | `True` | **是** | 无 | `TaskWaitOutput` |
| 10 | `task_cancel` | 后台任务控制 | `False` | `False` | 否（串行） | 无 | `TaskState` |
| 11 | `memory_read` | 持久化记忆 | `True` | `True` | **是** | 无 | `MemoryReadOutput` |
| 12 | `memory_write` | 持久化记忆 | `False` | `False` | 否（串行） | 无 | `MemoryWriteOutput` |
| 13 | `memory_delete` | 持久化记忆 | `False` | `False` | 否（串行） | 无 | `MemoryChange` |
| 14 | `skill` | 扩展与联网 | `True` | `True` | **是** | 无 | `SkillOutput` |
| 15 | `web_search` | 扩展与联网 | `True` | `True` | **是** | `25.0s` | `WebSearchResult` |

> **说明**：`parallel` 属性由基类计算：`self.read_only and self.concurrent_safe and self.execution_mode == "blocking"`。15 个内置工具的默认 `execution_mode` 均为 `"blocking"`；`bash` 在传入 `run_in_background=True` 时通过覆写 `start()` 动态转为后台任务。

---

## 2. 工具分类、权限拦截与调度流

所有工具调用均经过 `ToolScheduler` 的统一管线：参数校验 → `ToolGate` 权限/审批拦截 → 并发或串行分发 → 结果归一化。

```mermaid
flowchart TD
    Calls["单轮 assistant 工具调用列表"] --> Batch["ToolScheduler._batches()\n相邻 parallel=True 合批，其余单条串行"]
    Batch --> Validate{"工具存在且参数\n通过 Pydantic 校验?"}
    Validate -- "否" --> Retry["返回 outcome='retry' 的 tool 消息\n(连续 >3 次触发 ToolRetryExhaustedError)"]
    Validate -- "是" --> Gate{"配置了 runtime.tool_gate?"}
    Gate -- "被拦截 / 拒绝" --> Blocked["直接返回 Gate 生成的 tool 消息"]
    Gate -- "放行 (None) 或未配置" --> Start{"tool.start() 返回\n后台 TaskExecutor?"}
    Start -- "是 (如 bash background)" --> Bg["提交 TaskRegistry\n立即返回 TaskAccepted(task_id)\n结束后经 SteerQueue 回调"]
    Start -- "否 (blocking)" --> Exec["带 tool.timeout 执行 tool.call()"]
    Exec -- "成功" --> Ok["to_content() 给模型\nmetadata() 落盘供 UI 渲染"]
    Exec -- "ToolError / 超时" --> Fail["返回 outcome='failed' + 错误码\n交还模型决策"]
```

### 2.1 通用契约约定

- **模型视图与 UI 渲染分离**：`Tool.to_content(output)` 返回给模型阅读的文本（或文本+图片块）；`Tool.metadata(output)` 将输出序列化为 JSON 写入 `tool` 消息的 `metadata` 供客户端渲染与回放。大字段（如 `ReadOutput.lines`/`image`、`EditOutput.snippet`、`SkillOutput.body`、`MemoryReadOutput.body`）标记 `exclude=True`，不重复落盘进 `metadata`。
- **`FileReadState` 防过期覆盖**：同一 Agent 内 `read` / `write` / `edit` 共享 `FileReadState`。覆写或编辑已存在文件前，必须校验该文件已被当前 Agent 读过且磁盘 `modified_time` 未发生变化，否则抛 `ToolError` 要求重读。
- **后台任务归属隔离**：`task_status`、`task_wait`、`task_cancel` 与 `bash_output` 均先通过 `owned_task(task_id, ctx)` 校验该任务属于当前 `ctx.agent_id`，禁止跨 Agent 访问或取消他人任务。

---

## 3. 分组详细参考

### 3.1 文件读写与搜索（5 个）

#### 1. `read`（只读 / 可并发）
- **职责**：按行读取文本文件（`cat -n` 编号格式），或按魔数识别图片（PNG / JPEG / GIF / WebP）以多模态内容块直接交给模型查看。
- **参数**：
  - `file_path: str`（必填）：绝对路径或相对 `cwd` 的路径。
  - `offset: int = 1`（`≥ 1`）：起始行号（从 1 开始）。
  - `limit: int = 2000`（`≥ 1`）：最多返回行数。
- **限制与返回**：文本文件上限 `20 MiB`（前 8 KiB 含 `\0` 判为二进制拒绝），图片上限 `3.75 MiB`（`MAX_IMAGE_BYTES`）；成功读取后登记 `FileReadState`；文件未读完时末尾追加分页提示。

#### 2. `write`（写 / 串行）
- **职责**：新建文件（自动创建父目录），或整体覆盖一个已读取过的文件。
- **参数**：
  - `file_path: str`（必填）：目标路径。
  - `content: str`（必填）：完整文件内容。
- **限制与返回**：覆盖已有文件前强制检查 `FileReadState`；成功后更新读取状态。返回 `WriteOutput(path, created, num_lines, patch)`，新建时 `patch=None`，覆盖时携带 `DiffHunk` 列表；模型文本为 `Created/Updated <path> (<N> lines)`。

#### 3. `edit`（写 / 串行）
- **职责**：在已读取的文件中做精确字符串替换（支持 CRLF 自动匹配）。
- **参数**：
  - `file_path: str`（必填）：目标路径。
  - `old_string: str`（必填，不可为空）：待替换的精确原文（含缩进与空白）。
  - `new_string: str`（必填，必须与 `old_string` 不同）：替换后的新文本。
  - `replace_all: bool = False`：是否替换全部命中项；为 `False` 时 `old_string` 必须在文件中恰好出现 1 次。
- **限制与返回**：执行前强制校验 `FileReadState`；成功后更新状态。返回 `EditOutput(path, replacements, patch)`，模型文本包含替换次数与变更位置前后各 4 行带行号的新代码片段。

#### 4. `glob`（只读 / 可并发）
- **职责**：基于 `rg --files --hidden --no-require-git --sortr=modified` 按 glob 模式查找文件，遵循 `.gitignore` 且排除 `.git` 等 VCS 目录，按最近修改时间倒序返回。
- **参数**：
  - `pattern: str`（必填）：glob 模式（不含 `/` 时匹配任意深度的文件名）。
  - `path: str | None = None`：搜索根目录，默认 `cwd`。
- **限制与返回**：最多返回 `GLOB_LIMIT = 100` 条路径；超出时在模型文本末尾追加截断提示；`GlobOutput(paths, total, warning)`。

#### 5. `grep`（只读 / 可并发）
- **职责**：基于 ripgrep（Rust 正则语法）搜索文件内容，遵循 `.gitignore` 且包含隐藏文件。
- **参数**：
  - `pattern: str`（必填）：正则表达式。
  - `path: str | None = None`：目标文件或目录，默认 `cwd`。
  - `glob: str | None = None`：逗号分隔的 glob 过滤条件（如 `*.ts,*.tsx`）。
  - `type: str | None = None`：ripgrep 文件类型（如 `py`、`rust`）。
  - `output_mode: Literal["files_with_matches", "content", "count"] = "files_with_matches"`：输出模式。
  - `-A` / `-B` / `-C`（`int | None`，`≥ 0`）：仅 `content` 模式生效的上下文行数。
  - `-i: bool = False`：忽略大小写；`multiline: bool = False`：允许跨行匹配。
  - `head_limit: int = 250`（`≥ 0`，`0` 表示不限制）、`offset: int = 0`（`≥ 0`）：分页参数。
- **限制与返回**：`content` 模式下单行超过 `MAX_MATCH_CHARS = 500` 字符截断；输出为按 `mode` 判别的 `GrepFilesOutput` / `GrepContentOutput` / `GrepCountOutput`。

---

### 3.2 Shell 执行（2 个）

#### 6. `bash`（写 / 串行或后台）
- **职责**：在 `cwd` 下通过 `bash -c` 执行命令（注入 `PAGER=cat`、`GIT_PAGER=cat`）。每次调用都是全新 shell，不保留 `cd`/`export` 状态。
- **参数**：
  - `command: str`（必填）：shell 命令（后台模式不要在末尾加 `&`）。
  - `timeout: int = 120`（`1..600` 秒）：前台超时时间。
  - `run_in_background: bool = False`：为 `True` 时启动后台进程并登记至 `ctx.shells` 与 `TaskRegistry`，立即返回 `TaskAccepted(task_id)`；进程退出后通过 `SteerQueue` 交付未读输出与退出码。
- **限制与返回**：前台模式 stdin 为 `/dev/null`，stdout/stderr 各自按 `MAX_OUTPUT_BYTES = 30,000` 字节保留头尾各半；非零退出码不是错误，模型文本含 stdout、`[stderr]` 段与 `[exit code: N]`。

#### 7. `bash_output`（写 / 串行）
- **职责**：读取由 `bash(run_in_background=True)` 启动的后台命令自上次读取以来的新增输出，可选先向其 stdin 写入文本或关闭 stdin。
- **参数**：
  - `task_id: str`（必填）：后台 bash 任务的 ID。
  - `stdin: str | None = None`：读取前写入 stdin 的文本（发送整行需自带 `\n`，写入超时固定 `5s`）。
  - `close_stdin: bool = False`：写完后关闭 stdin 发送 EOF。
  - `timeout: int = 0`（`0..600` 秒）：暂无新输出时最多等待的秒数。
- **限制与返回**：仅展示最近 `30,000` 字符的新增输出，末尾附 `[running]` 或 `[exit code: N]`；返回 `ShellOutput(task_id, output, exit_code)`。

---

### 3.3 后台任务控制（3 个）

以下三个工具统一操作 `TaskRegistry` 中属于当前 Agent 的后台任务（包括后台 `bash` 任务或其他注册为后台模式的工具任务），状态机涵盖 `accepted` → `running` → `completed` / `failed` / `cancel_requested` → `cancelled` / `uncertain`。

#### 8. `task_status`（只读 / 可并发）
- **职责**：非阻塞查询后台任务当前状态。
- **参数**：`task_id: str`（必填）。
- **返回**：`TaskState(task_id, status)`，`result_summary` 为状态枚举值。

#### 9. `task_wait`（只读 / 可并发）
- **职责**：阻塞等待后台任务进入终态并返回其结果正文。
- **参数**：`task_id: str`（必填）。
- **返回**：`TaskWaitOutput(task_id, status, content)`，无正文时 `content` 为 `None`。

#### 10. `task_cancel`（写 / 串行）
- **职责**：请求取消后台任务；若是后台 shell 任务，取消收口时会由 `ToolScheduler._task_finished` 触发 `process.kill()` 终止整个进程组。已产生的副作用不保证撤销。
- **参数**：`task_id: str`（必填）。
- **返回**：`TaskState(task_id, status)`（取消请求后的状态，如 `cancel_requested` 或 `cancelled`）。

---

### 3.4 持久化记忆（3 个）

三个记忆工具均直接操作当前会话绑定的 `MemoryStore` 磁盘目录，并按当前项目根自动隔离其他项目的专属记忆。

#### 11. `memory_read`（只读 / 可并发）
- **职责**：不传 `name` 时列出当前项目可见的全部记忆摘要、类型、`revision` 与更新时间（并提示跳过的无效文件）；传 `name` 时读取单条记忆的完整正文与当前 `revision`。
- **参数**：`name: str | None = None`。
- **返回**：`MemoryReadOutput(kind="list"|"topic", topics, problems)`，正文仅输出给模型文本。

#### 12. `memory_write`（写 / 串行）
- **职责**：创建新记忆（不传 `expected_revision`），或凭 `memory_read` 返回的 `revision` 整体覆盖更新已有记忆；内容逐字节相同时不写盘并标记 `unchanged=True`。
- **参数**：
  - `name: TopicName`（必填，小写字母/数字/单连字符，`≤ 64` 字符）。
  - `description: TopicDescription`（必填，单行 `1..120` 字符）。
  - `type: MemoryType`（必填，`"user" | "feedback" | "project" | "reference"`）。
  - `body: TopicBody`（必填，`1..8000` 字符）。
  - `scope: Literal["global", "project"] = "global"`：限定范围。
  - `expected_revision: str | None = None`：更新时必填的乐观锁版本号。
- **返回**：`MemoryWriteOutput(name, operation, revision, unchanged)`；冲突抛 `MemoryConflictError`，超过 `120` 条抛 `MemoryLimitError`。

#### 13. `memory_delete`（写 / 串行）
- **职责**：凭当前 `expected_revision` 删除一条记忆（支持删除损坏的无效记忆文件）。
- **参数**：`name: str`（必填）、`expected_revision: str`（必填）。
- **返回**：`MemoryChange(name, operation="deleted", revision=None)`。

---

### 3.5 扩展与联网（2 个）

#### 14. `skill`（只读 / 可并发）
- **职责**：按名称实时从磁盘加载 `SKILL.md` 正文与所在目录（自动去除模型可能照抄的 `/` 或 `$` 前缀），遵循项目级覆盖用户级及 `ctx.allowed_skills` 白名单。
- **参数**：`skill: str`（必填，非空）。
- **返回**：`SkillOutput(level)`；模型文本为 `Base directory for this skill: <dir>\n\n<body>`。未知或被白名单拒绝时抛 `ToolError` 并列出当前可用技能名。

#### 15. `web_search`（只读 / 可并发，`timeout=25.0s`）
- **职责**：模型无关的原生实时联网搜索，基于可插拔 `SearchProvider` 按 `WebSearchConfig.fallback_order`（默认 `("google", "deepseek")`）自动降级：优先 Gemini Grounding（`GEMINI_API_KEY`），失败或半预算超时时自动切换 DeepSeek 联网搜索（`DEEPSEEK_API_KEY`）。
- **参数**：
  - `query: str`（必填，非空白）：检索词或自然语言问题。
  - `domains: list[str] | None = None`：可选域名白名单。
  - `recency: Literal["day", "week", "month", "year"] | None = None`：可选时间范围过滤。
  - `max_sources: int = 8`（`1..15`）：最多返回的引用来源数。
- **返回**：`WebSearchResult`；模型文本输出精简摘要（上限 `8,000` 字符）、编号来源列表（每条摘要片段上限 `300` 字符）以及实际命中的 `Provider` 与 `Queries`。全部失败或禁用时抛带排障建议的 `ToolError`。
