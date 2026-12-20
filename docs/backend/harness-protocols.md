# 多引擎执行协议（Harness）、并发门禁与跨引擎同步

本篇阐述 `server/biz/service/harness/{core,native,claude,codex,agy,skills}/` 对四大执行引擎（Native、Claude Code、Codex、Antigravity）的子进程协议适配、并发配额与 `300ms` 启动错峰门禁、三层权限继承及 `full_access` 全放行透传规则，以及 `session_harness_threads` 同会话跨引擎增量同步机制。关联阅读：[Agent 执行循环](../kernel/agent-loop.md) · [本机 Internal Agent Bridge](./internal-agent-bridge.md) · [三层权限体系与内联审批](../product/07-permissions-and-inline-approvals.md) · [四类会话与上下文](../product/05-sessions-composer-and-context.md)。

---

## 1. 四大执行引擎架构矩阵与子包布局

Ello 支持同一工作台内的不同 Bot（乃至同一会话的不同轮次）无缝混用 **1 套进程内自研引擎** 与 **3 套官方外部订阅制 CLI 引擎**。全部适配代码按引擎职责物理拆分为内聚子包：

| 引擎 ID | 所在子包路径 | 运行形态与真实启动命令 | 标准通信协议 | 核心优势与原生能力 |
| :--- | :--- | :--- | :--- | :--- |
| **`native`** | `biz/service/harness/native/` | `ello-server` 进程内直接驱动 `server/pkg/agent/loop` | Go 内存强类型通道 + 进程内 `ApprovalHook` | 零子进程冷启动开销、高并发（上限 `8`）、精确 7 项上下文 Token 拆解、直连 OpenAI / Anthropic / Gemini API Key |
| **`claude`** | `biz/service/harness/claude/` | 官方 `claude -p --input-format stream-json --output-format stream-json ...` | 双向 `stream-json` NDJSON 标准输入输出管道 | 复用本机只读 `~/.claude` 订阅与模型配置、实时 `control_request / control_response` 工具审批、运行期 `stdin` 转向、`--resume` 原生续接 |
| **`codex`** | `biz/service/harness/codex/` | 官方 **`codex app-server`**（唯一正式通道，无 `codex exec` 降级分支） | 双向 JSON-RPC 2.0 NDJSON 标准输入输出管道 | 复用只读 `~/.codex/config.toml` 与实时 `model/list` 模型发现、双向审批 RPC、运行中 `turn` 转向、`thread/rollback` 任意节点原生回退 |
| **`agy`** | `biz/service/harness/agy/` | 官方 **`agy acp`** 常驻池化子进程 | Agent Client Protocol (ACP v1) over JSON-RPC 2.0 | 复用 Antigravity 官方 Google OAuth 登录态、`ACPPool` 独立生命周期进程池、零计费 `/usage` 配额轮询与编译期 ToS 合规熔断 |

> 共享子进程与日志基础设施统一位于 `server/biz/service/harness/core/`（管理 `ManagedProcess`、`proc.TreeGuard`、`JSONRPCClient`、最大 `31 MiB` 超长行无截断 NDJSON 读取器、`64 KiB` 非阻塞后台 `stderr` 排空器及 `ProcessJournalRecorder`）。

---

## 2. 并发配额门禁、错峰拉起与进程树隔离

个人订阅制 CLI 若在同一毫秒并发拉起多个实例，极易触发宿主机钥匙串/OAuth Refresh Token 并发覆写损坏或上游速率风控；此外子进程派生的孙进程（如测试服务器、编译器）若仅对父 PID 发信号会大量残留成为孤儿进程。调度器（`server/biz/service/session/scheduler/`）与 `harness/core/` 实施三重运行防线：

### 2.1 四维并发槽位与 `300ms` 启动错峰参数表

| 限流维度 | 默认阈值 | 调度与排队行为 |
| :--- | :---: | :--- |
| **全局活跃 Run 总上限** | **`6`** | 超出时新 Run 进入 `queued` 状态有序排队，绝不丢弃请求 |
| **单 Bot 并发活跃上限** | **`3`** | 防止单个高负载 Bot 占满全局槽位阻塞其他 Bot 响应 |
| **后台自动任务并发上限** | **`2`** | 限制定时/事件工作流并发度，始终为人类前台交互预留充足即时槽位 |
| **分引擎并发上限** | `native: 8` · `codex: 3` · `claude: 2` · `agy: 2` | 保护订阅制外部 CLI 免遭高频并发封禁，同时释放原生 API 并发吞吐 |
| **外部 CLI 启动最小错峰** | **`300ms`** | 相邻两次外部 CLI 子进程启动强制间隔至少 `300ms`，避开本机认证文件并发读写窗口 |

