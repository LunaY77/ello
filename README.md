# Ello

Ello 是面向软件研发与多 Agent 协作的 AI-Native 工作台，基于 **Go 1.25 + CloudWeGo Hertz** 有状态控制面内核、领域无关的自研 **`server/pkg/agent/`** 运行时工具箱、零服务端依赖的独立 **`ello` CLI** 以及 **Electron 40 + React 19** 桌面与 Web 薄投影构建。系统支持三层变焦多 Bot 协作工作台（所有 Bot 画布 ↔ 单 Bot 三页签概览 ↔ 单会话 1–4 格二叉树分屏）、全局唯一「一叠（Deck）」与会话内决策卡、实时委派胶囊与单流分屏围观、四引擎统一调度（Native / Claude / Codex / Antigravity）、三层权限与内联审批、真 PTY 终端、内置浏览器同屏自动化与冻结帧平滑遮挡、设置 `12+1` 内嵌用量与多供应商额度监控、跨主机无状态执行节点以及飞书 / QQ / GitHub 外部连接器。

## 核心运行形态

- **有状态控制面守护进程（`ello-server`）**：默认使用 `~/.ello` 数据目录并监听单一控制面地址 `http://127.0.0.1:18421`（启动就绪后原子发布 `~/.ello/run/server.json`），提供统一 `/v1/*` HTTP REST（269 个操作 / 0 条 `/internal/` 路径）、Global Delta SSE（含 `run.activity`、`workbench.command` 与 `ui.navigate`）、Per-Session SSE、真 PTY 与宿主桥接 WebSocket、44 张 SQLite 控制表 + JSONL v4 会话日志双存储，以及 `db migrate`、`devices`、`telemetry export` 等本地运维子命令（详见 [控制面与服务架构](docs/backend/control-plane.md)）。
- **独立命令行工具（`ello`）**：`cli/` 独立 Go 模块编译的 AX-First 轻量客户端二进制（零 `server/` 依赖、默认紧凑单行确定性 JSON、16 KiB 硬截断与 7 档语义退出码），内置 **24 个命令组 / 108 条可执行子命令**、离线 `openapi.json.gz` 契约自省（`ello schema` / `ello api --jq`）、实时 `StreamSSE` 订阅与内嵌按需技能手册（`ello skills list|get|install|update`，支持 300ms 非阻塞能力门控），统一通过 `/v1/*` 面向人类终端与运行中 Agent（详见 [AX-First CLI 与自包含技能分发架构](docs/backend/cli-ax-and-skills-architecture.md) 与 [`skills/ello/SKILL.md`](skills/ello/SKILL.md)）。
- **无状态跨主机执行节点（`ello-node`）**：零 SQLite / Hertz / `biz/dal` 依赖的独立二进制，通过 `ello://pair` 安全配对后建立反向 `WS /v1/hosts/bridge` 长连接，在远端主机受控执行终端、文件监听与子进程任务。
- **Electron 40 桌面端与 Web 控制台（`client/`）**：由 `@ello/desktop-contract`、`@ello/desktop-electron`（`extraResources` 仅内置 `ello-server` 与 `ello`，自动发现 `run/server.json` 或拉起内置 `ello-server`，支持 macOS `44px` 无框红绿灯校准与 `WebContentsView` 冻结帧捕获）与 `@ello/app`（React 19 + React Compiler 1.0）三包组成（详见 [`client/README.md`](client/README.md)）。

## 桌面工作台核心体验与快捷键总览

Ello 桌面壳层采用 `--floor` 环境底板（支持按当前 Bot 头像主色相呈现极克制 OKLCH 微光）+ 圆角 `--paper` 主工作纸面，搭配推开式侧栏（`72px` 收起 ↔ `272px` 展开）、`44px` 无框 `>` 面包屑顶栏、左下角多供应商额度入口、全局唯一「一叠（Deck）」以及全页 `12+1` 设置与用量分析中心。

