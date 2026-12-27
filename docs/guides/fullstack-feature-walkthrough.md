# 全栈开发实战：端到端消息链路与新功能交付流程

本文档拆解一条请求穿过前端、Hertz 控制面、SQLite 双池、四引擎运行时与双通道 SSE 的完整执行路径，并给出按 `IDL -> ello-server -> ello CLI -> Electron/Web GUI` 顺序交付全栈功能的标准工程步骤。
- **源码目录**：`idl/{public,internal}/`、`server/biz/{dal,service,handler,router,pack,app}/`、`cli/internal/`、`client/packages/app/src/`
- **关联文档**：[控制面与服务架构](../backend/control-plane.md) · [前端数据流与实时同步](../frontend/data-flow-and-realtime-sync.md) · [研发与测试 SOP](../sop/development-and-qa.md)

---

## 1. 一条消息的端到端执行时序

为了在高频流式输出下同时保障“低延迟打字机体验”、“断线重连零丢字”与“SQLite 单写锁零阻塞”，Ello 将**元数据变更广播（Global Delta SSE）**、**高频生成流（Per-Session SSE）** 与 **终态落盘对账（JSONL v4）** 严格解耦：

```mermaid
sequenceDiagram
    autonumber
    participant UI as "React 19 UI (Composer / Transcript)"
    participant API as "Hertz /v1/sessions/:sid/messages"
    participant Svc as "session/scheduler & service"
    participant DB as "DBPair (WriterDB) + .v4.jsonl"
    participant Engine as "Harness (native / claude / codex / agy)"
    participant GlobalSSE as "Global Delta SSE (/v1/events/stream)"
    participant SessSSE as "Per-Session SSE (/v1/sessions/:sid/stream)"

    UI->>UI: "生成 UUID 作为 Idempotency-Key 写入本地待发态"
    UI->>API: "POST /v1/sessions/:sid/messages (Bearer + traceparent)"
    API->>Svc: "pack.Bind (StrictBinder) -> 校验幂等键、会话与三层权限"
    Svc->>DB: "WriteTx 落盘输入元数据与 change_events + 追加 .v4.jsonl"
    DB-->>GlobalSSE: "事务提交后 SetOnCommittedChange 按单调 seq 广播"
    GlobalSSE-->>UI: "ChangeSyncBridge 增量更新 session / bot 状态"
    Svc->>Engine: "申请 ConcurrencyGate 槽位并异步拉起 Run"
    API-->>UI: "202 Accepted (run_id / queue_item_id)"

    loop 模型流式生成、工具调用或内联审批
        Engine-->>SessSSE: "推送 text.delta / thinking.delta / tool.* / approval.*"
        SessSSE-->>UI: "写入 store/stream-buffer 驱动实时渲染"
    end

    Engine-->>Svc: "Run 进入终态 (completed / failed / cancelled)"
    Svc->>DB: "WriteTx 更新 runs 终态 + 写 .v4.jsonl + 发 Outbox"
    Svc-->>SessSSE: "广播 run.state 终态帧"
    SessSSE-->>UI: "失效 transcript 查询，拉取落盘记录整步替换临时草稿"
```

**核心工程不变量**：
1. **写事务严禁包裹慢 IO**：`DBPair.WriteTx` 持有 SQLite 唯一写连接（`_txlock=immediate`），只执行毫秒级 SQL 与构建 `[]dal.OutboxEvent`；大模型请求、子进程启停与外部 HTTP 一律在事务外执行。
2. **提交后单点有序广播**：`change_events` 在同一 `WriteTx` 内原子落表，仅在 SQLite `COMMIT` 成功后由 `DBPair.SetOnCommittedChange` 在发布锁内按 `seq` 递增推送，杜绝脏读与乱序。
3. **流式草稿与落盘记录严格分层**：流式增量仅存于内存 `store/stream-buffer.ts`；一旦收到终态或重同步信号，前端以 `GET /v1/sessions/:sid/records` 的 JSONL v4 落盘记录整步替换内存草稿，消除重影与残缺帧。

---

## 2. 新增全栈功能的 8 步标准链路

所有跨端新能力统一遵循 **无头内核先行、CLI 能力对等、薄 GUI 投影** 原则，禁止在前端 React / Zustand 中堆砌私有业务状态机：