### 2.2 子进程环境隔离、反参数注入与整树回收不变量

1. **宿主机只读零污染与环境清洗**：
   - `FilterSubprocessEnv` 先剥离 `ELLO_API_TOKEN`、其他模型与连接器密钥，仅注入 `MintRunSubprocessEnv` 签发的当前 Run 最小变量集（`ELLO_INTERNAL_URL`、`ELLO_RUN_TOKEN`、`ELLO_URL`、`ELLO_CLI_COMMAND`、前置 `PATH`、`ELLO_RUN_ID`、`ELLO_SESSION_ID`、`ELLO_BOT_ID` 及可选 `ELLO_PROJECT_ID`）；
   - 对宿主机 `~/.claude` 与 `~/.codex` 配置目录严格只读探测，**零写入、零注入临时 MCP 配置**。
2. **提示词严禁走 `argv` & 连字符参数防注入**：
   - 所有用户消息、多模态内容与交接上下文一律通过子进程 `stdin` 协议帧传入，防止提示词出现在操作系统 `ps` 进程参数列表或触发命令行长度溢出；
   - 所有拼入 `argv` 的动态选项（如 Claude 的 `--model=<val>`、`--resume=<id>`、`--add-dir=<path>`、`--append-system-prompt=<text>`）强制拒绝 `\x00` 字节及以 `-` 开头的值，并使用单 Token `--flag=value` 形式绑定，防止以 `-` 开头的 Markdown 列表被解析成恶意 CLI 标志。
3. **跨平台 `proc.TreeGuard` 整树终止**：
   - POSIX 独立进程组（`PGID`）与 Windows Win32 Job Object 双端对齐；取消或超时先关闭 `stdin` 并给予 **`4 秒`**（`DefaultStopGrace`）优雅退出宽限期，超时立即整树强杀，`Wait()` 同步排空 `stderr` 协程后再释放句柄，精确零残留。

---

## 3. 四大引擎底层通信协议详解

### 3.1 `native`（`server/biz/service/harness/native/`）

- 组装 `loop.Config` 直接在当前 Go 进程内运行 `pkg/agent/loop.Engine`：挂载 17 个 `builtin` 原生工具与宿主内聚控制工具（记忆、工作项、提问），将 `permission.Engine` + `bot/inbox` 注入为 `ApprovalHook`；
- 唯一支持 `ExactContextBreakdown: true` 的引擎，每轮精确产出 `system_prompt / system_tools / skills / memory_files / messages / autocompact_buffer / free_space` 7 项上下文窗口分布并推送 `context.updated`。

### 3.2 `claude`（`server/biz/service/harness/claude/`）

- **标准启动参数**：`claude -p --verbose --input-format stream-json --output-format stream-json --include-partial-messages --replay-user-messages --forward-subagent-text`（按 `ToolsPolicy` 动态追加 `--no-chrome` 与 `--disallowedTools WebSearch WebFetch Bash PowerShell`）；
- **双向流式协议**：通过 `stdin` 写入 `stream-json` 用户消息帧（及运行期实时 `LiveSteer` 转向帧）；后台解析 `stdout` NDJSON 流中的部分消息增量、工具事件与 `control_request`（严格校验 JSON 对象防 `null` 走私），经权限判定或人类收件箱决议后，向 `stdin` 回写匹配的 `control_response` 帧继续执行。

### 3.3 `codex`（`server/biz/service/harness/codex/`）

- **单一确定性 JSON-RPC 2.0 握手序列**：固定拉起 `codex app-server`，在 `20s` RPC 超时保护下依次执行：
  1. `initialize`（携带 `clientInfo`）→ 发送 `initialized` 通知；
  2. 无历史引用时调 `thread/start`（传入 `cwd`、`approvalPolicy`、`sandbox`、`model`、`developerInstructions`），续接已有线程时调 `thread/resume`（传入 `threadId`）；
  3. 调 `turn/start` 提交本轮输入并流式消费通知事件，运行期支持实时 `Steer` 以及时光倒流原生 `thread/rollback`；
- **双源模型发现**：结合只读解析 `$CODEX_HOME/config.toml`（`go-toml/v2`）与带 `60s` 内存缓存（`8s` 有界超时）的短生命周期 `codex app-server` `model/list` RPC 动态发现真实可用模型。

