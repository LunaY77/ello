# Channel

状态：设计（暂停）。2026-10 的重构之后需要修订：`recover()`、`ProjectedSessionStore`、`SqliteStateRepository` 已删除，`ChannelBindings` 的 SQL 实现应放在 `ello.store.sql`。Channel 端口与通用实现在本模块；飞书适配器见[飞书适配器](channels/feishu.md)。本期只做离线测试，真实连接在联调时补齐，补齐时不改本文件的端口。

Channel 把外部消息渠道（IM）的会话接入 Ello 会话。它和传输层、定时任务一样是 Engine 的入口：入站时调用 `Engine.create`、`Engine.open`、`ActiveSession.submit`，出站时经 Engine 的会话钩子观察会话记录与 Agent 事件，把运行渲染成渠道里的进度卡片和最终回答。Channel 不在 JSON-RPC 之上实现，它与 Engine 在同一个 Server 进程内直接调用。

## 职责与边界

`ello/channel/` 拥有：

- **渠道绑定**：外部会话（一个私聊或群聊）到 Ello 会话的持久映射，`/new` 开启新会话；
- **发送者白名单**：只处理白名单内发送者的消息和按钮回调；
- **入站**：文本消息、`/new`、对挂起问题的文字回答、问题卡片的按钮回答，转换为 Engine 调用；
- **出站**：观察已绑定会话的每一轮运行，折叠为进度视图，按节流规则驱动进度卡片的创建与原地更新，发送最终回答和问题卡片；
- **两个端口**：`ChannelAdapter`（渠道协议）和 `ChannelBindings`（绑定持久化）。

不负责：

