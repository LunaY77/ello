# Internal Agent Bridge 与原语 CLI 协议

> **Agent 速查卡**
> - **源码入口**：`python/packages/ello/src/ello/api/internal/`（`app.py`、`server.py`、`tokens.py`、`deps.py`、`bridge_routes.py`、`browser_routes.py`、`swarm_routes.py`、`mail_routes.py`、`items_routes.py`）、`cli/{agent_cli,swarm_cli}.py`、`assembly/bridges.py`
> - **关键数据表 / API**：独立无 OpenAPI 的本机 FastAPI 应用，前缀 **`/internal/v1`**，共 **19 条**内部路由（5 个路由文件）；对应 5 组原语 CLI（`ello memory`、`ello ask`、`ello browser`、`ello swarm`、`ello mail`）
> - **不可违反的边界**：Internal Bridge 严禁绑定公网网卡（仅限 `127.0.0.1` 回环随机端口或 `0600` 权限 UDS）；严禁暴露 OpenAPI/Swagger；每个子进程仅获发单 Run 专属 256-bit `ELLO_RUN_TOKEN`，Run 进入任何终态必须立即 `revoke()`；绝不向子进程透传控制面主 `ELLO_API_TOKEN`
> - **核心验证命令**：`cd python && uv run pytest tests/unit/internal_bridge/ tests/unit/cli/ -q`

---

## 1. 为什么独立拆出 Internal Agent Bridge

**防什么事故**：如果让 Claude / Codex / Agy 这些外部 CLI 子进程拿着控制面主 `ELLO_API_TOKEN` 直接调公开 `/v1/*` 接口，任何一个被 Prompt Injection 劫持的模型都可以删除所有 Bot、修改全局权限配置、或者偷看其他项目的记忆和收件箱。

`ello` 在进程内启动一个完全独立的 **`LocalInternalBridgeServer`**（`api/internal/server.py` + `app.py`）：
- **零文档暴露**：`FastAPI(docs_url=None, redoc_url=None, openapi_url=None)`，不对外暴露任何 Schema 探测入口；
- **严格本机网络边界**：默认绑定 `127.0.0.1:0`（操作系统分配临时回环端口），也支持配置 Unix Domain Socket（`unix://<path>`，绑定时自动 `os.chmod(..., 0o600)` 仅当前用户可读写）；CLI 客户端侧同样硬校验仅允许访问 `127.0.0.1`、`::1`、`localhost` 或 `unix://`，拒绝把内部令牌发往任何外网地址；
- **最小权限身份绑定**：所有接口只能操作当前 `ELLO_RUN_TOKEN` 绑定的 `RunTokenScope` 所允许的 `bot_id` / `session_id` / `swarm_id` / `permission_mode`。

---

## 2. `RunTokenRegistry` 与子进程环境变量注入

### 单 Run 临时令牌机制（`api/internal/tokens.py`）

- **高熵签发与有界容量**：每次 Run 启动时由 `RunTokenRegistry.issue()` 生成 256-bit 密码学随机 `ELLO_RUN_TOKEN`，并绑定不可变 `RunTokenScope`（含 `run_id`、`session_id`、`bot_id`、`project_id`、`dispatch_id`、`harness`、`permission_mode`、`allow_full_access`）；进程内活跃令牌上限 **`4096`**（`DEFAULT_MAX_ACTIVE_RUN_TOKENS`）。
- **防时序攻击校验**：`verify()` 先用 SHA-256 摘要定位桶，再用 `hmac.compare_digest` 做常量时间比对并检查 TTL。
- **终态必吊销**：`assembly/bridges.py` 中的 `_WrappedHarnessRunHandle` 在 `wait()`、`cancel()`、`force_kill()` 的 `finally` 块中幂等调用 `token_registry.revoke(run_id)`；停机第 1 步也会调用 `token_registry.clear()` 清空全部令牌，即使子进程变僵尸也无法继续回呼控制面。

### 子进程注入环境变量全表（`services/harness/models.py`）

| 环境变量 | 类别 | 说明 |
| :--- | :--- | :--- |
| `ELLO_BRIDGE_URL` | 桥接地址 | `http://127.0.0.1:<port>` 或 `unix://<path>` |
| `ELLO_RUN_TOKEN` | 单 Run 令牌 | 256-bit 临时凭据，仅本 Run 有效，终态立即吊销 |
| `ELLO_RUN_ID` | 运行标识 | 当前执行 `run_<ULID>` |
| `ELLO_SESSION_ID` | 会话标识 | 当前所属 `sess_<ULID>` |
| `ELLO_BOT_ID` | Bot 标识 | 当前执行 `bot_<ULID>` |
| `ELLO_DISPATCH_ID` | Swarm 派发标识 | 仅 Swarm 派发任务时注入 `sdsp_<ULID>`（用于 Fencing 校验） |
| `TRACEPARENT` | W3C 追踪 | 当前 Span 的 W3C `traceparent`，把子进程回呼串回同一条 Trace |
| `TRACESTATE` | W3C 追踪 | 可选 W3C `tracestate` |

---

## 3. 全部 19 条 `/internal/v1/*` 端点与 5 组原语 CLI 对照表

所有内部接口均挂载在 `/internal/v1` 前缀下，共 **19 条**具体端点（分布在 5 个路由文件中；其中 `/browser/{action}` 为单条通配路由承接 7 个浏览器子命令）：

