# 内置工具集、并发屏障与跨平台安全沙箱

本篇定义领域无关基础工具包 `server/pkg/agent/builtin/` 的 17 个工具（12 个必注册 + 5 个按需条件注入）与控制面 `server/biz/service/harness/native/` 5 个域控制工具的解耦边界、全量参数与并发属性、`tool.FileState` 读后写冲突拦截、Go 1.25 `os.OpenRoot`（`server/pkg/safefs/`）防路径穿越与 Windows NTFS Junction 沙箱，以及有界流式截断与 `server/pkg/envguard/` 子进程环境净化。关联阅读：[Agent 执行循环](agent-loop.md) · [运行时回调、MCP 与多级 Skills](runtime-and-extensions.md) · [三层权限与统一审批](../features/07-permissions-and-unified-approvals.md)。

---

## 1. 17 个领域无关基础工具与 5 个域控制工具的解耦边界

如果把业务系统的工作项表、审批收件箱直接写进内核工具包，Agent 内核就会与 SQLite 表结构锁死；反之，如果把未配置后端依赖的空壳工具（如未接入联网搜索源时的 `web_search`）一律塞进工具注册表，模型就会反复尝试调用不可用工具浪费轮次。

Ello 在工具装配层划分出两道清晰边界：
1. **`server/pkg/agent/builtin.RegisterAll(reg, deps)`（17 个领域无关基础工具）**：
   - **12 个必注册核心工具**：`read`、`write`、`edit`、`glob`、`grep`、`bash`、`bash_output`、`memory_read`、`memory_write`、`memory_delete`、`plan_update`、`skill`；
   - **5 个条件按需注入工具**：仅当 `builtin.Dependencies` 中对应的能力接口非 `nil` 时才向 `tool.Registry` 注册，绝不向模型暴露无法执行的冗余 Schema——`spawn_subagent`（需 `SubagentRunner != nil`）、`task_status` / `task_wait` / `task_cancel`（需 `Tasks != nil`）、`web_search`（需 `WebSearcher != nil`）。
2. **`server/biz/service/harness/native/`（5 个控制面域工具）**：
   - 进程内 `native` 引擎运行在 Go 控制面进程中，无需绕行外部 CLI 子进程，由 `harness/native` 在 `RegisterAll` 之后按需通过 `reg.Replace` 注入 5 个直连领域服务的工具：**`item_read`**、**`item_create`**、**`item_update`**、**`item_comment`**（需 `WorkItems != nil`）与 **`ask_user`**（需 `Inbox != nil && AskWaiters != nil`）；
   - 这 5 个域工具连同 `spawn_subagent` 被标记为平台内部受控工具（`isInternalControlTool`），本身不触发高危命令审批弹窗，其数据边界直接由 `workitem.Service` 乐观锁与 `AskWaiterRegistry` 挂起协议保障（外部 CLI 引擎则通过 `ello items *` 与 `ello ask` 对等获得相同能力）。

---

## 2. 工具完整参数、并发属性与超时真值表

所有工具的 JSON Schema 均强制声明 `"additionalProperties": false`，多传未知字段或类型不符时由 `tool.Scheduler` 在执行前拦截并返回 `OutcomeRetry`。

### 2.1 `pkg/agent/builtin` 12 个必注册基础工具