### 3.4 `agy`（`server/biz/service/harness/agy/`）与四条编译期合规红线

Antigravity 适配器通过持久化 **`agy acp`** 子进程运行 ACP v1（JSON-RPC 2.0）协议：

```mermaid
sequenceDiagram
    autonumber
    participant Sched as Session Scheduler
    participant Pool as agy.ACPPool
    participant Proc as agy acp 子进程 (ACP v1)
    participant Guard as Permission / Inbox & CircuitBreaker

    Sched->>Pool: 租借或冷启动拉起 agy acp (剥离非官方代理与 BaseURL 变量)
    Pool->>Proc: initialize (protocolVersion=1, clientInfo.name=ello)
    Proc-->>Pool: 返回 capabilities (检测原生 systemPrompt 支持)
    Sched->>Proc: session/new 获取 sessionId, AvailableModels 与 ConfigOptions
    Sched->>Pool: RegisterSessionRoutes(sessionId) 冲刷最多 256 帧早期缓冲通知
    Sched->>Proc: session/prompt (携带输入与模型及思考档位配置)

    loop ACP 流式交互
        Proc-->>Sched: session/update 通知 (正文 / 推理 / 工具状态)
        opt 子进程发起服务端工具审批 RPC
            Proc->>Guard: 严格按 sessionId 路由 (无注册处理器直接回 -32602 拒绝)
            Guard-->>Proc: 返回允许 / 会话级允许 / 拒绝决议
        end
    end
    Proc-->>Sched: session/prompt 终态结果 + ACPUsageData
    Sched->>Pool: defer 解绑会话路由并归还或回收句柄
```

**AGY 不可绕过的四条编译期 ToS 合规护栏**：
1. **诚实客户端身份**：ACP `initialize` 固定上报真实 Ello 客户端标识（`ClientName = "ello"`），代码级硬拦截冒充 `antigravity`、`antigravity-ide`、`agy`、`google-antigravity`、`cloudcode` 或 `gemini-code-assist`；
2. **禁止无工具白嫖代理模式**：`AssertNotToollessProxyArgv` 在启动前校验参数，严禁将 `agy acp` 当作剥离工具层的纯文本第三方模型反代网关；
3. **直连官方端点**：启动前强制剥离所有自定义 API Base URL、非官方反代与 `NODE_TLS_REJECT_UNAUTHORIZED` 证书绕过环境变量；
4. **命中风控立即熔断（`CircuitBreaker`）**：使用官方 `SignInManager` 完成本机 OAuth 登录并用零计费 `/usage` 轮询配额；一旦响应命中条款违规特征，熔断器立即跳闸返回 **`403 TOS_VIOLATION`**（附官方申诉指引），停止一切自动重试直至人工核查重置。

---

## 4. 三层权限继承与 `full_access` 四引擎透传语义

权限配置按 **`会话覆盖（Session） > Bot 默认（Bot） > 全局默认（Global Settings，兜底 accept_edits）`** 三层继承解析（支持会话随时清除覆盖恢复继承；完整交互与风险分级详见 [三层权限体系与对话流内联审批](../product/07-permissions-and-inline-approvals.md)）。解析出的生效档位在四大引擎上的底层协议映射与沙箱分工如下：

| 统一权限档位 | `native` 引擎行为 | `claude` CLI 参数映射 | `codex app-server` 参数映射 | `agy acp` 引擎行为 | 宿主 `AllowedRoots` 与 Shell AST 拦截策略 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **`ask`** | 除纯只读（L0）外全部挂起 `ApprovalHook` | `--permission-mode manual --permission-prompts host --permission-prompt-tool stdio` | `approvalPolicy: "untrusted"`<br>`sandbox: "workspace-write"` | 所有写与命令审批 RPC 挂起收件箱等待拍板 | **生效**：校验工作区根目录边界、软链/Junction 防逃逸与高危命令拦截 |
| **`accept_edits`**（默认） | 工作区内文件增改（L0/L1）自动放行，Shell 与外部副作用（L2）挂起审批 | `--permission-mode acceptEdits --permission-prompts host --permission-prompt-tool stdio` | `approvalPolicy: "on-request"`<br>`sandbox: "workspace-write"` | 受控工作区内文件编辑放行，命令与越界请求挂起审批 | **生效**：工作区外路径上升审批，敏感凭据文件与破坏性命令强拦 |
| **`smart_auto`** | 工作区内编辑与 AST 白名单低风险开发命令自动放行，L2 高影响操作挂起审批 | `--permission-mode auto --permission-prompts host --permission-prompt-tool stdio` | `approvalPolicy: "on-failure"`<br>`sandbox: "workspace-write"` | 低风险动作自动批准，高风险动作转人工内联审批卡 | **生效**：依托 Shell AST 词法语法分析放行常规构建测试，拦截外发与破坏动作 |
| **`full_access`** | **全自动放行**（零审批挂起、零宿主额外工具/路径二次拦截） | **`--permission-mode bypassPermissions`**（不挂 `host` 审批管道，原生全速直跑） | **`approvalPolicy: "never"`**<br>**`sandbox: "danger-full-access"`** | **全自动批准所有工具审批 RPC**（零弹窗、零宿主额外路径二次拦截） | **不叠加宿主二次拦截**：尊重用户显式开启的完全访问授权，四引擎行为 100% 对齐真全放行 |

