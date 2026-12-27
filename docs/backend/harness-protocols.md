# 多引擎执行协议（Harness）、进程树隔离与跨引擎续接

本篇剖析 `server/biz/service/harness/{core,native,claude,codex,agy,skills}/` 对四大执行引擎的底层协议适配、四维并发槽位与 `proc.TreeGuard` 跨平台进程树管控、`RunTokenStore`（`ert_*`）与最小子进程环境注入、实时转向（Live Steer）与三层权限审批桥接，以及基于 `session_harness_threads` 的同会话跨引擎增量续接机制。关联阅读：[Agent 执行循环](../kernel/agent-loop.md) · [控制面架构](control-plane.md) · [三层权限与统一审批](../features/07-permissions-and-unified-approvals.md) · [会话、输入器与上下文透视](../features/05-sessions-composer-and-context.md)。

---

## 1. 四大执行引擎对比矩阵

Ello 允许不同 Bot 乃至同一会话的相邻轮次按任务特性在 **1 个进程内原生引擎**与 **3 个官方外部订阅制 CLI 引擎**之间自由切换，共享统一的会话 DAG、三层权限审批与 `ello` CLI 平台工具面：

| 引擎 (`HarnessID`) | 子包路径 | 进程形态与真实启动入口 | 传输与线级协议 | 模型发现、转向与独特能力 |
| :--- | :--- | :--- | :--- | :--- |
| **`native`** | `harness/native` | `ello-server` 进程内直接运行 `pkg/agent/loop.Engine`（无外部子进程） | 进程内强类型事件流 + `ApprovalHook` | 零冷启动开销；直连 OpenAI（Chat + Responses）/ Anthropic / Gemini 官方 Go SDK；支持 `$ELLO_HOME/models.json` 热重载与 `/v1/models` 探测；唯一提供 `ExactContextBreakdown` 7 项精确上下文窗口分布 |
| **`claude`** | `harness/claude` | 官方 `claude -p --verbose --input-format stream-json --output-format stream-json ...` | 双向 **`stream-json` NDJSON** stdio 管道 + `proc.TreeGuard` | 只读复用本机 `~/.claude` 订阅与模型配置；双向 `control_request` / `control_response` 工具审批；运行中 `stdin` Live Steer 实时转向；`--resume` 续接外部线程 |
| **`codex`** | `harness/codex` | 官方 **`codex app-server`**（唯一生产协议，**无 `codex exec` 降级分支**） | 双向 **JSON-RPC 2.0** NDJSON stdio 管道 + `proc.TreeGuard` | 只读解析 `~/.codex/config.toml` + `8s` 限时活体 `model/list` RPC（`60s` 内存缓存）；JSON-RPC 审批回调；运行中 Turn Steer；`thread/rollback` 原生任意节点回滚 |
| **`agy`** | `harness/agy` | 官方 **`agy acp`** 池化长驻子进程（`ACPPool`，单 Run 取消不误杀共享池进程） | **ACP**（`protocolVersion: 1`）over JSON-RPC 2.0 stdio | 复用官方 Google OAuth 会话（`SignInManager`）；256 帧早到通知缓冲；按 `sessionId` Fail-Closed（`-32602`）审批路由；零计费 `/usage` 额度轮询与 ToS 合规熔断器（`CircuitBreaker`） |

> 外部子进程公共管道层统一封装在 `server/biz/service/harness/core/`：提供支持单行高达 **`31 MiB`**（防大体积文件 Diff 或 Base64 截图撑爆扫描器）的无截断 NDJSON 读取器、`64 KiB` 异步非阻塞 `stderr` 排空器、JSON-RPC 2.0 多路复用器与可选 `.raw.jsonl` 原始协议帧审计记录器。

---

## 2. 并发槽位、错峰启动、`proc.TreeGuard` 与 `ert_*` 环境注入

### 2.1 四维并发门禁与 `300ms` 启动错峰

