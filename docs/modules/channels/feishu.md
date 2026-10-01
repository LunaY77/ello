# 飞书适配器

状态：设计。本期实现结构、配置、事件规范化、卡片渲染，以及用 fake 客户端完成的离线测试；真实连接（`lark-oapi` 的长连接与 OpenAPI 调用）在联调时按[联调清单](#联调清单)补齐，路径在代码中标注 `TODO(联调)`。

飞书适配器实现 [Channel](../channel.md) 的 `ChannelAdapter`：目标形态是企业自建应用、事件订阅用长连接模式（WebSocket），每个私聊或群聊对应一个长期会话，一张原地更新的进度卡片加一条最终回答，`request_user_input` 可以点卡片按钮回答，也可以直接回复文字。

## 职责与边界

`ello_server/channel/feishu/` 拥有：

- `FeishuAdapter`：把飞书事件规范化后交给 `ChannelInbox`，把视图渲染成卡片并经客户端发送；
- 事件规范化（`events.py`）与卡片渲染（`cards.py`）：纯函数，离线可测；
- `FeishuClient` 端口：飞书 SDK 调用的唯一出口，测试用 fake 替换；
- 配置模型 `FeishuConfig`。

不负责：会话映射、白名单、节流、问题路由（[Channel](../channel.md)）；凭据的读取（claw server 入口）；开放平台后台的应用配置（部署文档，要点见[联调清单](#联调清单)）。

```text
FeishuAdapter ──> events.parse_event、cards.*（纯函数）
             └──> FeishuClient（端口）<── LarkClient（联调时新增，唯一导入 lark_oapi 的模块）
                                      <── FakeFeishuClient（tests/support）
```

## 配置

```toml
[channels.feishu]
app_id = "cli_a1b2c3d4e5f6"
app_secret_env = "ELLO_FEISHU_APP_SECRET"
allowed_open_ids = ["ou_0123456789abcdef0123456789abcdef"]
```

```python
# channel/feishu/config.py
class FeishuConfig(BaseModel):
    """[channels.feishu]：企业自建应用的身份与白名单。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    app_id: str = Field(pattern=r"^cli_[0-9a-z]+$")
    app_secret_env: str = Field(pattern=r"^[A-Z_][A-Z0-9_]*$")
    allowed_open_ids: frozenset[str] = Field(min_length=1)

    @field_validator("allowed_open_ids")
    @classmethod
    def _open_ids(cls, value: frozenset[str]) -> frozenset[str]:
        """每一项必须是 open_id（`ou_` 开头）；user_id、union_id 在事件中不作为发送者 ID。"""


# config/settings.py
class ChannelsConfig(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")

    feishu: FeishuConfig | None = None


class ElloConfig(BaseModel):
    ...
    channels: ChannelsConfig = ChannelsConfig()
```

| 字段 | 消费方 |
| --- | --- |
| `app_id` | 联调时的 `LarkClient`（OpenAPI 与长连接客户端的应用身份）；启动日志 |
| `app_secret_env` | claw server 入口读取该环境变量，包成 `SecretStr` 交给 `LarkClient`；缺失或为空时拒绝启动 |
| `allowed_open_ids` | `ChannelService(allowed_senders=...)` |

- 密钥只能以环境变量名引用，不能写进 `config.toml`：claw 的配置文件以卷挂载，密钥由 compose 的环境变量注入，与模型档案的 `api_key_env` 同一做法。环境变量只在入口读取一次，值不进入日志、会话记录或 SQLite。
- `[channels]` 只在用户层配置中出现；项目层不允许（[配置](../config.md#项目层的限制)）。本机 profile 遇到 `[channels.*]` 时报错（[Channel 的装配根需求](../channel.md#装配根)）。
- 不加 `domain`：只接入飞书（open.feishu.cn）；国际版 Lark 没有调用方。节流间隔是 Channel 的常量，不进配置。

## 公共契约

`ello_server.channel.feishu` 导出 `FeishuAdapter`、`FeishuClient`、`FeishuApiError`、`FeishuConfig`、`parse_event`。

### FeishuClient（`channel/feishu/client.py`）

```python
type EventHandler = Callable[[dict[str, Any]], Awaitable[None]]


class FeishuClient(Protocol):
    """飞书 SDK 的最小出口：长连接收事件、发消息、更新卡片。"""

    async def listen(self, on_event: EventHandler) -> None:
        """建立长连接，把每个事件（schema 2.0 的 JSON 对象，含 header 与 event）交给 on_event；被取消时断开。"""

    async def send_card(self, chat_id: str, card: dict[str, Any]) -> str:
        """向会话发送一张交互卡片（msg_type=interactive），返回 message_id。"""

    async def update_card(self, message_id: str, card: dict[str, Any]) -> None:
        """原地更新一张已发送的卡片。"""

    async def send_text(self, chat_id: str, text: str) -> None:
        """向会话发送一条纯文本消息（msg_type=text）。"""


class FeishuApiError(Exception):
    """飞书接口返回非零 code。"""

    code: int
    msg: str
```

- 边界上是 JSON：事件是飞书推送的 JSON 对象，卡片是飞书卡片 JSON。SDK 的类型只出现在 `LarkClient` 内部，规范化和渲染都在可离线测试的纯函数中。
- 消息都发往会话（`receive_id_type=chat_id`）：私聊和群聊都以 `chat_id` 标识，与绑定的键相同。
- `FeishuApiError` 不是 `ElloError`：它不跨出适配器，`ChannelService` 只把它当作发送失败记日志；`str()` 只含 code 与 msg，不含请求体。

### 事件规范化（`channel/feishu/events.py`）

```python
def parse_event(payload: dict[str, Any]) -> ChannelMessage | ChannelAnswer | None:
    """把一个飞书事件规范化为 Channel 的入站模型；不处理的事件和格式不对的事件返回 None。"""
```

以 Pydantic 模型（`extra="ignore"`）校验飞书事件中用到的字段，失败时记 debug 日志并返回 None，不抛出。按 `header.event_type`：

**`im.message.receive_v1`**（用到的字段）：

```json
{
  "schema": "2.0",
  "header": {"event_id": "…", "event_type": "im.message.receive_v1", "create_time": "…", "app_id": "cli_…"},
  "event": {
    "sender": {"sender_id": {"open_id": "ou_…"}, "sender_type": "user"},
    "message": {
      "message_id": "om_…", "chat_id": "oc_…", "chat_type": "p2p",
      "message_type": "text", "content": "{\"text\":\"@_user_1 你好\"}",
      "mentions": [{"key": "@_user_1", "id": {"open_id": "ou_…"}, "name": "claw"}]
    }
  }
}
```

- `sender.sender_type != "user"`（机器人自己或其他应用）：None。
- `ChannelMessage(message_id=message.message_id, chat_id=message.chat_id, sender_id=sender.sender_id.open_id, text=...)`。
- `text`：`message_type == "text"` 时取 `json.loads(content)["text"]`；`"post"`（富文本）时取标题与各段中 `text`、`a` 元素的文本，段内拼接、段间换行；其他类型（图片、文件、语音、表情包、卡片）为 None。`content` 不是合法 JSON 时为 None。
- 去掉 `mentions` 中每个 `key`（`@_user_1` 这类占位符）后去掉首尾空白。群聊里 @ 机器人的消息因此和私聊一样以 `/new` 开头可识别。
- 不区分 `chat_type`：私聊（`p2p`）和群聊（`group`）都按 `chat_id` 映射到会话。群聊只收 @ 机器人的消息，由应用权限决定（见[联调清单](#联调清单)），不在这里过滤。
- 去重用 `message_id` 而不是 `header.event_id`：同一条消息的重推可能换 event_id，message_id 不变。

**`card.action.trigger`**（问题卡片的按钮回调）：

```json
{
  "schema": "2.0",
  "header": {"event_id": "…", "event_type": "card.action.trigger"},
  "event": {
    "operator": {"open_id": "ou_…"},
    "action": {"tag": "button", "value": {"session_id": "…", "request_id": "…", "question": 0, "option": 1}},
    "context": {"open_message_id": "om_…", "open_chat_id": "oc_…"}
  }
}
```

- `action.value` 的四个字段齐全、类型正确时返回 `ChannelAnswer(sender_id=operator.open_id, ...)`；否则 None。`value` 由 `cards.question_card` 生成，目前只有这一种按钮。

其他 `event_type`：None。

测试用的事件 JSON 按飞书开放平台文档的 schema 2.0 手写，放在 `tests/unit/channel/feishu/fixtures/`；联调时用真实推送核对一遍（[联调清单](#联调清单)）。

### 卡片渲染（`channel/feishu/cards.py`）

```python
def progress_card(view: RunView) -> dict[str, Any]: ...
def question_card(view: QuestionView) -> dict[str, Any]: ...
def answer_cards(text: str) -> list[dict[str, Any]]:
    """最终回答的卡片；超过 ANSWER_CHUNK_CHARS 时拆成多张。"""
```

全部卡片的公共部分：`{"config": {"wide_screen_mode": true, "update_multi": true}, "header": {...}, "elements": [...]}`。`update_multi` 让原地更新对会话中的所有人生效（群聊需要）。

**进度卡片**：

| `state` | 头部颜色 `template` | 标题 |
| --- | --- | --- |
| `running` | `blue` | `运行中 · {elapsed}` |
| `waiting` | `orange` | `等待回答 · {elapsed}` |
| `completed` | `green` | `已完成 · {elapsed} · {tool_calls} 步` |
| `failed` | `red` | `运行失败 · {elapsed}` |
| `cancelled` | `grey` | `已中断 · {elapsed}` |

- `elapsed` 显示为 `42 秒`、`3 分 05 秒`。
- `trigger` 非 None 时头部副标题为 `来自：{trigger}`。
- 正文：每个 `steps` 一行 `div`，`plain_text`（不用 `lark_md`：工具摘要来自文件名和命令，不应被当作 Markdown 渲染），格式为 `{标记} {display.title} {display.summary}`，标记为 `…`（running）、`✓`（done）、`✗`（failed）；`tool_calls > len(steps)` 时首行为 `另有 {n} 步`。
- `failed` 时追加一行 `{error.message}（{error.code}）`。

**问题卡片**：头部 `blue` `需要你的回答`（pending）、`green` `已回答`、`grey` `已结束`。每个问题：

- 一个 `div`（`lark_md`）显示 `**{header}**` 与问题文本；
- `pending` 的单选题：一个 `action` 元素，每个选项一个 `button`（文字为 label），`value` 为 `{"session_id", "request_id", "question", "option"}`，已选中的选项 `type = "primary"`；提示行 `也可以回复选项编号或文字。`；
- `pending` 的多选题：选项以 `{i}. {label}` 逐行列出，不放按钮；提示行 `回复一个或多个编号（如 1,3），或直接回复文字。`；
- `pending` 的文字题：提示行 `请直接回复文字。`；
- `answered`、`closed`：不显示按钮，显示 `答：{answer}`（多个答案以 `、` 连接；未答为 `—`）。

**最终回答**：`elements = [{"tag": "markdown", "content": chunk}]`，没有头部。`ANSWER_CHUNK_CHARS = 6000`：按行拆分，单行过长时硬切；切点落在 ```` ``` ```` 代码块内时，本块末尾补闭合、下一块开头重新打开同一语言的代码块；多块时每块开头加 `({i}/{n})`。卡片 JSON 的体积上限在联调时核对（[联调清单](#联调清单)），常量随之调整。

### FeishuAdapter（`channel/feishu/adapter.py`）

```python
class FeishuAdapter:
    """ChannelAdapter 的飞书实现。"""

    name = "feishu"

    def __init__(self, client: FeishuClient) -> None: ...
```

| 方法 | 实现 |
| --- | --- |
| `run(inbox)` | `await client.listen(dispatch)`；`dispatch(payload)`：`parse_event` 为 `ChannelMessage` 时 `await inbox.on_message(...)`，为 `ChannelAnswer` 时 `await inbox.on_answer(...)`，None 时忽略 |
| `show_progress(chat_id, view, handle)` | `card = progress_card(view)`；handle 为 None 时 `return await client.send_card(chat_id, card)`，否则 `await client.update_card(handle, card)` 并返回 handle |
| `show_question` | 同上，`question_card` |
| `send_answer(chat_id, text)` | `for card in answer_cards(text): await client.send_card(chat_id, card)` |
| `send_notice(chat_id, text)` | `await client.send_text(chat_id, text)` |

适配器不缓存、不重试、不节流：这些都在 `ChannelService` 中。

### FakeFeishuClient（`tests/support/feishu.py`）

离线测试用的 `FeishuClient`，不进入 `src/`：

- `listen(on_event)`：保存 `on_event`，等待到被取消；
- `await push(payload)`：直接 `await on_event(payload)`，测试据此确定入站处理已经完成；
- `send_card`、`update_card`、`send_text`：按顺序记入 `calls`（操作、chat_id 或 message_id、卡片或文本），`send_card` 返回 `om_fake_{n}`；
- `fail_next(op, error)`：下一次该操作抛出给定异常（缺省 `FeishuApiError(99991400, "rate limited")`）。

真实客户端把事件从 SDK 线程投递回事件循环、不等待处理结果（见联调清单）；fake 的 `push` 等待处理完成，只是为了让断言确定。两者对 `FeishuAdapter` 是同一个契约：`on_event` 可以被并发调用。

## 测试要点

`tests/unit/channel/feishu/`：

- 规范化：私聊文本；群聊带 @ 占位符的文本（去掉后得到 `/new`）；富文本 `post`；机器人自己发送的消息为 None；图片消息 `text is None`；`content` 不是 JSON；按钮回调；缺字段或类型错误的按钮回调为 None；未知 `event_type` 为 None。
- 卡片：五种 `state` 的头部；`trigger` 副标题；`tool_calls > len(steps)` 的“另有 n 步”；失败行含错误码；问题卡片的按钮 `value` 能被 `parse_event` 解析回同一个 `ChannelAnswer`（往返）；`answered` 无按钮；`answer_cards` 拆分 15000 字符的回答为 3 张、跨代码块的切点两侧代码块都闭合、短回答为 1 张且无编号。
- 适配器：`show_progress(handle=None)` 调用 `send_card` 并返回其 message_id，带 handle 时调用 `update_card`；`send_notice` 走 `send_text`；`send_card` 抛 `FeishuApiError` 时原样抛出。
- 配置：`allowed_open_ids` 为空、含非 `ou_` 开头的项、`app_secret_env` 不是合法的环境变量名、出现未知键时 `ElloConfig.load` 抛 `ValueError`，消息以配置文件路径开头；项目层出现 `[channels]` 被拒绝；`LOCAL` profile 下用户配置含 `[channels.feishu]` 时 `build` 抛 `ValueError`。

`tests/integration/test_feishu_channel.py`（验收，`FakeFeishuClient` + `FeishuAdapter` + `ChannelService` + 真实 Engine 与 SQLite，离线，进入 `make check`）：

1. **白名单外的发送者被拒绝**：`push` 一条白名单外 open_id 的私聊消息，`calls` 为空，`bindings.load("feishu")` 为空，没有新会话，日志含该 open_id。
2. **私聊消息进入对应会话并得到回答**：`FunctionModel` 回答 `pong`；`push` 私聊 `ping` 后，`calls` 中有一张 `markdown` 内容为 `pong` 的回答卡片发往该 `chat_id`；第二条消息进入同一会话。
3. **`/new` 切换到新会话**：`push` `/new`，收到 `send_text("已开启新会话。")`；下一条消息的模型请求中没有之前的历史；`bindings.load` 有两条，当前会话为新的那条。
4. **进度卡片的更新次数受节流限制**：`FunctionModel` 连续返回 20 次工具调用再给出回答，假时钟不前进：一次 `send_card`（进度）、一次 `update_card`（终态 `已完成`），然后一张回答卡片；同一场景中时钟每步前进 `PROGRESS_INTERVAL`：`update_card` 次数 ≤ 21。
5. **`request_user_input` 可以用按钮回答，也可以用文字回答**：两轮。第一轮 `push` 按钮回调（payload 取自问题卡片的 `value`），第二轮 `push` 文字 `2`；两次的回答都送达回答接口，运行继续并给出回答，问题卡片更新为 `已回答`。在该工具实现之前按 [Channel 的测试要点](../channel.md#测试要点) 用构造的事件驱动。
6. **定时任务的结果投递到正确的会话**：两个私聊各自绑定一个会话；在其中一个会话上创建一次性定时任务，前进假时钟并 `tick()`：进度卡片（副标题以 `来自：[Scheduled task` 开头）和回答卡片只发往该会话的 `chat_id`。

## 联调清单

联调时补齐以下内容，都只改 `channel/feishu/` 与 claw server 入口，不改 [Channel](../channel.md) 的端口。代码中的对应位置标注 `TODO(联调)`。

1. **依赖**：在 `server/pyproject.toml` 加入固定版本的 `lark-oapi`（参考实现 ya-claw 锁定的是 `1.5.5`，联调时取当时的最新稳定版并固定）。本期不加：离线测试不需要它，fake 客户端覆盖全部逻辑。
2. **`LarkClient`**（`channel/feishu/lark.py`，唯一导入 `lark_oapi` 的模块）实现 `FeishuClient`：
   - 构造：`LarkClient(app_id, app_secret: SecretStr)`；OpenAPI 客户端 `lark.Client.builder().app_id(...).app_secret(...).build()`。
   - `send_card` / `send_text`：`im.v1.message.create`（`receive_id_type="chat_id"`，`msg_type` 为 `interactive` 或 `text`，`content` 为 JSON 字符串）；`update_card`：`im.v1.message.patch`。SDK 有异步方法时用异步方法，否则 `asyncio.to_thread`。`response.success()` 为假时抛 `FeishuApiError(code, msg)`。
   - `listen`：长连接客户端 `lark.ws.Client(app_id, app_secret, event_handler=..., auto_reconnect=True)` 的 `start()` 是阻塞调用，运行在 `asyncio.to_thread` 中。SDK 线程中的回调把事件 marshal 为 JSON 对象，`asyncio.run_coroutine_threadsafe(on_event(payload), loop)` 投递回事件循环，**不等待结果**：长连接事件要求在 3 秒内返回。`listen` 被取消时停止 SDK 的事件循环并等待线程结束。
   - 注册 `im.message.receive_v1` 事件与 `card.action.trigger` 回调。按钮回调立即应答空响应（不弹 toast），卡片状态由随后的 `update_card` 表达。**需要核对**：所用 SDK 版本的长连接客户端是否原生分发卡片回调帧；ya-claw 基于 1.5.5 时替换了客户端的私有 `_handle_message` 才收到卡片帧，新版本若已支持则不要这样做。
3. **claw server 入口**：读取 `os.environ[config.app_secret_env]`，缺失或为空时以退出码 2 拒绝启动，文案指出环境变量名（不含值）；构造 `FeishuAdapter(LarkClient(...))` 和 `ChannelService`。联调之前，`[channels.feishu]` 存在时入口抛出明确的错误（`Feishu channel is not connected yet`），不静默忽略配置。
4. **开放平台后台**（写进 claw 部署文档）：创建企业自建应用并启用机器人能力；事件与回调的订阅方式选“使用长连接接收”；订阅 `im.message.receive_v1`，回调订阅 `card.action.trigger`；权限至少包括接收私聊消息、接收群聊中 @ 机器人的消息、以机器人身份发送消息、更新消息（以后台显示的权限名为准）；发布版本后在可用范围内加入白名单用户。
5. **核对离线假设**，有出入时改 `events.py`、`cards.py` 的实现和 fixtures，不改端口：
   - 真实推送的事件 JSON 与 fixtures 一致（字段路径、`mentions` 的占位符、`post` 的结构、按钮回调的 `operator` 与 `action.value`）；
   - 卡片更新的频率限制与 `PROGRESS_INTERVAL`（2 秒）相容；被限流时改常量；
   - 卡片 JSON 的体积上限与 `ANSWER_CHUNK_CHARS`（6000）相容；
   - `markdown` 组件对代码块、列表、表格的渲染；
   - `update_multi` 在群聊中对所有成员生效；消息可被更新的时限。
6. **手工验收**：在真实飞书中走一遍上面的 6 个验收场景，并验证进程重启后同一私聊仍进入原会话。

## 不做

- `domain` 与国际版 Lark：只有飞书一个部署目标。
- Webhook（HTTP 回调）接入：长连接不需要公网入口，claw 容器不必暴露端口给飞书。
- 群聊中接收全部消息：需要额外的敏感权限，个人助理只需要 @ 机器人的消息。
- 在输入前加发送者名字：需要通讯录权限查名字，个人助理的群聊里通常只有部署者本人在使用。
- 消息撤回、表情回复、“正在输入”提示：没有调用方。
- 在 `src/` 中提供不连真实飞书的客户端实现：测试用的 fake 只放在 `tests/support/`，生产代码中没有伪实现。
