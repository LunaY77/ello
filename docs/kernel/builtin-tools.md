# Agent 17 个原生内置工具、并发屏障与安全沙箱

本篇定义领域无关工具包 `server/pkg/agent/builtin/` 全部 17 个原生工具的分类参数契约、`tool.Scheduler` 只读并发与写串行屏障规则、Go 1.25 `os.Root` 跨平台文件沙箱（`server/pkg/safefs/`）与 `tool.FileState` 先读后改不变量，以及有界流式截断与环境清洗机制（`server/pkg/{envguard,netguard,proc}/`）。关联阅读：[Agent 执行循环与模型层](agent-loop.md) · [运行时回调、MCP 与 Skills](runtime-and-extensions.md) · [三层权限体系与内联审批](../product/07-permissions-and-inline-approvals.md)。

---

## 1. 领域无关依赖装配（`builtin.Dependencies` & `RegisterAll`）

`server/pkg/agent/builtin/` 通过 `builtin.RegisterAll(reg, deps)` 一次性将 17 个原生工具注册进 `*tool.Registry`，所有宿主能力均通过无业务耦合的结构体或窄接口传入：

- **本地工作区与进程基础依赖**：`WorkDir`（沙箱基准根目录）、`FileState`（跨工具共享的先读后改指纹表，留空自动新建）、`Shells`（后台 Shell 任务管理器）、`Redactor`（输出实时脱敏器）、`ExtraEnv` 与 `ExtraEnvPass`（清洗宿主机敏感变量后显式注入并放行的子进程运行环境，供单 Run 临时凭据安全穿透）。
- **可选上层回调依赖**：`Memory`（`MemoryStore`）、`Plan`（`PlanStore`，通常直接挂载 `*compaction.WorkingLedger`）、`Skills`（`SkillProvider`）、`SubagentRunner`（配合 `SubagentDepth` 控制嵌套层数）、`Tasks`（`TaskManager`）、`WebSearcher`（配合 `WebSearchPolicy` 出站网络策略）。
- **空依赖安全降级不变量**：任一可选回调接口为 `nil` 时，工具仍正常注册 Schema；若模型调用了未装配后端依赖的工具，立即返回清晰的 `ErrKindTool` 结构化错误消息，**绝不触发空指针 `panic`**。

---

## 2. 全部 17 个原生工具分类参数契约真值表

所有工具 Schema 均强制开启 `"additionalProperties": false`；传入未声明字段或类型不符时，调度器直接拦截并返回 `OutcomeRetry` 提示模型修正参数。

### 2.1 文件读写与代码检索组（5 个 · 全部受 `safefs.Open` 沙箱约束）

| # | 工具名 | 并发属性 & 超时 | 必填参数 | 可选参数与取值范围 | 核心执行契约与返回元数据 |
| :-: | :--- | :--- | :--- | :--- | :--- |
| 1 | `read` | 只读并发<br>无固定超时 | `file_path` (`string`, 非空) | `offset` (`int >= 1`, 默认 `1`)<br>`limit` (`1..2000`, 默认 `2000`) | 读取文本（`cat -n` 行号格式）或内联图片（魔数嗅探 `PNG / JPEG / GIF / WebP`），并在 `FileState` 登记 `(ModTime, SHA256)` 指纹；拒绝目录与含 NUL 字节的二进制文件 |
| 2 | `write` | **串行写 + 路径锁**<br>无固定超时 | `file_path` (`string`, 非空)<br>`content` (`string`) | — | 新建文件（在 `os.Root` 内自动递归建 `0755` 父目录）或全量覆写已存在文件；**覆写已有文件前强制通过 `FileState.Check` 校验先读后改**，成功后刷新指纹并返回结构化 `DiffHunk` |
| 3 | `edit` | **串行写 + 路径锁**<br>无固定超时 | `file_path` (`string`, 非空)<br>`old_string` (`string`, 非空)<br>`new_string` (`string`, 须异于 `old_string`) | `replace_all` (`bool`, 默认 `false`) | 强制 `FileState.Check` 后执行 **4 级确定性匹配替换**（① 精确子串 → ② 行尾空白归一化 → ③ 唯一统一空格缩进偏移自动对齐 → ④ 失败输出最相近 3 段候选代码辅助自纠错），自动兼容 CRLF 并返回 Unified Diff 与前后 4 行带行号片段 |
| 4 | `glob` | 只读并发<br>**`20s`** | `pattern` (`string`, 非空，基于 `doublestar/v4`) | `path` (`string`, 沙箱内子目录) | 遍历 `os.Root` 文件树，按修改时间**降序**返回最多 `100` 条相对路径；自动跳过 `.git / node_modules / .venv / dist / build / __pycache__` 等 12 类缓存目录，遇软链或 NTFS Junction 立即跳过绝不跨越 |
| 5 | `grep` | 只读并发<br>**`20s`** | `pattern` (`string`, 正则表达式) | `path` (`string`), `glob` (`string`, 逗号分隔), `output_mode` (`files_with_matches` 默认 \| `content` \| `count`), `-A`/`-B`/`-C` (`int >= 0`), `-i` (`bool`), `multiline` (`bool`), `head_limit` (`1..200`, 默认 `100`), `offset` (`int >= 0`) | 优先在 `proc.TreeGuard` 下运行 `rg --hidden --no-follow --no-require-git -e <pattern> -- <target>`（`--` 阻断连字符参数注入，结果路径逐条经 `sb.Resolve` 二次复核）；无 `rg` 或执行异常时无缝回退纯 Go 沙箱正则引擎 |

