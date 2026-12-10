# 外部渠道连接器（Connectors）

- **源码入口**：`python/packages/ello/src/ello/services/connectors/`（`protocol.py`、`manager.py`、`router.py`、`outbox.py`、`secrets.py`、`adapters/feishu/`）
- **权威契约**：公开接口与 DTO 定义以 `docs/openapi.json`（`/v1/connectors/*`）为准；持久化表模型以 `ello/models/connector.py`（5 张表）为准
- **不可违反的边界**：核心控制面与路由层零平台硬编码，全部按 `(connector_id, peer_id)` 泛化建模；SQLite `connectors.config_json` 严禁落盘明文密钥，只存 `env:<VAR>` 或 `keyring:<key>` 句柄；具体平台（如飞书）严格隔离在 `services/connectors/adapters/<kind>/` 薄适配器内
- **相关文档**：[服务端控制面](./control-plane.md)、[多 Bot 协作、Swarm 与工作流](./bots-swarm-and-workflows.md)、[权限引擎与统一收件箱](./permissions-and-inbox.md)、[配置、错误码与可观测性](../operations/config-errors-and-observability.md)
- **验证命令**：`cd python && uv run pytest tests/integration/test_control_plane_assembly.py -q`

---

## 1. 插件化架构：`AdapterRegistry` 与 `ConnectorManager`

外部渠道模块彻底按插件化协议设计，核心层不认识任何具体 IM 平台：

- **统一协议与注册表（`protocol.py`）**：
  - 所有渠道实现 `ConnectorAdapter` 协议，统一收发泛化模型 `InboundMessage`（以 `(connector_id, peer_id)` 和 `peer_kind: dm | group` 标识对方）与 `OutboundPayload`。
  - `AdapterRegistry` 按 `kind`（例如 `"feishu"`）动态注册适配器工厂，支持 `register_builtin_adapters()` 自动装配；查询未注册类型抛 `ConnectorAdapterNotFoundError`。
- **统一生命周期治理（`ConnectorManager` + `ConnectorRuntimeSupervisor`）**：
  - 负责连接器 CRUD、运行期热启停/重连、健康探测与 `LifespanCoordinator` 停机接入（停机优先级 `SUBSYSTEM_ORDER_CONNECTORS = 10`，最先停止外部入站）。
  - 支持 4 种传输模式（`forward`、`reverse`、`websocket`、`polling`）与 4 种连接态（`connected`、`connecting`、`disconnected`、`error`）。
  - 持久化由 5 张表支撑：`connectors`、`connector_whitelist`、`connector_bot_acl`、`connector_routes`、`outbox_items`。

---

## 2. 凭据安全边界：`OsKeyringVaultBackend` 与 Secret-Ref

为了防止数据库备份或日志泄露 IM 应用密钥，连接器强制实行 **Secret-Ref 边界**（`services/connectors/secrets.py`）：

- **SQLite 只存引用句柄**：`connectors.secret_ref` 仅接受两种格式——`keyring:<key>` 或 `env:<ENV_VAR>`；向 `config_json` 写入任何敏感键名（`app_secret`、`client_secret`、`encrypt_key`、`signing_secret`、`verification_token`、`access_token`、`bot_token`、`secret`、`password`、`private_key`）会被 `assert_config_has_no_plaintext_secrets()` 直接拒绝。
- **隔离的系统密钥库（`OsKeyringVaultBackend`）**：使用独立服务名 `ello.connectors` 调用系统 Keyring（全部经 `asyncio.to_thread` 异步执行），**绝不读取或复用任何外部 CLI 的系统凭据**；无 OS Keyring 环境或离线测试可注入 `InMemoryVaultBackend` 或改用 `env:<VAR>`。
- **自动注册脱敏**：解析出的运行时明文密钥可同步登记进 `SecretRedactor`，确保后续 SSE、日志与出站文本绝不意外回显凭据。

---

## 3. 入站安全管线：`ChannelRouter`

所有外部渠道收到的消息都汇总到 **`ChannelRouter.handle_inbound()`**（`services/connectors/router.py`），严格按以下顺序做安全校验与分发：

1. **防提权校验（`assert_no_permission_escalation`）**：外部渠道消息元数据绝不允许私自提升会话权限模式。
2. **连接器启用校验**：连接器不存在或 `enabled == false` 直接丢弃（`dropped_disabled`）。
3. **联系人白名单（`connector_whitelist`）**：按 `(connector_id, peer_id)` 检查白名单，未授权联系人直接拦截（`dropped_not_whitelisted`），避免陌生人刷量。
4. **收件箱审批回执优先识别（`InboundApprovalHandler`）**：若消息属于对挂起 `inbox_items` 的快捷审批回复，优先校验权限并走 `InboxService` 决议（返回 `inbox_resolved` 或歧义提示 `inbox_ambiguous`）。
5. **目标 Bot 解析与斜杠指令**：
   - 支持 `/bot @<handle>` 切换默认对话 Bot（进程内 LRU 缓存上限 4096 条）、`/new [@<handle>]` 重置会话；
   - 支持正文前缀 `@<handle>` 临时指定本次目标 Bot，未指定时依次回落到联系人偏好 Bot → 连接器 `default_bot_id`。
