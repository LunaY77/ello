# 工程基础

> **Agent 速查卡**
> - **工作区划分**：顶层 `go.work`（`./server` + `./cli` 两个隔离 Go 模块）与 `client/`（pnpm workspace：`@ello/app` + `@ello/desktop-contract` + `@ello/desktop-electron`）。
> - **核心规模**：3 个独立二进制（`ello-server` / `ello` / `ello-node`）、43 张 SQLite 表、154 条 OpenAPI 路径（201 个操作）、17 个内置工具、48 条 `ello` CLI 可执行子命令、93 份 Storybook 文件。
> - **全仓离线门禁**：`make check`（`go-check` + `client-check` + `magpie-check`），提交前必跑。
> - **契约生成与同步**：`make openapi`（`bash server/script/gen_idl.sh`）更新 Go 路由/DTO、`docs/openapi.json` 与 `cli/internal/api`；`pnpm --dir client --filter @ello/app gen:api` 更新前端 `schema.d.ts`。
> - **关联文档**：[系统总览](overview.md)、[Go 后端与 CLI 工程规范](../../server/AGENTS.md)、[研发与测试 SOP](../sop/development-and-qa.md)、[Client 入口](../../client/README.md)。

本文记录 Ello 仓库的目录组织、技术栈选型、Go 与前端包边界、测试分层以及全部校验构建命令。

---

## 1. 仓库目录布局

```text
ello/
├── go.work                         # Go 1.25.7 顶层工作区（use ./cli, ./server）
├── Makefile                        # 顶层统一校验、OpenAPI 生成、三二进制构建、E2E 与 Langfuse 命令
├── AGENTS.md                       # 全仓编码约束、架构边界与提交流程
├── DESIGN.md                       # 桌面端视觉、语义 Token、组件交互与验收规范
├── idl/                            # 顶层 Protobuf 契约定义（唯一 API 源）
│   ├── public/                     # 11 份公开控制面 .proto（auth/automation/base/bot/connector/harness/hostbridge/orchestrate/session/workspace_git/workspace_runtime）
│   ├── internal/                   # 4 份本机内部桥接 .proto（agent/automation/connector/orchestrate_bridge）
│   └── third_party/                # google/api 与 Hertz api.proto 注解定义
├── server/                         # 控制面与执行节点 Go 模块（github.com/LunaY77/ello/server）
│   ├── AGENTS.md                   # Go 后端与 CLI 工程规范与机械门禁细则
│   ├── .golangci.yml               # golangci-lint v2 配置（含 depguard / gci / gofumpt）
│   ├── cmd/                        # 可执行与工具入口：ello-server、ello-node、idlgen、gen、archcheck
│   ├── biz/                        # 业务分层：app、router、handler、service、dal、model、mw、pack
│   ├── pkg/                        # 基础设施与领域无关 agent 工具箱（agent/configs/constants/errno/eventbus/netguard/proc/pty/tracer/watcher）
│   ├── conf/                       # YAML 配置模板（dev.yaml / prod.yaml / test.yaml）
│   ├── script/                     # build.sh、gen_idl.sh、gen_dal.sh、check_arch.sh
│   └── tests/integration/          # 跨模块纯 Go 控制面与运行时集成测试
├── cli/                            # 独立 CLI Go 模块（github.com/LunaY77/ello/cli，零 server/ 依赖）
│   ├── .golangci.yml               # CLI 模块 golangci-lint v2 配置
│   ├── cmd/ello/                   # 独立 CLI 入口
│   └── internal/                   # api（生成客户端）、commands（48 条可执行子命令）、output、transport（HTTP/UDS）
├── client/                         # 前端 pnpm workspace（Node >= 22.18.0，pnpm 10）
│   ├── pnpm-workspace.yaml
│   ├── package.json
│   └── packages/
│       ├── app/                    # @ello/app：React 19 Web 与桌面端渲染层
│       ├── desktop-contract/       # @ello/desktop-contract：主进程与渲染层共享 IPC 契约
│       └── desktop-electron/       # @ello/desktop-electron：Electron 40 桌面端壳（Desktop）
├── integrations/
│   └── magpie/                     # Magpie 模型切换插件（通过 models.json 对接服务端）
├── deploy/                         # 常驻部署模板（docker / launchd / systemd）
├── scripts/                        # 离线冒烟、真后端全栈冒烟、Electron 冒烟、真模型 E2E 与 worktree 管理脚本
└── docs/                           # 系统架构、内核/后端/前端/运维文档、研发 SOP 与 openapi.json
```

