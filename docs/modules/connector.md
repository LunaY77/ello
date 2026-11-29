# Connector

Connector 层把外部平台连接器与 App 控制台接入 Ello 服务事件驱动流水线。它不直接调用内核或持有会话对象：入站侧经 `ConnectorSource`（或 HTTP API）校验并把消息持久化为 `events` 表中的 `owner.message` / `owner.command`；出站侧由 `Outbox` 统一拆片、排程并经 `ConnectorSender` 投递到对应投递渠道（`channel`）。具体平台协议细节见[飞书连接器](connectors/feishu.md)与[QQ 连接器](connectors/qq.md)。

## 职责与边界

`ello/connectors/` 与配合模块（`inbox.py`、`outbox.py`、`attachments.py`）负责：

- **连接器抽象端口**（`connectors/__init__.py`）：定义 `ConnectorSource`（入站接收）、`ConnectorSender`（出站投递）、`Delivery`、`DeliveryError`、内置 `AppSender` 与通用分段函数 `split_paragraphs`；
- **连接器注册与路由**：`Shell.register_connector()` 在启动前登记连接器（不可重名），`routes` 表按 `channel` 主键记录外部渠道（如 `feishu`、`qq`）的当前会话指针；
- **附件落盘**（`attachments.py`）：统一将外部连接器与 App 上传的图片和文件写入 `$ELLO_HOME/workspace/inbox/`；
- **持久化外发队列与分片重试**（`outbox.py`）：将出站文本拆成有序分片写入 `outbox_parts`，按连接器去重窗口与指数退避顺序投递。

不负责：

- 飞书与 QQ 协议细节、鉴权与富媒体/合并转发解析（见[飞书连接器](connectors/feishu.md)与[QQ 连接器](connectors/qq.md)）；
- `Worker` 调度、2 秒合并窗口与任务对账（见[服务与控制面](shell.md)）；
- 免打扰时段与主动消息策略决策（见[主动性与定时器](schedule.md)）；
- App 前端界面与长轮询实现（见 [App 工程](app.md)）。

## 公共契约（`connectors/__init__.py`）

```python
class ConnectorSource(Protocol):
    name: str  # 例如 "feishu"

    async def run(self, inbox: Inbox) -> None:
        """持续运行直至被取消；收到消息校验并经 inbox.write(...) 落库后才返回连接器侧确认。"""
        ...


@dataclass(frozen=True)
class Delivery:
    outbox_id: int
    part: int
    idem_key: str        # 第 0 片为 outbox.idem_key，后续分片追加 #<part>
    session_id: str
    kind: str            # reply | message | proactive | notice | approval
    text: str
    reply_to: str | None


class DeliveryError(Exception):
    outcome: Literal["rejected", "unknown"]
    retryable: bool      # 仅对 rejected 有意义

    def __init__(self, outcome: Literal["rejected", "unknown"], retryable: bool = True): ...


class ConnectorSender(Protocol):
    name: str
    dedupe_window: timedelta | None  # 连接器按幂等键去重的窗口；None 表示无外部副作用（如 App）

    def split(self, text: str) -> list[str]:
        """写入 outbox 时调用一次，将完整文本拆分为有序分片。"""
        ...

    async def send(self, delivery: Delivery) -> str | None:
        """投递单个分片；成功返回连接器消息 ID（无则 None），失败抛 DeliveryError。"""
        ...
```

### 错误语义分类（`DeliveryError`）

- **`rejected`（明确未受理）**：请求未发出（如获取 Token 失败、连接超时）或连接器明确拒绝本次调用（如 429 限流、内容审查拒绝、参数错误）。仅能证明**本次**请求未送达，不能否定此前 `sending` 尝试是否已送达。`retryable=False` 时不再重试。
- **`unknown`（结果不确定）**：网络读超时、服务端 5xx 或响应异常，请求可能已到达连接器。

## 内置渠道与外部连接器对比

Ello 服务默认内置 `AppSender`（`channel = "app"`），按需配置 `[connectors.feishu]` 与 `[connectors.qq]` 后分别注册飞书与 QQ 连接器，并通过 `[connectors].proactive_targets` 控制多渠道共存时的主动消息优先路由：

| 维度 | App 渠道（`app`） | 飞书渠道（`feishu`） | QQ 渠道（`qq`） |
| --- | --- | --- | --- |
| 入站方式 | HTTP `POST /v1/sessions/{sid}/messages` 与 `POST /v1/sessions/new-message` | 独立子进程隔离的飞书长连接 `FeishuSource` | OneBot v11 正向/反向 WebSocket `QQSource`（仅白名单私聊） |
| 会话路由 | 每次请求显式指定 `session_id` 或新建会话，不写 `routes` 表 | 使用 `routes` 表维护 `channel='feishu'` 当前会话，`/new` 切换新会话 | 使用 `routes` 表维护 `channel='qq'` 当前会话，`/new` 切换新会话 |
| 入站去重键 | `(source='app', external_id=client_id)`（UUID） | 联查 `events(source='feishu', external_id=mid)`、`approvals.answer_mid`、`outbox.idem_key` | 联查 `events(source='qq', external_id=mid)`、`approvals.answer_mid='qq:<mid>'`、`outbox.idem_key` |
| 出站分片 | `AppSender.split(text)` 返回 `[text]`（不分片） | `FeishuSender.split(text)` 按 `chunk_chars`（默认 4000）分段切分 | `QQSender.split(text)` 按 `max_message_chars`（默认 1500）分段切分 |
| 出站投递 | `AppSender.send()` 直接返回 `None`（由 `outbox` 表变更加 `GET /v1/changes` 通知前端） | 调用飞书 OpenAPI（`post` 优先，特定错误降级 `text`），返回飞书 `message_id` | 经 OneBot v11 `send_private_msg` 发送（首片带 `reply` 段，按 `min_send_interval_ms` 节流），返回 `message_id` |
| 去重窗口 | `dedupe_window = None` | `timedelta(minutes=dedupe_window_minutes)`（默认 30 分钟） | `timedelta(minutes=dedupe_window_minutes)`（默认 30 分钟） |
| 主动消息优先路由 | 无外部连接器启用时发往 `app` | 按会话近期外部消息渠道 → `proactive_targets` → 可用外部渠道顺序选择，凭据缺失时暂停投递保留在 `outbox` | 同左；与飞书共存时可通过 `proactive_targets = ["qq", "feishu"]` 指定默认主推送目标 |

