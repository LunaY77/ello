# 前端数据流、TanStack Query 与实时同步专篇

> **Agent 速查卡**
> - **源码入口**：API 客户端与类型 `client/packages/app/src/lib/api/`；连接会话与双通道同步 `client/packages/app/src/features/connection/model/`；三大 Store 在 `client/packages/app/src/store/{shell,prefs,ui}/`
> - **权威契约**：`make openapi` → [`docs/openapi.json`](../openapi.json) → `pnpm --dir client --filter @ello/app gen:api` → `src/lib/api/schema.d.ts`
> - **不可违反的边界**：服务端实体一律进 `ConnectionSession` 独占 `QueryClient`（`staleTime: Infinity`），绝不拷贝到 Zustand；`store/shell` 只放 `connection / drafts / outgoing`；变更同步靠 SSE Delta + 兜底 `/v1/events/changes`，禁止组件自行定时轮询；修改 `ello.prefs` 版本号须同步更新 `public/theme-boot.js`
> - **相关文档**：[前端总览](client-architecture.md)、[Electron 桌面端专篇](desktop-electron.md)、[核心界面模块指南](core-features-guide.md)
> - **验证命令**：`pnpm --dir client --filter @ello/app gen:api && make client-check`

---

## 1. OpenAPI 零漂移联调链与运行时边界

前端与 `ello serve` 之间通过强类型代码生成保证契约零漂移：

```text
Python FastAPI 路由/Schema
  ──(make openapi)──▶ docs/openapi.json
  ──(pnpm --filter @ello/app gen:api)──▶ src/lib/api/schema.d.ts
  ──(openapi-fetch)──▶ ApiClient（src/lib/api/client.ts）
```

- **编译期类型**：`ApiClient` 基于 `openapi-fetch` 与生成的 `paths` 类型发起所有 `/v1/*` 请求，请求参数、响应体与路径参数均在 `pnpm typecheck` 阶段校验。
- **4 个 `zod` 运行时边界**：对于服务端动态结构、SSE 流式帧或异构 JSON 负载，前端在 4 处显式使用 `zod` 做运行时解析：
  1. `src/lib/api/sse.ts`：校验 Global Delta SSE 与单会话 SSE 帧结构（含 `resync_required`）。
  2. `src/lib/api/errors.ts`：解析统一错误信封（`ApiError { status, code, message, details }`）。
  3. `src/features/session/model/tool-view.ts`：校验并安全格式化工具调用与结果的动态 JSON 参数。
  4. `src/features/workspace-panel/components/browser-handoff-api.ts`：校验浏览器人工接管接口载荷。
- **错误分类（`ApiError`）**：
  - `401`（`unauthorized`）：立即熔断同步循环与全部会话流，连接状态切为 `unauthorized`，等待用户更新 Token；
  - `409`：乐观锁版本冲突（如记忆/指令并发编辑）或状态机已终结（如重复审批），由业务层定向展示冲突对比或重拉，不视为系统崩溃；
  - `503`：服务暂时不可用，标记 `offline`（`reason: 'unavailable'`）并进入指数退避重连；
  - 取消的请求经 `isAbort(error)` 识别，静默忽略。

---

## 2. 每连接独立 `QueryClient` 与 48 个 Query Key 家族

### `ConnectionSession` 生命周期隔离

`ConnectionProvider` 在每次建立新连接（或切换服务器/重登）时递增 `epoch` 并实例化全新的 `ConnectionSession`：
- 每个 `ConnectionSession` 独占一个 `QueryClient`（默认配置：`retry: false`、`staleTime: Infinity`、`gcTime: 5 * 60_000`、`refetchOnWindowFocus: false`）。
- 之所以设为 `staleTime: Infinity`，是因为 Ello 是**服务端事件推送驱动**而非焦点轮询驱动：缓存一旦拉取就视为新鲜，直到通道一或通道二收到服务端变更事件，或本地写操作显式失效/修补缓存。
- 断开或切换连接时调用 `stop()`：中止内部 `AbortController`、停掉同步与会话流、释放图片缓存并执行 `queryClient.clear()`，彻底杜绝跨服务器数据串台。

