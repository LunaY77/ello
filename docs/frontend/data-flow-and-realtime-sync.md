# 前端数据流、强类型契约与双通道实时同步

本文档说明 `@ello/app` 从 Protobuf 到 TypeScript 的编译期强类型链路、每主机隔离的 `ConnectionSession` 与零轮询 `QueryClient` 缓存模型、Global Delta SSE（含 `run.activity` 实时委派感知、`workbench.command` 与 `ui.navigate` 桌面跳转）、按需单流围观 `LiveDelegationPeekPane`、`/btw` 旁问面板与真实 `inb_*` 审批消费，以及全局一叠 `LiveDeckOverlay` 的 `around_seq` 原话切片加载机制。
- **源码目录**：`client/packages/app/src/lib/api/`、`client/packages/app/src/features/connection/model/`、`client/packages/app/src/features/approvals/components/deck/`、`client/packages/app/src/features/session/components/delegation/`、`client/packages/app/src/features/workspace-panel/components/workbench/`
- **关联文档**：[前端与桌面端架构总览](client-architecture.md) · [实时流式同步协议](../backend/realtime-streaming-protocols.md) · [全栈开发实战](../guides/fullstack-feature-walkthrough.md)

---

## 1. IDL → OpenAPI → `openapi-fetch` 强类型链路

客户端所有公开控制面 HTTP 请求均绑定在由 Protobuf 自动生成的强类型链上：

```mermaid
flowchart LR
  Proto["idl/public/*.proto\n(11 份控制面业务域契约)"] -->|"make openapi\n(gen_idl.sh)"| OpenAPI["docs/openapi.json\n(269 操作 / 0 internal)"]
  OpenAPI -->|"pnpm --filter @ello/app gen:api\n(openapi-typescript)"| Schema["src/lib/api/schema.d.ts\n(编译期只读生成文件)"]
  Schema --> Client["openapi-fetch ApiClient\n(src/lib/api/client.ts & domains/*)"]
  Client --> Zod["Zod 4 运行时校验层\n(SSE 帧 / 错误信封 / 动态载荷)"]
```

**工程约束与确定性错误分流**：
- **零手工漂移**：`src/lib/api/domains/*` 基于 `openapi-fetch` 与生成的 `paths` 类型封装领域接口，路径参数、Query 参数与请求/响应体在 `pnpm typecheck` 阶段全量校验；严禁手改 `schema.d.ts` 或用 `as any` 绕过契约。
- **确定性错误处理（扁平 RFC 9457 `ProblemDetail` + 35 码双语词典）**：
  - `401`（`auth.unauthenticated` / `auth.pairing_invalid`）：立即中止当前 `ConnectionSession` 的全部 SSE/WS 流并清理非本机失效凭据，展示单色 401 重新配对卡，绝不死循环重试；上游引擎或连接器认证失败固定返回 `502`（`harness.auth_required` / `connector.auth_error`，`origin: 'upstream'`），绝不误触发控制面登出；
  - `409`（`common.revision_conflict` / `common.resource_busy` / `common.conflict` / `collab.already_resolved` / `common.idempotency_conflict`）：保留草稿并原地收敛（如他端已答复的决策卡自动收敛为已答回执，`/btw` 合并遇主会话忙碌展示双语温和阻断提示；`common.idempotency_conflict` 保留草稿并重新签发 `Idempotency-Key`）；
  - `422`（`common.validation_error` / `harness.context_overflow`）：由 `retryable: false` 判定不可重试，直接向用户展示友好提示与 `hint` 恢复建议；
  - `503` / `504`（`common.service_unavailable` / `common.timeout`）或网络抖动：进入 `1s -> 30s` 指数退避重连，切回前台窗口立即唤醒重试。

---

## 2. 每主机独立 `ConnectionSession` 与零轮询 `QueryClient`

用户通过侧栏底部主机切换器在多主机间切换时，`ConnectionProvider` 严格执行**代际隔离（Epoch Isolation）**：