---

## 5. `session_harness_threads` 同会话跨引擎增量同步

用户在同一条会话中可以先让 `claude` 设计方案，切到 `codex` 改代码，再切回 `claude` 做复核。由于各外部 CLI 各自维护私有会话存储，而厂商加密推理块（如 Anthropic/OpenAI `encrypted_content`）又不能跨厂商混传，Ello 通过 `sessions` 表当前活跃线程引用（`harness_ref` / `harness_ref_stale`）与 SQLite `session_harness_threads` 表按 `(session_id, harness_id)` 记录的 **`native_ref`** 及 **`synced_up_to_node_id`** 节点锚点协同同步：

```mermaid
flowchart TD
    Start["准备在 Session S 上用目标引擎 H 启动新 Run"] --> SameHarness{"是否连续使用同一引擎 H\n且 harness_ref_stale == 0?"}

    SameHarness -- "是 (未发生引擎切换或非原生倒流)" --> DirectResume["直接传 sessions.harness_ref\n零额外提示词开销原生续接 (100% 命中上游缓存)"]

    SameHarness -- "否 (执行跨引擎切换 -> 查询 session_harness_threads)" --> Lookup{"是否存在 (S, H) 的有效 native_ref\n且 synced_up_to_node_id 位于当前活跃分支?"}

    Lookup -- "不存在 或 锚点节点不在当前活跃分支\n(首次切入 H / 发生过非原生 Rewind 或 Compact)" --> FullHandoff["CompileHandoffPack 编译当前活跃分支全量交接包\n(剥离其他引擎私有加密推理块)"]
    FullHandoff --> NewThread["不传旧 native_ref -> H 创建全新原生线程 R_new"]

    Lookup -- "存在且在活跃分支定位到锚点 synced_up_to_node_id" --> DeltaSync["从 JSONL v4 活跃分支切片 synced_up_to_node_id 之后的增量节点\nCompileHandoffPack 组装轻量增量交接前缀 + 本轮新输入"]
    DeltaSync --> ResumeWithDelta["传 native_ref 续接原外部线程并补齐跨引擎期间的增量上下文"]

    DirectResume --> SaveAnchor["切换或本轮完成后原子更新 (S, H):\nnative_ref 与 synced_up_to_node_id = active_head_node_id"]
    NewThread --> SaveAnchor
    ResumeWithDelta --> SaveAnchor
```

三条同步一致性不变量：
1. **跨厂商推理块净室隔离**：跨引擎调用 `sessionjournal.CompileHandoffPack` 编译全量或增量交接包时，只提取用户/助手可见文本、结构化代码/图片输入摘要与工具结果结论，自动剥离厂商专有 `encrypted_content` 签名块，杜绝跨模型协议报错。
2. **时光倒流与压缩自动失效对齐**：当会话发生 `Rewind` 时，支持原生任意节点回滚的引擎（Codex `thread/rollback`）直接同步回退外部线程；不支持任意节点回滚的外部引擎（Claude / AGY）自动置位 `harness_ref_stale = 1`（或切换回该引擎时检测到旧 `synced_up_to_node_id` 已不在当前活跃分支祖先链上），下一轮启动时自动新建外部线程并注入倒流点之前的历史交接包无缝续接，绝不出现“界面已倒流但外部模型仍记得旧对话”或“前文全部失忆”的分裂现象。
3. **原子节点锚点推进**：切换走原引擎时，在同一 `WriteTx` 内将原引擎的 `(native_ref, synced_up_to_node_id)` 保存进 `session_harness_threads`；目标引擎新轮次成功落盘节点后再推进最新位点，中途启动失败不会污染原有同步锚点。
