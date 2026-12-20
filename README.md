# Ello

Ello 是面向软件研发与多 Agent 协作的 AI-Native 工作台，基于 **Go 1.25 + CloudWeGo Hertz** 有状态控制面内核、领域无关的自研 **`server/pkg/agent/`** 运行时工具箱、零服务端依赖的独立 **`ello` CLI** 以及 **Electron 40 + React 19** 桌面与 Web 薄投影构建。系统支持多 Bot 自治协作、工作项与 `Needs you` 拍板追踪、四引擎统一调度（Native / Claude / Codex / Antigravity）、三层权限与内联审批、分屏工作台与真 PTY 终端、内置浏览器同屏自动化、跨主机无状态执行节点与飞书/GitHub 外部连接器。

## 核心运行形态

- **有状态控制面守护进程（`ello-server`）**：默认使用 `~/.ello` 数据目录并监听 `http://127.0.0.1:18421`（启动就绪后自动发布 `~/.ello/run/server.json`），提供 `/v1/*` 公开 HTTP REST（158 条路径 / 207 个操作）、Global Delta SSE、Per-Session SSE、真 PTY 与宿主桥接 WebSocket、44 张 SQLite 控制表 + JSONL v4 会话日志双存储，以及 `db migrate`、`devices`、`telemetry export` 等本地运维子命令（详见 [控制面与服务架构](docs/backend/control-plane.md)）。
- **独立命令行工具（`ello`）**：`cli/` 独立 Go 模块编译的轻量客户端二进制（零 `server/` 依赖、默认 `--json`、非 TTY 洁净输出），内置 **54 条可执行子命令**，通过回环 HTTP、HTTPS 或 `unix://` UDS 对接公开控制面与本机 Internal Agent Bridge（42 条内部路由），供人类开发者与运行中的 Agent 直接调用（详见 [`skills/ello/SKILL.md`](skills/ello/SKILL.md)）。
- **无状态跨主机执行节点（`ello-node`）**：零 SQLite / Hertz / `biz/dal` 依赖的独立二进制，通过 `ello://pair` 安全配对后建立反向 `WS /v1/hosts/bridge` 长连接，在远端主机受控执行终端、文件监听与子进程任务。
- **Electron 40 桌面端与 Web 控制台（`client/`）**：由 `@ello/desktop-contract`、`@ello/desktop-electron`（`extraResources` 仅内置 `ello-server` 与 `ello`，启动自动探测 `run/server.json` 或拉起内置 `ello-server`）与 `@ello/app`（React 19 + React Compiler 1.0）三包组成（详见 [`client/README.md`](client/README.md)）。

## 仓库目录

```text
ello/
├── go.work         # Go 1.25 顶层工作区，统一编排 ./server 与 ./cli
├── idl/            # 顶层 Protobuf 契约：public/（公开控制面 /v1/*）与 internal/（本机桥接 /internal/v1/*）
├── server/         # 控制面与执行节点：cmd/{ello-server,ello-node,idlgen,gen,archcheck}、biz/、pkg/agent/、script/、tests/
├── cli/            # 独立 CLI 模块（零 server/ 依赖）：cmd/ello、internal/{api,commands,output,transport}
├── client/         # 前端 pnpm workspace：@ello/desktop-contract、@ello/desktop-electron、@ello/app
├── skills/ello/    # 官方 ello CLI 技能参考手册（与 server/.../bundled/ello/ 保持字节级同步）
├── integrations/   # 外围集成（如 Magpie 本地模型网关插件）
├── deploy/         # Docker（含本地 Langfuse v4 Compose）、macOS launchd 与 Linux systemd 部署模板
├── scripts/        # 离线冒烟、编译版 Go 全栈冒烟、Electron 冒烟、真模型 E2E 与 worktree 管理脚本
├── docs/           # 33 篇横纵双轨文档（纵向 docs/product/01..13 + 横向 19 篇基础设施）与 openapi.json
├── DESIGN.md       # 桌面端中性灰阶哲学、Light/Dark 语义 Token、动效曲线与无障碍门禁
├── AGENTS.md       # 全仓架构边界、编码纪律与三层真机验证门禁
└── Makefile        # 顶层统一编排 Go、Client 与 Magpie 构建及检查任务
```

