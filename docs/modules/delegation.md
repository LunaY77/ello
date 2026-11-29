# 分派与 Harness

分派机制让主助手 Agent（`ello`）以异步事件的方式把任务分派给独立的子 Agent，在专属子会话中由原生内核或外部 CLI（如 Claude Code）执行，并在完成后以 `delegation.done` 事件回传父会话。执行边界与凭据过滤统一约束所有子进程的文件根与环境变量。

## 职责与边界

- **Agent 目录与定义校验**（`agents/__init__.py`、`agents/builtin/*.md`）：启动时加载内置与用户自定义 Agent 定义，强制隔离主助手与非主助手权限；
- **异步分派工具与接口**（`delegation.py`、`delegation_api.py`）：`delegate` 工具提交/续接/取消子任务、控制面 `/v1/agents`、`/v1/sessions/{sid}/raw`、`/v1/sessions/{sid}/cancel`；
- **执行边界与凭据剥离**（`boundary.py`）：解析 `workspace` / `full` 目录边界与跨装配期 `CredentialFilter` 环境变量过滤；
- **Harness 抽象与实现**（`harness/{__init__,native,claude_code,antigravity,raw,process}.py`）：统一封装 `NativeHarness`、`ClaudeCodeHarness`、`AntigravityHarness`、原始输出 `.raw.jsonl` 持久化以及跨平台残留进程组回收 `stop_orphan`。

不负责：

- 分派通道的并行调度、排队领取与收尾对账（由 `Worker` 负责，见[服务与控制面](shell.md)）；
- 原生工具权限门禁与审批流（见[权限门禁与审批流](permissions.md)）。

## Agent 定义与加载校验（`agents/__init__.py`）

`AgentCatalog(paths.home / "agents")` 在启动时先读取内置目录 `ello/agents/builtin/*.md`，再读取用户目录 `$ELLO_HOME/agents/*.md`；**同名文件整份覆盖内置定义**，不逐字段合并。

### 四个内置 Agent

| 名称 | `harness` | `delegable` | 角色与默认工具集 |
| --- | --- | --- | --- |
| `ello` | `native` | `false` | 主助手常驻 Agent；拥有全部编码工具 + 记忆读写删 + 主助手三工具（`delegate`、`timer`、`send_message`） |
| `coder` | `native` | `true` | 原生代码助手；拥有 12 个 `CODING` 工具（`read`、`write`、`edit`、`glob`、`grep`、`bash`、`bash_output`、`task_status`、`task_wait`、`task_cancel`、`skill`、`memory_read`） |
| `claude-coder` | `claude-code` | `true` | 外部 Claude Code 分派角色；使用 Claude Code 自身模型与工具体系 |
| `agy-coder` | `antigravity` | `true` | 外部 Antigravity（`agy` CLI）分派角色；共享 Antigravity 本地会话与工具体系 |

### 启动期强校验约束

任一定义违反以下规则均在启动阶段抛 `ValueError`：

1. `description` 去除空白后非空；
2. `grants` 中每项必须以 `/` 或 `~/` 开头；`boundary == "full"` 时禁止声明 `grants`；
3. **主助手 `ello`**：必须满足 `harness == "native"`、`delegable == False`，且 `tools` 包含全部主助手工具（`delegate`、`timer`、`send_message`）；
4. **非主助手 Agent**：严禁声明主助手工具，也严禁声明 `memory_write` 或 `memory_delete`（保证被分派者对记忆只读）；
5. **外部 Harness（`claude-code` / `antigravity`）**：禁止声明原生字段 `model`、`model_settings`、`tools`、`max_turns`；
6. **`native` Harness**：`model_settings` 仅允许包含合法的 `reasoning_effort`；`tools` 仅允许已知工具集合，省略时默认补全 `CODING`，`model` 省略时默认 `"primary"`。

## `delegate` 主助手工具与分派生命周期（`delegation.py`）

