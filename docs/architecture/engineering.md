# 工程规范、模块边界与质量门禁

本篇定义 Ello 仓库的多模块目录结构、前后端技术栈精确版本、`server/cmd/archcheck` 全部 22 条机械架构门禁、代码职责内聚组织原则，以及全量构建、代码生成、CI 工作流与 L1/L2/L3 真机测试命令。关联代码位于仓根 `Makefile`、`go.work`、`idl/`、`server/cmd/{archcheck,idlgen,gen}/`、`server/script/`、`cli/` 与 `client/`。关联阅读：[系统总览与宏观架构](overview.md) · [研发与测试 SOP](../sop/development-and-qa.md) · [前端架构](../frontend/client-architecture.md)。

---

## 1. 多模块仓库布局与职责内聚原则

Ello 仓库根目录下不设根级 `package.json`，由顶层 `Makefile` 与 `go.work` 统一编排两个物理隔离的 Go 模块（`./server` 与 `./cli`）、一套三包前端 `pnpm` 工作区（`client/`）、Protobuf 唯一契约源（`idl/`）与技能生成源（`skills-src/`）：

```text
ello/
├── go.work                         # Go 1.25 工作区（串联 ./cli 与 ./server）
├── Makefile                        # 全仓静态门禁、IDL/OpenAPI 生成、三二进制构建与 E2E 统一入口
├── AGENTS.md                       # 全仓工程红线与交付契约
├── DESIGN.md                       # 前端视觉设计系统、灰阶与语义 Token、动效与无障碍规范
├── idl/                            # 唯一接口契约源（共 15 个 .proto）
│   ├── public/                     # 12 个控制面契约（10 个业务 Service + auth_options.proto + base.proto）
│   └── third_party/                # 3 个 HTTP 与 Hertz 注解定义（google/api/* 与 api/api.proto）
├── server/                         # 控制面守护进程与无状态节点模块（github.com/LunaY77/ello/server）
│   ├── .golangci.yml               # golangci-lint (version: "2") 规则与 depguard 依赖边界
│   ├── cmd/                        # 5 个入口：ello-server、ello-node、idlgen、gen、archcheck
│   ├── biz/                        # 8 个分层目录：app、router、handler、middleware、pack、service(12 域)、dal(41 表)、model
│   ├── pkg/                        # 16 个领域无关基础包：agent(7 子包)、configs、constants、envguard、errno、eventbus、
│   │                               # keylock、logger、netguard、page、pairing、proc、pty、safefs、tracer、watcher
│   ├── conf/                       # YAML 配置模板（dev.yaml / prod.yaml / test.yaml）
│   ├── script/                     # check_arch.sh、gen_idl.sh、gen_dal.sh、build.sh
│   └── tests/                      # 跨模块集成测试（integration/ 11 份）与 L1/L2 真机套件（live/ 22 份）
├── cli/                            # 独立命令行模块（github.com/LunaY77/ello/cli · 零 server/ 依赖）
│   ├── .golangci.yml               # CLI 独立 golangci-lint (version: "2") 配置
│   ├── cmd/ello/                   # 唯一产品 CLI 二进制薄入口
│   ├── tools/skillgen/             # 纯标准库技能与离线包生成器（--write / --check）
│   └── internal/                   # api、clictx、commands/{collab,workbench,automation,system}、output、
│                                   # schemadata(openapi.json.gz)、skillsdata(bundle.json.gz)、transport
├── client/                         # 前端 pnpm 工作区（3 个内部包）
│   └── packages/
│       ├── desktop-contract/       # @ello/desktop-contract：34 条 Invoke + 10 条 Event IPC 契约与双格式构建
│       ├── desktop-electron/       # @ello/desktop-electron：Electron 40.10.6 主进程、托管服务、双 Preload、6-LRU 预览池
│       └── app/                    # @ello/app：React 19.3.0 + Compiler 1.0.0、8 条路由、14 个 Feature、14 个 Zustand Store
├── skills-src/                     # 手写技能唯一源（共享安全块、2 份存根源、2 份主指南与 7 篇专题参考册）
├── skills/                         # skillgen 派生的仓根极简存根（ello 与 ello-help）
├── resources/skills/               # released-digests.json（单调只增 SHA-256 发布指纹表）
├── integrations/magpie/            # Magpie 模型路由清单联动插件
├── deploy/                         # Docker（含本地 Langfuse 观测栈）、macOS launchd、Linux systemd 部署配置
├── scripts/                        # run-smoke.sh（Web E2E）与 run-electron-smoke.sh（打包态 Electron 40 冒烟）
└── docs/                           # docs/README.md (1) + features/ (13) + 横向技术文档 (19) = 33 篇 Markdown + openapi.json
```