| 分域 | 内部 HTTP 端点（`/internal/v1` 下） | 对应原语 CLI 命令 | 说明 |
| :--- | :--- | :--- | :--- |
| **记忆 (3)** | `POST /internal/v1/memory/search` | `ello memory search --query '...'` | 按 `bot`/`project`/`personal` 范围检索记忆 |
| | `POST /internal/v1/memory/read` | `ello memory read --topic '...'` | 读取指定主题记忆全文 |
| | `POST /internal/v1/memory/write` | `ello memory write --topic '...' --content '...'` | 带可选 `--expected-revision` 写入或提交记忆候选 |
| **人类决策 (1)** | `POST /internal/v1/ask` | `ello ask --question '...' [--option ...] [--wait]` | 向统一收件箱发起 `choice` 提问；带 `--wait` 时挂起等待并释放并发槽 |
| **浏览器 (1)** | `POST /internal/v1/browser/{action}` | `ello browser tabs\|open\|snapshot\|action\|batch\|close\|handoff-resume` | 7 个子命令复用统一 `{action}` 路由，经 `ExecutionHostRouter` 路由至桌面或无头浏览器 |
| **Swarm (4)** | `POST /internal/v1/swarm/spawn` | `ello swarm spawn ...`（支持 `--stdin-lines` / `--stdin-jsonl`） | 单任务派发或 Unix 管道批量扇出 |
| | `POST /internal/v1/swarm/status` | `ello swarm status` | 查询当前 Swarm 任务与派发快照 |
| | `POST /internal/v1/swarm/reassign` | `ello swarm reassign ...` | 改派任务并轮换 Fencing `active_dispatch_id` |
| | `POST /internal/v1/swarm/complete` | `ello swarm complete ...` | 校验 Fencing Token 后回报任务完成/失败 |
| **邮箱 (4)** | `POST /internal/v1/mail/send` | `ello mail send ...` | 异步投递邮件并唤醒目标 Bot |
| | `POST /internal/v1/mail/ask` | `ello mail ask ...` | 同步对等提问（切 `waiting_for_peer` 释放并发槽） |
| | `POST /internal/v1/mail/inbox` | `ello mail inbox` | 拉取当前 Bot/会话收件箱消息 |
| | `POST /internal/v1/mail/reply` | `ello mail reply --to-msg <id> --body '...'` | 按作用域校验回复指定消息并唤醒挂起中的提问者 |
| **工作项 (6)** | `GET /internal/v1/items`<br>`POST /internal/v1/items`<br>`GET /internal/v1/items/{item_id}`<br>`PATCH /internal/v1/items/{item_id}`<br>`POST /internal/v1/items/{item_id}/comments`<br>`POST /internal/v1/items/{item_id}/links` | **当前尚无 `ello items` 子命令** | 后端 6 条作用域受控工作项接口已就绪（复用 `swarm/guard.py` 校验 `owner_bot_id`/`origin_bot_id`/`swarm_id`），待后续补充 CLI 封装 |

> 注：上述 19 条路由中，前 5 组原语（`memory`、`ask`、`browser`、`swarm`、`mail`，共 13 条路由）均已在 `ello/cli/` 封装为标准子命令；`items_routes.py` 的 6 条工作项接口已就绪，当前尚无 `ello items` CLI 子命令。

---

## 4. 面向 Agent 自纠错的 CLI 错误输出规范

**防什么事故**：大模型调用 CLI 经常把参数名拼错（比如把 `--to-msg` 写成 `--msg-id`）。如果 CLI 只打印一段给人看的 Typer 帮助文本，模型往往会连续试错 3 轮浪费 Token。

`cli/agent_cli.py` 与 `cli/swarm_cli.py` 统一采用防拼错 JSON 契约：
- 默认输出机器可读 JSON（`--json` 默认开启，可用 `--no-json` 切人类文本）；所有入参经 Pydantic `extra="forbid"` 严格校验；
- 任何参数错误、缺环境变量或服务端错误，统一以非零退出码向 stdout 输出结构化 JSON，并附上精准的 `usage_hint` 模板让模型一次改对：

```json
{
  "ok": false,
  "error_code": "INVALID_ARGUMENTS",
  "message": "Missing option '--query'.",
  "usage_hint": "ello memory search --query '<keywords>' [--scope bot|project|personal] [--limit 10] --json"
}
```

### `ELLO_RUN_TOKEN` 签发、`ello ask --wait` 释放槽挂起与终态吊销时序

```mermaid
sequenceDiagram
    participant Sched as "RunScheduler / HarnessRegistryRunner"
    participant Reg as "RunTokenRegistry"
    participant CLI as "子进程 (ello ask --wait)"
    participant Bridge as "Internal Bridge (/internal/v1/ask)"
    participant Inbox as "InboxService"

    Sched->>Reg: "issue(RunTokenScope) -> 256-bit ELLO_RUN_TOKEN"
    Sched->>CLI: "启动子进程并注入 ELLO_BRIDGE_URL + ELLO_RUN_TOKEN + TRACEPARENT"
    CLI->>Bridge: "POST /internal/v1/ask (Bearer ELLO_RUN_TOKEN, wait=true, timeout=300)"
    Bridge->>Reg: "verify(token) [SHA-256 桶 + hmac.compare_digest]"
    Reg-->>Bridge: "返回不可变 RunTokenScope"
    Bridge->>Inbox: "suspend_and_wait(kind='choice') -> 切 waiting_for_user 并释放并发槽"
    Note over Inbox: 用户在 UI 选中某个选项并提交决议
    Inbox-->>Bridge: "唤醒 Future -> 重获并发槽 -> 返回 ChoiceResolution"
    Bridge-->>CLI: "200 {ok: true, selected_option: ...}"
    CLI-->>Sched: "子进程完成任务退出"
    Sched->>Reg: "_WrappedHarnessRunHandle finally: revoke(run_id) 立即吊销令牌"
```
