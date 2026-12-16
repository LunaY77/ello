# 多引擎执行协议（Harness）、安全护栏与扩展指南

> **Agent 速查卡**
> - **源码入口**：`server/biz/service/harness/`（`registry.go`、`models.go`、`subprocess.go`、`env_and_version.go`、`native_*.go`、`claude*.go`、`codex*.go`、`agy*.go`、`session_bridge.go`、`skills_*.go`、`observability_*.go`）与 `server/biz/service/session/scheduler*.go`
> - **关键数据表 / API**：`runs`、`session_harness_threads`；公开探测与技能接口见 `docs/openapi.json`（`/v1/harnesses/*`、`/v1/skills/*`）
> - **不可违反的边界**：外部 CLI 严禁通过命令行参数传提示词（强制经 `stdin` 输入）；启动前必须清洗父进程敏感环境变量，关闭时按进程组 / Windows Job Object 整树回收；`Agy` 严格执行 4 条合规红线，命中立即触发 `403 TOS_VIOLATION` 熔断；订阅制 CLI 强制并发上限与 `300ms` 启动错峰
> - **核心验证命令**：`cd server && CGO_ENABLED=0 go test -count=1 ./biz/service/harness/...`

---

## 1. 四大引擎能力矩阵与并发配额护栏

个人订阅制外部 CLI（Claude / Codex / Antigravity）若像无状态 API 一样同时瞬时拉起多个子进程，极易触发本机 OAuth/Keyring 并发刷新损坏或厂商风控；后台定时巡检若不限制配额，也会饿死前台交互会话。`server/biz/service/harness/registry.go` 统一注册并探测 4 个执行引擎：**`native`、`claude`、`codex`、`agy`**。

| 引擎 ID | 执行形态 | 通信协议 | 适用场景 | 审批与中断能力 |
| :--- | :--- | :--- | :--- | :--- |
| **`native`** | 进程内直跑 `server/pkg/agent/` | Go 内存通道 + `native_approval.go` | 24/7 工作流、高并发 Swarm、官方 API Key（OpenAI / Anthropic / Gemini） | 进程内零延迟审批挂起、精确上下文分布统计与多 Provider 切换 |
| **`claude`** | 官方 `claude` 子进程 | `stream-json` 双向 NDJSON 管道 | 复杂代码库改造、深度推理、复用本机 Claude 订阅 | 实时双向控制帧审批、运行中转向与线程续接 |
| **`codex`** | 官方 `codex` 子进程 | 主轨 `codex app-server` JSON-RPC 2.0 / 备轨 `codex exec --json -` | 高效代码生成与修复、复用 Codex 订阅 | 主轨支持双向审批与转向；主轨握手异常时自动降级备轨 |
| **`agy`** | 官方 `agy --acp` 子进程 | ACP 协议 + 池化句柄（`agy_pool.go`）+ `agy_guard.go` 合规拦截 | 交互式开发、复用 Antigravity 订阅与配额监控 | 全程受身份、工具、代理剥离与 ToS 熔断四重保护 |

### 默认并发与错峰策略

| 维度 | 默认值 | 目的 |
| :--- | :---: | :--- |
| 全局活跃 Run 上限 | **`6`** | 避免多会话同时运行耗尽本机 CPU/内存 |
| 单 Bot 并发上限 | **`3`** | 防止单个 Bot 独占全部槽位 |
| 后台任务并发上限 | **`2`** | 防止定时工作流或巡检饿死前台对话 |
| 分引擎并发上限 | **`agy: 2`、`claude: 2`、`codex: 3`、`native: 8`** | 限制订阅制外部 CLI 并发度，兼顾原生高并发 |
| 外部 CLI 启动错峰 | **`300ms`**（`AgyMinStaggerMS = 300`） | 错开外部子进程拉起时间，防本机认证缓存竞态 |

---

## 2. 四个引擎的核心实现

### 2.1 Native 适配层（`native_adapter.go`、`native_run.go`、`native_tools.go`、`native_approval.go`、`native_events.go`）

`biz/service/harness` 作为薄业务适配层，将控制面的 Bot、Session、Permission、Inbox 与记忆存储以回调形式注入完全领域无关的 **`server/pkg/agent/`**：
- **工具与审批接线**：调用 `builtin.RegisterAll` 挂载全部 17 个内置工具（叠加可选 MCP 工具），并将 `permission.Engine` + `bot.InboxService` 封装为 `tool.Gate`；
- **多 Provider 支持**：直接驱动 `pkg/agent/provider` 的 OpenAI（Chat / Responses）、Anthropic 与 Gemini 官方 Go SDK；
- **精确日志与事件转换**：由 `native_journal.go` 与 `native_events.go` 把 `pkg/agent/loop` 事件实时转为标准单会话 SSE 帧并落盘 JSONL v4。

### 2.2 Claude 引擎（`claude.go`、`claude_parser.go`、`claude_protocol.go`）

基于官方 `claude` CLI 双向 `stream-json` NDJSON 管道：
- **实时交互审批**：解析子进程发出的审批控制请求并转交收件箱等待人工决议，决议后向子进程 `stdin` 回写对应响应帧；
- **转向与恢复**：支持运行中经 `stdin` 注入转向指令，并保存线程标识供后续续接。

### 2.3 Codex 引擎（`codex.go`、`codex_rpc.go`、`codex_events.go`、`codex_protocol.go`）