### `query-keys.ts` Key 家族清单（共 48 个工厂）

| 领域 | Query Key 工厂 | 失效约定 |
| --- | --- | --- |
| **系统与全局（8）** | `health`、`bootstrap`、`settings`、`harnesses`、`skills`、`usage`、`observabilityStatus`、`hosts` | `settings`/`harness`/`models`/`host_bridge` Delta 按需失效 |
| **Bot / Soul / 记忆（7）** | `botsRoot`、`bots`、`botDetail`、`botSoul`、`botMemory`、`botMemoryTopic`、`botMemoryTidyRuns` | `bot` 变更优先精准 patch；`memory`/`memory_tidy` 失效对应 Bot 记忆键 |
| **Bot 文件夹（1）** | `botFolders` | `bot_folder` 变更失效 `botFolders` 与 `bootstrap`，`bot` 变更原地 patch `folder_id` / `folder_position` |
| **项目与 Worktree（13）** | `projects`、`project`、`projectRepos`、`worktrees`、`worktree`、`worktreePorts`、`worktreeTree`、`worktreeFile`、`worktreeSearch`、`worktreeGitStatus`、`worktreeGitDiff`、`worktreePrs`、`worktreeTerminals` | `fs` 变更仅失效 `tree`/`file`（不失效 `search`）；`git` 变更仅失效 `gitStatus`/`gitDiff`（前缀 `['worktree', wid, 'git']`，不失效 `prs`） |
| **会话与队列（5）** | `sessionsRoot`、`sessions`、`session`、`transcript`、`sessionQueue` | `session` 变更精准 patch 元数据；`run`/`run_queue` 联动刷新会话、记录与队列 |
| **代码批注（2）** | `codeCommentsRoot`、`codeComments` | `code_comment` 变更失效 `codeCommentsRoot` |
| **待办 / 工作流 / 连接器 / Swarm（10）** | `inbox`、`inboxItem`、`workflows`、`workflowRuns`、`connectorsRoot`、`connectors`、`connectorWhitelist`、`connectorBotAcl`、`swarmTasks`、`swarmMessages` | `workflow`/`connector` 优先原地 patch 状态字段，同时失效关联子资源 |

---

## 3. 通道一：Global Delta SSE 与 `ChangeSyncBridge`

通道一负责让全局列表、未读数、连接器状态、工作流、待办、Worktree 文件与 Git 变更保持实时一致。

### `watchChanges` 同步状态机（`src/lib/api/watch-changes.ts`）

- 初始游标来自 `GET /v1/bootstrap` 返回的 `latest_change_seq`。
- **主通道**：连接 `GET /v1/events/stream`（携带 `Last-Event-ID`），持续接收 `GlobalDeltaEvent`。
- **兜底追平**：首次补偿或 SSE 断流时自动调用 `GET /v1/events/changes?after=<lastSeq>&limit=200` 批量拉取并转换为统一的 `GlobalDeltaEvent[]`。
- **退避与前台唤醒**：失败按 `1s → 2s → 4s … 30s` 指数退避；窗口处于后台（`document.visibilityState === 'hidden'`）时断流重连间隔降频为 `30s`，切回前台立即调用 `poke()` 结束等待并立刻重连。
- **重置与熔断**：服务端下发 `resync_required` 或返回游标小于本地 `lastSeq` 时触发 `onReset()` 定向重拉关键快照；收到 `401` 立即停止循环。此外，`ChangeSyncBridge` 保留每 `15s` 刷新一次健康状态的兜底定时器。

