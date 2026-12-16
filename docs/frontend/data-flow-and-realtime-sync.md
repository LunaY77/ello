# 前端数据流、TanStack Query 与实时同步专篇

> **Agent 速查卡**
> - **源码入口**：API 客户端与契约 `client/packages/app/src/lib/api/`（`client.ts`、`schema.d.ts`、`sse.ts`、`watch-changes.ts`、`errors.ts`、`domains/`）；连接会话与同步桥接 `client/packages/app/src/features/connection/model/`；本地状态 Store `client/packages/app/src/store/`
> - **权威契约链**：`idl/public/*.proto` → `make openapi`（`bash server/script/gen_idl.sh`）→ [`docs/openapi.json`](../openapi.json) → `pnpm --dir client --filter @ello/app gen:api` → `src/lib/api/schema.d.ts`
> - **不可违反的边界**：服务端实体一律存在 `ConnectionSession` 独占 `QueryClient`（`staleTime: Infinity`），绝不复制到 Zustand；变更同步由 Global Delta SSE + 兜底 `/v1/events/changes` 驱动，禁止组件自行定时轮询；修改 `ello.prefs` 版本号时必须同步更新 `public/theme-boot.js`
> - **相关文档**：[前端总览](client-architecture.md)、[Electron 桌面端专篇](desktop-electron.md)、[核心界面模块指南](core-features-guide.md)、[后端实时流协议](../backend/realtime-streaming-protocols.md)
> - **验证命令**：`pnpm --dir client --filter @ello/app gen:api && make client-check`

---

## 1. IDL → OpenAPI → TypeScript 零漂移契约链

前端与 Go `ello-server` 之间通过自动代码生成保持接口类型完全一致：

```text
idl/public/*.proto (11 份公开 Protobuf)
  ──(bash server/script/gen_idl.sh / make openapi)──▶ docs/openapi.json (154 路径 / 201 操作)
  ──(pnpm --dir client --filter @ello/app gen:api)──▶ src/lib/api/schema.d.ts
  ──(openapi-fetch)──▶ ApiClient（src/lib/api/client.ts & domains/）
```

- **编译期强类型**：`ApiClient` 基于 `openapi-fetch` 与生成的 `paths` 定义调用所有 `/v1/*` 接口，路径参数、请求体与响应字段均在 `pnpm typecheck` 阶段严格校验。
- **Zod 4 运行时边界**：对 SSE 流式事件帧、统一错误信封（`ApiError { status, code, message, details }`）、动态工具调用参数及浏览器人工接力载荷使用 `zod` 做运行时结构校验，拦截异常数据进入渲染树。
- **错误状态分类**：
  - `401`（`unauthorized`）：立即中止全局同步与会话流，界面切至未授权态等待更新 Token；
  - `409`：乐观锁版本冲突（`REVISION_CONFLICT` / `ETAG_CONFLICT` / `DIFF_STALE`）或状态已终结，由业务层定向提示合并或刷新；
  - `503`：控制面排水或暂时不可用，进入指数退避重连；
  - 请求主动中止经 `isAbort(error)` 识别并静默忽略。

---

## 2. 每连接独立 `QueryClient` 与事件驱动缓存

`ConnectionProvider` 每次建立新连接、切换主机或重新认证时递增连接代际并创建全新的 `ConnectionSession`：

- **独立 `QueryClient`**：配置 `retry: false`、`staleTime: Infinity`、`gcTime: 5 * 60_000`、`refetchOnWindowFocus: false`。拉取后的服务端数据默认视为新鲜，直到 Global/Session SSE 通知变更或本地写操作显式失效/修补缓存，彻底省去焦点切换和定时轮询的冗余请求。
- **彻底清理防串台**：断开或切换控制面时，中止内部 `AbortController`、关闭活跃流、回收本地 `blob:` 资源并清空 `QueryClient`，确保不同主机的数据绝不混用。
- **精细化 Query Key 失效**：按实体维度细分失效范围（如 `fs` 变更仅失效对应 Worktree 的文件树与文件详情，不影响搜索缓存；`git` 变更仅失效状态与 Diff，不触发远端 PR 列表重拉；`bot`、`session`、`workflow`、`connector` 的高频属性变更优先原地 patch）。

---

## 3. 通道一：Global Delta SSE 与增量兜底追平

全局增量通道由 `src/lib/api/watch-changes.ts` 与 `ChangeSyncBridge` 驱动：

1. 启动时从 `GET /v1/bootstrap` 获取初始游标 `latest_change_seq`；
2. 先换取 30 秒一次性 `stream-ticket` 建立 `GET /v1/events/stream`（携带 `Last-Event-ID`），持续接收实体变更帧并推进游标（服务端每 15 秒发送 `: ping\n\n` 心跳保活）；
3. 断流重连或首次补偿时调用 `GET /v1/events/changes?after=<lastSeq>&limit=200` 批量追平；
4. 网络异常按指数退避重试（后台标签页自动降频，切回前台立即唤醒重连）；
5. 收到 `resync_required` 或游标回退时触发 `onReset()` 重新拉取关键快照；收到 `401` 立即停机。