### Go 代码职责内聚与子包划分原则

`server/` 与 `cli/` 围绕业务领域边界与代码可读性组织包结构，拒绝机械切碎文件：
- **按高内聚业务子域划分子包**：复杂领域服务按职责边界拆为子包（例如 `biz/service/bot/{inbox,memory,workitem}/`、`biz/service/harness/{core,native,claude,codex,agy,skills}/`、`biz/service/orchestrate/{automation,eventwait,mailbox,ports,routing,swarm}/`、`biz/service/workspacert/{files,ports,terminal,workbench}/`），与 `server/pkg/agent/{builtin,compaction,loop,mcp,provider,skill,tool}/` 保持同构；每个子包通常由 3–5 个职责完整的源文件组成，不把几十个文件平铺在同一目录。
- **以逻辑完整性决定文件篇幅**：仅对二进制入口 `server/cmd/ello-server/main.go` 实施 `<= 120` 行机械上限；常规业务 Go 文件将 **800–1,000 行**作为职责内聚的软参考，不设单文件硬行数卡点，也不启用 `funlen` 或 `gocognit`，严禁为了凑行数拆出零注释的 `*_helpers.go`、`*_update.go` 碎片文件。
- **包头说明与不变量注释齐备**：每个业务包在主文件顶部（大型多入口包使用 `doc.go`）写明职责边界；所有导出符号、关键内部函数以及锁序、路径沙箱、协议状态机等非直观不变量必须编写准确注释。
- **通用能力优先复用成熟库并集中于 `server/pkg/`**：TOML、YAML、Cron、Shell 词法、Glob、Unified Diff、SQLite、PTY 等通用基础能力统一采用成熟开源库并封装在 `server/pkg/`，禁止跨业务包复制粘贴工具函数。

---

## 2. 核心技术栈版本与选型真值表

### 2.1 Go 后端与独立 CLI（Go `1.25` · `CGO_ENABLED=0`）

