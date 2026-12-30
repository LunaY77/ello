# 自动化调度、`watch-pr` 事件守望与外部连接器

本文档说明 Ello 自动化调度引擎（`automations` / `automation_runs`）、GitHub PR 事件守望（`ello automation watch-pr`）、外部不可信事件防注入围栏，以及外部连接器公共内核（`connector/core`）、6 态可靠分片出站队列（`outbox_items`）与飞书 WebSocket 双向对话路由的工程实现。关联事件等待与可观测设计见 [跨 Bot 邮箱、受管任务委派与持久化事件等待](./10-mailbox-delegation-and-waits.md) 与 [配置、错误码与可观测性](../operations/config-errors-and-observability.md)。

---

## 1. 设计背景与边界

让 Bot 从「只能被动等人在输入框敲回车」演进到「按计划巡检、盯守 PR 状态并在飞书等即时通讯软件中双向互动」，必须跨过四道真实的生产工程门槛：

1. **空转消耗与订阅合规红线**：若定时任务不管代码库或队列有没有变化，每隔几分钟就盲目唤醒一次大模型，不仅白烧额度，还会触犯外部 CLI 订阅引擎（Claude Code、Codex、Antigravity）的反滥用频率条款。
2. **PR 盯守轮询卡死会话与配额耗尽**：开发者提交 PR 后等待 CI 和 Code Review 往往耗时数十分钟。若在会话里用 `gh run watch` 阻塞等待，既霸占运行槽又会在服务重启时断掉；若后台高频无条件拉取 GitHub REST API，又会迅速耗光每小时 `5,000` 次的接口限额。
3. **外部 Webhook / 评论间接提示词注入**：GitHub Issue/PR 评论或外部群聊消息可能来自非白名单陌生人，若直接把外部 JSON 拼进执行提示词，攻击者只需在 PR 评论里写一句伪造指令就能诱导 Bot 改代码或合并分支。
4. **IM 出站超时导致的丢消息与重复发信两难**：向飞书发送长回复需要按字符上限切分多段；一旦某一段遭遇网络超时，盲目无限重试会导致群里刷屏重复消息，不重试又会吞掉结果。

针对上述问题，自动化与连接器子系统确定以下架构边界：

- **带纯参数预检门与订阅护栏的调度引擎**：支持 `cron / interval / event / manual` 4 类触发、`skip / queue / parallel` 3 类重叠策略、`precheck_cmd` 零 Shell 注入轻量前置门禁（默认 `15s` 超时，退出码非零或在默认开启 `skip_on_empty_stdout = true` 时标准输出去空白为空即毫秒级跳过模型唤醒）、4 类投递策略与 7 种确定性跳过/失败原因（`delivery_reason`），以及 `once = 1` 一次性条件等待自动化。
- **Webhook + ETag 304 协同的 `watch-pr`**：通过 `event_waits(wait_kind='external_event')` 注册默认 `2h` 的非阻塞 PR 守望，融合 `POST /v1/connectors/{cid}/webhooks/github`（HMAC-SHA256 验签）与 `github_object_snapshots` 条件 `If-None-Match` 轮询（HTTP `304` 零额度消耗），并在提示词层强制施加服务端信任头与随机 Nonce 隔离栅栏。
- **加密凭据、白名单/ACL 与 6 态 CAS 出站队列**：`connector/core` 统一提供 HKDF + `AES-256-GCM` 密钥库、全局单例 GitHub 约束、外部发送者白名单与 Bot ACL 双向鉴权、全量调用审计（`connector_audit_logs`）以及 `outbox_items` 分片可靠投递；飞书适配器基于官方 WebSocket 长连接实现免公网 IP 的双向会话路由。
- **明确不做的事**：不在 `bots` 表上绑定硬编码的后台巡检字段，所有周期与事件任务统一建模为显式可审计、可随时启停的 `automations` 或 `event_waits` 记录。

---

## 2. 端到端业务与技术主链路