1. **一连接一实例**：每次建连、切主机或重新认证均递增连接代际号，构造全新 `ConnectionSession`（内含专属 `AbortController`、`ApiClient`、独占 `QueryClient`、`ChangeSyncBridge` 与 `SessionStreamService`）。
2. **断开即销毁**：切走或断开时立即触发旧 `AbortController.abort()`，关闭全部 SSE 流与票据请求，释放未发草稿中的 `blob:` URL 并销毁旧 `QueryClient`。
3. **纯事件驱动缓存**：`QueryClient` 统一配置 `staleTime: Infinity`、`refetchOnWindowFocus: false`、`retry: false`、`gcTime: 5 * 60_000`。除活跃终端运行期按需探测端口外，业务实体均由 SSE 驱动更新。

---

## 3. 通道一：Global Delta SSE、`run.activity`、`workbench.command` 与 `ui.navigate`

`ChangeSyncBridge`（`features/connection/model/change-sync-bridge.ts`）从 `bootstrap.latest_change_seq` 起步换取 30s 一次性流票据订阅 `GET /v1/events/stream?client=gui`（15s `: ping` 心跳），优雅断流或网络异常均自动经 `GET /v1/events/changes?after=lastSeq&limit=200` 增量追平，超出日志保留窗口收到 `resync_required` 时重载 bootstrap 快照，且所有原地 patch 强制校验 `revision` 单调递增防乱序回退：

```mermaid
stateDiagram-v2
  [*] --> Bootstrap: "GET /v1/bootstrap 获取快照与 latest_change_seq"
  Bootstrap --> TicketAndStream: "以 latest_change_seq 初始化游标，换取 30s stream-ticket"
  TicketAndStream --> LiveSSE: "GET /v1/events/stream 连通（15s : ping 心跳）"
  TicketAndStream --> CatchUp: "SSE 建流失败或断线"
  TicketAndStream --> Halted401: "401 令牌吊销"

  LiveSSE --> LiveSSE: "实体 delta -> 原地 patch 或定向 invalidate，推进 lastSeq"
  LiveSSE --> LiveSSE: "run.activity -> 原地更新 session.active_run 与 sessionDelegations"
  LiveSSE --> LiveSSE: "workbench.command -> 路由至目标 Bot 空间铺场/清场"
  LiveSSE --> CatchUp: "网络中断或心跳超时"
  LiveSSE --> FullResync: "收到 resync_required 或 seq 回退"
  LiveSSE --> Halted401: "401 令牌吊销"

  CatchUp --> LiveSSE: "GET /v1/events/changes 追平完毕并重建 SSE"
  CatchUp --> FullResync: "服务端返回 resync_required=true"
  CatchUp --> Backoff: "网络不可达 / 503"
  CatchUp --> Halted401: "401 令牌吊销"

  FullResync --> LiveSSE: "重载 bootstrap 与活跃查询快照，对齐最新游标"
  Backoff --> CatchUp: "1s->30s 指数退避到期（切回前台立即唤醒）"
  Halted401 --> [*]
```

### 3.1 实体与事件同步映射