### 2.2 Shell 与后台进程组（2 个 · 受 `proc.TreeGuard` 与 `envguard` 保护）

| # | 工具名 | 并发属性 & 超时 | 必填参数 | 可选参数与取值范围 | 核心执行契约与平台护栏 |
| :-: | :--- | :--- | :--- | :--- | :--- |
| 6 | `bash` | **串行写**<br>默认 **`120s`**（上限 `600s`） | `command` (`string`, 非空) | `timeout` (`1..600` 秒)<br>`run_in_background` (`bool`, 默认 `false`) | 注入 `PAGER=cat`、`CI=true`、`GIT_TERMINAL_PROMPT=0` 等 10 项非交互默认变量；POSIX 选 `/bin/bash`（回退 `/bin/sh`），Windows 按 `pwsh -> powershell.exe -> cmd.exe` 解析并**严厉封禁 `System32\bash.exe` / `WindowsApps\bash.exe` 等会逃逸 Job Object 的 WSL 桩程序**；`run_in_background=true` 时返回 `task_id` |
| 7 | `bash_output` | **串行写**<br>按参数等待 | `task_id` (`string`, 非空) | `stdin` (`string`, 写入标准输入)<br>`close_stdin` (`bool`, 发 EOF)<br>`timeout` (`0..600` 秒等待新输出) | 读取后台 Shell 自上次拉取以来的增量输出（经 `SecretRedactor` 实时脱敏），支持先向子进程 `stdin` 投递输入或关闭管道，返回 `[running]` 或 `[exit code: N]` |

### 2.3 记忆、计划与技能回调组（5 个 · 委托宿主窄接口）

| # | 工具名 | 并发属性 | 必填参数 | 可选参数与枚举约束 | 核心执行契约 |
| :-: | :--- | :--- | :--- | :--- | :--- |
| 8 | `memory_read` | 只读并发 | — | `name` (`string`；省略时列出全部可见主题摘要与 `revision`，传入时读取完整正文) | 通过注入的 `MemoryStore` 读取持久记忆（业务层两层记忆目录与沙箱规则详见 [两层记忆体系与整理](../product/11-layered-memory-and-tidying.md)） |
| 9 | `memory_write` | **串行写** | `name`, `description`, `type` (`user \| feedback \| project \| reference`), `body` | `scope` (`global \| project`, 默认 `global`)<br>`expected_revision` (`string`) | 创建或凭乐观锁版本更新记忆条目；内容未变时幂等返回 `unchanged: true` |
| 10 | `memory_delete` | **串行写** | `name` (`string`), `expected_revision` (`string`) | — | 强制校验 `expected_revision` 匹配后删除过期记忆主题，防并发误删最新修改 |
| 11 | `plan_update` | **串行写** | `steps` (`array` of `{title, status}`) | `steps[].status` (`pending` 默认 \| `in_progress` \| `done` \| `blocked`) | 原子替换 `WorkingLedger` 中的结构化步骤清单，确保多步计划在上下文摘要压缩后完整保留 |
| 12 | `skill` | 只读并发 | `skill` (`string`, 技能名) | — | 通过 `SkillProvider` 按覆盖优先级加载目标 `SKILL.md` 正文及所属基准目录绝对路径；名称不存在时列出当前可用技能清单引导自纠错 |

### 2.4 子代理、后台任务与联网搜索组（5 个）

