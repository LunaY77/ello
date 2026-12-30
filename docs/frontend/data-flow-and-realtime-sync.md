# 前端数据流、强类型契约与双通道实时同步

本文档讲清 `@ello/app` 如何从 `idl/public/*.proto` 一路生成零漂移的 TypeScript 请求层、如何用每主机独立的 `ConnectionSession` 与 `QueryClient` 阻断跨主机串号、如何协同 Global Delta SSE 与 Per-Session `requestAnimationFrame` 60fps 合帧缓冲驱动实时界面、如何管理 WebGL / `ghostty-web` 双后端终端连接池，以及如何将服务端 35 个 RFC 9457 错误码 1:1 映射为双语可恢复交互。

- **源码目录**：`client/packages/app/src/lib/api/`、`client/packages/app/src/lib/errors.ts`、`client/packages/app/src/store/stream-buffer.ts`、`client/packages/app/src/features/connection/`、`client/packages/app/src/features/workspace-panel/model/`
- **关联文档**：[前端与桌面端架构总览](client-architecture.md) · [Electron 40 桌面端实现](desktop-electron.md) · [实时流式同步协议](../backend/realtime-streaming-protocols.md) · [全栈开发实战](../guides/fullstack-feature-walkthrough.md)

---

## 1. `idl/` → `openapi.json` → `schema.d.ts` → `openapi-fetch` 强类型请求链

前后端联调最常见的隐性故障是手写 TypeScript 接口与后端真实 DTO 渐行渐远。Ello 将前端所有 HTTP 请求锁死在由 Protobuf 单向派生的编译期类型链上，任何路径、查询参数或响应字段改动只要未同步就会在 `pnpm --dir client typecheck` 与 CI OpenAPI 漂移检查中直接报错。

```mermaid
flowchart LR
  Proto["idl/public/*.proto (12 个 .proto / 10 个业务 Service)"]
  OpenAPI["docs/openapi.json (OpenAPI 3.0.3 · 214 路径 / 267 操作 / 534 Schema)"]
  SchemaTS["src/lib/api/schema.d.ts (openapi-typescript 只读生成)"]
  Transport["src/lib/api/transport.ts (openapi-fetch + 20s 超时 + 幂等键 + 代理注入)"]
  Domains["src/lib/api/client.ts & domains/* (10 个资源域强类型子客户端)"]

  Proto -->|"make openapi (cmd/idlgen)"| OpenAPI
  OpenAPI -->|"pnpm --filter @ello/app gen:api"| SchemaTS
  SchemaTS --> Transport
  Transport --> Domains
```

### 传输层（`transport.ts` & `client.ts`）关键机制

1. **零手写 DTO 漂移**：`src/lib/api/client.ts` 基于 `openapi-fetch` 与 `schema.d.ts` 中的 `paths` 类型组装 10 个资源域客户端（`bots`、`connectors`、`coordination`、`projects`、`session-actions`、`sessions`、`system`、`terminals`、`work-items`、`workspace`），覆盖全部 214 条 `/v1/*` 公开路径（0 条 `/internal/` 路径）；严禁手改 `schema.d.ts` 或使用 `as any` 绕过类型检查。
2. **超时保护与长请求豁免**：`transport.ts` 默认施加 `DEFAULT_TIMEOUT_MS = 20_000` 请求超时，同时维护 `WeakSet` 允许长耗时流式或导出请求显式豁免默认超时。
3. **写操作自动幂等键与追踪透传**：对状态变更写请求自动附加 `Idempotency-Key` Header，并在 Electron 桌面环境下自动注入 `createProxyFetch` 走主进程无 CORS 二进制直传代理（详见 [Electron 40 桌面端实现](desktop-electron.md)）。

---

## 2. 每主机独立 `ConnectionSession` 与零轮询 `QueryClient`

用户可以通过侧栏底部的 `HostSwitcher` 在本机控制面（`127.0.0.1:18421`）与多台远端配对主机之间随时切换。如果全局复用同一个 `QueryClient` 或后台 SSE 连接未彻底断开，晚到的上一台主机响应就会写进当前主机的缓存，造成严重的跨机数据串号。

`features/connection/components/ConnectionProvider.tsx` 通过**连接代际隔离（Epoch Isolation）**从根源上阻断串号：