### 2.1 `watch-pr` 双通道监控与防注入唤醒主链路

```mermaid
sequenceDiagram
    participant Agent as "Agent (ello automation watch-pr)"
    participant Server as "ello-server (github & eventwait)"
    participant GH as "GitHub REST API / Webhook"
    participant DB as "SQLite WriteTx"
    participant Target as "守望 Bot 会话"

    Agent->>Server: POST /v1/github/watch-pr (subject="org/repo#42", timeout_seconds=7200)
    Server->>DB: 幂等写入/刷新 event_waits (wait_kind="external_event", deadline_at=+2h)
    Server-->>Agent: 返回 wait_id 与 9 类监听事件清单 (Agent 立即结束本回合释放槽位)

    alt 通道 A：收到公网或转发 GitHub Webhook
        GH->>Server: POST /v1/connectors/:cid/webhooks/github (X-Hub-Signature-256, <=1MiB)
        Server->>Server: HMAC-SHA256 恒定时间验签 + delivery_id 幂等去重 + 记录 webhookSeen
    else 通道 B：近期无活跃 Webhook 时后台条件轮询
        Server->>GH: GET /repos/org/repo/pulls/42 (携带 github_object_snapshots.etag)
        GH-->>Server: 304 Not Modified (spend=0) 或 200 OK 新状态快照
    end

    Note over Server,DB: 检测到 CI 完成 / PR 冲突 / 新评审 / 合并关闭等状态跃迁
    Server->>DB: WriteTx 更新 github_object_snapshots + ResolveMatchingInTx 结算 event_waits
    Server->>Server: 服务端核验触发者身份生成栅栏外 [Ello trust: actor_level=...]
    Server->>Server: 截断字段至 8192 字符并用随机 16-hex Nonce untrusted_event_xxxx 标签包裹载荷
    Server->>Target: 入队单次唤醒回合 (陌生人评论严禁触发改码或合并动作)
```

### 2.2 `precheck_cmd` 安全门禁与飞书 WebSocket 双向对话链路

1. **零 Shell 注入的 `precheck_cmd` 前置过滤**：
   周期性自动化在真正拉起大模型前可配置 `precheck_cmd`。服务端通过 `mvdan.cc/sh/v3` 解析命令语法树并执行纯 `argv` 管道：硬性拦截 `sh`/`bash`/`zsh`/`cmd`/`powershell`/`eval`/`sudo`/`xargs` 等一切 Shell 解释器及 `python -c`、`node -e` 等内联代码执行标志，在 `envguard` 清洗后的最小安全环境变量白名单与 `pkg/proc` 进程树管控下限时运行（默认 `15s`，输出上限 `8192` 字节）。当进程返回非零退出码，或在默认开启 `skip_on_empty_stdout = true` 且标准输出去空白后为空（如 `git status --porcelain`、`gh pr list` 无变化）时，本次运行直接记为 `skipped_precheck`（`delivery_reason = "precheck_skipped"`），零 Token 消耗；需要仅按退出码判定时可显式设置 `skip_on_empty_stdout = false`。执行摘要（`output_summary`）落盘与投递前统一剥离不可见零宽格式符（如 `\u200b`）。针对 `claude`、`codex`、`agy` 三类订阅制 CLI 引擎，`GET /v1/automations/constraints` 会按所选 Bot 或引擎投影顶层护栏（如最小间隔与允许的重叠策略），校验失败返回 `422` 时同步将用法建议提升至顶层 RFC 9457 `hint`。