| # | 工具名 | 并发属性 & 超时 | 必填参数 | 可选参数与安全边界 | 核心执行契约 |
| :-: | :--- | :--- | :--- | :--- | :--- |
| 13 | `spawn_subagent` | 只读并发（内部 `sem=3` 限流） | `prompt` (`string`, 非空) | `role` (`explore` 默认 \| `verify` \| `review`), `max_turns` (`1..40`, 默认 `15`), `model_tier` (`fast` 默认 \| `same`), `background` (`bool`) | 派生隔离上下文窗口的轻量研究子代理：**硬锁最大嵌套深度 `MaxSubagentDepth = 1`**（子代理内严禁再套娃派生），单父轮最多并发 `3` 个；按角色强制裁剪工具白名单（`explore`/`review` 仅 `read,grep,glob`；`verify` 额外允许 `bash`） |
| 14 | `task_status` | 只读并发 | `task_id` (`string`, 非空) | — | 非阻塞读取指定后台任务的当前状态与输出摘要 |
| 15 | `task_wait` | 只读并发 | `task_id` (`string`, 非空) | — | 阻塞等待指定后台任务进入终态并返回完整结果（受 `ctx` 取消控制） |
| 16 | `task_cancel` | **串行写** | `task_id` (`string`, 非空) | — | 取消指定后台任务并联动终止其关联子进程组 / Job Object |
| 17 | `web_search` | 只读并发<br>**`25s`** | `query` (`string`, 非空) | `domains` (`string[]`), `recency` (`day \| week \| month \| year`), `max_results` (`1..20`), `endpoint` (`string`) | 对显式 `endpoint` 与全部返回引用 `Sources[].URL` 强制执行 `netguard.ValidatePublicHTTPURL` 公网 IP 校验（拦截回环、RFC1918 私网、云元数据 `169.254.169.254`、CGNAT、ULA 与 DNS Rebinding），仅保留合规公网引用链接 |

---

## 3. 相邻只读并发批次 vs 有副作用串行屏障

当模型在同一轮输出多个 `ToolCall`（例如同时读取 5 个源文件，随后编辑其中 1 个文件再跑 `bash` 测试）时，若全部串行会显著拉长端到端延迟，若无序全并发则会引发读写数据竞争与 `FileState` 乱序失败。`tool.Scheduler` 采用**保序分批屏障算法**：

```mermaid
flowchart LR
    subgraph Turn["模型单轮输出 6 个 ToolCalls"]
        direction TB
        C1["1. read(a.go)"]
        C2["2. read(b.go)"]
        C3["3. grep(' Foo ')"]
        C4["4. edit(a.go)"]
        C5["5. glob('**/*.go')"]
        C6["6. bash('go test')"]
    end

    subgraph B1["Batch 1：并发只读批 (gopool.CtxGo · readSem <= 8)"]
        P1["read(a.go)"]
        P2["read(b.go)"]
        P3["grep(' Foo ')"]
    end

    Barrier1(("wg.Wait()\n全员落定屏障"))

    subgraph B2["Batch 2：串行写屏障 + 路径互斥锁"]
        S1["ApprovalHook -> lockForPath(a.go) -> FileState.Check -> edit(a.go)"]
    end

    subgraph B3["Batch 3：单条只读"]
        P4["glob('**/*.go')"]
    end

    subgraph B4["Batch 4：串行副作用屏障"]
        S2["ApprovalHook -> TreeGuard -> bash('go test')"]
    end

    Turn --> B1 --> Barrier1 --> B2 --> B3 --> B4
```

调度不变量：
1. **并发准入双条件**：仅当工具已注册且同时满足 `t.ReadOnly() == true && t.ConcurrentSafe() == true`（共 9 个原生工具：`read`、`glob`、`grep`、`memory_read`、`skill`、`spawn_subagent`、`task_status`、`task_wait`、`web_search`）时，相邻调用才会合并为并发批次，交由 `gopool.CtxGo` 在容量为 `8`（`defaultMaxConcurrentReads`）的信号量下并行执行。
2. **串行屏障与改参二次校验**：凡遇到 `ReadOnly() == false` 或 `ConcurrentSafe() == false` 的工具（`write`、`edit`、`bash`、`bash_output`、`memory_write`、`memory_delete`、`plan_update`、`task_cancel` 及默认未受信的外部 MCP 工具），必须先等前一批并发读 `wg.Wait()` 全部结束，再独占单条执行；若 `ApprovalHook` 返回 `ApprovalModify` 替换了调用参数，调度器在真正执行前**强制对修改后的 JSON 参数重新跑一遍 Schema 校验**。
3. **路径级细粒度锁（`PathTargeter`）**：`write` 与 `edit` 实现 `TargetPath(rawArgs)`，调度器按大小写归一化（Windows 不区分大小写）后的规范路径加独立 `*sync.Mutex`，杜绝跨调用同文件并发写入撕裂。

---

## 4. `os.Root` 跨平台沙箱与 `FileState` 先读后改机制

### 4.1 `server/pkg/safefs/` 防逃逸五道关卡

所有文件类工具每次执行均通过 `safefs.Open(rootDir)` 打开 Go 1.25 内核级 `*os.Root` 句柄，并在调用 `OSRoot()` 前经过 `Sandbox.Resolve` 严格校验：

