# 前端数据流、强类型契约与双通道实时同步

本文档说明 `@ello/app` 从 Protobuf 到 TypeScript 的编译期强类型链路、每主机隔离的 `ConnectionSession` 与 `QueryClient` 缓存模型、Global Delta SSE（含跨工作台 `workbench.command` 分发）断流追平状态机，以及单会话流式草稿与 JSONL v4 落盘记录的对账协议。
- **源码目录**：`client/packages/app/src/lib/api/`、`client/packages/app/src/features/connection/model/`、`client/packages/app/src/store/`
- **关联文档**：[前端与桌面端架构总览](client-architecture.md) · [实时流式同步协议](../backend/realtime-streaming-protocols.md) · [全栈开发实战](../guides/fullstack-feature-walkthrough.md)

---

## 1. IDL → OpenAPI → `openapi-fetch` 强类型链路

为彻底消除手写接口 DTO 导致的前后端字段漂移，客户端所有 HTTP 调用均绑定在由 Protobuf 自动生成的单一类型链上：

```mermaid
flowchart LR
  Proto["idl/public/*.proto\n(10 个公开业务域契约)"] -->|"make openapi\n(gen_idl.sh)"| OpenAPI["docs/openapi.json\n(159 路径 / 208 操作 / 0 internal)"]
  OpenAPI -->|"pnpm --filter @ello/app gen:api\n(openapi-typescript)"| Schema["src/lib/api/schema.d.ts\n(编译期只读生成文件)"]
  Schema --> Client["openapi-fetch ApiClient\n(src/lib/api/client.ts & domains/*)"]
  Client --> Zod["Zod 4 运行时校验层\n(SSE 帧 / 错误信封 / 动态载荷)"]
```

**核心工程约束**：
- **编译期零盲区**：`src/lib/api/domains/*` 基于 `openapi-fetch` 与 `paths` 类型封装领域方法，路径参数、Query 参数、请求体及响应体在 `pnpm typecheck` 阶段全量校验；严禁手改 `schema.d.ts` 或用 `as any` 绕过契约。
- **运行时边界防御**：对长连接 SSE 事件帧、结构化错误信封 `ApiError { status, code, message, retryable, details }` 以及外部动态工具参数使用 Zod 4 解析，防止畸形载荷击穿 React 渲染树。
- **确定性错误分流**：
  - `401 UNAUTHORIZED`：立即终止当前 `ConnectionSession` 的全部 SSE/WS 流并清理非本机失效令牌，切换至单色 401 重新配对卡，绝不死循环重试；
  - `409`（`REVISION_CONFLICT` / `ETAG_CONFLICT` / `DIFF_STALE`）：保留用户当前编辑态，内联展示版本冲突提示并重拉最新修订号；
  - `422 VALIDATION_ERROR`：不可重试的请求参数或状态迁移错误，直接向调用方抛出明确提示；
  - `503` 或网络抖动：进入指数退避重连，已连通的工作台保持当前画面并由顶部轻横幅与底栏显示重连倒计时；主动取消的请求经 `isAbort(err)` 静默忽略。

---

## 2. 每主机独立 `ConnectionSession` 与零轮询 `QueryClient`

用户通过左下角 `HostSwitcher` 在本机与远端配对主机之间切换时，为防止旧主机延迟返回的请求或残余 SSE 事件污染新主机视图，`ConnectionProvider` 采用**代际隔离（Epoch Isolation）**模型：

1. **一连接一实例**：每次建连、切主机或重新认证均递增连接代际号，实例化全新的 `ConnectionSession`，内含专属的 `AbortController`、`ApiClient`、独占 `QueryClient`、`ChangeSyncBridge` 与 `SessionStreamService`。
2. **断开即销毁**：切走或断开时立即触发旧会话 `AbortController.abort()`，关闭所有打开的 SSE 流与终端/宿主票据请求，释放本地 `blob:` 引用并丢弃旧 `QueryClient`。
3. **纯事件驱动缓存配置**：每个 `QueryClient` 统一设定 `staleTime: Infinity`、`refetchOnWindowFocus: false`、`retry: false`、`gcTime: 5 * 60_000`。任何已拉取的列表或详情在收到 SSE 增量变更前始终视为最新，组件层严禁编写 `setInterval` 轮询业务接口。

---

## 3. 通道一：Global Delta SSE、增量追平与跨工作台指令分发

全局控制面同步由 `watch-changes.ts` 与 `ChangeSyncBridge` 驱动，负责把服务端 SQLite `WriteTx` 提交的 `change_events` 转化为对 `QueryClient` 的精确修补或定向失效，并同步跨工作台 UI 指令。

### 3.1 建流、追平与重同步状态机

```mermaid
stateDiagram-v2
  [*] --> Bootstrap: "GET /v1/bootstrap 获取快照与 latest_change_seq"
  Bootstrap --> TicketAndStream: "以 latest_change_seq 初始化游标，换取 30s stream-ticket"
  TicketAndStream --> LiveSSE: "GET /v1/events/stream 连通（15s : ping 心跳）"
  TicketAndStream --> CatchUp: "SSE 建流失败或断线"
  TicketAndStream --> Halted401: "401 令牌吊销"

  LiveSSE --> LiveSSE: "收到 change_event -> 原地 patch 或定向 invalidate，推进 lastSeq"
  LiveSSE --> LiveSSE: "收到 workbench.command -> 路由至目标 Bot Space 铺场/清场"
  LiveSSE --> CatchUp: "网络中断或心跳超时"
  LiveSSE --> FullResync: "收到 resync_required 或 seq 回退"
  LiveSSE --> Halted401: "401 令牌吊销"

  CatchUp --> LiveSSE: "GET /v1/events/changes?after=lastSeq&limit=200 追平完毕并重建 SSE"
  CatchUp --> FullResync: "服务端返回 resync_required=true（超出日志保留窗口）"
  CatchUp --> Backoff: "网络不可达 / 503"
  CatchUp --> Halted401: "401 令牌吊销"

  FullResync --> LiveSSE: "重载 bootstrap 与活跃查询快照，对齐最新游标"
  Backoff --> CatchUp: "1s->30s 指数退避到期（窗口切回前台立即唤醒）"
  Halted401 --> [*]
```

