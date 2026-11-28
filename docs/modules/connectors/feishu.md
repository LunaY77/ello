# 飞书连接器

飞书连接器（`ello/connectors/feishu*.py`）将飞书企业自建应用的私聊接入 Ello 服务常驻架构。它以独立子进程隔离官方长连接 SDK，确保消息真正落盘入库后才向飞书回执 ACK；出站通过 `FeishuSender` 接入外发队列，支持分片、`post` 优先降级 `text`、`uuid` 幂等与精细错误分类。

## 职责与边界

- **`connectors/feishu_socket.py`**：以 `python -I -m ello.connectors.feishu_socket` 启动隔离子进程运行 `lark_oapi` 长连接客户端，执行用户白名单与私聊过滤，经 stdin/stdout 行级 JSON 协议实现“入库后再 ACK”；
- **`connectors/feishu.py`**：`FeishuSource` 实现 `ConnectorSource`，负责自动重连、去重、表情回执、多消息类型与附件下载、飞书审批处理拦截、`/new` 新开会话与 `_carried` 主动消息引用带入，并通过 `register(shell)` 挂载到服务；
- **`connectors/feishu_api.py`**：`Credentials`（凭据解析与缺失检测）、`FeishuAPI`（`tenant_access_token` 缓存、表情回应、流式限额资源下载与 POST 错误分类）以及 `FeishuSender`（实现 `ConnectorSender`）。

不负责：

- 外发队列退避调度、免打扰时段顺延与 `uncertain` 人工解决流程（见 [Connector](../connector.md) 与[服务与控制面](../shell.md)）；
- 审批状态机与工具执行器（见[权限门禁与审批流](../permissions.md)）。

## 配置与凭据管理

