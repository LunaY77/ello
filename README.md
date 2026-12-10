# Ello

Ello 是面向软件开发与多 Agent 协作的工作台：既可以作为纯 Python Agent 内核嵌入代码，也可以以常驻进程 **Ello 服务端（`ello serve`）** 配合 Web / **桌面端壳（Desktop）** 运行，支持多 Bot 协作、群聊、工作项追踪、多引擎调度（Native / Claude / Codex / Agy）、权限审批与外部渠道接入。

## 使用入口

- **Python 内核嵌入**：直接依赖 `ello-agent`，在进程内创建和运行单会话 Agent（示例见 [python/README.md](python/README.md)）。
- **Ello 服务端（`ello serve`）**：运行 `uv run ello serve` 启动常驻控制面，提供 `/v1/*` HTTP REST、Global Delta SSE、终端/浏览器 WebSocket、多 Bot 调度、审批收件箱与渠道接入（见 [控制面与服务架构](docs/backend/control-plane.md)）。
- **Web 与桌面端壳（Desktop）**：通过 `client/` 下的 `@ello/app` 与 `@ello/desktop-electron` 连接 Ello 服务端或 **本地假后端（`fake-backend`）**（见 [client/README.md](client/README.md)）。

## 仓库目录

```text
ello/
├── python/         # Python uv workspace：ello-agent（内核）与 ello（Ello 服务端与 CLI）
├── client/         # 前端 pnpm workspace：@ello/app（Web/渲染层）与 @ello/desktop-electron（桌面端壳）
├── integrations/   # 外围集成（如 Magpie 模型切换插件）
├── deploy/         # Docker（含本地 Langfuse Compose）、macOS launchd 与 Linux systemd 模板
├── scripts/        # 冒烟测试、全栈 E2E、真实模型测试与 worktree 管理脚本
├── docs/           # 系统架构、内核/后端/前端/运维文档、研发 SOP 与 openapi.json
├── DESIGN.md       # 桌面端视觉、设计 Token、组件交互与验收规范
├── AGENTS.md       # 编码约束、架构边界与提交门禁
└── Makefile        # 顶层统一编排 uv 与 pnpm 命令
```

## 环境要求

- Python 3.12–3.13 与 [uv](https://docs.astral.sh/uv/)
- Node.js >= 22.18 与 pnpm 10（`client/`）
- 调用真实模型时：需准备 `$ELLO_HOME/config.toml`（默认 `~/.ello/config.toml`）中的模型配置与 API Key（见 [配置、错误码与可观测性](docs/operations/config-errors-and-observability.md)）

## 快速开始

```bash
(cd python && uv sync)
pnpm --dir client install
make check
```

启动本地开发环境：

```bash
# 终端 1：启动 Ello 服务端（默认 http://127.0.0.1:8765）
(cd python && uv run ello serve)

# 终端 2：启动 Web 前端（http://127.0.0.1:5173）或桌面端壳
pnpm --dir client --filter @ello/app dev
# 或：pnpm --dir client desktop:dev
```

## 常用命令

| 命令 | 作用 |
| --- | --- |
| `make check` | 全仓离线质量门禁（Python + Client + Magpie） |
| `make openapi` | 导出控制面 OpenAPI 3.1 契约到 `docs/openapi.json` |
| `make storybook-check` | 构建 Storybook 并巡检全部 Story 的亮/暗渲染与无障碍合规 |
| `./scripts/run-smoke.sh` | 对接本地假后端（`fake-backend`）的 Playwright 离线冒烟测试 |
| `./scripts/run-fullstack-smoke.sh` | 零模型费用、对接真实 Ello 服务端的全栈 Playwright 冒烟验收 |

完整命令表（含真模型 `make test-live` / `make app-live`、桌面端构建与本地 Langfuse）见 [工程基础](docs/architecture/engineering.md#4-校验测试与构建命令)；本地环境搭建与常见问题排查见 [上手与排障指南](docs/guides/getting-started-and-troubleshooting.md)。

## 文档导航

- [文档总览与导航](docs/README.md)：按角色与改动类型直达上手指南、架构、内核、后端、前端、运维与 SOP 文档。
- [上手与排障指南](docs/guides/getting-started-and-troubleshooting.md)：本地启动、配置检查与高频报错排查。
- [系统总览与宏观架构](docs/architecture/overview.md)：三层形态、36 表控制库、JSONL v4 会话存储与核心领域关系图。
- [DESIGN.md](DESIGN.md)：桌面端视觉体系、语义 Token、组件交互定稿与自动化视觉门禁。
- [AGENTS.md](AGENTS.md)：仓库架构红线、编码规范与提交验收标准。
