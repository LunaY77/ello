# 本机 Internal Agent Bridge 与零依赖 `ello` CLI 架构

本篇定义外部与内置 Agent 运行期安全回调控制面的双层物理隔离架构：独立回环监听器上的 **68 条 `/internal/v1/*` 内部路由**、单次 Run 专属 `ELLO_RUN_TOKEN`（`ert_*`）签发与最小环境变量注入表、`SlotReleaser` 同步等待期并发槽释放协议，以及零服务端依赖的独立 `ello` CLI（18 命令组 / 89 条可执行子命令）与自纠错错误信封。源码位于 `idl/internal/*.proto`、`server/biz/app/`、`server/biz/{router,handler}/agentbridge/` 与 `cli/`。关联阅读：[控制面架构](./control-plane.md) · [多引擎执行协议](./harness-protocols.md) · [跨 Bot 邮箱与 Swarm 编排](../product/10-mailbox-and-swarm-orchestration.md)。

---

## 1. 双层物理隔离架构与越权阻断

当 Claude Code、Codex 或 Antigravity 子进程在工作区内执行不可信代码与外部页面内容时，若把主控制面管理员凭据 `api.token` 暴露给子进程，一旦遭遇提示词注入，子进程即可篡改全局设置、越权读取其他 Bot 私有记忆或吊销设备。Ello 从监听端口与二进制客户端两端同时实施物理隔离：

```mermaid
flowchart LR
    subgraph Subproc["Agent 运行期子进程 (Claude / Codex / AGY / Native Bash)"]
        Env["最小隔离环境\nELLO_INTERNAL_URL + ELLO_RUN_TOKEN (ert_*)\nELLO_CLI_COMMAND + ELLO_URL (无 api.token)"]
        ElloBin["独立 ello 二进制 (cli/ · 零 server/ 依赖)\n强制校验 RequireLocal + 禁自动读磁盘 api.token"]
        Env --> ElloBin
    end

    subgraph Daemon["ello-server 守护进程 (server/biz/app/)"]
        InternalHertz["独立 Internal Agent Bridge Hertz\n默认 127.0.0.1:0 或 0600 unix://\n68 条 /internal/v1/* 路由 · BindModeLoopback"]
        PublicHertz["公开控制面 Hertz (127.0.0.1:18421)\n164 条 /v1/* 路径 / 214 个操作 · 0 条 /internal/"]
        TokStore["RunTokenStore (SHA-256 哈希内存表)\n绑定不可变 {RunID, SessionID, BotID, ProjectID}"]
        Services["受作用域约束的领域服务\n(workitem / memory / mailbox / swarm / workbench / browser)"]
    end

    ElloBin -->|"Bearer ert_* + X-Ello-* 作用域头"| InternalHertz
    InternalHertz -->|"VerifyRunToken"| TokStore
    InternalHertz --> Services
    ElloBin -.->|"仅探活或显式公开参数时访问"| PublicHertz
```

三项核心隔离不变量：
1. **独立 Hertz 实例与强制回环绑定**：Internal Agent Bridge 运行在独立的 `*server.Hertz` 与 `net.Listener` 上（默认 `127.0.0.1:0` 动态端口，或父目录 `0700` + 套接字 `0600` 的 `unix://<path>`），中间件锁死 `netguard.BindModeLoopback`，拒绝任何局域网、Tailscale 或公网连接；公开端口与 `docs/openapi.json` 由 `archcheck` 机械保证 **`0` 条 `/internal/` 路径**。
2. **Agent 运行期禁止自动读取本机管理员 `api.token`**：`ello` CLI 在检测到当前环境存在桥接配置（`ELLO_INTERNAL_URL`、`ELLO_RUN_TOKEN`、`ELLO_RUN_AUTH_FILE` 或 `ELLO_ACP_SESSION_ENV_DIR` + `ANTIGRAVITY_CONVERSATION_ID`）时，`publicClient` **严格禁止从 `~/.ello/api.token` 自动读取本地管理员凭据**，防止子进程借公开接口提权。
3. **客户端双向回环校验**：`cli/internal/transport` 对所有桥接请求强制开启 `RequireLocal: true`，一旦 `ELLO_INTERNAL_URL` 被篡改为远端主机地址，客户端在发出数据包前直接本地拦截报错，绝不外泄 `ELLO_RUN_TOKEN`。