配置节位于 `$ELLO_HOME/config.toml` 的 `[connectors.feishu]`（完整字段见[配置](../config.md#connectorsfeishu飞书长连接连接器)）：

```toml
[connectors.feishu]
app_id_env = "ELLO_FEISHU_APP_ID"
app_secret_env = "ELLO_FEISHU_APP_SECRET"
owner_open_ids = ["${ELLO_FEISHU_OWNER_OPEN_ID}"]
reaction_emoji = "OK"
max_file_mb = 30
chunk_chars = 4000
dedupe_window_minutes = 30
```

- **凭据解析**（`Credentials`）：从环境变量读取 `app_id_env`、`app_secret_env`，并将 `owner_open_ids` 中形如 `${VAR}` 的项展开为对应环境变量值（展开结果须以 `ou_` 开头）。
- **缺失降级而不阻断启动**：任一凭据缺失时，`Credentials.ready` 为 `False`。`register(shell)` 仍注册连接器，但将 `"feishu"` 加入 `shell.outbox.paused`（待发消息保留在外发队列），`FeishuSource.run()` 挂起不建连，`/v1/health` 返回 `status: "degraded"` 且 `connectors.feishu.error = "missing_credentials: ..."`。
- **凭据防泄漏**：`app_id_env`、`app_secret_env` 以及 `owner_open_ids` 引用的环境变量名均自动加入 `boundary.py` 的屏蔽与按值过滤集合，不会泄漏给工具或分派子进程。

## 子进程隔离长连接与入库后再 ACK（`feishu_socket.py`）

官方 `lark_oapi` 长连接客户端内部持有全局事件循环并阻塞运行，因此 Ello 服务将其隔离在独立子进程中：

1. **启动与握手**：`listen()` 以 `sys.executable -I -m ello.connectors.feishu_socket` 拉起子进程（stdout 行缓冲上限 4 MiB；stderr 经异步管道读取并以 `_sanitize_stderr` 脱敏 `sk-*` 与应用凭据后记录 warning 诊断日志），向 stdin 写入一行 `FeishuConfig` JSON；子进程覆写 `Client._connect()` 在建连成功后向 stdout 输出 `"connected"\n`（父进程 45 秒握手超时）。
2. **白名单、私聊过滤与毒丸事件防护**：子进程 `admitted(event, owners)` 对 `sender` / `sender_id` / `message` 做防御性判空，强制要求 `open_id in owners` **且** `chat_type == "p2p"`（仅受理配置用户的私聊，忽略群聊与陌生人）。被忽略事件不传递正文，仅输出 `open_id` 与 `chat_id` 的 SHA-256 前 12 位哈希（`{"ignored": [hash1, hash2]}`），由父进程记脱敏日志 `忽略飞书事件 open_id#=... chat_id#=...`；缺失关键字段的畸形毒丸事件输出 `{"malformed": ...}` 并正常返回 SDK 消费掉，`FeishuSource.receive()` 亦对非法 JSON 与缺失/类型不符的 `content`/`text`/`post`/`attachment` 字段记 warning 并消费跳过，防止飞书服务端无限重投。
3. **入库后再 ACK**：
   - 子进程将合法消息的核心字段（`message_id`、`message_type`、`parent_id`、`content`、`mentions`）打印到 stdout 后阻塞等待父进程回复；
   - 父进程调用 `await receive(message)` 将消息完整处理并提交 SQLite 事务：成功写 `ok\n`，失败写 `failed\n`；
   - 子进程收到 `ok` 才正常返回给 SDK 允许发 ACK；收到 `failed` 则抛出 `ValueError("事件未写入")`，促使飞书服务端重投该消息。
4. **断线重连与退出**：子进程设置 `auto_reconnect=False`，覆写 `_receive_message_loop()` 在连接断开时直接 `os._exit(1)`；父进程 stdin 关闭时后台守护线程 `watch_parent` 也立即 `os._exit(0)` 防止孤儿残留。`FeishuSource.run()` 捕获退出后将 `connected` 置 `False`，等待 5 秒后重新拉起子进程。

## 入站处理流水线（`FeishuSource.receive`）

每条长连接消息串行进入 `receive()`：

### 1. 去重与表情回执

- 以 `message_id` 联查三张表去重：
  - `events WHERE source='feishu' AND external_id=?`
  - `approvals WHERE answer_mid=?`
  - `outbox WHERE idem_key='notice:approval-answer:<mid>'`
  命中任一即静默返回。
- 去重通过后立即调用 `FeishuAPI.reaction(mid, config.reaction_emoji)` 添加表情回应（默认 `"OK"`）；失败仅记录 warning，不阻断消息入库。

### 2. 多消息类型与附件下载

| `message_type` | 解析行为 |
| --- | --- |
| `text` | 解析 `content["text"]` 纯文本 |
| `post` | 兼容顶层 `content` 或 `zh_cn` / 首个语言块；提取标题与各段节点：`_node_text` 展开 `a`（`文本（链接）`）、`at`（`@用户名`）、`emotion`（`[emoji_type]`）、`hr`（`---`）、`media`（`[视频]`）及 `text`/`md`/`code_block` 原文；内嵌 `img` 节点作为图片下载 |
| `image` | 流式下载并受 `MAX_IMAGE_BYTES` 限制，经 `sniff_image_type` 校验魔数后落盘 `workspace/inbox/`；超限记录 `"文件过大未保存"`，非支持格式记录 `"图片格式不支持"` |
| `file` | 流式下载并受 `max_file_mb`（默认 30 MB）限制，落盘 `workspace/inbox/`；超限记录 `"文件过大未保存"` |
| 其他类型 | 记录 `[不支持的消息类型 <kind>]` |

`FeishuAPI.resource()` 使用流式响应读取（每块 64 KiB），先检查 `Content-Length` 再在流式累加时实时拦截超限文件，并拒绝返回 `application/json` 错误响应体。

### 3. 单事务三路分发

在同一个 `Database.transaction()` 事务内完成：

1. **飞书审批处理拦截**：用正则 `(同意|允许|拒绝)(?:\s*[#＃]?(\d+))?[。.!！]?` 匹配去除首尾空白后的整段文本。命中时调用 `_approval_answer()`：
   - **不带编号**：查询当前所有 `status='pending'` 审批记录——0 条时放行继续作为普通聊天；恰有 1 条时直接批复该条；多于 1 条时回复带编号与摘要前 40 字的提示消息，请用户补带编号；
   - **带编号**：校验整数范围后调用 `approvals.answer(aid, allow, "feishu", message_id=mid)`，成功时将 `mid` 写入 `approvals.answer_mid`（局部唯一索引防重投）；编号不存在或已处理时向飞书回复相应提示（`idem_key = notice:approval-answer:<mid>`，不延迟）。
2. **`/new` 新开会话**：当 `text.strip() == "/new"` 时，调用 `inbox.current("feishu", new=True)` 新建主助手会话并更新 `routes` 表，写入已标 `done` 的 `owner.command` 事件，同时写入 `outbox` 通知 `"已开始新会话。"`（`idem_key = notice:event:<eid>`，不受免打扰时段顺延）。
3. **普通消息与 `_carried` 主动消息引用**：
   - 取飞书当前路由会话 `sid = inbox.current("feishu")`；
   - 调用 `_carried(sql, sid, quoted)`（`quoted = message.get("parent_id")`）：
     - 若用户引用了某条消息，优先按 `outbox_parts.external_id = quoted` 查找对应的已发送飞书 `proactive` 主动消息；
     - 若未命中，则自动捞取 `carried_to IS NULL`、来自其他会话（如定时日程独立会话）且发送时间晚于本会话上次任务开始时间（`max(runs.started_at)`）的最近 3 条已发送飞书 `proactive` 消息（按时间正序）；
     - 将命中的记录更新 `outbox.carried_to = sid`，把摘要列表放入事件 payload 的 `carried` 字段（后续渲染为 `[earlier message from you, sent ...] ...`），使模型无缝衔接之前主动发出的提醒；
   - 调用 `inbox.write("feishu", mid, "owner.message", sid, payload)` 入库并唤醒 `Worker`。

## 出站投递与错误分类（`FeishuAPI` & `FeishuSender`）

### Token 缓存、连接池与重试（`FeishuAPI`）

- 持有 `lark_oapi.Client` 并复用单一 `httpx.AsyncClient(base_url=BASE, timeout=15, trust_env=False)` 连接池（提供 `aclose()` 释放），所有请求指向 `https://open.feishu.cn/open-apis/`；
- `token()` 在 `asyncio.Lock` 保护下向 `auth/v3/tenant_access_token/internal` 换取令牌，提前 60 秒过期刷新；获取失败时直接抛 `DeliveryError("rejected")`（此时业务请求尚未发出）；
- `post()` 与 `resource()` 收到 HTTP `401` 或飞书令牌失效码（`99991661`、`99991663`、`99991664`）时，在锁内校验并清除过期缓存后强制刷新令牌并重试一次；重试仍失败则抛 `DeliveryError("rejected")`（或资源下载抛 `ValueError`）。

### 分片、`post` 降级 `text` 与 `uuid` 幂等（`FeishuSender`）

- **分片与去重窗口**：`split()` 使用 `split_paragraphs(text, config.chunk_chars)`（默认 4000 字符）；`dedupe_window = timedelta(minutes=config.dedupe_window_minutes)`（默认 30 分钟）。
- **幂等 `uuid`**：将分片 `delivery.idem_key` 做 SHA-256 取前 32 位十六进制字符填入请求体 `uuid` 字段，在去重窗口内重试保证飞书侧去重。
- **路由选择**：
  - `kind in {"reply", "message"}`：必须带 `reply_to`（否则抛不可重试 `DeliveryError("rejected", False)`），调用 `im/v1/messages/{reply_to}/reply`；
  - `kind in {"proactive", "notice", "approval"}`：调用 `im/v1/messages?receive_id_type=open_id`，发送给 `credentials.owners[0]`。
- **`post` 优先、失败自动降级 `text`**：先以富文本 Markdown 节点发送（`msg_type="post"`，`{"zh_cn": {"title": "", "content": [[{"tag": "md", "text": text}]]}}`）；仅当返回 `CONTENT` 错误码集合（`230001`、`230025`、`99992402`：参数非法或富文本超限）时自动降级为纯文本（`msg_type="text"`）重发。

### 飞书错误码归类

| HTTP / 飞书 `code` | 抛出结果 | 含义与后续行为 |
| --- | --- | --- |
| Token 获取失败、`ConnectError` / `ConnectTimeout` / `PoolTimeout`、HTTP `429`、飞书 `RATE`（`230020`、`99991400`） | `DeliveryError("rejected", retryable=True)` | 请求未送达或被限流，按退避重试 |
| `post` 返回 `CONTENT`（`230001`、`230025`、`99992402`） | 降级为 `text` 重试一次 | 富文本格式/大小受限时回退纯文本 |
| `text` 仍返回 `CONTENT`，或返回 `REFUSED` 集合（含权限不足 `99991672`、接收人/会话无效、内容审查拒绝等 27 个错误码） | `DeliveryError("rejected", retryable=False)` | 永久拒绝，不重试（首次尝试转 `dead`，此前曾 `sending` 转 `uncertain`） |
| HTTP `>= 500`、读超时、响应格式异常、返回成功但缺少 `data.message_id` 等其他异常 | `DeliveryError("unknown")` | 结果不确定，保留 `sending_at` 并在去重窗口内带同 `uuid` 重试，超窗或超次数转 `uncertain` |