1. **切主机即递增 `epoch` 彻底重建**：每次建连、切换主机书签或重新配对，都会递增单调 `epoch` 并实例化全新的 `ConnectionSession`——内含独立的 `AbortController`、`ApiClient`、专属 **`QueryClient`**、`ChangeSyncBridge` 与 `SessionStreamService`。
2. **旧代际瞬时熔断与内存回收**：切换瞬间立即调用旧会话的 `AbortController.abort()`，切断所有在途 HTTP 请求、Global/Session SSE 流与流票据续期，撤销未发送草稿中的 `blob:` 预览 URL，并直接丢弃旧 `QueryClient` 实例。
3. **纯事件驱动的 `QueryClient` 策略**：每个 `QueryClient` 统一配置 **`staleTime: Infinity`**、`gcTime: 5 * 60_000`、`refetchOnWindowFocus: false`、`retry: false`。切屏或聚焦窗口绝不触发后台轮询风暴，所有缓存失效与原地修补完全由下述双通道 SSE 精确驱动；收到 HTTP `401` 或设备 WebSocket `4401` 关闭码时，仅清理当前失效远端主机书签的凭据，不影响其他已配对主机。

---

## 3. 通道一：Global Delta SSE 与 `change-sync-bridge.ts` 定向增量同步

`lib/api/watch-changes.ts`（基于 `eventsource-parser`）与 `features/connection/model/change-sync-bridge.ts` 负责维护跨全工作台的元数据一致性。连接建立时先调用 `GET /v1/bootstrap` 获取初始快照与 `latest_change_seq`，随后调用 `POST /v1/auth/stream-ticket` 换取 30 秒单次有效票据（`channel: 'events'`）连接 `GET /v1/events/stream?client=gui`。

```mermaid
stateDiagram-v2
  [*] --> Bootstrap: "GET /v1/bootstrap 获取初始快照与 latest_change_seq"
  Bootstrap --> TicketStream: "POST /v1/auth/stream-ticket (30s 单次票据)"
  TicketStream --> LiveSSE: "GET /v1/events/stream 连通 (15s : ping 心跳)"
  TicketStream --> CatchUp: "建流失败或瞬时断网"
  TicketStream --> Unauthorized401: "401 凭据失效 / WS 4401 吊销"

  LiveSSE --> LiveSSE: "14 种事件按 revision 原地修补或定向 invalidate"
  LiveSSE --> CatchUp: "网络闪断或心跳超时"
  LiveSSE --> FullResync: "收到无 id 的 resync_required (超出 1024 回放环或满队)"
  LiveSSE --> Unauthorized401: "401 凭据失效"

  CatchUp --> LiveSSE: "GET /v1/events/changes?after=lastSeq 追平后重建 SSE"
  CatchUp --> FullResync: "服务端告知游标已淘汰 (resync_required=true)"
  CatchUp --> Backoff: "503 / 网络不可达"
  CatchUp --> Unauthorized401: "401 凭据失效"

  FullResync --> LiveSSE: "重刷活跃查询 + markAllTranscriptsFullResync 对齐新游标"
  Backoff --> CatchUp: "1s -> 30s 指数退避到期或窗口切回前台立即唤醒"
  Unauthorized401 --> [*]
```

### 为什么不直接全局 `invalidateQueries()`？——防失效风暴设计

在多 Bot 并行委派期间，服务端每秒可能写入十余条状态变更。若前端收到每条 SSE 都粗暴失效整棵查询树，客户端会瞬间向 `ello-server` 发起数十个并发 `GET` 请求形成反向踩踏。`change-sync-bridge.ts` 将 Global SSE 的 **14 种事件**拆分为三类精确处理：