| 架构层次 | 核心库与精确版本 / 选型 | 工程用途与硬约束 |
| :--- | :--- | :--- |
| **HTTP / SSE / WS** | CloudWeGo Hertz（`standard.NewTransporter`）、内置 `pkg/protocol/sse`、`adaptor.HertzHandler` + `gorilla/websocket` | 单一 `/v1/` 控制面（214 路径 / 267 操作 + 5 运行时路由）、15s `: ping\n\n` 心跳 SSE 与 3 路 WS；全平台禁用 `netpoll` 与废弃的 `hertz-contrib/websocket` |
| **控制库与轨迹日志** | `gorm.io/gorm` + `gorm.io/gen` + `ncruces/go-sqlite3/gormlite` + `pressly/goose/v3`（`00001_init.sql`）、`.v4.jsonl` | 零 CGO SQLite WAL 显式 `WriterDB(1)` / `ReaderDB(4)`（禁用 `dbresolver`）、**41 张表**、单引号脱敏 Dialector、同事务 `change_events` Outbox 与 `ReadAt` O(k) 随机读 |
| **日志、追踪与脱敏** | `go.uber.org/zap` + `gopkg.in/natefinch/lumberjack.v2` + `otelzap`、`obs-opentelemetry`、`pkg/eventbus` | `ello-server.jsonl`（20MiB×5）与 `ello-error.jsonl`（10MiB×3）双文件轮转、异步 OTLP 导出、Hertz/GORM(`SlowThreshold=200ms`)/`slog` 统一收编、`[16]uintptr` 零分配 5xx 采栈与全链路 `SecretRedactor` |
| **Agent 内核与模型** | OpenAI 官方 Go SDK（Chat + Responses）、Anthropic 官方 Go SDK、Google `genai`、`modelcontextprotocol/go-sdk`、`tiktoken-go` | `server/pkg/agent/` 手写透明 ReAct 循环、双预算流重试、两阶段上下文压缩与官方 MCP 客户端（禁用黑盒框架 `eino` 与 `cwgo`） |
| **跨平台系统安全** | Go 1.25 `os.OpenRoot`（`pkg/safefs`）、`pkg/proc`（`TreeGuard`）、`pkg/envguard`、`pkg/netguard`、`aymanbagabas/go-pty` | 目录沙箱与符号链接/NTFS Junction 拦截、POSIX 进程组 / Windows Job Object 整树回收、子进程环境净化、出站 SSRF 防护与跨平台真 PTY（打包禁用 UPX） |
| **独立 CLI** | `github.com/spf13/cobra v1.10.2`、`github.com/itchyny/gojq v0.12.19`、Go 标准库 | `cli/go.mod` 仅保留 2 个直接依赖，编译 `ello` 二进制（4 域 / 25 一级入口 / 110 条叶命令），冷启动 `10–25ms` |

### 2.2 前端与 Electron 桌面端（Node `>= 22.18.0`，推荐 Node 24 LTS · pnpm 10）

| 架构层次 | 核心库与精确版本 | 工程用途与硬约束 |
| :--- | :--- | :--- |
| **桌面宿主壳** | Electron `40.10.6`、`@ello/desktop-contract` | 托管发现/自启 `ello-server`、macOS `44px` 顶栏与 `54px` 红绿灯校准（`{x:12, y:14}`，留白 `6px`）、双 Preload 沙箱（`senderFrame` 硬校验）、`safeStorage` 钥匙串、`Uint8Array` 零 Base64 IPC 代理、`WebContentsViewPool` 6-LRU + `250ms` 冻结帧 + `ElectronDebuggerLease` CDP 1.3 |
| **视图、路由与状态** | React `19.3.0`、React Compiler `1.0.0`、Vite `8.3.5`、TypeScript `5.9.3`、React Router `8.5.0`、TanStack Query `5.108.4`、Zustand `5.0.16` | `HashRouter` 8 条路由（含 `/b/:botId` 4 页签 `LiveBotOverviewPage` 与 8 活跃分区 `SettingsPage`）、14 个单向依赖 Feature 包、每主机隔离 `QueryClient`、**14 个 Zustand Store**（`src/store/` 8 个全局 + 6 个局部）与 `requestAnimationFrame` 流式合帧 |
| **编辑器、终端与样式** | Tailwind CSS `4.3.3`、Radix UI `1.8.1`、TipTap `3.35.1`、Streamdown `2.7.1`、`@pierre/diffs` `1.7.3`、`@xterm/xterm` `6.0.0` + `@xterm/addon-webgl` `0.19.0`、`ghostty-web` `0.4.0` | `--floor`（OKLCH 微光）+ `--paper`（暗色 `#1a1a1d`、`--paper-lift`）纸墨层次、`.ello-source-hit`（`1.6s`）原话闪烁、多模态富文本输入、行级代码差异审阅、WebGL 与 Canvas2D/WASM 双后端真终端池 |
| **前端质量工具链** | ESLint 10（`--max-warnings 0`）、Vitest（`node` + `jsdom` 双池）、Storybook 10 + `axe-core`、Playwright | **179 份** Vitest 单测（含 **6 项** UI 静态守卫与 88 组对比度断言）、**81 份** `*.stories.tsx` 亮/暗双主题（162 态）无障碍巡检、**10 份** Web Playwright E2E 与 **1 份**打包态 Electron 40 真机冒烟 |