`Delegate` 仅向主助手 `ello` 装配，并在 `definition()` 中将全部 `delegable=True` 角色的 `name: description` 动态拼接到工具描述里。参数模型 `DelegateArgs`（`strict=True, extra="forbid"`）在入闸与执行前即完成 `@model_validator` 跨字段校验：

### 1. 启动与续接（`action = "start"`）

必填非空 `agent` 与 `task`（1–20000 字符），可选 `cwd`、`continue_session`，禁止填 `session_id`：

- **角色与边界校验**：目标 `agent` 必须存在且 `delegable=True`；调用 `resolve_boundary()` 校验 `cwd` 存在且位于允许目录内（省略 `cwd` 时新建默认 `$ELLO_HOME/workspace`，续接沿用原 `child.cwd`）。
- **续接强校验**（指定 `continue_session` 时）：
  - 该子会话必须属于当前父会话（`parent_id == parent`）；
  - 目标 `agent` 与 `harness` 必须与子会话记录完全一致；
  - 解析后的 `cwd` 不得与子会话原 `cwd` 不同。
- **幂等建会话与写事件**：使用 `external_id = task:<parent_sid>:<call_id>` 幂等写入 `delegation.task` 到子会话 `events` 表。新建子会话时自动取 `task[:40]` 为初始标题，写入 `parent_id` 与 `parent_call_id`，同事务 `db.notify("session", parent)`。
- **并行上限与排队估算**：分派通道并发上限由 `[delegation] max_parallel`（默认 3）控制，超出上限的子任务停留在 `events` 表排队。工具立即返回：
  ```json
  {"child_session_id": "<sid>", "status": "accepted", "queued_behind": 0}
  ```
  其中 `queued_behind` 为提交瞬间排在当前子会话之前的任务数。

### 2. 取消与排队撤销（`action = "cancel"`）

必填非空 `session_id`（必须属于当前父会话），禁止填 `agent`、`task`、`cwd`、`continue_session`：

- 调用 `worker.cancel_session(child_id, clear_pending=True)`：
  - 若子会话正在运行，取消当前任务并返回 `{"session_id": sid, "cancelled": true, "was": "running"}`；
  - 若子会话尚在排队（有 `pending` 事件、未启动任务），同事务将 `pending` 事件标为 `done`（`run_id` 保持 `NULL`）、向父会话写出 `status="cancelled"` 的 `delegation.done` 回执、并 `db.notify("session", sid)`（使会话视图的 `last_run_status` 直接呈现 `"cancelled"`），返回 `{"session_id": sid, "cancelled": true, "was": "queued"}`；
  - 若任务早已结束，返回 `{"session_id": sid, "cancelled": false, "was": "already_ended"}`。

### 3. 完成回执（`Worker.receipt`）

每次 `delegation.task` 结束（完成、失败、取消、崩溃中断或排队撤销）时，`Worker.receipt()` 将子会话最终文本截断至 `delegation.result_max_chars`（默认 8000 字符，超长追加 `"（已截断，完整内容见子会话）"`），写入 `delegation.done` 事件回到父会话 `events` 表唤醒主助手。

## 执行边界与凭据过滤（`boundary.py`）

`resolve_boundary(home, config, definition, cwd, known=credentials)` 计算每个任务生效的 `ExecutionBoundary(mode, cwd, roots, env)`：

### 目录边界（`workspace` vs `full`）

| 模式 | `roots` 计算规则 | 文件访问约束 |
| --- | --- | --- |
| `workspace`（默认） | `($ELLO_HOME/workspace, *config.execution.grants, *definition.grants, cwd)` 去重，要求所有授权路径均为绝对路径且 `cwd` 位于其中之一 | 原生文件工具经 `LocalFileSystem._resolve()` 对目标路径做 `resolve().is_relative_to(root)` 校验（拦截 `..` 与越界符号链接）；`claude-code` 与 `antigravity` 通过 `--add-dir <root>` 传递额外授权目录 |
| `full` | 空元组 `()` | 不限制目录 |

