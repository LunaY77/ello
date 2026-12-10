# 多 Harness 执行协议、防封号护栏与接入指南

> **Agent 速查卡**
> - **源码入口**：`python/packages/ello/src/ello/services/harness/`（`base.py`、`protocols.py`、`models.py`、`registry.py`、`security.py`、`subprocess_base.py`、`native.py`、`claude.py`、`codex.py`、`agy.py`、`agy_guard.py`）与 `services/runs/{policy.py,threads.py}`
> - **关键数据表 / API**：`runs`、`session_harness_threads`；公开探测接口见 `docs/openapi.json`（`/v1/harnesses/*`、`/v1/skills/*`）
> - **不可违反的边界**：外部 CLI 严禁通过 `-p=`/`--prompt=` 命令行参数传提示词（强制走 `stdin`）；必须经 `CredentialFilter` 清洗环境与独立进程组回收；`AgyHarness` 严格遵守 4 条 NEVER 红线，命中立即 `403 TOS_VIOLATION` 熔断；外部订阅制 CLI 强制启用并发上限与 `300ms` 错峰启动
> - **核心验证命令**：`cd python && uv run pytest tests/unit/services/harness/ tests/unit/services/runs/test_scheduler_concurrency.py -q`

---

## 1. 四大引擎能力矩阵与并发配额护栏

**防什么事故**：个人订阅制外部 CLI（Claude Code / Codex / Antigravity）如果像无状态 API 一样同时拉起十几个子进程，不仅会在同一毫秒并发刷新本机 Keyring/OAuth Token 造成登录态损坏，还会直接触发厂商风控导致封号；同时，后台定时巡检如果不做配额隔离，会把所有并发槽吃光、饿死用户正在聊的前台会话。

`HarnessRegistry`（`services/harness/registry.py`）按固定规范顺序注册并探测 4 个执行引擎：**`native`、`claude`、`codex`、`agy`**。

### 四引擎对比

| 引擎 ID | 执行形态 | 通信协议 | 适用场景 | 审批与中断能力 |
| :--- | :--- | :--- | :--- | :--- |
| **`native`** | 进程内直跑 `ello_agent` | 内存协程 + `ToolGate` | 24/7 自动化工作流、高并发 Swarm、官方 API Key 场景 | 进程内 `ApprovalBridge` → `ToolGate` 零延迟挂起；7 行精确 `ContextBreakdown` |
| **`claude`** | 官方 `claude` 子进程 | `stream-json` 双向 NDJSON 管道 | 复杂代码库重构、深度推理、复用本机 Claude 订阅 | `control_request <-> control_response` 实时审批、`steer()`、`claude --resume` |
| **`codex`** | 官方 `codex` 子进程 | 主轨 `codex app-server` JSON-RPC 2.0 / 备轨 `codex exec --json -` | 高效代码生成与补丁修复、复用 Codex 订阅 | 主轨双向 JSON-RPC 审批与转向；主轨握手失败自动无缝降级备轨 |
| **`agy`** | 官方 `agy` 子进程 | 受控 NDJSON 流 + `agy_guard.py` 合规拦截 | 交互式开发、复用 Antigravity 订阅 | 全程受 4 条 NEVER 红线与 ToS 熔断器保护 |

### `HarnessConcurrencyPolicy` 并发与错峰默认配额（`services/runs/policy.py`）

| 维度 | 配置键 | 默认值 | 防什么事故 |
| :--- | :--- | :---: | :--- |
| 全局活跃 Run 上限 | `max_global_runs` | **`6`** | 防止多会话并行把本机 CPU/内存拖垮 |
| 单 Bot 并发上限 | `max_runs_per_bot` | **`3`** | 防止单个 Bot 独占全部槽位 |
| 后台任务并发上限 | `max_background_runs` | **`2`** | 防止定时工作流/后台巡检饿死前台交互 |
| 分引擎并发上限 | `per_harness_limits` | **`agy: 2`、`claude: 2`、`codex: 3`、`native: 8`** | 限制订阅制 CLI 并发数，避免触发厂商风控 |
| 外部 CLI 启动错峰 | `launch_stagger_ms` | **`300ms`**（作用于 `agy`/`claude`/`codex`） | 串行错开子进程拉起时间，防本机 Keyring/OAuth Token 并发刷新竞态 |

