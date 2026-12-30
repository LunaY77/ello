# 全栈开发实战：一条请求的端到端走读与 8 步标准交付链路

本文档通过一条真实会话消息穿过 React 19 前端、Hertz `/v1/` 控制面、SQLite 41 表双池与 `.v4.jsonl` 双存储、四引擎运行时及双通道 SSE 的代码级走读，带新工程师在 10 分钟内摸清全仓代码分层，并给出新增全栈能力的 8 步标准交付顺序。

- **源码目录**：`idl/public/`、`server/biz/{dal,service,handler,router,middleware,pack,app}/`、`cli/internal/`、`skills-src/`、`client/packages/app/src/`
- **关联文档**：[控制面与服务架构](../backend/control-plane.md) · [数据库 Schema 与迁移机制](../backend/database-schema-and-migrations.md) · [前端数据流与实时同步](../frontend/data-flow-and-realtime-sync.md) · [研发流程与三层真机验证 SOP](../sop/development-and-qa.md)

---

## 1. 一条真实会话消息的端到端代码走读

当用户在桌面工作台 `/s/:sessionId` 的 `SessionComposer` 输入一句话按下回车时，系统需要同时满足三个看似矛盾的目标：**首字流式延迟极低（60fps 丝滑渲染）**、**SQLite 单写锁绝不被长达数分钟的大模型调用卡死**、**任意时刻断网重连或切端打开都不丢字不重影**。

下面按真实代码调用顺序拆解这条请求如何跑完整个生命周期：

```mermaid
sequenceDiagram
  autonumber
  participant UI as "SessionComposer / Transcript (@ello/app)"
  participant MW as "Hertz 中间件链 & pack.Bind (biz/middleware & pack)"
  participant Svc as "session/scheduler & service (biz/service/session)"
  participant Store as "SQLite WriterDB(1) + {sid}.v4.jsonl (biz/dal)"
  participant Harness as "四引擎运行时 (native / claude / codex / agy)"
  participant GSSE as "Global Delta SSE (/v1/events/stream)"
  participant SSSE as "Per-Session SSE (/v1/sessions/:sid/stream)"

  UI->>UI: "1. 生成 client_id (UUID) 登记乐观待发队列"
  UI->>MW: "2. POST /v1/sessions/:sid/messages (Idempotency-Key + Bearer)"
  MW->>Svc: "3. RequestID/OTel/TraceID -> Auth/Role/Scope -> Idempotency -> StrictBinder"
  Svc->>Store: "4. WriteTx: 写 session_nodes + runs/run_queue_items + change_events，追加 .v4.jsonl"
  Store-->>GSSE: "5. COMMIT 后在 writePublishMu 内按单调 seq 触发 SetOnCommittedChange"
  GSSE-->>UI: "6. change-sync-bridge.ts 原地更新会话与侧栏活跃状态"
  Svc->>Harness: "7. 事务外获取并发槽位，异步启动引擎 Run"
  MW-->>UI: "8. 返回 202 Accepted (run_id / queue_item_id + X-Trace-ID)"

  loop 模型推理与工具执行期
    Harness-->>SSSE: "9. 推送 text.delta / thinking.delta / tool.* / approval.requested"
    SSSE-->>UI: "10. stream-buffer.ts 对 delta 按 rAF 60fps 合帧，控制帧同步直冲"
  end

  Harness-->>Svc: "11. Run 结束 (completed / failed / cancelled / interrupted)"
  Svc->>Store: "12. WriteTx 更新 runs 终态 + 写 .v4.jsonl 节点索引 + 发 Outbox"
  Svc-->>SSSE: "13. 广播 run.state 终态帧"
  SSSE-->>UI: "14. 拉取 GET /v1/sessions/:sid/records 原子替换内存 StreamBuffer"
```

### 走读中的四条核心代码不变量

1. **`WriteTx` 只做毫秒级纯 SQL，严禁包裹慢 IO**（`server/biz/dal/tx.go`）：`WriterDB` 固定 `MaxOpenConns = 1` 且开启 `_txlock=immediate`，同时 `WriteTx` 严格不可重入（超过 `100ms` 即触发 `db_slow_transaction` 结构化告警）。入库与终态结算分别用两次极短的独立事务完成，中间漫长的 LLM 流式调用、工具子进程与外部网络访问全部在事务锁外运行。
2. **Outbox 提交后单点有序广播**：业务表变更与 `change_events` 行在同一 SQLite 事务内原子写入；只有在 `COMMIT` 成功后，才在进程内 `writePublishMu` 互斥锁保护下同步调用 `SetOnCommittedChange`，保证 Global SSE 推送的 `seq` 与数据库自增序号严格一致，零脏读、零乱序。
3. **`.v4.jsonl` 顺序追加 + SQLite 字节偏移随机读**（`server/biz/dal/journal/`）：完整的消息与工具输出正文以单行紧凑 JSON（`v=4`，10 种 `kind`，单条上限 `32 MiB`）顺序追加进 `$ELLO_HOME/sessions/<session_id>.v4.jsonl`，同时将每条记录的 `(byte_offset, byte_length)` 写入 SQLite `session_nodes` 表。无论是终态对账还是全局一叠按 `around_seq` 截取原话切片，服务端都通过 `(*os.File).ReadAt` 做 O(k) 跨平台随机分页读取，无需从头扫描大文件。
4. **内存流式缓冲与落盘节点分层切换**（`client/packages/app/src/store/stream-buffer.ts`）：运行期间的高频分片只进纯内存 `StreamBuffer`；一旦 `run.state` 到达终态，前端立即拉取权威 `/records` 节点，按 `input_id` 核销待发队列并整块替换内存缓冲，彻底杜绝打字机残影与重复渲染。

