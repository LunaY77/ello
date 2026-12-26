# 工程规范、模块边界与质量门禁

本篇规定 Ello 仓库的多模块目录结构、前后端技术栈选型、`check_arch.sh` 机械包隔离防线、代码内聚组织准则，以及构建、契约生成与 L1/L2/L3 分层测试命令。关联源码位于顶层 `Makefile`、`idl/`、`server/cmd/{archcheck,idlgen,gen}/`、`server/script/`、`cli/` 与 `client/`。关联阅读：[系统总览与宏观架构](overview.md) · [研发与测试 SOP](../sop/development-and-qa.md) · [前端架构](../frontend/client-architecture.md)。

---

## 1. 多模块仓库布局与子包组织准则

Ello 在单一代码库内维护两个物理隔离的 Go 模块（由顶层 `go.work` 统一编排）与一个三包前端 `pnpm` 工作区：

```text
ello/
├── go.work                         # Go 1.25.7 工作区（use ./cli, ./server）
├── Makefile                        # 全仓离线门禁、契约生成、三二进制构建与 E2E 入口
├── AGENTS.md                       # 全仓架构红线、编码准则与提交流程
├── DESIGN.md                       # 全局视觉灰阶原则、Light/Dark Token 与动效曲线真值表
├── idl/                            # 唯一契约源（Protobuf）
│   ├── public/                     # 统一 /v1/* 控制面契约（含 auth_options.proto 路由鉴权选项）-> 生成 Go 路由/DTO、docs/openapi.json、cli/internal/api
│   └── third_party/                # google/api 与 Hertz api.proto 注解
├── server/                         # 控制面与执行节点模块（github.com/LunaY77/ello/server）
│   ├── .golangci.yml               # golangci-lint 2.x 配置（depguard / gci / gofumpt 等）
│   ├── cmd/                        # ello-server、ello-node、archcheck、idlgen、gen 五个工具入口
│   ├── biz/
│   │   ├── app/                    # 组合根构造器 DI、单一控制面 Hertz 装配、单 Run 令牌与优雅停机
│   │   ├── router/                 # 10 个强类型生成式 DI 路由域
│   │   ├── handler/                # 10 个协议绑定处理器域 + realtime（SSE/WS 网关）
│   │   ├── middleware/             # Recovery、RequestID、OTel、ExtractRealClientIP、RouteAuth、BodyLimit、Idempotency
│   │   ├── pack/                   # StrictBinder 反走私绑定、FieldSet 补丁追踪与标准响应封装
│   │   ├── service/                # 按业务子域内聚拆分的 11 个领域服务层（见下表）
│   │   ├── dal/                    # SQLite WAL 显式双池、WriteTx Outbox、goose 迁移、gorm/gen、journal
│   │   └── model/                  # 由 idl/public/ 生成的强类型请求/响应 DTO
│   ├── pkg/                        # 领域无关内核 pkg/agent/ 与跨包通用库（safefs/proc/pty/netguard/envguard/errno 等）
│   ├── conf/                       # YAML 配置模板（dev.yaml / prod.yaml / test.yaml）
│   ├── script/                     # check_arch.sh、gen_idl.sh、gen_dal.sh、build.sh
│   └── tests/                      # 跨模块集成测试（integration/）与真机实测套件（live/）
├── cli/                            # 独立命令行模块（github.com/LunaY77/ello/cli，零 server/ 依赖）
│   ├── .golangci.yml               # CLI 模块独立 golangci-lint 2.x 配置
│   ├── cmd/ello/                   # 独立 ello 二进制薄入口（唯一可发布二进制）
│   ├── tools/skillgen/             # 纯标准库开发期技能生成与防漂移校验器
│   └── internal/                   # api（client_gen.go + 单文件 endpoints.go）、clictx（共享运行时/错误包装/组合校验/路径沙箱）、commands（root.go + collab/workbench/automation/system 四域子包）、output、schemadata（openapi.json.gz）、skillsdata（bundle.json.gz）、transport（HTTP/SSE/UDS）
├── client/                         # 前端 pnpm 10 工作区（Node >= 22.18.0，推荐 Node 24 LTS）
│   └── packages/
│       ├── app/                    # @ello/app：React 19 + Compiler 1.0（三层变焦壳层 LiveAppSidebar/LiveTopBar/LiveProviderQuota、LiveAllBotsCanvas/LiveBotOverviewPage/SessionWorkbench、全局一叠 LiveDeckOverlay、/settings/usage LiveUsageSection、14 个 Feature 与 7 个扁平 Store）
│       ├── desktop-contract/       # @ello/desktop-contract：Electron 主进程与渲染层共享 IPC 契约（含冻结帧捕获通道）
│       └── desktop-electron/       # @ello/desktop-electron：Electron 40 主进程壳、自动拉起守护进程、44px 红绿灯校准、6-LRU 原生视口池与冻结帧生产接线
├── skills-src/                     # 唯一手写技能真源（存根共享块、主指南、排障指南与 7 篇按需主题参考册）
├── skills/                         # 由 skillgen 生成的极简官方存根（ello 与 ello-help，与 server/.../bundled/ 字节同步）
├── resources/skills/               # 只增不减官方技能存根 SHA-256 发布指纹清单（released-digests.json）
├── integrations/magpie/            # Magpie 模型清单联动 ESM 插件
├── deploy/                         # Docker（含本地 Langfuse v4）、macOS launchd、Linux systemd 部署模板
├── scripts/                        # 离线冒烟、编译版 Go 全栈冒烟、Electron 40 冒烟与真模型验收脚本
└── docs/                           # 横向 19 篇技术基础设施文档 + 纵向 13 篇 product/ 业务定稿规范 + openapi.json
```

