# 外部渠道连接器（Connectors）

> **Agent 速查卡**
> - **源码入口**：`python/packages/ello/src/ello/services/connectors/`（`protocol.py`、`manager.py`、`router.py`、`approval_handler.py`、`outbox.py`、`secrets.py`、`adapters/feishu/`）与 `api/v1/connectors.py`
> - **关键数据表 / API**：`connectors`、`connector_whitelist`、`connector_bot_acl`、`connector_routes`、`outbox_items`；公开 CRUD 与白名单/ACL 契约见 `docs/openapi.json`（`/v1/connectors/*`）
> - **不可违反的边界**：核心控制面零平台硬编码，统一按 `(connector_id, peer_id)` 泛化建模；SQLite `config_json` 严禁落盘明文密钥（仅存 `env:<VAR>` 或 `keyring:<key>` 句柄，禁止再用已废弃的 `config.toml [connectors.feishu]` 写死密钥）；平台专属逻辑严格隔离在 `adapters/<kind>/`
> - **核心验证命令**：`cd python && uv run pytest tests/unit/services/connectors/ -q`

---

## 1. 插件化架构与凭据边界（Secret-Ref）

**防什么事故**：如果把飞书/Slack/QQ 的 `app_secret` 明文写进 SQLite 或 `config.toml`，一次数据库备份或配置分享就会导致 IM 机器人被盗号；如果把具体平台字段写死进核心路由表，每加一个新渠道都要改库表和核心服务。

- **插件化注册表（`AdapterRegistry` + `ConnectorManager`）**：核心层只依赖 `ConnectorAdapter` 协议与泛化模型 `InboundMessage` / `OutboundPayload`；支持 4 种传输模式（`forward`/`reverse`/`websocket`/`polling`）与 4 种连接态（`connected`/`connecting`/`disconnected`/`error`），停机时按 `SUBSYSTEM_ORDER_CONNECTORS = 10` 最先断开外部入站。
- **Secret-Ref 凭据边界（`secrets.py`）**：
  - `connectors.secret_ref` 只接受 `keyring:<key>` 或 `env:<ENV_VAR>`；向 `config_json` 传入任何敏感键名（`app_secret`、`client_secret`、`encrypt_key`、`signing_secret`、`verification_token`、`access_token`、`bot_token`、`secret`、`password`、`private_key`）会被 `assert_config_has_no_plaintext_secrets()` 拒绝。
  - `OsKeyringVaultBackend` 使用独立服务名 `ello.connectors` 异步访问系统 Keyring，绝不读取外部 CLI 凭据；无 Keyring 环境可注入 `InMemoryVaultBackend` 或改用 `env:<VAR>`。

### 通过 `POST /v1/connectors` 配置飞书连接器（取代废弃的 `config.toml` 静态段）

创建连接器时，`app_secret`（写入系统 Keyring 自动转为 `keyring:<key>`）与 `secret_ref`（直接引用 `env:<VAR>` 或已有 Keyring 键）**二选一互斥**，响应体永远只回显 `secret_ref` 来源状态，绝不回显明文：

```json
POST /v1/connectors
{
  "kind": "feishu",
  "name": "研发值班飞书机器人",
  "enabled": true,
  "transport_mode": "websocket",
  "app_id": "cli_a1b2c3d4e5f6",
  "secret_ref": "env:LARK_APP_SECRET",
  "default_bot_id": "bot_01J...",
  "auto_start": true,
  "config": {
    "chunk_chars": 4000,
    "dedupe_window_minutes": 60,
    "reaction_emoji": "EYES",
    "reconnect_backoff_sec": 5.0
  }
}
```

---

## 2. 入站安全管线：`ChannelRouter` 与 IM 内审批回执

所有外部渠道消息汇总到 `ChannelRouter.handle_inbound()`（`services/connectors/router.py`），严格按 7 步执行：

1. **防提权拦截**：`assert_no_permission_escalation()` 禁止外部消息元数据私自提升会话权限模式。
2. **启用与白名单检查**：连接器停用丢弃（`dropped_disabled`）；不在 `connector_whitelist` 中的 `(connector_id, peer_id)` 直接拦截（`dropped_not_whitelisted`）。
3. **收件箱审批回执优先识别（`approval_handler.py`）**：当用户在飞书等 IM 内直接回复同意/拒绝审批卡片时，先校验该联系人是否有权操作对应 Bot 的待办；若当前存在多条待审批且回复未指明条目导致歧义，返回 **`inbox_ambiguous`** 并自动下发消歧提示，绝不盲目批准错误条目。
4. **斜杠指令与 `@<handle>` 路由**：支持 `/bot @<handle>` 切换默认对话 Bot（LRU 上限 `4096`）、`/new [@<handle>]` 重置会话、以及正文前缀 `@<handle>` 临时指定 Bot。
5. **Bot ACL 与 `who_can_ask` 合规校验**：校验 `connector_bot_acl`、Bot 的 `who_can_ask`（`owner_only`/`whitelist`/`any_connector_peer`）以及个人订阅制 CLI 合规限制。
6. **路由映射与会话触发**：经 `connector_routes` 定位或新建会话，交给 `RunScheduler`（`trigger_kind = "connector"`）异步执行。

---

## 3. 可靠出站与重试：`ConnectorOutbox`

**防什么事故**：直接把模型回复调平台 HTTP API 发出去，一旦遇到网络抖动、限流或 4000 字超长截断，消息就会直接丢失或者重试时发两遍刷屏。