---

## 2. 单 Run 临时令牌、最小环境注入与 `ELLO_RUN_AUTH_FILE`

每次启动 Agent Run 时，`app.MintRunSubprocessEnv` 向内存 `RunTokenStore` 申请一枚 `256-bit` 密码学随机令牌 `ert_<base64url>`（服务端仅存 `SHA-256` 摘要，默认最大寿命 `6h`，签发瞬间自动登记进 `SecretRedactor` 防日志外泄），并在 Run 退出、取消或强杀时通过 `cleanupRunHandle` 的 `sync.Once` 立即执行 `Revoke` 作废。

### 子进程环境注入与凭据解析真值表

| 变量名 | 注入来源 / 别名 | 精确取值与安全边界 |
| :--- | :--- | :--- |
| **`ELLO_INTERNAL_URL`** | `MintRunSubprocessEnv`（兼容别名 `ELLO_BRIDGE_URL`） | 本机内部桥接监听地址（`http://127.0.0.1:<port>` 或 `unix://<path>`） |
| **`ELLO_RUN_TOKEN`** | `RunTokenStore.Issue`（兼容别名 `ELLO_INTERNAL_TOKEN`） | `ert_*` 单次运行令牌，唯一列入 `ExtraEnvPass` 允许穿过 `envguard` 清洗的敏感键；绑定不可变 `{RunID, SessionID, BotID, ProjectID, SwarmID?, DispatchID?}` |
| **`ELLO_URL`** | `normalizeLoopbackPublicURL` | 当前 `ello-server` 的本机回环公开地址（如 `http://127.0.0.1:18421`，通配监听 `0.0.0.0` 自动归一化为 `127.0.0.1`）；仅供 `ello doctor` 等无特权发现探活使用，**绝不附带 `ELLO_API_TOKEN`** |
| **`ELLO_CLI_COMMAND`** & **`PATH`** | `resolveBundledElloCLI` | 自动定位随包同目录或显式 `ELLO_CLI_BIN` 指定的正规可执行 `ello`（Windows 为 `ello.exe`）绝对路径（拒绝相对路径、`..`、NTFS ADS、段尾点空格、保留设备名及含路径分隔符 `:`/`;` 的目录），设置 `ELLO_CLI_COMMAND` 并去重前置到子进程 `PATH`，免除用户手工配置全局 `PATH` |
| **`ELLO_RUN_ID` / `ELLO_SESSION_ID` / `ELLO_BOT_ID`** | `MintRunSubprocessEnv` | 当前运行、会话与 Bot 标识；CLI 请求桥接时同步编码为 `X-Ello-Run-Id / X-Ello-Session-Id / X-Ello-Bot-Id` 请求头供服务端与令牌内绑定作用域交叉核验 |
| **`ELLO_PROJECT_ID` / `ELLO_DISPATCH_ID`** | 按需注入 | 会话绑定了项目或处于活跃 Swarm 派发时注入（同步携带 `X-Ello-Project-Id` / `X-Ello-Dispatch-Id`；若携带了与令牌不一致的作用域头直接拒为 `403`） |
| **`ELLO_RUN_AUTH_FILE`** | 本地沙箱凭据文件兜底 | 当宿主环境不便直接传递多个环境变量时，`ello` CLI 支持从 `ELLO_RUN_AUTH_FILE` 指向的本地常规 JSON 文件（限 `<= 256 KiB`，经 `pathguard` 拒绝 UNC、软链与 `..` 穿越）按需加载 `{internal_url, run_token, run_id, session_id, bot_id, project_id, swarm_id, dispatch_id, traceparent, tracestate}` |
| **`ELLO_ACP_SESSION_ENV_DIR`** | AGY 长驻 ACP 进程静态注入 | 指向 `$ELLO_HOME/run/acp-sessions`；AGY 长驻进程剥离每轮变化的 `ELLO_RUN_TOKEN` 等变量，按安全单段 `<acpSessionId>.json`（`0600` 临时文件 + `os.Rename` 原子发布并随 Run/Steer 轮换，停止/取消/停机立即吊销并删文件）发布凭据，`ello` CLI 结合 `agy acp` 注入工具 Shell 的 `ANTIGRAVITY_CONVERSATION_ID` 自动定位读取 |

---

## 3. `SlotReleaser` 同步等待期并发槽释放协议