### Go 服务层子包内聚与文件组织准则

为保证业务代码高内聚与可读性、避免出现零注释的 `*_helpers.go` / `*_update.go` 碎片文件，`server/` 与 `cli/` 统一执行以下组织标准：
- **按业务子域划分清晰子包**：复杂业务域按高内聚子域拆分子包（如 `biz/service/bot/{inbox,memory,workitem}/`、`biz/service/harness/{core,native,claude,codex,agy,skills}/`、`biz/service/orchestrate/{swarm,mailbox,automation,routing,ports}/`、`biz/service/workspacert/{files,terminal,ports,workbench}/`），每个子包维持 3–5 个职责自然的源文件，严禁把几十个文件平铺在同一目录下。
- **无单文件 500 行硬上限、无 `funlen` / `gocognit` 机械卡点**：常规生产 Go 文件仅将 **800–1,000 行**作为逻辑内聚软参考，严禁为了凑行数把紧密关联的状态流转硬拆成无注释碎片。
- **充实的包头与不变量注释**：每个业务包在主文件顶部（或大型多入口包的 `doc.go`）写明包职责边界；所有导出符号、关键内部函数及非直观并发锁序、路径沙箱、协议状态机不变量必须附带准确注释。
- **优先选用成熟开源库并集中至 `server/pkg/`**：TOML（`pelletier/go-toml/v2`）、YAML（`gopkg.in/yaml.v3`）、Glob（`bmatcuk/doublestar/v4`）、SQLite（`ncruces/go-sqlite3`）、PTY（`aymanbagabas/go-pty`）等通用能力一律复用成熟库，跨包原语统一放入 `server/pkg/`，禁止跨业务包复制粘贴。

---

## 2. 技术栈选型真值表

### 2.1 Go 后端与独立 CLI（Go 1.25.7 · `CGO_ENABLED=0`）

| 层次 | 技术选型 | 工程用途与约束 |
| :--- | :--- | :--- |
| **HTTP / SSE / WS** | CloudWeGo Hertz（强制 `standard.NewTransporter`）、内置 `pkg/protocol/sse`、`adaptor.HertzHandler` + `gorilla/websocket` | 统一 `/v1/*`（269 操作）、15s `: ping\n\n` 心跳 SSE 与 3 条双向 WS；全平台禁用 Windows 不兼容的 `netpoll` 与废弃的 `hertz-contrib/websocket` |
| **数据库与日志存储** | `gorm.io/gorm` + `gorm.io/gen` + `ncruces/go-sqlite3/gormlite` + `pressly/goose/v3`、JSONL v4 | 零 CGo SQLite WAL 显式 `WriterDB(1)` / `ReaderDB(4)`（严禁 `gorm.io/plugin/dbresolver`）、44 张表、单点 Outbox 与 `os.OpenRoot` 追加式 DAG 会话日志 |
| **序列化与并发池** | `bytedance/sonic`、`bytedance/gopkg/util/gopool`、`golang.org/x/sync/errgroup` | 高吞吐 JSON 编解码、带全局 Panic 恢复的受管协程池与有界并发编排 |
| **Agent 内核与扩展** | `openai-go/v3`、`anthropic-sdk-go/v2`、`google.golang.org/genai`、`modelcontextprotocol/go-sdk`、`tiktoken-go` | `server/pkg/agent/` 手写确定性 ReAct 循环、官方 MCP 客户端与离线 Token 估算（严禁黑盒框架 `cloudwego/eino` 或 `cwgo`） |
| **系统安全与终端** | Go 1.25 `os.Root`（`pkg/safefs`）、`aymanbagabas/go-pty`、`fsnotify`、`larksuite/oapi-sdk-go/v3`、`spf13/cobra` | 跨平台目录沙箱与 Reparse Point/Junction 防护、Unix PTY / Windows ConPTY、防抖文件监听、飞书长连接与三二进制 CLI（严禁 UPX 压缩） |
| **可观测与测试** | `log/slog`、OpenTelemetry + `obs-opentelemetry/tracing`、Go 1.25 `testing/synctest` | 全链路密钥脱敏、Langfuse v4 OTLP 追踪、零 `time.Sleep` 虚拟时钟测试与窄接口可控替身 |