---

## 3. `server/cmd/archcheck` 22 条机械架构门禁

为防止分层退化、接口失步或错误码漏译，`bash server/script/check_arch.sh` 串联运行纯 Go AST/源码检查器 `server/cmd/archcheck`（**精确 22 条零豁免规则**）、`cli/tools/skillgen --check` 与双模块 `golangci-lint fmt --diff`，并配合 `.golangci.yml` 的 `depguard` 形成编译期硬防线：

```mermaid
flowchart LR
    subgraph ContractPipeline["单向契约与技能派生流水线"]
        Proto["idl/public/*.proto (12 份)"] -->|"cmd/idlgen"| OpenAPI["docs/openapi.json (214 paths / 267 ops / 0 /internal/)"]
        Proto -->|"cmd/idlgen"| GoRouter["server/biz/{router,model} + cli/internal/api/client_gen.go"]
        Proto -->|"cmd/idlgen"| CLISchema["cli/internal/schemadata/openapi.json.gz"]
        OpenAPI -->|"pnpm gen:api"| TSSchema["client/packages/app/src/lib/api/schema.d.ts"]
        SkillsSrc["skills-src/** (唯一手写源)"] -->|"cli/tools/skillgen"| SkillsOut["skills/ + bundled/ + bundle.json.gz + released-digests.json"]
    end

    subgraph ArchGates["check_arch.sh + golangci-lint 机械校验"]
        Gate["cmd/archcheck (22 条规则) + depguard + skillgen --check + golangci-lint fmt"]
    end

    ContractPipeline --> ArchGates
```

### `server/cmd/archcheck` 全部 22 条规则真值表