个人订阅制外部 CLI 引擎受严格并发槽保护（如 `claude <= 2`、`agy <= 2`、`codex <= 3`）。当 Agent 在子进程内执行阻塞式协作命令——例如 `ello ask --wait` 等待人类在工作项上拍板、`ello mail ask --wait`（默认超时 **`180s`**）同步等待同伴 Bot 答复，或 `ello swarm wait`（默认超时 **`300s`**，`>= 5s` 释放槽位）同步等待 Swarm 子任务提交或完结时，如果继续死占着引擎并发槽不放，两个外部引擎 Bot 互相或同时向第 3 个同引擎 Bot 发起等待就会把并发槽占满，导致被等待方永远拿不到槽位启动，形成**跨 Bot 并发槽活锁**。

`agentbridge.SlotReleaser` 与调度器协同通过“挂起让槽 → 唤醒重获”消除该死锁：

```mermaid
sequenceDiagram
    autonumber
    participant Sub as Bot A 子进程 (ello ask --wait / ello mail ask --wait)
    participant Bridge as Internal Agent Bridge Handler
    participant Gate as SlotReleaser (RunScheduler ConcurrencyGate)
    participant Target as 人类用户 (全局决策叠层 / Mission Control) / 同伴 Bot B

    Sub->>Bridge: POST /internal/v1/ask (wait=true) 或 /internal/v1/mail/ask (wait=true)
    Bridge->>Bridge: 预先注册 Waiter 通道 + WriteTx 落库提问或邮件
    Bridge->>Gate: ReleaseSlot(ctx, callerScope, waitID)
    Note over Gate: Run 切为 waiting_for_user 或 waiting_for_peer 并临时归还并发槽，同伴 Bot B 立即获槽启动
    Target-->>Bridge: 提交拍板答案 或 Bot B 调用 ello mail reply
    Bridge->>Gate: defer ReacquireSlot(reacquireCtx, callerScope, waitID)
    Note over Gate: 重新获取引擎并发槽并将 Run 状态切回 running
    Bridge-->>Sub: 200 JSON 返回答案载荷，子进程继续向下执行
```

---

## 4. 全部 68 条 `/internal/v1/*` 内部路由与 89 条 `ello` 子命令全景

### 4.1 4 份内部 Protobuf 契约（共 68 条路由）

| 内部契约文件 | 路由数 | 精确 HTTP 方法与 `/internal/v1/*` 路径清单 |
| :--- | :---: | :--- |
| **`idl/internal/agent_bridge.proto`** | **41** | • **自省、Bot 提案与人设 (9)**：`GET /whoami`、`GET /session`、`GET /bots`、`GET /bots/soul`、`POST /bots/soul/propose`、`POST /bots/offer`、`GET /bots/offers`、`GET /bots/offers/:offer_id`、`POST /bots/offers/:offer_id/cancel`<br>• **提问拍板 (3)**：`POST /ask`（支持 `item_id`、`--multi`、`--cancel-on-timeout` 与 `--wait`，同步发布活动行并回写 `source` 原话锚点）、`GET /ask`、`POST /ask/:inbox_item_id/cancel`<br>• **工作项、附件与共享 (10)**：`GET /items`（支持 `session_id` 筛选，按 `session_id = ? OR source_session_id = ?` 匹配）、`POST /items`、`GET /items/:item_id`（`InternalWorkItemDetailView` 含双向 `dependencies[].{title,status}`、`dependents[].{title,status}` 与权威 `swarm_id`）、`PATCH /items/:item_id`、`DELETE /items/:item_id`、`POST /items/:item_id/comments`（同步写入 `commented` 活动行并回写评论 `source`）、`POST /items/:item_id/links`、`GET /items/:item_id/attachments/:attachment_id`、`POST /items/:item_id/share`、`DELETE /items/:item_id/share/:bot_id`；工作项与评论 DTO 均含可选 `source`（`InternalWorkItemSourceView`）、`waiting_since` 及 `active_ask.created_at`，**返回前严格校验 `source.session_id` 属于调用方自身会话、`caller.BotID` 或同 Swarm 授权范围，无权则剥离 `source`**<br>• **两层记忆 (5)**：`GET /memory`、`POST /memory/read`、`POST /memory/search`、`POST /memory/write`、`POST /memory/delete`（仅 `bot \| project` 两层）<br>• **每会话工作台终端生命周期与铺场 (9)**：`POST /workbench/browser/open`、`POST /workbench/file/open`、`POST /workbench/terminal/run`、`GET /workbench/terminal/read`、`POST /workbench/terminal/wait`、`POST /workbench/terminal/kill`、`POST /workbench/stage`、`GET /workbench/list`、`POST /workbench/cleanup`<br>• **项目枚举与 Git Worktree 协作 (5)**：`GET /projects`、`GET /worktree`、`POST /worktree/create`、`POST /worktree/handover`、`POST /worktree/release` |
| **`idl/internal/automation_bridge.proto`** | **1** | • **受管浏览器统一动作入口 (1)**：`POST /browser/:action`（分发 `profiles`、`tabs`、`open`、`snapshot`、`action`、`batch`、`close`、`handoff-resume`） |
| **`idl/internal/connector_bridge.proto`** | **5** | • **GitHub 诊断、按需 PR 监听与自查审计 (5)**：`GET /github/status`、`GET /github/pr`、`POST /github/watch-pr`、`DELETE /github/watch-pr/:wait_id`、`GET /github/audit` |
| **`idl/internal/orchestrate_bridge.proto`** | **21** | • **Swarm 任务编排 (8)**：`POST /swarm/spawn`、`POST /swarm/status`、`POST /swarm/wait`、`POST /swarm/reassign`、`POST /swarm/submit`、`POST /swarm/review`、`POST /swarm/complete`、`POST /swarm/cancel`<br>• **跨 Bot 邮箱 (4)**：`POST /mail/send`、`POST /mail/ask`、`POST /mail/inbox`、`POST /mail/reply`<br>• **Bot 作用域工作流管理 (9)**：`GET /workflows/constraints`、`GET /workflows`、`POST /workflows`、`GET /workflows/:wf_id`、`PATCH /workflows/:wf_id`、`DELETE /workflows/:wf_id`、`POST /workflows/:wf_id/run`、`GET /workflows/:wf_id/runs`、`GET /workflows/:wf_id/runs/:wfr_id` |