| # | 工具名 | 调度并发属性 | 超时上限 | 必填参数 | 可选参数与范围 | 核心执行契约与安全约束 |
| :-: | :--- | :--- | :---: | :--- | :--- | :--- |
| 1 | `read` | 只读并发 | 无固定上限 | `file_path` | `offset` (`>=1`, 默认 `1`), `limit` (`1..2000`, 默认 `2000`) | 经 `safefs.Open` 读取行号格式化文本或魔数嗅探内联图片（`PNG/JPEG/GIF/WebP`），在 `FileState` 登记 `(ModTime, SHA-256)`；拒绝目录与前 `8192` 字节含 `\x00` 的二进制文件 |
| 2 | `write` | **串行写 + 路径锁** | 无固定上限 | `file_path`, `content` | — | 在 `os.OpenRoot` 内新建文件（自动递归建 `0755` 父目录）或全量覆写已有文件；**覆写已有文件前强制通过 `FileState.Check` 校验已读且磁盘未变**，返回 `DiffHunk` |
| 3 | `edit` | **串行写 + 路径锁** | 无固定上限 | `file_path`, `old_string`, `new_string` | `replace_all` (`bool`, 默认 `false`) | 强制 `FileState.Check` 后按 **4 级确定性匹配**替换（精确匹配 → 行尾空白归一化 → 唯一统一缩进偏移对齐 → 失败返回最相近 3 段候选代码），保留原文件 CRLF/LF 风格并返回 Unified Diff |
| 4 | `glob` | 只读并发 | **`20s`** | `pattern` (`doublestar/v4`) | `path` (沙箱内相对子路径) | 遍历 `os.OpenRoot` 目录树，跳过 `.git`/`node_modules`/`dist` 等 12 类构建缓存及一切软链/NTFS Junction，按修改时间**降序**返回最多 `100` 条路径 |
| 5 | `grep` | 只读并发 | **`20s`** | `pattern` (正则) | `path`, `glob`, `output_mode` (`files_with_matches`\|`content`\|`count`), `-A`/`-B`/`-C`, `-i`, `multiline`, `head_limit` (`1..200`, 默认 `100`), `offset` | 优先在 `proc.TreeGuard` 下运行 `rg --hidden --no-follow --no-require-git -e <pattern> -- <target>` 并用 `sb.Resolve` 二次复核每条命中路径；无 `rg` 时自动回退纯 Go 沙箱正则扫描 |
| 6 | `bash` | **串行写** | 默认 **`120s`**<br>（`1..600s`） | `command` | `timeout` (`1..600`), `run_in_background` (`bool`) | 注入 `CI=true`、`GIT_TERMINAL_PROMPT=0`、`PAGER=cat` 等非交互环境；POSIX 用 `/bin/bash`（回退 `/bin/sh`），Windows 按 `pwsh -> powershell.exe -> cmd.exe` 解析并**封禁 `System32\bash.exe` 与 `WindowsApps\bash.exe` 防 WSL 逃逸 Job Object** |
| 7 | `bash_output` | **串行写** | `0..600s` | `task_id` | `stdin` (`string`), `close_stdin` (`bool`), `timeout` (`0..600`) | 拉取后台 Shell 自上次读取后的增量脱敏输出，支持先向子进程 `stdin` 写入输入或发 EOF，返回运行状态或退出码 |
| 8 | `memory_read` | 只读并发 | 随 `ctx` | — | `name` (省略列目录摘要，传入读指定主题全文，支持 `project:<topic>`) | 调用注入的 `MemoryStore` 读取 Bot 或关联 Project 的两层记忆（详见 [两层记忆、`SOUL.md` 与整理](../features/11-layered-memory-soul-and-tidying.md)） |
| 9 | `memory_write` | **串行写** | 随 `ctx` | `name`, `description`, `type`, `body` | `scope` (`global`\|`project`), `expected_revision` | `type` 限定 `user\|feedback\|project\|reference`；带 `expected_revision` 乐观锁创建或更新主题文件，未变更时幂等返回 `unchanged: true` |
| 10 | `memory_delete` | **串行写** | 随 `ctx` | `name`, `expected_revision` | — | 校验乐观锁 `expected_revision` 一致后删除目标记忆主题，防并发误删新写入内容 |
| 11 | `plan_update` | **串行写** | 随 `ctx` | `steps` (`[{title, status?}]`) | `steps[].status` (`pending\|in_progress\|done\|blocked`，默认 `pending`) | 原子替换 `compaction.WorkingLedger` 中的结构化步骤进度，确保多轮上下文压缩后当前执行计划完整留存 |
| 12 | `skill` | 只读并发 | 随 `ctx` | `skill` (技能名称) | — | 按控制面五级覆盖顺序读取目标 `SKILL.md` 正文与基准目录路径；未命中时返回可用技能列表辅助模型自纠错 |

### 2.2 `pkg/agent/builtin` 5 个条件注入工具与 `harness/native` 5 个域控制工具

