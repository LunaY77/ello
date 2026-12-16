# Ello Client

> **Agent 速查卡**
> - **包构成**：`@ello/app`（React 19 Web/渲染层）与 `@ello/desktop-electron`（Electron 40 桌面主进程）。
> - **通信协议**：仅通过编译版 Go `ello-server serve` 的 `/v1/*` REST、Global Delta SSE（`GET /v1/events/stream` + 兜底 `/v1/events/changes`）、单会话 SSE 与真 PTY 终端/宿主桥接 WS 交互（`client/` 无 `node-pty`）。
> - **离线与零费联调**：`pnpm --filter @ello/app fake-backend` 启动内存假后端；根目录 `./scripts/run-fullstack-smoke.sh` 跑零模型费用的真实 Go `ello-server serve` 全栈冒烟。
> - **核心门禁**：根目录 `make client-check`、`make storybook-check`、`./scripts/run-smoke.sh`、`./scripts/run-fullstack-smoke.sh`。
> - **关联文档**：[Client 开发规范](AGENTS.md)、[前端架构总览](../docs/frontend/client-architecture.md)、[工程与测试规范](../docs/architecture/engineering.md)、[测试与真机排障手册](../docs/sop/frontend-testing-and-debugging.md)、[DESIGN.md](../DESIGN.md)。

Ello 前端与桌面端的 pnpm workspace，包含 `@ello/app` 与 `@ello/desktop-electron` 两个私包。完整架构、数据流与桌面端细节请查阅 [前端架构总览](../docs/frontend/client-architecture.md)，工程命令全景见 [工程与测试规范](../docs/architecture/engineering.md) 与 [测试与真机排障手册](../docs/sop/frontend-testing-and-debugging.md)。

## 常用开发与验证命令

```bash
# 在 client/ 下执行
pnpm install
pnpm --filter @ello/app fake-backend     # 本地假后端，http://127.0.0.1:8765，token: dev-token
pnpm --filter @ello/app dev              # Web 开发服务器（http://127.0.0.1:5173）
pnpm --filter @ello/app storybook        # 组件 Storybook（http://127.0.0.1:6006）
pnpm --filter @ello/app gen:api          # 从 docs/openapi.json 重新生成 src/lib/api/schema.d.ts
pnpm desktop:dev                         # 启动 Electron 桌面端 + Vite 开发服（支持 ELLO_DEV_APP_PORT）
pnpm desktop:dev:mock                    # 启动 Electron 桌面端 + Vite + 本地假后端
```

仓库根目录常用门禁（全量命令与隔离参数见 [测试与真机排障手册](../docs/sop/frontend-testing-and-debugging.md)）：

- `make client-check`：typecheck + ESLint + Prettier + Vitest + `@ello/desktop-electron` 与 `@ello/app` 构建。
- `make storybook-check`：构建 Storybook 并自动巡检全量 Story 的 Light/Dark 渲染与 a11y。
- `./scripts/run-smoke.sh`：动态空闲端口跑对接 `fake-backend` 的 Playwright 离线冒烟。
- `./scripts/run-fullstack-smoke.sh`：动态空闲端口 + 临时 `ELLO_HOME` 跑**编译版 Go `ello-server serve` 零模型费用**全栈冒烟。
- `./scripts/run-live.sh app-live`（或 `ELLO_LIVE_API_KEY=<key> make app-live`）：真实模型全栈 E2E。
- `make app-desktop`：构建 Electron 主进程与前端静态产物。

## 本地假后端环境变量

`pnpm --filter @ello/app fake-backend` 在内存中模拟 Bot、群聊、会话、工作项、审批与双通道 SSE（进程退出即清空）：

| 环境变量 | 默认值 | 作用 |
| --- | --- | --- |
| `FAKE_BACKEND_PORT` | `8765` | 监听端口（仅绑定 `127.0.0.1`；真实 Go `ello-server serve` 默认监听 `127.0.0.1:18421`，自定义端口同时运行时需错开） |
| `FAKE_BACKEND_TOKEN` | `dev-token` | Bearer Token；自定义值启动时不回显 |
| `FAKE_BACKEND_STEP_MS` | `400` | 模拟运行每步的时间间隔（毫秒） |
| `FAKE_BACKEND_CHAR_MS` | `25` | 模拟流式逐字输出的时间间隔（毫秒） |
| `FAKE_BACKEND_CORS_ORIGINS` | 空 | 逗号分隔，在默认本地来源（`5173`）之外额外放行的来源 |

## 桌面端快速排障提示

- **端口隔离**：`vite.config.ts` 开启 `strictPort: true`，多 Worktree 并行启动桌面开发时请通过 `ELLO_DEV_APP_PORT=5199 pnpm --dir client desktop:dev` 指定独立端口；需多开桌面实例时可加 `ELLO_DESKTOP_DISABLE_SINGLE_INSTANCE=1`。
- **`ELECTRON_RUN_AS_NODE` 防坑**：`pnpm desktop:dev`（`scripts/dev.mjs`）会自动清除父环境残留的 `ELECTRON_RUN_AS_NODE`；若在 IDE 终端手工直接启动 Electron 二进制遇到异常退出，请先执行 `unset ELECTRON_RUN_AS_NODE`。
- **连接本机或远端服务**：桌面端点击“使用本机 Ello”可由主进程安全读取本机凭据（优先 `$ELLO_HOME/run/api.token`，缺失时回退 Go `ello-server` 默认路径 `$ELLO_HOME/api.token`）；Web 版或远端地址（须 `https://`）手工填写 `ello token` 输出的 Token（默认控制面地址 `http://127.0.0.1:18421`）。更多症状排障见 [测试与真机排障手册](../docs/sop/frontend-testing-and-debugging.md)。