| # | 分类 | 规则标识（`Rule`） | 源码定义文件 | 机械校验逻辑与拦截目标 |
| :-: | :--- | :--- | :--- | :--- |
| 1 | 分层与 DI (9) | `no-fake-model-anchor` | `rules.go` | 禁止在 Handler 中声明 `var _ *Model` 等伪造包引用占位符 |
| 2 | 分层与 DI | `di-handler-missing-bind` | `rules.go` | 强制全部 10 个 DI Handler 包通过 `pack.Bind` / `BindPatch` / `BindOptional` / `Run*` 绑定入参 |
| 3 | 分层与 DI | `di-handler-private-body-struct` | `rules.go` | 禁止在 `biz/handler/**` 私自定义请求体 struct 绕过 IDL 生成的 `biz/model` DTO |
| 4 | 分层与 DI | `no-duplicate-handler-helper` | `rules.go` | 禁止在 `biz/pack` 之外重复定义 `writeJSON`、`decodeStrictJSON`、`parseIntQuery` 等 8 类协议辅助函数 |
| 5 | 分层与 DI | `handler-map-string-any` | `rules.go` | 禁止 `biz/handler/**` 出现 `map[string]any`（放行 `biz/service/**` 合法的动态 JSON 载荷） |
| 6 | 分层与 DI | `max-main-lines` | `rules.go` | 强制 `server/cmd/ello-server/main.go <= 120` 行，防止装配逻辑倒灌入口文件 |
| 7 | 分层与 DI | `no-internal-code-ids` | `rules.go` | 拦截非测试源码与注释中残留内部需求/批次跟踪代号 |
| 8 | 分层与 DI | `no-dal-adapters` | `rules.go` | 禁止新建 `biz/dal/adapters/` 二次胶水包装层，Service 直接消费 `*dal.DBPair` 与强类型查询器 |
| 9 | 分层与 DI | `no-stubs` | `isolation.go` | 扫描 `server/` 与 `cli/` 生产代码，零容忍待办占位符、`not implemented`、`ErrNotImplemented` 或空实现 panic |
| 10 | 模块与契约隔离 (3) | `cli-module-isolation` | `isolation.go` | 校验 `cli/go.mod` 零依赖 `server`、Hertz、`eino`、`cwgo`、GORM、`go-sqlite3` 及三大模型 SDK |
| 11 | 模块与契约隔离 | `node-stateless-isolation` | `isolation.go` | 递归扫描 `cmd/ello-node` 全部传递依赖，严禁引入 `biz/dal`、`hostbridge/hub`、GORM、SQLite 或 Hertz |
| 12 | 模块与契约隔离 | `openapi-public-contract` | `isolation.go` | 校验 `docs/openapi.json` 为合法 OpenAPI 3.x、路径与操作非空、**0 条 `/internal/` 路径**，且 `ProblemDetail`（含 `trace_id`）与 35 项 `ErrorCode` 枚举完整对齐 |
| 13 | 错误码治理 (5) | `no-unregistered-errno` | `errno_rules.go` | 禁止在 `server/pkg/errno` 之外私自构造未注册的错误规范实例 |
| 14 | 错误码治理 | `errno-owner-boundary` | `errno_rules.go` | 强制非 `common.*` 的领域错误码仅允许在白名单归属业务包与对应 Handler 内引用 |
| 15 | 错误码治理 | `no-raw-http-error-write` | `errno_rules.go` | 禁止 Handler/Router 绕过 `pack.Error` / `middleware.WriteError` 直接向 Hertz 裸写 4xx/5xx 响应 |
| 16 | 错误码治理 | `no-orphan-errno` | `errno_rules.go` | 确保 `pkg/errno/catalog.go` 注册的每一个错误码在生产代码中均有真实消费点，零死码堆积 |
| 17 | 错误码治理 | `errno-client-sync` | `errno_rules.go` | 跨栈强制 `server/pkg/errno` 35 项错误码、`cli/internal/output/catalog.go` 与前端 `client/packages/app/src/lib/errors.ts`（中英双语 `MESSAGES` / `MESSAGES_EN`）1:1 严格同步 |
| 18 | 技能与 Schema 防漂移 (5) | `ci-skills-paths` | `skills_gates.go` | 校验 `.github/workflows/go-server.yml` 的 `push` 与 `pull_request` 监听路径完整包含 `skills/**`、`skills-src/**`、`resources/skills/**` |
| 19 | 技能与 Schema 防漂移 | `skills-generated-sync` | `skills_gates.go` | 校验 `cli/internal/schemadata/openapi.json.gz` 与 `docs/openapi.json` 压缩字节一致，且四路技能派生物与 `skills-src/**` 零字节漂移 |
| 20 | 技能与 Schema 防漂移 | `skills-shared-stub-include` | `skills_gates.go` | 强制 `skills-src/stubs/*.md` 唯一引用 `<!-- include: _shared/cli-resolution.md -->`，禁止手抄共享安全段落 |
| 21 | 技能与 Schema 防漂移 | `skills-token-budget` | `skills_gates.go` | 基于 `cl100k_base` 校验 Token 预算上限：`ello` 存根 `<= 1,000`、`ello-help` 存根 `<= 800`、`ello` 主指南 `<= 2,800`、单篇专题参考册 `<= 3,200` |
| 22 | 技能与 Schema 防漂移 | `skills-released-digests` | `skills_gates.go` | 校验 `resources/skills/released-digests.json` SHA-256 格式合法、包含当前存根摘要，且相对 Git 基线单调只增不减 |

> 此外，`.golangci.yml` 的 `depguard` 在编译静态检查阶段阻断 `server/pkg/agent/**` 导入 `server/biz/**`、阻断 `server/biz/handler/**` 导入 `server/biz/dal/**`；前端 ESLint `import-x/no-restricted-paths` 强制 `app → features/* (仅顶层 index.ts) → components/hooks/lib/store/utils/config` 单向依赖并阻断 `src/testing/**` 混入生产构建。

---

## 4. 构建、代码生成、CI 与分层测试命令总表

### 4.1 本地构建、契约生成与校验命令