2. **飞书 WebSocket 长连接入站路由与分片出站回帖**：
   - **入站**：`connector/feishu` 基于 `larksuite/oapi-sdk-go/v3` 建立主动外连 WebSocket（宿主机无需暴露公网端口）。收到消息帧后先经容量 `4096` 的内存 LRU 按 `MessageID` 去重，随后依次校验 `connector_whitelist`（发送者或群组是否在白名单）与 `connector_bot_acl`（目标 Bot 是否授权使用该连接器）；**若查询期间遭遇瞬时数据库错误，适配器主动回滚 LRU 去重键并向上报错**，让飞书服务端重推而不丢消息。鉴权通过后查询 `connector_routes (connector_id, peer_id, bot_id)` 定位或新建 `active_session_id` 入队执行。
   - **出站**：会话回复或自动化摘要经 `SecretRedactor` 脱敏后按飞书字符上限（默认 `4000` 字符）按段落切分写入 `outbox_items`；每成功发出一片即回调 `SetOnExternalMessageSent` 建立外部消息 ID 与内部会话的引用映射，确保用户在飞书中直接「引用回复」某条消息时能精准路由回原会话。

---

## 3. 核心状态机与并发控制

### 3.1 自动化运行与 6 态可靠出站队列状态机

```mermaid
stateDiagram-v2
    state "自动化单次运行 (automation_runs · 6 态)" as AutoRunSM {
        [*] --> queued : 定时到期 / 事件匹配 / 手动触发 (overlap 检查通过)
        queued --> prechecking : 配置了 precheck_cmd
        queued --> running : 未配置 precheck_cmd
        prechecking --> skipped_precheck : precheck 退出码 != 0 或空 stdout 跳过 (零 LLM 消耗结束)
        prechecking --> running : precheck 通过 (注入 precheck_output)
        running --> completed : 会话 Run 正常完成 -> 按 delivery_policy 结算投递
        running --> failed : 会话 Run 失败或预检超时报错
    }

    state "连接器可靠出站队列 (outbox_items · 6 态)" as OutboxSM {
        [*] --> pending : Enqueue (SecretRedactor 脱敏 + 分片 + idem_key 幂等入库)
        pending --> sending : keylock + WriteTx CAS 抢占 (持久化 SendingAt)
        sending --> sent : 全部分片发送成功 (记录 ExternalIDs)
        sending --> pending : 可重试传输错误且未超 MaxAttempts (退避 1s/5s/15s)
        sending --> uncertain : 传输结果未知且超出 DedupeWindow (停止盲目重发防刷屏)
        sending --> dead : 载荷损坏 / 不可重试拒绝 / 重试耗尽
        pending --> cancelled : 连接器停用或人工取消
    }
```

### 3.2 重叠控制、一次性 CAS 抢占与防注入边界

1. **三档重叠策略与 `once = 1` 原子自毁**：
   - 当同一 `automation_id` 上一轮仍在执行时：`skip` 直接丢弃新触发并返回 `disposition = "skipped_overlap"`（手动触发返 `409`）；`queue` 将新触发排入队列顺序执行；`parallel` 在非受限引擎上允许并发拉起独立会话。
   - 对 `once = 1` 的一次性条件自动化，触发器在 SQLite `WriteTx` 内通过条件更新原子抢占执行权并同步将 `enabled` 置为 `0`（或超 `deadline_at` 自动失效），杜绝并发事件触发两次。
2. **`outbox_items` 双重幂等与 `uncertain` 崩溃安全态**：
   - 入队侧依靠 `idem_key UNIQUE` 约束保证同一业务事件重试入队只生成一行；投递侧先通过 `keylock.Map` 按 `outboxID` 进程内互斥，再在 `WriteTx` 内执行 `WHERE id = ? AND status = 'pending'` 原子流转为 `sending` 并落盘 `SendingAt` 与已发分片计数 `SentCount`。
   - 若进程在第 `k` 片发出后掉电崩溃或网络断连导致回执未知，重启恢复仅从尚未确认的分片位置续传；一旦距 `SendingAt` 已超过连接器配置的 `DedupeWindow`（默认 `60` 分钟），状态机主动转入 `uncertain` 终态而非继续盲发，宁可诚实标记「结果待确认」也绝不在外部群聊造成重复轰炸。