`ConnectorOutbox`（`services/connectors/outbox.py`）把所有外发消息落盘到 `outbox_items`：
- **脱敏 + 按段落分片 + 断点续发**：入队前经 `SecretRedactor` 脱敏，按适配器 `chunk_limit`（默认 `4000` 字符）通过 `split_paragraphs()` 切分并以 `idem_key` 去重；记录 `sent_count` 与 `external_ids`，重试时从失败分片继续发，不重复发送已成功分片。
- **退避策略与单轮限额（`core/settings.py` `[outbox]`）**：默认退避阶梯 **`backoff_seconds = (10, 60, 600, 3600)`**（秒），最大重试 **`max_attempts = 5`**，单次 Run 最多触发 **`max_sends_per_run = 5`** 条主动外发防死循环刷屏。
- **失败兜底进 Inbox**：进入 `uncertain`（超时/结果未知）或 `dead`（耗尽重试）时，自动创建一条 `inbox_items(kind="fail")` 告警并广播 SSE，做到绝不静默丢消息。

```mermaid
sequenceDiagram
    participant IM as "外部渠道 (如 Feishu 长连接)"
    participant Adapter as "薄适配器 (adapters/feishu)"
    participant Router as "ChannelRouter"
    participant Sched as "RunScheduler / Bot"
    participant Outbox as "ConnectorOutbox (outbox_items)"
    participant Inbox as "InboxService (inbox_items)"

    IM->>Adapter: "推送平台消息帧"
    Adapter->>Adapter: "去重窗口检查 -> 归一化 InboundMessage(connector_id, peer_id)"
    Adapter->>Router: "handle_inbound(message) [先落库再向平台 ACK]"
    Router->>Router: "防提权 -> 白名单 -> 审批回执(防 inbox_ambiguous) / @handle / Bot ACL"

    alt 校验通过
        Router->>Sched: "路由至目标 Session 触发 Run (trigger=connector)"
        Sched-->>Outbox: "enqueue(idem_key, text) -> 脱敏 + 段落分片落盘 pending"
        Outbox->>Adapter: "send(OutboundPayload part 1..N)"
        alt 投递成功
            Adapter-->>Outbox: "DeliveryReceipt(external_message_id)"
            Outbox->>Outbox: "更新状态为 sent"
        else 超时或失败
            Adapter-->>Outbox: "DeliveryError / Timeout"
            Outbox->>Outbox: "按 (10, 60, 600, 3600)s 退避重试 (上限 5 次) -> uncertain / dead"
            Outbox->>Inbox: "自动建 kind='fail' 告警待办并广播 SSE"
        end
    else 未过白名单 / ACL 拒绝
        Router-->>Adapter: "返回 dropped_not_whitelisted / rejected_bot_acl"
    end
```

---

## 4. 飞书薄适配器与实战避坑经验（`adapters/feishu/`）

飞书参考实现严格隔离在 `services/connectors/adapters/feishu/`（`adapter.py`、`client.py`、`socket.py`），总结出 5 条所有渠道通用的实战避坑经验：

1. **先落库再向平台 ACK**：收到长连接帧后必须先完成入站去重与消息/路由落盘再向平台确认，避免刚 ACK 完进程崩溃导致消息永久丢失；去重窗口默认 `dedupe_window_minutes = 60` 拦截平台重推。
2. **富文本 `post` 降级与规范提取**：飞书富文本 `post` 含多语言键、`a`/`at`/`emotion`/`hr` 节点，由 `_extract_post_text()` 统一扁平化为纯文本 + `@name`；出站超长或富文本发送失败时降级为分段纯 `text` 投递，避免整条消息被平台拒收。
3. **平台错误码分流**：区分“Token 过期/限流/5xx”（可重试退避）与“权限不足/群已解散/参数非法”（不可重试直接转 `dead` 进 Inbox 告警），防止无效死循环重试把配额打满。
4. **子进程与凭据隔离**：适配器运行时通过 `SecretStore.resolve(secret_ref)` 动态拿密钥刷新 tenant token，绝不把 `LARK_APP_SECRET` 写进数据库或暴露给下游 PTY/Harness 子进程。
5. **重连退避与表情回执**：长连接断线按 `reconnect_backoff_sec`（默认 `5.0s`）退避重连；入站可选自动加 `reaction_emoji`（默认 `EYES`）给用户即时“已收到”反馈。

---

## 5. 实战：接入新渠道适配器 5 步指南

1. **建独立隔离目录**：新建 `python/packages/ello/src/ello/services/connectors/adapters/<kind>/`（`__init__.py`、`adapter.py`、`client.py`），禁止向 `services/connectors/` 核心文件引入任何平台专属字段。
2. **定义非敏感扩展配置模型**：用 `BaseModel(ConfigDict(frozen=True, extra="ignore"))` 描述非敏感配置（如 `chunk_chars`、`base_url`），严禁把密钥字段放进 `config`。
3. **实现 `ConnectorAdapter` 核心方法**：
   - `start(ctx: ConnectorContext) -> None` / `stop() -> None`：维护长连接/轮询/Webhook 生命周期，收到平台消息归一化为 `InboundMessage(connector_id, peer_id, peer_kind, message_id, text, reply_to_id, attachments, metadata)` 后提交 `ctx.inbound_sink`；
   - `send(peer_id: str, payload: OutboundPayload) -> DeliveryReceipt`：读取 `payload.text` / `reply_to` / `idem_key` / `part_index` / `part_total`，通过 `ctx.secrets.resolve(ctx.config.secret_ref)` 拿密钥完成发送并返回 `DeliveryReceipt(external_message_id=...)`；
   - `health() -> AdapterHealth` / `probe() -> AdapterProbeResult`：返回连接态与连通性探测结果。
4. **注册到 `AdapterRegistry`**：在 `adapters/__init__.py` 的 `register_builtin_adapters()` 注册工厂函数。
5. **补齐隔离与契约单测**：在 `python/tests/unit/services/connectors/` 新增适配器离线单测，并确认 `test_no_feishu_hardcoding.py` 架构守卫通过。