| 事件分类 | 服务端事件名 | `change-sync-bridge.ts` 定向更新策略 |
| :--- | :--- | :--- |
| **持久化 Outbox 变更（8 种）** | `entity.changed`、`device.created`、`device.updated`、`device.revoked`、`swarm.task_updated`、`swarm.dispatch_updated`、`bot.message_created`、`bot.message_consumed` | • 高频标量变更（如 `session` 的 `unread_count`/`last_read_seq`/`title`、`bot` 的 `paused`/`muted`/`folder_id`）：校验 `event.revision > cached.revision` 后直接 `setQueryData` 原地修补，**0 额外 HTTP 请求**并挡住乱序旧包回写；<br>• 复合关联变更（如 `work_item`、`inbox`、`memory`、`memory_tidy`、`automation`、`connector`、`github_snapshot`、`worktree`）：仅定向 `invalidateQueries` 受影响的单个 `entity_id` 或 `worktree_id` 子键，同步更新 `useAttention` 待拍板计数与打开中的 `LiveDeckOverlay` |
| **纯内存高频实况与桌面指令（5 种）** | `run.activity`、`host_bridge.changed`、`browser.tab_updated`、`workbench.command`、`ui.navigate` | • **`run.activity`**（服务端单 Run 1.5s 节流，终态直通）：原地修补子会话 `active_run` 与父会话 `sessionDelegations` 实况摘要——父会话底部 `LiveDelegationPill` 即使并行追踪多名队友也只需这 **1 条** Global SSE，绝不为后台未点开的子会话预开 N 条 Per-Session SSE；<br>• **`workbench.command`**：交由 `workbench-command-dispatcher` 在对应会话分屏中自动挂载终端/文件/网页预览板或回收过期租约标签，并回执 `/v1/workbench/ack`；<br>• **`ui.navigate`**：承接 `ello open`（`POST /v1/workbench/focus`），按 `request_id` 幂等去重并丢弃超 `10s` 陈旧事件；默认 `focus: false` 后台静默就位不抢人类焦点，仅 `focus: true` 时切路由或唤起一叠 |
| **游标复位指令（1 种）** | `resync_required`（4 种原因：`cursor_evicted` / `cursor_ahead` / `invalid_cursor` / `slow_consumer`） | 当慢消费者满队（256 帧）或断线时长超过服务端 `1024` 帧回放环与 Outbox 保留窗口时触发：前端重拉 `bootstrap`、刷新当前活跃查询，并调用 `markAllTranscriptsFullResync` 让打开中的会话对话流对齐最新落盘基线 |

---

## 4. 通道二：Per-Session SSE、`stream-buffer.ts` 60fps 合帧与按需单流视图

### 4.1 `requestAnimationFrame` 合帧渲染与落盘核销（`store/stream-buffer.ts`）

打开会话时，`SessionStreamService` 申请 `channel: 'session'` 的 30 秒单次票据，订阅 `GET /v1/sessions/{sid}/stream`（Query 参数严格仅 `ticket` 与 `last_event_id`，服务端单会话回放环 `512` 帧，共 **20 种 `EventType`**）。

大模型高速吐字或工具高频打印输出时，单秒可能涌入上百条 `text.delta`、`thinking.delta`、`tool.delta`。若每到一帧都同步触发 Zustand `set()`，React 主线程会陷入高频重排抖动；反之若把所有事件都延迟批处理，终态事件或审批中断又会出现状态顺序错乱。

`store/stream-buffer.ts` 采用**「高频增量 `rAF` 合帧 + 控制/终态事件同步直冲」**的严格 FIFO 双轨队列：

```mermaid
sequenceDiagram
  autonumber
  participant Composer as "SessionComposer"
  participant Server as "ello-server (/v1/sessions/:sid)"
  participant SSE as "SessionStreamService"
  participant Queue as "stream-buffer.ts (FIFO 队列 + rAF)"
  participant React as "Transcript & QueryClient"

  Composer->>Server: "POST /messages (Idempotency-Key = client_id)"
  Server-->>Composer: "202 Accepted (run_id / queue_item_id)"

  loop 高频增量期 (text.delta / thinking.delta / tool.delta)
    Server-->>SSE: "单秒百级 delta 事件帧"
    SSE->>Queue: "推入待处理队列并调度单次 requestAnimationFrame"
    Queue->>React: "每帧 (<= 60fps) 批量合并字符串并写入单次 Zustand 更新"
  end

  Server-->>SSE: "控制或终态帧 (tool.started | approval.requested | error | run.state)"
  SSE->>Queue: "立即取消等待中的 rAF，按 FIFO 同步冲刷整条积压队列 + 当前控制帧"
  Queue->>React: "零帧延迟弹出内联审批卡或标记 StreamBuffer.ended = true"
  React->>Server: "GET /v1/sessions/:sid/records 拉取 .v4.jsonl 权威落盘节点"
  Server-->>React: "按 input_id 核销乐观待发项，以落盘节点原子替换内存 StreamBuffer"
```

### 4.2 按需单流围观、`/btw` 旁问与一叠 `around_seq` 原话切片