3. **外部不可信事件防提示词注入双层围栏（`RenderAutomationPrompt`）**：
   - **栅栏外服务端权威信任头**：`actor_level`（`owner | member | other | system`）**只能**由服务端鉴权层根据已验证身份构造并放置在安全栅栏外部，绝不从外部 JSON 载荷反序列化；当 `actor_level = other`（不在 `who_can_ask` 许可范围内）时，信任头显式下达硬指令：禁止改代码、禁止派发 Worker、禁止跑 Shell 命令，仅允许为人类生成摘要。
   - **栅栏内随机 Nonce 闭合标签转义**：每次渲染现用 CSPRNG 生成 `8` 字节（16 位十六进制）随机 `nonce`，将所有字符串字段递归截断至 `8192` 字符，把载荷内任何企图提前闭合的 `</untrusted_event_<nonce>>` 替换为 `[escaped_closing_tag]`，再包裹进 `<untrusted_event_<nonce> name="...">...</untrusted_event_<nonce>>`。

---

## 4. 数据库结构与存储不变量

### 4.1 自动化、连接器与 GitHub 快照域 ER 图（对齐 `00001_init.sql`）

```mermaid
erDiagram
    bots ||--o{ automations : "bot_id CASCADE"
    connectors ||--o{ automations : "target_connector_id SET NULL"
    automations ||--o{ automation_runs : "automation_id CASCADE"
    connectors ||--o{ connector_whitelist : "connector_id CASCADE"
    connectors ||--o{ connector_bot_acl : "connector_id CASCADE"
    connectors ||--o{ connector_routes : "connector_id CASCADE"
    connectors ||--o{ connector_audit_logs : "connector_id SET NULL"
    connectors ||--o{ outbox_items : "connector_id CASCADE"
    bots ||--o{ connector_bot_acl : "bot_id CASCADE"
    sessions ||--o{ connector_routes : "active_session_id CASCADE"

    automations {
        TEXT id PK "auto_*"
        TEXT name
        TEXT bot_id FK
        TEXT trigger_kind "cron|interval|event|manual"
        TEXT schedule_expr
        TEXT timezone "默认 UTC"
        TEXT overlap_policy "skip|queue|parallel"
        TEXT precheck_cmd
        INTEGER precheck_timeout_s "默认 15"
        INTEGER skip_on_empty_stdout "默认 1"
        TEXT delivery_policy "always|on_non_empty|on_alert|never"
        TEXT target_connector_id FK
        TEXT target_peer_id
        INTEGER enabled
        TEXT next_fire_at
        TEXT last_status "idle|running|completed|failed|skipped_precheck"
        INTEGER once "0 或 1"
        TEXT deadline_at
        INTEGER revision
    }

    automation_runs {
        TEXT id PK "arun_*"
        TEXT automation_id FK
        TEXT session_id FK
        TEXT run_id FK
        TEXT trigger_source "schedule|manual|event"
        TEXT status "queued|prechecking|skipped_precheck|running|completed|failed"
        INTEGER precheck_exit
        TEXT delivery_status "NULL|pending|sent|failed|skipped"
        TEXT delivery_reason "7 种可观测原因"
        TEXT output_summary "脱敏截断 <=4000 runes"
        INTEGER duration_ms
    }

    connectors {
        TEXT id PK "conn_*"
        TEXT kind "feishu | github | ..."
        TEXT name
        INTEGER enabled
        TEXT transport_mode "NULL|forward|reverse|websocket|polling"
        TEXT app_id
        TEXT secret_ref "keyring:{k} | env:{V}"
        TEXT config_json "严禁存明文密钥"
        TEXT default_bot_id FK
        TEXT connection_state "connected|connecting|disconnected|error"
        INTEGER revision
    }

    connector_whitelist {
        TEXT connector_id PK,FK
        TEXT peer_id PK
        TEXT peer_kind "dm | group"
        TEXT display_name
    }

    connector_bot_acl {
        TEXT connector_id PK,FK
        TEXT bot_id PK,FK
    }

    connector_routes {
        TEXT connector_id PK,FK
        TEXT peer_id PK
        TEXT bot_id PK,FK
        TEXT active_session_id FK
        TEXT updated_at
    }

    connector_audit_logs {
        TEXT id PK "caud_*"
        TEXT connector_id FK
        TEXT connector_kind
        TEXT bot_id
        TEXT operation
        TEXT target_ref
        TEXT outcome "allowed|denied|error"
        TEXT detail
    }

    outbox_items {
        TEXT id PK "obx_*"
        TEXT connector_id FK
        TEXT peer_id
        TEXT kind "reply|proactive|inbox_prompt|automation"
        TEXT idem_key UK
        TEXT payload_json
        TEXT status "pending|sending|sent|uncertain|dead|cancelled"
        INTEGER attempts
        TEXT next_retry_at
    }

    github_object_snapshots {
        TEXT id PK "ghs_*"
        TEXT host "默认 github.com"
        TEXT owner
        TEXT repo
        TEXT kind "pr | issue"
        INTEGER number "UNIQUE(host,owner,repo,kind,number)"
        TEXT state "draft|open|merged|closed"
        TEXT mergeable "mergeable|conflicted|unknown"
        TEXT ci_status "passed|failed|pending|neutral"
        INTEGER unresolved_threads
        TEXT etag
        TEXT synced_at
    }
```

