# 协议 v1

状态：已实现，以下各项除外，它们随各自的模块实现：`session.fork`、`session.export`（会话操作）、`session.respond` 与 `interactive`（request_user_input）、`tool_mode`（Code Mode）、`schedule.*`（定时任务）、`memory.*` 与握手的 `capabilities`（Memory）、`config.read`（App）、stream-json 的头与样例（`ello -p`）；`ServerContext` 的 `store`、`user_config_path`、`schedules` 随这些方法加入。本文件是 Client 与 Server 之间 JSON-RPC 契约的唯一权威位置：envelope、握手、方法、通知、错误映射、工具渲染和生成物。`ello -p --output-format stream-json` 的行格式见 [stream-json](stream-json.md)。

发布之前没有外部使用者，v1 允许破坏性修改，不保留兼容层，也不新建 v2。

## 职责与边界

`ello_server/protocol/` 拥有：

- JSON-RPC 2.0 envelope 与薄 codec：请求 ID、方法路由、params 校验、结果编码、错误映射（ADR-0017）；
- 每个连接的协议状态：握手、订阅、广播监听、请求并发与取消规则（`ProtocolConnection`）；
- 方法表与通知表：每个方法的 params、result、处理函数和消费方；
- 只为协议存在的少量模型：envelope、握手、方法的 params 与组合结果（`SessionReadResult`、`ModelList`、`ConfigView`、`ServerInfo` 等）。领域模型（`SessionEvent`、`SessionSnapshot`、`SessionSummary`、`Schedule`、`SkillList`、Memory 模型）直接作为 payload，不另建 DTO；
- `make schema` 的 Python 侧：从方法表导出 JSON Schema 与 fixtures。

不负责：

- WebSocket 监听、TLS、帧收发、ping/pong、慢连接断开（[传输层](../modules/transport.md)，`ello_server/transport/`）；它实现本文件的 `Peer` 端口；
- token 的校验实现（远端认证，实现本文件的 `Authenticator` 端口）；
- 会话、队列、快照、订阅、中断的领域语义（[Engine](../modules/engine.md)）；列表与投影（[存储设计](../modules/storage.md)）；fork、export、delete 的规则（[会话操作](../modules/session-ops.md)）；定时任务与 Memory 的行为（各自的模块文档）；
- 进程生命周期与 Launcher（[daemon 与 Launcher](../modules/daemon.md)）；Client 侧的请求关联、重连和会话状态 reducer（[TS Client](../modules/client.md)）。

依赖：

```text
transport ──Peer──> protocol.ProtocolServer / ProtocolConnection
protocol ──> engine（Engine、ActiveSession、SessionEvent、SessionSnapshot）
         ──> storage（StateRepository：list_sessions、get_session、subscribe）
         ──> session（fork_session、export_*、记录模型）
         ──> schedule（ScheduleService 与模型）
         ──> agent（ToolRegistry、list_skills、UserInput、UserInputResponse）
         ──> config（ElloConfig，只作为 config.read 的 payload 类型）
         ──> errors
```

`protocol/` 不导入 `transport/`、`assembly/`、`daemon/`；进程入口（daemon、claw server）从 `Assembly` 和 `Engine` 构造 `ServerContext` 交给它。会话钩子（记忆、Channel、Trace；`SessionHook.attach(session_id, definition)`）由入口直接传给 Engine，协议层不经过它，也不向 Client 暴露。`config/` 原本只被装配根导入，`protocol/` 是第二个导入方，只用它的模型类型。

## 线格式