---

## 2. 技术栈

### 2.1 Go 后端与独立 CLI（Go 1.25.7，`CGO_ENABLED=0`）

| 领域 | 选型 | 用途 |
| --- | --- | --- |
| Web 与实时通信 | CloudWeGo Hertz（`standard.NewTransporter`）、内置 `pkg/protocol/sse`、`adaptor.HertzHandler` + `gorilla/websocket` | 公开控制面 `/v1/*`（154 路径 / 201 操作）、Global Delta SSE（15 秒心跳 + `/cancel`）、单会话 SSE、终端/浏览器 WS 与本机 `/internal/v1/*` |
| 序列化与并发 | `bytedance/sonic`、`bytedance/gopkg/util/gopool`、`golang.org/x/sync/errgroup` | 高性能 JSON 编解码、受管协程池（带 Panic 保护）与后台任务生命周期管理 |
| 控制库与正文存储 | `gorm.io/gorm` + `gorm.io/gen` + `ncruces/go-sqlite3/gormlite` + `pressly/goose/v3`、JSONL v4 | 零 CGo SQLite WAL 显式双池（`WriterDB(1)` / `ReaderDB(4)`）、43 张表、`change_events` Outbox 与追加式会话日志 |
| 契约生成 | `protoc`、`hz`、`server/cmd/idlgen`、`protoc-gen-openapi` | 从 `idl/` 幂等生成 Go 强类型 DI 路由/DTO、`docs/openapi.json`（0 `/internal/`）与 `cli/internal/api/` |
| Agent 工具箱 | 官方 `openai-go/v3`、`anthropic-sdk-go/v2`、`google.golang.org/genai`、`modelcontextprotocol/go-sdk`、`tiktoken-go` | `server/pkg/agent/` 自研 ReAct 循环、17 个内置工具、上下文压缩、MCP 客户端与 Skill 加载 |
| 终端、监听与渠道 | `aymanbagabas/go-pty`、`fsnotify`、`larksuite/oapi-sdk-go/v3`、`spf13/cobra` | 跨平台 PTY 终端、防抖文件监听、飞书长连接与三二进制命令行解析 |
| 可观测与测试 | `log/slog`、OpenTelemetry SDK + `obs-opentelemetry/tracing`、`testing/synctest`、`bytedance/mockey` + `goconvey` | 结构化日志与脱敏、Langfuse v4 OTLP 导出、虚拟时钟并发测试与竞态检测 |
| 静态质量门禁 | `golangci-lint` v2（`depguard` / `gci` / `gofumpt`）、`server/cmd/archcheck` | 依赖隔离阻断、格式零差异与 11/11 Handler DI / 500 行上限 / 零 `map[string]any` 机械检查 |

### 2.2 前端与桌面端壳（`client/packages/{app,desktop-contract,desktop-electron}`）

| 领域 | 选型 | 用途 |
| --- | --- | --- |
| 应用框架与状态 | React 19、React Compiler 1.0（`babel-plugin-react-compiler`）、React Router 8、TypeScript 5.9、TanStack Query 5、Zustand 5 | 单页工作台、自动记忆化渲染、服务端缓存同步与本地状态分层 |
| 强类型 API 客户端 | `openapi-typescript`、`openapi-fetch`、`eventsource-parser`、Zod 4 | 从 `docs/openapi.json` 生成 `schema.d.ts`，零漂移对接 `/v1/*` 与 Global/Session SSE |
| 构建与样式 | Vite 8、Tailwind CSS 4、Radix UI、Lucide Icons、Sonner | 渲染层构建、亮/暗语义 Token 与无障碍基础组件 |
| 内容与专业面板 | Streamdown（`@streamdown/code`、`@streamdown/cjk`）、TipTap 3、`@xterm/xterm` + `@xterm/addon-webgl`、`@pierre/diffs`、`@tanstack/react-virtual` | Markdown/代码高亮、富输入器、WebGL 加速终端、代码差异审阅与虚拟列表 |
| 桌面端壳（Desktop） | Electron 40（`@ello/desktop-electron`）+ `@ello/desktop-contract` | 原生窗口管理、内置 `WebContentsView` 浏览器、主进程受控 API/SSE/CDP 代理、本机 Token 托管与 `extraResources` 内置 `ello-server` + `ello` |
| 质量与测试工具 | ESLint 10（`--max-warnings 0`）、Prettier 3、Vitest 5、Testing Library、axe-core、Storybook 10、Playwright | 静态规则、Node/DOM 分类单测、93 份 Story 双主题 a11y 巡检、离线冒烟与 Go 后端全栈 E2E |