### 4.2 独立 `ello` CLI 18 命令组 / 89 条可执行子命令分类表

`cli/` 编译产出的独立 `ello` 二进制刻意剔除了 `serve` 与 `db migrate`，共注册 **18 个顶层命令组、89 条可执行子命令**，按凭据通道分为三类：

| 通道分类 | 命令组与完整可执行子命令清单 | 鉴权与寻址行为 |
| :--- | :--- | :--- |
| **本地与公开控制面（11 条，仅宿主机令牌可用）** | `version`、`token`、`config check`、`doctor`、`devices list`、`devices revoke <id>`、`session list`（别名 `sessions list`，支持 `--bot` / `--from` / `--parent-session` / `--workflow` / `--live` / `--live=false` / `--q` / `--include-archived` / `--limit` / `--cursor`）、`session delegations [session_id]`（别名 `sessions delegations`，缺省参数时回退读取 `ELLO_SESSION_ID` 或 `ELLO_RUN_AUTH_FILE`，查询 `GET /v1/sessions/:sid/delegations` 实时委派与 Swarm 任务）、`bot delete <id_or_name>`、`github policy show`、`github policy set` | 优先读 `~/.ello/run/server.json` 发现本机 `18421` 活跃端点；独立人类终端下自动读取 `~/.ello/api.token` 访问公开 `/v1/*`；在 Agent 运行期内调用 `bot delete`、`github policy` 或未显式提供宿主机凭据的公开命令必返 `HOST_TOKEN_REQUIRED` / `403` |
| **双模自适应（24 条）** | `bot list`、`items list`（支持 `--status` / `--parent` / `--session` / `--root-only` / `--q` / `--cursor` / `--limit`）、`items show`（输出含 `dependencies` / `dependents` / `swarm_id` 完整详情）、`items create`、`items update`、`items done`、`items comment`、`items progress`、`items attachment get`、`items delete`、`workflow list`、`workflow show`、`workflow create`、`workflow update`、`workflow enable`、`workflow disable`、`workflow run`、`workflow runs`、`workflow run-show`、`workflow constraints`、`workflow delete`、`worktree list`、`browser profiles`、`github audit` | 处于 Agent Run 环境（无显式公开令牌或显式指定 `--internal-url`/`--internal-token`）时优先走 `/internal/v1/*`（例如 `workflow *` 自动绑定当前 Bot、免 `--bot-id`、严格拦截跨 Bot 与越权项目/工作树/工作项/连接器绑定；`items list --session` 转发作用域筛选、`items delete` 仅限删除自身创建的条目、`github audit` 仅查自身记录）；独立人类终端下自动回退公开 `/v1/*` |
| **Internal Bridge 专属（54 条）** | • **自省 (2)**：`whoami`、`session show`<br>• **Bot 提案与人设 (6)**：`bot create --offer`、`bot offer status`、`bot offer list`、`bot offer cancel`、`bot soul show`、`bot soul propose-edit`<br>• **工作项共享 (2)**：`items share`、`items unshare`<br>• **提问与记忆 (8)**：`ask`、`ask list`、`ask cancel`、`memory list`、`memory search`、`memory read`、`memory write`、`memory delete`<br>• **工作树写操作 (3)**：`worktree create`、`worktree release`、`worktree handover`<br>• **工作台终端与铺场 (9)**：`space terminal run`、`space terminal read`、`space terminal wait`、`space terminal kill`、`space browser open`、`space file open`、`space stage`、`space list`、`space cleanup`<br>• **浏览器操控 (8)**：`browser tabs`、`browser open`、`browser snapshot`、`browser screenshot`、`browser action`、`browser batch`、`browser close`、`browser handoff-resume`<br>• **Swarm 编排 (8)**：`swarm spawn`、`swarm status`、`swarm wait`、`swarm reassign`、`swarm submit`、`swarm review`、`swarm complete`、`swarm cancel`<br>• **跨 Bot 邮箱 (4)**：`mail send`、`mail ask`、`mail inbox`、`mail reply`<br>• **GitHub 协作 (4)**：`github status`、`github pr-view`、`github watch-pr`、`github unwatch` | 强制要求本机 `ELLO_INTERNAL_URL` + `ELLO_RUN_TOKEN`（或 `ELLO_RUN_AUTH_FILE` / `ELLO_ACP_SESSION_ENV_DIR` + `ANTIGRAVITY_CONVERSATION_ID`），缺省返回 `MISSING_BRIDGE_CREDENTIALS` 引导提示 |

