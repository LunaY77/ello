# Ello 全仓工程契约（`AGENTS.md`）

本文件定义 Ello 全仓（`idl/`、`server/`、`cli/`、`client/`、`skills-src/`、`deploy/` 与 `docs/`）的模块物理边界、核心契约真值、编码品味与三层真机验证门禁。

- **分模块契约**：[Go 后端工程规范 `server/AGENTS.md`](server/AGENTS.md) · [独立 Go CLI 规范 `cli/AGENTS.md`](cli/AGENTS.md) · [Client 开发规范 `client/AGENTS.md`](client/AGENTS.md) · [前端视觉设计规范 `DESIGN.md`](DESIGN.md)
- **文档总入口**：[全仓技术文档总导航 `docs/README.md`](docs/README.md) · [全栈开发实战](docs/guides/fullstack-feature-walkthrough.md) · [研发流程与三层真机验证 SOP](docs/sop/development-and-qa.md)

---

## 1. 模块物理边界与单一 `/v1/` 契约驱动流

- **无头内核 + 双面投影架构**：
  - **`ello-server`** 是唯一有状态控制面守护进程（默认数据目录 `~/.ello`、默认监听 `127.0.0.1:18421`、服务发现 `~/.ello/run/server.json`、唯一本机管理员凭据 `~/.ello/api.token`）。
  - **`ello` CLI**（4 域 / 24 个一级入口）面向 Agent 与自动化：默认单行紧凑 JSON、7 档语义退出码（`0..6`）、16 KiB 安全分页、`--fields`、`--dry-run`、`--idempotency-key`、离线 `openapi.json.gz` 自省（`ello schema` / `ello api --jq`）、离线日志查询 `ello logs` 及 300ms 能力门控 `ello skills get`。
  - **Electron 40 / Web GUI（`client/`）** 是面向人类审阅与拍板的薄投影：严禁在 React 或 Zustand 中内置业务状态机、后台重试循环或多步编排。所有新能力严格按 **`IDL -> ello-server -> ello CLI -> GUI`** 顺序交付。
- **三二进制与内核包严格隔离**（由 `bash server/script/check_arch.sh` 26 条规则机械拦截）：
  - `cli/go.mod`（二进制 `ello`）**严禁依赖 `server/`**、Hertz、GORM、SQLite 或任何模型 SDK；
  - `server/cmd/ello-node`（无状态节点 `ello-node`）传递导入链**严禁包含 SQLite、GORM、Hertz、`biz/dal` 或 `hostbridge/hub`**（且 `build.sh --stage-electron` 仅暂存 `ello-server` 与 `ello`）；
  - `server/pkg/agent/`（领域无关运行时内核：7 个子包 + 17 个基础工具）**严禁 import `server/biz/**`**。
- **单一 `/v1/` IDL 与 RBAC 角色**：
  - `idl/public/` 下 **11 个 `.proto`**（9 个业务 Service + `auth_options.proto` + `base.proto`）经 `make openapi` 生成 Go 路由/DTO、**`docs/openapi.json`（OpenAPI `3.0.3`，206 条路径 / 253 个操作 / 501 个 Schema，0 条 `/internal/` 路径）**、`cli/internal/schemadata/openapi.json.gz` 与 `cli/internal/api/client_gen.go`；另在 `biz/app/server.go` 挂载 **5 条**运行时路由（`/healthz`、`POST /v1/events/cancel`、`GET /v1/ws`、`GET /v1/hosts/bridge`、`GET /v1/terminals/:tid/ws`）。
  - 3 类 Bearer 凭据映射 **4 个规范角色**：`local_admin`（`api.token`）、`ui_client`（设备令牌，别名 `remote_mobile`）、`execution_node`（节点令牌，别名 `remote_node`）、`agent_run`（内存态 6h `ert_*` 令牌，物理限制仅接受回环/UDS `RemoteAddr()`，持最小权限 Scope，越权调用宿主管理路由立即返回 **`403 auth.host_token_required`**）。
- **技能单源派生**：修改 CLI 技能文档只允许编辑唯一手写源 **`skills-src/**`**，随后运行 `cd cli && go run ./tools/skillgen --write` 同步生成 `skills/`、`server/biz/service/session/prompt/bundled/`、`cli/internal/skillsdata/bundle.json.gz` 与单调只增指纹表 `resources/skills/released-digests.json`。

---

## 2. 43 表（含 2 张 FTS5 虚表）双池与 `.v4.jsonl` 双存储