| 事件 / 实体类别 | 前端同步动作 | 关键设计不变量 |
| :--- | :--- | :--- |
| **`run.activity`**（`entity: 'run', op: 'activity'`） | 原地 `setQueryData` 修补子会话 `queryKeys.session(sid)` 的 `active_run`（`status` / `current_activity` / 终态清零）及父会话 `sessionDelegations` 列表对应委派条目的 `status` 与 `current_activity` | **零额外 SSE 开销**：即使一个会话并行委派多名队友，底部活态胶囊 `LiveDelegationPill` 与列表浮层完全由单条 Global SSE 实时驱动，严禁为后台未围观的子会话预先开启 N 路 Per-Session SSE |
| **`session` / `bot` / `memory`** | 原地按 `revision` 单调校验修补标量字段（`unread_count`、`last_read_seq`、`paused`、`muted`、`folder_id`），并失效 Bot/Project 记忆与提示词预览缓存 | 侧栏、画布泳道、单 Bot 概览与记忆面板毫秒级响应，无乱序回写 |
| **`work_item` / `inbox` / `github_snapshot`** | 刷新工作项详情/评论/共享/产物、4 类统一审批、浏览器接力查询、GitHub PR 快照、全局 `useAttention` 计数及打开中的 `LiveDeckOverlay` 队列 | 多端、CLI 或会内拍板后，侧栏、Mission Control、会话内决策卡与全局一叠即时联动收敛 |
| **`automation` / `automation_run` / `once_wait` / `event_wait` / `connector`** | 失效自动化规则、运行记录、一次性与事件等待列表及连接器授权快照 | 保证定时任务回写、事件等待与外发重试状态准确 |
| **`worktree` / `terminal` / `fs` / `git` / `browser`** | 精准失效对应 `worktree_id` 的文件树、Git Diff、托管终端/端口列表与浏览器标签/接力状态 | 变更半径严格收敛在单 Worktree 与关联标签内 |
| **`workbench.command`（`op: 'command'`）** | 交由 `workbench-command-dispatcher` 在目标 Bot 空间打开终端（附着真实 `terminal_id`）/文件/内置浏览器，或响应 `cleanup_lease` 自动回收租约临时标签并回执 `/v1/workbench/ack` | 停留在其他页面时后台铺场仍准确落位并弹出 `StageReadyBanner` |
| **`ui.navigate`（`op: 'navigate'`）** | 交由 `dispatchUINavigate` 承接 `POST /v1/workbench/focus`（`ello open`）指令：执行 `request_id` 幂等去重与 `10s` 过期丢弃，默认 `focus: false` 仅后台挂载绝不抢焦点，仅显式 `focus: true` 时切换路由或打开一叠，并回执 `status: 'navigated'` | 保持人类焦点礼仪与多端温和协作 |

---

## 4. 通道二：Per-Session SSE、按需单流委派围观与 `/btw` 旁问

### 4.1 主会话流式草稿与落盘记录对账

打开主会话时，`SessionStreamService` 订阅 `GET /v1/sessions/:sid/stream`（支持 `Last-Event-ID` 续传）：

```mermaid
sequenceDiagram
  autonumber
  participant Composer as "SessionComposer"
  participant API as "ello-server (/v1/sessions/:sid)"
  participant Stream as "SessionStreamService"
  participant Buffer as "store/stream-buffer"
  participant QC as "QueryClient (transcript & session)"

  Composer->>Buffer: "生成 client_id (UUID) 登记乐观待发消息（含图片与批注 ID）"
  Composer->>API: "POST /messages (Header: Idempotency-Key = client_id)"
  API-->>Composer: "202 Accepted (run_id 或 queue_item_id)"

  loop Run 执行期高频流事件
    API-->>Stream: "run.started / text.delta / thinking.delta / tool.started / tool.delta"
    Stream->>Buffer: "按 (session_id, run_id, item_index) 累加流式草稿片段"
    API-->>Stream: "approval.requested / browser.handoff_required / browser.agent_cursor"
    Stream->>QC: "实时刷新内联审批卡、决策卡、人工接力提示与浏览器虚拟光标"
  end

  API-->>Stream: "tool.finished / run.state (completed | failed | cancelled | interrupted)"
  Stream->>QC: "invalidateQueries(['transcript', sid]) 拉取 GET /records"
  QC->>API: "GET /v1/sessions/:sid/records"
  API-->>QC: "返回权威 JSONL v4 落盘节点（含 input_id 与完整输出）"
  QC->>Buffer: "按 input_id 核销待发项，以落盘节点原子替换内存流式草稿"
```

### 4.2 单流按需围观：`LiveDelegationPeekPane`

当用户从底部 `LiveDelegationPill` / `LiveDelegationPopover` 点选某位正在干活的队友，右侧分屏打开 `LiveDelegationPeekPane`：