6. **Bot 级 ACL 与 `who_can_ask` 合规门禁**：
   - 检查 `connector_bot_acl` 与目标 Bot 的 `who_can_ask` 策略（`owner_only` / `whitelist` / `any_connector_peer`），以及个人订阅制 CLI 合规限制；不满足直接拒绝（`rejected_bot_acl` / `rejected_who_can_ask`）。
7. **路由绑定与会话投递**：通过 `connector_routes` 定位或新建对应会话，交给 `RunScheduler`（`trigger_kind = "connector"`）异步执行。

---

## 4. 可靠出站与重试：`ConnectorOutbox`

所有发往外部渠道的回复、主动通知、审批卡片与工作流推送，均不直接调平台 HTTP API，而是统一落盘到 **`outbox_items`** 表，由 **`ConnectorOutbox`**（`services/connectors/outbox.py`）托管投递：

- **脱敏 + 分片 + 幂等入队**：入队前先经 `SecretRedactor` 脱敏正文与元数据，按适配器的 `chunk_limit`（默认 4000 字符）通过 `split_paragraphs()` 按段落切分，并以 `idem_key` 做幂等去重；发送进度记录在 `sent_count` 与 `external_ids` 中，重试时从断点分片续发，避免重复刷屏。
- **状态机**：`pending -> sending -> sent`，支持取消 `cancelled`；当单次投递超时/结果未知时标为 `uncertain`，超过最大重试次数（`[outbox] max_attempts`，默认 5 次）转入 `dead`。
- **失败自动进统一收件箱**：一旦出站条目进入 `uncertain` 或 `dead`，自动在 `inbox_items` 创建一条 `kind = "fail"` 告警待办并经 `RealtimeHub` 广播，提醒 Owner 处理，做到“不静默丢消息”。

---

## 5. 薄适配器隔离：`adapters/feishu/`

飞书是当前内置的首个参考适配器，代码严格隔离在 **`python/packages/ello/src/ello/services/connectors/adapters/feishu/`**（`adapter.py`、`client.py`、`socket.py`），绝不向核心控制面泄漏任何飞书专属字段：

- **入站长连接（`socket.py`）**：基于飞书长连接事件流接收消息，掉线按 `reconnect_backoff_sec`（默认 5s）指数退避重连；通过 `dedupe_window_minutes`（默认 60 分钟）做消息 ID 去重，防止平台重复推送。
- **帧归一化（`parse_feishu_inbound_frame`）**：把飞书文本、富文本（`post`）、`@` 提及与附件统一翻译成泛化 `InboundMessage`，用 `sender_open_id` 映射到标准 `peer_id`，可选自动加表情回执（默认 `EYES`）。
- **出站客户端（`client.py`）**：通过 `FeishuApiClient` 完成 tenant token 刷新与消息回复，凭证运行时从 `SecretStore.resolve(secret_ref)` 动态获取，不落地明文。

### 外部渠道收发与 Outbox 重试时序

```mermaid
sequenceDiagram
    participant IM as "外部渠道 (如 Feishu 长连接)"
    participant Adapter as "薄适配器 (adapters/feishu)"
    participant Router as "ChannelRouter"
    participant Sched as "RunScheduler / Bot"
    participant Outbox as "ConnectorOutbox (outbox_items)"
    participant Inbox as "InboxService (inbox_items)"

    IM->>Adapter: "推送平台消息帧"
    Adapter->>Adapter: "去重窗口检查 + 归一化为 InboundMessage(connector_id, peer_id)"
    Adapter->>Router: "handle_inbound(message)"
    Router->>Router: "防提权 -> 白名单 -> 审批回执 / @handle / Bot ACL 校验"

    alt 校验通过
        Router->>Sched: "路由至目标 Session 并触发 Run (trigger=connector)"
        Sched-->>Outbox: "enqueue(idem_key, text) -> 脱敏 + 按段落分片落盘 pending"
        Outbox->>Adapter: "send(OutboundPayload part 1..N)"
        alt 投递成功
            Adapter-->>Outbox: "DeliveryReceipt(external_message_id)"
            Outbox->>Outbox: "更新状态为 sent"
        else 网络超时或超最大重试
            Adapter-->>Outbox: "DeliveryError / Timeout"
            Outbox->>Outbox: "按退避计划重试 -> 仍失败转 uncertain / dead"
            Outbox->>Inbox: "自动创建 kind='fail' 告警待办并广播 SSE"
        end
    else 未过白名单或 ACL 拒绝
        Router-->>Adapter: "返回 dropped_not_whitelisted / rejected_bot_acl"
    end
```