- **SQLite 纯 Go 双连接池**：使用 `ncruces/go-sqlite3/gormlite`（`CGO_ENABLED=0`）+ `gorm` + `gorm/gen`（`bash server/script/gen_dal.sh`），显式分离 **`WriterDB`（固定 `MaxOpenConns = 1`、WAL、`_txlock=immediate`、`busy_timeout = 5000ms`）** 与 **`ReaderDB`（`MaxOpenConns = 4`、`query_only = 1`）**，禁止引入 `dbresolver`。
- **递增规范迁移与 43 张表 + 2 张 FTS5 虚表**：`server/biz/dal/migrations/`（`00001_init.sql`、`00002_memory_fts5_and_governance.sql`、`00003_session_prompt_freeze_and_delta.sql`，内嵌 `goose/v3`）定义 **43 张表 + 2 张 FTS5 全文索引虚表（`memory_chunks_fts`、`session_chunks_fts`）**；其中 `work_items` 为**严格扁平模型**（6 态，零层级父子字段与依赖阻塞表），`event_waits` 通过 `wait_kind` + `match_ref_id` + `ResolveMatchingInTx` 在同一 SQLite 事务中提前结算防双唤醒。
- **不可重入 `WriteTx` 与有序 Outbox**：`WriteTx` 内严禁执行外部网络、模型或子进程慢 IO（`> 100ms` 记 `db_slow_transaction` 告警），业务写入与 `change_events` 同事务提交，提交后在 `writePublishMu` 锁内经 `SetOnCommittedChange` 按单调 `seq` 驱动 Global Delta SSE。
- **会话日志双存储**：完整对话与工具记录以单行紧凑 JSON（`v=4`，10 种 `kind`，单条上限 `32 MiB`）追加写入 `$ELLO_HOME/sessions/<session_id>.v4.jsonl`，由 SQLite `session_nodes (byte_offset, byte_length)` 支撑 `ReadAt` O(k) 随机分页读取。

---

## 3. 34 码 RFC 9457、`X-Trace-ID` 与 Zap + OTLP 结构化日志

- **34 码扁平 RFC 9457 错误体系**：`server/pkg/errno/catalog.go` 集中注册精确 **34 个** `domain.reason` 错误码（8 域：Common 17 / Auth 4 / Workspace 3 / Session 2 / Collab 1 / Connector 1 / Harness 5 / Host 1），统一返回 `application/problem+json` 14 字段扁平 `ProblemDetail`（含 `code`、`origin`、`retryable`、`hint`、`request_id`、`trace_id`、`fields`），内部 `cause` 与 5xx 栈帧绝不写入 HTTP JSON；前端 `client/packages/app/src/lib/errors.ts` 34/34 双语 1:1 映射由 `archcheck` `errno-client-sync` 机械守卫；所有 HTTP 响应（2xx–5xx）均回写 **`X-Trace-ID`** 与 `X-Request-ID`。
- **Zap + OTLP 日志体系（`server/pkg/logger/`）**：基于 `go.uber.org/zap` + `lumberjack.v2` 写入 `$ELLO_HOME/logs/ello-server.jsonl`（20 MiB × 5）与 `ello-error.jsonl`（10 MiB × 3），支持可选 `otelzap` OTLP/HTTP 异步批推（Endpoint 为空时零协程零外发）、Hertz / GORM（`SlowThreshold = 200ms` + 单引号词法字面量擦除）/ `slog` 统一桥接、`[16]uintptr` 零堆分配 5xx 边界单点落栈、`SecretRedactor` 脱敏（保留 `*_tokens` 用量字段），配套离线只读 `ello logs`。

---

## 4. Go 代码品味、前端薄投影与 80 份 Storybook 门禁

- **Go 工程规范（`server/` & `cli/`）**：
  - 全平台使用 CloudWeGo Hertz + `standard.NewTransporter`（禁用 Windows `netpoll` 与 UPX）、15s SSE `: ping\n\n` 心跳、`adaptor.HertzHandler` + `gorilla/websocket`；Handler 层强制使用 `biz/pack.NewStrictBinder()`，严禁在 Handler 手写私有请求体 struct 或 `map[string]any`。
  - 按业务子域组织内聚子包（以 `800–1,000` 行为软性可读性参考，仅 `cmd/ello-server/main.go <= 120` 行设硬上限），严禁机械拆出零注释 `*_helpers.go` 碎片文件；通用解析/匹配/调度优先选用成熟 Go 开源库，跨包共享能力集中放入 `server/pkg/`；包头、导出符号、核心函数与并发/安全/协议不变量必须具备准确注释，零 `TODO`/空桩。