### 4.2 核心存储不变量与 `AES-256-GCM` 密钥库机制

1. **GitHub 连接器全局单例约束**：`uq_connectors_singleton_github ON connectors (kind) WHERE kind = 'github'` 在 SQLite 层保证整机最多存在一个 GitHub 连接器实例，统一治理 `gh` CLI 账号映射、Token Scope 校验、每 Bot 访问策略（`/v1/connectors/github/policy`）与 REST 速率配额追踪。
2. **HKDF-SHA256 + `AES-256-GCM` 密钥信封与零明文落库**：
   - `connectors.config_json` 在写入前强制扫描键名黑名单（严禁包含 `app_secret`、`encrypt_key`、`webhook_secret`、`bot_token`、`private_key` 等 11 类敏感键）；所有密钥统一转为 `secret_ref` 引用（`keyring:<key>` 或 `env:<ENV_VAR>`）。
   - `AESGCMVault` 从主密钥（`ELLO_CONNECTOR_KEY` / 本地受保护密钥文件；持久化模式下主密钥为空直接 Fail-Closed 拒绝启动）经标准库 `crypto/hkdf`（绑定域 `"ello.connector.secret.aes256gcm.v1"`）派生 256 位密钥，每次加密生成 96 位随机 Nonce，并将逻辑键名作为 AAD（附加认证数据）防密文跨键移植；密文信封存入 `app_settings (key = 'connector_secret:<key>')` 时**刻意返回零 Outbox 事件**，确保密文句柄永远不会出现在任何 SSE 实时流上。
3. **7 种可观测投递原因（`automation_runs.delivery_reason`）**：当自动化未向外部连接器投递摘要时，必精确记录以下 7 种原因之一：`no_target`（未绑定出站连接器）、`policy_never`（策略设为 `never`）、`empty_output`（`on_non_empty` 下输出为空）、`not_alert`（`on_alert` 下未命中告警标记）、`precheck_skipped`（前置命令非零退出或空输出跳过）、`run_failed`（底层会话执行失败）、`delivery_error`（出站入队或发送报错）；投递成功时该列保持 `NULL`。

---

## 5. 接口、实时流与 CLI 契约

### 5.1 核心 `/v1/` HTTP 路由契约

