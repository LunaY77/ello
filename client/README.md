# Ello Client（`client/`）

Ello 前端与桌面端的 pnpm workspace，由三个内部包组成：
- **`@ello/desktop-contract`**（`packages/desktop-contract`）：Electron 主进程与渲染层共享的 IPC 通道注册表与强类型契约；
- **`@ello/desktop-electron`**（`packages/desktop-electron`）：Electron 40 桌面主进程（服务发现与内置 `ello-server` 自动拉起、双 Preload 沙箱桥、`safeStorage` 钥匙串与 API 代理、`WebContentsView` 6-LRU 原生视口池、`HostBridgeClient` 同屏自动化、Dock 角标与原生系统通知）；
- **`@ello/app`**（`packages/app`）：基于 React 19 + React Compiler 1.0 + Vite 8 的统一 Web 与桌面渲染层控制台。

架构分层、单向依赖与数据同步机制详见 [前端与桌面端架构总览](../docs/frontend/client-architecture.md) 与 [Client 开发规范](AGENTS.md)；视觉 Token 与动效规范详见 [`DESIGN.md`](../DESIGN.md)；完整联调与排障步骤详见 [前端测试与调试手册](../docs/sop/frontend-testing-and-debugging.md)。

---

## 1. 常用本地开发与构建命令

```bash
# 在 client/ 下执行
pnpm install
pnpm desktop:dev                         # 启动 Electron 40 桌面端 + Vite（自动复用或拉起本机 ello-server :18421）
pnpm desktop:dev:mock                    # 启动 Electron 40 桌面端 + Vite + 本地假后端（默认 :8765）
pnpm --filter @ello/app dev              # 启动纯 Web 开发服务器（http://127.0.0.1:5173）
pnpm --filter @ello/app fake-backend     # 单独启动本地 HTTP 假后端（http://127.0.0.1:8765，token: dev-token）
pnpm --filter @ello/app storybook        # 启动组件 Storybook 10（http://127.0.0.1:6006）
pnpm --filter @ello/app gen:api          # 从 ../docs/openapi.json 重新生成 src/lib/api/schema.d.ts
```

在仓库根目录运行的标准质量门禁：

- `make client-check`：三包 TypeScript 类型检查 + ESLint（`--max-warnings 0`）+ Prettier + Vitest 单测（含 88 组对比度与零硬编码颜色扫描）+ 生产构建。
- `make storybook-check`：构建 Storybook 10 并自动巡检全仓 94 份 Story 在 Light/Dark 双主题下的渲染与 `axe-core` 无障碍合规。
- `./scripts/run-smoke.sh`：动态分配空闲端口运行对接 `fake-backend` 的 Playwright 离线冒烟。
- `make app-go-e2e` / `./scripts/run-fullstack-smoke.sh`：在隔离临时 `ELLO_HOME` 与动态端口下运行对接真实编译版 Go `ello-server` 的全栈 Playwright 回归（零外部模型费用）。
- `./scripts/run-electron-smoke.sh`：验证 Electron 40 桌面端真实启动链路与主进程桥接。
- `ELLO_LIVE_LLM=1 ./scripts/run-live.sh app-live`：真实大模型端到端验收。

---

## 2. 本地假后端环境变量（`fake-backend`）

`pnpm --filter @ello/app fake-backend` 在内存中模拟 Bot、四类会话、工作项与 `Needs you` 提问、内联审批、工作流及双通道 SSE（进程退出即清空，用于快速 UI 调试与离线回归）：

| 环境变量 | 默认值 | 作用说明 |
| --- | --- | --- |
| `FAKE_BACKEND_PORT` | `8765` | 监听端口（仅绑定 `127.0.0.1`，与真实 `ello-server` 默认端口 `18421` 天然错开） |
| `FAKE_BACKEND_TOKEN` | `dev-token` | Bearer 鉴权令牌；自定义非默认值时启动日志不回显明文 |
| `FAKE_BACKEND_STEP_MS` | `400` | 模拟单轮工具步骤推进间隔（毫秒） |
| `FAKE_BACKEND_CHAR_MS` | `25` | 模拟流式增量逐字推送间隔（毫秒） |
| `FAKE_BACKEND_CORS_ORIGINS` | 空 | 逗号分隔，在默认本地开发来源（`5173`）之外额外放行的跨域来源 |

---

## 3. 桌面端连接与多实例隔离速查

- **统一服务发现与自启**：桌面端默认使用 `~/.ello`（可通过 `ELLO_HOME` 覆盖）作为数据目录，启动时优先读取 `$ELLO_HOME/run/server.json` 复用存活的 `ello-server`（默认 `http://127.0.0.1:18421`）并安全读取 `$ELLO_HOME/api.token`；若未运行则自动拉起内置 `ello-server`（首次从源码运行桌面端前，先在仓库根目录执行 `bash server/script/build.sh --stage-electron` 暂存 Go 二进制）。
- **多 Worktree 并行端口隔离**：`vite.config.ts` 开启 `strictPort: true`，多实例并行开发时通过 `ELLO_HOME=<临时目录> ELLO_DEV_APP_PORT=5199 ELLO_DESKTOP_DISABLE_SINGLE_INSTANCE=1 ELLO_DESKTOP_DISABLE_TRAY=1 pnpm desktop:dev` 实现完全隔离。
- **`ELECTRON_RUN_AS_NODE` 提醒**：`pnpm desktop:dev` 会自动剥离父 Shell 残留的 `ELECTRON_RUN_AS_NODE`；若在 IDE 内置终端手工直接调用 Electron 可执行文件遇到 `app is undefined`，请先执行 `unset ELECTRON_RUN_AS_NODE`。