### 2.2 前端与 Electron 桌面端（`client/packages/{app,desktop-contract,desktop-electron}`）

| 层次 | 技术选型 | 工程用途与约束 |
| :--- | :--- | :--- |
| **核心视图与状态** | React 19、React Compiler 1.0、React Router 8（`HashRouter`）、TypeScript 5.9、TanStack Query 5、Zustand 5 | 单向数据流组件架构：根壳层 `Root.tsx` 挂载 `LiveAppSidebar`、`LiveTopBar`、`LiveProviderQuota` 与全局唯一一叠 `LiveDeckOverlay`；`AppRouter` 挂载三层变焦路由（`/` `LiveAllBotsCanvas` ↔ `/b/:botId` `LiveBotOverviewPage` ↔ `/s/:sessionId` `SessionWorkbench` + `SplitWorkbenchCanvas`，`store/workbench-layout.ts` 上限 `4` 格）与全局页面（`/new`、`/mission-control`、`/automations`、`/connectors`、`/settings/:tab?` 含 `/settings/usage` `LiveUsageSection`）；14 个 Feature 仅经各自 `index.ts` 暴露；每主机独立 `QueryClient`，本地状态收敛为 7 个扁平 Store（`connection` / `stream-buffer` / `composer-drafts` / `prefs` / `overlays` / `workbench` / `nav-history`） |
| **契约与实时流** | `openapi-typescript`、`openapi-fetch`、`eventsource-parser`、Zod 4 | 由 `docs/openapi.json` 直接生成 `schema.d.ts`，消费 Global Delta SSE（含 `run.activity` 实时委派感知与 `workbench.command`）、Per-Session SSE、按需单流 `LiveDelegationPeekPane` 与一叠 `around_seq` 原话切片 |
| **样式与专业工作台** | Vite 8、Tailwind CSS 4、Radix UI、Streamdown、TipTap 3、`@xterm/xterm`（WebGL）+ `ghostty-web`、`@pierre/diffs` | `--floor`（`[data-bot-floor]` OKLCH 微光）+ `--paper` 双层视觉体系、Light/Dark 双主题语义 Token、富文本/多模态输入、双渲染器真终端与行级代码差异审阅 |
| **桌面宿主壳** | Electron 40 + `@ello/desktop-contract` | 自动发现与托管拉起内置 `ello-server`、macOS `44px` 红绿灯 `{ x: 12, y: 14 }` 校准、双 Preload 安全桥、`safeStorage` 凭据加密、`WebContentsView` 6-LRU 原生浏览器视口池与已生产接线的冻结帧遮挡过渡链路（`ello:desktop:browser:capture-freeze-frame` + `BrowserTab`） |
| **验证工具链** | ESLint 10（`--max-warnings 0`）、Prettier 3、Vitest 5、Storybook 10 + `axe-core`、Playwright | Node（`.test.ts`）与 jsdom（`.test.tsx`）分离单测、4 项无豁免静态 UI 守卫与 88 组明暗对比度门禁、85 份 Storybook 双主题无障碍巡检、10 份编译版 Go Server Playwright E2E（含四档响应宽度 `720/960/1280/1600px`）与打包态 Electron 40 冒烟 |

---

## 3. 多模块依赖红线与 `check_arch.sh` 机械门禁

为了防止架构规则随多人协作退化，Ello 通过 `idl/` 代码生成链路、`golangci-lint` 2.x `depguard` 与纯 Go AST 检查器 `server/cmd/archcheck`（由 `bash server/script/check_arch.sh` 统一调用，**零豁免白名单**）在编译期与 CI 期实施双重拦截。