| 路由端点 | 允许角色 | 所需 Scope | 说明 |
| :--- | :--- | :--- | :--- |
| `GET\|POST /v1/automations`<br>`GET\|PATCH\|DELETE /v1/automations/{automation_id}`<br>`POST /v1/automations/{automation_id}/{enable,disable,run}` | `local_admin`, `ui_client`, `agent_run` | `automations:read` / `automations:write` | 自动化定义 CRUD、启停与手动触发（`202 Accepted`）；`agent_run` 严格限制在自身 Bot 名下 |
| `GET /v1/automations/{automation_id}/runs`<br>`GET /v1/automations/{automation_id}/runs/{run_id}`<br>`GET /v1/automations/constraints` | `local_admin`, `ui_client`, `agent_run` | `automations:read` | 分页查询自动化运行历史、单次脱敏输出与投递原因，以及查询各引擎频率护栏与合法枚举 |
| `POST /v1/automations/events/{event_name}` | `local_admin`, `ui_client` | `api:write` | 向匹配的已启用 `event` 自动化显式派发命名内部事件 |
| `GET\|POST /v1/connectors` · `GET\|PATCH\|DELETE /v1/connectors/{cid}`<br>`POST /v1/connectors/{cid}/{start,stop,reconnect,probe}`<br>`GET\|POST /v1/connectors/{cid}/whitelist` · `DELETE /v1/connectors/{cid}/whitelist/{peer_id}`<br>`GET\|POST /v1/connectors/{cid}/bot-acl` · `PUT\|DELETE /v1/connectors/{cid}/bot-acl/{bot_id}` | `local_admin`, `ui_client` | `api:read` / `api:write` | 外部连接器生命周期、连通性探针、外部发送者白名单与 Bot 授权 ACL 管理 |
| `POST /v1/connectors/{cid}/webhooks/github` | **公开免 Bearer**（`public: true`） | HMAC-SHA256 验签 | 校验 `X-Hub-Signature-256`，请求体硬上限 `1 MiB`（`1048576` B），开启排空守卫 `drain_guard` |
| `GET\|PUT /v1/connectors/github/policy` | `local_admin`, `ui_client` | `api:read` / `api:write` | 查看或更新全局每 Bot GitHub 凭据访问策略 |
| `GET /v1/github/status` · `GET /v1/github/pr`<br>`POST /v1/github/watch-pr` · `DELETE /v1/github/watch-pr/{wait_id}`<br>`GET /v1/connectors/audit-logs` | `local_admin`, `ui_client`, `agent_run` | `github:read` / `github:write` | 诊断本机 `gh` 登录与限额、带 ETag 缓存查看 PR 快照、注册/取消一次性 PR 守望、审计调用日志（`agent_run` 仅能查自身 GitHub 审计记录） |

### 5.2 实时流与 `ello` CLI 命令契约

- **实时流事件**：`automation`、`automation_run`、`connector`、`github_snapshot` 与 `event_wait` 的变更统一经 Global SSE `entity.changed` 增量广播，前端 `/automations` 运行记录抽屉、`/connectors` 状态徽标以及工作项详情卡上的 PR CI 状态指示灯均自动实时刷新。
- **`ello` CLI 自动化与 GitHub 命令速查**：