### 2.3 外围集成与部署

- `integrations/magpie`：纯 JavaScript ESM 模块，使用 Node.js 内置 `node --test` 运行测试。
- `deploy/`：提供 Docker（含本地 `compose.langfuse.yaml`）、macOS `launchd` 与 Linux `systemd` 托管模板。

---

## 3. Go 多模块与包边界约定

```mermaid
flowchart LR
    IDL["idl/public/*.proto\nidl/internal/*.proto"] -->|"bash server/script/gen_idl.sh"| OpenAPI["docs/openapi.json\n(154 路径 / 0 /internal/)"]
    IDL -->|"cmd/idlgen"| ServerGen["server/biz/{model,router}/*/routes_gen.go"]
    IDL -->|"cmd/idlgen"| CLIGen["cli/internal/api/client_gen.go"]
    OpenAPI -->|"pnpm gen:api"| SchemaDTS["client/.../schema.d.ts"]

    App["server/biz/app"] --> Router["server/biz/router"]
    Router --> Handler["server/biz/handler"]
    Handler --> Service["server/biz/service"]
    Service --> DAL["server/biz/dal"]
    Service --> AgentPkg["server/pkg/agent"]
    DAL --> Pkg["server/pkg/{configs,errno,constants,...}"]

    CLIMod["cli/ (二进制 ello)"] -.->|"HTTP / UDS 通信\n零 Go import"| ServerMod["server/ (二进制 ello-server)"]
    NodeBin["server/cmd/ello-node\n(零 dal/gorm/hertz)"] -.->|"HostBridge WS"| ServerMod
```

核心工程边界（全部由 CI 自动阻断）：
1. **`server/pkg/agent/` 严禁导入 `server/biz/**`**：保持工具箱完全领域无关，业务策略通过依赖回调从 `server/biz/service/harness/` 注入。
2. **`cli/go.mod` 严禁依赖 `server/`**：保证 `ello` 二进制体积极小、启动极快，且不暴露 `serve` 或 `db migrate`。
3. **`server/cmd/ello-node/` 严禁导入 `biz/dal/`、GORM、SQLite 或 Hertz**：确保跨主机执行节点保持无状态。
4. **`server/biz/handler/` 严禁导入 `biz/dal/`**：Handler 只做 `pack.Bind`/`pack.BindPatch`、调 Service 与 `pack.OK/Error`。
5. **生产代码单文件 ≤ 500 行、零 `map[string]any`、零裸 `go func()`**：由 `server/cmd/archcheck` 与 `golangci-lint` v2 共同强制把关。

---

## 4. 校验、测试与构建命令

### 4.1 顶层 `Makefile` 与核心脚本命令表

| 命令 | 底层执行 | 说明 |
| --- | --- | --- |
| `make check` | `go-check` + `client-check` + `magpie-check` | 全仓离线质量门禁，提交前必跑 |
| `make go-check` | `bash server/script/check_arch.sh` + 双模块 `golangci-lint run ./...` + `CGO_ENABLED=0 go test -count=1 ./...` | Go 架构隔离、lint、格式化与全量单测门禁 |
| `make openapi` | `bash server/script/gen_idl.sh` | 从 `idl/` 幂等生成 Go 路由/DTO、`docs/openapi.json` 与 `cli/internal/api/` |
| `make build` | `bash server/script/build.sh` | 编译 `ello-server`、`ello`、`ello-node` 三二进制（`CGO_ENABLED=0`，禁 UPX；加 `--stage-electron` 可同步 `ello-server` + `ello` 到桌面端资源目录） |
| `make client-check` | `pnpm --dir client typecheck` / `lint` / `test` + `@ello/desktop-electron build` + `@ello/app build` | 前端与桌面端壳类型检查、ESLint、Prettier、Vitest 与生产构建 |
| `make storybook-check` | `pnpm --dir client --filter @ello/app build-storybook` + `verify-storybook` | 构建 Storybook 10 并巡检全部 93 份 Story 的亮/暗渲染与 a11y |
| `make magpie-check` | `cd integrations/magpie && node --test` | Magpie 插件单元测试 |
| `make app-smoke` | `pnpm --dir client --filter @ello/app e2e` | Web 端对接本地假后端（`client/packages/app/scripts/fake-backend.ts`）的 Playwright 冒烟测试 |
| `make app-go-e2e` | `pnpm --dir client --filter @ello/app exec playwright test --config playwright.go-server.config.ts` | 对接编译版 Go `ello-server` 的全栈 Playwright E2E（零模型费用、独立临时 `ELLO_HOME`） |
| `./scripts/run-smoke.sh` | 动态空闲端口 + `fake-backend` + Playwright | 多 worktree 并行安全的离线 Playwright 冒烟测试 |
| `./scripts/run-fullstack-smoke.sh` | 临时 `ELLO_HOME` + 动态空闲端口 + 真 `ello-server` + `@ello/app` | 零模型费用、对接编译版 Go 控制面的全栈冒烟验收 |
| `./scripts/run-electron-smoke.sh` | 构建桌面端与渲染层 + Playwright Electron 冒烟 | 验证 Electron 40 桌面端壳窗口与主进程桥接 |
| `make app-live` / `./scripts/run-live.sh app-live` | 加载 `.env.live` + 临时 `ELLO_HOME` + 真实 Go `ello-server` + 真实模型 | 真模型端到端验收（自动脱敏日志，不读写 `~/.ello`） |
| `make app-desktop` | `pnpm --dir client --filter @ello/desktop-electron build` + `--filter @ello/app build` | 构建桌面端壳与渲染层产物 |
| `make langfuse-up` / `langfuse-down` | `docker compose -f deploy/docker/compose.langfuse.yaml up -d / down` | 启停本地 Langfuse v4 追踪服务（仅监听 `127.0.0.1:3000`） |