```mermaid
flowchart LR
    subgraph Contracts["契约生成链（零手工改生成物）"]
        IDLPublic["idl/public/*.proto\n(11 份统一 /v1/* 契约)"]
        OpenAPI["docs/openapi.json\n(269 操作 / 0 /internal/)"]
        GoDTO["server/biz/{model,router}/*/routes_gen.go"]
        CLIGen["cli/internal/api/client_gen.go"]
        TSGen["client/.../schema.d.ts"]

        IDLPublic -->|"cmd/idlgen + protoc-gen-openapi"| OpenAPI
        IDLPublic -->|"cmd/idlgen"| GoDTO
        IDLPublic -->|"cmd/idlgen"| CLIGen
        OpenAPI -->|"pnpm gen:api"| TSGen
    end

    subgraph RuntimeIsolation["Go 依赖单向边界（depguard + cmd/archcheck）"]
        App["biz/app"] --> Router["biz/router"] --> Handler["biz/handler"] --> Service["biz/service"] --> DAL["biz/dal"] --> Pkg["pkg/*"]
        Service --> Agent["pkg/agent\n(零 biz/ import)"]
        CLI["cli/go.mod\n(零 server/ 依赖)"] -.->|"HTTP / UDS"| Router
        Node["cmd/ello-node\n(零 dal/hub/gorm/sqlite/hertz)"] -.->|"WS JSON-RPC 2.0"| Router
    end
```

### `check_arch.sh` 与 `golangci-lint` 机械拦截规则总表

| 规则标识 | 执行工具 | 强制校验内容 | 拦截的工程隐患 |
| :--- | :--- | :--- | :--- |
| `cli-module-isolation` | `cmd/archcheck` | `cli/go.mod` 严禁引用 `server`、Hertz、`eino`、`cwgo`、GORM、`go-sqlite3` 或三大模型 SDK | 防止 `ello` CLI 膨胀或混入直连数据库逻辑 |
| `node-stateless-isolation` | `cmd/archcheck` | 递归扫描 `cmd/ello-node` 全部本地传递导入，严禁触碰 `biz/dal`、`hostbridge/hub`、GORM、SQLite 或 Hertz | 保证跨主机执行节点绝对无状态、可独立轻量分发 |
| `openapi-public-contract` | `cmd/archcheck` | 校验 `docs/openapi.json` 为合法 OpenAPI 3.x、操作数非空、包含 `0` 条 `/internal/` 路径，并校验 `DefaultError`、`ProblemDetail`（含 `trace_id`）及 `ErrorCode` 35 项枚举与 `pkg/errno` 同步 | 保证全仓单一 `/v1/*` 控制面与错误契约纯净无漂移 |
| `ello.auth.route_auth` 声明式鉴权 | `cmd/idlgen` | 公开路由鉴权在 `idl/public/*.proto` 通过 `option (ello.auth.route_auth)` 唯一声明；生成期强制校验全部公开 RPC 显式配置合法角色/Scope 或 `public: true`，由 `middleware.BuildRouteMiddleware` 统一生成 `RegisterProtected` | 消除手写路由策略表漂移与漏配鉴权风险 |
| `pkg/agent` 领域隔离 | `depguard` | `server/pkg/agent/**` 严禁 import `github.com/LunaY77/ello/server/biz/**` | 保持 Agent 内核领域无关、可零数据库毫秒级单测 |
| `biz/handler` 分层隔离 | `depguard` | `server/biz/handler/**` 严禁直接 import `server/biz/dal/**` | 强制 HTTP 处理器通过构造器注入的 Service 接口读写状态 |
| `handler-map-string-any` | `cmd/archcheck` | `server/biz/handler/**` 严禁出现 `map[string]any`（注：`biz/service/**` 合法的动态 JSON 载荷不作机械阻断，由代码审查把关可读性） | 确保 HTTP 协议边界 100% 绑定 `idl/` 生成的强类型 Proto DTO |
| `di-handler-missing-bind` / `di-handler-private-body-struct` | `cmd/archcheck` | 全部 10 个 DI Handler 包必须调用 `pack.Bind` / `BindPatch` / `BindOptional`（或泛型适配器 `pack.Run*`），严禁在 Handler 内私自定义请求体 struct | 强制所有入参走 `StrictBinder` 反走私校验，消灭契约漂移 |
| `no-duplicate-handler-helper` / `no-fake-model-anchor` / `no-dal-adapters` | `cmd/archcheck` | 禁止在 `biz/pack` 外重复手写 JSON 解码/响应辅助函数、禁止伪造空引用锚点、禁止 `biz/dal/adapters/` 二次包装 | 统一错误处理信封，消除冗余胶水层 |
| `no-stubs` / `no-internal-code-ids` | `cmd/archcheck` | `server/` 与 `cli/` 非生成生产源码严禁残留未实现占位标记（如待办注释、`not implemented`、`ErrNotImplemented`）及内部跟踪编号 | 杜绝半截空壳接口合入主干 |
| `max-main-lines` | `cmd/archcheck` | 仅限制 `server/cmd/ello-server/main.go <= 120` 行 | 保持二进制入口极薄，防止业务逻辑倒灌进 `main` |
| `no-unregistered-errno` / `errno-owner-boundary` / `no-raw-http-error-write` / `no-orphan-errno` / `errno-client-sync` | `cmd/archcheck` | 禁止在 `pkg/errno` 外构造未注册错误、校验非 `common` 错误码领域归属、禁止 Handler/Router 绕过 `pack.Error` 裸写 4xx/5xx、禁止孤儿错误码，并强制 `server/pkg/errno` 35 项规范码与 `client/packages/app/src/lib/errors.ts` 中英双语词典 100% 同步零残留 | 保证前后端错误码唯一真源、零私自造码与零漏译漂移 |
| `ci-skills-paths` / `skills-generated-sync` / `skills-shared-stub-include` / `skills-token-budget` / `skills-released-digests` + `skillgen --check` | `cmd/archcheck` + `cli/tools/skillgen` + `cli` 单测 | 6 条技能与契约防漂移门禁：校验 CI 触发路径覆盖 `skills/**` / `skills-src/**` / `resources/skills/**`、`skills-src` 产物与 `openapi.json.gz` 字节零漂移、存根唯一共享块引用、Token 预算硬上限（存根 `<= 1,000` / `<= 800`、主指南 `<= 2,800`、参考册 `<= 3,200`）、命令树与引用交叉完整性，以及 `released-digests.json` 只增不减单调性（详见 [AX-First CLI 与技能分发架构](../backend/cli-ax-and-skills-architecture.md)） | 彻底消灭手写手册、内嵌 OpenAPI 与真实 CLI 命令树之间的漂移 |
| `golangci-lint fmt --diff` | `check_arch.sh` | 双 Go 模块（`server/` 与 `cli/`）格式与导入分组（标准库 / 第三方 / 本模块三段式）必须零差异 | 保证全仓代码排版统一 |