1. **按需单流生命周期**：仅当该分屏标签处于激活可见态（`isActive === true`）时，才按需建立**唯一一条** `GET /v1/sessions/{child_sid}/stream`；当标签失活、切换另一位队友或关闭分屏时，立即中止并释放旧流，彻底防止多路后台 SSE 泄漏。
2. **数据融合**：将 `useTranscript(childSessionId)`（落盘记录）、`useStreamBuffers(childSessionId)`（实时增量）与 `useSessionDelegations(parentSessionId)`（同会话全部队友列表，供顶栏一键切台）融合渲染于 `DelegatedSessionPeekPane`。
3. **强类型内联决策保护**：在围观分屏内处理队友待办时，严格按真实 `InboxItem.kind`（`choice`、`cmd`、`browser_write`、`computer_foreground`、`soul_edit`、`browser_handoff`）构造对应 `ResolveInboxItemRequest` 载荷，强制校验 `expected_revision`、`expected_args_hash`（高危类缺失哈希自动引导跳往完整会话处理）、同步互斥锁与按指纹缓存的稳定 `Idempotency-Key`。

### 4.3 `/btw` 旁问面板与真实 `inb_*` 审批：`LiveSideQuestionPane`

在主会话中发起 `/btw` 旁问后，右侧分屏挂载 `LiveSideQuestionPane`（`features/workspace-panel/components/workbench/LiveSideQuestionPane.tsx`）：

1. **真实控制面全链路**：调用 `POST /v1/sessions/{sid}/fork`（`mode: 'btw'`）创建旁问会话，订阅 `GET /v1/sessions/{side_id}/stream` 实时接收回答（复开已有旁问时拉取 `GET /v1/sessions/{side_id}/records` 无损水合历史轮次与终态）；
2. **真实 `inb_*` 审批消费**：当旁问线程运行工具触发 `approval.requested` 事件时，严格消费服务端推送的真实 `inbox_item_id`（`inb_*`）、`args_hash` 与 `revision`，并立即 `invalidateQueries(['inbox'])` 保持侧栏与通知同步，绝不伪造前端本地审批 ID；
3. **合并与晋升**：支持 `POST /v1/sessions/{sid}/side-chats/{side_id}/merge`（将结论并回主对话并生成 `SideQuestionFoldRow`）与 `POST /v1/sessions/{side_id}/promote`（无损晋升为独立完整会话）；若合并时主会话正忙（`409 common.resource_busy`），界面展示温和双语提示并保留操作入口，绝不泄露原始错误码。

---

## 5. 全局一叠 `LiveDeckOverlay` 与 `around_seq` 原话切片

全局唯一「一叠（`LiveDeckOverlay`，挂载于 `Root.tsx`）」打通工作项审阅、原话溯源与拍板续跑的全链路数据流：

1. **多入口锁序队列**：接收来自会话内决策卡、`SessionTasksBar`、Mission Control（支持 `scopedQueue` 锁定当前筛选结果）、侧栏「等你处理」、系统通知或 `⌘K` 的工作项 ID；通过 `overlays.ts` 自动过滤 `inb_*` 非工作项 ID，并以单调 `openSeq` 保证队列状态干净重置；
2. **`around_seq` 双向按需原话切片**：右侧 `DeckReadonlyTranscript` 读取主锚点序列号，首屏请求 `GET /v1/sessions/{sid}/records?around_seq=<anchor_seq>&before_limit=12&after_limit=12`（无锚点时拉取最近 25 条），仅加载锚点附近轻量切片而不全量拉取长对话；支持向上/向下按需分页补载，点击原话锚点触发 `1.6s` `.ello-source-hit` 高亮滚动定位；
3. **原子拍板、草稿持久化与冲突收敛**：
   - 未提交的选项、补充文字与上传附件按 `item:<id>` 持久化，断网保留草稿可重试；
   - 提交决策优先调用原子 `POST /v1/inbox/{id}/resolve`（携带 `attachments[]`、`expected_revision`、`expected_args_hash` 与指纹绑定 `Idempotency-Key`），普通评论支持 `plain: true/false` 控制是否唤醒 Bot；
   - 遇到 `409`（他端已答复）时自动刷新最新详情并原地无缝收敛，完成后按跨 Bot 锁序队列自动切至下一件待处理工作项。