### 3.2 实体增量映射与跨工作台 `workbench.command`

| 事件 / 实体类别 | 前端同步动作 | 设计目的与关键不变量 |
| :--- | :--- | :--- |
| **`session` / `bot`** | 原地 `patch` 高频标量字段（未读数、`last_read_seq` 重算 `unread_count`、`paused`、`muted`、`folder_id`），涉及 `run` 状态跳变时同步刷新关联 Bot 活跃计数 | 侧栏未读与运行呼吸点毫秒级跳变，避免整表重拉闪烁 |
| **`work_item` / `inbox`** | 刷新对应工作项详情、评论列表（含 `active_ask`）以及总控台/侧栏 `Needs you` 计数 | 多端拍板或新提问取代旧提问时实时联动吸底回复栏 |
| **`workflow` / `connector` / `outbox_item`** | 失效对应工作流列表/运行记录、连接器完整授权快照（含 `allowed_bot_ids` 与白名单计数）与一次性等待列表 | 确保定时任务完赛回写与外发重试状态准确 |
| **`fs` / `git`** | 仅失效目标 `worktree_id` 下的文件树、已打开文件缓存或 Git 状态/Diff | 严格限定在单工作树半径内，不惊群刷新远端 PR 或其他项目 |
| **跨工作台 `workbench.command`** | 经全局 SSE（携带 `bot_id`、`session_id`、`lease_id`）交由 `workbench-command-dispatcher` 处理：打开终端（附着真实 `terminal_id`）/文件/内置浏览器，或响应 `cleanup_lease` 自动关闭到期租约创建的临时标签 | 即使用户正停留在其他 Bot Space、总控台或设置页，后台铺场也能落位并按当前 Hash 路由准确弹出 `StageReadyBanner`（交互规则见 [分屏工作台与自动铺场规范](../product/08-bot-spaces-code-and-terminal.md)） |

---

## 4. 通道二：Per-Session SSE 流式草稿与落盘记录对账

当用户在工作台中打开某个会话页签时，`SessionStreamService` 换取会话通道一次性票据并订阅 `GET /v1/sessions/:sid/stream`（支持 `Last-Event-ID` 续传），消费四引擎归一化的流事件：

```mermaid
sequenceDiagram
  autonumber
  participant Composer as "SessionComposer"
  participant API as "ello-server (/v1/sessions/:sid)"
  participant Stream as "SessionStreamService"
  participant Buffer as "store/stream-buffer"
  participant QC as "QueryClient (transcript & session)"

  Composer->>Buffer: "生成 client_id (UUID) 登记乐观待发消息（含图片与代码批注 ID）"
  Composer->>API: "POST /messages (Header: Idempotency-Key = client_id)"
  API-->>Composer: "202 Accepted (run_id 或 queue_item_id)"

  loop Run 执行期高频流事件
    API-->>Stream: "run.started / text.delta / thinking.delta / tool.started / tool.delta"
    Stream->>Buffer: "按 (session_id, run_id, item_index) 累加流式草稿片段"
    API-->>Stream: "approval.requested / browser.handoff_required / browser.agent_cursor"
    Stream->>QC: "实时更新内联审批卡、对话流人工接力提示条与浏览器虚拟光标"
  end

  API-->>Stream: "tool.finished / run.state (completed | failed | cancelled | interrupted)"
  Stream->>QC: "invalidateQueries(['transcript', sid]) 拉取 GET /records"
  QC->>API: "GET /v1/sessions/:sid/records"
  API-->>QC: "返回权威 JSONL v4 落盘节点（含 input_id 与完整工具输出）"
  QC->>Buffer: "按 input_id 销账待发项，并以落盘节点原子替换对应 run_id 的内存流式草稿"
```

**对账与防重影不变量**：
1. **单时间线活态融合**：渲染层将 `QueryClient` 中已落盘的 JSONL v4 节点与 `stream-buffer` 中尚未落盘的活跃 `run_id` 草稿按轮次合并为单一连续时间线；一旦落盘查询返回包含该 `run_id` 终态或对应 `item_index` 的持久记录，立即裁剪内存缓冲，绝不出现“草稿与正式回答同时显示两遍”或“结束瞬间闪白”。
2. **发送幂等与队列一致性**：网络超时重发始终复用同一 `client_id`（服务端 `idempotency_keys` 幂等去重）；运行中以排队模式（`queue`）发出的消息完整保留引用回复、`codeCommentIds` 与图片附件生命周期，直至被调度器消费转为正式输入节点。
3. **跨页面联动不漏事件**：`SessionStreamService` 同步监听 `browser.handoff_required` 与 `browser.agent_cursor`，即使目标网页标签尚未在前台展开，也会在对话流锚定接力跳转提示并在对应 `BrowserTab` 同步接管状态。