- 渠道协议、卡片格式、SDK 调用、凭据：属于具体适配器（[飞书](channels/feishu.md)）；
- 会话的打开、排队、运行、中断：属于 [Engine](engine.md)；
- `request_user_input` 的挂起、持久化、多 Client 竞争：属于该工具的设计；Channel 只投递问题、回收回答（见[对其他模块的需求](#对其他模块的需求)）；
- 定时任务的触发：属于[定时任务](schedule.md)；它投递的运行在已绑定会话中按普通运行镜像，Channel 不订阅定时任务事件；
- 绑定表的 SQLite 实现：属于[存储](storage.md)。

依赖方向：

```text
claw server 入口 ──> channel（ChannelService）、channel.feishu（FeishuAdapter、FeishuConfig）、storage（SqliteChannelBindings）
channel.feishu ──> channel（端口与视图模型）
channel ──> engine（Engine、SessionHook、SessionObserver、ActiveSession）、session（记录模型）、agent（事件、INPUT_ID_METADATA）、errors
storage ──> channel（ChannelBinding、ChannelBindings 端口）
config ──> channel.feishu.config（FeishuConfig）
engine、session、agent 不导入 channel；channel 不导入 storage、protocol、transport、assembly、config。
```

只有两个端口，各有跨边界的理由：

- `ChannelAdapter` 把通用逻辑（绑定、白名单、节流、问题路由）与渠道协议分开。通用逻辑用记录型适配器测试，飞书协议用 fake 客户端测试，两边互不依赖对方的细节。
- `ChannelBindings` 让 `channel/` 不导入 `storage/`（ADR-0014：端口由消费方定义）。

飞书 SDK 的隔离是飞书适配器内部的 `FeishuClient` 端口，不属于本模块。

## 公共契约

`ello.channel` 导出：`ChannelService`、`ChannelAdapter`、`ChannelInbox`、`ChannelBindings`、`ChannelBinding`、`ChannelMessage`、`ChannelAnswer`、`RunView`、`RunState`、`ToolStep`、`QuestionView`、`Handle`，以及[常量](#常量与文案)。

### 入站模型（`channel/models.py`）

全部模型继承 `_Model`（`frozen=True, extra="forbid"`）。

```python
class ChannelMessage(_Model):
    """适配器规范化后的一条入站消息。"""

    message_id: str = Field(min_length=1)   # 渠道内消息 ID
    chat_id: str = Field(min_length=1)      # 外部会话 ID（私聊或群聊）
    sender_id: str = Field(min_length=1)    # 发送者 ID（飞书 open_id）
    text: str | None                        # 去掉 @ 占位符后的纯文本；不支持的内容类型为 None


class ChannelAnswer(_Model):
    """问题卡片上的一次按钮点击。"""

    sender_id: str = Field(min_length=1)
    session_id: str
    request_id: str
    question: int = Field(ge=0)             # 问题下标
    option: int = Field(ge=0)               # 选项下标
```

| 字段 | 消费方 |
| --- | --- |
| `ChannelMessage.message_id` | 入站去重；`input_id = f"{adapter.name}:{message_id}"` |
| `chat_id` | 查找当前绑定；新绑定的 `chat_id` |
| `sender_id`（两个模型） | 白名单判定；拒绝日志 |
| `text` | `/new` 解析、文字回答、`submit` 的内容；None 时回复“不支持” |
| `ChannelAnswer.session_id`、`request_id` | 定位挂起的问题（按钮回答不依赖当前绑定，`/new` 之后旧卡片仍可作答） |
| `question`、`option` | 选中的选项 |

按钮回答不带幂等 ID：同一按钮重复投递只会写入相同的答案（见[问题](#request_user_input-的投递与回收)）。

### 出站视图（`channel/models.py`）

```python
type RunState = Literal["running", "waiting", "completed", "failed", "cancelled"]
type Handle = str                           # 适配器返回的已发卡片标识（飞书 message_id）


class ToolStep(_Model):
    """进度卡片上的一个工具调用。"""

    call_id: str
    display: ToolDisplay                    # ToolCalled.display，原样复用
    state: Literal["running", "done", "failed"]


class RunView(_Model):
    """一轮运行在某一刻的进度；进度卡片的全部输入。"""

    state: RunState
    trigger: str | None                     # 非本渠道发起的运行：首条输入的第一行，最长 100 字符
    steps: list[ToolStep]                   # 最近 RECENT_STEPS 个工具调用，按开始顺序
    tool_calls: int = Field(ge=0)           # 本轮全部工具调用数
    elapsed: float = Field(ge=0)            # 秒；终态时为运行总时长
    error: ErrorInfo | None = None          # 仅 failed


class QuestionView(_Model):
    """一个挂起的 request_user_input 请求在渠道中的状态。"""

    session_id: str
    request_id: str
    questions: list[UserInputQuestion]      # request_user_input 的问题模型，原样复用
    answers: list[list[str] | None]         # 与 questions 对齐；None 为尚未回答；全部答完即 UserInputResponse.answers
    state: Literal["pending", "answered", "closed"]
```

| 字段 | 消费方 |
| --- | --- |
| `RunView.state` | 卡片头部的颜色与标题；`waiting` 显示“等待回答” |
| `trigger` | 卡片副标题“来自：…”：定时任务、App、后台任务完成通知发起的运行在外部会话里没有可见的提问，需要说明来源 |
| `steps`、`tool_calls` | 步骤列表；`tool_calls > len(steps)` 时显示“另有 n 步” |
| `elapsed` | 头部的耗时 |
| `error` | 失败时的错误文案与错误码 |
| `QuestionView.session_id`、`request_id` | 按钮回调的 payload |
| `questions` | 问题文本、单选题的选项按钮、多选题的编号列表 |
| `answers` | 已选项的标记；多问题时逐题推进 |
| `state` | `pending` 显示按钮；`answered`、`closed` 去掉按钮并显示结果 |

`UserInputQuestion`（`header`、`question`、`options`、`multi_select`；[request_user_input](../tools/request_user_input.md#参数)）、`ToolDisplay` 来自 `ello_agent`，`ErrorInfo` 来自 `ello_agent.errors`。

### 端口（`channel/ports.py`）

```python
class ChannelInbox(Protocol):
    """适配器把规范化后的入站交给它；ChannelService 实现。两个方法都可以并发调用，从不抛出。"""

    async def on_message(self, message: ChannelMessage) -> None: ...
    async def on_answer(self, answer: ChannelAnswer) -> None: ...


class ChannelAdapter(Protocol):
    """一个外部渠道的协议实现。"""

    name: str
    """渠道名：绑定表的 channel 列、input_id 前缀、日志字段。飞书为 "feishu"。"""

    async def run(self, inbox: ChannelInbox) -> None:
        """建立连接并持续接收，把每条入站交给 inbox；被取消时断开并返回。返回或抛出都视为连接中断。"""

    async def show_progress(self, chat_id: str, view: RunView, handle: Handle | None) -> Handle:
        """handle 为 None 时发送一张进度卡片并返回它的 handle；否则原地更新该卡片并返回同一个 handle。"""

    async def show_question(self, chat_id: str, view: QuestionView, handle: Handle | None) -> Handle:
        """同 show_progress，用于问题卡片。"""

    async def send_answer(self, chat_id: str, text: str) -> None:
        """发送最终回答（Markdown）；超过渠道单条上限时由适配器拆分。"""

    async def send_notice(self, chat_id: str, text: str) -> None:
        """发送一条短的纯文本通知。"""
```

出站方法失败时抛出任意异常；`ChannelService` 捕获后按[发送失败](#发送失败)处理，不向上传播。适配器不需要定义自己的错误码。

| 对象 | 实现 | 调用方 |
| --- | --- | --- |
| `ChannelInbox` | `ChannelService`；适配器测试中的记录型 inbox | `ChannelAdapter.run` |
| `ChannelAdapter` | `FeishuAdapter`；`tests/unit/channel/` 的记录型适配器 | `ChannelService` |
| `show_progress` | | 进度卡片的首次发送与每次更新 |
| `show_question` | | 问题卡片的发送与状态更新 |
| `send_answer` | | `completed` 运行的最终回答 |
| `send_notice` | | `/new` 确认、失败通知、提示文案（见[常量与文案](#常量与文案)） |

```python
class ChannelBinding(_Model):
    """一个 Ello 会话归属的外部会话。"""

    channel: str
    chat_id: str
    session_id: str
    bound_at: AwareDatetime


class ChannelBindings(Protocol):
    """渠道绑定的持久化端口；本机实现为 storage.SqliteChannelBindings。"""

    async def load(self, channel: str) -> list[ChannelBinding]:
        """该渠道的全部绑定，按 bound_at 升序。"""

    async def bind(self, binding: ChannelBinding) -> None:
        """写入一条绑定；同一 session_id 已有绑定时覆盖。

        Raises:
            ValueError: session_id 对应的会话不存在（外键约束）。
        """
```

| 方法 | 调用方 |
| --- | --- |
| `load` | `ChannelService.start` 建立内存索引 |
| `bind` | 外部会话的第一条消息、`/new`、当前会话已不存在时的重建 |

一个外部会话的**当前会话**是它 `bound_at` 最大的那条绑定。更早的绑定仍然有效：它们决定旧会话的输出发往哪里（见[绑定](#绑定)）。会话被删除时绑定随外键级联删除。

### ChannelService（`channel/service.py`）

```python
class ChannelService:
    """把一个外部渠道接入 Engine：维护绑定、过滤发送者、转交输入、镜像运行。

    实现 ChannelInbox（交给适配器）与 SessionHook（交给 Engine）。
    """

    def __init__(
        self,
        adapter: ChannelAdapter,
        bindings: ChannelBindings,
        *,
        cwd: Path,
        agent: str,
        allowed_senders: frozenset[str],
        clock: Callable[[], float] = time.monotonic,
    ) -> None:
        """Raises: ValueError: allowed_senders 为空。"""

    async def start(self, engine: Engine) -> None:
        """载入绑定、绑定 Engine、启动适配器任务。必须在 engine.start() 之前调用；重复调用抛 RuntimeError。"""

    async def stop(self) -> None:
        """取消适配器任务；等待各会话的出站任务发完已结束运行的卡片与回答，最长 FLUSH_TIMEOUT 秒，然后取消。幂等。"""

    # ChannelInbox
    async def on_message(self, message: ChannelMessage) -> None: ...
    async def on_answer(self, answer: ChannelAnswer) -> None: ...

    # SessionHook（Engine 的会话钩子）
    def attach(self, session_id: str, definition: AgentDefinition) -> SessionObserver: ...   # definition 不使用
    def closed(self, session_id: str, *, deleted: bool) -> None: ...
```

| 参数或方法 | 调用方或消费方 |
| --- | --- |
| `adapter`、`bindings` | 见端口 |
| `cwd`、`agent` | 新会话的 `Engine.create(cwd=, agent=)`：claw 入口传容器内的 workspace 与 profile 的默认定义 |
| `allowed_senders` | 白名单；claw 入口传 `FeishuConfig.allowed_open_ids` |
| `clock` | 节流与耗时；测试注入可前进的假时钟 |
| `start`、`stop` | claw server 入口（见[启动与停止](#启动与停止)） |
| `on_message`、`on_answer` | `ChannelAdapter.run` |
| `attach`、`closed` | Engine 的会话钩子 |

### 常量与文案

| 常量 | 值 | 含义 |
| --- | --- | --- |
| `NEW_COMMAND` | `"/new"` | 开启新会话的命令 |
| `PROGRESS_INTERVAL` | 2.0 s | 同一张进度卡片两次更新的最小间隔；终态更新不受限制 |
| `CARD_DELAY` | 3.0 s | 本渠道发起、没有工具调用的运行，持续这么久之后才出现进度卡片 |
| `RECENT_STEPS` | 8 | 进度卡片显示的最近工具调用数 |
| `RECENT_MESSAGES` | 256 | 入站去重记住的最近 message_id 数 |
| `FLUSH_TIMEOUT` | 5.0 s | `stop` 与会话关闭时等待出站发完的上限 |
| `RECONNECT_MAX_DELAY` | 60 s | 适配器任务重连的最大退避 |

不加配置项：节流间隔与渠道的限流有关，由适配器联调时确认后改常量；其余值没有按部署调整的调用方。

通知文案是本模块的常量（`channel/notices.py`），中文，因为外部会话的读者是用户本人：

| 常量 | 文案 | 场景 |
| --- | --- | --- |
| `NOTICE_NEW` | `已开启新会话。` | `/new` |
| `NOTICE_RECREATED` | `原会话已不存在，已开启新会话。` | 当前会话无法打开后重建 |
| `NOTICE_UNSUPPORTED` | `暂不支持这种消息，请发送文字。` | `text is None` |
| `NOTICE_LOCKED` | `会话正被另一个进程使用，请稍后再试。` | `SessionLockedError` |
| `NOTICE_REJECTED` | `消息未被接受：{message}` | 其他 `ElloError`，`message` 为安全文案 |
| `NOTICE_FAILED` | `运行失败：{message}（{code}）` | `failed` 运行 |
| `NOTICE_QUESTION_CLOSED` | `这个问题已经结束。` | 按钮回答的请求已不再挂起 |

## 行为规则

### 启动与停止

claw server 入口的顺序（与 [daemon](daemon.md#本机-serve-的启动与收尾) 一致的部分不重复）：

```text
build(CLAW, paths) -> await assembly.store.recover()
channel = ChannelService(adapter, assembly.channel_bindings, cwd=..., agent=..., allowed_senders=...)
engine = Engine(assembly.deps, assembly.state, hooks=(assembly.memory, channel))   # 记忆关闭时去掉 memory
await channel.start(engine)        # 载入绑定，建立 chat_id <-> session_id 的内存索引，启动适配器任务
await engine.start()               # 打开有待交付输入的会话；attach 时绑定已在内存中
await assembly.schedules.start(engine)
... controller.run(engine) ...
await assembly.schedules.stop()
await engine.drain(...) / stop()   # drain 期间 Channel 照常收消息、镜像运行
await channel.stop()               # 发完已结束运行的卡片与回答
await assembly.close()
```

- `start` 必须在 `engine.start()` 之前：Engine 启动时打开的会话会立即开始运行，它们的 `attach` 需要已载入的绑定。
- 适配器任务：`await adapter.run(self)`。抛出（`CancelledError` 除外）或正常返回时记 warning，按 1、2、4…最多 `RECONNECT_MAX_DELAY` 秒退避后重新调用；一次 `run` 持续超过 `RECONNECT_MAX_DELAY` 后退避复位。适配器的失败不影响 Engine、传输层和其他入口。
- `stop`：取消适配器任务并等待它结束；之后的观察回调只更新状态，不再唤醒出站。各会话的出站任务在 `FLUSH_TIMEOUT` 内发完已结束运行的终态卡片与回答，超时后取消。
- drain 期间到达的消息照常 `submit`：Engine 持久化并返回 accepted，输入在下次启动时交付（[Engine 的停止与 drain](engine.md#停止与-drain)）。Engine 已停止、Channel 尚未停止的窗口内，`submit` 抛 `ServerDrainingError`，只记日志、不回复。

### 白名单

`on_message` 与 `on_answer` 第一步检查 `sender_id in allowed_senders`。不在白名单中时丢弃，不回复，记一条 info 日志（`channel`、`chat_id`、`sender_id`）：不让陌生人确认机器人的存在；日志中的 `sender_id` 是部署者查到自己 open_id、填进白名单的途径。

- 没有通配符：claw 的安全边界要求 IM 只接受白名单发送者（[宏观架构 §3.5](../design/architecture.md#35-claw-profile)），`allowed_senders` 为空时构造即失败。
- 群聊中按每条消息的发送者判断：白名单成员正常使用，其他成员的消息被丢弃。

### 绑定

- 每个外部会话在任一时刻有一个当前会话，入站消息和文字回答都进入它。
- 绑定只在三处写入，都发生在新建会话之后：外部会话的第一条消息、`/new`、当前会话打开时得到 `SessionNotFoundError` 或 `SessionInvalidError`。写入顺序为 `active = await engine.create(cwd=, agent=)` → `await bindings.bind(...)` → 更新内存索引 → 提交输入。
- 旧绑定保留：`/new` 之前的会话之后发生的运行（它的定时任务、后台任务完成后的新一轮、它在 App 中被继续使用）仍发往原外部会话。用户在那里设的提醒，到期时仍然出现在同一个聊天里。
- 会话删除时绑定随外键级联删除；内存索引中残留的条目无害：入站只看当前会话（打开时得到 `SessionNotFoundError` 即重建），已删除的会话不会再有运行。`closed(id, deleted=True)` 时从索引移除。
- 绑定表是权威数据，不能从会话记录重建；丢失时下一条消息开启新会话。

### 入站

`on_message` 在该 `chat_id` 的 `asyncio.Lock` 内处理（每个外部会话一把锁，按到达顺序；不同外部会话并行）：

1. 白名单（见上）。
2. 去重：`message_id` 在最近 `RECENT_MESSAGES` 个已处理的 ID 中时丢弃。渠道事件至少投递一次；跨重启的重复由 Engine 按 `input_id` 去重（[Engine 的幂等](engine.md#交付语义)），内存去重负责同一进程内 `/new` 和文字回答这类不经过输入队列的重复。
3. `text is None`：回复 `NOTICE_UNSUPPORTED`。`text.strip()` 为空：丢弃。
4. `/new`：`text.strip()` 等于 `NEW_COMMAND`，或以 `NEW_COMMAND` 加空白开头。新建并绑定会话，回复 `NOTICE_NEW`；命令之后还有文字时，把它作为新会话的第一条输入提交（同第 6 步）。旧会话不被中断，它正在进行的运行照常结束并发往本外部会话。
5. 当前会话有挂起的问题：文字作为回答处理（见 [request_user_input 的投递与回收](#request_user_input-的投递与回收)），不提交为输入。
6. 提交：`active = await engine.open(session_id)`（没有当前会话时先新建并绑定），`await active.submit(text, kind="steer", input_id=f"{adapter.name}:{message_id}")`。

用 steer：在 IM 里补充的话应当尽快被模型看到，与 TUI、App 运行中回车的默认行为一致（[Engine 的输入队列](engine.md#接口)）。

第 6 步的失败：

| 异常 | 行为 |
| --- | --- |
| `SessionNotFoundError`、`SessionInvalidError`（打开当前会话时） | 新建并绑定会话，回复 `NOTICE_RECREATED`，把本条消息提交到新会话 |
| `SessionLockedError` | 回复 `NOTICE_LOCKED` |
| `ServerDrainingError` | 只记日志 |
| 其他 `ElloError`（例如 `InvalidInputError`、`ImageInputUnsupportedError`） | 回复 `NOTICE_REJECTED`，`message` 为该错误的安全文案 |
| 未知异常 | `logger.exception`，回复 `NOTICE_REJECTED`，`message` 为 `InternalError` 的安全文案 |

`send_notice` 本身失败时只记 warning。`on_message` 从不抛出：适配器的接收循环不因为一条消息失败而中断。

### 出站镜像

`attach(session_id, definition)` 为每个会话返回同一种观察者。观察者在每次回调时用内存索引查 `session_id`，不属于本渠道的会话直接返回；查找发生在回调时而不是 `attach` 时，因为 `/new` 先 `create`（触发 `attach`）后 `bind`。回调是同步的，只更新会话的跟踪状态并唤醒出站任务，不做 IO、不抛异常（`SessionObserver` 的约定）。

**镜像范围**：已绑定会话中的每一轮运行，不论它由谁发起：本渠道的消息、定时任务、后台任务完成通知、App 中的输入。外部会话是这个会话的家，Channel 不按来源过滤，也不需要 Engine 记录输入来源。

**折叠规则**（`channel/tracker.py`，每个会话一个跟踪对象，持有当前轮的可变草稿和尚未发完的已结束轮）：

| 观察到 | 变化 |
| --- | --- |
| `record`：`run.started` | 新的一轮：`state = "running"`，记下开始时刻 |
| `record`：本轮第一条 `message(user / tool 消息)` | `metadata[INPUT_ID_METADATA]` 中没有以 `f"{adapter.name}:"` 开头的 ID 时，`trigger` = 第一个 user 消息 文本的第一行，截取前 100 字符；否则 None |
| `emit`：`ToolCalled` | 追加 `ToolStep(call_id, display, "running")`，`tool_calls += 1` |
| `emit`：`ToolFinished` | 对应步骤：`outcome = "retry"` 的 tool 消息 或 `outcome != "success"` 为 `failed`，否则 `done` |
| `record`：`message(assistant 消息)` | 其中 正文 文本按顺序拼接，非空时成为本轮的候选回答 |
| `request_user_input` 的挂起与结束 | 见[问题](#request_user_input-的投递与回收)；挂起期间 `state = "waiting"` |
| `record`：`run.ended` | `completed` / `failed` / `cancelled` 原样成为终态；`interrupted` 不会在这里出现（它只由 resume 修补写入，早于 `attach`）；`failed` 时 `error = ErrorInfo(code=error_code, message=error_message)` |

其他记录和事件（`model.stream`、compaction、`session.updated`）不改变视图：进度卡片不展示流式文本，更新只由状态变化驱动，这是节流有效的前提。

**进度卡片何时出现**：本轮满足任一条件时才发送卡片，否则只发最终回答。

- `trigger` 非 None（非本渠道发起，需要从一开始就说明来源）；
- `tool_calls > 0`；
- `state == "waiting"`；
- 运行已持续 `CARD_DELAY` 秒；
- 终态为 `failed`。

本渠道发起、没有工具调用、几秒内答完的运行因此只有一条回答，不会每句话都附一张卡片。

**节流**：

- 第一次满足出现条件时立即发送（`show_progress(handle=None)`）。
- 之后的状态变化标记为脏；距上一次发送不足 `PROGRESS_INTERVAL` 时合并，到期后以最新状态发送一次。中间状态可以被跳过，最终状态一定被发送。
- 终态立即发送，不等间隔。
- `elapsed` 在发送时计算；没有状态变化时不为刷新耗时而更新。

**最终回答**：终态卡片发出之后：

- `completed`：候选回答非空时 `send_answer(chat_id, text)`；为空时（例如最后一步只调用了工具）不发。
- `failed`：`send_notice(NOTICE_FAILED)`。卡片原地更新不会产生通知，失败需要让用户知道。
- `cancelled`：只更新卡片为“已中断”（或者本轮没有卡片时什么也不发）。中断由用户发起，不需要通知。

**出站任务**：每个已绑定且有运行的会话一个 `asyncio.Task`，循环“等待唤醒或节流到期 → 读取最新状态 → 发送”。同一会话的发送因此串行：同一轮内卡片先于回答，前一轮的终态卡片和回答发完之后才处理下一轮，同一张卡片不会被并发创建或更新。不同会话互不等待。

### 发送失败

出站方法抛出时记 warning（`channel`、`session_id`、操作名、异常类名；不记卡片内容和凭据），然后：

| 失败的操作 | 之后 |
| --- | --- |
| 第一次 `show_progress` | 本轮不再发卡片；最终回答照常发送 |
| 更新 `show_progress` | 下一次状态变化时重试；终态更新失败不重试 |
| `show_question` | 下一次问题状态变化时重试；用户仍可以用文字回答 |
| `send_answer`、`send_notice` | 不重试 |

没有持久化的发件箱：进程崩溃时未发出的卡片更新和回答丢失，会话记录完整，App 中可见。崩溃前停在“运行中”的卡片不修补（见[不做](#不做)）。

### 会话关闭

`closed(session_id, deleted=...)`：

- 当前轮仍在 `running` 或 `waiting`（`close` 中断运行时 `run.ended(cancelled)` 已先到达，正常不会出现）时按 `cancelled` 收尾；
- 出站任务发完已结束的轮次后退出，最长 `FLUSH_TIMEOUT`；
- `deleted=True` 时从内存索引移除该会话。

会话之后被重新打开（入站消息、定时任务）时，`attach` 重新挂上观察者。

### request_user_input 的投递与回收

模型、事件与回答接口见 [request_user_input](../tools/request_user_input.md)：请求含一到三个 `UserInputQuestion`；回答是 `UserInputResponse(answers=list[list[str]])`，每题一个列表；选项题总是允许输入文字。

**挂起**：观察者的 `emit` 收到 `UserInputRequested` 时，跟踪对象记下 `QuestionView(session_id, request_id=event.request_id, questions=event.request.questions, answers=[None] * n, state="pending")`，`RunView.state = "waiting"`，并立即 `show_question(handle=None)` 发送一张新的问题卡片（不受节流限制）。问题用新消息而不是进度卡片的更新：卡片更新不产生通知，而问题需要用户注意。

**按钮回答** `on_answer(answer)`（只有单选题有按钮）：

1. 白名单。
2. 按 `answer.session_id` 找到跟踪对象，其中 `request_id` 对应的问题不是 `pending` 时回复 `NOTICE_QUESTION_CLOSED`（例如已在 App 中回答，或进程重启后请求已失效）。
3. `question` 或 `option` 越界、或该题是多选题时丢弃并记 warning（卡片由本模块生成，只可能来自伪造的回调）。
4. `answers[question] = [选项的 label]`，`show_question` 更新卡片；还有未答的问题时等待，全部答完时回收（见下）。

**文字回答**（[入站](#入站)第 5 步，当前会话有 `pending` 的问题；`/new` 不算回答）：取第一个未答的问题，`t = text.strip()`，

- 文字题（没有选项）：`[t]`；
- 单选题：`t` 是 1 起的选项编号，或与某个 label 相同（忽略大小写），选中该选项 `[label]`；否则 `[t]`（用户自己输入的回答）；
- 多选题：`t` 按逗号（`,`、`，`、`、`）与空白切分后每一段都是有效的选项编号时，选中这些选项，按选项顺序 `[label, ...]`；否则 `t` 与某个 label 相同（忽略大小写）时 `[label]`；否则 `[t]`。

然后同按钮回答的第 4 步。没有“无法匹配”的情况：选项题总是允许文字回答，不需要提示用户重选。

多选题不放按钮：一个按钮回调只能表达“点了某个选项”，勾选加确认需要卡片的表单状态，与只有一种按钮的回调格式（[飞书适配器](channels/feishu.md)）不相容；回复编号同样只需一步。

**回收**：全部问题都有回答时 `active = engine.get(session_id)`，`active.respond(request_id, UserInputResponse(answers=answers))`：

| 结果 | 行为 |
| --- | --- |
| 成功 | 不另发通知：随后的 `UserInputResolved(answered)` 更新卡片 |
| `active` 为 None，或 `RequestNotPendingError`（已在别处回答、运行已结束） | 回复 `NOTICE_QUESTION_CLOSED` |
| `InvalidParameterError` | 回复 `NOTICE_REJECTED`，`message` 为它的文案；`answers` 清空，`show_question` 恢复按钮，让用户重答 |

**结束**：观察者的 `emit` 收到 `UserInputResolved` 时，`QuestionView.state` 置为 `answered`（`answers` 取 `event.response.answers`，因此 App 中给出的回答也显示在卡片上）或 `closed`（`cancelled`），更新问题卡片去掉按钮；`RunView.state` 回到 `running` 或进入终态。进程重启后挂起的请求随中断的运行失效，旧问题卡片不再更新，点击时得到 `NOTICE_QUESTION_CLOSED`。

同一会话同时至多一个挂起的请求：工具不能并发调用（[request_user_input](../tools/request_user_input.md#工具)）。

### 并发与取消

- 入站：每个 `chat_id` 一把锁，同一外部会话的消息严格按到达顺序处理，不会因为两条消息同时到达而新建两个会话；不同外部会话并行。
- 出站：每个会话一个出站任务；跟踪状态只被观察回调（同步）和本会话的出站任务读写，两者在同一个事件循环中，读取最新状态与修改之间没有 `await`，不需要锁。
- 文字回答与按钮回答都在事件循环内同步修改 `answers`，然后才 `await` 发送；同一请求的两个回答不会交错写入。
- 取消：`stop` 取消适配器任务时，正在处理的 `on_message` 随之取消；已 accepted 的输入已经持久化，未 accepted 的由渠道重新投递或丢失（与网络中断相同）。被取消的出站任务不补发。

## 对其他模块的需求

### Engine：会话钩子

Channel 经 [Engine 的会话钩子](engine.md#会话钩子)接入，是该机制在[记忆抽取](memory.md#82-engine-的会话钩子)之后的第二个使用者。现有契约已经满足 Channel 的需要，不需要修改；Channel 依赖的是其中三点：

1. `attach` 与注册在同一个同步段内完成，驱动任务开始第一轮之前观察者已经挂上；对 `create`、`open`、`Engine.start` 打开的会话都成立。Channel 因此不会漏掉一轮运行的开头，包括 Engine 启动时立即开始交付的遗留输入。
2. 观察者按顺序收到 `ActiveSession` 处理过的每一次 `record` 与 `emit`，异常由 Engine 捕获。
3. `closed(deleted=True)` 在会话删除后调用，Channel 据此清理内存索引。

不用 `ActiveSession.subscribe` 的原因：订阅只覆盖已经打开且被订阅的会话，Channel 需要在定时任务或启动恢复打开会话的那一刻就开始观察；订阅还会在溢出时丢弃缓冲，旁路观察者则不丢。

### request_user_input

已由 [request_user_input](../tools/request_user_input.md) 满足：

1. 挂起与结束是 Agent 事件 `UserInputRequested(request_id, request)`、`UserInputResolved(request_id, outcome, response)`，经 `emit` 到达会话钩子的观察者；
2. 回答接口是同步的 `ActiveSession.respond(request_id, UserInputResponse)`：请求已结束时 `RequestNotPendingError`（B2013），回答不合法时 `InvalidParameterError`（A0004）；竞争在 `UserInputBroker` 内裁决；
3. `UserInputQuestion` 直接作为 `QuestionView.questions` 的元素类型；
4. 运行中断时发出 `UserInputResolved(outcome="cancelled")`。

### 定时任务

无需求：定时任务投递的运行在已绑定会话中按普通运行镜像，进度卡片的 `trigger` 显示投递正文的首行（`[Scheduled task …]`）。

### 存储

在同一个 SQLite 文件中新增一张表，按[迁移约定](storage.md#新增表的规则)：

| 列 | 类型 | 说明 |
| --- | --- | --- |
| `session_id` | `String(32)` PRIMARY KEY | 外键 `sessions.id`，`ON DELETE CASCADE` |
| `channel` | `String` NOT NULL | `ChannelAdapter.name` |
| `chat_id` | `String` NOT NULL | 外部会话 ID |
| `bound_at_ms` | `Integer` NOT NULL | UTC 毫秒 |

索引 `(channel, chat_id, bound_at_ms)`。实现 `SqliteChannelBindings(database)` 放在 `storage/channel_bindings.py`，迁移接在当时的 head 之后。外键要求会话的投影行先存在：`Engine.create` 返回时 `ProjectedSessionStore.create` 已提交头记录的投影，`bind` 在它之后。

### 装配根

- `Profile` 增加 `channels: bool`：`LOCAL` 为 False，`CLAW` 为 True。为 False 时，用户配置中出现 `[channels.*]` 则 `build` 抛 `ValueError`，消息以配置文件路径开头。
- `Assembly.channel_bindings: SqliteChannelBindings`，用同一个 `Database` 构造；消费方是 claw server 入口。
- claw server 入口：`[channels.feishu]` 存在时才构造 `ChannelService`，启动与停止顺序见[启动与停止](#启动与停止)。构造适配器与真实客户端的部分见[飞书的联调清单](channels/feishu.md#联调清单)，在联调之前标注 `TODO(联调)` 并以明确的错误拒绝启动。

## 文件布局

```text
ello/
├── channel/
│   ├── __init__.py          # 公共导出（见上）
│   ├── models.py            # _Model、ChannelMessage、ChannelAnswer、RunState、ToolStep、RunView、QuestionView、Handle
│   ├── ports.py             # ChannelInbox、ChannelAdapter、ChannelBinding、ChannelBindings
│   ├── notices.py           # 通知文案常量
│   ├── tracker.py           # 每会话的跟踪对象：折叠规则、卡片出现条件、节流判断（纯状态，无 IO）
│   ├── service.py           # ChannelService：绑定、白名单、入站、观察者、出站任务、常量
│   └── feishu/              # 飞书适配器，见 channels/feishu.md
├── storage/
│   ├── schema.py            # channel_bindings 表
│   ├── channel_bindings.py  # SqliteChannelBindings
│   └── migrations/versions/ # 新增一个 revision：channel_bindings
├── config/settings.py       # ElloConfig.channels（ChannelsConfig）
└── assembly/
    ├── profiles.py          # Profile.channels
    └── build.py             # [channels.*] 的 profile 检查；Assembly.channel_bindings
```

不删除代码：当前没有 Channel 的实现。

## 测试要点

`tests/unit/channel/`：真实 Engine（`ScriptedCompletion`；`ProjectedSessionStore(JsonlSessionStore)` 加 `SqliteStateRepository`，临时目录）、`SqliteChannelBindings`（同一个临时数据库）、记录型适配器（记下每次出站调用，可注入失败）、可前进的假时钟。断言经公共接口：记录型适配器的调用序列、`Engine.records`、`bindings.load`。节流与折叠的细粒度用例直接向 `attach` 返回的观察者喂构造好的记录与事件，不经过模型。

- 正常：
  - 第一条消息新建会话并绑定，模型收到原文，`send_answer` 收到回答；第二条消息进入同一会话，模型请求中有第一轮的历史；
  - 一轮含 3 个工具调用：一次 `show_progress(handle=None)`，之后的更新复用同一 handle，最后一次为 `completed`，然后 `send_answer`；
  - 本渠道发起、无工具调用、瞬间完成的运行：没有 `show_progress`，只有 `send_answer`；
  - `/new` 后新会话没有旧历史，`bindings.load` 有两条；`/new 你好` 把“你好”作为新会话的第一条输入；
  - 定时任务（`ScheduleService` 加假时钟 `tick()`）投递到已绑定会话：卡片的 `trigger` 以 `[Scheduled task` 开头，回答发往该会话绑定的 `chat_id`；两个外部会话各自的任务互不串扰；
  - `/new` 之后旧会话的定时任务仍发往原 `chat_id`；
  - 运行中再发一条消息：作为 steer 在下一次模型请求前交付，同一张卡片继续更新。
- 节流（喂观察者）：时钟不动时连续 50 个 `ToolCalled`/`ToolFinished`，然后 `run.ended`：恰好一次创建、一次终态更新；时钟每步前进 `PROGRESS_INTERVAL` 时更新次数 ≤ 步数 + 1；最后一次更新的视图是终态；`CARD_DELAY` 之前完成的纯文本运行没有卡片，之后才完成的有。
- 边界：同一 `message_id` 投递两次只提交一次（Engine 中只有一条输入，`/new` 只建一个会话）；同一 `chat_id` 并发两条首条消息只建一个会话；不属于本渠道的会话（App 新建）的运行不产生任何出站调用；`text is None` 回复 `NOTICE_UNSUPPORTED`；空白文本无回复。
- 非法输入：白名单外的发送者——没有出站调用、没有新会话、没有绑定，日志含其 `sender_id`；白名单外的按钮回答被丢弃；越界的 `option` 被丢弃；`allowed_senders` 为空时构造抛 `ValueError`。
- request_user_input（构造 `UserInputRequested`/`UserInputResolved` 喂观察者，`respond` 用 fake；该工具实现后改为端到端）：挂起时发送问题卡片、进度卡片为 `waiting`；按钮回答后提交 `answers=[["PostgreSQL"]]`；单选题文字“2”选中第二个选项、“postgresql”匹配 label、其他文字原样提交；多选题“1，3”选中第一与第三项、“1 x”原样提交；两道题逐题推进，答完才调用 `respond`；`respond` 抛 `RequestNotPendingError` 时回复 `NOTICE_QUESTION_CLOSED`，抛 `InvalidParameterError` 时回复 `NOTICE_REJECTED` 并清空 `answers`；`UserInputResolved(answered)` 由别处给出时卡片显示其回答；`/new` 之后旧问题卡片的按钮仍回答旧会话；运行中断后问题卡片去掉按钮。
- 下游失败：
  - 当前会话已被删除：下一条消息回复 `NOTICE_RECREATED`，进入新会话；
  - `SessionLockedError`：回复 `NOTICE_LOCKED`，不新建会话；
  - 当前会话的执行目录被删除（`Engine.open` 抛出 `SessionNotFoundError`/`SessionInvalidError` 以外的错误）：回复 `NOTICE_REJECTED`，不新建会话，`/new` 之后恢复正常；
  - 第一次 `show_progress` 抛错：本轮没有更新调用，`send_answer` 照常；`send_answer` 抛错：不重试，下一轮正常；
  - 适配器 `run` 抛错一次：按退避重新调用，期间 Engine 的其他会话照常运行；
  - `failed` 运行：终态卡片带错误码，随后 `send_notice` 含 `NOTICE_FAILED`。
- 取消：`stop` 时一轮已结束、回答未发：`FLUSH_TIMEOUT` 内发出；适配器任务被取消并结束；运行中 `interrupt` 后终态卡片为 `cancelled`，没有 `send_answer` 与 `send_notice`。

不需要 `make test-live`：Channel 不改变模型请求路径、provider、工具或 compaction；飞书的真实连接属于联调（[飞书的联调清单](channels/feishu.md#联调清单)）。

## 不做

- 其他 IM 渠道：本期只有飞书。端口按飞书的需要定义；第二个渠道出现时按它的真实差异调整。
- 渠道能力协商、插件式渠道注册表、多租户：只有一个渠道、一个部署者；能力差异（例如不能原地更新）由适配器自己降级。
- 进度卡片展示流式文本：每个增量都更新卡片会立刻撞上渠道的限流，最终回答一次发出。
- 图片与文件输入：需要渠道的资源下载接口，属于联调之后的扩展；届时给 `ChannelMessage` 增加字段，兼容现有端口。
- 回复引用原消息、话题内回复：个人助理以私聊为主，消息顺序已经表达对应关系。
- 持久化发件箱、修补崩溃前停在“运行中”的卡片：只有进程被强制杀死时出现，drain 与 stop 会写出终态；修补需要再存一张卡片表。
- 在 IM 中中断运行（`/stop`、卡片上的停止按钮）：第一版在 App 中中断；需要时作为新的命令加在入站规则中，不改端口。
- Engine 记录输入来源：Channel 以 `input_id` 前缀识别自己发起的运行，不需要新字段。