| 归属层 | 工具名 | 注入前置条件 | 调度并发属性 | 必填参数 | 可选参数与核心契约 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **`builtin` 条件 (5)** | `spawn_subagent` | `deps.SubagentRunner != nil` | 只读并发（内部 `sem=3`） | `prompt` | `role` (`explore`\|`verify`\|`review`), `max_turns` (`1..40`, 默认 `15`), `model_tier` (`fast`\|`same`), `background` (`bool`)；**硬锁嵌套深度 `MaxSubagentDepth = 1`**（禁止子代理套娃），`explore/review` 仅授 `read,grep,glob`，`verify` 额外授 `bash` |
| | `task_status` | `deps.Tasks != nil` | 只读并发 | `task_id` | 非阻塞查询后台子任务当前状态与摘要 |
| | `task_wait` | `deps.Tasks != nil` | 只读并发 | `task_id` | 阻塞等待指定后台子任务进入终态并返回完整结果 |
| | `task_cancel` | `deps.Tasks != nil` | **串行写** | `task_id` | 取消指定后台子任务并联动 `proc.TreeGuard` 终止关联进程树 |
| | `web_search` | `deps.WebSearcher != nil` | 只读并发（**`25s`**） | `query` | `domains` (`string[]`), `recency` (`day\|week\|month\|year`), `max_results` (`1..20`), `endpoint`；对 `endpoint` 与返回 `Sources[].URL` 强制跑 `netguard.ValidatePublicHTTPURL` 拦截私网/回环/云元数据 SSRF |
| **`harness/native` 域 (5)** | `item_read` | `svc.WorkItems != nil` | 只读并发 | `item_id` | 直读扁平工作项状态、描述、资源链接与评论列表（详见 [工作项、决策卡与全局一叠](../features/06-work-items-decisions-and-deck.md)） |
| | `item_create` | `svc.WorkItems != nil` | **串行写** | `title` | `description`, `done_means`, `owner_bot_id`（默认当前 Bot）, `status` (`planned\|in_progress`), `priority` (`p0..p3`)；自动绑定当前 `session_id` |
| | `item_update` | `svc.WorkItems != nil` | **串行写** | `item_id` | `expected_revision`, `status` (6 态), `title`, `description`, `waiting_note`, `priority` (`p0..p3`)；未传 `expected_revision` 时先读当前版本再走乐观锁更新 |
| | `item_comment` | `svc.WorkItems != nil` | **串行写** | `item_id`, `text` | 以当前 `bot_id`（`author_kind="bot"`）向目标工作项追加进展或结论评论 |
| | `ask_user` | `svc.Inbox != nil && svc.AskWaiters != nil` | **串行写**（挂起等待） | `question`, `options` (`>=2` 项 `{id, label}`) | `multi_select`, `allow_note`, `options[].{description, recommended}`；**先在 `AskWaiterRegistry` 预注册通道再落库 `inbox_items (kind='choice')`**，阻塞至用户在对话流决策卡或一叠拍板后恢复执行 |

---

## 3. 只读并发批次与写串行屏障

单轮模型返回多个工具调用时，`tool.Scheduler` 仅将相邻且同时满足 `ReadOnly() == true && ConcurrentSafe() == true` 的调用合并进 `gopool.CtxGo`（最大并发信号量 `8`）；任何写文件、Shell 或未显式信任的外部 MCP 工具都会形成独立串行屏障：

```mermaid
flowchart LR
    subgraph Calls["单轮模型输出 5 个 ToolCalls"]
        C1["1. read(a.go)"]
        C2["2. grep(Handler)"]
        C3["3. edit(a.go)"]
        C4["4. item_update(witem_1)"]
        C5["5. bash(go test ./...)"]
    end

    B1["批次 1 · 只读并发 (readSem <= 8) · read(a.go) + grep(Handler)"]
    Wait1(("wg.Wait() 落定屏障"))
    B2["批次 2 · 串行写 + 路径锁 · ApprovalHook -> FileState.Check -> edit(a.go)"]
    B3["批次 3 · 串行域更新 · item_update(witem_1)"]
    B4["批次 4 · 串行子进程 · ApprovalHook -> TreeGuard -> bash(go test ./...)"]

    Calls --> B1 --> Wait1 --> B2 --> B3 --> B4
```

两条关键防竞态约束：
- **审批改参重验 Schema**：当人工在审批卡上修改了工具入参（`ApprovalModify`）后，调度器在执行前强制对新 JSON 重新执行一次 Schema 校验，防止手误输入非法字段穿透到工具内部。
- **`FileState` 读后写双重指纹（`ModTime + SHA-256`）**：为杜绝模型未读文件凭幻觉盲目全量覆盖，或在开发者刚用外部编辑器保存修改后用旧上下文覆盖代码，`FileState` 在 `read` 时登记文件的 UTC 修改时间与完整字节 `SHA-256`；对已存在文件调用 `write` 或 `edit` 时同时核验 **“当前会话已读过 + 磁盘 `ModTime` 一致 + 磁盘 `SHA-256` 一致”**，任一失配立即报错要求重新 `read`，写成功后原地刷新指纹供连续多次 `edit` 顺畅推进。

---

## 4. Go 1.25 `os.OpenRoot` 沙箱、流式截断与环境净化

### 4.1 `server/pkg/safefs/` 跨平台路径沙箱五道防线