## 分片、顺序投递与去重窗口

### 通用分片规则（`split_paragraphs`）

`split_paragraphs(text, limit=4000)` 按行（`splitlines(keepends=True)`）聚合段落：当前缓冲加上下一行超过 `limit` 时先落为一个分片；若单行本身超过 `limit`，按固定步长 `limit` 硬切。空文本返回 `[""]` 确保至少有一个分片。

### `Outbox` 逐片状态机与去重窗口（`outbox.py`）

一行 `outbox` 在写入时调用目标渠道 `sender.split(text)` 一次性生成全部 `outbox_parts`（`part = 0, 1, ...`）。投递循环按 `id` 顺序每次只处理每行中最早的非 `sent` 分片，严格保证同一消息各分片顺序送达、不越片乱发：

1. **窗口检查**：若该分片状态为 `sending` 且 `now - sending_at > sender.dedupe_window`，说明此前可能已送达的尝试已超出渠道幂等窗口，继续重试可能导致重复消息；立即将该分片与整行 `outbox` 标记为 `uncertain` 并停止自动重试。
2. **先记 `sending` 再发送**：在事务内将分片置为 `sending`（`sending_at` 仅首次写入，后续重试保持原值），提交后再以分片幂等键调用 `sender.send(delivery)`。
3. **结果处理**：
   - **成功**：分片置 `sent` 并保存 `external_id` 与 `sent_at`；全部分片 `sent` 后整行置 `sent`。
   - **失败**：递增整行 `attempts`，按 `outbox.backoff_seconds`（默认 `[10, 60, 600, 3600]`，越界取末值）计算 `next_attempt_at`。
     - 若本次为首次尝试且属于可重试 `rejected`：分片退回 `pending` 并清空 `sending_at`；
     - 若此前已进入 `sending` 或本次为 `unknown`：分片保持 `sending`（保留原 `sending_at`）；
     - 达到 `outbox.max_attempts`（默认 5）或遇不可重试 `rejected`：曾有不确定尝试的转终态 `uncertain`，确认从未送达的转终态 `dead`。
4. **人工裁决**：处于 `uncertain` 的记录会使 `/v1/health` 进入 `degraded`，用户核对渠道后通过 `POST /v1/outbox/{oid}/resolve` 选择 `mark_sent`（将该分片标已发并继续投递剩余分片）或 `resend`（将该分片重置为 `pending`、清空 `sending_at` 与 `attempts` 并立即重发）。

## 附件落盘与回执规则

### 附件安全落盘（`attachments.py`）

App、飞书与 QQ 渠道收到的图片和文件统一经 `save_attachment(home, stamp, name, raw)` 落盘到 `$ELLO_HOME/workspace/inbox/`：

- 文件名正则剥离 `/`、`\` 及控制字符（`\x00-\x1f\x7f`），截断至 100 字符且 UTF-8 编码长度不超过 220 字节，空名回退 `"file"`；
- 按本地时间前缀拼接为 `<YYYYMMDD-HHMMSS>-<文件名>`，以独占创建模式 `"xb"` 写入；同名冲突时在扩展名前依次追加 `-1`、`-2`；
- 图片统一经 `ello_agent.images.sniff_image_type` 校验真实魔数并受 `MAX_IMAGE_BYTES` 限制；飞书与 QQ 文件均受 `max_file_mb`（默认 30 MB）限制，App 整个请求体受 25 MB 限制。

### 渠道回执规则

- **飞书入站回执**：收到合法私聊消息（去重通过后）立即调用飞书接口添加 `reaction_emoji`（默认 `"OK"`）表情回应（失败仅记 warning，不阻断入库）；
- **飞书出站回执**：`reply` 与 `message` 类型带原消息 `reply_to` 走飞书回复接口，其余类型（`proactive`、`notice`、`approval`）直接私聊发给 `owner_open_ids[0]`；
- **QQ 入站与出站回执**：合法私聊消息落库事务提交后调用 `set_msg_emoji_like` 添加 `reaction_emoji_id`（默认 `"124"`）表情回应；出站 `reply` 与 `message` 首片带 `reply` 段回发原消息发送者，其余类型直接私聊发给 `owner_qq_ids[0]`；
- **App 回执**：HTTP 消息写入直接返回 `202 {event_id, duplicate}`，客户端结合 `/v1/events/{eid}`、`/v1/sessions/{sid}/records` 与 `/v1/sessions/{sid}/outbox` 展示待发、已交付与投递状态。