---

## 2. 新增全栈能力的 8 步标准交付链路

在 Ello 新增任何跨端功能时，一律遵循 **`IDL 契约 -> ello-server 控制面 -> ello CLI -> Electron/Web 薄投影`** 的单向推进顺序，绝不在前端组件或 Zustand 里先行捏造没有后端支撑的私有状态。

| 步骤 | 触碰的代码层与精确路径 | 你需要执行的具体工程动作 | 必查防呆点 |
| :-: | :--- | :--- | :--- |
| **第 1 步<br>定义公开 IDL** | `idl/public/<domain>.proto`<br>（共 12 个 `.proto` 文件） | 在对应业务 Service 中定义强类型 Request/Response Message、HTTP 路由注解（统一挂在 `/v1/...` 下）以及 `(ello.auth.route_auth)` 鉴权策略（显式声明允许的 `roles`、所需 `scopes`、是否开启 `idempotent: true`） | • 公开控制面绝不新增 `/internal/` 路径；<br>• 若允许运行中 Agent 调用，须加入 `agent_run` 角色并绑定 25 项最小 Scope 之一；<br>• 每个 RPC 必须写清楚注释以生成 100% 覆盖的 OpenAPI `summary` |
| **第 2 步<br>生成路由与契约** | `make openapi`<br>（底层执行 `bash server/script/gen_idl.sh`） | 运行 `server/cmd/idlgen` 一键生成：`server/biz/{router,model}`、`docs/openapi.json`（当前基线 214 路径 / 267 操作 / 534 Schema）、`cli/internal/schemadata/openapi.json.gz` 与 `cli/internal/api/client_gen.go` | • 连跑两次 `make openapi` 必须 `git diff` 为空；<br>• 严禁手动编辑任何 `*_gen.go`、`docs/openapi.json` 或 `.gz` 内嵌产物 |
| **第 3 步<br>表结构与 DAL** | `server/biz/dal/migrations/00001_init.sql`<br>`server/biz/dal/model/*.go`<br>`bash server/script/gen_dal.sh` | 若涉及持久化表或字段变更：在规范迁移 `00001_init.sql`（当前精确 41 张表，含对称 `CREATE/DROP`、外键、`CHECK` 枚举与局部唯一索引）及 `dal/model/*.go` 中同步定义并注册进 `model.AllModels()`，随后运行 `gen_dal.sh` 生成 `server/biz/dal/query/*.gen.go` | • 新实体主键统一在 `server/pkg/constants/` 注册带业务前缀的 ULID；<br>• 并发竞争热点优先用 SQLite 局部唯一索引（`CREATE UNIQUE INDEX ... WHERE ...`）与 `revision` 乐观锁兜底 |
| **第 4 步<br>实现 Service 与 Handler** | `server/biz/service/<domain>/`<br>`server/biz/handler/<domain>/`<br>`server/biz/app/` | • **Service 层**：按业务子域组织内聚子包，在 `DBPair.WriteTx` 内完成原子写入并返回 `[]dal.OutboxEvent`；若需新增稳定错误码，在 `server/pkg/errno/catalog.go`（当前 35 码）注册；<br>• **Handler 层**：仅做 `pack.Bind`（或局部更新 `pack.BindPatch`）→ 调 Service → `pack.OK` / `pack.ErrorContext`，最后在 `biz/app` 组合根完成构造函数注入 | • Handler 层严禁手写私有请求 struct 或使用 `map[string]any`（由 `archcheck` 硬拦截）；<br>• 导出符号、核心函数与并发/安全不变量必须写清 GoDoc 注释，严禁留 `TODO` 或空桩 |
| **第 5 步<br>对齐 `ello` CLI 与技能** | `cli/internal/commands/<group>/`<br>`skills-src/**`<br>`cd cli && go run ./tools/skillgen --write` | 在 `cli/` 4 大命令域（`collab` / `workbench` / `automation` / `system`）下暴露对应子命令，复用 `output` 包保障紧凑单行 JSON、`--fields`、`--dry-run`、`--idempotency-key`、16 KiB 安全截断与 7 档退出码；若命令用法有变，修改唯一手写源 `skills-src/**` 并运行 `skillgen --write` 更新四路派生技能资产 | • `cli/go.mod` 严禁 import `server/`；<br>• 严禁直接手改 `skills/`、`bundled/` 或 `released-digests.json` 生成物 |
| **第 6 步<br>生成前端 API 类型** | `client/packages/app/src/lib/api/` | 运行 `pnpm --dir client --filter @ello/app gen:api` 从 `docs/openapi.json` 生成 `src/lib/api/schema.d.ts`，并在 `src/lib/api/domains/` 对应资源域客户端中封装强类型请求方法；若第 4 步新增了 `errno`，同步更新 `src/lib/errors.ts` 中英双语表 | • 严禁手改 `schema.d.ts`；<br>• `archcheck` 的 `errno-client-sync` 会强制核对前后端错误码 1:1 一致 |
| **第 7 步<br>实现薄投影 UI 与 SSE** | `client/packages/app/src/features/<domain>/`<br>`change-sync-bridge.ts` | • 在 `change-sync-bridge.ts` 注册新实体或事件到 `queryKeys` 的定向 `setQueryData` / `invalidateQueries` 映射；<br>• 在目标 Feature 包内使用 `src/index.css` 语义 Token 与 `useI18n()` 双语文案构建界面，经 Feature 顶层 `index.ts` 导出，并补齐典型状态的 `*.stories.tsx` | • 遵循 [`DESIGN.md`](../../DESIGN.md)：零硬编码颜色、零裸像素字号/圆角、零 `> 20px` 琥珀色底、零灰色说明副行、不建手工 Light/Dark 重复 Story |
| **第 8 步<br>跑通门禁与真机验证** | 仓库根目录 | 依次运行 `make check`、UI 改动必跑 `make storybook-check`（全仓 **81 份** Story 双主题 + `axe-core`），以及隔离 `ELLO_HOME` 下基于真实编译二进制的 L1/L2/L3 验证 | • 触及 HTTP/SSE/WS/Harness/Runtime 的改动严禁仅凭 Mock 单测放行；<br>• 测试结束按记录的精确 PID 清场 |