---

## 5. `cli/` 零依赖自纠错错误信封与安全准则

为了让外部大模型子进程在传错命令行参数或遇到权限冲突时无需盲猜即可单轮自愈，`cli/internal/output/` 与 `cli/internal/commands/` 遵守 4 条硬性输出与安全约定：

1. **默认机器可读 JSON 与非 TTY 零转义污染**：`--json` 默认开启（人类交互可加 `--text` 切换对齐表格）；`DetectTTY` 自动检测字符设备，管道或非 TTY 环境下彻底禁用 ANSI 颜色与装饰分隔线。
2. **统一 `stderr` 结构化 `ErrorEnvelope` 与明确退出码**：
   - 命令行语法或本地参数校验失败返回退出码 **`2`**（`INVALID_ARGS` 或 `VALIDATION_ERROR`）；服务端业务错误或网络不可达返回退出码 **`1`**（透传服务端 `error.code` 或 `CONNECTION_REFUSED / REQUEST_TIMEOUT`）；
   - 所有错误均向 `stderr` 输出带精确修正语法提示 `usage_hint` 的 JSON 信封：
   ```json
   {
     "ok": false,
     "error_code": "INVALID_REQUEST",
     "message": "Memory scope 'personal' is not supported; use 'bot' or 'project'.",
     "usage_hint": "ello memory write --topic '<topic>' (--content '<md>' | --content-file <path> | --stdin) [--expected-revision '<rev>'] [--scope bot|project] --json"
   }
   ```
3. **惰性凭据解析防 `--help` 泄密**：Cobra 在打印 `--help` 时会把非空的 Flag 默认值直接印到 `stdout`。因此 `--token` 与 `--internal-token` 注册时默认值固定为空字符串 `""`，所有环境变量与文件凭据一律在命令真正执行时由 `cliRuntime` 惰性读取。
4. **客户端同构路径护栏（`cli/internal/commands/`）**：凡涉及读取本地参数文件、`ELLO_RUN_AUTH_FILE` 或校验工作区目录，CLI 本地直接执行与服务端同构的 Windows 扩展前缀剥离、NTFS Junction 检测与目录穿越拦截。
