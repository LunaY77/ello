# Ello

Ello 是面向软件开发与多 Agent 协作的工作台，采用 **Go 1.25 + CloudWeGo Hertz** 控制面、领域无关的 **`server/pkg/agent/`** 运行时工具箱与 **Electron 40 + React 19** 桌面与 Web 控制台构建。系统支持多 Bot 协作、工作项追踪、多引擎调度（Native / Claude / Codex / Agy）、权限审批、内置浏览器自动化、多主机执行节点与外部渠道接入。

## 核心运行形态

- **控制面守护进程（`ello-server`）**：通过 `ello-server serve` 启动常驻控制面，提供 `/v1/*` 公开 HTTP REST（154 条路径 / 201 个操作）、Global Delta SSE、单会话 SSE、终端与浏览器 WebSocket、多 Bot 调度、审批收件箱与渠道接入；同时提供 `db migrate`、`devices`、`telemetry export` 等直连 SQLite 的本地运维子命令（详见 [控制面与服务架构](docs/backend/control-plane.md)）。
- **独立命令行工具（`ello`）**：零服务端代码依赖的纯客户端二进制（`cli/` 模块），内置 48 条可执行子命令，通过回环 HTTP 或 `unix://` UDS 对接控制面及本机 Internal Agent Bridge，供人工与外部 Agent 子进程调用。
- **无状态跨主机执行节点（`ello-node`）**：面向多主机执行场景的独立二进制，零 SQLite / Hertz / `biz/dal` 依赖，通过 HostBridge 协议连接控制面并就近执行终端、文件监听与子进程任务。
- **Web 与桌面端壳（`client/`）**：基于 React 19 + React Compiler 1.0 的 `@ello/app` 渲染层与 Electron 40 桌面端壳 `@ello/desktop-electron`（`extraResources` 仅打包 `ello-server` 与 `ello`），支持连接真实 `ello-server` 或本地假后端 `fake-backend`（详见 [client/README.md](client/README.md)）。

## 仓库目录

```text
ello/
├── go.work         # Go 1.25 顶层工作区，统一编排 ./server 与 ./cli
├── idl/            # 顶层 Protobuf 契约：public/（公开控制面）与 internal/（本机内部桥接）
├── server/         # 控制面与执行节点模块：cmd/{ello-server,ello-node,idlgen,gen,archcheck}、biz/、pkg/agent/、script/、tests/integration/
├── cli/            # 独立 CLI 模块（零 server/ 依赖）：cmd/ello、internal/{api,commands,output,transport}
├── client/         # 前端 pnpm workspace：@ello/app、@ello/desktop-contract、@ello/desktop-electron
├── integrations/   # 外围集成（如 Magpie 模型切换插件）
├── deploy/         # Docker（含本地 Langfuse v4 Compose）、macOS launchd 与 Linux systemd 模板
├── scripts/        # 离线冒烟、真后端全栈冒烟、真模型 E2E 与 worktree 管理脚本
├── docs/           # 系统架构、内核/后端/前端/运维文档、研发 SOP 与权威契约 openapi.json
├── DESIGN.md       # 桌面端视觉、语义 Token、组件交互与验收规范
├── AGENTS.md       # 全仓编码约束、架构边界与提交门禁
└── Makefile        # 顶层统一编排 Go、Client 与 Magpie 校验与构建命令
```

## 环境要求

- **Go 1.25+**（`go.work` 声明 `go 1.25.7`）、`golangci-lint` v2、`protoc`、`hz`（修改 `idl/` 时需要）
- **Node.js >= 22.18**（推荐 Node 24 LTS）与 **pnpm 10**（`client/`）
- 调用真实大模型时：准备模型配置文件与对应 Provider API Key（支持 OpenAI、Anthropic、Google Gemini，见 [配置、错误码与可观测性](docs/operations/config-errors-and-observability.md)）

## 快速开始

```bash
# 1. 编译三二进制（ello-server、ello、ello-node，CGO_ENABLED=0，禁用 UPX）
make build

# 2. 安装前端依赖并运行全仓离线质量门禁
pnpm --dir client install
make check
```

启动本地开发环境：

```bash
# 终端 1：启动 Go 控制面服务（默认监听 http://127.0.0.1:18421）
(cd server && go run ./cmd/ello-server serve --config conf/dev.yaml)

# 终端 2：启动 Web 前端（http://127.0.0.1:5173）或桌面端壳
pnpm --dir client --filter @ello/app dev
# 或启动 Electron 40 桌面端：
pnpm --dir client desktop:dev
```

## 常用命令

| 命令 | 作用 |
| --- | --- |
| `make check` | 全仓离线质量门禁（`go-check` + `client-check` + `magpie-check`） |
| `make build` | 执行 `bash server/script/build.sh` 编译 `ello-server`、`ello`、`ello-node` 三二进制 |
| `make openapi` | 执行 `bash server/script/gen_idl.sh` 生成 Go 路由/DTO、`docs/openapi.json` 与 `cli/internal/api` |
| `make storybook-check` | 构建 Storybook 10 并巡检全部 93 份 Story 的亮/暗主题渲染与无障碍合规 |
| `make app-go-e2e` | 对接编译版 Go `ello-server` 的全栈 Playwright E2E（`playwright.go-server.config.ts`，零外部模型费用） |
| `./scripts/run-smoke.sh` | 对接本地假后端（`fake-backend`）的 Playwright 离线冒烟测试 |
| `./scripts/run-fullstack-smoke.sh` | 临时 `ELLO_HOME` + 动态端口、对接真实 Go `ello-server` 的全栈 Playwright 冒烟验收 |

完整命令表（含架构门禁 `bash server/script/check_arch.sh`、真模型 `make app-live`、桌面端构建与本地 Langfuse v4）见 [工程基础](docs/architecture/engineering.md#4-校验测试与构建命令)；本地环境搭建与常见问题排查见 [上手与排障指南](docs/guides/getting-started-and-troubleshooting.md)。

## 文档导航

- [文档总览与导航](docs/README.md)：按角色与改动类型直达上手指南、架构、内核、后端、前端、运维与 SOP 文档。
- [上手与排障指南](docs/guides/getting-started-and-troubleshooting.md)：本地启动、配置检查与高频报错排查。
- [系统总览与宏观架构](docs/architecture/overview.md)：三二进制形态、43 表 SQLite 控制库、JSONL v4 会话存储与核心领域关系图。
- [Go 后端与 CLI 工程规范](server/AGENTS.md)：多模块隔离、Hertz/GORM 规范与 `archcheck` 机械门禁。
- [DESIGN.md](DESIGN.md)：桌面端视觉体系、语义 Token、组件交互定稿与自动化视觉门禁。
- [AGENTS.md](AGENTS.md)：全仓架构红线、编码规范与提交验收标准。