```mermaid
stateDiagram-v2
  [*] --> Connecting: "start() + bootstrap latest_change_seq"
  Connecting --> LiveSSE: "GET /v1/events/stream 连通"
  Connecting --> CatchUpChanges: "建流失败或需补偿"
  Connecting --> Stopped401: "401 Unauthorized"

  LiveSSE --> LiveSSE: "收到 Delta -> 原地 patch / 定向 invalidate 并推进 lastSeq"
  LiveSSE --> Resetting: "resync_required 或 seq 倒退"
  LiveSSE --> CatchUpChanges: "连接断开 -> 调用 /v1/events/changes 追平"
  LiveSSE --> Stopped401: "401 Unauthorized"

  CatchUpChanges --> LiveSSE: "增量追平完成"
  CatchUpChanges --> Resetting: "数据库已清理早期日志 (resync_required=true)"
  CatchUpChanges --> Retrying: "网络 / 5xx 错误"
  CatchUpChanges --> Stopped401: "401 Unauthorized"

  Resetting --> LiveSSE: "定向重载快照并更新游标"
  Retrying --> CatchUpChanges: "指数退避到期或窗口切回前台"
  Stopped401 --> [*]: "等待重新认证"
```

---

## 4. 通道二：单会话流（`GET /v1/sessions/:sid/stream`）与幂等发消息

打开会话后建立单会话 SSE 流（支持 `Last-Event-ID` 断点续传），统一承接 Native / Claude / Codex / Agy 引擎的 20 种规范事件：

- **流式草稿缓冲（`store/stream-buffer.ts`）**：`text.delta`、`thinking.delta`、`tool.*`、`subagent.*` 写入高频流式缓冲驱动低延迟渲染；
- **落盘对账**：收到 `tool.finished`、`error`、`run.state` 终态（`completed`/`failed`/`cancelled`/`interrupted`）或 `resync_required` 时失效 `transcript`（及 `session`）查询，以控制面落盘记录整步替换临时草稿；
- **交互联动**：`approval.requested` / `approval.resolved` 实时更新对话内审批卡片；`browser.agent_cursor` / `browser.handoff_required` 与 `workbench.command` 联动右侧工作台面板切换与虚拟光标。

### 幂等发送与队列分流

每条用户消息在前端先生成唯一 `client_id` 作为 `Idempotency-Key`：
- 后端返回 `202` 后等待落盘记录出现对应 `input_id` 再移除本地待发态；网络超时或 5xx 允许以相同 `client_id` 幂等重试，控制面通过 `idempotency_keys` 保证绝不重复入库；
- 命中排队模式（`queue`）时转交 `sessionQueue` 缓存管理；收到 `400` / `403` / `413` / `422` 标记为不可重试拒绝态。

```mermaid
sequenceDiagram
  participant User as "用户 Composer"
  participant Delivery as "发消息与幂等服务"
  participant Store as "Zustand (stream-buffer / drafts)"
  participant API as "Go ello-server (/v1/sessions/:sid)"
  participant QC as "QueryClient (transcript)"

  User->>Delivery: "提交消息 (生成 UUID 作 Idempotency-Key)"
  Delivery->>API: "POST /messages"
  API-->>Delivery: "202 Accepted (run_id / queue_item_id)"
  API-->>Store: "Session SSE: text.delta / thinking.delta / tool.*"
  Store-->>User: "实时打字机渲染"
  API-->>Store: "Session SSE: run.state (completed)"
  Store->>QC: "invalidateQueries(transcript)"
  QC->>API: "GET /records 拉取落盘记录"
  QC-->>Store: "用落盘记录整步替换流式草稿"
```

---

## 5. 本地 Zustand Store 职责划分（`client/packages/app/src/store/`）

| Store 文件 | 核心职责 | 持久化与内存治理 |
| :--- | :--- | :--- |
| `connection.ts` | 连接状态机、当前连接目标与运行中错误提示 | 纯内存态，绝不持久化 Token |
| `stream-buffer.ts` | 单会话高频流式增量与待发消息对账缓冲 | 纯内存态，终态后由 Query 落盘记录替换 |
| `composer-drafts.ts` | 按会话隔离的未发送草稿与图片附件引用 | 有界容量，淘汰/清空时自动调用 `URL.revokeObjectURL` 释放 `blob:` |
| `prefs.ts` | 主题、字号、语言、侧栏宽度、快捷键与通知偏好 | 持久化至 `localStorage` 的 `ello.prefs`（不含任何凭据）；版本变更须同步 `public/theme-boot.js` |
| `overlays.ts` | 弹窗、命令面板、原生浏览器遮挡计数等浮层态 | 纯内存态 |
| `workbench.ts` | 右侧工作台与 Bot Spaces 标签状态及激活项 | Bot Spaces v2 快照持久化至 `localStorage` 的 `ello.workbench.spaces.v2` 并按白名单清洗；工作台标签偏好 `workbenchTabs` 统一由 `prefs.ts`（`ello.prefs`）管理 |