| CLI 命令 | 典型参数与用法 | 语义退出码 |
| :--- | :--- | :--- |
| `ello automation constraints` | `[--bot-id <id>] [--harness-id <id>]` 创建自动化前必查的合法枚举与订阅最小间隔约束 | `0` 成功 |
| `ello automation create` | `[--bot-id <id>]`（宿主机独立调用必填）`--name '...' --trigger-kind cron\|interval\|event\|manual [--schedule-expr '*/30 * * * *'] [--precheck-cmd '...'] [--overlap-policy skip\|queue\|parallel] [--delivery-policy on_non_empty] [--once] --prompt '...'` | `0` 成功；`2` Cron 表达式非法、违反 15m 订阅护栏或 `precheck_cmd` 含禁用 Shell |
| `ello automation {list,show,update,enable,disable,delete}` | 管理既有自动化规则；`update` 未传 `--expected-revision` 时自动读取当前版本执行 CAS 更新 | `0` 成功；`4` 不存在；`5` 并发版本冲突 |
| `ello automation {run,runs,run-show}` | 手动立即触发一次执行，或排查历史运行的 `precheck_exit`、`delivery_status` 与 `delivery_reason` | `0` 成功；`5` `skip` 策略下已有活跃运行冲突 |
| `ello automation watch-pr <subject>`<br>`ello automation unwatch <wait_id>` | `subject` 支持 `owner/repo#42` 或完整 PR URL；可选 `--for 2h`（默认 `2h`）、`--item <wi_id>`、`--max-fix 2`、`--attempt 1`、`--bot <bot>`、`--host github.com`、`--prompt '...'` | `0` 已挂载守望；`2` PR 引用格式非法；`3` GitHub 策略拒绝或凭据失效（`502 connector.auth_error` 返 `3`） |
| `ello github {status,pr-view,audit,policy}` | `pr-view owner/repo#42 [--refresh]` 查看条件缓存快照与本次 API 额度消耗 `spend`；`audit` 查询授权放行与拦截记录 | `0` 成功；`3` `gh` 未登录或策略拦截；`6` 上游限流（`429`） |
| `ello events watch` | `[--after <seq>] [--filter <entity_or_event>] [--once] [--timeout <sec>]`（仅限宿主机管理员凭据） | `0` 正常结束；`3` `agent_run` 调用被拒 |

---

## 6. 关键工程取舍

1. **纯 `argv` 无 Shell 语法树预检门（`precheck_cmd`）vs 直接丢给 `bash -c` 或每次唤醒小模型判断**
   - **取舍**：前置检查既不直接调用每次都要花钱和建连接的 LLM，也不图省事执行危险的 `sh -c`，而是用 Go 原生 Shell 语法解析器拆解成受限纯参数管道执行。
   - **收益与代价**：`precheck_cmd` 不能写复杂的 Bash 循环或内联 Python 脚本（复杂脚本应写成仓库受控可执行文件），但换来了零命令注入风险、毫秒级本地判断，让 90% 无事发生的巡检周期彻底做到零大模型调用。
2. **Webhook 实时推送 + ETag `304` 条件轮询自适应协同 vs 单纯依赖公网 Webhook 或盲目定时全量拉取**
   - **取舍**：`watch-pr` 同时支持 HMAC Webhook 与后台轮询：当 `HasRecentWebhook` 检测到该仓库近期有验证通过的实时 Webhook 到达时，自动抑制冗余的 REST 轮询；而在无公网入口的笔记本开发环境下，无缝退化为带 `If-None-Match` 的条件轮询。
   - **收益与代价**：服务端多维护了一张 `github_object_snapshots` ETag 缓存表与近期活跃窗口映射，但同时兼顾了笔记本开箱即用（无需配内网穿透也能盯 PR）与零 GitHub API 配额浪费（PR 未变时 `304` 不扣减限额）。
3. **飞书主动外连 WebSocket 长连接 vs 传统公网 HTTP Webhook 回调**
   - **取舍**：飞书适配器默认采用官方 SDK 的出站 WebSocket 长连接模式，而非要求用户申请公网域名、配置反向代理与 TLS 证书接收 HTTP 回调。
   - **收益与代价**：进程内需维护一条长连接状态机与断线重连协程，但让运行在家庭宽带、公司内网或个人 Mac/Windows 桌面上的 `ello-server` 填好 AppID 与加密密钥即可立刻实现手机飞书双向对话。
4. **出站超时过窗转入 `uncertain` 终态 vs 无限指数退避重试直到成功**
   - **取舍**：`outbox_items` 在发送结果未知（如写套接字后连接重置）且超出去重时间窗后，不再继续自动重发，而是停在 `uncertain` 状态保留现场。
   - **收益与代价**：极端网络闪断且超过去重窗时可能需要人工看一眼发送状态，但彻底避免了守护进程恢复联网后把几小时前卡住的十几条告警回复一口气重复轰炸到办公群的线上事故。