> **安全边界明示**：`workspace` 目录校验由内核文件工具层实施；**`bash` 子进程运行在 `cwd` 中，不受操作系统级文件系统沙箱约束**。安全防护依赖目录约定、环境变量隔离与[权限门禁](permissions.md)，不可将 `workspace` 边界视为恶意 shell 命令的 OS 沙箱。

### 环境变量与 `CredentialFilter` 按值剥离

`process_env(home, config, mode, extra, known=credentials)` 为子进程构造环境（并在末尾将 `$ELLO_HOME/run/bin` 追加到 `PATH`）：

1. **继承来源**：`workspace` 模式仅从宿主环境复制 `config.execution.env_allow`（默认 `PATH`、`HOME`、`LANG`、`LC_ALL`、`TZ`、`TERM`、`USER`、`SHELL`、`TMPDIR`）与外部 Harness 的 `extra`（即 `harness.claude_code.env_pass` / `harness.antigravity.env_pass`）；`full` 模式继承全部宿主环境；随后合并 `config.execution.env`。
2. **变量名黑名单**：无论 `workspace` 还是 `full`，均强制屏蔽内置敏感变量（`ELLO_API_TOKEN`、`OPENAI_API_KEY`、`ELLO_FEISHU_APP_SECRET`、`ELLO_FEISHU_APP_ID`、`LANGFUSE_PUBLIC_KEY`、`LANGFUSE_SECRET_KEY`）、`config.execution.env_deny`、所有配置节中 `SECRET_ENV_FIELDS` 声明的变量名（含 `source = "file"` 时 `config.toml` 中未启用的 `[models.profiles.*]` 里的 `api_key_env`）以及飞书 `owner_open_ids` 中的 `${ENV}` 变量名。
3. **凭据按值剥离**：除按名屏蔽外，还收集以下所有凭据值存入进程级 `CredentialFilter`（跨装配期只增不减，防止密钥轮换后旧值仍留在别名环境变量中泄漏）：
   - 黑名单变量在当前宿主环境中的非空值；
   - `config.toml` 中所有配置项的明文 `api_key`（含 `source = "file"` 时的未启用配置）；
   - Langfuse 的 `public_key`；
   - `$ELLO_HOME/run/api.token` 的当前生效值；
   - `$ELLO_HOME/models.json`（或 `models.file`）中的 `api_key`。
4. **最终过滤**：剔除一切**键在 `denied` 或值在 `values`** 中的环境变量；若 `env_pass` 显式列出的变量命中过滤，记录一条 warning 日志并剥离。

## Harness 协议与实现

`harness/__init__.py` 定义 `Harness` / `HarnessRun` 协议及 `HarnessRequest` / `HarnessResult` / `ModelEvent` / `RunInput` 数据结构。

### `NativeHarness`（`harness/native.py`）

执行原生内核会话：

- **工具与权限门禁注入**：`_session_deps()` 为主助手注入 `timer`、`send_message`、`delegate`，将 `approvals.gate` 注入 `AgentRuntime.tool_gate`，并按 `request.boundary` 构造 `LocalEnvironment(cwd, env=boundary.env, roots=boundary.roots)`；
- **会话打开与 `Tracing` 接入**：`start()` 先尝试 `Session.resume()`，遇 `SessionNotFoundError` 则调用 `Session.create(session_id=req.session_id)`；通过 `_Observer` 在每次记录落盘时回调 `shell.touch(sid)`。若 `assembly.tracing` 非空，立即调用 `tracing.attach(sid, session.definition)` 挂载到 `observer.trace` 转发全部 `record()` 与 `emit()`；
- **输入交付与图片降级**：`NativeRun._drive()` 经 `session.steer(..., idempotency_id=item.input_id)` 交付输入；若模型不支持图片（`ImageInputUnsupportedError`），自动将图片块替换为 `IMAGE_OMITTED` 文本后重新入队；进入 `finally` 关闭窗口后置 `_closing = True`，使 `NativeRun.steer()` 返回 `False`；
- **流式输出与闭合**：将内核 `ModelStream` / `ModelRetrying` / `ModelCompleted` 转为 `ModelEvent` 推给 `Drafts`；退出时在双层 `finally` 中回收未交付队列、关闭 `Session`，并确保无论 `session.close()` 是否异常都调用 `tracing.closed(sid, deleted=False)` 且补齐未闭合实时响应的 `end` 帧；
- **审批执行入口**：`NativeHarness.execute()` 供审批执行器在原任务之外独立执行单次工具调用（详见[权限门禁与审批流](permissions.md)）。