- **前端与桌面端规范（`client/`）**：
  - 三包工作区（`@ello/desktop-contract`、`@ello/desktop-electron` Electron 40、`@ello/app` React 19 + Compiler + 14 个 Feature 包），ESLint 强制单向依赖并拦截跨 Feature 深层导入 `@/features/*/*`。
  - 8 条注册路由（含 `/b/:botId` 单 Bot **4 页签** `LiveBotOverviewPage`、`/settings/:tab?` **8 活跃分区 + 5 兼容别名**、`Root.tsx` 对 `SessionWorkbench` 的 `w-0 h-0 inert` 保活）；服务端实体归每主机 `epoch` 隔离的 `QueryClient`（`staleTime: Infinity`），纯客户端状态归 **`src/store/` 下 8 个全局 Zustand Store + 6 个局部 Zustand Store**。
  - 严格遵守 [`DESIGN.md`](DESIGN.md)（macOS `44px` 顶栏与 `54px` 红绿灯留白 `6px`、暗色纸面 `#1a1a1d`、零 `> 20px` 琥珀色铺底、头像仅表归属、具体 Bot 名零 `@` 前缀、零灰色说明副行、零假开关、全量中英双语），通过 **6 项自动化 UI 静态守卫**（含 88 组对比度断言）与 **80 份 `*.stories.tsx`** Light/Dark 双主题 + `axe-core` 巡检（`make storybook-check`）。

---

## 5. 测试卫生、三层真机验证（L1 / L2 / L3）与提交红线

- **测试卫生硬纪律**：测试按业务模块就近放置（严禁建里程碑杂烩测试文件）；Go 使用表驱动 + `-race` + Go 1.25 `testing/synctest`（**零固定 `time.Sleep`**）；前端 Vitest `node` / `jsdom` 双池自动分流（共 **179 份**单测，纯逻辑用 `.test.ts` 跑 `node`，仅组件渲染用 `.test.tsx` 跑 `jsdom`）；Storybook 严禁手写重复 Light/Dark 变体；所有测试服务绑定动态端口 `127.0.0.1:0`，结束按记录的精确 PID 执行 `kill <pid>`（**严禁 `pkill` / `killall`**）。
- **静态门禁与三层 Live Test**（所有真实进程测试均在隔离临时 `ELLO_HOME` 下执行，绝不污染宿主机 `~/.ello`、`~/.claude`、`~/.codex`）：
  1. **静态总门禁**：`make pre-pr` / `make check`（含 `bash server/script/check_arch.sh` 26 条规则）零错误，契约与技能生成物零未提交差异；
  2. **`L1` 无模型双二进制回归**：编译 `ello-server` 与 `ello`，跑通 `server/tests/live/` **24 份** `live_l1` 测试与 `make app-go-e2e` **10 份** Web Playwright E2E；
  3. **`L2` 按需真模型实测**：改动 Harness / Agent / Prompt / 压缩 / 权限时，设置 `ELLO_LIVE_LLM=1` 只读复用宿主机凭据验证真实推理与审批；
  4. **`L3` 打包态桌面冒烟与终验**：改动 UI / Electron / 跨端契约时，跑通 `make storybook-check`、`./scripts/run-electron-smoke.sh`（无 Vite `file://` 生产包）及 `.agents/skills/verify-ello` 四象限走查，在 PR 中附上真实输出与精确 PID 清场证明。
- **文档、隐私与提交红线**：
  - 全仓特性技术设计方案统一归口于 **`docs/features/01..13-*.md`**，底层架构与 SOP 位于 `docs/{architecture,kernel,backend,frontend,operations,guides,sop}/`，`DESIGN.md` 位于仓库根目录纯讲前端视觉设计系统（严禁另建平行设计子目录，严禁触碰 `.gitignore` 忽略的 `docs/research/` 等本地草稿目录）。
  - 全仓受追踪源码、注释、Story 与文档严禁出现内部版本/新旧对比痕迹词，严禁写入任何私有 IP、私有域名、云项目名或个人本机绝对路径。
  - 日常开发在独立 Git Worktree 基于 `origin/dev` 切分支并向 `dev` 提正式 PR（严禁直推 `dev`/`master`）；Commit 遵循 Conventional Commits，**绝不添加 `Co-Authored-By` 或任何署名行**。