```mermaid
stateDiagram-v2
  [*] --> Connecting: start() + bootstrap latest_change_seq
  Connecting --> LiveSSE: GET /v1/events/stream 连通
  Connecting --> CatchUpChanges: SSE 建流失败或需补偿
  Connecting --> Stopped401: 401 Unauthorized

  LiveSSE --> LiveSSE: 收到 Delta -> onDeltas() 推进 lastSeq
  LiveSSE --> Resetting: resync_required 或 seq 倒退
  LiveSSE --> CatchUpChanges: 流断开 -> 兜底追平
  LiveSSE --> Stopped401: 401 Unauthorized

  CatchUpChanges --> LiveSSE: /v1/events/changes 追平成功
  CatchUpChanges --> Resetting: resync_required 或 seq 倒退
  CatchUpChanges --> Retrying: 网络/5xx 失败
  CatchUpChanges --> Stopped401: 401 Unauthorized

  Resetting --> LiveSSE: onReset() 定向重拉并更新游标
  Retrying --> CatchUpChanges: 退避到期（1s~30s / 后台30s）或回前台 poke()
  Stopped401 --> [*]: 等待用户重新连接
```

### 24 类实体的 Patch / Invalidate 映射（`change-sync-bridge.ts`）

| 实体（`delta.entity`） | 处理策略 | 说明 |
| --- | --- | --- |
| `session` | 原地 patch + 按需失效列表 | 直接更新 `title`、`pinned`、`muted`、`unread_count`、`latest_seq`、`queued_count`、`archived_at` 等字段 |
| `run` | 失效 `session` / `transcript` / `sessions` / `health` | 刷新运行态与最新落盘记录 |
| `run_queue` | 失效 `sessionQueue` + `session` | 更新排队消息列表与 `queued_count` |
| `bot` | 原地 patch + 失效关联键 | 直接更新 `name`、`folder_id`、`folder_position`、`enabled`、`paused`、`muted`、`default_model` 等 |
| `bot_folder` | 失效 `botFolders` + `bootstrap`（删夹联动刷新 `bots`） | 实时同步文件夹创建、重命名、重排与安全解散后的 Bot 归属 |
| `project`、`worktree` | 失效项目/Worktree 列表与详情 | 同步新建、归档、分支与端口信息 |
| `inbox` | 失效 `inbox` 列表与 `inboxItem` + `bootstrap` | 刷新待办中心与未处理角标 |
| `workflow`、`workflow_run` | 原地 patch `workflow` + 失效 `workflowRuns` | 更新启停开关与最近运行状态 |
| `connector` | 原地 patch 连接态 + 失效白名单/ACL | 同步 `connection_state`、`last_error`、`whitelist_count` |
| `code_comment` | 失效 `codeCommentsRoot` | 同步代码审阅批注增删改 |
| `memory`、`memory_tidy` | 失效对应 Bot 记忆列表、主题与整理记录 | 保障多端编辑记忆即时可见 |
| `settings` | 失效 `settings` + `bootstrap` | 刷新全局配置与引导状态 |
| `harness`、`models` | 失效 `harnesses` + `bootstrap` | 刷新可用运行时与模型状态 |
| `fs`、`git` | 按 `worktree_id`：`fs` 仅失效 `tree`/`file`（不失效 `search`）；`git` 仅失效 `gitStatus`/`gitDiff`（前缀 `['worktree', wid, 'git']`，不失效 `prs`） | 工作区文件树与 Diff 面板自动刷新 |
| `swarm_task`、`swarm_dispatch`、`bot_message` | 失效对应 `swarmTasks` / `swarmMessages` | 刷新多 Bot 协作任务与邮箱 |
| `host_bridge` | 失效 `hosts` + 刷新 `health` | 刷新桌面宿主桥接在线状态与健康度 |

---

## 4. 通道二：单会话流（`SessionStreamService`）与发消息对账

### 14 种单会话 SSE 事件（`SessionEventType`）

打开某个会话后，`SessionStreamService` 建立 `GET /v1/sessions/{sid}/stream`（支持 `Last-Event-ID` 断点续传），统一承接 `native`、`claude`、`codex`、`agy` 与 `btw` 会话的实时推送：
- **流式内容与草稿**：`text.delta`、`thinking.delta`、`run.state`（终态）与 `error` 驱动 `store/shell` 的 `drafts` slice，实现低延迟逐字渲染与收口（`tool.started` / `tool.delta` / `tool.finished` 不写 `drafts`）；
- **运行、工具与队列**：`run.state`、`context.updated`、`queue.updated`、`error`、`tool.finished` —— 当收到 `tool.finished`、`error`、`run.state` 终态（`completed`、`failed`、`cancelled`、`interrupted`）或 `resync_required` 时，均会触发 `transcript` query 失效（`run.state` 终态与 `resync_required` 同时失效 `session`），由落盘记录整步替换草稿；
- **审批与交互**：`approval.requested`、`approval.resolved`、`suggestion.generated` —— 实时更新审批卡片与后续建议；
- **浏览器协同**：`browser.agent_cursor`、`browser.handoff_required` —— 联动工作台浏览器标签的光标叠加与人工接管横幅。