### `ClaudeCodeHarness` 与原始记录（`harness/claude_code.py`、`harness/raw.py`）

驱动外部 Claude Code CLI，不支持运行中 `steer`（固定返回 `False`）。

> **架构决策（保留受控子进程协议而非 `claude-agent-sdk`）**：`RawWriter` 与 `GET /v1/sessions/{sid}/raw`（及前端 `RawTranscript`）依赖对 Claude CLI `--output-format stream-json` 原始逐行输出（含非 JSON 行）的无损透传与持久化；官方 `claude-agent-sdk` 将输出解析为强类型对象且不提供原始行透传钩子，同时未纳入当前依赖。因此继续保留直接子进程协议，并以启动前/启动后取消态双检查（防取消竞态）、`p.returncode is not None` 保护（防 PID 复用误杀）以及 `psutil` 进程组清理加固生命周期。

1. **会话记录先行**：`start()` 打开或创建 JSONL v3 会话记录（若上次中断则先写入 `interruption_repairs` 的 `run.ended(interrupted)`），写入 `run.started` 并 `fsync`。
2. **启动参数与环境注入**：启动前先检查 `self.cancelled`，未取消时以 `start_new_session=True` 在独立进程组/会话中启动（stdout 缓冲上限 32 MiB）；启动后若已取消则立即 `_stop()` 并跳过 `_exchange()`：
   ```text
   <bin> -p --output-format stream-json --verbose --input-format text \
         --permission-mode bypassPermissions \
         [--resume <harness_ref>] \
         [--add-dir <root> ...] \
         --append-system-prompt <definition.prompt>
   ```
   环境在 `boundary.env` 基础上注入 `ELLO_SESSION_ID` 与 `ELLO_RUN_ID`，启动后立即将 `p.pid` 持久化到 `runs.harness_pid`。`_stop()` 仅在 `p.returncode is None` 时向进程组发信号，避免进程回收后的 PID 复用误杀。
3. **输入与原始输出 `.raw.jsonl`**：将拼接后的输入写入 stdin 并关闭 stdin，随后把每条 `RunInput` 记入 JSONL v3 会话记录并 `fsync`。逐行读取 stdout，经 `RawWriter` 封装为 `{seq, at, run_id, format, line | text}` 实时追加写入同目录下的 `<session>.raw.jsonl`（打开时自动截断崩溃残留半行，写入后立即 `flush` 并更新 `sessions.raw_format = "claude-code/stream-json"`，结束时 `fsync`）。
4. **续接引用与结果解析**：
   - 读到 `type == "system" && subtype == "init"` 且含 `session_id` 时，立即提交 `UPDATE sessions SET harness_ref=?`，供后续续接或崩溃后 `--resume` 使用；
   - 读到 `type == "result"` 时提取 `usage` 与 `result` 文本；`subtype == "success" && !is_error` 判定为 `completed`，否则返回 `B2201` 失败；超时（`definition.max_runtime`）返回 `B2004`；
   - stderr 截留尾部 4000 字符，经 `_safe()` 脱敏（遮蔽 `sk-*` 及环境变量中键名含 `KEY`/`TOKEN`/`SECRET`/`PASSWORD` 的值）后记日志或拼入错误消息。