1. **`LiveDelegationPeekPane` 按需单流围观**：从 `LiveDelegationPill` 点开某位委派队友的右侧围观分屏时，仅在该分屏标签处于可见激活态（`isActive === true`）时才建立**唯一一条** `GET /v1/sessions/{child_sid}/stream`；切走标签或关闭分屏立即断开释放，绝不泄漏后台 SSE。内联代批队友的 `InboxItem` 时强制携带 `expected_revision`、`expected_args_hash` 与幂等键。
2. **`LiveSideQuestionPane`（`/btw` 旁问）真实审批消费**：通过 `POST /v1/sessions/{sid}/fork`（`mode: 'btw'`）建流后，若旁问工具触发 `approval.requested`，严格消费服务端下发的真实 `inbox_item_id`（`inb_*`）、`revision` 与 `args_hash` 并同步刷新 `['inbox']` 缓存，支持一键 `merge` 并回主对话（遇主会话运行中 `409 common.resource_busy` 温和双语提示）或 `promote` 晋升独立会话。
3. **`LiveDeckOverlay` 的 `around_seq` 按需切片**：打开全局唯一「一叠」审阅工作项时，右栏 `DeckReadonlyTranscript` 不拉取整场长会话，而是按锚点请求 `GET /v1/sessions/{sid}/records?around_seq=<anchor_seq>&before_limit=12&after_limit=12`（无锚点取最近 25 条），依靠服务端 SQLite `session_nodes (byte_offset, byte_length)` 在 `.v4.jsonl` 上做 O(k) `ReadAt` 随机读取，点击锚点即刻触发 `1.6s` `.ello-source-hit` 原话闪烁。

---

## 5. 终端连接池、显式 WebGL 释放与 `ghostty-web` 静默回退

分屏工作台中的真 PTY 终端由 `features/workspace-panel/model/` 下的四个协同模块驱动：

1. **跨路由实例保活池（`pty-pool.ts`）**：按 `terminal_id` 缓存活跃终端实例与 DOM 容器，对窗口尺寸拖拽施加 `PTY_RESIZE_THROTTLE_MS = 50` 节流，并在工作台租约到期或标签关闭时通过统一卸载钩子彻底销毁。
2. **二进制 WebSocket 传输（`pty-transport.ts`）**：申请 `channel: 'terminal'` 的 30 秒单次流票据建连 `GET /v1/terminals/:tid/ws`，显式设置 `ws.binaryType = 'arraybuffer'`——标准输入输出走零编码损耗的二进制帧（`BinaryMessage`），窗口尺寸同步（`resize`）、信号（`signal`）、历史回放完成（`replay_done`）、前台活跃子进程标签（`process`）与退出码（`exit`）走 JSON 文本控制帧，精确识别 `4401`（凭据吊销）、`4403`（角色禁止）、`4404`（终端不存在）关闭码。
3. **显式释放 WebGL 上下文防泄漏（`pty-webgl.ts`）**：Chromium 对单渲染进程的活跃 WebGL 上下文数量有硬上限（通常 8–16 个）。若仅丢弃 xterm JS 对象而不主动归还 GPU 上下文，多次开关终端后会导致整个窗口 WebGL 崩溃白屏。`pty-webgl.ts` 在挂载 `@xterm/addon-webgl` 时同时监听 `onContextLoss` 自动降级，并在终端释放时主动获取底层 `<canvas>` 的 `WEBGL_lose_context` 扩展显式执行 **`loseContext()`**，再将画布宽高归零后移除节点。
4. **双渲染后端与 `ghostty-web@0.4.0` 静默回退（`terminal-renderer-adapter.ts`）**：默认使用成熟的 `xterm`（`@xterm/xterm` `6.0.0` + `@xterm/addon-webgl` `0.19.0`），同时支持在设置中切换实验性 **`ghostty-web@0.4.0`**（基于 WASM 终端解析器 + Canvas2D 绘制，不占用宝贵的 WebGL 上下文槽位）。若受限环境 WASM 加载或初始化异常，适配器捕获异常后**静默无感回退至 `xterm`**，严格保证 `0 console.error`，绝不阻断终端可用性。

---

## 6. `lib/errors.ts`：35/35 服务端错误码 1:1 双语映射

服务端 `server/pkg/errno/catalog.go` 定义了精确 **35 个** `domain.reason` 稳定错误码（9 个业务域：`common.*` 17、`auth.*` 4、`workspace.*` 3、`session.*` 2、`collab.*` 1、`browser.*` 1、`connector.*` 1、`harness.*` 5、`host.*` 1），统一以 `application/problem+json` 返回 14 字段扁平 RFC 9457 `ProblemDetail`（含 `code`、`origin`、`retryable`、`retry_after_seconds`、`hint`、`request_id`、`trace_id`、`fields`），并在所有 HTTP 响应头回写 `X-Trace-ID`。

