# 全栈开发实战：一条消息的全链路与新增功能 8 步走

> **Agent 速查卡**
> - **源码入口**：契约 `idl/public/*.proto`；服务端 `server/biz/{dal,service,handler,router,pack,app}`；独立 CLI `cli/internal/`；前端 `client/packages/app/src/{lib/api,features,store}`；两份假后端 `client/packages/app/src/testing/fake-backend.ts` 与 `client/packages/app/scripts/fake-backend.ts`
> - **核心职责**：串讲一条用户消息如何穿越前端、Go 控制面、双通道 SSE 与 SQLite/JSONL 最终落盘；给出新增全栈功能的 8 步标准流程与排障方法
> - **不可违反的边界**：修改公开接口必须从 `idl/public/*.proto` 出发，执行 `make openapi`（`bash server/script/gen_idl.sh`）并重新生成前端 `schema.d.ts`；新增端点须同步更新单测与 E2E 两份 `fake-backend`；严禁在 `DBPair.WriteTx` 写事务内调用大模型或外部网络
> - **相关文档**：[控制面与服务架构](../backend/control-plane.md) · [前端与桌面端架构](../frontend/client-architecture.md) · [配置、错误码与可观测性](../operations/config-errors-and-observability.md) · [研发与测试 SOP](../sop/development-and-qa.md)
> - **验证命令**：`make check && make app-go-e2e`

---

## 1. 一条消息的全链路：从按下回车到落盘同步

在 Web 或 Electron 界面提交一条消息后，请求穿过控制面、调度器、执行引擎与双通道 SSE，最终由落盘记录替换前端流式草稿：

```mermaid
sequenceDiagram
    autonumber
    participant UI as "React 19 UI (Composer / Transcript)"
    participant API as "Hertz /v1/sessions/:sid/messages (StrictBinder)"
    participant Svc as "SessionService & Scheduler"
    participant DB as "DBPair (WriterDB + Outbox) & JSONL v4"
    participant Harness as "Native (pkg/agent) / Claude / Codex / Agy"
    participant SSE as "双通道 SSE (Global Delta + Session Stream)"

    UI->>UI: "以 UUID 作为 Idempotency-Key 插入待发状态"
    UI->>API: "POST /v1/sessions/:sid/messages (Bearer + traceparent)"
    API->>Svc: "pack.Bind -> 校验会话状态与权限"
    Svc->>DB: "WriteTx 写入节点与 change_events + 追加 .v4.jsonl"
    Svc->>Harness: "获取引擎并发槽并启动 Run"
    API-->>UI: "202 Accepted (run_id / queue_item_id)"

    par 通道一: Global Delta SSE (/v1/events/stream)
        DB-->>SSE: "SetOnCommittedChange 按 seq 推送实体增量"
        SSE-->>UI: "ChangeSyncBridge 精准 patch / invalidate QueryClient"
    and 通道二: Per-Session SSE (/v1/sessions/:sid/stream)
        loop 模型流式输出与工具调用
            Harness-->>SSE: "text.delta / thinking.delta / tool.* / approval.*"
            SSE-->>UI: "写入 store/stream-buffer 逐字渲染"
        end
    end

    Harness-->>Svc: "Run 到达终态 (completed / failed / cancelled)"
    Svc->>DB: "WriteTx 更新 Run 终态 + 写 .v4.jsonl + Outbox"
    DB-->>SSE: "广播终态增量与 run.state"
    SSE-->>UI: "失效 transcript，用落盘记录整步替换临时草稿"
```

关键设计直觉：
1. **双通道解耦**：Global Delta SSE 负责低频元数据同步与断线补偿（`/v1/events/changes`），Per-Session SSE 承载高频文本与工具流，两者互不阻塞且均带 15 秒 `: ping\n\n` 心跳。
2. **草稿与落盘分离**：流式增量写进内存 `store/stream-buffer.ts`，Run 终态后再拉取落盘记录整步替换，避免重复消息或断流残影。

---

## 2. 新增全栈功能的 8 步标准流程

以“为 Bot 或 Session 新增带持久化和前端展示的字段/接口”为例：