订阅制外部 CLI 若在同一毫秒并发拉起多个子进程，会争抢宿主机钥匙串或 OAuth Refresh Token 文件引发凭据覆盖失效，也容易触发上游接口并发风控。`server/biz/service/session/scheduler/` 在入队调度层实施四维信号量与启动错峰：
- **全局并发活跃 Run 上限**：**`6`**（超限自动留在 `queued` 按优先级与入队序排队，不丢请求）；
- **单 Bot 并发活跃上限**：**`3`**（防止单个重负载 Bot 饿死其他 Bot）；
- **后台自动化并发上限**：**`2`**（始终为人类前台对话保留即时响应余量）；
- **分引擎并发上限**：`native: 8` · `codex: 3` · `claude: 2` · `agy: 2`；
- **外部 CLI 最小启动间隔**：相邻两次外部 CLI 进程拉起强制间隔 **`300ms`**；当运行中子进程因 `ello ask --wait`、`ello mail ask --wait` 或 `ello delegate wait` 挂起时，经 `SlotReleaser` 主动归还槽位，唤醒后再重新获取。

### 2.2 `proc.TreeGuard` 跨平台整树回收

如果仅对外部 CLI 父进程发送 `SIGTERM` / `os.Process.Kill()`，其派生的测试服务器、构建编译器或后台脚本会脱离父进程变成占住端口与工作树锁的孤儿进程。`server/pkg/proc/` 双平台对称实现整棵进程树接管：
- **POSIX（macOS / Linux）**：为子进程创建独立进程组（`Setpgid: true`）；终止时先关闭 `stdin` 并向负进程组号 `-pgid` 发送优雅终止信号，等待 **`4 秒`**（`DefaultStopGrace`）宽限期，仍存活则向整个进程组发 `SIGKILL`。
- **Windows**：创建 Win32 **Job Object**（配置 `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`）关联子进程；对重复附加句柄做安全幂等防护（绝不因重复 Attach 误杀存活进程），且**在发起进程树强杀前严禁持有管道写背压互斥锁**，避免子进程阻塞在满管道写出时与父进程互锁；超时关闭 Job 句柄即由 Windows 内核原子清理整棵子孙进程树。

### 2.3 `RunTokenStore`（`ert_*`）与零污染子进程环境注入

每次 Run 启动前，`app.MintRunSubprocessEnv` 先用 `envguard` 剥离宿主机 `ELLO_API_TOKEN`、连接器密钥与其他无关厂商 API Key，再从内存 `RunTokenStore` 签发一枚绑定当前不可变 `{RunID, SessionID, BotID, ProjectID?, WorktreeID?, SwarmID?, DispatchID?}` 的 `256-bit` 随机令牌 `ert_<base64url>`（默认 TTL `6h`，签发瞬间登记进 `SecretRedactor`，Run 退出经 `sync.Once` 立即销毁）：

| 注入变量 / 凭据载体 | 注入值与安全规则 |
| :--- | :--- |
| `ELLO_URL` | 当前控制面回环地址（若服务端监听 `0.0.0.0:18421`，自动归一化为 `http://127.0.0.1:18421`） |
| `ELLO_RUN_TOKEN` | 单次运行令牌 `ert_*`（仅限本机回环或 UDS 访问 100 个授权 `/v1/` RPC） |
| `ELLO_CLI_PATH` / `ELLO_CLI_COMMAND` & `PATH` | 精确指向当前配套 `ello` 二进制并将其所在目录前置到子进程 `PATH` 首位 |
| `ELLO_RUN_ID` / `ELLO_SESSION_ID` / `ELLO_BOT_ID` | 当前运行上下文标识（按需附加 `ELLO_PROJECT_ID`、`ELLO_DISPATCH_ID`、`ELLO_SWARM_ID` 与 W3C `TRACEPARENT`） |
| `$ELLO_HOME/run/acp-sessions/<acpSessionId>.json` | 针对跨多 Run 复用的长驻 `agy acp` 池化进程，不通过静态进程环境变量传令牌，而是按 ACP `sessionId` 原子写入 `0600` 临时凭据文件并在单轮结束即刻销毁 |

两条额外防注入硬约束：
1. **宿主机 `~/.claude` 与 `~/.codex` 100% 只读**：严禁向用户全局配置目录写任何临时文件或 MCP 配置；
2. **提示词走 `stdin`、`argv` 防连字符注入**：用户消息与交接上下文一律经 `stdin` 协议帧传入（绝不出现在系统 `ps` 命令行中）；拼入 `argv` 的动态标志值（如 `--model=<val>`、`--resume=<id>`）一律拒绝 `\x00` 与前导 `-` 并采用 `--flag=value` 单参数绑定。

---