| 分类 | macOS | Windows / Linux | 作用 |
| :--- | :--- | :--- | :--- |
| **三层变焦与导航** | `⌘↑` / `⌘↓` | `Alt+↑` / `Alt+↓` | 在单会话 ↔ 单 Bot 概览 ↔ 所有 Bot 画布之间逐级上下变焦 |
| | `⌘⇧H` / `⌘⇧L` | `Ctrl+Shift+H` / `Ctrl+Shift+L` | 直达所有 Bot 画布（`/`）或当前 Bot 概览（`/b/:botId`） |
| | `⌘[` / `⌘]` | `Alt+←` / `Alt+→` | 应用内后退 / 前进（全局一叠开启时返回键优先关闭一叠） |
| | `⌘B` / `⌘K` | `Ctrl+B` / `Ctrl+K` | 收起或展开推开式侧栏 / 打开全局命令面板与搜索 |
| | `⌘1–9` | `Ctrl+1–9` | 切换侧栏第 1–9 个 Bot 工作区 |
| **会话与分屏工作台** | `⌘N`（桌面）/ `⌘⇧O` | `Ctrl+N` / `Ctrl+Shift+O` | 新建会话 |
| | `⌘\` / `⌘J` | `Ctrl+\` / `Ctrl+J` | 开启或收起分屏 / 打开或收起工作区终端 |
| | `⌘T` / `⌘W` | `Ctrl+T` / `Ctrl+W` | 新建子会话标签 / 关闭当前焦点分屏标签 |
| | `⌃1–9` | `Alt+1–9` | 切换当前分屏第 1–9 个标签页 |
| | `Alt+Shift+D` | `Alt+Shift+D` | 展开或收起底部实时委派胶囊清单 |
| **待办、用量与控制** | `⌘⇧U` / `⌘U` | `Ctrl+Shift+U` / `Ctrl+U` | 急跳 Mission Control 待拍板事项 / 打开设置内嵌用量分析（`/settings/usage`） |
| | `⌘,` / `⌘/` | `Ctrl+,` / `Ctrl+/` | 打开全页设置（桌面） / 快捷键一览 |
| | `⌘=` / `⌘-` / `⌘0` | `Ctrl+=` / `Ctrl+-` / `Ctrl+0` | 桌面界面字号放大 / 缩小 / 复位 |
| | `F6` / `⇧F6` | `F6` / `Shift+F6` | 跨页面区域循环切换键盘焦点 |

## 仓库目录

```text
ello/
├── go.work         # Go 1.25 顶层工作区，统一编排 ./server 与 ./cli
├── idl/            # 顶层 Protobuf 契约：public/（11 份统一 /v1/* 控制面契约）
├── server/         # 控制面与执行节点：cmd/{ello-server,ello-node,idlgen,gen,archcheck}、biz/、pkg/agent/、script/、tests/
├── cli/            # 独立 CLI 模块（零 server/ 依赖）：cmd/ello、tools/skillgen、internal/{api,clictx,commands/{collab,workbench,automation,system},output,schemadata,skillsdata,transport}
├── client/         # 前端 pnpm workspace：@ello/desktop-contract、@ello/desktop-electron、@ello/app
├── skills-src/     # 唯一手写技能真源（存根共享块、主指南、排障指南与 7 篇按需主题参考册）
├── skills/         # 由 skillgen 生成的极简官方技能存根（ello 与 ello-help，与 server/.../bundled/ 字节同步）
├── resources/      # 只增不减官方技能发布指纹清单（resources/skills/released-digests.json）
├── integrations/   # 外围集成（如 Magpie 本地模型网关插件）
├── deploy/         # Docker（含本地 Langfuse v4 Compose）、macOS launchd 与 Linux systemd 部署模板
├── scripts/        # 编译版 Go 全栈冒烟、Electron 40 冒烟、真模型实测与 worktree 辅助脚本
├── docs/           # 33 篇横纵双轨文档（纵向 docs/product/01..13 + 横向 19 篇基础设施）与 openapi.json
├── DESIGN.md       # 桌面端底板纸面视觉规范、Light/Dark 语义 Token、动效曲线与静态门禁
├── AGENTS.md       # 全仓架构边界、编码纪律与三层真机验证门禁
└── Makefile        # 顶层统一编排 Go、Client 与 Magpie 构建及检查任务
```

## 环境要求

- **Go 1.25+**（`go.work` 声明 `go 1.25.7`）、`golangci-lint` 2.x、`protoc`、`hz`（修改 `idl/` 时使用）
- **Node.js >= 22.18**（推荐 Node 24 LTS）与 **pnpm 10**（`client/`）
- 运行真实大模型或外部引擎时：配置对应 Provider API Key（OpenAI / Anthropic / Gemini）或本机安装登录 `claude`、`codex`、`agy` CLI（详见 [本地快速上手与排障](docs/guides/getting-started-and-troubleshooting.md)）

## 快速安装与升级

支持通过一键脚本、原地 `ello upgrade` 或多架构 Docker 镜像快速安装与更新（全程强制校验 `SHA256SUMS.txt`，完整产物矩阵与签名说明见 [跨平台双二进制打包与持续发行指南](docs/operations/packaging-and-release.md)）：

```bash
# macOS / Linux：安装 ello 与 ello-server 至 ~/.local/bin（加 --pre 取最新 Nightly，macOS 加 --with-desktop 同步安装 /Applications/Ello.app）
curl -fsSL https://raw.githubusercontent.com/LunaY77/ello/master/scripts/install.sh | sh

