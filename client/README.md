# Ello Client

> **Agent 速查卡**
> - **包构成**：`@ello/app`（React 19 Web/渲染层）与 `@ello/desktop-electron`（Electron 40 桌面端壳 Desktop）。
> - **通信协议**：仅通过 Ello 服务端 `/v1/*` REST、Global Delta SSE（`GET /v1/events/stream` + 兜底 `/v1/events/changes`）、单会话 SSE 与终端/浏览器 WS 交互。
> - **离线开发**：`pnpm --filter @ello/app fake-backend` 启动本地假后端，无需真实模型或服务端。
> - **离线门禁**：根目录 `make client-check`、`make storybook-check`、`./scripts/run-smoke.sh`。
> - **关联文档**：[Client 开发规范](AGENTS.md)、[前端架构](../docs/frontend/client-architecture.md)、[DESIGN.md](../DESIGN.md)。

Ello 前端与桌面端的 pnpm workspace，包含两个包：

- **`@ello/app`**：React 19 + Vite 8 + Tailwind CSS 4 + TanStack Query + Zustand 构建的单页控制台，同时服务 Web 端与桌面端渲染层。
- **`@ello/desktop-electron`**：**桌面端壳（Desktop）**，基于 Electron 40，提供原生窗口管理、内置 `WebContentsView` 浏览器、受控 Token/HTTP/SSE 代理、本机 `$ELLO_HOME/run/api.token` 读取与 CDP 代理。

客户端只经 **Ello 服务端（`ello serve`）** 的 HTTP/SSE/WS 接口读写状态，不直接访问控制面数据库或会话文件（详见 [前端架构](../docs/frontend/client-architecture.md) 与 [DESIGN.md](../DESIGN.md)）。开发规范见 [AGENTS.md](AGENTS.md)。

## 常用命令

```bash
pnpm install
pnpm typecheck
pnpm lint                                # ESLint 与 Prettier 检查
pnpm test                                # Vitest 单元测试
pnpm --filter @ello/app dev              # Web 版开发服务器（http://127.0.0.1:5173）
pnpm --filter @ello/app build            # Web 版生产产物（packages/app/dist/）
pnpm --filter @ello/app storybook        # 启动组件 Storybook（http://127.0.0.1:6006）
pnpm --filter @ello/app gen:api          # 从 docs/openapi.json 重新生成强类型 API 定义
pnpm desktop:dev                         # 一键启动桌面端壳（Desktop）+ Vite 开发服务器
pnpm desktop:dev:mock                    # 一键启动桌面端壳（Desktop）+ Vite + 本地假后端（token: dev-token）
```

仓库根目录提供的聚合命令：

- `make client-check`：执行类型检查、ESLint、Prettier、Vitest，以及 `@ello/desktop-electron` 和 `@ello/app` 生产构建。
- `make storybook-check`：构建 Storybook 并自动巡检全部 Story 的亮/暗双主题渲染与无障碍合规。
- `make app-smoke`（或 `./scripts/run-smoke.sh`）：Playwright 对接本地假后端（`fake-backend`）的离线冒烟测试。
- `make app-live`：在临时 `ELLO_HOME` 下启动真实 Ello 服务端与真实模型的全栈 E2E。
- `make app-desktop`：构建桌面端壳主进程与前端渲染层产物。

## 使用本地假后端开发

无需启动 Ello 服务端或消耗模型额度，直接对接 **本地假后端（`fake-backend`）**：

```bash
pnpm --filter @ello/app fake-backend     # 本地假后端，http://127.0.0.1:8765，token: dev-token
pnpm --filter @ello/app dev
```

打开 <http://127.0.0.1:5173>，地址使用默认 `http://127.0.0.1:8765`，Token 填 `dev-token`。本地假后端内置样例 Bot、群聊、会话、工具调用、工作项与审批数据，并支持 Global Delta SSE（`GET /v1/events/stream`）与兜底增量接口（`GET /v1/events/changes`）；数据仅保存在内存中，进程退出即清空。

| 环境变量 | 默认值 | 作用 |
| --- | --- | --- |
| `FAKE_BACKEND_PORT` | `8765` | 监听端口（仅绑定 `127.0.0.1`） |
| `FAKE_BACKEND_TOKEN` | `dev-token` | Bearer Token；自定义值启动时不回显 |
| `FAKE_BACKEND_STEP_MS` | `1200` | 模拟运行每步的时间间隔（毫秒） |
| `FAKE_BACKEND_CORS_ORIGINS` | 空 | 逗号分隔，在默认本地来源（`5173`）之外额外放行的来源 |

> 注意：`8765` 也是 Ello 服务端的默认端口，两者同时运行时请通过 `FAKE_BACKEND_PORT` 指定其他端口。

## 连接 Ello 服务端

- **桌面端壳（Desktop）**：本地已启动 `ello serve` 时，直接点击“使用本机 Ello”即可通过 Electron 主进程安全读取 `$ELLO_HOME/run/api.token` 完成连接。
- **Web 版或连接远端服务端**：手动填写服务地址与 `uv run ello token` 输出的 Token；远端地址必须使用 `https://`。

## 真实服务端全栈 E2E（`make app-live`）

`make app-live` 会在 `packages/app/e2e/.artifacts/live-home/` 下创建临时 `ELLO_HOME`，自动拉起真实 `ello serve`（默认端口 `18798`）与 Vite（默认端口 `4198`），使用 Playwright 跑完主路径后清理临时进程与目录，不读写 `~/.ello`：

```bash
ELLO_LIVE_API_KEY=<key> make app-live
# 可选环境变量：ELLO_LIVE_BASE_URL、ELLO_LIVE_MODEL、ELLO_LIVE_KEEP=1
# 多 worktree 并行时可用 ELLO_LIVE_APP_PORT、ELLO_LIVE_SHELL_PORT 指定独立端口
```

## 桌面端壳（Desktop）说明

```bash
pnpm --dir client install --frozen-lockfile
pnpm --dir client desktop:dev            # 连接本机 Ello 服务端（http://127.0.0.1:8765）
pnpm --dir client desktop:dev:mock       # 自动拉起本地假后端（token: dev-token）
make app-desktop                         # 编译 Electron 主进程与前端静态产物
```

桌面端壳内置真实 `WebContentsView` 内嵌浏览器、受控 Token/HTTP/SSE 代理（`safeStorage` 加密远端 Token、`$ELLO_HOME/run/api.token` 防符号链接读取）与单实例锁；macOS 上关闭窗口仅隐藏，点击 Dock 或托盘图标重新显示，`⌘Q` 彻底退出。