---

## 2. 四个引擎的核心实现细节

### 2.1 `NativeHarness`（`native.py`、`native_context.py`、`native_handle.py`）

直接构建在纯内核 `ello_agent` 之上，不经过子进程开销：
- **零循环依赖审批桥**：把控制面注入的 `ApprovalBridge` 包装成内核的 `ToolGate`，使 `ello_agent` 无需反向依赖 `PermissionEngine` 或 `InboxService`；
- **精确 7 行上下文分解（`precision="exact"`）**：实时统计 `system_prompt`、`system_tools`、`skills`、`memory_files`、`messages`、`autocompact_buffer`、`free_space` 供前端上下文进度条精确渲染；
- **模型故障降级**：当主模型配置失效或返回 `MODEL_UNAVAILABLE` 时，支持按策略切换至 `fallback_model` 并在 Run 结果中记录降级轨迹；
- **显式状态机**：`pending -> starting -> streaming -> closing`，取消时确保资源安全回收且零死锁。

### 2.2 `ClaudeHarness`（`claude.py`、`claude_parser.py`、`_claude_models.py`）

基于官方 `claude` CLI 的双向 `stream-json` 管道（继承 `SubprocessHarness`）：
- **实时交互审批握手**：子进程请求执行需审批工具时输出 `control_request` NDJSON 帧，`ClaudeHarness` 解析为统一 `ApprovalRequest` 交给 `_InboxApprovalBridge`，等待用户决议后再往子进程 `stdin` 写回对应的 `control_response` 帧放行或拒绝；
- **运行中转向与续聊**：支持在运行中通过 `stdin` 注入新指令（`steer()`）；持久化并回传 `cli_resume_command`（`claude --resume <thread_ref>`）方便用户在外部终端无缝接续；
- **真实模型探测（`_claude_models.py`）**：读取本机 `~/.claude/settings.json` 探测当前真实可用模型与 Effort 列表，并支持按需开启 `--prompt-suggestions`。

### 2.3 `CodexHarness`（`codex.py`、`codex_handle.py`、`codex_protocol.py`、`codex_rpc.py`）

采用 **`CodexDualTrackHandle` 双轨容错架构**：
- **主轨（`codex app-server`）**：优先启动官方 JSON-RPC 2.0 App Server 进程，支持完整的双向工具审批、运行中转向与精细权限映射（`codex_permission_flags()`）；
- **备轨（`codex exec --json -`）**：当 `prefer_app_server=False` 或主轨在 `handshake_timeout_seconds`（默认 `5.0s`）内握手失败时，自动降级为一次性流式 JSON 模式，确保任务不中断。

### 2.4 `AgyHarness` 与 4 条 NEVER 红线（`agy.py`、`agy_guard.py`）

`agy_guard.py` 为 Antigravity CLI 施加硬编码合规护栏，任何一条都不可在运行期绕过：
1. **NEVER 伪造客户端身份**：客户端名固定为 `AGY_CLIENT_NAME = "ello"`，严格禁止伪装成 `zed`、`jetbrains`、`intellij`、`android-studio`、`xcode`、`vscode`、`cursor` 等 `_FORBIDDEN_SPOOFED_CLIENTS`；
2. **NEVER 退化为无工具裸模型代理**：严禁传递 `--no-tools`、`--disable-tools`、`--tools=none`、`--tools=`、`--raw-model-proxy` 等 `_FORBIDDEN_TOOLLESS_PROXY_FLAGS`；
3. **NEVER 窃取或越权读取外部 OAuth/Keyring 凭据**：仅调用官方 `agy` 二进制（最低版本 `MIN_AGY_VERSION = "1.5.5"`），并设置 `AGY_CLI_DISABLE_AUTO_UPDATE` 防止后台静默升级破坏协议；
4. **NEVER 在触发 ToS 警告后继续重试**：一旦标准输出/错误流命中 `_TOS_PATTERNS`（如 `TOS_VIOLATION`、`service has been disabled in this account`、`antigravity access suspended`），立即跳闸熔断器并抛出 **`403 TOS_VIOLATION`**（附带官方申诉与权限撤销链接），彻底停止后续请求。