### `OutgoingDeliveryService`（幂等发送与队列分流）

- 每条用户消息先生成 UUID 作为 `client_id`（同时作 `Idempotency-Key` 请求头），立刻写入 `store/shell` 的 `outgoing`（状态 `sending`）。
- **普通发送**：后端返回 `202` 后进入 `queued`，并在落盘记录出现对应 `input_id` 时移除待发项；若网络失败或 5xx 则标为 `failed`，支持以同一个 `client_id` 幂等重发，服务端去重绝不产生重复消息。
- **队列分流**：当 `deliveryMode === 'queue'` 或响应包含 `queue_item_id` 时，立即从本地 `outgoing` 移除并失效 `sessionQueue` query，由服务端待发送队列接管展示。
- **不可重试拒绝态**：收到 **`400`、`403`、`413`、`422`** 时标记为 `rejected`，禁止重发，仅允许用户放弃该条消息。

```mermaid
sequenceDiagram
  participant User as 用户 Composer
  participant Out as OutgoingDeliveryService
  participant Shell as store/shell (outgoing & drafts)
  participant API as ello serve (/v1/sessions/{sid})
  participant Stream as SessionStreamService
  participant QC as QueryClient (transcript)

  User->>Out: send(sid, text, attachments)
  Out->>Shell: putOutgoing(clientId, status="sending")
  Out->>API: POST /messages (Idempotency-Key: clientId)
  API-->>Out: 202 { input_id }（或 delivery_mode="queue" 转队列）
  Out->>Shell: outgoingAccepted(clientId, input_id)
  API-->>Stream: SSE text.delta / thinking.delta / tool.*
  Stream->>Shell: applyStreamEvent -> 更新 drafts 逐字渲染
  API-->>Stream: SSE run.state (status="completed")
  Stream->>QC: invalidateQueries(transcript(sid))
  QC->>API: GET /records 拉取落盘记录
  QC-->>Shell: 落盘记录匹配 input_id -> 清理 outgoing 并整步替换 drafts
```

---

## 5. 三大 Zustand Store 边界、持久化与 LRU 回收

三个 Store 均采用纯函数 `StateCreator` 按 slice 组织，组件内用 selector 订阅，React 之外用 `get*State()` 读取：

| Store | Slices | 持久化现状 | 内存治理与边界 |
| --- | --- | --- | --- |
| **`store/shell`** | `connection`、`drafts`、`outgoing` | 不持久化 | `outgoing` 的已投递去重记录最多保留 `32` 条（`MAX_DELIVERED_CLIENT_ENTRIES = 32`）；不含服务端实体列表 |
| **`store/prefs`** | `appearance`、`composer`、`connection`、`layout`、`notifications`、`terminal` | `localStorage` 的 `ello.prefs`（**`VERSION = 5`**，含低版本迁移） | 绝不存 Token；修改 `VERSION` 时必须同步检查 `public/theme-boot.js`（当前兼容 v3/v4/v5） |
| **`store/ui`** | `drafts`、`overlays`、`view`、`workbench` | 大部内存态；**启动时会读取 `localStorage` 的 `ello.workbench.tabs`** 恢复右侧工作台标签，并经 `VALID_PANEL_TAB_KINDS` 清洗非法旧值 | 有界 LRU：`drafts` 上限 `100`（`MAX_DRAFTS`）、`expanded` 上限 `500`（`MAX_EXPANDED`）、`scroll` 上限 `200`（`MAX_SCROLL`）；淘汰或清理带图片草稿时自动调用 `URL.revokeObjectURL` 回收 `blob:` 内存 |
