# 外部渠道连接器（Connectors & GitHub Integration）

> **Agent 速查卡**
> - **源码入口**：`server/biz/service/connector/`（`manager*.go`、`registry.go`、`acl_whitelist.go`、`compliance.go`、`outbox*.go`、`secret_store.go`、`secret_vault.go`、`feishu_*.go`、`github_*.go`）
> - **关键数据表 / API**：`connectors`、`connector_whitelist`、`connector_bot_acl`、`connector_routes`、`outbox_items`、`github_object_snapshots`；公开接口见 `docs/openapi.json`（`/v1/connectors/*`），内部桥接见 `/internal/v1/github/*`
> - **不可违反的边界**：核心路由层零平台硬编码，按 `(connector_id, peer_id)` 泛化建模；数据库 `config_json` 严禁存明文密钥（仅存 `env:<VAR>` 或 `keyring:<key>` 句柄，由 `secret_store.go` 校验拦截）；入站遵循先落库再向平台确认，外发经 `outbox_items` 幂等分段投递并在结果未知时转入 `uncertain` 暂停自动重试
> - **核心验证命令**：`cd server && CGO_ENABLED=0 go test -count=1 ./biz/service/connector/...`

---

## 1. 插件化注册表与 Secret-Ref 凭据边界

`server/biz/service/connector/` 将连接器生命周期管理（`manager.go`、`lifecycle.go`、`registry.go`）与平台适配器彻底解耦：

- **统一泛化接口**：支持多种传输形态（长连接 WebSocket、Webhook 推送、轮询等），所有入站事件归一化为统一结构交由路由与 ACL 引擎处理；停机时优先停止外部入站，避免排水期间继续灌入新任务。
- **零明文密钥入库（`secret_store.go`、`secret_vault.go`）**：
  - `connectors.secret_ref` 只允许 `env:<ENV_VAR>`（环境变量引用）或 `keyring:<key>`（系统密钥库句柄）；
  - `config_json` 中若出现 `app_secret`、`client_secret`、`encrypt_key`、`signing_secret`、`verification_token`、`access_token`、`bot_token`、`webhook_secret`、`secret`、`password`、`private_key` 等敏感键名，写入阶段直接拒绝；
  - 对外 API 响应永远只回显 `secret_ref` 的来源分类（`env` / `keyring` / `none`），绝不返回密钥原文。

### 创建连接器示例

```json
POST /v1/connectors
{
  "kind": "feishu",
  "name": "研发值班飞书机器人",
  "enabled": true,
  "transport_mode": "websocket",
  "app_id": "cli_a1b2c3d4e5f6",
  "secret_ref": "env:ELLO_FEISHU_APP_SECRET",
  "default_bot_id": "bot_01J...",
  "config": {
    "chunk_chars": 4000,
    "dedupe_window_minutes": 60
  }
}
```

---

## 2. 入站安全管线：白名单、Bot ACL 与合规校验

外部渠道消息进入控制面后，依次通过 `acl_whitelist.go` 与 `compliance.go` 校验：

1. **连接器开关与防提权**：停用的连接器直接忽略入站；禁止外部消息元数据私自提升目标会话权限模式。
2. **联系人白名单（`connector_whitelist`）**：不在白名单内的 `(connector_id, peer_id)` 立即拦截，防止陌生人触发本机 Agent 执行。
3. **审批回执优先识别**：当用户在 IM 中直接回复审批卡片同意/拒绝时，先核对联系人对目标 Bot 的操作权限；若存在多条挂起待办且回复未指明条目导致歧义，返回消歧提示，绝不误批。
4. **Bot 级 ACL 与 `who_can_ask`（`connector_bot_acl`）**：结合 Bot 的 `who_can_ask` 配置与订阅制外部 CLI 合规策略校验是否允许唤醒目标 Bot。
5. **会话路由映射（`connector_routes`）**：定位或创建对应会话，提交调度器以 `connector` 触发源异步执行。

---

## 3. 可靠外发队列：`outbox_items` 与 `uncertain` 保护

外发消息全部先经 `SecretRedactor` 脱敏、按平台单条字符上限切分并持久化至 `outbox_items`（`outbox.go`、`outbox_types.go`），再逐片投递：

- **幂等键与断点续发**：每条外发记录绑定唯一幂等键与已发送分片计数；网络波动重试时从失败分片继续投递，不会重复发出已成功分片。
- **指数退避与单轮限额**：遇限流或临时 5xx 按退避阶梯重试；限制单次 Run 主动外发上限，防死循环刷屏。
- **`uncertain` / `dead` 告警兜底**：若发送超时导致无法确认平台是否已收到（`uncertain`），或耗尽重试次数（`dead`），立即停止自动重发并创建 `inbox_items(kind="fail")` 待办通知人工裁定，兼顾“不丢消息”与“不重复发送”。

```mermaid
sequenceDiagram
    participant IM as "外部渠道 (飞书长连接 / GitHub Webhook)"
    participant Adapter as "平台适配器 (feishu_* / github_*)"
    participant Guard as "ACL & 白名单 & 合规校验"
    participant Sched as "Session Scheduler"
    participant Outbox as "Outbox (outbox_items)"
    participant Inbox as "InboxService (inbox_items)"

    IM->>Adapter: "推送入站事件"
    Adapter->>Guard: "先去重与落库，再向平台 ACK"
    Guard->>Guard: "防提权 -> connector_whitelist -> connector_bot_acl"
    alt 校验通过
        Guard->>Sched: "经 connector_routes 路由并触发 Run"
        Sched-->>Outbox: "脱敏 + 分段落盘 pending"
        Outbox->>Adapter: "按分片顺序发送"
        alt 发送成功
            Adapter-->>Outbox: "记录外部消息 ID -> sent"
        else 结果未知 / 耗尽重试
            Adapter-->>Outbox: "标记 uncertain 或 dead (停止自动重发)"
            Outbox->>Inbox: "创建 fail 告警待办并广播 SSE"
        end
    else 拦截拒绝
        Guard-->>Adapter: "记录拒绝原因并丢弃"
    end
```

---

## 4. 内置平台适配器

### 4.1 飞书长连接适配器（`feishu_adapter.go`、`feishu_client.go`、`feishu_frame.go`）

基于官方 `github.com/larksuite/oapi-sdk-go/v3`：
- 支持长连接接入，无需暴露公网回调端口；
- 收到消息帧先完成去重与路由落盘再向平台确认，防止刚确认进程崩溃丢消息；
- 规范提取富文本内容并在超长时自动按段落降级为纯文本分片；
- 区分临时错误（Token 过期 / 限流 / 5xx，允许退避重试）与永久错误（权限不足 / 群已解散，直接转 `dead` 进 Inbox）。

### 4.2 GitHub 集成与 PR 监控（`github_*.go`）

`server/biz/service/connector/github_*.go` 提供面向开发工作流的原生 GitHub 能力：
- **认证与速率控制（`github_auth.go`、`github_ratelimit.go`、`github_cli_guard.go`）**：安全解析本机授权状态并内置速率保护；
- **Webhook 验签与快照缓存（`github_webhook.go`、`github_snapshot.go`）**：校验 Webhook 签名，将 PR/Issue 状态快照持久化至 `github_object_snapshots`；
- **事件驱动 PR 监视（`github_watch.go`）**：配合 `once_waits` 与内部桥接接口（`/internal/v1/github/watch-pr`、`ello github watch-pr`），支持一次性监听 PR 的 CI 完成、评审评论或合并冲突事件。