## 环境要求

- **Go 1.25+**（`go.work` 声明 `go 1.25.7`）、`golangci-lint` v2、`protoc`、`hz`（修改 `idl/` 时使用）
- **Node.js >= 22.18**（推荐 Node 24 LTS）与 **pnpm 10**（`client/`）
- 运行真实大模型或外部引擎时：配置对应 Provider API Key（OpenAI / Anthropic / Gemini）或本机安装登录 `claude`、`codex`、`agy` CLI（详见 [本地快速上手与排障](docs/guides/getting-started-and-troubleshooting.md)）

## 快速开始

```bash
# 1. 编译三二进制（ello-server、ello、ello-node；CGO_ENABLED=0，禁用 UPX）并安装前端依赖
make build
pnpm --dir client install

# 2. 运行全仓离线质量门禁
make check
```

启动本地开发环境：

```bash
# 方式 A：一键启动 Electron 40 桌面端（自动探测 ~/.ello/run/server.json 或拉起内置 ello-server :18421）
bash server/script/build.sh --stage-electron
pnpm --dir client desktop:dev

# 方式 B：双终端分别启动 Go 控制面与 Web 开发服务器（http://127.0.0.1:5173）
(cd server && go run ./cmd/ello-server serve --config conf/dev.yaml)
pnpm --dir client --filter @ello/app dev
```

## 常用命令

| 命令 | 作用 |
| --- | --- |
| `make check` | 全仓离线静态与单测门禁（`go-check` + `client-check` + `magpie-check`） |
| `make build` | 执行 `bash server/script/build.sh` 编译 `ello-server`、`ello`、`ello-node` 三二进制 |
| `make openapi` | 执行 `bash server/script/gen_idl.sh` 生成 Go DI 路由/DTO、`docs/openapi.json` 与 `cli/internal/api` |
| `make storybook-check` | 构建 Storybook 10 并巡检全部 94 份 Story 在 Light/Dark 双主题下的渲染与 `axe-core` 无障碍合规 |
| `./scripts/run-smoke.sh` | 动态端口运行对接本地 `fake-backend` 的 Playwright 离线冒烟（9 份套件） |
| `make app-go-e2e` | 临时 `ELLO_HOME` + 动态端口运行对接编译版 Go `ello-server` 的契约 Playwright E2E（零模型费用） |
| `./scripts/run-fullstack-smoke.sh` | 临时 `ELLO_HOME` + 动态端口运行真实 Go `ello-server` 全栈工作台 Playwright 冒烟 |

完整命令清单（含 `bash server/script/check_arch.sh`、`./scripts/run-electron-smoke.sh`、`ELLO_LIVE_LLM=1 ./scripts/run-live.sh app-live` 与本地 Langfuse v4）见 [工程基础](docs/architecture/engineering.md) 与 [研发流程与三层验证 SOP](docs/sop/development-and-qa.md)。

## 文档导航

- [**全仓文档总导航（`docs/README.md`）**](docs/README.md)：**纵向 `docs/product/01..13` 全栈业务模块定稿规范 + 横向 19 篇技术基础设施**双轨地图与速查表。
- [本地快速上手、服务发现与排障指南](docs/guides/getting-started-and-troubleshooting.md)：环境准备、`run/server.json` 服务发现、四引擎配置与高频故障排查。
- [系统总览与宏观架构](docs/architecture/overview.md)：三二进制进程拓扑、44 张 SQLite 控制表 + JSONL v4 双存储分工与容灾恢复。
- [Go 后端与 CLI 工程规范](server/AGENTS.md) · [Client 开发规范](client/AGENTS.md)：跨端分层红线、子包内聚规范与状态边界。
- [桌面端设计规范（`DESIGN.md`）](DESIGN.md)：95% 中性灰阶原则、Light/Dark 语义 Token、5 条视觉硬禁令与 Emil 动效覆盖曲线。
- [全仓开发约束（`AGENTS.md`）](AGENTS.md)：架构北极星、提交规范与 L1/L2/L3 三层真机验证标准。