所有文件读写与检索工具每次操作均打开 Go 1.25 内核级 `*os.Root` 句柄，并在进入 `OSRoot()` 前通过 `Sandbox.Resolve` 完成五项跨平台过滤：
1. **剥离并拦截扩展前缀与非法路径语法**：拒绝 Windows 扩展设备前缀（`\\?\`、`\\.\`、`\\?\UNC\`）、盘符相对路径（`C:foo`）、根相对路径（`\sub`）、控制字符与 NUL 字节；
2. **拦截 NTFS 备用数据流与尾随混淆**：拒绝任何包含 `:` 的路径段（阻断 `secret.txt::$DATA` / `:stream`）以及段尾带点号或空格的路径（阻断 Windows Win32 静默截断绕过，如 `api.token.`）；
3. **拦截 Windows 保留设备名**：在全平台统一拒绝 `CON`、`PRN`、`AUX`、`NUL`、`COM1..COM9`、`LPT1..LPT9`（含带扩展名变体如 `NUL.txt`），防止进程挂死在字符设备上；
4. **全祖先链 `os.Lstat` + 重解析点失败封闭检查**：逐级核查 POSIX 符号链接与 Windows `FILE_ATTRIBUTE_REPARSE_POINT`（覆盖 NTFS Directory Junction），命中任意软链、Junction 或 `EvalSymlinks` 越出沙箱根即返回 `ErrUnsafePath`；
5. **内核级 `*os.Root` 句柄操作**：所有最终 `Open` / `OpenFile` / `Stat` / `Mkdir` 均经由 `*os.Root` 相对描述符完成，从操作系统层面阻断检查与打开之间的 TOCTOU 软链替换竞态。

### 4.2 有界流式截断与 `envguard` 环境净化

| 防护环节 | 硬上限与机制常量 | 运行时保护行为 |
| :--- | :--- | :--- |
| **`read` 体积与分页上限** | 文本 `MaxReadBytes = 20 MiB` · 图片 `MaxImageBytes = 3.75 MiB` · 单次 `2,000` 行 / `40,000` 字符 | 超出字符预算时按完整行截断并追加 `Use offset=Y+1 to read more` 指引，不在多字节 UTF-8 中间截断 |
| **`grep` 输出上限** | `head_limit <= 200`（默认 `100`）· 单行 `500` 字符 · 总计 `30,000` 字符 | 支持 `offset` 翻页；`rg` 超时 `20s` 由 `proc.TreeGuard` 整棵子进程树终止 |
| **`bash` 前台头尾环形采集** | `stdout` 与 `stderr` 各 `MaxShellOutputBytes = 30,000` B（**头 `15,000` B + 尾 `15,000` B**） | `headTailCapture` 在子进程疯狂刷出 GB 级日志时内存恒定封顶 `<= 30 KB`；拼接前自动对齐 UTF-8 字符边界并标注省略字节数；超时先给 `2s` 宽限期再整树强杀 |
| **`bash_output` 后台未读环** | 未读增量上限 `60,000` B | 溢出时保留最新尾部输出；前台与后台全部输出返回前均强制经过 `SecretRedactor.RedactText` 擦除动态与静态密钥 |
| **`envguard` 子进程环境净化** | `envguard.SanitizeEnvWithExtraPass` | 拉起任何 Shell 子进程前剥离宿主机 `ELLO_API_TOKEN` 及 `*_API_KEY`、`*_SECRET`、`*_TOKEN`、`*_PASSWORD`、`*_CREDENTIAL` 等敏感环境变量，仅放行显式列入 `ExtraEnvPass` 白名单的单次运行作用域凭据 |

---

## 5. 关键工程取舍

1. **可选工具按非空依赖条件注册，对比静态全量注册后在执行期报错**：
   - **备选路线**：无论宿主是否配置 `WebSearcher` 或后台任务管理器，一律向模型暴露全部 17 个工具定义，调用时再返回“功能未启用”。
   - **当前取舍**：多余的工具定义每轮都会白白占用数百 Token 的系统提示前缀，还会诱使模型做无谓试探。改为仅在能力依赖非 `nil` 时注册对应 Schema，既省下常驻上下文预算，又消除无效工具调用。
2. **流式头尾定长环形缓冲（15KB + 15KB），对比 `io.ReadAll` 读完再截断字符串**：
   - **备选路线**：用 `bytes.Buffer` 接住子进程全部输出，等命令退出后再截取前几百行。
   - **当前取舍**：一条忘加过滤的日志打印命令就能在几秒内吐出数 GB 数据打爆守护进程内存（OOM）。在管道读取阶段就地采用头尾双定长缓冲，既完整保留了命令开头的启动参数信息和末尾的崩溃报错栈，又将单命令缓冲内存严格锁死在常数级。
3. **`edit` 四级确定性缩进匹配 + 失败候选片段提示，对比严格单级精确匹配或模糊行号替换**：
   - **备选路线**：要求 `old_string` 空格分毫不差否则直接报错，或允许模型按行号区间盲目替换。
   - **当前取舍**：按行号替换在连续多处修改后极易因行号漂移改错代码；而完全死板的空白匹配又常因 Tab/空格缩进层级差一格反复失败。依次尝试精确匹配、行尾空白归一化、唯一整体缩进偏移对齐，并在失败时直接回显文件中最接近的 3 段带行号真实代码，在零误改风险下显著提高了单次编辑命中率。