---

## 4. 构建、契约同步与全量校验命令

### 4.1 顶层 `Makefile` 与自动化脚本速查表

| 命令 | 底层动作 | 适用时机与说明 |
| :--- | :--- | :--- |
| `make check` | 串行执行 `go-check` + `client-check` + `magpie-check` | 全栈或跨模块改动提交前离线总门禁 |
| `make go-check` | `bash server/script/check_arch.sh` + 双模块 `golangci-lint run ./...` + `CGO_ENABLED=0 go test -count=1 ./...` | 纯 Go 后端与 CLI 架构、静态分析与全量单测门禁 |
| `make openapi` | `bash server/script/gen_idl.sh` | 修改 `idl/public/*.proto` 后幂等重生成 Go 路由/DTO、`docs/openapi.json`、`cli/internal/schemadata/openapi.json.gz` 与 `cli/internal/api/` |
| `cd cli && go run ./tools/skillgen --write` / `--check` | `cli/tools/skillgen` | 修改 `skills-src/**` 后确定性重生成 `skills/` 存根、`cli/internal/skillsdata/bundle.json.gz`、`server/.../bundled/` 存根与 `resources/skills/released-digests.json`，并校验零漂移 |
| `bash server/script/gen_dal.sh` | 运行 `server/cmd/gen` | 手工更新 `server/biz/dal/model/*.go` 并注册至 `model.AllModels()` 后，重新生成 `server/biz/dal/query/` 强类型查询代码 |
| `pnpm --dir client --filter @ello/app gen:api` | `openapi-typescript` + Prettier | `docs/openapi.json` 更新后同步生成前端 `src/lib/api/schema.d.ts` |
| `make build` | `bash server/script/build.sh`（支持 `--stage-electron`） | `CGO_ENABLED=0` 编译 `ello-server`、`ello`、`ello-node`；传 `--stage-electron` 同步内置二进制到 Electron 资源目录 |
| `make client-check` | `pnpm --dir client` 依次跑 `typecheck`、`lint`、`test`（含 4 项静态 UI 守卫与 WCAG 对比度门禁）及 `@ello/desktop-electron`、`@ello/app` 生产构建 | 纯前端与桌面壳层质量门禁 |
| `make storybook-check` | `build-storybook` + `verify-storybook` | 构建 Storybook 10 并自动巡检全部 85 份 Story 的亮/暗双主题渲染与 `axe-core` 无障碍规则 |
| `make magpie-check` | `cd integrations/magpie && node --test` | Magpie 模型清单插件单测 |
| `./scripts/run-smoke.sh` / `make app-go-e2e` | 隔离临时 `ELLO_HOME` + 动态端口 + 编译版 `ello-server` + 本地 `MockOpenAIServer` + Playwright | **L1 级全栈实测**：零外部模型费用验证真实 Go 控制面 + HTTP/SSE/WS 全链路（全部 10 份 `e2e/*.spec.ts` 套件） |
| `./scripts/run-electron-smoke.sh` | 构建桌面壳与生产打包产物（`file://.../app/dist/index.html`，零 Vite）+ 编译版 `ello-server` + Playwright Electron | **L3 级真机冒烟**：验证打包态 Electron 40 主进程托管、非 `18421` 端口发现、`DesktopApiProxy` 无 CORS 代理与实时同步（`e2e/live/electron-smoke.spec.ts`） |
| `make langfuse-up` / `make langfuse-down` | `docker compose -f deploy/docker/compose.langfuse.yaml up -d / down` | 一键启停本机 `127.0.0.1:3000` Langfuse v4 可观测后台 |