---

## 3. 代码生成与本地验证命令速查

```bash
# 1. 一键重生成 IDL -> OpenAPI / Go Router / CLI 客户端 -> Skills 资产 -> 前端 TS Schema
make openapi
(cd cli && go run ./tools/skillgen --write && go run ./tools/skillgen --check)
pnpm --dir client --filter @ello/app gen:api

# 2. 运行全仓离线静态门禁与单测（make pre-pr / go-check 含 26 条 archcheck + client-check 含 6 项 UI 守卫）
make pre-pr
make check

# 3. 运行 Storybook 10 双主题（80 份 *.stories.tsx x Light/Dark）与 axe-core 无障碍巡检
make storybook-check

# 4. 运行 L1 真实编译双二进制回归与 10 份全栈 Playwright Web E2E（零外部模型费用）
make build
(cd server && ELLO_BIN_DIR="$(pwd)/../dist/bin/$(go env GOOS)-$(go env GOARCH)" go test -tags live_l1 -v -count=1 -parallel 4 -timeout 180s ./tests/live/...)
make app-go-e2e

# 5. 触及桌面主进程、代理、网页预览板或窗口壳层时，运行 L3 打包态 Electron 40 冒烟
./scripts/run-electron-smoke.sh
```

---

## 4. 跨端联调三步快速定位法

当你在开发新功能遇到「按钮点了报错」或「后端落库了但界面没动」时，按以下三步在 1 分钟内定位：

1. **拿 `X-Trace-ID` 查结构化日志**：打开浏览器 DevTools Network 面板（或查看 CLI `stderr` 输出的扁平 RFC 9457 `ProblemDetail.trace_id`），复制 `X-Trace-ID` 后直接运行 `ello logs --trace-id <id>`。Hertz 请求入参校验、GORM 慢查询（已自动擦除单引号敏感字面量）与 5xx 边界 16 层调用栈会按时间序完整列出。
2. **验 Outbox 序号定位「界面不刷新」**：若接口返回 `200` 且 SQLite 表已更新，但前端列表未变化，运行 `ello api GET /v1/events/changes -q after=0 -q limit=20 --jq '.items[-5:]'`：
   - 如果看不到你刚写的实体变更，说明第 4 步 `WriteTxWithEvents` 漏返回了 `dal.OutboxEvent`；
   - 如果能看到最新 `seq` 与 `entity`，说明第 7 步 `change-sync-bridge.ts` 尚未把该 `entity` 关联到对应的 `queryKeys`。
3. **离线核对公开契约与 CLI 演练**：不确定某个新路由在公开契约里的精确字段名时，运行 `ello schema <关键词>` 离线检索内嵌 OpenAPI；调试写命令前加上 `--dry-run` 直接在本地打印将要发出的 `{method, path, query, headers, body}` 而不产生副作用。