1. **高危路径语法直接拒止（`RejectForbiddenRawSyntax` & `HasUnsafeSegment`）**：剥离并拦截 Windows 扩展设备前缀（`\\?\`、`\\.\`、`\\?\UNC\`）、Windows 驱动器相对路径（`C:foo`）、根相对路径（`\sub`）、NTFS 备用数据流（`file.txt:stream` / `::$DATA`）、段尾点号或空格（`key.pem.`）以及 Windows 保留设备名（`CON`、`PRN`、`AUX`、`NUL`、`COM1–9`、`LPT1–9`）。
2. **全祖先链 `os.Lstat` + Reparse Point 失败即封闭检查**：从目标路径逐级向上回溯至 `rootReal`，对每一级已存在的目录/文件及悬空路径调用 `safefs.IsSymlinkOrReparsePoint`（覆盖 POSIX 符号链接与 Windows `FILE_ATTRIBUTE_REPARSE_POINT` NTFS Directory Junction），**任一节点命中软链、Junction 或 `EvalSymlinks` 越出根目录即刻返回 `ErrUnsafePath`（映射为 `ErrKindSecurity`）**。
3. **内核句柄隔离读写**：通过校验后的干净相对路径一律经 `sb.OSRoot().Open / OpenFile / Stat / Mkdir` 操作，由操作系统内核阻断检查与打开之间的 TOCTOU 软链替换竞态。

### 4.2 `tool.FileState` 双重指纹防盲写

为防止模型凭幻觉直接全量覆写未读过的文件，或在用户刚刚用外部编辑器保存修改后用旧快照覆盖代码：
- 每次成功调用 `read` 时，`FileState.Record(absPath, modTime.UTC(), rawBytes)` 记录该文件的精确修改时间与 `SHA-256` 内容摘要；
- 对已存在文件执行 `write` 或 `edit` 时，`FileState.Check` 同时核对 **“当前会话已读过该路径 + 磁盘 `ModTime` 未变 + 磁盘内容 `SHA-256` 未变”**；任一条件不满足立即拒绝写入并要求模型重新 `read` 最新内容，写入成功后原地原子更新指纹供后续连续 `edit` 使用。

---

## 5. 有界流式输出截断与子进程环境清洗

为避免单次 `cat` 巨型日志或死循环打印撑爆 Go 进程内存与模型上下文窗口，工具层在**流式采集阶段**（而非读入内存后再切片）实施固定内存上限截断，并保证不在多字节 UTF-8 字符中间劈裂：

| 工具 | 内存与输出硬上限常量 | 超限截断与安全策略 |
| :--- | :--- | :--- |
| **`read`** | 单文件 `MaxReadBytes = 20 MiB`<br>内联图片 `MaxImageBytes = 3.75 MiB`<br>单次最多 `2000` 行 / `40,000` 字符<br>单行展示上限 `2000` 字符 | 前 `8192` 字节含 `\x00` 直接拒为二进制文件；超出字符预算时按完整行截断并在末尾附 `[Showing lines X-Y of N. Use offset=Y+1 to read more.]` 分页引导 |
| **`grep`** | 单次返回上限 `head_limit <= 200`（默认 `100`）<br>单匹配行 `500` 字符 / 总输出 `30,000` 字符 | 支持 `offset` 分页跳过前序匹配；`rg` 子进程超时 `20s` 由 `proc.TreeGuard` 整树终止 |
| **`bash`**（前台） | `stdout` 与 `stderr` 各自独立 `MaxShellOutputBytes = 30,000` 字节（**头 `15,000` + 尾 `15,000` 环形流式缓冲**） | `headTailCapture` 在子进程吐出 GB 级日志时内存占用恒定 `<= 30 KB`；拼接时经 `trimRightIncompleteUTF8` / `trimLeftIncompleteUTF8` 对齐完整 UTF-8 字符边界，中间插入 `[... N bytes omitted ...]`；超时先给 `2s` 宽限期优雅终止进程组 / Windows Job Object 再强杀 |
| **`bash_output`**（后台） | 未读增量缓冲上限 `maxBackgroundUnreadBytes = 60,000` 字节 | 超出未读上限时保留最新尾部字节并标注 `[... N leading bytes omitted ...]`；所有前台与后台输出在返回前强制经过 `SecretRedactor.RedactText`（含单 Run 显式注入凭据值）脱敏 |
| **环境清洗** | `envguard.SanitizeEnvWithExtraPass` | 启动任何 Shell 子进程前剥离宿主机 `ELLO_API_TOKEN`、各类 `*_API_KEY / *_SECRET / *_TOKEN / *_PASSWORD` 敏感变量，仅保留显式列入 `ExtraEnvPass` 白名单的单次运行作用域凭据 |