### 4.2 单模块高频定向调试命令

```bash
# 1. Go 服务端带竞态检测跑定向包
cd server && go test -race -count=1 ./biz/service/session/...

# 2. 独立 ello CLI 带竞态检测跑全量测试
cd cli && CGO_ENABLED=0 go test -race -count=1 ./...

# 3. 隔离临时 ELLO_HOME 启动真实 ello-server（不触碰宿主机 ~/.ello）
ELLO_TMP="$(mktemp -d)"
./dist/ello-server serve --data-dir "$ELLO_TMP" --db "$ELLO_TMP/ello.db" --addr 127.0.0.1:0 --ready-file "$ELLO_TMP/ready.json"

# 4. 一键启动 Electron 40 桌面端开发环境（自动发现或拉起本机 18421 ello-server）
pnpm --dir client desktop:dev
```

---

## 5. 测试分层与反膨胀卫生不变量

全仓测试严格执行 **「单元隔离 + L1/L2/L3 三层真机实证」** 制度（完整研发提测流程见 [研发与测试 SOP](../sop/development-and-qa.md)），并遵守 5 条测试卫生硬约束：

1. **按领域模块就近放置，严禁里程碑大杂烩测试文件**：Go 单测放在对应子包 `*_test.go`，跨域纯 Go 集成测试放在 `server/tests/integration/`，真机二进制/引擎实测放在 `server/tests/live/`；禁止新建以迭代编号或批次命名的堆砌式测试文件。
2. **Go 虚拟时钟与动态端口**：凡测试超时、重试退避、SSE 心跳或防抖窗口，统一使用 Go 1.25 `testing/synctest` 虚拟时钟，**零固定 `time.Sleep`**；所有测试 HTTP/WS 监听一律绑定 `127.0.0.1:0`，严禁抢占默认 `18421` 端口干扰并行 Worktree。
3. **窄接口替身优先**：通过构造器窄接口注入可控替身（如 `provider.ScriptedProvider`）隔离外部依赖，保持单测确定、零运行时打桩脆弱性。
4. **前端 Node 与 jsdom 严格分离**：纯状态机、协议解析与工具函数必须写为 `.test.ts`（运行于极速 Node 环境，零 DOM 开销），仅真实组件交互渲染使用 `.test.tsx`（`jsdom`），禁止笛卡尔积上千次重复渲染循环。
5. **Storybook 零重复亮暗变体**：`verify-storybook` 会自动在 Light 与 Dark 双主题下挂载每一份 Story 并跑 `axe-core` 检查，禁止手工复制 `*Light` / `*Dark` 重复 Story；删除组件时必须同步清理孤儿 Story。