采用双轨容错机制：
- **主轨（`codex app-server`）**：通过标准输入输出运行双向 JSON-RPC 2.0 协议，完整支持工具审批与运行中转向；
- **备轨（`codex exec --json -`）**：当主轨不可用或握手超时时自动回退至流式 JSON 模式，保障任务连续执行。

### 2.4 Agy 引擎与四条合规红线（`agy.go`、`agy_acp.go`、`agy_pool.go`、`agy_quota.go`、`agy_guard.go`）

`agy_guard.go` 实施不可绕过的编译期合规规则：
1. **禁止伪造客户端身份**：客户端信息固定为 `AgyClientName = "ello"`、`AgyClientTitle = "Ello"`，严禁冒充 `antigravity`、`antigravity-ide`、`agy`、`google-antigravity`、`cloudcode`、`gemini-code-assist`；
2. **直连官方通道**：启动 `agy --acp` 前剥离 `AgyStrippedACPEnvNames` 中的自定义端点/代理覆盖变量（如 `AGY_API_BASE_URL`、`ANTIGRAVITY_BASE_URL`、`NODE_TLS_REJECT_UNAUTHORIZED` 等），确保直连官方服务；
3. **内置认证与配额监控**：`agy_auth.go` 与 `agy_quota.go` 提供官方登录流程引导与配额解析，不越权窃取外部凭据；
4. **命中条款告警立即熔断**：一旦输出命中 ToS 限制特征，立即触发熔断返回 **`403 TOS_VIOLATION`**（附带官方申诉地址 `AgyDefaultAppealURL`），停止自动重试。

```mermaid
sequenceDiagram
    participant Sched as "Session Scheduler"
    participant Harness as "Claude / Codex / Agy Adapter"
    participant CLI as "外部 CLI 子进程 (独立进程组/Job Object)"
    participant Approval as "PermissionEngine & InboxService"

    Sched->>Harness: "启动 Run (经并发配额与 300ms 错峰门禁)"
    Harness->>CLI: "清洗环境变量 + 注入单 Run 凭据 + stdin 写入提示词"
    CLI-->>Harness: "NDJSON / JSON-RPC / ACP 增量事件"
    CLI-->>Harness: "工具审批控制请求"
    Harness->>Approval: "评估 L0-L3 策略 -> 若需人工则挂起并释放并发槽"
    Note over Approval: 用户在 UI 或 IM 提交同意/拒绝
    Approval-->>Harness: "返回 ApprovalDecision"
    Harness->>CLI: "stdin 回写审批响应"
    CLI-->>Harness: "继续执行并输出终态"
```

---

## 3. 安全隔离与跨引擎增量同步

### 3.1 环境变量清洗与脱敏（`subprocess.go`、`env_and_version.go`）

拉起任何外部子进程前，控制面会剥离控制面主 `ELLO_API_TOKEN`、连接器密钥、Langfuse 密钥及其他敏感环境变量，仅通过 `app.MintRunSubprocessEnv` 注入当前 Run 专属最小集合（`ELLO_INTERNAL_URL`、`ELLO_RUN_TOKEN`、`ELLO_RUN_ID`、`ELLO_SESSION_ID`、`ELLO_BOT_ID` 及可选 `ELLO_PROJECT_ID` / `ELLO_DISPATCH_ID` / W3C Trace 头）。Run 结束时在 `defer` 中立即吊销 `ELLO_RUN_TOKEN`，并由 `server/pkg/proc` 按进程组 / Windows Job Object 回收整个子进程树。

### 3.2 `session_harness_threads` 跨引擎往返同步

同一会话在多个引擎间切换时（例如 `claude` → `codex` → `claude`），`session_harness_threads` 按 `(session_id, harness_id)` 记录各引擎的原生线程号与已同步节点序号 `last_synced_seq`：
- 切回曾经参与该会话的引擎时，复用其原生线程并仅把 `seq > last_synced_seq` 的新增轮次组装为增量交接包注入（自动剥离模型私有推理块），兼顾缓存命中率与上下文完整；
- 目标引擎首次接入该会话时，则生成结构化交接摘要并创建新线程。

```mermaid
flowchart LR
    Native["NativeAdapter (pkg/agent)"] --> Norm["统一事件归一化"]
    Claude["ClaudeAdapter (stream-json)"] --> Norm
    Codex["CodexAdapter (app-server / exec)"] --> Norm
    Agy["AgyAdapter (agy --acp + Guard)"] --> Norm

    Norm --> Redact["SecretRedactor 实时脱敏"]
    Redact --> SSE["Session SSEBus -> 前端流式渲染"]
    Redact --> Journal["JSONL v4 + SQLite session_nodes"]

    Journal -->|"按 (session_id, harness_id) 查询 last_synced_seq"| Threads["session_harness_threads"]
    Threads -->|"仅增量同步 seq > last_synced_seq"| Switch["同会话跨引擎无损切换"]
```

---

## 4. 扩展新执行引擎的步骤

新增一个外部 CLI 引擎时，直接复用 `server/biz/service/harness/subprocess.go` 的进程管理、环境清洗与脱敏基础设施：
1. 在 `server/biz/service/harness/models.go` 与 `registry.go` 注册新引擎 ID 与默认并发配额；
2. 实现子进程参数构造（禁止命令行参数携带提示词）、`stdin` 载荷编码、输出帧到标准事件的翻译以及可选双向审批回调；
3. 实现版本与认证状态探测（`probe`）以接入 `/v1/harnesses` 健康视图；
4. 在 `server/biz/service/harness/` 编写离线单元测试（使用可控假脚本验证事件翻译、审批往返、超时强杀与环境隔离）。