## 3. 各引擎协议交互深潜与实时转向 / 审批桥接

### 3.1 `claude`（双向 `stream-json`）与 `codex app-server`（JSON-RPC 2.0）

- **`claude` 协议链路**：向 `stdin` 写入 JSON 行提交首轮多模态/文本消息；运行中途用户发送插队转向（`delivery_mode="steer"`）时，直接向活跃 `stdin` 追加转向用户帧实现不断流 Live Steer。当 `stdout` 流吐出 `control_request` 工具审批帧（严格校验非空 JSON 对象防 `null` 走私）时，先过 `permission.Engine`，需人工拍板则落库 `inbox_items` 并广播 `approval.requested`，收到决议后向 `stdin` 回写同 `request_id` 的 `control_response`。
- **`codex app-server` 协议链路**：固定启动 `codex app-server`，在 `20s` 握手超时内按序执行 `initialize` → `initialized` → 新建 `thread/start`（或续接 `thread/resume`）→ `turn/start`；工具或命令触发服务端审批请求时，同样桥接至统一权限引擎与 `inbox_items`，并在用户触发会话时光倒流时直接调用 `thread/rollback` 原生回退外部线程位点。

### 3.2 `agy acp` 共享连接池（`ACPPool`）、早到帧缓冲与熔断器

```mermaid
sequenceDiagram
    autonumber
    participant Sched as RunScheduler
    participant Pool as agy.ACPPool (长驻进程池)
    participant ACP as agy acp 子进程
    participant Perm as Permission / Inbox & CircuitBreaker

    Sched->>Pool: 租借可用连接或冷启动 agy acp (净化非官方 BaseURL 与代理绕过变量)
    opt 首次冷启动连接
        Pool->>ACP: initialize (protocolVersion=1, clientInfo.name="ello")
        ACP-->>Pool: 返回 capabilities
    end
    Sched->>ACP: session/new 创建独立 ACP 会话
    Note over ACP,Pool: session/new 返回前并发吐出的早到通知暂存于 256 帧缓冲队列
    ACP-->>Sched: 返回 acpSessionId + 可用模型与思考档位选项
    Sched->>Pool: RegisterSessionRoutes(acpSessionId) 绑定回调并按序冲刷早到缓冲帧
    Sched->>ACP: session/prompt 提交本轮消息 (写 0600 acp-sessions 凭据文件)

    loop 流式推理与按会话隔离审批
        ACP-->>Sched: session/update (正文 / 思考 / 工具状态分片)
        opt 子进程发起工具审批 JSON-RPC 请求
            ACP->>Pool: 携带 sessionId 的审批请求
            Pool->>Perm: 路由至已注册会话处理器 (未命中任何活跃 sessionId 立即回 -32602 拒绝)
            Perm-->>ACP: 返回放行或拒绝结果
        end
    end
    ACP-->>Sched: session/prompt 完成 + 用量统计
    Note over Sched,Pool: 单次 Run 取消仅发会话级取消并解绑路由与删除临时凭据，绝不杀死共享池进程
```

**AGY 四条编译期合规与稳定性护栏**：
1. **真实客户端标识**：`initialize` 固定上报 `clientInfo.name = "ello"`，代码硬拦截伪装官方 IDE 客户端名；
2. **禁无工具反代滥用**：`AssertNotToollessProxyArgv` 启动前强验参数，禁止剥离工具层充当纯文本第三方模型转发器；
3. **直连官方端点**：启动前清除一切非官方反代 BaseURL 与 `NODE_TLS_REJECT_UNAUTHORIZED` 环境变量；
4. **风控即时熔断（`CircuitBreaker`）**：遇到条款限制响应立即跳闸返回 **`403 harness.policy_violation`**，阻断一切后台自动重试直至人工核查复位。

### 3.3 三层权限模式向四引擎的统一映射

生效权限按 **`会话覆盖 > Bot 默认 > 全局默认（兜底 accept_edits）`** 解析后，同步控制外部引擎原生沙箱参数与宿主 `permission.Engine`：