### 4.2 常用单模块开发命令

- **Go 控制面与 CLI**：
  - `bash server/script/gen_dal.sh`：更新 `00001_init.sql` 后重新生成 `server/biz/dal/{model,query}`；
  - `bash server/script/check_arch.sh`：运行 `archcheck`、OpenAPI 0 `/internal/` 校验、模块隔离校验与 `golangci-lint fmt --diff`；
  - `cd server && go test -race -count=1 -gcflags="all=-N -l" ./...`（Windows 另加 `-tags mockey_disable_ss`）：带竞态检测运行服务端全量测试；
  - `cd cli && go test -race -count=1 ./...`：带竞态检测运行独立 CLI 全量测试；
  - `cd server && go run ./cmd/ello-server serve --config conf/dev.yaml`：直接启动开发控制面。
- **前端与桌面端**（在 `client/` 目录或带 `--dir client`）：
  - `pnpm --dir client --filter @ello/app gen:api`：从 `docs/openapi.json` 重新生成 `src/lib/api/schema.d.ts` 并格式化；
  - `pnpm --dir client --filter @ello/app dev` / `fake-backend`：启动 Vite 开发服务器与本地假后端；
  - `pnpm --dir client --filter @ello/app storybook`：启动组件 Storybook 10（端口 6006）；
  - `pnpm --dir client desktop:dev`（或 `desktop:dev:mock`）：启动 Electron 40 桌面端开发环境。

---

## 5. 测试布局

- **Go 单元测试**：按领域模块紧邻源码放置（`server/biz/**/*_test.go`、`server/pkg/**/*_test.go`、`cli/internal/**/*_test.go`），超时/心跳/重试统一使用 Go 1.25 `testing/synctest` 虚拟时钟，服务测试一律绑定动态端口 `127.0.0.1:0`。
- **Go 端到端集成测试**：集中位于 `server/tests/integration/`，覆盖控制面 REST、鉴权与设备配对、SSE/WS、HostBridge、Internal Agent Bridge、Harness 调度、工作区/PTY 与 `mockey` 缝隙验证。
- **前端单元测试与 Story**：紧邻源码放置，纯逻辑测试使用 `.test.ts`（Node 环境，零 jsdom 开销），React 渲染测试使用 `.test.tsx`（jsdom 环境）；全仓共 93 份 `*.stories.tsx` 文件，由 `verify-storybook` 自动验证亮/暗双主题与无障碍合规。
- **Playwright E2E 测试**：
  - `client/packages/app/e2e/`：9 份离线冒烟 spec（对接 `fake-backend`）及对接编译版 Go `ello-server` 的 `playwright.go-server.config.ts`；
  - `client/packages/app/e2e/live/`：8 份全栈/真模型/Electron spec；
  - `client/packages/desktop-electron/src/*.test.ts`：覆盖桌面端主进程代理、二进制解析、Token 存储、窗口管理与 HostBridge 客户端。