- 每个 WebSocket 文本帧是一条完整的 JSON-RPC 2.0 消息（UTF-8）。不使用二进制帧、不分片拼接、不支持 batch（数组）。本机是 Unix socket 上的 WebSocket，远端是 WSS，两者的消息完全相同。
- 方向：Client 只发送请求；Server 发送响应与通知。v1 没有 Server 发往 Client 的请求：需要用户应答的场景以会话状态表达（见[待应答请求](#待应答请求)）。Client 发来的通知（没有 `id`）被忽略。
- 方法名与通知名为 `<命名空间>.<动作>`，小写加下划线。
- 请求 `id` 为字符串或整数，由 Client 保证在连接内唯一；Server 不检查重复。

```python
class Request(ProtocolModel):
    jsonrpc: Literal["2.0"]
    id: str | int
    method: str
    params: dict[str, JsonValue] = {}     # 省略等于 {}；按方法表的 params 模型校验


class Response(ProtocolModel):
    jsonrpc: Literal["2.0"] = "2.0"
    id: str | int
    result: JsonValue                     # 按方法表的 result 类型编码


class ErrorResponse(ProtocolModel):
    jsonrpc: Literal["2.0"] = "2.0"
    id: str | int | None                  # 请求无法解析出 id 时为 null
    error: ErrorInfo


class Notification(ProtocolModel):
    jsonrpc: Literal["2.0"] = "2.0"
    method: str
    params: JsonValue                     # 按通知表的 payload 类型编码
```

`ProtocolModel` 是 `extra="forbid"`、`json_schema_serialization_defaults_required=True` 的基类（沿用现有定义）。
### 错误对象

```python
# ello_server/errors/__init__.py（由 protocol/models.py 移入，Engine 事件同样使用）
class ErrorInfo(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid", json_schema_serialization_defaults_required=True)

    code: ErrorCode
    message: str                          # 安全文案；可调整、可国际化
    data: JsonValue = None                # 只有下表列出的错误码非空

    @classmethod
    def of(cls, error: ElloError) -> Self: ...   # code、message、data 取自 error
```

`ElloError` 增加 `data: JsonValue` 属性（缺省 None），子类按需覆盖。Client 只根据 `code` 和 `data` 分支，不解析 `message`。事件中的 `ErrorInfo`（`model.retrying`、`compaction.failed`）`data` 恒为 null。

| 错误码 | `data` | 消费方 |
| --- | --- | --- |
| `A0010` | `{"protocol_version": int, "server_version": str}` | Launcher 的版本不兼容提示（[daemon](../modules/daemon.md#launcher)）；App 连接状态 |
| `B2012` | `{"sessions": OpenSession[]}`（见 [server.info](#serverinfo)） | `ello daemon stop` 被拒绝时列出活动会话 |

### 帧大小

| 常量 | 值 | 约束 |
| --- | --- | --- |
| `MAX_INBOUND_FRAME` | 32 MiB | Server 接受的单帧上限（传输层设为 websockets 的 `max_size`）。一条含多张 3.75 MB 图片（base64 后约 5 MB）的输入能完整通过 |
| `MAX_OUTBOUND_FRAME` | `2 * EXPORT_MAX_BYTES + 1 MiB`（129 MiB） | Server 发出的单帧上限，也是 Client 必须接受的上限（TS Client 与 App 桥接的 `max_message_size`）。`session.export` 的 JSONL 内容最多 64 MiB，JSON 转义（引号、反斜杠）最多使其翻倍；Markdown 中的控制字符转义为 `\u00XX` 可能超过这个估计，由传输层的 `Peer.send` 检查兜底（[传输层的帧上限](../modules/transport.md#帧上限)） |
| `READ_PAGE_BYTES` | 16 MiB | `session.read` 一页记录的 JSON 字节上限（见 [session.read](#sessionread)） |

### 并发、顺序与取消

- 同一连接上的请求并发处理：`ProtocolConnection` 为每个请求创建一个 task，在途请求上限 `MAX_INFLIGHT = 64`；达到上限时 `receive` 等待，传输层的读循环随之停止读取，形成背压。
- 响应不保证按请求顺序到达，Client 按 `id` 关联。保证的顺序只有两条：`session.create`、`session.subscribe` 的响应先于该订阅的第一条 `session.event`；同一订阅的 `session.event` 按 revision 递增。
- 连接关闭时：方法表中类别为“读”的请求 task 被取消；类别为“写”的请求以 `asyncio.shield` 运行到结束，结果丢弃。断线因此不会打断已开始的持久化（输入入队、fork 复制、删除、压缩）。
- Server 不设请求超时；JSON-RPC 没有取消请求的方法。长操作的停止经领域方法完成：运行与手动压缩、`shell.run` 用 `session.interrupt`；`fs.search` 的过期结果由 Client 丢弃。
- `peer.send` 抛 `PeerClosedError`（连接已关闭或被写超时中止）：请求 task 丢弃结果并结束；订阅转发 task 关闭该订阅并结束；广播 task 结束。连接本身的收尾由传输层调用 `aclose` 完成，发送方不另行处理。
- `peer.send` 抛 `FrameTooLargeError`（编码后超过 `MAX_OUTBOUND_FRAME`，什么都没有写出，连接保持）：响应改为 `InternalError`（`A0001`）的错误响应；订阅转发 task 关闭该订阅并发送 `session.unsubscribed(overflow)`；广播通知丢弃。三处都记 error 日志（方法或通知名、会话 ID、字节数）。正常数据不会触发它：输入、单条记录与 `session.read` 的页都远小于上限。

## 握手

连接建立后的第一条请求必须是 `handshake`。

```python
class HandshakeParams(ProtocolModel):
    protocol_version: int                 # Client 支持的协议版本；v1 为 1
    token: SecretStr | None = None        # 远端连接的 bearer token；本机连接忽略


class Capability(StrEnum):
    MEMORY = "memory"                     # Memory 服务已装配（memory.* 可用）


class Handshake(ProtocolModel):
    protocol_version: Literal[1] = 1
    server_version: str                   # ello_server.__version__
    git_commit: str | None                # 构建时写入的完整 commit；源码检出中运行时为 null
    daemon_id: str                        # 本次进程启动的标识；本机 = 实例锁中的 daemon ID
    ello_home: str | None                 # realpath(ELLO_HOME)；远端连接为 null
    capabilities: list[Capability]
```

`Capability` 与 `capabilities` 字段随 Memory 一起实现：`memory` 是它唯一的成员，在此之前握手没有这个字段。

| 字段 | 消费方 |
| --- | --- |
| `protocol_version` | Launcher 与 TS Client 的版本判断 |
| `server_version`、`git_commit` | `ello daemon status`；`ello -p` 的 stream-json 头（[stream-json](stream-json.md)） |
| `daemon_id` | TS Client：与上一次连接不同时丢弃全部订阅状态并重新订阅（Engine 的 revision 不持久化）；`ello daemon stop` 核对锁文件 |
| `ello_home` | Launcher 校验连上的 daemon 属于自己解析出的 `ELLO_HOME`（[daemon](../modules/daemon.md#launcher)）。远端不返回：服务器路径不发给远端 Client |
| `capabilities` | App 决定是否显示记忆面板 |

规则：

1. `params` 校验失败：`A0002`，关闭连接。
2. 远端连接：`authenticator.authenticate(params.token)`；`token` 缺失为 `A0005`，无效为 `A0009`，过期为 `A0008`；返回错误后关闭连接。本机连接不认证。
3. `params.protocol_version != 1`：`A0010 PROTOCOL_UNSUPPORTED`，`data` 带 Server 的协议版本与 Server 版本，关闭连接。认证在版本检查之前：未认证的远端 Client 拿不到版本信息。
4. 握手完成前收到其他方法：`A0005`（文案 `Handshake required`），关闭连接。连接建立后 `HANDSHAKE_TIMEOUT = 10 s` 内没有完成握手：关闭连接。
5. 握手完成后再次 `handshake`：`A0004`，连接保持。
6. 握手成功后，`ProtocolServer` 把连接加入广播集合（见[通知](#通知)）。

“关闭连接”指响应写出后以 WebSocket 1008（policy violation）关闭。`git_commit` 来自打包时生成的 `ello_server/_build_info.py`（`GIT_COMMIT`），不存在时为 null；Server 不在运行时调用 `git`。

```python
class Authenticator(Protocol):
    """远端连接的认证端口；远端认证设计实现 bearer token 版本。"""

    async def authenticate(self, token: str | None) -> None:
        """Raises: UnauthorizedError（A0005）、TokenInvalidError（A0009）、TokenExpiredError（A0008）。"""
```

`UnauthorizedError`、`TokenInvalidError`、`TokenExpiredError`、`ProtocolUnsupportedError` 是 `errors/` 中新增的 `ElloError` 子类。`Authenticator` 定义在 `protocol/`（端口由消费方定义，ADR-0014）。

### 本机与远端连接

`Peer.remote` 由传输层给出：Unix socket 连接（含 App 桌面版经 Tauri 桥接的连接）为 False，TCP 上的 WebSocket 为 True。远端连接的额外限制（远端 Client 不能借定义路径读取服务器文件，也不能绕过用户配置的模型档案）：

| 方法 | 限制 | 错误 |
| --- | --- | --- |
| `session.create(agent=)` | 只接受定义名，不接受以 `/` 开头的路径 | `A0006` |
| `session.create(model=)`、`session.update(model=)` | 只接受档案名或角色名，不接受 `provider:model` | `A0006` |
| `server.shutdown` | 不可用 | `A0006` |

执行目录不另加限制：claw profile 的 `EnvironmentFactory` 已把执行目录限定在 workspace 内。
## 方法

“类别”决定断线时的取消规则；“幂等”表示 Client 不确定请求是否到达时可以用相同参数重发，不产生第二次效果。Channel 与定时任务在 Server 进程内直接调用 Engine，不经过协议，因此不列为消费方。

| 方法 | 类别 | 幂等 | 消费方 |
| --- | --- | --- | --- |
| `handshake` | — | — | 全部 Client |
| `session.create` | 写 | 否 | TUI 启动与 `/new`；App 草稿的第一次发送；`ello -p` |
| `session.list` | 读 | 是 | TUI resume picker；App Sidebar |
| `session.subscribe` | 读 | 是 | TUI resume；App 打开会话；`ello -p --resume`；断线重连 |
| `session.unsubscribe` | 读 | 是 | TUI 切换会话；App 离开会话视图 |
| `session.read` | 读 | 是 | TUI 与 App 补齐 transcript、向上分页；`/rewind` 选择目标 |
| `session.input` | 写 | 是（`input_id`） | TUI、App 提交；`ello -p` |
| `session.interrupt` | 写 | 是 | TUI Ctrl+C/Esc；App 中断按钮与 Esc；`ello -p` 的 SIGINT |
| `session.respond` | 写 | 是（重发得到 `B2013`） | TUI 与 App 的问题面板（[待应答请求](#待应答请求)） |
| `session.update` | 写 | 是 | TUI `/model`、`/effort`、`/rename`；App 模型与 effort 选择器、重命名；`ello -p --model` |
| `session.compact` | 写 | 否 | TUI `/compact` |
| `session.fork` | 写 | 否 | TUI `/fork`、`/rewind`；App 分叉与编辑重发 |
| `session.export` | 读 | 是 | TUI `/export`；App 导出 |
| `session.delete` | 写 | 是（重发得到 `B2001`） | TUI resume picker；App 会话菜单 |
| `shell.run` | 写 | 否 | TUI `!shell` |
| `fs.search` | 读 | 是 | TUI 与 App 的 `@file` 补全 |
| `model.list` | 读 | 是 | TUI `/model` 面板；App 模型选择器与图片入口的禁用判断 |
| `skill.list` | 读 | 是 | TUI `$skill` 补全与 `/skills` |
| `config.read` | 读 | 是 | App 只读设置 |
| `server.info` | 读 | 是 | `ello daemon status`；TUI 取 `default_agent` |
| `server.shutdown` | 写 | 是 | `ello daemon stop` |
| `schedule.list`、`schedule.create`、`schedule.update`、`schedule.delete` | 读、写、写、写 | 是、否、是、是 | App 定时任务（[定时任务](../modules/schedule.md#协议方法与通知)） |
| `memory.*` | 见 [Memory 方法](#memory) | — | App 记忆面板；TUI `/memory` |

`session_id` 在所有 `session.*` 方法中是必填的字符串参数，下文不再重复。打开会话失败的错误（`B2001` 不存在、`B2007` 记录损坏、`B2009` 被另一个写入者占用、`B2011` Server 已停止）对每个经 `Engine.open` 的方法都适用，下文记为“打开错误”。

### session.create

```python
class SessionCreateParams(ProtocolModel):
    cwd: str | None = None                # 绝对路径；None 时取 profile 的 default_cwd
    agent: str | None = None              # 定义 ref；None 时取 profile 的 default_agent
    model: str | None = None              # 模型 ref；None 时取定义中的模型
    tool_mode: ToolMode = "native"        # Code Mode；写入头记录，会话内不变（[Code Mode](../modules/code-mode.md#工具模式)）
    interactive: bool = True              # False 时不暴露需要用户应答的工具；写入头记录，会话内不变（见“交互会话”）
```

结果：`SessionSnapshot`（[Engine](../modules/engine.md#快照)）。连接同时订阅该会话，之后的事件以 `session.event` 到达，与 `session.subscribe` 相同。

- `cwd` 为 None 且 profile 没有 `default_cwd`（本机）：`A0003`。不是绝对路径：`A0004`。
- `engine.create(cwd=Path(cwd), agent=, model=, tool_mode=, interactive=)`。执行目录不存在或不是目录（`FileNotFoundError`、`NotADirectoryError`，来自 `EnvironmentFactory`）、定义不存在或非法（`FileNotFoundError`、`ValueError`，来自 `DefinitionCatalog.load`）、项目配置非法（`ValueError`，来自 `runtime_for`）：协议层在 `engine.create` 外逐一捕获这三类来源，转为 `InvalidParameterError`（`A0004`），`message` 为原异常文案（含路径与出错的键；持有 token 的 Client 就是所有者，路径不需要隐藏）。模型 ref 无法解析：`ModelConfigError`（`A0004`）。drain 期间：`B2011`。远端限制见上表。
- 然后 `snapshot, subscription = active.subscribe()`，响应写出后开始转发订阅。
- 不幂等：重发得到第二个会话。TS Client 不自动重发它。

`model_settings` 不在 create 中：需要非默认 effort 时，Client 在 create 之后调用 `session.update`。`tool_mode`、`interactive` 远端同样接受。

### 交互会话

非交互入口（`ello -p`）的会话不暴露需要用户应答的工具（第一个是 `request_user_input`），因为没有人能回答，挂起会让运行永远不结束。

- **谁裁剪**：Agent 装配。工具类声明 `requires_user = True`；`create_agent(interactive=False)` 在按 `tool_mode` 装配之前，从定义选择的工具中去掉这些工具（[Agent 架构 §3.1](../design/agent.md#31-创建入口)）。协议层与 Engine 只传递参数。
- **模型看到什么**：去掉之后的清单，与定义没有选择该工具时完全相同：native 模式下它不在工具列表中，Code Mode 下它不是程序中的函数，`run_code` 的说明也不列出它；不加占位说明。使用说明属于工具自己的描述，内置定义的提示词不点名它，因此去掉工具不留下悬空的指引。
- **持久化**：`SessionHeader.interactive: bool = True` 写入头记录，会话内不变；旧记录没有该字段时为 True（兼容扩展，格式版本仍为 1）。resume 取头记录的值，没有覆盖参数；fork 复制它；快照的 `interactive` 取自头记录。放在头记录而不是会话参数或连接上：工具清单在会话内稳定（prompt cache 前缀不变），同一会话的多个 Client 看到同一个工具集。
- **跨入口打开**：TUI、App 打开 `ello -p` 创建的会话时它仍不交互（需要提问能力时新建会话）；`ello -p --resume` 一个交互会话时，模型提问由 `ello -p` 中断处理（[stream-json](stream-json.md#一次运行)）。
- Channel、定时任务经 `Engine.create` 的缺省值创建交互会话。

### session.list

params：`cwd: str | None = None`、`agent: str | None = None`、`cursor: str | None = None`、`limit: int = 50`。结果：`SessionPage`（[存储设计](../modules/storage.md#staterepositorystoragerepositorypy)）。

- 过滤语义见[会话操作](../modules/session-ops.md#列表)；`cwd` 先 `Path(cwd).resolve(strict=True)`，路径不存在时按原字符串查询。
- `list_sessions` 的 `ValueError`（limit 不在 1..200、cursor 不合法）：`A0004`。

### session.subscribe

结果：`SessionSnapshot`。`engine.open(session_id)` 后 `active.subscribe()`；错误为打开错误，以及打开时执行环境或定义失败的 `A0004`（同 create 的转换）。

- 同一连接再次订阅同一会话：关闭旧订阅（不发送 `session.unsubscribed`），返回新快照。旧订阅残留的事件由 Client 按 `revision <= snapshot.revision` 丢弃。
- 订阅被 Engine 结束时（`Subscription.closed` 为 `overflow` 或 `session_closed`）发送 `session.unsubscribed`（见[通知](#通知)）。
- 没有 `last_revision` 参数：Engine 不保留事件回放缓冲，重连一律取新快照（[Engine](../modules/engine.md#revision)）。

### session.unsubscribe

结果：`{}`。关闭本连接对该会话的订阅；没有订阅时同样返回 `{}`。不发送 `session.unsubscribed`。
### session.read

```python
class SessionReadParams(ProtocolModel):
    session_id: str
    before: int | None = Field(default=None, ge=1)   # 只返回 seq < before 的记录；None 表示从末尾开始
    limit: int = Field(default=200, ge=1, le=1000)


class SessionReadResult(ProtocolModel):
    records: list[SessionRecord]          # 按 seq 升序；是 seq < before 的最后 limit 条
    displays: dict[str, ToolDisplay]      # 本页 ToolCallPart 的 tool_call_id -> 通用展示
    summaries: dict[str, str]             # 本页 ToolReturnPart 的 tool_call_id -> 结果摘要（摘要为 None 的不列出）
    has_more: bool                        # 本页最早一条之前还有记录
```

- 不打开会话、不加锁：`engine.records(session_id)` 读取后切片（v1 每页读一次全部记录；需要按 seq 范围读取时再给 `SessionStore` 加参数）。未打开的会话同样可读。
- 一页的 `records` 序列化后超过 `READ_PAGE_BYTES` 时从最早一端截掉，`has_more = True`；至少返回一条。
- `displays`、`summaries` 由 `ServerContext.tools.describe_call(part, cwd)`、`describe_result(part)` 计算（`cwd` 取头记录），与实时 `tool.called`、`tool.finished` 使用同一入口（ADR-0022）；未知工具只给出工具名。Code Mode 的 `run_code` 结果中的嵌套调用（`nested_calls(result)`）同样按各自的 `tool_call_id` 列入两张表，与实时 `tool.called(parent=…)` 一致。调用与结果落在不同页时，各页只含自己那一侧，Client 合并。
- Client 的用法：订阅得到快照后 `read(before=snapshot.seq + 1)` 取最近一页；之后的记录经 `record` 事件到达，两者按 `seq` 去重；向上滚动时以已加载的最早 `seq` 作为 `before`。
- 错误：`B2001`、`B2007`。

### session.input

```python
class SessionInputParams(ProtocolModel):
    session_id: str
    input_id: str = Field(min_length=1, max_length=128)   # Client 生成；重发复用同一个
    kind: InputKind = "steer"
    content: UserInput                    # str | list[UserContent]，Pydantic AI 原生 JSON
```

结果：`{}`，表示已持久化（accepted），不等待交付或运行。`engine.open` 后 `active.submit(content, kind=, input_id=)`。

- 输入 part 就是 Pydantic AI 的 `UserInput`：文本为字符串或 `{"kind": "text-content", ...}`，图片为 `{"kind": "binary", "data": <base64>, "media_type": "image/png"}` 或 `{"kind": "image-url", "url": ...}`。schema 允许 `UserContent` 的全部成员，Server 按 [Agent 架构 §5.4](../design/agent.md#54-用户输入与图片) 校验，其余种类为 `A0004`。没有文件引用 part：`@file` 只在正文中插入 `@<相对路径>` 文本，由模型自行读取。
- 幂等：同一 `input_id` 同内容重发返回 `{}`，不重复交付；同 id 不同内容为 `A0004`。
- 错误：打开错误；`A0004`（格式非法、同 id 不同内容）；`B2010`（当前模型不接受图片）。
- 空闲时 `steer` 与 `follow_up` 都开始新一轮；运行中前者在下一次模型请求前交付，后者在本轮结束后交付（[Engine](../modules/engine.md#交付语义)）。

### session.interrupt

```python
class SessionInterruptParams(ProtocolModel):
    session_id: str
    run_id: str | None = None             # 只中断这一次运行；None 表示当前在做的任何事


class SessionInterruptResult(ProtocolModel):
    withdrawn: list[QueuedInput]          # 被撤回的未交付用户输入，按接收顺序
```

- 会话未打开（`engine.get` 为 None）：返回空列表，不打开会话。
- 否则 `active.interrupt(run_id=)`（[Engine 的中断](../modules/engine.md#中断)）：`run_id` 不是当前运行（运行已结束、下一轮已开始）时什么也不做，返回空列表；否则撤回全部未交付的用户输入、取消当前运行。`run_id` 为 None 时同样取消手动压缩与 `shell.run`。
- 不等待终态：运行结束经 `record(run.ended)` 与 `status.changed` 到达。
- 撤回的输入只在本响应中返回：发起中断的 Client 把它们放回输入框，其他 Client 看到 `queue.changed` 为空。
- 没有错误码（未知会话同样返回空列表）。重发时运行已结束或 `run_id` 已不是当前运行，返回空列表。

### session.update

params：`model: str | None = None`、`model_settings: SessionModelSettings | None = None`、`title: str | None = Field(default=None, min_length=1, max_length=80)`。结果：`SessionParams`。

- `active.update(model=, model_settings=, title=)`；全为 None 时直接返回当前参数。模型与设置从下一次模型请求起生效（[Engine 的切换](../modules/engine.md#切换)）。
- `title`：TUI `/rename` 与 App 的重命名。写入 `session.updated` 后自动标题不再覆盖它；其他 Client 经 `record(session.updated)` 与 `session.changed` 看到新标题。
- 错误：打开错误；`A0002`（`title` 为空或超过 80 个字符）；`A0004`（模型 ref 无法解析）；`A0006`（远端的 `provider:model`）。

### session.compact

params：`instructions: str | None = Field(default=None, max_length=4000)`。结果：`{}`，在压缩完成后返回；进度与结果经 `compaction.started`、`context.compacted`、`compaction.failed` 事件到达。

错误：打开错误；`B2002`（有活动运行）；`B2008`、`B2006`、`C1xxx`（压缩失败）；`B2003`（被 `session.interrupt` 取消）；`B2011`（drain 期间）。

### session.fork

params：`before: int | None = None`。结果：新会话的 `SessionSummary`（`fork_session(ctx.store, session_id, before=)` 后 `state.get_session(header.id)`）。新会话不被打开，Client 需要时 `session.subscribe`。

错误：`B2001`、`B2007`、`A0004`（`before` 不是合法边界）、`B2002`（`before` 为 None 且最后一次运行未结束）。`get_session` 因投影提交失败抛 `SessionNotFoundError` 时返回 `A0001`（[会话操作](../modules/session-ops.md#行为)）。rewind 是 Client 的组合：`session.read` 选出目标 → `session.fork(before=seq)` → 订阅新会话并回填输入框（[会话操作](../modules/session-ops.md#rewind)）；没有 `session.rewind`。

### session.export

params：`format: ExportFormat`。结果：`{"format": ExportFormat, "content": str}`。

- `records = await engine.records(id)` 后在 `asyncio.to_thread` 中渲染（大会话的渲染不阻塞事件循环；记录不可变，可以跨线程）；`export_markdown` 使用 `ServerContext.tools`。
- `content` 的 UTF-8 字节数超过 `EXPORT_MAX_BYTES`（64 MiB）：`A0004`，文案见[会话操作](../modules/session-ops.md#协议需求)。
- 错误：`B2001`、`B2007`、`A0004`。

### session.delete

结果：`{}`。`engine.delete(session_id)`，规则见[会话操作](../modules/session-ops.md#delete)。错误：`B2001`、`B2002`（有活动运行；Server 不自动中断）、`B2009`。删除运行中的会话由 Client 分两步：`session.interrupt`，等 `status.changed(idle)` 后再 `session.delete`。删除后订阅者收到 `session.unsubscribed(session_closed)`，全部连接收到 `session.changed(summary=null)`。
### shell.run

```python
class ShellRunParams(ProtocolModel):
    session_id: str
    command: str = Field(min_length=1)
    timeout: int = Field(default=120, ge=1, le=600)   # 秒
```

结果：`ShellResult`（[Engine 的 shell 命令](../modules/engine.md#shell-命令)），命令结束、输出已追加或已排队后返回：

```python
class ShellResult(_Model):                # engine/models.py
    id: str                               # "shell:<uuid4 hex>"；记录 metadata 中的键
    exit_code: int
    text: str                             # 交给模型的全文
    delivery: Literal["history", "queued"]
```

`engine.open` 后 `active.run_shell(command, timeout=)`。命令立即在会话的执行环境中 `bash -c`（与前台 `bash` 工具相同的环境变量与每流 30 000 字节上限），不等待运行结束，也不占用运行锁。结束后按会话状态交付：

- **空闲**：输出作为一条只含 `UserPromptPart` 的 `ModelRequest` 追加进历史，**不开始运行**，模型在下一轮看到它（Claude Code 的 `!`）。`delivery = "history"`。
- **运行中**：输出作为 `shell_output` 队列项交给 Agent，与 steer 在同一边界交付：当前 blocking 工具调用全部结束、配对结果追加之后，下一次模型请求之前，合进该次交付的那一条 `ModelRequest`。它从不插在 `ToolCallPart` 与其结果之间。它不让 Loop 在模型给出最终回答后继续请求；运行结束时仍未交付的（最终回答、失败、取消），在运行收尾时作为一条 `ModelRequest` 追加进历史，不开始新请求。`delivery = "queued"`。
- **手动压缩中**：等压缩结束后按空闲处理。

交付的请求在 `metadata` 中带 `{"input_ids": [..., "shell:<id>"], "shell": {"shell:<id>": {"command": ..., "exit_code": ...}}}`；Engine 驱动的运行中 `parts` 与 `input_ids` 按位置一一对应，TUI 据此把对应的 part 渲染为命令块。TUI 先用响应里的 `text` 显示命令块；`delivery = "queued"` 时，带同一 `id` 的记录到达后替换它。其他 Client 只在记录到达时看到它。

- **中断**：`session.interrupt(run_id=None)` 取消正在执行的命令（进程组终止，调用方得到 `B2003`）；带 `run_id` 的中断不影响命令。已排队的 shell 输出**不撤回**，在被取消的运行收尾时进入历史：撤回针对的是还没交给模型、可以编辑重发的用户草稿；shell 命令已经执行，它的输出描述工作区里已发生的变化，撤回会让模型不知道这些副作用，用户也无法“重发”它（重跑会重复副作用）。与后台任务完成通知的处理相同。
- 多条命令可以并发执行，各自独立交付。非零退出码不是错误。错误：打开错误；`B2102`（超时，进程组已终止，不交付）；`B2003`（被中断取消，不交付）；`B2011`。

### fs.search

```python
class FsSearchParams(ProtocolModel):
    cwd: str | None = None                # 绝对路径；None 时取 profile 的 default_cwd
    query: str = Field(default="", max_length=1024)   # `@` 之后的文本，可以是 `../x`、`src/`、`/abs/path`
    limit: int = Field(default=50, ge=1, le=200)


class FsSearchResult(ProtocolModel):
    paths: list[str]                      # POSIX 分隔符；目录以 `/` 结尾；形式与 query 一致（相对 cwd，可含 `../`，或绝对路径）
    truncated: bool                       # 列出的条目达到上限或超时，结果可能不完整
```

`@file` 补全只需要这一个方法；按 `cwd` 而不是 `session_id` 查询，因为 App 的草稿会话在第一次发送前还没有会话 ID。`environment = ctx.environment(Path(cwd))`，结束时 `aclose()`。两种模式：

**列目录**（`query` 为空、含 `/`、或等于 `.`、`..`）：在最后一个 `/` 处拆为 `dir_part` 与 `name_part`（`.`、`..` 视为 `./`、`../`，空 query 的 `dir_part` 为空）。

1. `base = normpath(cwd / dir_part)`；`dir_part` 以 `/` 开头时为绝对路径。不解析符号链接，路径按用户输入的写法返回。
2. `environment.files.list(base, depth=1)`，最多 `FS_LIST_MAX_ENTRIES = 5000` 条，超过时 `truncated = True`。`base` 不存在、不是目录或无权读取时 `paths = []`。
3. 候选是 `base` 下的条目，以及 `..`（`dir_part` 为空或以 `../` 结尾、`base` 有上级目录且在允许范围内时；`src/../` 这样的候选没有意义）。以 `.` 开头的条目只在 `name_part` 以 `.` 开头时出现；`.git` 不出现。不应用 `.gitignore`：这是用户在主动浏览一个目录。
4. 按 `name_part` 匹配（不区分大小写）：前缀、包含、子序列三组；组内目录在前，再按字典序。结果为 `dir_part + 名称`，目录加 `/`。

例：`cwd = /repo/app`，`query = "../"` 返回 `../../`（如果允许）、`../app/`、`../lib/`、`../README.md`…；`query = "../li"` 返回 `../lib/`；空 query 返回 `../` 与 `app` 下的一层条目。

**递归**（其他 `query`）：

1. `environment.commands.run("rg --files --hidden --glob '!.git' | head -n 50001", timeout=5)`：遵守 `.gitignore`，包含隐藏文件，排除 `.git/`；只取前 `FS_SEARCH_MAX_FILES + 1 = 50 001` 行，多出的一行表示被截断。超时（`TimeoutError`）时 `paths = []`、`truncated = True`。
2. 候选是这些文件，以及它们在 `cwd` 下的各级上级目录（加 `/`）。
3. 依次取：名称包含 `query`、路径包含 `query`、`query` 是路径的子序列；组内按路径长度、再按字典序；合并后取前 `limit` 个。

**范围**：

- 本机连接不限制：完全信任执行，模型的 `bash`、`read` 本来就能访问执行目录之外的路径，限制在项目根之内会挡住 monorepo 中引用相邻项目的常见用法。
- 远端连接：`realpath(base)` 必须位于 `ServerContext.default_cwd`（claw 的 workspace 根）之内，否则 `paths = []`；位于 workspace 根时不提供 `..`。

Client 接受一个目录项后把它填回输入并继续补全（query 变为该目录），接受文件项后关闭浮层。每次请求都重新列出，不缓存、不 watch。错误：`A0003`（`cwd` 为 None 且没有 `default_cwd`）、`A0004`（`cwd` 不是绝对路径、不存在或不是目录）。

### model.list

```python
class ModelInfo(ProtocolModel):
    name: str                             # 档案名
    image_input: bool
    reasoning_effort: ReasoningEffort | None   # 档案的默认 effort；None 表示 provider 默认


class ModelList(ProtocolModel):
    models: list[ModelInfo]               # 用户配置中的全部档案，按 name 排序
    roles: dict[str, str | None]          # {"primary": 档案名, "auxiliary": 档案名}，含项目层覆盖
```

params：`cwd: str | None = None`；给出时 `roles` 合并该执行目录的项目层配置（`ServerContext.config_for(environment)`），否则只用用户层。

- `ModelInfo` 由 `ModelProfile.info(name)` 构造：只含这三个字段，凭据、`base_url`、`http_headers` 不出现在结果中。
- Client 判断当前会话模型是否接受图片：`ref = snapshot.params.model`；`ref` 是 `roles` 的键时取 `roles[ref]`，再在 `models` 中按名称查找；找不到（`provider:model` 形式）时视为接受图片。
- 错误：`A0004`（`cwd` 非法或项目配置非法）。

### skill.list

params：`cwd: str | None = None`（None 时取 `default_cwd`；都没有时只列出用户级 skill）。结果：`SkillList`（[Skill](../modules/skills.md#31-数据类型)，领域模型直接作为 payload，`path` 序列化为字符串）。每次请求经 `list_skills(environment, ctx.user_dir)` 重新读取。错误：`A0004`（`cwd` 非法）。

### config.read

```python
class ConfigView(ProtocolModel):
    user_path: str                        # 用户层配置文件
    project_path: str | None              # 项目层配置文件；不存在或没有给出 cwd 时为 null
    user: ElloConfig                      # 用户层
    effective: ElloConfig                 # 合并项目层之后的生效配置
```

params：`cwd: str | None = None`。

- `api_key` 是 `SecretStr`，JSON 中为 `"**********"`；`http_headers` 的值在序列化前替换为 `"**********"`（`ConfigView.redacted(config)`），只保留键名。
- App 比较 `user` 与 `effective` 标出来自项目层的值；不做逐字段的来源追踪（[配置](../modules/config.md#合并算法)）。
- 只读：v1 没有 `config.write`。错误：`A0004`。

### server.info

```python
class OpenSession(ProtocolModel):
    session_id: str
    cwd: str
    title: str | None
    status: SessionStatus


class ServerInfo(ProtocolModel):
    default_agent: str                    # profile 的默认定义 ref
    default_cwd: str | None               # profile 的默认执行目录；本机为 null
    sessions: list[OpenSession]           # Engine 中已打开的会话，按打开顺序
```

| 字段 | 消费方 |
| --- | --- |
| `default_agent` | TUI `session.list(agent=)` 的缺省值（[会话操作](../modules/session-ops.md#列表)） |
| `default_cwd` | App 远端连接：不显示执行目录选择器，`session.create` 不传 `cwd` |
| `sessions` | `ello daemon status` 的 `N open, M running`；`server.shutdown(reject)` 的 `data` |

`OpenSession` 由 `ActiveSession.snapshot()` 的对应字段构造。

### server.shutdown

params：`mode: Literal["reject", "drain", "force"] = "reject"`。结果：`{}`，在停止请求登记后立即返回；之后连接以 1001 关闭。

- 语义见 [daemon](../modules/daemon.md#对协议与传输层的需求)：`reject` 在同一同步段内检查 `engine.list()` 中是否有 `status.state != "idle"` 的会话，有则 `B2012`（`data.sessions` 为这些会话的 `OpenSession`），否则 `controller.request("drain")`；`drain`、`force` 直接登记。
- `ServerContext.shutdown` 为 None（没有 `ShutdownController` 的入口）或远端连接：`A0006`。

### schedule

`schedule.list`、`schedule.create`、`schedule.update`、`schedule.delete` 的 params、result、错误与通知由[定时任务](../modules/schedule.md#协议方法与通知)定义，本文件只收录进方法表与 schema。`schedule.fired` 的 payload 是 `{type, schedule, fire}`，不带投递输入的 ID：Channel 不再需要它识别定时任务的运行。参数校验失败按本文件的统一规则为 `A0002`。

### memory

`memory.list`、`memory.read`、`memory.write`、`memory.delete`、`memory.dream`、`memory.dreams`、`memory.restore` 与通知 `memory.changed`、`memory.dream_finished` 的 params、result 与错误由 [Memory](../modules/memory.md#72-协议需求) 定义，payload 直接使用其 Pydantic 模型。协议层的统一规则：

- `ServerContext.memory` 为 None 时 `capabilities` 不含 `memory`，全部 `memory.*` 返回 `B2306`，不发送记忆通知；`server.info` 不另设 `memory` 字段。
- params 的 Pydantic 校验失败一律 `A0002`（包括 `TopicDraft` 的字段约束），语义检查失败为 `A0004`。
- 本机与远端提供相同的方法。

`memory.*` 随 Memory 的实现进入方法表、schema 与 fixtures；在此之前方法表中没有它们，不写占位处理函数。

### 待应答请求

需要用户应答的工具（目前只有 [request_user_input](../tools/request_user_input.md)）不使用 JSON-RPC 的 Server→Client 请求，而是会话状态：挂起中的请求属于 `ActiveSession`，进入快照，以会话事件发布，任意 Client 经普通请求应答。这样 Client 断开重连、多个 Client 同时在线、Channel 回答都走已有的快照与订阅，不需要按连接重发请求或维护连接到请求 ID 的映射。

模型的权威位置：`PendingRequest`、快照 `requests`、`request.opened`/`request.resolved` 在 [Engine 的待应答请求](../modules/engine.md#待应答请求)；`UserInputRequest`、`UserInputResponse` 与回答的校验规则在 [request_user_input](../tools/request_user_input.md#参数)。协议层把它们原样作为 payload。

规则：

- **持久化等待**：请求与连接无关；Client 断开不影响它，重连后从快照的 `requests` 看到它。问题与回答的事实是该工具调用的 `ToolCallPart` 与 `ToolReturnPart`，随会话记录持久化；挂起状态本身不持久化。daemon 重启时运行被修补为 `interrupted`，工具调用以“可能已执行”的失败结果配对，请求随之失效（[进程停止与恢复](../tools/request_user_input.md#进程停止与恢复)）。
- **第一个有效回答生效**：见下面的 `session.respond`。其他 Client 收到 `request.resolved` 后关闭面板。
- **取消**：`session.interrupt` 取消运行时，挂起的请求以 `request.resolved(cancelled)` 结束，工具结果按取消配对。
- **无人应答**：不设超时。
- **非交互会话**：工具不出现（见[交互会话](#交互会话)），因此不会有请求。
- Channel 在进程内调用同一个 `ActiveSession.respond(request_id, response)`。

### session.respond

```python
class SessionRespondParams(ProtocolModel):
    session_id: str
    request_id: str = Field(min_length=1)
    response: UserInputResponse           # 第二种请求出现时改为与 PendingRequest.params 对应的判别联合
```

结果：`{}`，表示回答已生效：`request.resolved(answered)` 已发布（同一连接上它先于响应到达）。

- `active = engine.get(session_id)`；None 时抛 `RequestNotPendingError`。不打开会话：未打开的会话没有挂起请求，为回答而 resume 一个会话没有意义（与 `session.interrupt` 相同）。
- 否则 `active.respond(request_id, response)`。
- 错误：`B2013`（会话未打开、请求不存在、已被回答或已取消）；`A0004`（回答与问题不对齐，`message` 给出题号与原因；请求仍挂起，可以重答）；`response` 的 JSON 形态错误在 params 校验时得到 `A0002`。
- 幂等：重发时请求已解决，得到 `B2013`；Client 不确定第一次是否到达时，`B2013` 与 `request.resolved` 的到达都表示请求已结束。不加幂等 ID：回答只能生效一次，由请求状态而不是请求 ID 去重。
- 类别为写：连接关闭时处理以 `asyncio.shield` 完成（它是同步的，实际上不会被打断）。远端同样接受。

## 通知

| 通知 | params | 发送给 | 消费方 |
| --- | --- | --- | --- |
| `session.event` | `SessionEvent`（[Engine](../modules/engine.md#session-领域事件)） | 订阅了该会话的连接 | TUI、App 的会话 reducer；`ello -p` 逐行输出 |
| `session.unsubscribed` | `{session_id, reason: "overflow" \| "session_closed"}` | 该订阅所在的连接 | TS Client：`overflow` 时重新订阅；`session_closed` 时重新订阅，得到 `B2001` 则显示“会话已删除” |
| `session.changed` | `{session_id, summary: SessionSummary \| null}` | 全部已握手的连接 | App Sidebar 实时更新（创建、标题、状态、删除）；TUI resume picker 打开期间 |
| `schedule.changed`、`schedule.deleted`、`schedule.fired` | 定时任务的事件模型 | 全部已握手的连接 | App 定时任务列表（[定时任务](../modules/schedule.md#协议方法与通知)） |
| `memory.changed`、`memory.dream_finished` | Memory 的事件模型 | 全部已握手的连接（Memory 已装配时） | App 记忆面板 |

- **会话事件的连续性**：同一订阅内 revision 严格递增，但不保证连续：Engine 在消费者落后时合并相邻的 `model.stream` 增量，合并后的事件携带较新的 revision。Client 用记录的 `seq` 判断是否漏收：订阅之后 `record` 事件的 `seq` 从 `snapshot.seq + 1` 起连续（`prune` 记录不发布，跳过的 seq 恰是它们）。漏收只可能来自 Server 缺陷，Client 重新订阅即可。
- **`session.changed`**：`StateRepository.subscribe(listener)` 在每次投影提交后回调 `session_id`（[存储设计](../modules/storage.md#会话变化监听)）；`ProtocolServer` 对每个 `session_id` 串行地 `get_session`，得到 `SessionNotFoundError` 时 `summary = null`（已删除），然后广播。同一会话在刷新进行中再次提交时只补一次刷新，最后广播的一定是最新状态。因为来源是投影提交，create、fork、标题、运行开始与结束、删除都覆盖；exec 进程的写入不在 daemon 中提交，不产生通知。
- **广播队列**：每个连接一个有界队列（256 条），由一个 task 逐条 `peer.send`。溢出时以 1013（try again later）关闭该连接，Client 重连后重新 `session.list`。广播事件量很小（每次增删改、每次运行开始与结束），溢出只出现在连接已经卡死时。
- **会话事件的背压**：每个订阅一个 task，`async for event in subscription: await peer.send(...)`。`peer.send` 在传输层发送队列满时等待，于是落后连接的事件留在 Engine 的 `Subscription` 缓冲中合并，超过 `SUBSCRIPTION_BUFFER` 时订阅以 `overflow` 结束，Client 重新订阅取新快照（architecture §7 慢 Client）。
## 错误映射

错误码规则与编号见[错误码规范](../modules/error-codes.md)。codec 只在一处（`protocol/errors.py` 的 `error_response(exc, request_id)`）把异常转为 `ErrorResponse`：

| 情况 | 错误 | 连接 |
| --- | --- | --- |
| 帧不是 JSON、不是对象、是数组（batch）、envelope 校验失败 | `A0002`，`id` 尽量取自帧，取不到为 null | 保持 |
| 方法名不在方法表中 | `A0011 METHOD_NOT_FOUND` | 保持 |
| params 的 Pydantic 校验失败 | `A0002`，`message` 为第一条错误的位置与原因 | 保持 |
| 握手失败、握手前的其他方法 | `A0002`、`A0005`、`A0008`、`A0009`、`A0010`（见[握手](#握手)） | 关闭 |
| 远端限制 | `A0006` | 保持 |
| 处理函数抛出 `ElloError` | 它的 `code`、`message`、`data` | 保持 |
| 处理函数抛出其他异常 | `InternalError`（`A0001`，文案 `Internal server error`）；traceback 只写 Loguru，不进入响应 | 保持 |

- 领域层抛出的非 `ElloError`（`ValueError`、`FileNotFoundError` 等）由各处理函数按本文件的规定显式转为 `InvalidParameterError`；没有规定的一律走最后一行，不做宽泛的 `except ValueError`。
- 运行被接受之后的失败不是 JSON-RPC 错误：运行以 `record(run.ended)` 结束，`status = "failed"` 时带 `error_code` 与 `error_message`，取消为 `cancelled`（[Session 的记录格式](../modules/session.md#记录格式)）。重连后从记录中同样可见。

## 工具渲染

`ToolReturnPart.metadata` 是工具的类型化输出（文本输出的工具为 null）；后台工具被接受时固定为 `{status: "accepted", task_id}`；失败结果的 `content` 固定为 `{code, message}`，metadata 为 null。

内置工具的参数与输出 schema 生成到 `api/schema/v1/tools.schema.json`，`@ello/protocol` 导出 `BuiltinTools` 类型，按工具名索引 `input`（`ToolCallPart.args`）与 `output`（`ToolReturnPart.metadata`）。Client 只在工具名是内置工具、且 input/output 通过校验时做富渲染；其余情况（未知工具、校验失败、`outcome = "failed"`、`retry-prompt`）一律用 `display`、`summary` 和状态做通用渲染，永不报错。

`display` 与 `summary` 是派生数据，不落盘：实时调用经 `tool.called`、`tool.finished` 事件到达，回放的历史经 `session.read` 的 `displays`、`summaries` 到达，两者都由 `ToolRegistry.describe_call/describe_result` 计算。TUI 如何按工具名渲染见 [TUI §5](../modules/tui.md#5-工具卡片与-diff)。

Code Mode（[Code Mode](../modules/code-mode.md)）：`tool.called`、`tool.finished` 带 `parent`，嵌套调用为父调用 `run_code` 的 `tool_call_id`，顶层调用为 null；`run_code` 的 input 为 `RunCodeArgs`、output 为 `RunCodeOutput`，同样生成进 `tools.schema.json`，嵌套调用的配对 part 在 output 的 `calls` 中。运行被取消时 `run_code` 的失败结果是 `{code, message}` 规则的唯一例外：metadata 为 `{calls: [...]}`（已派发的嵌套调用），不是 null。回放 `run_code` 时为每个嵌套调用提供与实时事件相同的 `display`、`summary`。

`schedule` 工具不在 `BUILTIN_TOOLS` 中，但它的参数与输出类型同样生成进 `tools.schema.json`。生成只需要工具类，不需要实例，App 因此可以按工具名渲染任务卡片。

## 公共契约

`ello_server.protocol` 导出 `ProtocolServer`、`ProtocolConnection`、`ServerContext`、`Peer`、`PeerClosedError`、`FrameTooLargeError`、`Authenticator`、`METHODS`、`NOTIFICATIONS`、`PROTOCOL_VERSION`、`MAX_INBOUND_FRAME`、`MAX_OUTBOUND_FRAME`，以及本文件中的协议模型。

```python
class Peer(Protocol):
    """一个已建立的 WebSocket 连接；传输层实现（[传输层](../modules/transport.md#peer-的实现)）。"""

    remote: bool

    async def send(self, frame: str) -> None:
        """写入该连接的有界发送缓冲；缓冲满时等待（背压）。帧按调用顺序发出。

        Raises:
            PeerClosedError: 连接已关闭，或等待超过传输层的写超时而被中止。
            FrameTooLargeError: 编码后超过 MAX_OUTBOUND_FRAME；什么都没有写出，连接保持。
        """

    async def close(self, code: int, reason: str) -> None:
        """以 WebSocket 关闭码关闭连接；幂等，有期限（超时中止）。"""


class PeerClosedError(Exception):
    """Peer 的连接已经关闭；连接内部的控制信号，不是 ElloError。"""


class FrameTooLargeError(Exception):
    """出站帧超过 MAX_OUTBOUND_FRAME；连接内部的控制信号，不是 ElloError。"""

    size: int                             # 编码后的字节数


@dataclass(frozen=True)
class ServerContext:
    """协议处理函数需要的全部 Server 依赖；由 daemon 与 claw server 入口从 Assembly 和 Engine 构造。"""

    engine: Engine
    state: StateRepository
    store: SessionStore                   # Assembly.deps.store（fork 写入）
    environment: EnvironmentFactory       # fs.search、skill.list、config_for
    config_for: Callable[[Environment | None], Awaitable[ElloConfig]]  # 用户层，或合并该执行目录的项目层
    user_config_path: Path
    user_dir: Path | None                 # skill.list
    tools: ToolRegistry                   # session.read、session.export
    schedules: ScheduleService
    default_agent: str
    default_cwd: Path | None
    daemon_id: str
    ello_home: Path
    shutdown: ShutdownRequester | None    # daemon 的 ShutdownController 满足它；没有时 server.shutdown 为 A0006
    authenticator: Authenticator | None   # 有远端监听时提供
    # memory: MemoryService | None        随 Memory 的实现加入


class ShutdownRequester(Protocol):
    def request(self, mode: Literal["drain", "force"], *, timeout: float | None = None) -> None: ...


class ProtocolServer:
    """一个进程内的协议服务：持有广播集合，为每个连接创建 ProtocolConnection。"""

    context: ServerContext                # 传输层的 listen_tcp 据此检查 authenticator

    def __init__(self, context: ServerContext) -> None: ...
    async def start(self) -> None:        # 订阅 schedules、memory、state 的变化
    def connect(self, peer: Peer) -> ProtocolConnection: ...
    async def aclose(self) -> None:       # 取消订阅；关闭全部连接的协议状态


class ProtocolConnection:
    async def receive(self, frame: str) -> None:
        """处理一帧：解码、路由、为请求创建 task；在途请求达到 MAX_INFLIGHT 时等待。"""

    async def aclose(self) -> None:
        """连接结束：取消读类请求、等待写类请求、关闭全部订阅、离开广播集合。幂等。"""


@dataclass(frozen=True)
class Method[P: BaseModel, R]:
    name: str
    params: type[P]
    result: TypeAdapter[R]
    handler: Callable[[ProtocolConnection, P], Awaitable[R]]
    write: bool                           # 断线时 shield 到结束
    local_only: bool = False              # 远端连接得到 A0006

METHODS: Mapping[str, Method]             # 方法表：路由与 codegen 的唯一来源
NOTIFICATIONS: Mapping[str, TypeAdapter]  # 通知名 -> payload 类型
```

| 对象 | 消费方 |
| --- | --- |
| `Peer`、`ProtocolServer.connect`、`ProtocolConnection.receive/aclose` | 传输层：每个连接 `connect(peer)`，每个文本帧 `await receive(frame)`，连接结束 `await aclose()` |
| `PeerClosedError`、`FrameTooLargeError`、`MAX_INBOUND_FRAME`、`MAX_OUTBOUND_FRAME` | 传输层抛出前两者、以后两者设置 `max_size` 与出站检查；协议层的发送方捕获前两者；测试客户端的 `max_size` |
| `ProtocolServer.context` | 传输层 `listen_tcp`：没有 `authenticator` 时拒绝监听 |
| `ServerContext`、`ProtocolServer.start/aclose` | daemon 与 claw server 入口 |
| `Authenticator` | 远端认证实现；`ServerContext.authenticator` |
| `METHODS`、`NOTIFICATIONS` | codec 路由；`devtools/codegen.py`；contract 测试 |
| `PROTOCOL_VERSION = 1` | 握手；codegen；`ello -p` 的 stream-json 头 |
## 生成物

`make schema` 依次执行 `cd server && uv run codegen` 与 `pnpm --dir client codegen`；`make check` 以 `--check` 在临时目录重新生成并逐字节比较。生成物与代码一并提交。

### Python：`devtools/codegen.py`

```text
api/schema/v1/
├── protocol.schema.json     # 方法、通知、envelope、stream-json 头，共享一份 $defs
└── tools.schema.json        # 内置工具与 schedule 工具的 input/output（不变）
```

`protocol.schema.json` 用 `TypeAdapter.json_schemas` 一次生成：每个方法的 params 用 `validation` 模式（带默认值的字段在 TS 中可选），result、通知 payload 与 envelope 用 `serialization` 模式。顶层结构：

```json
{
  "title": "ElloProtocol",
  "type": "object",
  "properties": {
    "methods": {"type": "object", "properties": {"session.input": {"type": "object", "properties": {"params": {"$ref": "#/$defs/SessionInputParams"}, "result": {"$ref": "#/$defs/EmptyResult"}}, "required": ["params", "result"]}, "...": {}}},
    "notifications": {"type": "object", "properties": {"session.event": {"$ref": "#/$defs/SessionEvent"}, "...": {}}},
    "envelope": {"type": "object", "properties": {"request": {"$ref": "#/$defs/Request"}, "response": {"...": ""}, "error_response": {"...": ""}, "notification": {"...": ""}}},
    "stream_header": {"$ref": "#/$defs/StreamHeader"}
  },
  "$defs": {}
}
```

- 方法与通知按 `METHODS`、`NOTIFICATIONS` 的键排序，`$defs` 由 Pydantic 去重；Pydantic AI 的 `ModelResponse`、`ModelResponseStreamEvent`、`UserContent` 等以原生 schema 出现，不再用 `JsonValue` 代替。
- serialization 模式使用 `RequiredDefaultsSchema(GenerateJsonSchema)`：`field_is_required` 在该模式下总是返回 True。Pydantic AI 的 dataclass 不受 `json_schema_serialization_defaults_required` 影响，没有它时 `part_kind`、`event_kind` 这类判别字段在 TS 中是可选的，判别联合无法收窄。协议对外的 JSON 一律完整序列化，不使用 `exclude_none`、`exclude_defaults`（会话文件的 `exclude_none` 只用于 JSONL 落盘）。

fixtures：

```text
api/fixtures/v1/
├── methods/<method>.json        # {"request": Request, "response": Response}，每个方法至少一组，Python 生成
├── errors/<name>.json           # {"request": ..., "response": ErrorResponse}：未知方法、params 非法、版本不兼容、握手前请求、远端路径、内部错误、B2012、B2013（重复回答）
├── notifications/<name>.json    # 每种通知、每种 SessionEvent body、每种 SessionRecord kind 各一个 Notification
├── streams/<scenario>.jsonl     # 一个会话从 session.create 响应开始的全部帧，按到达顺序
├── stream-json/<scenario>.jsonl # ello -p 的 stdout 样例（头加 SessionEvent 行），由 streams 推导
├── tools.json                   # 不变
└── typescript/                  # TS 方向的样例，由 client codegen 写出
    ├── methods/<method>.json    # Client 构造的 Request
    └── tools.json
```

`streams/` 由 `devtools/scenarios.py` 用真实的 `Engine`（`FunctionModel`、临时目录上的 `JsonlSessionStore` 与 `SqliteStateRepository`）和 `ProtocolConnection`（内存 `Peer`）录制，目前录制 `tools`（改标题、一次 read 调用与回答）；`basic`、`retry`、`interrupt`、`compaction`、`image-input`、`failed`、`shell`、`question`、`question-interrupt` 随需要它们的 Client 功能补充。流中只含 `session.create` 的响应与之后的 `session.event`：其他响应与广播由不同的 task 发出，相对顺序不确定。会话 ID、运行 ID、时间戳、`cwd` 与 `daemon_id` 按出现顺序替换为固定值（`session-1`、`run-1`、`2026-01-01T00:00:00Z` 加序号秒、`/workspace`），`FunctionModel` 每个 part 只发一个增量（不触发合并），因此录制结果确定。录制的价值是让 fixture 与 Engine 的真实行为一致：Engine 的事件顺序变了，`codegen --check` 就会失败。

### TypeScript：`client/scripts/codegen.mjs`

```text
client/packages/protocol/src/
├── generated/protocol.ts    # json-schema-to-typescript 编译 protocol.schema.json（一次编译，类型不重复）
├── generated/tools.ts       # 不变
├── generated/validators.js  # Ajv standalone 生成的校验函数（esm），运行时不编译 schema
├── fixtures.ts              # TS 方向的请求样例（satisfies Params<M>）与工具样例，codegen 写入 api/fixtures/v1/typescript/
├── validate.ts              # generated/validators.js 的包装
└── index.ts                 # 手写：类型别名、派生类型与 validate
```

`index.ts` 导出：

```ts
export type { ElloProtocol, SessionEvent, SessionSnapshot, SessionRecord, SessionSummary, Handshake, ... } from './generated/protocol.js';
export type { BuiltinTools } from './generated/tools.js';
export const PROTOCOL_VERSION = 1 as const;
export type Methods = ElloProtocol['methods'];
export type MethodName = keyof Methods;
export type Params<M extends MethodName> = Methods[M]['params'];
export type Result<M extends MethodName> = Methods[M]['result'];
export type Notifications = ElloProtocol['notifications'];
export type NotificationName = keyof Notifications;
export const validate: {                     // generated/validators.js 的包装；返回 false 时 errors 为 Ajv 的错误列表
  result(method: MethodName, value: unknown): boolean;
  params(method: MethodName, value: unknown): boolean;   // contract 测试校验 TS 方向的请求
  notification(value: unknown): boolean;     // 整条 JSON-RPC 通知，按 method 分派
  envelope(value: unknown): boolean;         // 响应或通知的外层
  toolInput(name: keyof BuiltinTools, value: unknown): boolean;
  toolOutput(name: keyof BuiltinTools, value: unknown): boolean;
  readonly errors: readonly object[] | null;
};
```

校验函数在 codegen 时由 Ajv standalone（`code: {source: true, esm: true}`，`validateFormats: false`，`discriminator` 注册为无操作关键字）从 `protocol.schema.json` 与 `tools.schema.json` 生成，`codegen --check` 同样比较它。不在运行时编译：App 的 CSP 是 `script-src 'self'`，不允许 Ajv 运行时所需的 `new Function`（[TS Client](../modules/client.md)）。

json-schema-to-typescript 对同名的 validation/serialization 两个版本生成 `XxxInput`/`XxxOutput`；`index.ts` 为 Client 实际使用的名称（Params 用 Input，Result 与通知用 Output）提供不带后缀的别名。

### contract 测试

- Python（`tests/contract/test_protocol.py`）：`api/fixtures/v1/` 下每个 Python 与 TypeScript 样例按方法表的模型校验并 `dump` 回原样；加一个未声明字段时校验失败（`extra="forbid"` 的模型）；每个方法与通知至少有一个 fixture（以 `METHODS`、`NOTIFICATIONS` 的键为准）；`codegen.check` 对篡改的生成物报告漂移。
- TypeScript（`packages/protocol/src/fixtures.test.ts`）：用 `validate`（与 Client 运行时同一组生成的校验函数）按 `methods/<name>` 的 result 与 `notifications/<name>` 校验全部 Python fixtures 与 `streams/*.jsonl` 的每一帧；params 方向用 Ajv 加载 `protocol.schema.json` 校验；`fixtures.ts` 以 `satisfies` 在编译期校验。
## 文件布局

```text
server/src/ello_server/protocol/
├── __init__.py        # 公共导出（见上）
├── envelope.py        # ProtocolModel、Request、Response、ErrorResponse、Notification、EmptyResult、帧大小常量
├── handshake.py       # HandshakeParams、Handshake、Authenticator、PROTOCOL_VERSION、HANDSHAKE_TIMEOUT
├── methods.py         # 各方法的 params 与组合结果模型、通知 payload
├── routes.py          # METHODS、NOTIFICATIONS（路由与 codegen 的唯一来源；与 methods.py 分开以免处理函数与模型循环导入）
├── connection.py      # Peer、PeerClosedError、FrameTooLargeError、Method；ProtocolConnection：握手门、请求 task、MAX_INFLIGHT、订阅转发、取消规则
├── server.py          # ProtocolServer、ServerContext、ShutdownRequester；广播集合与 session.changed 刷新
├── errors.py          # error_response(exc, request_id)
├── stream_json.py     # StreamHeader
└── handlers/
    ├── session.py     # session.*
    ├── workspace.py   # shell.run、fs.search、skill.list
    ├── catalog.py     # model.list、config.read
    ├── server.py      # server.info、server.shutdown
    └── schedule.py    # schedule.*
server/src/ello_server/cli/json_lines.py   # exec --json 的过渡行格式（自 protocol/ 移入，见 Headless 执行）
server/src/ello_server/devtools/codegen.py # 改为从 METHODS、NOTIFICATIONS 生成
server/src/ello_server/devtools/scenarios.py  # 内存 Peer 与装配（单元测试与录制共用）
server/src/ello_server/devtools/fixtures.py   # 录制 methods、errors、notifications、streams fixtures
```

修改：`errors/__init__.py`（`ErrorInfo` 移入并加 `data`；`ElloError.data`；`A0010`、`A0011`、`B2013` 与对应异常类；`UnauthorizedError`、`TokenInvalidError`、`TokenExpiredError`、`InvalidParameterError` 若尚未存在）；`models/profile.py`（`ModelProfile.info(name)`）；`client/scripts/codegen.mjs`（编译单个 `protocol.schema.json`，fixtures 按子目录写出与比较）；`client/packages/protocol/src/{index,fixtures,fixtures.test}.ts`。

删除：`protocol/codec.py` 的 `run_message`、`RunMessage`、`encode_messages`、`decode_messages`、`request_error`；`protocol/models.py` 的 `RunStart`、`AgentEventMessage`、`RunResult`、`RunError`、`Usage`、各 `*Payload`、重复定义的 `CompactionTrigger`、`MessageEnvelope`、`RpcErrorResponse`；`api/schema/v1/{handshake,agent.*}.schema.json`、对应 fixtures 与 `client/packages/protocol/src/generated/{handshake,agent.*}.ts`。`cli/render.py` 的 `JsonRenderer` 改为导入 `cli/json_lines.py`。

## 测试要点

单元测试以内存 `Peer` fake（记录写出的帧，`send` 可设为阻塞）与真实 `Engine`（`FunctionModel`、`JsonlSessionStore(tmp_path)`、`SqliteStateRepository` 临时文件）装配 `ProtocolServer`，经 `receive` 发帧、读 fake 收到的帧断言。

- 正常：
  - 握手后 `session.create` → `session.input` → 收到 `session.event` 序列直到 `record(run.ended, completed)`；响应先于第一条事件；
  - 两个连接订阅同一会话，收到相同的事件序列；一个 `unsubscribe` 后另一个不受影响；
  - `session.read(before=snapshot.seq + 1)` 加之后的 `record` 事件按 seq 去重后等于 `engine.records()`；含 read 与 edit 调用的会话，`displays`、`summaries` 与实时 `tool.called`、`tool.finished` 中的相同；
  - `session.interrupt(run_id=当前)` 返回运行中排队的 steer 与 follow_up，`run.ended(cancelled)` 后会话保持空闲；另一个连接看到 `queue.changed([])`；
  - 空闲时 `shell.run("echo hi")` 返回 `delivery="history"`，出现一条 `metadata.shell` 含该 `id` 的 `ModelRequest` 记录，没有 `run.started`；下一次 `session.input` 的模型请求能看到 `hi`；
  - 运行中（`FunctionModel` 第一次响应含一个工具调用并阻塞在该工具上）`shell.run` 返回 `delivery="queued"`；第二次模型请求的最后一条 `ModelRequest` 先是工具结果配对、之后才是 shell 输出（不在调用与结果之间）；运行以最终回答结束而 shell 尚未交付时，它在 `run.ended` 之前进入历史，且没有第三次模型请求；
  - `session.create(interactive=False)` 的会话，定义选择了一个 `requires_user` 工具时，模型请求的工具列表中没有它（native 与 code 两种模式）；resume 后仍没有；快照 `interactive` 为 false；
  - 两个连接订阅同一会话，模型调用 `request_user_input` 后两者都收到 `request.opened`；第一个 `session.respond` 得到 `{}` 且 `request.resolved` 先于响应到达，第二个得到 `B2013`；`response` 不是数组的数组得到 `A0002`，与问题不对齐得到 `A0004` 且请求仍在快照中；未打开的会话得到 `B2013`；
  - `session.update(title="New")` 后 `session.changed` 的摘要标题为 `New`；
  - `fs.search` 在含 `.gitignore` 的目录中不返回被忽略的文件，`query="ap"` 时 `src/app.py` 排在 `docs/map.md` 之前；`cwd=/t/repo/app` 时 `query="../"` 含 `../` 与 `../lib/`，`query="../li"` 只返回 `../lib/`，`query="src/"` 返回 `src/` 下一层；远端连接中 `query="../"` 在 workspace 根返回空列表；
  - `session.create`、`session.fork`、`session.delete` 都使另一个已握手的连接收到 `session.changed`，删除时 `summary` 为 null；
  - `model.list` 不含 `api_key`、`base_url`、`http_headers` 中的任何值；`config.read` 的 JSON 中不出现配置里的明文 key 与 header 值。
- 边界：
  - 在途请求达到 64 时第 65 个 `receive` 等待，任一请求完成后继续；
  - 慢连接（`send` 阻塞）：会话事件在 `Subscription` 中合并，超过上限时该连接收到 `session.unsubscribed(overflow)`，另一个连接的事件不受影响；
  - `session.read` 一页超过 `READ_PAGE_BYTES` 时截掉最早的记录且 `has_more`；单条超过上限时仍返回这一条；
  - 同一连接重复订阅同一会话：只有一个订阅在转发，不发送 `session.unsubscribed`；
  - `session.interrupt` 的 `run_id` 为上一轮：空列表，新一轮不受影响；
  - `fs.search` 在超过 50 000 个文件的目录中 `truncated` 为 True；列目录模式在超过 5000 个条目的目录中 `truncated` 为 True；不存在的 `../nope/` 返回空列表；
  - 运行中排队的 shell 输出在 `session.interrupt(run_id=当前)` 后不在 `withdrawn` 中，而在 `run.ended(cancelled)` 之前进入历史；`interrupt(run_id=None)` 使执行中的 `shell.run` 得到 `B2003`。
- 非法输入：非 JSON、数组、缺 `jsonrpc` 得到 `A0002`；未知方法 `A0011`；params 多一个字段 `A0002`；握手前 `session.list` 得到 `A0005` 并关闭；`protocol_version = 2` 得到 `A0010` 且 `data.protocol_version == 1`；远端 `session.create(agent="/etc/x.md")`、`model="openai:gpt"`、`server.shutdown` 得到 `A0006`；`session.create(cwd="rel")` 得到 `A0004`；`session.input` 同 id 不同内容 `A0004`。
- 下游失败：处理函数抛 `RuntimeError("private")` 时响应为 `A0001` 且不含 `private`；`session.create` 的执行目录不存在得到 `A0004`，文案含路径；`StateRepository.get_session` 在 fork 后失败时 `A0001`；远端 `Authenticator` 抛 `TokenInvalidError` 得到 `A0009` 并关闭。
- 取消：`session.input` 处理中关闭连接，输入仍被持久化（`InputQueue` 中有它）；`fs.search` 处理中关闭连接，task 被取消、`rg` 进程组终止；`session.compact` 期间 `session.interrupt` 使 compact 得到 `B2003`；`aclose` 后没有残留 task。
- contract：见[生成物](#contract-测试)。

`make test-live`（`tests/live/test_protocol.py`，真实模型，经 `ProtocolServer` 与内存 `Peer`）：创建会话、发送一个需要 `read` 与 `edit` 的任务，事件流以 `run.ended(completed)` 结束，`usage.changed` 的 `total.input_tokens > 0`；`session.read` 回放的 `displays` 覆盖全部工具调用。经真实 socket 的验收属于[传输层](../modules/transport.md#测试要点)。

## 不做

- JSON-RPC batch 与二进制帧：没有调用方。
- Server→Client 的 JSON-RPC 请求：唯一的需求（待应答请求）以会话状态表达，见[待应答请求](#待应答请求)。
- `last_revision` 续传：Engine 不保留回放缓冲（[Engine](../modules/engine.md#revision)）。
- `session.get`：`session.subscribe` 返回快照，`session.list` 与 `session.changed` 给出摘要，没有第三个调用方。
- `session.rewind`：等于 `session.fork(before=)` 加 Client 回填（[会话操作](../modules/session-ops.md#rewind)）。
- `fs.readFile`、`fs.readDirectory`、`fs.watch`：`@file` 只需要路径；本机执行目录由系统对话框选择，远端使用 workspace。
- `config.write`：App 的设置是只读展示。
- 请求取消（`$/cancelRequest`）与请求超时：长操作经 `session.interrupt` 停止，过期结果由 Client 丢弃。
- 协议层心跳：WebSocket ping/pong 由传输层处理。
- 文件引用与 skill 引用的输入 part：`@file` 是正文中的文本；`$skill` 的插入方式由 TUI 功能设计决定，不需要新的 part。
- 握手的 `profile` 字段与版本协商：没有消费方；v1 只有一个版本。

## 对其他模块的需求

| 模块 | 需求 |
| --- | --- |
| 传输层 | 已由[传输层](../modules/transport.md)实现：`Peer` 的背压、写超时与出站帧检查；`max_size = MAX_INBOUND_FRAME`；每个连接 `connect`、每帧 `await receive`、结束 `await aclose`；二进制帧以 1003 关闭；Unix socket 连接 `remote = False`，TCP 为 True |
| Engine | `ActiveSession.interrupt(run_id=None) -> list[QueuedInput]`（撤回加取消）、`run_shell(command, *, timeout) -> ShellResult`、同步的 `snapshot()`；`Engine.create(interactive=)`、快照 `interactive`；中断后驱动任务不因残留的任务完成通知开始新一轮（[Engine 的中断](../modules/engine.md#中断)） |
| Agent 与 Session | `create_agent(interactive=)` 与 `Tool.requires_user`；`SessionHeader.interactive`；`shell_output` 队列项（[Agent 架构 §7](../design/agent.md#7-steerqueue-消息队列)） |
| Code Mode | 已由本文件收录：`session.create(tool_mode=)`、快照 `tool_mode`、`tool.called`/`tool.finished` 的 `parent`、回放嵌套调用的 `displays`/`summaries` |
| 存储 | `InputQueue.withdraw(session_id)`；`StateRepository.subscribe(listener)`（[存储设计](../modules/storage.md#会话变化监听)） |
| 装配根 | `Profile.default_cwd`；`Assembly.tools`（`ToolRegistry`，含带服务依赖的工具）；`Assembly.config_for(environment)`；入口据此构造 `ServerContext` |
| 远端认证 | 实现 `Authenticator`；token 经 `handshake.params.token` 传递（浏览器 `WebSocket` 不能设置请求头，所有 Client 走同一条路径） |
| TS Client | 以 `seq` 而不是 revision 判断漏收；`daemon_id` 变化时丢弃订阅状态；只自动重发表中标为幂等的方法；单帧上限不小于 `MAX_OUTBOUND_FRAME` |
| App 桥接 | `max_message_size`、`max_frame_size` 不小于 `MAX_OUTBOUND_FRAME` |
| Memory | 已在 [Memory §7.2](../modules/memory.md#72-协议需求) 对齐：payload 用其 Pydantic 模型，参数校验失败为 `A0002`，开关在握手的 `capabilities` |
| request_user_input | 已由 [request_user_input](../tools/request_user_input.md) 与 [Engine 的待应答请求](../modules/engine.md#待应答请求)给出：`UserInputRequest`/`UserInputResponse`、`requires_user = True`、两个 Agent 事件、`ActiveSession.respond`、`RequestNotPendingError`；本文件收录 `session.respond` 与 fixtures |