```mermaid
sequenceDiagram
    participant Sched as "RunScheduler"
    participant Harness as "ClaudeHarness / CodexHarness"
    participant CLI as "外部 CLI 子进程 (独立 PGID)"
    participant Bridge as "_InboxApprovalBridge"
    participant Inbox as "InboxService"

    Sched->>Harness: "start(HarnessRunRequest) [经 300ms 错峰门禁]"
    Harness->>CLI: "spawn(start_new_session=True) + stdin 写入首轮载荷"
    CLI-->>Harness: "NDJSON / JSON-RPC: text.delta / tool.started"
    CLI-->>Harness: "control_request (或 RPC approval 请求)"
    Harness->>Bridge: "request_approval(ApprovalRequest)"
    Bridge->>Inbox: "PermissionEngine 判 ASK -> suspend_and_wait (释放并发槽)"
    Note over Inbox: 用户在 UI 或 IM 点击同意/拒绝
    Inbox-->>Bridge: "ApprovalDecision(approved=True/False)"
    Bridge-->>Harness: "返回决议"
    Harness->>CLI: "stdin 写回 control_response (或 RPC response)"
    CLI-->>Harness: "继续执行并输出最终结果"
```

---

## 3. 安全隔离与跨引擎无损交接

### 3.1 `CredentialFilter` 环境变量清洗（`services/harness/security.py`）

**防什么事故**：如果把控制面进程的全部 `os.environ` 直接透传给外部 CLI 子进程，模型执行一条 `bash` 命令打印环境变量就会把主控 Token、Langfuse 密钥和飞书密钥全部泄露出去。

`SubprocessHarness` 在拉起任何子进程前调用 `CredentialFilter`：
- 强制剥离 `DEFAULT_DENIED_ENV_NAMES` 与 `_NEVER_OVERRIDE_ENV_NAMES`（如 `ELLO_API_TOKEN`、`ELLO_SECRET_KEY`、`LANGFUSE_PUBLIC_KEY`、`LANGFUSE_SECRET_KEY` 等），以及所有以 `_APP_SECRET`、`_ENCRYPT_KEY`、`_VERIFICATION_TOKEN`、`_TENANT_ACCESS_TOKEN` 结尾或 `ELLO_*_APP_ID` 的键；
- 仅注入单次 Run 专属的 `RUN_SCOPED_ENV_NAMES`（`ELLO_BRIDGE_URL`、`ELLO_RUN_TOKEN`、`ELLO_SESSION_ID`、`ELLO_BOT_ID`、`ELLO_RUN_ID`、`ELLO_DISPATCH_ID`）与 W3C Trace 透传头（`TRACEPARENT`、`TRACESTATE`）；
- 所有输出的 `HarnessEvent` 经 `redact_harness_event()` / `redact_tool_output()` 脱敏后再推送给 `RealtimeHubEventSink`。

### 3.2 `session_harness_threads` 跨引擎无损往返同步（`services/runs/threads.py`）

**防什么事故**：用户先用 `claude` 聊了 20 轮，临时切到 `codex` 改了一个 Bug，又切回 `claude`——如果每次切引擎都从头重传全部历史，Token 会爆炸；如果直接复用旧的 `claude` 线程 ID，它会完全不知道中间 `codex` 改过什么。