| 生效权限模式 | `native` | `claude` | `codex app-server` | `agy acp` |
| :--- | :--- | :--- | :--- | :--- |
| **`ask`** | 非 L0 只读全挂起审批 | `--permission-mode manual` + `stdio` 审批桥 | `approvalPolicy: "untrusted"`, `sandbox: "workspace-write"` | 写与命令 RPC 全进 `inbox_items` |
| **`accept_edits`** | 工作区内编辑放行，命令/外发挂起 | `--permission-mode acceptEdits` + `stdio` 审批桥 | `approvalPolicy: "on-request"`, `sandbox: "workspace-write"` | 工作区内编辑放行，其余进 `inbox_items` |
| **`smart_auto`** | 工作区编辑 + Shell AST 低危开发命令放行 | `--permission-mode auto` + `stdio` 审批桥 | `approvalPolicy: "on-failure"`, `sandbox: "workspace-write"` | Shell AST 低危放行，高危进 `inbox_items` |
| **`full_access`** | 全自动放行（零二次拦截） | `--permission-mode bypassPermissions` | `approvalPolicy: "never"`, `sandbox: "danger-full-access"` | 自动批准全部工具审批 RPC |

---

## 4. `session_harness_threads` 同会话跨引擎增量续接

用户在同一条会话里先用 `claude` 讨论架构、再切到 `codex` 修改代码、最后切回 `claude` 跑回归时，各外部 CLI 拥有各自独立的本地线程存储，且厂商私有加密思考块（`encrypted_content`）跨模型传递会直接引发协议 `400` 报错。Ello 通过 `sessions.{harness_ref, harness_ref_stale}` 与 `session_harness_threads (session_id, harness_id) -> (native_ref, synced_up_to_node_id)` 实现增量无损交接：

```mermaid
flowchart TD
    Begin["在会话 S 上使用目标引擎 H 启动新 Run"] --> Same{"连续使用同一引擎 H\n且 harness_ref_stale == 0?"}
    Same -- "是" --> NativeCont["直接传 sessions.harness_ref 原生续接 · 100% 命中上游前缀缓存"]

    Same -- "否 (发生跨引擎切换)" --> QueryAnchor{"session_harness_threads 存在 (S, H)\n且 synced_up_to_node_id 仍在当前活跃分支上?"}
    QueryAnchor -- "否 (首次切入 H 或 期间发生过非原生 Rewind / Compaction)" --> BuildFull["CompileHandoffPack 编译活跃分支全量交接包 (剥离异构厂商 encrypted_content)"]
    BuildFull --> StartFresh["不传旧 native_ref · 在 H 中建立全新原生线程"]

    QueryAnchor -- "是 (定位到活跃分支历史锚点)" --> BuildDelta["切片 synced_up_to_node_id 之后的增量对话与工具结论 · 编译轻量增量交接前缀"]
    BuildDelta --> ResumeDelta["携带已有 native_ref 续接 H 原线程并补齐跨引擎期间的增量进展"]

    NativeCont --> CommitAnchor["本轮落盘后在 WriteTx 内更新 (S, H) 的 native_ref 与 synced_up_to_node_id = active_head_node_id"]
    StartFresh --> CommitAnchor
    ResumeDelta --> CommitAnchor
```

---

## 5. 关键工程取舍

1. **`codex` 唯一锁定 `codex app-server` JSON-RPC 2.0 持久双向协议，对比回退单次 `codex exec` 命令行模式**：
   - **备选路线**：同时维护 `codex app-server` 与非交互式 `codex exec` 两套代码并在握手异常时静默降级。
   - **当前取舍**：单次 `exec` 模式无法支撑运行中交互式内联工具审批、无法实时 Live Steer 转向，也无法调用 `thread/rollback` 做精确时光倒流，静默降级会导致权限安全语义突变。单一锁定 `codex app-server` 让权限审批、模型实时探测与回滚体验在契约层保持 100% 确定。
2. **`agy acp` 共享连接池（`ACPPool`）+ 按 `sessionId` 文件投递运行凭据，对比每轮新建销毁子进程**：
   - **备选路线**：像短命令一样每次用户发消息都冷启动一个全新的 `agy acp` 进程，跑完即杀。
   - **当前取舍**：`agy acp` 冷启动握手与鉴权初始化开销显著高于单轮推理本身；池化复用长驻进程消除了每轮数秒的启动等待，而通过 `256` 帧早到通知缓冲、`-32602` 未注册会话审批拦截以及 `$ELLO_HOME/run/acp-sessions/<id>.json` 单会话 `0600` 凭据文件隔离，确保多会话共享同一池化进程时绝不串流或串用令牌。
