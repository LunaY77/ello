# QQ 连接器

QQ 连接器（`ello/connectors/qq/`）通过标准 OneBot v11 WebSocket 协议将个人 QQ 私聊接入 Ello 服务常驻架构，解耦底层协议端（兼容 `LuckyLilliaBot`、`Lagrange.Core`、`NapCatQQ` 等标准 OneBot v11 实现）。它同时支持**正向 WebSocket 客户端**（默认）与**反向 WebSocket 服务端**两种建连模式，严格只受理白名单个人私聊，不做群聊监听或群发。

## 职责与边界

- **`connectors/qq/__init__.py`**：`register(shell)` 按配置装配 `QQCredentials`、`OneBotClient`、`QQSource` 与 `QQSender`；反向模式下向 `shell.routes` 注册 `WebSocketRoute(config.reverse_path, client.handle_reverse_ws)`；
- **`connectors/qq/client.py`**：`QQCredentials`（环境变量解析与缺失检测）、`OneBotClient`（正向 WS 建连与指数退避重连、反向 WS 鉴权接入、基于 `echo` 的 Action 并发复用、发送节流、流式限额媒体下载与凭据脱敏）；
- **`connectors/qq/parser.py`**：私聊白名单校验、脱敏忽略日志、OneBot 数组段与 CQ 码统一解析、图片/文件下载落盘、单聊合并转发记录递归解包与循环/深度防护；
- **`connectors/qq/source.py`**：`QQSource` 实现 `ConnectorSource`，维护常驻接收循环、三表联查去重、审批批复拦截、`/new` 新开会话、`_carried` 主动消息引用带入与落库后表情回执；
- **`connectors/qq/sender.py`**：`QQSender` 实现 `ConnectorSender`，按 `max_message_chars` 分段发送，支持回复原消息、主动推送与多白名单回复路由。

不负责：

- 外发队列退避调度、免打扰时段顺延与 `uncertain` 人工解决流程（见 [Connector](../connector.md) 与[服务与控制面](../shell.md)）；
- 审批状态机与工具执行器（见[权限门禁与审批流](../permissions.md)）；
- QQ 底层登录态维护（由独立 OneBot v11 协议端进程或 Sidecar 负责）。

## 配置与凭据管理