| 类别 | 标准命令 | 实际动作与验收门槛 |
| :--- | :--- | :--- |
| **三二进制编译** | `make build`（底层 `bash server/script/build.sh`，支持 `--stage-electron` / `--target` / `--universal`） | `CGO_ENABLED=0 -trimpath -ldflags="-s -w"` 静态构建 `ello-server`、`ello`、`ello-node`（禁用 UPX）；`--stage-electron` 仅暂存 `ello-server` 与 `ello` 至 Electron 资源目录 |
| **IDL / OpenAPI / 客户端生成** | `make openapi`（`bash server/script/gen_idl.sh`）<br>`pnpm --dir client --filter @ello/app gen:api` | 从 `idl/public/*.proto` 生成 Go 路由与 DTO、`docs/openapi.json`、`cli/internal/schemadata/openapi.json.gz` 与 `cli/internal/api/client_gen.go`（连跑两次必须零 `git diff`）；随后生成前端 `src/lib/api/schema.d.ts` |
| **DAL 与技能生成** | `bash server/script/gen_dal.sh`<br>`cd cli && go run ./tools/skillgen --write` | 从手工维护的 `server/biz/dal/model` 生成 `server/biz/dal/query/`（41 个表级 `*.gen.go` + 1 个 `gen.go`，共 42 个生成 `.go` 文件）；从 `skills-src/**` 派生四路技能产物 |
| **全仓静态总门禁** | `make check` | 串行执行 `make go-check` + `make client-check` + `make magpie-check` |
| **Go 双模块门禁** | `make go-check` | 运行 `bash server/script/check_arch.sh` → `cli` 与 `server` 双模块 `golangci-lint run ./...` → 双模块 `CGO_ENABLED=0 go test -count=1 ./...` |
| **前端单测与静态守卫** | `make client-check` | 执行 `typecheck`、`lint`、Vitest 双池测试（`node` 池纯逻辑 `.test.ts` + `jsdom` 池组件 `.test.tsx`，共 **179 份**测试文件，含 **6 项**自动化 UI 静态守卫）及 `@ello/desktop-electron`、`@ello/app` 生产构建 |
| **Storybook 双主题巡检** | `make storybook-check` | 构建 Storybook 10 并以 6 路并发无头 Chromium 自动渲染全部 **81 份 `*.stories.tsx`** 的 Light + Dark 双主题（162 态）及 `axe-core` 扫描（要求 `0 pageerror`、`0 console.error`、`0 axe` 违规） |
| **L1 全栈回归** | `bash server/script/build.sh --out-dir /tmp/ello-bin && cd server && ELLO_BIN_DIR=/tmp/ello-bin/<os>-<arch> go test -tags live_l1 -v -count=1 -parallel 4 -timeout 180s ./tests/live/...`<br>叠加 `make app-go-e2e`（`./scripts/run-smoke.sh`） | 基于真实编译二进制 + 隔离临时 `ELLO_HOME` + SQLite WAL + 本地 `MockOpenAIServer`，跑通 `server/tests/live/` **22 份**真机契约测试与 **10 份** Playwright Web E2E |
| **L2 真模型回声实测** | 在隔离临时 `ELLO_HOME` 下设置 `ELLO_LIVE_LLM=1` 运行目标引擎套件 | 改动 `pkg/agent/`、`biz/service/harness/`、流式解析、Prompt、压缩或审批链路时必跑；只读复用宿主机模型凭据，零宿主机目录写入，留存真实输出与精确 PID 清场记录 |
| **L3 打包态 Electron 40 冒烟** | `./scripts/run-electron-smoke.sh` | 编译 `ello-server` + 生产打包 Electron 主进程与前端 `file://.../app/dist/index.html`（零 Vite DevServer），在隔离 `ELLO_HOME` 与非 `18421` 动态端口验证无框窗口、IPC 代理与 `trap` PID 清场 |

### 4.2 云端 CI 工作流（GitHub Actions）