前端 `src/lib/errors.ts` 维护与之严格对齐的消费层：
- **机械零漂移守卫**：`MESSAGES`（简体中文）与 `MESSAGES_EN`（英文）**35/35 全量 1:1 映射**后端目录（另加 1 个纯桌面环境检测码 `DESKTOP_NOT_ELECTRON_CODE`）。后端 `bash server/script/check_arch.sh` 中的 `errno-client-sync` 规则每次编译都会交叉比对 `server/pkg/errno/catalog.go`、`docs/openapi.json` 的 `ErrorCode` 枚举与 `client/packages/app/src/lib/errors.ts`，少一个或多一个错误码直接阻断构建。
- **`describeError()` 结构化提取与 IPC 前缀净化**：统一剥离 Electron `ipcRenderer.invoke` 自动包裹的 `"Error invoking remote method '...': Error: ..."` 噪音前缀，优先展示双语映射标题与服务端 `hint` / `fields` 字段级指针，并附带可一键复制排障的 `trace_id`（配合 `ello logs --trace-id <id>` 秒级定位后端日志）。
- **按 `origin` 与状态码精准分流**：
  - **控制面 `401`（`auth.unauthenticated` / `auth.pairing_invalid`，`origin: 'client'`）** vs **上游 `502`（`harness.auth_required` / `connector.auth_error`，`origin: 'upstream'`）**：前者立即停止当前 `ConnectionSession` 引导重新配对；后者代表 Claude/AGY/飞书/GitHub 外部账号需登录，仅在会话内渲染对应引擎登录引导卡（如 `AgySignInCard`），**绝不误踢控制面登录态**；
  - **并发与乐观锁 `409`**（`common.revision_conflict` / `common.resource_busy` / `collab.already_resolved` / `common.idempotency_conflict`）：保留用户输入草稿，自动拉取最新快照原地更新（如其他设备已批复的决策卡平滑转为已答状态）；
  - **可重试故障（`retryable: true`）**（`429` 尊重 `retry_after_seconds`、`502/503/504`、`session.stop_unknown`）：提示可安全重试或进入 `1s -> 30s` 指数退避。

---

## 7. 关键工程取舍

| 决策维度 | 当前工程方案 | 常见备选路线 | 取舍理由与收益代价 |
| :--- | :--- | :--- | :--- |
| **多主机缓存隔离** | **切主机递增 `epoch` 销毁并重建整套 `ConnectionSession` + `QueryClient`** | 单一全局 `QueryClient`，在所有 QueryKey 数组头部拼接 `hostId` | 切回刚访问过的另一台主机时需重新拉一次轻量 `GET /v1/bootstrap`；但从架构根源上消除了漏拼 `hostId` 导致的跨机缓存污染与在途 SSE 晚到串写 |
| **实时同步形态** | **`staleTime: Infinity` + Global SSE 定向 `setQueryData` / 局部 `invalidate` + `run.activity` 聚合** | 短 `staleTime` 定时轮询，或收到任何 SSE 事件即全局 `invalidateQueries()` | 需要在 `change-sync-bridge.ts` 明确维护实体到 QueryKey 的映射表及 `revision` 单调比较；换来静置时零背景轮询流量，高并发多 Bot 执行时也不会引发前端重拉雪崩 |
| **高频流式吐字渲染** | **`stream-buffer.ts` 对 delta 做 `rAF` 60fps 合帧，控制/终态事件同步直冲 FIFO** | 每条 SSE 事件同步 `setState`，或对所有事件无差别 `100ms` `setTimeout` 节流 | 队列实现需区分 `BATCHED_DELTA_EVENTS` 与控制帧；换来百级 chunk/s 下丝滑 60fps 低 CPU 占用，同时保证审批弹窗与运行终态零延迟、零乱序 |
| **GPU 终端渲染容错** | **`xterm` WebGL 显式 `loseContext()` + 实验性 `ghostty-web` Canvas2D/WASM 静默回退** | 仅依赖浏览器 GC 自动回收 WebGL，或单一渲染后端硬报错 | 多写一层 `TerminalRendererAdapter` 与上下文显式销毁逻辑；换来反复开关十余个分屏终端零 WebGL 上下文耗尽崩溃，且新渲染器异常时用户完全无感 |