配置节位于 `$ELLO_HOME/config.toml` 的 `[connectors.qq]`（完整字段见[配置](../config.md#connectorsqqqq-onebot-v11-连接器)）：

```toml
[connectors]
proactive_targets = ["qq", "feishu"]

[connectors.qq]
enabled = true
mode = "forward"                  # "forward"（正向客户端，默认）| "reverse"（反向服务端）
ws_url = "ws://127.0.0.1:3001"    # mode = "forward" 时连接的目标地址
reverse_path = "/onebot/v11/ws"   # mode = "reverse" 时暴露在控制面服务上的 WS 路径
access_token_env = "ELLO_QQ_ACCESS_TOKEN"
owner_qq_ids = ["${ELLO_QQ_OWNER_ID}"]
max_message_chars = 1500
max_file_mb = 30
max_forward_depth = 5
reaction_emoji_id = "124"
dedupe_window_minutes = 30
action_timeout_seconds = 15.0
min_send_interval_ms = 800
```

- **凭据解析**（`QQCredentials`）：从环境变量读取 `access_token_env`，并将 `owner_qq_ids` 中形如 `${VAR}` 的项展开为 5–15 位纯数字 QQ 号。
- **缺失降级而不阻断启动**：任一必需凭据缺失时，`QQCredentials.ready` 为 `False`。`register(shell)` 仍登记连接器，但将 `"qq"` 加入 `shell.outbox.paused`（待发消息保留在外发队列），`QQSource.run()` 挂起不建连，`/v1/health` 返回 `status: "degraded"` 且 `connectors.qq.error = "missing_credentials: ..."`。
- **凭据防泄漏**：`access_token_env` 与 `owner_qq_ids` 引用的环境变量名均注册到 `boundary.py` 的 `SECRET_ENV_FIELDS` 与按值屏蔽集合；连接异常与下载告警日志统一经 `sanitize_qq_text()` 脱敏 `Bearer`、`access_token` 查询参数与令牌字面值。

## 双模式 OneBot v11 WebSocket 传输（`client.py`）

### 正向 WebSocket 客户端（`mode = "forward"`，默认）

1. `OneBotClient.run_forward()` 主动连接 `ws_url`，在握手请求头携带 `Authorization: Bearer <access_token>`（禁用系统代理 `proxy=None`，开启 20s 心跳 ping/pong）。
2. 连接断开或建连失败时，清理挂起中的 `echo` 调用并按指数退避（`1s, 2s, 4s, ..., 60s`）自动重连，`/v1/health` 中 `connectors.qq.error` 上报 `"reconnecting"`；建连成功后重置退避计数并恢复 `connected = true`。

### 反向 WebSocket 服务端（`mode = "reverse"`）

1. `register(shell)` 将 `WebSocketRoute(config.reverse_path, client.handle_reverse_ws)` 登记到 `shell.routes`，由 `create_app()` 挂载到控制面 ASGI 应用（`reverse_path` 强制以 `/` 开头且不占用 `/v1` 命名空间，与控制面 HTTP 鉴权互不冲突）。
2. 握手阶段先用常量时间 `hmac.compare_digest` 校验 `Authorization: Bearer <token>` 或 `?access_token=<token>`；凭据未就绪或校验失败时直接以状态码 `1008` 拒绝建连。
3. 支持文本与二进制 UTF-8 帧；新连接接入时递增连接代数并平稳关闭旧连接，避免旧连接退出时的清理逻辑覆盖新连接状态。首次接入前 `/v1/health` 上报 `error = "waiting_connection"`，断线后上报 `"reconnecting"`。

### 并发安全与防死锁

- WebSocket 读循环在 `_handle_frame()` 中即时按 `echo` 分发 Action 响应，并在入队前即刻过滤非白名单与群消息；入站队列（容量 256）采用非阻塞 `put_nowait`，确保即使消费者在等待 `get_forward_msg` / `get_image` 响应也不会反压阻塞读循环。
- 挂起 Action 数上限为 256，取消或超时后在 `finally` 释放对应 `echo` 槽位。

## 严格私聊白名单与入站流水线（`parser.py` & `source.py`）

### 1. 严格私聊准入

仅受理 `post_type == "message"`、`message_type == "private"` 且 `str(user_id) in credentials.owners` 的事件。所有群聊消息（`message_type == "group"`）与非白名单私聊直接丢弃，并仅以 `user_id` / `group_id` 的 SHA-256 前 12 位哈希记录 `DEBUG` 日志，绝不输出原始 QQ 号、群号或消息正文。

### 2. 去重与媒体/消息段解析

以 `message_id` 联查三张表去重（`events(source='qq', external_id=mid)`、`approvals(answer_mid='qq:<mid>')`、`outbox(idem_key='notice:approval-answer:qq:<mid>')`）。消息体同时兼容 OneBot 数组消息段与 CQ 码字符串：

| 消息段 | 解析行为 |
| --- | --- |
| `text` | 保留正文（CQ 码自动反转义 `&#91;`、`&#93;`、`&amp;`） |
| `reply` | 顶层提取引用消息 ID 写入 `quoted`，用于 `claim_carried_proactive` 关联之前主动发出的消息 |
| `image` | 按 `url`、`base64://` 或 `get_image` 流式下载，受 `MAX_IMAGE_BYTES` 限制并经 `sniff_image_type` 校验魔数后落盘 `workspace/inbox/`；超限记录 `"图片过大未保存"`，非支持格式记录 `"图片格式不支持"` |
| `file` | 按 `url`、`base64://` 或 `get_file` 流式下载，受 `max_file_mb`（默认 30 MB）限制并经 `save_attachment` 安全命名落盘 `workspace/inbox/`（不读取任意本地路径）；超限记录 `"文件过大未保存"` |
| `forward` | 调用 `get_forward_msg`（或直接解析内联 `content`）递归展开单聊中收到的合并转发记录，包裹为 `<forwarded_chat>...</forwarded_chat>`，附带时间与发送者昵称，并递归保存内嵌图片/文件；受 `max_forward_depth`（默认 5）、环路检测与单层最多 100 节点上限保护 |
| `json` / `at` / `face` | 分别提取卡片标题/链接、`@目标`、`[表情:<id>]`；其余段记 `[不支持的消息段 <type>]` |

### 3. 单事务三路分发与落库后回执

在同一个 `Database.uow()` 事务内按顺序分发：

1. **审批批复拦截**：匹配 `(同意|允许|拒绝)(?:\s*[#＃]?(\d+))?[。.!！]?`，以 `via="qq"` 与 `message_id="qq:<mid>"` 调用 `Approvals.answer()`；多条待审批或编号异常时即时写回提示通知。
2. **`/new` 新开会话**：更新 `routes` 表 `channel='qq'` 指向新会话，写入已标 `done` 的 `owner.command`，并入队 `"已开始新会话。"` 通知。
3. **普通私聊消息**：关联 `claim_carried_proactive(sid, quoted, channel="qq")` 后经 `inbox.write("qq", mid, "owner.message", sid, payload)` 入库唤醒 `Worker`。

事务提交后再调用 `set_msg_emoji_like` 添加 `reaction_emoji_id` 表情回执（失败仅记 warning，不阻断处理）。

## 出站投递与错误分类（`QQSender`）

- **分片与去重窗口**：`split()` 复用 `split_paragraphs(text, config.max_message_chars)`（默认 1500 字符）；`dedupe_window = timedelta(minutes=config.dedupe_window_minutes)`（默认 30 分钟）。
- **消息路由与节流**：
  - `kind in {"reply", "message"}`：要求非空 `reply_to`，仅在 `part == 0` 附带 `{"type": "reply", "data": {"id": reply_to}}`，优先回发给对应原消息的发送者 QQ（有界 LRU 映射），未命中回退 `owners[0]`；
  - `kind in {"proactive", "notice", "approval"}`：不附加 `reply` 引用段，直接调用 `send_private_msg` 发送；其中携带 `reply_to` 的 `notice`（如审批提示与 `/new` 回执）优先路由回原发送者，未携带 `reply_to` 或未命中映射时推送给 `owners[0]`；
  - 每次发送前经 `pace_send()` 按 `min_send_interval_ms`（默认 800 ms）控制发送间隔。
- **错误归类（`DeliveryError`）**：
  - 未建连、发送阶段连接异常、挂起队列满、协议端限流/临时错误（`retcode` 为 `1200`、`1429`）→ `DeliveryError("rejected", retryable=True)`；
  - 回复类消息缺少 `reply_to`、协议端明确永久拒绝（`retcode` 为 `100`、`102`、`1400`、`1401`、`1403`、`1404`）→ `DeliveryError("rejected", retryable=False)`；
  - Action 响应超时、请求发出后断线、缺少合法 `message_id` 或未知错误码 → `DeliveryError("unknown")`。