`session_harness_threads` 表按 `(session_id, harness_id)` 记录每个引擎的原生线程句柄（`external_thread_id`）以及**该引擎上次看到的最后一条会话节点序号（`last_synced_seq`）**：
- 同引擎继续聊：直接 `--resume <external_thread_id>`；
- 切换回之前用过的引擎：从 `SessionJournal` 中只取出 `seq > last_synced_seq` 的增量轮次，打包成 `HandoffPack` 拼到本轮输入前注入，既保留原生线程缓存（高 Prompt Cache 命中率），又不丢失跨引擎期间的任何上下文。

```mermaid
flowchart LR
    Native["NativeHarness (ello_agent)"] --> Norm["统一 HarnessEvent 归一化"]
    Claude["ClaudeHarness (stream-json)"] --> Norm
    Codex["CodexHarness (app-server / exec)"] --> Norm
    Agy["AgyHarness (agy + AgyGuard)"] --> Norm

    Norm --> Redact["redact_harness_event() 脱敏"]
    Redact --> Sink["RealtimeHubEventSink -> Session SSE"]
    Redact --> Journal["SessionJournal (SQLite + JSONL v4)"]

    Journal -->|"按 (session_id, harness_id) 查 last_synced_seq"| Threads["session_harness_threads"]
    Threads -->|"增量 HandoffPack (seq > last_synced_seq)"| Switch["跨引擎无损切换/往返"]
```

---

## 4. 实战：如何接入一个新的外部 CLI Harness

接入第 5 个外部 CLI 引擎时，**不需要重写子进程生命周期、信号回收或脱敏逻辑**，直接继承 `SubprocessHarness`（`services/harness/subprocess_base.py`）并按 5 步完成：

1. **声明标识与注册**：在 `services/realtime/session_models.py` 的 `HarnessId` 与 `HARNESS_IDS`、以及模块级常量 `ello.services.harness.registry.CANONICAL_HARNESS_ORDER` 中补充新引擎 ID，并在 `HarnessConcurrencyPolicy` 中设定合理的默认并发上限与错峰策略。
2. **继承 `SubprocessHarness` 实现 4 个协议钩子**：
   - `build_argv(request: HarnessRunRequest) -> Sequence[str]`：构造不含提示词的参数数组（基类会用 `assert_no_prompt_cli_args()` 强制拦截 `-p=`/`--prompt=` 参数泄漏）；
   - `format_stdin_message(request: HarnessRunRequest, prompt_text: str) -> str | bytes`：将首轮提示词序列化后通过 `stdin` 管道发送；
   - `translate_ndjson_event(frame: dict[str, Any], request: HarnessRunRequest, state: SubprocessStreamState) -> Sequence[HarnessEvent]`：将原生输出行归一化为标准 `HarnessEvent`（文本增量、思考、工具起止、用量快照、错误）；
   - `handle_control_request(frame: dict[str, Any], request: HarnessRunRequest, state: SubprocessStreamState) -> str | bytes | None`：若支持交互审批，调用 `request.approval_bridge.request_approval(...)` 并返回要写回 `stdin` 的响应帧。
3. **实现健康探测 `probe()`**：复用 `probe_cli_version()` 检查可执行文件是否存在、版本号是否达标、认证模式（`AuthMode`）及可用模型列表。
4. **复用基类安全设施**：`SubprocessHarness` 已自动为你接好 `start_new_session=True` 独立进程组、`SIGTERM -> SIGKILL` 优雅回收、`4KB` 有界 `stderr` 环形缓冲、`CredentialFilter` 环境清洗与 `SecretRedactor` 输出脱敏。
5. **在 `AppRuntime` 注册并补齐离线单测**：在 `core/runtime.py` 的 `_build_harness_registry()` 中注册实例，并在 `python/tests/unit/services/harness/` 下用假子进程脚本覆盖事件翻译、审批往返、超时强杀与凭据过滤单测。