### `AntigravityHarness`（`harness/antigravity.py`）

驱动外部 Antigravity CLI（`agy`），共享 Antigravity 本地会话存储，不支持运行中 `steer`：

1. **命令定位与参数构造**：`resolve_antigravity_bin` 先按 `PATH` 查找 `bin`（默认 `agy`），未命中且为默认值时检查 `~/.local/bin/agy`。`agy -p` 为必填字符串参数且忽略文本模式 stdin，启动参数为：
   ```text
   <bin> --output-format stream-json --input-format text \
         [--dangerously-skip-permissions | --mode <mode>] \
         [--model <model>] [--effort <effort>] \
         [--conversation <harness_ref>] [--add-dir <root> ...] \
         -p=<prompt>
   ```
   `agy` 无 `--append-system-prompt` 参数，首次运行将 `definition.prompt` 拼在用户消息前；经 `--conversation` 续跑时仅附带新增 `<feedback>` 块。
2. **流式原始记录与状态提取**：经 `RawWriter(..., raw_format="antigravity/stream-json")` 逐行写入 `.raw.jsonl`；从 `event == "init"` 提取顶层 `conversation_id` 更新 `sessions.harness_ref`；从 `step_update` 累加单轮 `usage` 与 `tool_calls` 避免多轮续跑重复累加 `result.usage`；`result.status == "SUCCESS"` 且退出码为 `0` 判定完成，否则按 `B2201` 失败；超时（`definition.max_runtime` 与 `harness.antigravity.timeout` 取较小正值）按 `B2004` 失败。

### 残留进程组回收（`harness/process.py`）

Ello 服务崩溃重启恢复外部 Harness（`claude-code`、`antigravity`）任务时，`stop_orphan(pid, binary, path=..., run_id=...)` 在终止进程前通过 `psutil` 严格核验身份，防止操作系统复用 PID 导致误杀：

1. **进程组组长校验**：校验 `os.getpgid(pid) == pid and os.getsid(pid) == pid`（确认其为 `start_new_session=True` 创立的独立会话/进程组组长）；
2. **运行编号与可执行文件核验**：通过 `psutil.Process(pid)` 读取 `environ()`，强制要求 `ELLO_RUN_ID == run_id`（若系统隐藏环境如 macOS 平台签名二进制返回空环境，或 `AccessDenied`，均保守拒绝回收并记录 warning）；在非 macOS 平台同时调用 `proc.exe()` 比对配置命令解析后的路径（若配置命令以 `#!` 开头则凭唯一 `ELLO_RUN_ID` 放行）；
3. **优雅到强杀**：核验通过后记录 `proc.create_time()` 并调用基于 `psutil` 的 `stop_process_group(pid, 10)`，向进程组发送 `SIGTERM` 等待最多 10 秒，超时补发 `SIGKILL`，直至进程组彻底消失。任一核验失败均不发信号，仅记录 warning。

## HTTP 控制面接口（`delegation_api.py`）

| 方法与路径 | 说明 |
| --- | --- |
| `GET /v1/agents` | 返回全部已加载 Agent 的 `name`、`description`、`harness`、`boundary`、`grants`、`model`、`tools`、`delegable`、`origin`（`builtin \| user`）、`path` 与 `resolved_model` |
| `GET /v1/sessions/{sid}/raw` | 按 `after`（默认 `-1`）与 `limit`（默认 200 上限 1000）分页读取 `.raw.jsonl`，返回 `{format, lines, last_seq, has_more_after}`；无原始记录返回 `404 A0007` |
| `POST /v1/sessions/{sid}/cancel` | 调用 `worker.cancel_session(sid)`（不清除排队事件），返回 `{cancelled: bool}`；会话不存在返回 `404 B2001` |
