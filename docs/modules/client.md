# TS Client

状态：已实现，以下各项除外，它们随各自的模块实现：共享命令中的 `/rewind`、`/fork`、`/export`（会话操作）与 `/memory`（Memory），`CommandHost.saveExport`、`showDocument`；`SessionState` 的 `toolMode`（Code Mode）、`interactive` 与 `requests`（request_user_input）。`@ello/client`（`client/packages/client`）是 TUI、App 与 `ello -p` 共用的纯 TypeScript Client：连接与重连、类型化请求、会话状态 reducer、工具视图模型，以及 TUI 斜杠命令与 App composer 命令共用的命令注册表。Launcher 与 `ello daemon` 命令位于同一包的 `node` 子路径，行为见 [daemon 与 Launcher](daemon.md#launcher)；协议字段见[协议 v1](../protocol/README.md)。

## 职责与边界

`@ello/client` 拥有：

- **连接**：经可注入的 `Connector` 建立文本帧通道，完成握手与 `server.info`，断线后退避重连，`daemon_id` 变化时丢弃全部会话状态并重新订阅；
- **请求**：JSON-RPC 的 ID 分配与响应关联、取消、入站帧的运行时校验、错误分类；只有 `session.input` 在重连后按原 `input_id` 重发；
- **Client 状态**：连接状态、握手、`server.info`、会话列表、已打开会话的状态（条目、工具调用、流式响应、队列、状态、用量、参数）。状态由纯 reducer 从快照、`session.read` 的页和通知折叠而成，以 `getSnapshot()`/`subscribe()` 暴露；
- **订阅生命周期**：打开、新建、切换、关闭会话；漏收、溢出、会话关闭与重连后的重新订阅；
- **工具视图模型** `toolView`：从一次工具调用的状态得到卡片数据，内置工具的 input/output 在这里校验一次；
- **命令注册表**：作用于当前会话的斜杠命令的清单、参数、可用条件与执行逻辑，以及它们使用的纯函数（rewind 目标、导出文件名、effort 解析、匹配与排序）。TUI 与 App 只实现 `CommandHost`。

不负责：

- 渲染、主题、快捷键、本地偏好与输入历史：属于 [TUI](tui.md) 与 App；
- App 的命令面板（⌘J 启动器）与 TUI 自己的外壳命令（帮助、主题、退出）：各端独有，不作用于会话；
- 协议模型、JSON Schema 与 TS 类型的生成：属于[协议 v1 的生成物](../protocol/README.md#生成物)，本包只使用 `@ello/protocol`；
- 本机 daemon 的发现、启动与 `ello daemon` 命令：属于 [daemon 与 Launcher](daemon.md)，它建立在本包的 `unixConnector` 与 `ElloClient` 之上（见 [Launcher 接入](#launcher-接入)）；
- `ello -p` 的参数、输出格式与退出码：属于 [stream-json](../protocol/stream-json.md) 与非交互入口的设计，它只使用本包的公共 API（见 [`ello -p` 的使用方式](#ello--p-的使用方式)）。

依赖：

```text
@ello/tui ─┐                          ┌─> ElloClient（connect、request、会话操作、getSnapshot/subscribe）
@ello/app ─┼─> @ello/client ──────────┼─> reduceSession（纯函数）、toolView、命令注册表、rankItems
ello -p  ──┘        │                 └─> websocketConnector（浏览器 WebSocket）
                    │  @ello/client/node：unixConnector（ws over Unix socket）、Launcher、runDaemonCommand
                    v
               @ello/protocol（生成的类型、validate、PROTOCOL_VERSION）
```

主入口只使用浏览器与 Node 都有的 API（`WebSocket`、`AbortSignal`、`crypto.randomUUID`、`queueMicrotask`），可以在浏览器、Tauri webview 与 Node 中运行；`ws` 与 `node:*` 只出现在 `node` 子路径。本包不依赖任何 UI 框架。

## 公共契约

类型全部来自 `@ello/protocol` 的生成物，下文的 `SessionSnapshot`、`SessionEvent`、`SessionRecord`、`ModelResponse`、`ToolCallPart`、`ToolReturnPart`、`RetryPromptPart`、`UserPromptPart`、`UserInput`、`QueuedInput`、`SessionStatus`、`SessionParams`、`SessionModelSettings`、`SessionUsage`、`SessionSummary`、`ToolDisplay`、`PendingRequest`、`ErrorInfo`、`Handshake`、`ServerInfo`、`ModelList`、`ExportFormat`、`CompactionTrigger`、`BuiltinTools`、`Params<M>`、`Result<M>`、`Notifications` 都是 `@ello/protocol` 的 `index.ts` 别名，本包不定义平行类型。入站帧的运行时校验使用 `@ello/protocol` 导出的 `validate`（Ajv standalone 生成的校验函数，见[协议的 TypeScript 生成物](../protocol/README.md#typescriptclientscriptscodegenmjs)）。

### Transport

```ts
/** 本次连接的原因：首次连接、断线后的自动重连、用户点击重试。Connector 据此决定是否启动本机 daemon。 */
export type ConnectReason = "initial" | "auto" | "user";

/** 一条已建立的双向文本帧通道；一帧是一条完整的 JSON-RPC 消息。 */
export interface Transport {
  /** 按调用顺序写出一帧；通道已关闭时静默丢弃（关闭由 onClose 报告）。 */
  send(frame: string): void;
  /** 关闭通道；幂等。调用后不再回调 handlers。 */
  close(code?: number, reason?: string): void;
}

export interface TransportHandlers {
  onFrame(frame: string): void;
  /** 通道结束，只调用一次；code 是 WebSocket 关闭码（没有时为 null）。 */
  onClose(code: number | null, reason: string): void;
}

/** 建立一条新通道。失败时 reject 一个 Error；它有字符串 `code` 时（Node 的 ENOENT、Tauri 桥接的 daemon_not_running）Client 原样保留。 */
export type Connector = (reason: ConnectReason, handlers: TransportHandlers, signal: AbortSignal) => Promise<Transport>;

/** 浏览器 / Tauri webview / Node 22+ 的全局 WebSocket；url 为 ws:// 或 wss://。 */
export function websocketConnector(url: string): Connector;

// @ello/client/node
/** ws over Unix socket（`ws+unix://<path>:/`），maxPayload = MAX_OUTBOUND_FRAME；错误保留 Node 的 code。 */
export function unixConnector(socketPath: string): Connector;
```

| 对象 | 消费方 |
| --- | --- |
| `Connector`、`Transport`、`TransportHandlers` | App 的 `tauri-transport.ts`（按 `reason` 决定 `daemon_connect` 的 `start`）；测试的 fake connector |
| `ConnectReason` | App 的 Tauri connector；Launcher 的本机 connector（`auto` 时不启动 daemon） |
| `websocketConnector` | App 的远端连接与 Web 版 |
| `unixConnector` | `connectLocalDaemon`（TUI、`ello daemon`、`ello -p`） |

- `send` 是同步的：Tauri 的 `invoke` 是异步的，它的 connector 内部用一条 promise 链保证顺序，不把等待暴露给 Client。出站帧都很小（最大的是带图片的输入，上限见下），不做背压。
- 浏览器 `WebSocket` 不暴露连接错误的原因，也不能设置单帧上限；`websocketConnector` 的错误没有 `code`。
- `signal` 中止时 connector 关闭已打开的一半并 reject。

### ElloClient

```ts
export interface ClientOptions {
  connector: Connector;
  token?: string;                 // 远端 bearer token，放进 handshake.params.token；本机不传
  reconnect?: boolean;            // 缺省 true；false 时断线即进入 closed
  connectTimeoutMs?: number;      // 一次连接尝试（connector + handshake + server.info）的期限，缺省 10_000
}

export class ElloClient {
  constructor(options: ClientOptions);

  // 连接
  connect(): Promise<void>;                       // 以 "initial" 连接；handshake 与 server.info 都成功后 resolve，否则 reject ConnectError
  retry(): Promise<void>;                         // 取消退避计时，立即以 "user" 连接；结果同 connect
  close(): Promise<void>;                         // 结束一切：关闭通道、拒绝在途请求、停止重连；幂等

  // 状态
  getSnapshot(): ClientState;
  subscribe(listener: () => void): () => void;    // 状态变化后在一个 microtask 内合并通知一次
  onNotification(listener: (n: AnyNotification) => void): () => void;   // 每条通过校验的通知，按帧到达顺序同步调用

  // 无状态请求
  request<M extends PlainMethod>(method: M, params: Params<M>, options?: RequestOptions): Promise<Result<M>>;

  // 会话
  createSession(params: Params<"session.create">, options?: OpenOptions): Promise<SessionSnapshot>;
  openSession(sessionId: string, options?: OpenOptions): Promise<SessionSnapshot>;
  switchSession(from: string | null, to: OpenTarget, options?: OpenOptions): Promise<SessionSnapshot>;
  closeSession(sessionId: string): void;
  loadHistory(sessionId: string, options?: RequestOptions): Promise<void>;   // 向上读一页；history.complete 时什么也不做
  submit(sessionId: string, content: UserInput, options?: SubmitOptions): Promise<void>;

  // 会话列表
  loadSessions(filter: SessionFilter, options?: RequestOptions): Promise<void>;
  loadMoreSessions(options?: RequestOptions): Promise<void>;
}

/** 由本包管理状态的方法不经 request：handshake、session.create、session.subscribe、session.unsubscribe、session.input。 */
export type PlainMethod = Exclude<MethodName, "handshake" | "session.create" | "session.subscribe" | "session.unsubscribe" | "session.input">;
export type AnyNotification = { [N in NotificationName]: { method: N; params: Notifications[N] } }[NotificationName];

export interface RequestOptions { signal?: AbortSignal }
export interface OpenOptions extends RequestOptions {
  history?: number;               // 打开时读取的最近记录条数，缺省 200；0 不读
}
export interface SubmitOptions extends RequestOptions {
  kind?: "steer" | "follow_up";   // 缺省 "steer"
  inputId?: string;               // 缺省 crypto.randomUUID()
}
export type OpenTarget = { sessionId: string } | { create: Params<"session.create"> };
export interface SessionFilter { cwd?: string; agent?: string }
```

| 成员 | 消费方 |
| --- | --- |
| `token` | App 的远端连接与 Web 版 |
| `reconnect: false` | `ello -p`（断线退出 3）；`ello daemon status/stop` |
| `connectTimeoutMs` | Launcher 设为 `PROBE_TIMEOUT`（2 s）；App 的本机连接设为不小于 35 s（Tauri 的 `daemon_connect(start=true)` 可能运行 `ello daemon start` 最多 30 s） |
| `connect` | Launcher；App 的 ConnectionRegistry |
| `retry` | App 连接横幅的“重试”“启动” |
| `close` | TUI 退出；`ello -p` 结束；`ello daemon` 命令；App 删除或修改远端 |
| `getSnapshot`、`subscribe` | App 的 `bindClient`；TUI 的 `useSyncExternalStore` |
| `onNotification` | `ello -p` 逐行输出 `session.event`；App 的定时任务与记忆页面（`schedule.*`、`memory.*` 通知） |
| `request` | 两端的 `session.read` 之外的全部无状态方法：`session.interrupt`、`session.update`、`session.fork`、`session.export`、`session.delete`、`session.compact`、`shell.run`、`fs.search`、`model.list`、`skill.list`、`config.read`、`server.shutdown`、`schedule.*`、`memory.*`、`session.respond` |
| `createSession` | TUI 启动与 `/new`；App 草稿的第一次发送；`ello -p` 新会话 |
| `openSession` | TUI `-r`；App 打开会话；`ello -p --resume`（`history: 0`） |
| `switchSession` | TUI 的切换流程（resume、fork、rewind、new）；App 路由切换会话 |
| `closeSession` | App 离开会话视图；`switchSession` 内部 |
| `loadHistory` | App 向上滚动；`loadRewindTargets`（`/rewind` 的选项）向前补齐 |
| `submit` | TUI Enter/Tab；App ↩/⌘↩；`ello -p`（`kind: "follow_up"`，自带 `inputId` 以便绑定运行） |
| `loadSessions`、`loadMoreSessions` | TUI resume picker（`cwd`、`agent` 过滤，`Ctrl+A` 不过滤）；App 侧栏（不过滤，命令面板补读到 200 条） |

TUI 与 App 都取缺省 200：TUI 切换会话时只重放最近一页（[TUI §15.1](tui.md#151-切换流程)），App 向上滚动时 `loadHistory`。`loadHistory` 与 `loadRewindTargets` 前插的页不改变 `epoch`；TUI 的 scrollback 只追加，不打印 seq 早于已打印条目的前插内容，`epoch` 变化时也只重放最近 200 条。

### Client 状态

```ts
export interface ClientState {
  connection: ConnectionState;
  handshake: Handshake | null;              // 最近一次成功的握手；重连成功后替换
  server: ServerInfo | null;                // 每次握手后读取一次
  sessionList: SessionListState;
  sessions: Readonly<Record<string, SessionState>>;   // 已打开（订阅中或正在恢复）的会话
}

export type ConnectionState =
  | { status: "idle" }                                                    // 尚未 connect
  | { status: "connecting"; reason: ConnectReason }
  | { status: "connected" }
  | { status: "reconnecting"; attempt: number; retryAt: number; failure: ConnectFailure }   // retryAt 为 epoch ms
  | { status: "unavailable"; failure: ConnectFailure }                    // 不自动重试，等 retry()
  | { status: "closed"; failure: ConnectFailure | null };                 // close() 后，或 reconnect=false 时断线；终态

export type ConnectFailure =
  | { kind: "transport"; code: string | null; message: string }   // connector reject；code 取自 Error.code
  | { kind: "closed"; code: number | null; reason: string }       // 通道在握手完成前或连接期间关闭
  | { kind: "timeout" }                                           // connectTimeoutMs 内没有完成连接
  | { kind: "rejected"; error: ErrorInfo }                        // handshake 返回错误（A0005、A0008、A0009、A0010、A0002）
  | { kind: "protocol"; message: string };                        // 入站帧不是合法 JSON-RPC 或未通过校验
```

| 字段 | 消费方 |
| --- | --- |
| `connection` | TUI 状态行与 footer 的连接提示、断线时禁止提交（N9）；App 连接横幅：`transport` + `daemon_not_running` →“本机服务未运行”与“启动”；`rejected` + `A0005/A0008/A0009` →“更新 token”；`rejected` + `A0010` → 版本不兼容（`error.data` 带 Server 版本）；`ello -p`：`closed` 且 `failure` 非空即退出 3 |
| `handshake` | `server_version`、`git_commit`：stream-json 头、`ello daemon status`；`daemon_id`：重连判断与 `ello daemon stop`；`ello_home`：Launcher 校验；`capabilities`：App 记忆面板、TUI `/memory` 的可用条件 |
| `server` | `default_agent`：TUI `session.list(agent=)` 的缺省值；`default_cwd`：App 远端不显示执行目录选择器；`sessions`：`ello daemon status` |

```ts
export interface SessionListState {
  filter: SessionFilter | null;             // null：尚未 loadSessions
  items: readonly SessionSummary[];         // updated_at 降序
  nextCursor: string | null;
  loading: boolean;
  error: ErrorInfo | null;                  // 最近一次请求的 RpcError；成功后清空
}
```

消费方：TUI resume picker；App 侧栏与命令面板的会话组。

### 会话状态

```ts
export interface SessionState {
  sessionId: string;
  epoch: number;                    // 状态被整体替换（打开、重新订阅）时取一个新值；Client 内全局单调
  resync: ResyncReason | null;      // 本 epoch 的来源；调用方主动打开时为 null
  sync: "live" | "stale" | "gone";  // stale：等待重新订阅，内容是最后已知状态；gone：无法恢复，见 error
  error: ErrorInfo | null;          // sync 为 gone 时的原因（B2001 会话已删除、B2007、B2009……）
  revision: number;
  seq: number;                      // 已折叠的最后一条记录的 seq
  // 头记录与会话参数（来自快照，随 session.updated 记录更新）
  cwd: string; agent: string; toolMode: SessionSnapshot["tool_mode"]; interactive: boolean;
  params: SessionParams;
  // 状态（来自快照与状态事件）
  status: SessionStatus;
  run: { runId: string; startedAt: string | null } | null;   // 当前运行；startedAt 取自已加载的 run.started 记录
  queue: readonly QueuedInput[];
  usage: SessionUsage;
  compacting: { trigger: CompactionTrigger } | null;
  live: LiveResponse | null;        // 正在流式生成、尚未成为记录的响应
  // 历史
  records: readonly SessionRecord[];        // 已加载的记录，seq 升序（含 prune 记录，不含快照之后被跳过的 seq）
  entries: readonly Entry[];                // 由 records 派生的条目，seq 升序
  tools: Readonly<Record<string, ToolCallState>>;   // tool_call_id -> 调用状态（含 Code Mode 嵌套调用）
  history: { earliestSeq: number; complete: boolean };   // complete：已加载到头记录
  notices: readonly Notice[];               // 本 epoch 内的实时提示，不持久化
}

export type ResyncReason =
  | "reconnected"     // 断线重连，daemon_id 不变
  | "restarted"       // 断线重连，daemon_id 改变（App：“本机服务已重启”）
  | "overflow"        // session.unsubscribed(overflow)
  | "reopened"        // session.unsubscribed(session_closed) 后重新打开成功
  | "gap";            // 检测到漏收的记录
```

`SessionState` 另有 `requests: readonly PendingRequest[]`（挂起的待应答请求，[Engine 的待应答请求](engine.md#待应答请求)）：快照的 `requests` 原样作为初值，`request.opened` 追加，`request.resolved`（`{request_id, outcome}`）按 `request_id` 移除；按创建顺序。`PendingRequest` 为 `{id, run_id, created_at, params}`：`id` 等于工具调用的 `tool_call_id`，`params` 是 [request_user_input](../tools/request_user_input.md#参数) 的 `UserInputRequest`（`questions` 每题 `header`、`question`、`options[{label, description}]`、`multi_select`，没有问题 ID）。应答经 `request("session.respond", {session_id, request_id, response: {answers}})`，`answers` 与 `questions` 按下标对齐；回答本身随 `tool.finished` 的结果 `metadata` 到达，`request.resolved` 不带回答。

```ts
export type Entry = InputEntry | ShellEntry | ResponseEntry | RunEntry | CompactionEntry | ParamsEntry;

interface EntryBase { key: string; seq: number }   // key 在会话内稳定：同一条记录在任何加载顺序下得到同一个 key

export interface InputEntry extends EntryBase {      // ModelRequest 中的一个 UserPromptPart；key = `${seq}:${part 下标}`
  kind: "input";
  source: "user" | "task" | "schedule";              // 按 input_id 前缀：task: 后台任务完成通知；schedule: 定时任务；其余为用户
  inputId: string | null;
  content: UserPromptPart["content"];
  at: string;                                        // UserPromptPart.timestamp
}

export interface ShellEntry extends EntryBase {      // metadata.shell 中登记过的 part；key 同上
  kind: "shell";
  inputId: string;                                   // "shell:<hex>"，等于 shell.run 响应的 id
  command: string;
  exitCode: number;
  text: string;                                      // 交给模型的全文（Engine 的固定格式）
}

export interface ResponseEntry extends EntryBase {   // 一条 ModelResponse 记录；key = `${seq}`
  kind: "response";
  response: ModelResponse;                           // 原生 parts：text、thinking、tool-call
  toolCallIds: readonly string[];                    // 本响应的工具调用（同一个 ToolRound），按 part 顺序
  liveId: number | null;                             // 由哪个 LiveResponse 落成；从历史加载时为 null
  timings: readonly PartTiming[] | null;             // 实时观察到的 part 起止时间；从历史加载时为 null
}

export interface RunEntry extends EntryBase {        // run.ended 记录；key = `${seq}`
  kind: "run";
  runId: string;
  status: "completed" | "failed" | "cancelled" | "interrupted";
  error: { code: string; message: string } | null;   // failed 时取 error_code、error_message
  startedAt: string | null;                          // 对应 run.started 的 at；它不在已加载记录中时为 null
  endedAt: string;
}

export interface CompactionEntry extends EntryBase { // compaction 记录；key = `${seq}`
  kind: "compaction";
  tokensBefore: number;
}

export interface ParamsEntry extends EntryBase {     // session.updated 记录；key = `${seq}`
  kind: "params";
  params: SessionParams;
  changed: readonly ("model" | "effort" | "title")[];   // 与上一条生效参数（上一条 session.updated，或头记录的 model）比较；上一条不在已加载记录中时为空
}

export interface PartTiming { startedAt: number; endedAt: number | null }   // Client 收到事件的时刻（epoch ms）
```

```ts
export interface ToolCallState {
  id: string;                                        // tool_call_id
  call: ToolCallPart | null;                         // 调用所在的记录尚未加载时为 null（向上分页的边界）
  display: ToolDisplay | null;                       // tool.called，或 session.read 的 displays
  parent: string | null;                             // Code Mode 嵌套调用的父调用（run_code）ID
  children: readonly string[];                       // 嵌套调用，按派发顺序
  result: ToolReturnPart | RetryPromptPart | null;   // tool.finished 或工具结果记录
  summary: string | null;                            // tool.finished，或 session.read 的 summaries
}

export interface LiveResponse {
  id: number;                       // Client 内单调；一次模型请求的流（重试后的新一次请求取新值）
  runId: string;
  parts: readonly ModelResponse["parts"][number][];  // 按 index；由 PartStart/PartDelta 维护
  timings: readonly (PartTiming | null)[];           // 与 parts 对齐；从快照的 partial 恢复的 part 为 null
  retry: { attempt: number; delay: number; error: ErrorInfo; at: number } | null;   // 最近一次 model.retrying，下一个 PartStart 时清空
}

export type Notice =                                  // afterSeq：发生时已折叠的最后一条记录，用于在条目之间定位
  | { kind: "retry"; afterSeq: number; at: number; attempt: number; delay: number; error: ErrorInfo }
  | { kind: "pruned"; afterSeq: number; at: number; pruned: number; tokensBefore: number; tokensAfter: number }
  | { kind: "compacted"; afterSeq: number; at: number; trigger: CompactionTrigger; tokensBefore: number; tokensAfter: number }
  | { kind: "compaction_failed"; afterSeq: number; at: number; trigger: CompactionTrigger; error: ErrorInfo; disabled: boolean };

// 纯 reducer：ElloClient 内部使用；TUI 与 App 的 fixture 测试直接调用
export type SessionInput =
  | { type: "event"; event: SessionEvent; at: number }
  | { type: "page"; page: Result<"session.read"> };
export function initialSessionState(snapshot: SessionSnapshot, init: { epoch: number; resync: ResyncReason | null; at: number }): SessionState;
export function reduceSession(state: SessionState, input: SessionInput): SessionState;
```

| 字段 | 消费方（TUI 需求编号见 [TUI §2](tui.md#2-对-client-reducer-的需求)） |
| --- | --- |
| `epoch`、`entries`、`key` | N1：TUI 以 `epoch` 为 `<Static>` 的 key，变化时清屏重放；App 以 `key` 作 React key |
| `resync` | App：`reconnected`“连接已恢复 · 已同步”，`restarted`“本机服务已重启 · 已重新同步”；TUI：非 null 时提交 `◦ Reconnected` |
| `sync`、`error` | TUI 与 App：`gone` + `B2001` 显示“会话已删除”；`stale` 时禁止提交 |
| `InputEntry`、`ShellEntry` | N2：`>` 用户行、系统投递的 muted 通知行、`!` 命令块；App 用户气泡与系统提示 |
| `ResponseEntry`、`live` | N3：已结束的 part 立即可提交，`live` 的 part 提交稳定前缀；`liveId` 让 TUI 知道落成的条目已部分打印；`timings` 给 App 的思考耗时 |
| `tools`、`toolView` | N4：工具卡片在 live 与 scrollback 中用同一视图模型；App 工具行与 ToolGroup（`toolCallIds` 即一个 ToolRound） |
| `live.retry`、`notices` 的 `retry` | N5：丢弃 live 内容、状态行显示重试；App“模型请求失败，3s 后第 2 次重试” |
| `status`、`run`、`RunEntry` | N6：状态行、终态分隔线、Ctrl+C 状态机、本轮耗时；`run.runId` 是中断的 `run_id` |
| `queue` | N7：TUI 排队展示；App QueueStrip |
| `compacting`、`CompactionEntry`、`notices` 的 `compacted`/`compaction_failed`、`pruned` | N8：进行中、完成（tokens 前后）、失败；App 系统提示 |
| `cwd`、`agent`、`toolMode`、`interactive`、`params` | N10、N13：会话头、footer 的模型与 effort、标题栏；模型与 effort 面板的当前项 |
| `usage` | N12：footer 的 token、cache 与上下文占比 |
| `requests` | N15：TUI 问题面板（计时从 `created_at` 开始）；App 的问题卡片 |
| `records` | N14：rewind 目标、空会话判断；`ParamsEntry.changed` 给 TUI 的参数变更条目与 App 的切换提示 |

`liveId`、`timings`、`notices`、`compacting`、`live`、`resync` 只在实时观察中存在；其余字段是记录与快照的纯函数。

### 错误

```ts
/** Server 返回的 JSON-RPC 错误。分支只看 code 与 data。 */
export class RpcError extends Error {
  readonly code: ErrorInfo["code"];
  readonly data: ErrorInfo["data"];
  readonly method: MethodName;
}

/** 请求没有得到响应的 Client 侧原因。 */
export class ClientError extends Error {
  readonly kind: "not_connected" | "lost" | "closed" | "frame_too_large";
}

/** connect / retry 失败。 */
export class ConnectError extends Error {
  readonly failure: ConnectFailure;
}
```

- `not_connected`：发起时没有连接；`lost`：已发出、连接在响应前断开（是否已被 Server 处理未知）；`closed`：`close()` 之后；`frame_too_large`：请求帧超过 Server 的 `MAX_INBOUND_FRAME`（32 MiB），没有发出。
- 取消：`signal` 中止时 reject `signal.reason`（`AbortError`，`AbortSignal.timeout` 为 `TimeoutError`）。
- 本包不分配错误码：Client 侧的失败不经过协议，界面按 `kind` 显示文案（[错误码规范](error-codes.md)只编号经协议传递的错误）。

### 工具视图模型

```ts
export interface ToolView {
  id: string;
  status: "running" | "ok" | "failed" | "retry" | "cancelled";
  name: string;                     // call.tool_name；call 未加载时取 result.tool_name
  title: string;                    // display.title；没有 display 时为 name
  subject: string;                  // display.summary；没有时为 ""
  summary: string | null;           // 结果摘要；failed、cancelled 时为错误文案
  error: { code: string; message: string } | null;   // failed、cancelled 时
  builtin: BuiltinToolView | null;  // 见下
  parent: string | null;
  children: readonly string[];
}

export type BuiltinToolView = { [K in keyof BuiltinTools]: { name: K; input: BuiltinTools[K]["input"]; output: BuiltinTools[K]["output"] | null } }[keyof BuiltinTools];

export function toolView(call: ToolCallState): ToolView;
```

规则（[协议的工具渲染](../protocol/README.md#工具渲染)）：

| 结果 | `status` | `error` / `summary` |
| --- | --- | --- |
| null | `running` | null / null |
| `RetryPromptPart` | `retry` | null / null |
| `ToolReturnPart`，`outcome = "success"` | `ok` | null / `call.summary` |
| `ToolReturnPart`，`outcome ≠ "success"`，`content.code = "B2003"` | `cancelled` | `content` / `content.message`（含“daemon 重启后修补”的 `Session interrupted; …`） |
| `ToolReturnPart`，`outcome ≠ "success"`，其他 | `failed` | `content` / `content.message` |

- `builtin`：工具名是 `BuiltinTools` 的键、`call` 非 null、`args`（字符串时先 `JSON.parse`）通过 `validate.toolInput` 时为 `{name, input, output}`；`status = "ok"` 时 `metadata` 再经 `validate.toolOutput`，通过为 `output`，否则 `builtin` 为 null。`running` 时 `output` 为 null（卡片可以先显示路径、命令）。`failed`、`cancelled`、`retry` 时恒为 null。后台工具被接受时的 `{status: "accepted", task_id}` 不通过 `bash` 的 output 校验，走通用渲染加 `summary`。
- 只在这里校验一次：TUI 与 App 不再调用 `BuiltinTools` 的类型守卫。未知工具、校验失败、retry、failed 一律 `builtin = null`，永不抛错。
- 结果按 `ToolCallState` 引用缓存（`WeakMap`）：reducer 的结构共享保证未变化的调用得到同一个 `ToolView`。

### 命令注册表

作用于当前会话的 composer 命令（`/` 命令）在 TUI 与 App 中是同一套：清单、参数、可用条件与执行逻辑都在本包，两端只实现界面回调 `CommandHost`，并按 `ParamSpec` 渲染各自的选择列表与输入框。本节是这份契约的唯一正本，[TUI](tui.md#111-命令宿主) 与 App 工程设计引用它。App 的命令面板（⌘J 启动器）不使用这个注册表；TUI 在同一个 `CommandRegistry` 中追加只作用于终端外壳的 `tui.help`、`tui.theme`、`tui.quit`。

共享代码不产出任何语言的文案：用户可见的文字一律是 `Message`（key 加参数）；命令标题与一行说明按 `id` 由各端提供（TUI 英文，App 中文）。

```ts
export interface CommandSpec<H extends CommandHost = CommandHost> {
  id: string;                    // 稳定 ID，例如 "session.fork"；标题、说明与测试按它索引
  slash: string;                 // `/` 命令名（不含 "/"，小写连字符）
  aliases?: readonly string[];   // 例如 /new 的 "clear"
  keywords?: readonly string[];  // 额外匹配词（英文），参与 rankItems 的 1–3 档
  param?: ParamSpec<H>;          // 至多一个参数
  enabled?(host: H): true | Message;                     // true 可用；Message 为不可用原因
  run(host: H, arg: string | undefined): Promise<void>;  // choice 为选项 value；text 为输入文本；没有参数时 undefined
}

export interface Message { key: MessageKey; params?: Readonly<Record<string, string | number>> }
export const messageKeys = [/* 见下表 */] as const;
export type MessageKey = (typeof messageKeys)[number];
export const commandIds = [/* 共享命令 id，与 sharedCommands 同序 */] as const;

export type ParamSpec<H extends CommandHost = CommandHost> =
  | { kind: "choice"; optional?: boolean; options(host: H, signal: AbortSignal): Promise<readonly ParamOption[]> | readonly ParamOption[] }
  | { kind: "text"; optional?: boolean; initial?(host: H): string; validate?(value: string): true | Message };

export interface ParamOption {
  value: string;                 // `/export jsonl` 中的 "jsonl"；回退目标为 seq
  title: string | Message;       // 数据（模型名、输入预览）为字符串；固定选项（effort 档位、导出格式）为 Message
  detail?: string | Message;     // 副信息：时间、上下文窗口
  keywords?: readonly string[];
  current?: boolean;             // 当前值：打勾并作为初始高亮
  disabled?: Message;
}

/** 界面回调；App：src/commands/host.ts；TUI：extensions/host.ts。 */
export interface CommandHost {
  readonly client: ElloClient;                  // 当前连接
  readonly sessionId: string | null;            // 当前会话；App 草稿与 TUI `-r` 的 picker 阶段为 null
  newSession(): Promise<void>;                  // 在当前执行目录新建，沿用当前模型与 effort
  openSession(sessionId: string): Promise<void>;   // 两端的切换流程（内部调用 client.switchSession）
  pickSession(): void;                          // /resume 无参数
  setComposer(content: UserInput): void;        // 回退后回填原输入
  confirm(request: ConfirmRequest): Promise<boolean>;
  saveExport(file: { name: string; content: string; format: ExportFormat }): Promise<string | null>;   // 保存位置；取消为 null
  showDocument(doc: { title: string; markdown: string }): void;   // /memory 选中的条目
  notify(message: Message, level?: "info" | "error"): void;
}

export interface ConfirmRequest { title: Message; body: Message; confirmLabel: Message; destructive?: boolean }

export class CommandRegistry<H extends CommandHost = CommandHost> {
  register(spec: CommandSpec<H>): () => void;   // id、slash 或别名重复时抛错；返回注销函数
  list(): readonly CommandSpec<H>[];            // 注册顺序，即 `/` 补全空查询时的顺序
  get(id: string): CommandSpec<H> | undefined;
  bySlash(name: string): CommandSpec<H> | undefined;   // 名称或别名，不区分大小写
}

export const sharedCommands: readonly CommandSpec[];   // 下表，按表中顺序
/** 行首 "/" 到第一个空白为名称，其余去掉首尾空白为 rawArgs；不以 "/" 开头返回 null。 */
export function parseSlash(text: string): { name: string; rawArgs: string } | null;
```

共享命令（表中顺序即 `sharedCommands` 与 `commandIds` 的顺序，按日常频率排列，两端相同；全部要求 `connection.status === "connected"`，“已打开”指 `sessionId` 非 null 且该会话 `sync === "live"`）：

| id | slash | 参数 | 可用条件 | run |
| --- | --- | --- | --- | --- |
| `session.new` | `new`（`clear`） | — | — | `host.newSession()` |
| `session.resume` | `resume` | text，optional：会话 ID（32 位十六进制） | — | 有 ID 时 `host.openSession(id)`；无参数时 `host.pickSession()` |
| `session.model` | `model` | choice：`model.list({cwd})` 的档案，`params.model` 为 `current`；不在列表中时最前加一个只读的当前项 | 已打开 | `session.update(model=)` |
| `session.effort` | `effort` | choice：`EFFORT_LEVELS` | 已打开 | `session.update(model_settings=parseEffort(arg))`；`default` 传空的 `model_settings` |
| `session.compact` | `compact` | — | 已打开且 `status.state === "idle"` | `session.compact()`；进度与结果经事件到达 |
| `session.rewind` | `rewind` | choice：`loadRewindTargets` 的结果，最新的在前，`value` 为 seq | 已打开，且已有目标或 `history.complete` 为 false | `host.confirm` → `session.fork(before=seq)` → `host.openSession(新会话)` → `host.setComposer(target.content)` |
| `session.fork` | `fork` | — | 已打开且 `status.state === "idle"` | `session.fork(before=null)` → `host.openSession(新会话)` → `notify` |
| `session.export` | `export` | choice：`markdown`、`jsonl` | 已打开 | `session.export(format)` → `host.saveExport({name: exportFileName(state, format), content, format})` → `notify` |
| `session.rename` | `rename` | text：预填当前标题；1–80 个字符 | 已打开 | `session.update(title=)` → `notify` |
| `memory.open` | `memory` | choice：`memory.list` 的条目 | `handshake.capabilities` 含 `memory` | `memory.read(name)` → `host.showDocument({title, markdown})` |
| `session.delete` | `delete` | — | 已打开 | `host.confirm` → 运行中先以 `run_id` 中断并等 `status.state === "idle"`（最长 10 s，超时 `notify` 错误且不删除）→ `session.delete` → `host.newSession()` |

`messageKeys`（两端文案表的完整键集）：

| 用途 | key（参数） |
| --- | --- |
| 不可用原因 | `disabled.not-connected`、`disabled.no-session`、`disabled.running`、`disabled.no-rewind-target`、`disabled.memory-off` |
| 参数校验 | `invalid.session-id`、`invalid.title-length`（`max`） |
| 固定选项标题 | `effort.default`、`effort.off`、`effort.minimal`、`effort.low`、`effort.medium`、`effort.high`、`effort.xhigh`、`export.markdown`、`export.jsonl` |
| 确认 | `rewind.confirm.title`、`rewind.confirm.body`（不恢复磁盘文件）、`rewind.confirm.action`、`delete.confirm.title`（`title`）、`delete.confirm.body`、`delete.confirm.action` |
| 提示 | `fork.done`（`from`）、`export.done`（`location`、`bytes`）、`rename.done`（`title`）、`delete.interrupt-timeout` |

- **分派属于宿主**：`parseSlash` → `registry.bySlash(name)`（不命中按普通输入发送）→ `enabled` → 参数 → `run`。choice 参数以 `rawArgs` 的第一个词按 `value` 不区分大小写精确匹配，不匹配时前端显示选项并以 `rawArgs` 为过滤词；text 参数经 `validate`。同一时刻只执行一条命令、未连接时只执行外壳命令、面板关闭时把原文放回 composer，都是宿主的规则（[TUI §12.2](tui.md#122-解析与执行)）。
- **错误**：`run` 抛出的 `RpcError`、`ClientError` 由宿主显示（TUI `✗ <message> (<code>)`，App 按错误码查文案表）；共享命令不为 Server 错误产出 `Message`。
- **`/export` 的路径**：共享命令只认第一个词（格式）。TUI 的 `saveExport` 从本次调用的 `rawArgs` 取路径；缺省路径已存在时追加 `-2`、`-3`…不覆盖（[TUI §12.3](tui.md#123-export-的文件)）。这些都是 TUI 的宿主规则。
- **文案完整性**：两端各有一个测试断言 `commandIds` 的每个 id 有标题与说明、`messageKeys` 的每个 key 有文案；一个源码扫描测试断言 `commands/` 下没有用户可见的字面字符串。
- **草稿中的 `/model`、`/effort`**：`sessionId` 为 null 时 App 的 composer 不调用共享命令，只改草稿参数；共享命令只处理已打开的会话。

| `CommandHost` 成员 | TUI | App |
| --- | --- | --- |
| `newSession` | 在当前执行目录新建并切换；当前是空会话时不新建 | 路由到草稿并预设参数 |
| `openSession` | 切换流程，清屏重放最近一页 | 路由切换 |
| `pickSession` | resume picker | 打开命令面板并进入会话搜索 |
| `setComposer` | 替换 composer 文本，图片只提示不恢复 | 替换草稿（文本与图片） |
| `confirm` | 确认行 | AlertDialog |
| `saveExport` | 写本机文件（路径取自 `rawArgs`） | 桌面版 `export_save`，Web 版下载 |
| `showDocument` | `output` 条目 | 只读文档对话框，记忆页实现后改为跳转 |
| `notify` | `local` 条目 | Toast |

### 纯函数

```ts
/** 已加载记录中可作为回退边界的用户输入，seq 升序（展示时自行倒序）。纯函数。 */
export function rewindTargets(state: SessionState): readonly RewindTarget[];
/** 按需向前补齐记录（loadHistory，直到 history.complete 或已加载 5000 条）后返回 rewindTargets。 */
export function loadRewindTargets(client: ElloClient, sessionId: string, signal: AbortSignal): Promise<readonly RewindTarget[]>;
export interface RewindTarget { seq: number; content: UserInput; preview: string; images: number; at: string }

export function exportFileName(state: SessionState, format: ExportFormat): string;
export function skillReference(name: string): string;   // `$<name>`；插入时的尾随空格由补全宿主加
export const EFFORT_LEVELS: readonly ["default", "off", "minimal", "low", "medium", "high", "xhigh"];
export function parseEffort(text: string): SessionModelSettings | null;   // default → {}；off → {thinking: false}；max 是 xhigh 的别名

/** 当前会话模型是否接受图片（协议 model.list 的判断规则）。 */
export function modelAcceptsImages(models: ModelList, ref: string): boolean;

export interface Rankable { key: string; title: string; keywords?: readonly string[]; detail?: string; order: number; recency?: number }
export interface Ranked<T extends Rankable> { item: T; tier: 1 | 2 | 3 | 4 | 5; matches: readonly number[] }   // matches：title 中命中字符的 UTF-16 下标
export function rankItems<T extends Rankable>(items: readonly T[], query: string): Ranked<T>[];
export function matchText(query: string, text: string): { tier: 1 | 2 | 3 | 4 | 5; matches: readonly number[] } | null;
```

| 函数 | 规则 | 消费方 |
| --- | --- | --- |
| `rewindTargets` | `message` 记录，`data` 是 `ModelRequest`，`parts` 非空且全部是 `UserPromptPart`（[会话操作的 fork 边界](session-ops.md#边界)）；对应的 `InputEntry` 中至少一个 `source === "user"`，且没有 `ShellEntry`（排除 `!` 命令与纯系统投递，混合批次只取用户的部分）。`content` 只取 `source === "user"` 的 part：一个时原样，多个时合并为一个 `UserContent` 列表；`preview` 为其中文本的首行，`images` 为图片数。`loadRewindTargets` 补齐的页落在已加载记录之前，不改变 `epoch` | 共享命令 `/rewind`；App 的“从这里重新编辑” |
| `exportFileName` | 标题（没有时为 `ello`）去掉 `/\:*?"<>\|` 与控制字符、连续空白改为 `-`、截到 60 个字符，加 `-<会话 ID 前 8 位>.md` 或 `.jsonl`；同名冲突时追加编号是宿主的规则 | `/export` |
| `skillReference` | `$<name>` | 两端的 `$` 补全 |
| `parseEffort` | 大小写不敏感；不在 `EFFORT_LEVELS` 与 `max` 中时为 null | `/effort`、两端的 effort 选择 |
| `modelAcceptsImages` | `ref` 是 `roles` 的键时取 `roles[ref]`，再在 `models` 中按名称查找；找不到为 true | App composer 的图片入口 |
| `matchText`、`rankItems` | NFKC 加小写；查询按空白切词，每个词都必须命中；每个词取最好档位，条目取最差的一档：1 标题相等、2 标题前缀、3 标题中某个词的前缀（词边界为空白、`-`、`_`、`/`、`.` 与中文和非中文的交界）、4 子串、5 子序列。`keywords` 只参与 1–3 档，`detail` 只参与 4 档。同档内 `recency` 降序，再按 `order` 升序；空查询按 `order` 返回全部、`tier` 为 1 | 两端的 `/`、`$`、`@` 补全与命令参数补全；TUI 面板的过滤（保持原顺序时只用 `matchText` 判断与高亮）；App 命令面板 |

## 行为规则

### 连接与握手

一次连接尝试（`connect`、`retry`、自动重连共用），整体受 `connectTimeoutMs` 约束：

1. `connection = {status: "connecting", reason}`；`transport = await connector(reason, handlers, signal)`，`signal` 在超时或 `close()` 时中止。
2. 第一帧发送 `handshake {protocol_version: PROTOCOL_VERSION, token}`；响应经 `validate.result("handshake")` 校验。
3. 再请求 `server.info`。两者都成功后 `handshake`、`server` 写入状态，`connection = {status: "connected"}`，`connect()` resolve。
4. 失败归类为 `ConnectFailure`：connector reject → `transport`（保留 `Error.code`）；握手返回错误 → `rejected`（Server 随后以 1008 关闭）；期限到达 → `timeout`；握手完成前通道关闭 → `closed`；帧非法 → `protocol`。失败时关闭通道。

结果：

- 从未连接成功过（首次 `connect`，或之后的 `retry` 仍失败）：`unavailable`，`connect()`/`retry()` reject `ConnectError`。不自动重试：首次失败的处理属于调用方（Launcher 判断是否启动 daemon，App 显示横幅与“启动”）。
- 曾连接成功：`rejected` 之外的失败进入重连（下一节）；`rejected` 进入 `unavailable`（token 失效、daemon 被替换为不兼容版本都不会自己恢复）。

请求 ID 是 Client 内单调递增的整数（从 1 开始，跨连接不重置），旧连接的迟到响应因此不会与新请求关联。

### 断线与重连

触发：已连接时 `onClose`，或 Client 因非法帧以 1002 关闭通道。

1. 在途请求 reject `ClientError("lost")`，`submit` 除外（见“请求”）。每个打开的会话 `sync = "stale"`，内容保持最后已知状态。
2. `reconnect === false`：`connection = {status: "closed", failure}`，结束。
3. 否则 `connection = {status: "reconnecting", attempt, retryAt, failure}`，`attempt` 从 1 开始；延迟 `min(250 × 2^(attempt-1), 10_000)` ms（250 ms、500 ms、1 s、2 s、4 s、8 s、10 s、10 s…），不设次数上限，以 `"auto"` 连接。`retry()` 取消计时立即以 `"user"` 连接。
4. 成功后：`daemon_id` 与上一次握手不同时，全部打开的会话以 `restarted` 重新订阅；相同时以 `reconnected` 重新订阅。会话列表已加载时以当前 `filter` 重新读取第一页（断线期间的 `session.changed` 已丢失）。
5. 失败为 `rejected` 时进入 `unavailable`；其他失败 `attempt + 1` 继续。

关闭码不区分对待：1001（daemon 停止）、1013（广播队列溢出）、1006（异常断开）都按上面处理。

### 请求

- 未连接时调用 `request`、会话操作：立即 reject `ClientError("not_connected")`，不排队。界面在断线时本来就禁止提交（TUI N9、App 横幅）。
- 请求帧的 UTF-8 字节数超过 `MAX_INBOUND_FRAME`（32 MiB）：reject `ClientError("frame_too_large")`，不发送。Server 对超限帧以 1009 关闭连接，发出去只会换来一次断线。
- 响应按 `id` 关联，结果经 `validate.result(method)` 校验；不通过按非法帧处理（关闭并重连），该请求得到 `lost`。错误响应 reject `RpcError`。
- 没有缺省超时：`session.compact`、`shell.run`（最长 600 s）、`session.export` 都可能合法地很久。需要期限的调用方传 `signal: AbortSignal.timeout(ms)`（Launcher 的探测、TUI 退出时最多等 1 s 的 `session.delete`）。
- 中止：立即 reject `signal.reason`，之后到达的响应丢弃。写类方法被中止不撤销 Server 侧的效果：协议没有取消请求的方法，长操作用 `session.interrupt` 停止。
- **重发**：只有 `submit`。它的 `session.input` 在途时连接断开，不 reject，而是在下一次连接成功后以同一个 `input_id` 重发一次（Server 按 `input_id` 去重，[协议的 session.input](../protocol/README.md#sessioninput)）；期间 `close()`、`signal` 中止或进入 `unavailable` 时 reject。其他幂等方法不重发：读类结果在重连后由状态重建，写类的 `lost` 交给调用方显示。`session.interrupt` 尤其不重发：重发得到空列表，被撤回的输入只在第一次响应中（[协议的 session.interrupt](../protocol/README.md#sessioninterrupt)）。

### 打开会话

`openSession`、`createSession` 的步骤：

1. 发送 `session.subscribe`（或 `session.create`）得到快照。从这一刻起该会话的 `session.event` 先进入缓冲；协议保证响应先于第一条事件。
2. `history` 为 0 或 `snapshot.seq === 0` 时不读。否则 `session.read(before = snapshot.seq + 1, limit = min(history, 1000))`；条数未满且 `has_more` 时以最早的 `seq` 继续读。
3. 一次性安装：`initialSessionState(snapshot, {epoch: 新值, resync})`，依次折叠读到的页（从旧到新）和缓冲的事件，写入 `sessions[id]`，通知订阅者一次。消费方因此看不到“只有快照、还没有正文”的中间状态。
4. resolve 快照（`ello -p` 的头行需要原始快照）。

失败：第 1 步的 `RpcError` 原样 reject，已有状态不变；第 2 步失败时发送 `session.unsubscribe` 后 reject（`createSession` 创建的会话仍存在）。对已打开的会话再次 `openSession`：Server 关闭旧订阅返回新快照，Client 以新 epoch 替换状态（`resync = null`），旧订阅残留的事件按 `revision <= snapshot.revision` 丢弃。

`switchSession(from, to)`：先打开 `to`，成功后 `closeSession(from)`（`from` 为 null 或等于新会话 ID 时跳过），失败时原会话不受影响。`closeSession`：删除 `sessions[id]`，之后到达的事件因没有状态而丢弃；已连接时发送 `session.unsubscribe`，结果忽略；正在进行的打开以 `AbortError` 结束。

`loadHistory`：`session.read(before = history.earliestSeq, limit = 200)`，结果作为一页折叠进状态。页落在已加载的记录之前，不改变 `epoch`。

### 重新订阅

| 触发 | `resync` |
| --- | --- |
| 重连成功，`daemon_id` 不变 | `reconnected` |
| 重连成功，`daemon_id` 改变 | `restarted` |
| `session.unsubscribed(overflow)` | `overflow` |
| `session.unsubscribed(session_closed)` | `reopened` |
| 检测到漏收（下一节） | `gap` |

- 步骤同“打开会话”，`history` 沿用打开时的值：重连的读取量与会话长度无关。App 已向上翻过的部分在需要时再 `loadHistory`。
- 期间 `sync = "stale"`，旧状态继续可读；成功后以新 epoch 整体替换。没有增量续传：重连一律以新快照重建（[架构 §8.2](../design/architecture.md#82-重连)），TUI 清屏重放一次。
- 失败：`B2001`、`B2007`、`B2009` 及其他 `RpcError` → `sync = "gone"`、`error` 为该错误，保留最后已知内容，不再自动重试（用户可以再次 `openSession`）；`B2011`（daemon 正在停止）与 `ClientError("lost")` → 保持 `stale`，等下一次重连。
- 删除：`session.delete` 成功后订阅者收到 `session.unsubscribed(session_closed)`，重新订阅得到 `B2001`，会话进入 `gone`。

### 漏收

协议以记录的 `seq` 判断漏收，revision 可以跳号（delta 合并，[协议的通知](../protocol/README.md#通知)）：

- `revision <= state.revision` 的事件丢弃（旧订阅残留）。
- `record` 事件：`seq <= state.seq` 丢弃；`state.seq + 1 <= seq <= state.seq + 1 + pruneAllowance` 接受并把 `pruneAllowance` 置 0；更大时以 `gap` 重新订阅，该事件丢弃。
- `context.pruned` 使 `pruneAllowance + 1`：每次裁剪写一条不发布的 `prune` 记录，下一条发布的记录因此跳过一个 seq（[请求级工具输出裁剪](context-pruning.md#触发与和-compaction-的先后)）。
- 漏收只可能来自 Server 缺陷；重新订阅即可恢复。

### 事件折叠

| `body.type` | 对状态的作用 |
| --- | --- |
| `record` | 按“记录折叠”更新 `records`、`entries`、`tools`、`params`、`seq` |
| `model.stream` | `PartStartEvent`：`live` 为 null 时以新 `id` 创建；设置 `parts[index]` 与 `timings[index] = {startedAt: at, endedAt: null}`；清空 `live.retry`。`PartDeltaEvent`：按下面的规则更新 `parts[index]`。`PartEndEvent`：`timings[index].endedAt = at`。`FinalResultEvent`：忽略 |
| `model.retrying` | `live.parts`、`timings` 清空，`id` 取新值，`retry` 记下本次；追加 `retry` 提示 |
| `tool.called` | `tools[part.tool_call_id]`：设置 `call`、`display`、`parent`；`parent` 非 null 时追加进父调用的 `children` |
| `tool.finished` | `tools[id]`：设置 `result`、`summary`（工具结果记录在整轮结束后才到达） |
| `context.pruned` | 追加 `pruned` 提示；`pruneAllowance + 1` |
| `compaction.started` | `compacting = {trigger}` |
| `context.compacted` | `compacting = null`；追加 `compacted` 提示 |
| `compaction.failed` | `compacting = null`；追加 `compaction_failed` 提示 |
| `queue.changed` | `queue` 整体替换 |
| `status.changed` | `status` 替换；`running` 时 `run = {runId, startedAt}`（`startedAt` 取已加载的同 `run_id` 的 `run.started`）；`idle` 时 `run`、`live`、`compacting` 置 null |
| `usage.changed` | `usage` 替换 |
| `request.opened` | `requests` 追加 `request` |
| `request.resolved` | `requests` 按 `request_id` 移除 |

增量规则与 Pydantic AI 的 `delta.apply(part)` 相同（Engine 维护快照 `partial` 用的也是它，[Engine 的快照](engine.md#快照)），从而从快照恢复的 `live` 与从头收到增量的 `live` 一致：

- `TextPartDelta`：`content += content_delta`；`provider_details` 浅合并。
- `ThinkingPartDelta`：`content_delta` 非 null 时拼接；`signature_delta` 非 null 时替换 `signature`；`provider_details` 浅合并。
- `ToolCallPartDelta`：`tool_name_delta` 拼接；`args_delta` 为字符串时拼接，为对象时浅合并；`tool_call_id` 非 null 时替换。
- 增量的种类与 part 不符、或 `index` 没有 part：忽略该增量。

`initialSessionState` 从快照得到 `live`：`partial` 非 null 时 `{id: 新值, runId: status.run_id, parts: partial.parts, timings: 全为 null, retry: null}`。`notices` 只保留最近 100 条。`at` 是 Client 处理该事件时的 `Date.now()`，由 `ElloClient` 传入，reducer 本身不读时钟。

### 记录折叠

| 记录 | 条目与状态 |
| --- | --- |
| `session.created` | 不产生条目；它的 `model` 是第一条 `ParamsEntry.changed` 的比较基线 |
| `message`，`ModelRequest` | 每个 `UserPromptPart` 一个 `InputEntry` 或 `ShellEntry`（见下）；`ToolReturnPart`、`RetryPromptPart` 写入 `tools[id].result` 与 `summary`（来自页的 `summaries`），不产生条目；`metadata` 是 `calls` 列表的结果（Code Mode 的 `run_code`）中，每个嵌套调用写入 `tools`，`parent` 为该结果的 ID，并按顺序成为父调用的 `children`；`SystemPromptPart` 忽略 |
| `message`，`ModelResponse` | 一个 `ResponseEntry`；每个 `ToolCallPart` 写入 `tools[id].call` 与 `display`（来自页的 `displays`，实时为 `tool.called` 到达前的 null）。`live` 非 null 时它就是这条响应：条目取 `liveId = live.id`、`timings = live.timings`，`live` 置 null |
| `run.started` | 不产生条目；用于其后 `RunEntry.startedAt` 与 `run.startedAt` |
| `run.ended` | 一个 `RunEntry` |
| `compaction` | 一个 `CompactionEntry` |
| `session.updated` | 一个 `ParamsEntry`；`params` 替换为它的字段（去掉 `at`） |
| `prune` | 不产生条目（只出现在 `session.read` 的页中） |

`UserPromptPart` 的归类：`input_ids = metadata.input_ids ?? []`，第 `i` 个 `UserPromptPart`（共 `n` 个）的 `inputId = input_ids[i - (n - input_ids.length)]`，下标为负时为 null（`Agent.stream(input)` 的输入排在最前、不计入 `input_ids`，[Agent 架构 §7](../design/agent.md#7-steerqueue-消息队列)）。`inputId` 在 `metadata.shell` 中有登记时为 `ShellEntry`（`command`、`exit_code` 取自登记，`text` 为 part 内容）；否则为 `InputEntry`，`source` 按 `task:`、`schedule:` 前缀，其余（含 null）为 `user`。

页的合并：

- `reduceSession(state, {type: "page"})` 只接受 `seq < history.earliestSeq` 的记录；页内与已有记录重叠的部分丢弃。
- 前插后重算边界：已加载部分第一条 `ParamsEntry` 的 `changed`、第一条 `startedAt` 为 null 的 `RunEntry`、`call` 为 null 的 `ToolCallState`。其余条目保持引用不变。
- 不变量：任意切分成若干页、以任意顺序（只要每页早于已加载部分）折叠，得到的 `records`、`entries`（不计 `liveId`、`timings`）、`tools` 与一次折叠全部记录相同。
- `has_more === false` 时 `history.complete = true`。

### 会话列表

- `loadSessions(filter)`：`session.list({...filter, limit: 50})`，替换 `items`、`nextCursor`、`filter`。`loadMoreSessions`：以 `nextCursor` 读下一页并追加，按 `id` 去重。同一时刻只有最后一次请求的结果生效，较早的响应丢弃。
- `session.changed`：`filter` 为 null 时忽略。`summary` 为 null 时按 `session_id` 移除；否则 `cwd`、`agent` 与 `filter` 相符（未设置的项不比较）时按 `id` 插入或替换并按 `updated_at` 重新排序，不相符时移除。
- 断线重连后以当前 `filter` 重新读取第一页。

### 通知顺序、并发与取消

- 每条入站帧先经 `validate`，再按顺序：交给 reducer（`session.event`、`session.unsubscribed`、`session.changed`）→ 同步调用 `onNotification` 的监听器 → 安排一次 microtask 通知 `subscribe` 的监听器。同一个 microtask 内的多次变化只通知一次。
- 监听器在帧到达时同步调用，不等待 promise 的后续：`await createSession(...)` 之后的代码可能晚于随后几条 `session.event`。需要“先打印快照头、再打印事件”的调用方（`ello -p`）在 `createSession` 之前注册 `onNotification`，自行缓冲到头行写出之后。
- 单线程：reducer 同步执行；`getSnapshot()` 在两次通知之间返回同一个引用。结构共享：只替换变化路径上的对象（流式增量只替换该会话的 `live`，`entries` 数组引用不变；追加一条记录只替换 `entries` 与 `records`，旧条目引用不变）。
- 并发的 `openSession` 同一会话：后一次的结果生效，前一次以 `AbortError` 结束。并发的 `submit`：按调用顺序发送（Transport 保证帧顺序），Server 的会话输入锁保证入队顺序与之一致。
- 检索类调用（`fs.search`、`skill.list`、`model.list`）的取消：调用方传 `signal`，得到 `AbortError` 即视为“没有结果”，不显示错误（TUI 补全宿主、App 补全浮层）。
- `close()`：取消退避计时、中止进行中的连接尝试、关闭通道，在途请求与等待重发的 `submit` reject `ClientError("closed")`，`connection = {status: "closed", failure: null}`；之后的调用 reject `closed`。

### Launcher 接入

`connectLocalDaemon`（[daemon 与 Launcher](daemon.md#launcher)）建立在本包之上：

1. `client = new ElloClient({connector: localConnector, reconnect: options.reconnect ?? true, connectTimeoutMs: PROBE_TIMEOUT})`。`localConnector` 是 `unixConnector(target.socket)`：只打开 socket，从不启动 daemon，因此 TUI 断线后的自动重连不会把用户刚停止的 daemon 拉起来。
2. `await client.connect()`；`ConnectError` 按 `failure` 分类：`transport` + `ENOENT`/`ECONNREFUSED` → 未运行（`start` 时执行启动器后再 `client.retry()`）；`transport` + `EACCES`/`EPERM` → 权限；`timeout` → 无响应；`rejected` + `A0010` → 版本不兼容（`error.data` 带双方版本）；其余 → 无法连接。
3. 成功后比较 `handshake.ello_home` 与 `target.home`，不同时 `client.close()` 并抛 `LauncherError`。
4. 返回 `client`：TUI 继续使用同一个实例，之后的断线由它自己重连。

### `ello -p` 的使用方式

非交互入口不需要专门的 API：`connectLocalDaemon({reconnect: false})` → 注册 `onNotification` → `createSession({..., interactive: false}, {history: 0})` 或 `openSession(id, {history: 0})` → 写出头行 → `submit(id, prompt, {kind: "follow_up", inputId})`（自带 `inputId`，从 `ModelRequest.metadata.input_ids` 绑定运行）→ 逐条输出 `session.event` → SIGINT 时 `request("session.interrupt", …)`。`connection.status === "closed"` 且 `failure` 非空即断线（退出 3）；`sessions[id].resync` 变化即订阅被重建、事件流不再连续（同样退出 3）。参数、输出格式与退出码见 [stream-json](../protocol/stream-json.md)。

## 文件布局

```text
client/packages/client/
├── package.json             # @ello/client；exports "." 与 "./node"；依赖 @ello/protocol（workspace）、ws 8.22.0；dev @types/ws 8.18.2
├── tsconfig.json
├── src/
│   ├── index.ts             # 主入口的公共导出
│   ├── client.ts            # ElloClient：连接尝试、重连、请求关联、submit 重发、会话操作
│   ├── transport.ts         # Connector、Transport、websocketConnector
│   ├── errors.ts            # RpcError、ClientError、ConnectError
│   ├── state/
│   │   ├── types.ts         # ClientState、SessionState、Entry、ToolCallState、LiveResponse、Notice
│   │   ├── session.ts       # initialSessionState、reduceSession、漏收判断
│   │   ├── records.ts       # 记录折叠、页的合并与边界重算
│   │   ├── delta.ts         # Pydantic AI delta.apply 的移植
│   │   └── list.ts          # 会话列表与 session.changed
│   ├── tool-view.ts         # toolView
│   ├── commands/
│   │   ├── registry.ts      # CommandSpec、ParamSpec、CommandHost、CommandRegistry、parseSlash
│   │   ├── shared.ts        # sharedCommands、commandIds
│   │   └── messages.ts      # Message、messageKeys（只有 key，没有文案）
│   ├── session-ops.ts       # rewindTargets、exportFileName、EFFORT_LEVELS、parseEffort、modelAcceptsImages
│   ├── rank.ts              # matchText、rankItems
│   ├── node/
│   │   ├── index.ts         # unixConnector；connectLocalDaemon、LauncherError、runDaemonCommand（daemon 设计）
│   │   └── unix.ts
│   └── *.test.ts            # 与实现并列
└── test/
    ├── fake-connector.ts    # 回放协议 fixtures 的 streams/*.jsonl、记录发出的帧、按脚本断开
    └── daemon.test.ts       # 真实 daemon 的集成测试（见测试要点）
```

同时修改：

- `client/packages/protocol/src/index.ts`：上文列出的类型别名，`PROTOCOL_VERSION`，`validate`（取代运行时编译 schema）；`client/scripts/codegen.mjs` 以 Ajv standalone 生成 `src/generated/validators.js`（[协议的生成物](../protocol/README.md#生成物)）。
- `client/package.json`：`typecheck`、`test` 改为 `pnpm -r`。
- `client/README.md`：`@ello/client` 的状态与职责。
- `Makefile`：`make test-live` 增加 `ELLO_LIVE_TESTS=1 pnpm --dir client --filter @ello/client test`。

现状：`client/packages/client` 只有 `package.json`，没有需要删除的代码。

## 测试要点

单元测试（Vitest，`make check`）用 `test/fake-connector.ts` 驱动真实的 `ElloClient`，fixture 来自 `api/fixtures/v1/`；时间用 Vitest fake timers。

- **正常**：
  - 连续性：把 `streams/*.jsonl` 逐帧交给 Client，得到的状态与“快照 + 全部记录一次折叠”的状态在 `records`、`entries`（不计 `liveId`、`timings`）、`tools`、`params`、`status`、`queue`、`usage` 上相等。这是“重连重建等于连续接收”的守护测试。
  - 每种 `body.type` 与每种记录 kind 经 `reduceSession` 的结果（表驱动）；三种 delta 的拼接、`signature_delta` 替换、`args_delta` 对象合并。
  - `InputEntry` 归类：同一批的 steer 与 follow_up 各一个条目；`task:`、`schedule:` 前缀；空闲时的 shell 请求与合进 steer 的 shell 输出；`stream(input)` 的首个 part 无 `input_id` 时为 `user`。
  - 工具：`tool.called` 早于或晚于响应记录得到同一状态；从页的 `displays`/`summaries` 重建；`run_code` 的嵌套调用在实时与历史中得到相同的 `parent`/`children`。
  - `toolView`：内置工具 ok、running（output 为 null）、failed、`B2003` cancelled、retry、未知工具、output 校验失败、`args` 为 JSON 字符串。
  - 会话列表：`session.changed` 的插入、替换、移除、与 filter 不符时移除、重排。
  - 共享命令（fake `CommandHost` + fake connector）：`sharedCommands` 的顺序与 `commandIds` 相同；`/resume` 无参数调用 `pickSession`、带 ID 调用 `openSession`；`/effort default` 传 `{}`；`/fork` 运行中 `enabled` 返回 `disabled.running`；`/rewind` 在 `confirm` 为 false 时不发 fork、目标不足时 `loadRewindTargets` 补页；`/delete` 运行中先中断再删除；`/memory` 在没有 `memory` 能力时不发请求，选中后依次 `memory.read`、`showDocument`；`parseSlash("/export jsonl ~/a.md")` 的 `rawArgs` 为 `jsonl ~/a.md`，`bySlash("CLEAR")` 为 `session.new`；`notify`、`confirm`、`enabled` 只收到 `messageKeys` 中的 key；源码扫描 `commands/` 没有用户可见的字面字符串。
  - `matchText`、`rankItems`：五档、多词、NFKC 与全角、中英交界的词边界、`keywords` 不参与子序列、`detail` 只参与子串。
  - `switchSession` 之后旧会话的事件不改变状态；两次 `openSession` 的 epoch 不同。
- **边界**：无 `context.pruned` 的 seq 跳号触发 `gap` 重订阅，紧随 `context.pruned` 的跳号不触发；`revision <= snapshot.revision` 的事件丢弃；快照 `partial` 非空时后续增量正确接续；页的边界切开一个 ToolRound、切开 `run.started`/`run.ended`、切开相邻的 `session.updated`，补页后与一次折叠相同；`history: 0` 与 `snapshot.seq === 0` 不读；`loadRewindTargets` 在 5000 条处停止；退避序列 250 ms … 10 s；请求帧 32 MiB 被拒且未发送。
- **非法输入**：非 JSON 帧、未知方法的通知、未通过校验的结果或事件：以 1002 关闭并重连，在途请求得到 `lost`；握手 `A0010`/`A0009` 进入 `unavailable` 且不再重连；`register` 重复 id、名称或别名抛错；`/effort turbo`、`/rename` 81 个字符、`/resume abc`、`/fork 0` 返回 `rejected` 且已 `notify` usage。
- **下游失败**：connector 以 `ENOENT`、`EACCES` reject 时 `failure.code` 原样保留；握手无响应时 `timeout`；运行中断线，`submit` 在重连后以同一 `input_id` 只重发一次；重连后 `daemon_id` 变化，全部会话 `resync === "restarted"` 且 epoch 改变；重新订阅返回 `B2001` 进入 `gone`、返回 `B2011` 保持 `stale`；`reconnect: false` 时断线进入 `closed`。
- **取消**：`request`、`openSession` 中止后迟到的响应不改变状态；`closeSession` 中止进行中的打开；`close()` 后没有残留计时器（fake timers 的待执行数为 0），在途请求得到 `closed`。

集成测试（`test/daemon.test.ts`，真实进程，离线，进入 `make check`）：临时 `ELLO_HOME`（`/tmp` 下，保证 socket 路径不超长），配置文件只含一个指向测试内 Node `http` 假 OpenAI SSE 服务的档案；经 `connectLocalDaemon` 拉起开发检出的 daemon。

- `createSession` → `submit` 一个会调用 `bash` 的任务 → 等到 `RunEntry(completed)`：条目含用户输入、带 `bash` 调用的响应、最终回答；`toolView` 的 `builtin.name === "bash"`。
- 第二个 Client `openSession` 同一会话：两者的 `entries` 相同。
- 以锁文件 pid SIGKILL daemon：Client 进入 `reconnecting`；执行启动器后 Client 回到 `connected`，`resync === "restarted"`，`entries` 与之前相同。
- 结束时停止 daemon 并断言进程不存在。

`make test-live`（`ELLO_LIVE_TESTS=1`）：真实模型完成一次读文件并修改的任务，`entries` 中 `read` 与 `edit` 的 `toolView.builtin` 非 null、`edit` 的 output 含 patch，运行 `completed`，`usage.total.input_tokens > 0`。

## 不做

- 应用层心跳与请求缺省超时：本机断线由内核立即报告，WebSocket ping 由 `websockets` 与 `ws` 处理；长操作合法地很久，期限由调用方用 `signal` 给出。
- 自动重发非幂等写请求与 `session.interrupt`：结果未知时重发可能重复副作用或丢失被撤回的输入；只有按 `input_id` 去重的 `submit` 重发。
- 增量续传（`last_revision` 或从已有 `seq` 补读）：协议不提供，重连一律以新快照重建，换来一条恢复路径。
- 运行时编译 JSON Schema：App 的 CSP 不允许 `unsafe-eval`；校验函数由 codegen 以 Ajv standalone 预先生成。
- 断线期间的请求排队：界面断线时本来禁止提交，排队会让用户以为已发送。
- 出站背压与发送队列：出站帧都很小且由用户操作产生。
- 用量格式化函数（`formatTokens`、cache 比例）：只有 TUI footer 使用，留在 TUI。
- 命令使用频度与面板分组字段（`recordUse`、`usageScore`、`CommandSpec.group`）：App 命令面板不按频度重排，且面板是 App 独有的启动器。
- 定时任务与记忆的状态投影：它们的页面还没有设计，先经 `onNotification` 透传。
- 多连接管理：App 的 ConnectionRegistry 持有多个 `ElloClient`，每个连接一个实例。
- 把 shell 输出拆成 stdout、stderr 字段：协议只有交给模型的全文，拆分属于渲染。

## 对其他模块的需求

| 模块 | 需求 |
| --- | --- |
| 协议生成物（`@ello/protocol`） | `index.ts` 导出[公共契约](#公共契约)列出的类型别名、`PROTOCOL_VERSION`、`MethodName`、`NotificationName`；`validate.result(method, value)`、`validate.notification(value)`、`validate.envelope(value)`、`validate.toolInput(name, value)`、`validate.toolOutput(name, value)`，由 Ajv standalone 生成，不在运行时编译 schema |
| [传输层](transport.md) | 已由传输层与协议层满足：Unix socket 上的 WebSocket 接受任意请求路径（Client 用 `/`）；握手失败时先写完错误响应再以 1008 关闭；入站单帧上限 `MAX_INBOUND_FRAME` 对 Client 可见（本包复制该常量） |
| [daemon 与 Launcher](daemon.md) | `connectLocalDaemon` 按 [Launcher 接入](#launcher-接入)构造 Client，`options.reconnect` 透传；`ello daemon status/stop` 传 `reconnect: false` |
| App | Tauri connector 按 `reason` 决定 `daemon_connect(start)`；本机连接 `connectTimeoutMs ≥ 35_000`；桥接的单帧上限不小于协议的 `MAX_OUTBOUND_FRAME`；命令面板与 composer 命令按本文件的 `CommandSpec`/`CommandHost`（不含 `group`、`keywords`、使用频度） |
| [TUI](tui.md) | 命令注册表、`toolView`、`rewindTargets` 的契约引用本文件；英文标题与文案表覆盖 `commandIds` 与 `messageKeys`；用量格式化留在 TUI 包 |