仓库云端自动化门禁由 `.github/workflows/` 下两条工作流按变更路径精准触发：
1. **`.github/workflows/go-server.yml`**：覆盖 `go.work`、`idl/**`、`docs/openapi.json`、`server/**`、`cli/**`、`skills/**`、`skills-src/**`、`resources/skills/**`，包含 `go-lint-and-arch`（含 `--build-tags=live_l1` 与 `check_arch.sh`）、双系统（`ubuntu-latest` + `windows-latest`）`go-build-and-live`（三二进制静态构建 + `live_l1` 回归）、双系统 `go-test-unit`（`-race`）与双系统 `go-test-integration`（`-race` 跑 11 份集成套件）。
2. **`.github/workflows/ci.yml`**：按路径过滤器调度 `client`（Linux 三包构建、`gen:api` 零漂移校验、并行 `typecheck`/`lint`/`format:check`、Vitest 与 `magpie-check`）、`windows-client`（Windows 构建与 Vitest）、`storybook`（81 份 Story 双主题巡检）与 `go-e2e`（编译 Go 后端 + 10 份 Playwright Web E2E）。

---

## 5. 测试卫生不变量与工程取舍

### 5.1 五条测试卫生硬纪律

1. **按业务域模块就近归档**：单测紧邻目标包 `*_test.go`，跨域集成放 `server/tests/integration/`，编译二进制真机回归放 `server/tests/live/`；禁止建立跨模块大杂烩测试文件或重复堆叠等价用例。
2. **虚拟时钟与零固定 `time.Sleep`**：Go 定时器、心跳、租约过期与重试退避测试统一采用 Go 1.25 `testing/synctest` 虚拟时钟或确定性同步原语，消除脆弱的睡眠等待。
3. **动态回环端口与双环境变量隔离**：所有测试服务一律监听 `127.0.0.1:0`；凡使用 `t.TempDir()` 模拟用户主目录的测试，必须同时设置 `t.Setenv("HOME", tmp)` 与 `t.Setenv("USERPROFILE", tmp)` 保证 macOS / Linux / Windows 三端行为一致。
4. **Vitest `node` 与 `jsdom` 双池物理分流**：无 DOM 依赖的纯逻辑 TypeScript 测试统一命名为 `.test.ts` 运行于 `node` 池，仅 React 组件渲染测试使用 `.test.tsx` 运行于 `jsdom` 池，严禁编写上千次笛卡尔积渲染循环。
5. **Storybook 零重复明暗变体**：`verify-storybook.mjs` 自动对每份 Story 切换亮色与暗色做双态断言，禁止手工编写 `*Light` / `*Dark` 重复 Story；删除组件时同步删除关联 Story。

### 5.2 关键工程取舍

1. **纯 Go AST 自研 `cmd/archcheck` 22 条门禁，对比仅靠人工 Code Review 或通用 Linter**：
   - **备选路线**：把「Handler 必须调 `pack.Bind`」「前后端 35 个错误码必须双语对齐」「`openapi.json` 禁含 `/internal/`」写在团队 Wiki 里靠评审员肉眼盯防。
   - **当前取舍**：文档约定在多车道并行开发下必然腐烂。用几百行标准库 `go/ast` 写成秒级完成的 `cmd/archcheck` 并在每次提交与 CI 零豁免阻断，彻底消除了漏绑校验器、私造错误码和技能手册失步，代价是新增领域错误码或调整 `skills-src` 时必须同步跑完生成脚本。
2. **纯 Go WASM SQLite（`CGO_ENABLED=0`），对比 CGO `mattn/go-sqlite3`**：
   - **备选路线**：使用基于 CGO 的 C 语言 SQLite 绑定以换取略高的单线程微基准吞吐。
   - **当前取舍**：CGO 会让 macOS / Linux / Windows 交叉编译、Docker 最小静态构建与 Electron 多架构随包分发陷入复杂的 C 工具链与动态库兼容泥潭。控制面单写事务均为毫秒级元数据操作，瓶颈在模型网络 IO 而非 SQL 算力，采用 `ncruces/go-sqlite3` 换来了全平台 `CGO_ENABLED=0` 纯静态单二进制交付与完全一致的 SQLite 内核版本。