| 步骤 | 作用层与目录 | 标准工程动作 | 关键防坑检查 |
| :-: | :--- | :--- | :--- |
| **1. 数据库迁移与 DAL** | `server/biz/dal/migrations/` + `bash server/script/gen_dal.sh` | 新增递增编号的 `goose` SQL 文件，在手工维护的 `server/biz/dal/model/*.go` 中同步结构体并注册至 `model.AllModels()`，再执行 `gen_dal.sh` 重新生成 `server/biz/dal/query/` | 严禁修改已合入的历史迁移文件；外键级联策略须兼顾 Bot 删除/资产转交 |
| **2. Protobuf 契约定义** | `idl/public/<domain>.proto` | 定义强类型请求/响应 Message、HTTP 路由注解与 `(ello.auth.route_auth)` 角色/Scope | 局部更新 PATCH 需配合 `pack.BindPatch` 区分“省略字段”与显式清空；`RoleAgentRun` 路由须显式声明最小 Scope |
| **3. 生成路由、OpenAPI 与 CLI DTO** | `make openapi`（底层调用 `bash server/script/gen_idl.sh`） | 一键生成 `server/biz/{model,router}/*/routes_gen.go`、`docs/openapi.json`、`cli/internal/schemadata/openapi.json.gz` 与 `cli/internal/api/` | 连续执行两次必须 100% 幂等（零 `git diff`）；`docs/openapi.json` 必须零 `/internal/` 路径；严禁手改生成文件 |
| **4. 实现高内聚 Service 与薄 Handler** | `server/biz/service/<domain>/`、`server/biz/handler/<domain>/`、`server/biz/app/` | 按业务子域组织内聚子包（文件长度以 800–1,000 行为软参考，不搞机械碎片拆分，写清包头注释与并发/安全不变量）；Handler 仅做 `pack.Bind` → 调 Service → `pack.OK/Error`（Handler 层严禁 `map[string]any`） | 状态变更必须在 `WriteTx` 返回对应 `dal.OutboxEvent`，否则前端与多端无法收到增量推送 |
| **5. 补齐 `ello` CLI 与技能真源** | `cli/internal/commands/` + `skills-src/**` + `cd cli && go run ./tools/skillgen --write` | 基于 `cli/internal/api/` 暴露默认紧凑 JSON 的 AX-First 命令（支持 `--dry-run` / `--fields` / 16 KiB 截断与 7 档语义退出码）；若涉及命令增改，同步更新唯一真源 `skills-src/**` 并运行 `skillgen --write` 同步生成存根、`cli/internal/skillsdata/bundle.json.gz`、`server/.../bundled/` 与 `released-digests.json` | `cli/go.mod` 严禁依赖 `server/`；错误输出遵循顶层扁平 RFC 9457 信封（详见 [AX-First CLI 与技能分发架构](../backend/cli-ax-and-skills-architecture.md)）；严禁手改 `skills/` 或 `bundled/` 生成物 |
| **6. 生成前端强类型客户端** | `client/packages/app/src/lib/api/schema.d.ts` | 运行 `pnpm --dir client --filter @ello/app gen:api`（Vitest 单测与静态 Storybook 仅在内存夹具中构造轻量组件数据，Playwright E2E 直接对接真实编译版 Go `ello-server`） | 严禁手改 `schema.d.ts`；禁止在前端复刻 Go 业务逻辑 |
| **7. 接入前端 Query、SSE 与双语 UI** | `client/packages/app/src/features/<domain>/` & `change-sync-bridge.ts` | 在 `src/lib/api/domains/` 封装强类型调用，在 `ChangeSyncBridge` 注册实体 `patch` / `invalidate` 规则，按 [`DESIGN.md`](../../DESIGN.md) 编写语义 Token 样式、中英双语字典与五态 Story | 服务端实体禁止复制进 Zustand；修改操作须携带 `expected_revision` / `expected_etag` 并处理 `409` 冲突提示；严禁硬编码颜色值 |
| **8. 执行分级门禁与真实二进制实测** | 仓库根目录 & `server/` & `client/` | 跑通 `make check`、Storybook 巡检以及基于真实编译 `ello-server` 的 L1/L2/L3 验证 | 涉及 HTTP/SSE/WS/Harness/Runtime 的改动严禁仅凭 Mock 放行，必须在隔离 `ELLO_HOME` 下实测编译产物并精确按 PID 清场 |

---

## 3. 代码生成与本地验证命令速查

```bash
# 1. 契约、技能资产生成与零漂移校验（连跑两次确认 git status 干净）
make openapi
(cd cli && go run ./tools/skillgen --write && go run ./tools/skillgen --check)
pnpm --dir client --filter @ello/app gen:api

# 2. Go 架构防线（含 6 条防漂移门禁）+ 双模块 golangci-lint 2.x + 全量单测
make go-check

# 3. 前端类型检查 + ESLint + Prettier + 4 项静态 UI 守卫 + Vitest + 桌面端与应用包构建
make client-check

# 4. Storybook 10 双主题渲染与 axe-core 无障碍自动巡检（UI 改动必跑）
make storybook-check

# 5. L1 编译版 Go Server Playwright 全栈 E2E + L3 打包态 Electron 40 冒烟（隔离 ELLO_HOME、零模型费用）
make app-go-e2e
./scripts/run-electron-smoke.sh
```

---

## 4. 跨端联调排障定位法

1. **核查响应头与扁平 RFC 9457 错误信封**：`ello-server` 每个 HTTP 响应均携带 `X-Request-ID` 与 `X-Trace-ID`，业务失败统一返回 `application/problem+json` 顶层扁平 `ProblemDetail`（含 `type`、`title`、`status`、`detail`、`code`、`origin`、`retryable`、`hint`、`request_id`、`trace_id`、`fields`、`details`，完整 34 项 `domain.reason` 规范码表见 [配置、错误码与可观测性](../operations/config-errors-and-observability.md)）。
2. **定位缓存未刷新问题**：若数据库已更新但界面未变化，按顺序检查：① `WriteTx` 是否返回了对应 `EntityType` 的 `dal.OutboxEvent`；② `GET /v1/events/changes?after=0` 能否查到最新 `seq`；③ `change-sync-bridge.ts` 是否将该 `entity_type` 映射到了目标 `queryKeys`。
3. **追踪跨层耗时与模型调用**：开启 OTLP 导出（`make langfuse-up`）后，前端请求注入的 W3C `traceparent` 会贯穿 Hertz Handler、Run Scheduler、Harness 子进程与 Tool 执行，可在 Langfuse v4 按 `trace_id` 检视完整调用树。