# 原地检查或升级 CLI（加 --all 在服务停止时同步更新同目录 ello-server）
ello upgrade --check
ello upgrade
```

```powershell
# Windows PowerShell（用户态免管理员安装至 %LOCALAPPDATA%\Ello\bin 并写入用户 PATH）
irm https://raw.githubusercontent.com/LunaY77/ello/master/scripts/install.ps1 | iex
```

```bash
# Docker 多架构容器（linux/amd64, linux/arm64）
docker run -d --name ello-server -p 127.0.0.1:18421:18421 -v ello-data:/data ghcr.io/lunay77/ello:latest
```

## 本地源码开发

```bash
# 1. 编译 Go 二进制（CGO_ENABLED=0，禁用 UPX）并安装前端依赖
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
| :--- | :--- |
| `make check` | 全仓离线静态与单测门禁（`go-check` + `client-check` + `magpie-check`） |
| `make build` | 执行 `bash server/script/build.sh` 编译 `ello-server`、`ello`、`ello-node` 三二进制 |
| `make openapi` | 执行 `bash server/script/gen_idl.sh` 生成 Go DI 路由/DTO、`docs/openapi.json` 与 `cli/internal/api` |
| `make storybook-check` | 构建 Storybook 10 并自动巡检全部 85 份 Story 在 Light/Dark 双主题下的渲染与 `axe-core` 无障碍合规 |
| `./scripts/run-smoke.sh` | 动态端口 + 临时 `ELLO_HOME` 运行对接编译版 Go `ello-server` + 本地 `MockOpenAIServer` 的全量 Playwright E2E（10 份套件，零模型费用） |
| `make app-go-e2e` | 等价于 `./scripts/run-smoke.sh`（编译版 Go `ello-server` 全栈 Playwright E2E） |
| `./scripts/run-electron-smoke.sh` | 打包态 Electron 40 + 编译版 `ello-server` 真实桌面冒烟测试 |

完整命令清单（含 `bash server/script/check_arch.sh` 与本地 Langfuse v4）见 [工程基础](docs/architecture/engineering.md) 与 [研发流程与三层验证 SOP](docs/sop/development-and-qa.md)。

## 文档导航

- [**全仓文档总导航（`docs/README.md`）**](docs/README.md)：**纵向 `docs/product/01..13` 全栈业务模块规范 + 横向 21 篇技术基础设施**双轨地图与速查表。
- [跨平台双二进制打包与持续发行指南](docs/operations/packaging-and-release.md)：5 架构 `ello-server` + `ello` 归档、Electron 40 安装包、一键安装与 `ello upgrade` 以及 GitHub Actions `release.yml` 双通道 CD。
- [AX-First CLI 与自包含技能分发架构](docs/backend/cli-ax-and-skills-architecture.md)：7 项 AX 硬契约、`ello schema` / `ello api --jq`、`StreamSSE`、`skills-src` → `skillgen` → `ello skills` 能力门控与 6 条防漂移门禁。
- [本地快速上手、服务发现与排障指南](docs/guides/getting-started-and-troubleshooting.md)：环境准备、`run/server.json` 服务发现、四引擎配置与高频故障排查。
- [系统总览与宏观架构](docs/architecture/overview.md)：三二进制进程拓扑、44 张 SQLite 控制表 + JSONL v4 双存储分工与容灾恢复。
- [前端与桌面端架构总览](docs/frontend/client-architecture.md) · [Electron 40 桌面端实现](docs/frontend/desktop-electron.md) · [前端数据流与实时同步](docs/frontend/data-flow-and-realtime-sync.md)：三层变焦路由、7 个扁平 Store、14 个 Feature 出口、冻结帧 IPC 与双通道实时同步。
- [Go 后端与 CLI 工程规范](server/AGENTS.md) · [Client 开发规范](client/AGENTS.md)：跨端分层红线、4 项静态 UI 守卫与状态边界。
- [桌面端设计规范（`DESIGN.md`）](DESIGN.md)：底板纸面层次、Light/Dark 语义 Token、6 条视觉硬禁令、四档响应宽度与动效曲线。
- [全仓开发约束（`AGENTS.md`）](AGENTS.md)：架构北极星、提交规范与 L1/L2/L3 三层真机验证标准。