| 步骤 | 目标位置 | 核心动作 | 常见踩坑 |
| :-: | :--- | :--- | :--- |
| **1. Schema 与 DAL** | `server/biz/dal/migrations/` + `bash server/script/gen_dal.sh` | 新增编号递增的 `goose` SQL 脚本，运行 `gen_dal.sh` 生成 `biz/dal/{model,query}` | 切勿修改已发布的旧 SQL；加索引后确认 `PRAGMA foreign_key_check` 通过 |
| **2. Protobuf 契约** | `idl/public/<domain>.proto` | 在对应公开 `.proto` 定义请求/响应 DTO 与 HTTP 路由注解 | 公开接口严禁放进 `idl/internal/`；需要 PATCH 区分省略与 `null` 时使用 `pack.BindPatch` |
| **3. 生成路由、OpenAPI 与 CLI** | `bash server/script/gen_idl.sh`（或 `make openapi`） | 一键生成 `server/biz/{model,router}/*/routes_gen.go`、`docs/openapi.json` 与 `cli/internal/api/` | 连续运行两次必须零 `git diff`；严禁手改 `routes_gen.go` 与 `docs/openapi.json` |
| **4. 实现 Service 与薄 Handler** | `server/biz/service/<domain>/`、`server/biz/handler/<domain>/` | 在 `DBPair.WriteTx` 内完成写库并返回 `[]dal.OutboxEvent`；Handler 只做 `pack.Bind` → 调 Service → `pack.OK/Error` | 漏返 `OutboxEvent` 会导致前端不自动刷新；写事务内禁止网络/子进程慢 IO；单文件不超过 500 行 |
| **5. 生成前端强类型** | `client/packages/app/src/lib/api/schema.d.ts` | 执行 `pnpm --dir client --filter @ello/app gen:api` | 严禁手改 `schema.d.ts` |
| **6. 同步两份 Fake Backend** | `client/packages/app/src/testing/fake-backend.ts` 与 `client/packages/app/scripts/fake-backend.ts` | 为单测与离线 E2E/Storybook 同步补齐新路由与默认数据 | 只改一份会导致单测全绿但 Playwright 离线冒烟 404 |
| **7. 接入前端 Query 与实时同步** | `client/packages/app/src/features/` & `ChangeSyncBridge` | 编写 TanStack Query Hook、中英双语 UI、五态 Story，并把步骤 4 的实体变更映射到对应 Query Key 失效 | 记得处理 `expected_revision` 乐观锁与 `409 REVISION_CONFLICT` 提示 |
| **8. 分层门禁验证** | 见下方命令清单 | 依次跑通 Go 架构门禁、全仓离线检查、Storybook 与 Go 全栈 E2E | 先离线再全栈，避免直接跑高耗时真模型测试 |

### 步骤 8 常用验证命令

```bash
# 1. Go 架构隔离 + lint + 格式化 + 全量单测
make go-check

# 2. 前端类型检查 + ESLint + Prettier + Vitest + 构建
make client-check

# 3. Storybook 10 双主题渲染与 a11y 巡检（涉及 UI 时必跑）
make storybook-check

# 4. 离线 Playwright 冒烟（fake-backend）
./scripts/run-smoke.sh

# 5. 编译版 Go ello-server 全栈 E2E（零外部模型费用）
make app-go-e2e
# 或：./scripts/run-fullstack-smoke.sh

# 6. 真模型端到端验收（改动模型/工具/流式解析时按需运行）
./scripts/run-live.sh app-live
```

---

## 3. 联调排障 3 步定位法

1. **检查请求头与错误信封**：每次响应均带 `X-Request-ID`，异常响应返回标准 `{"error": {"code", "message", "retryable", "details"}}`（96 项 `pkg/errno` 错误码见 [配置、错误码与可观测性](../operations/config-errors-and-observability.md)）。
2. **核对控制面状态与可观测健康**：通过 `curl -sS http://127.0.0.1:18421/healthz` 与 `GET /v1/observability/status` 检查服务健康、导出器状态与最近错误信息。
3. **串联 W3C `traceparent` 与 Langfuse**：开启 OTLP 导出后，按请求返回的 `trace_id` 在 Langfuse v4 查看完整的 Hertz → Scheduler → Provider / Tool Span 树与耗时分布。
