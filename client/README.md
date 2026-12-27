# Ello Client（`client/`）

`client/` 是 Ello 前端与 Electron 40 桌面工作台的 pnpm workspace，共包含三个职责正交的内部包：

- **`@ello/desktop-contract`**（`packages/desktop-contract`）：主进程与渲染层共享的零运行时开销 IPC 契约（**34 条 `DesktopInvokeMap`** 请求通道 + **10 条 `DesktopEventMap`** 事件通道、载荷类型与缩放边界常数，ESM + CJS 双格式构建）；
- **`@ello/desktop-electron`**（`packages/desktop-electron`）：Electron `40.10.6` 桌面主进程壳层，负责 `$ELLO_HOME/run/server.json` 服务发现与内置 `ello-server` 登录 Shell 托管自启、macOS `44px` 顶栏与 `54px` 红绿灯留白 `6px` 校准、双 Preload 零外链沙箱（`dist/preload-entry.cjs`）与全通道 `senderFrame === mainFrame` 硬校验、`DesktopTokenStore` 6 元组缓存与 `safeStorage` 钥匙串隔离、`DesktopApiProxy` `Uint8Array` 零 Base64 直传、`WebContentsViewPool` 6-LRU 网页预览板（含 `250ms` JPEG 85 冻结帧避让与 `allowedLocalRoot` 双层本地 `.html` 围栏）及 `ElectronDebuggerLease` CDP `1.3` 租约；
- **`@ello/app`**（`packages/app`）：基于 React `19.3.0` + React Compiler `1.0.0` + Vite `8.3.5` + Tailwind CSS `4.3.3` 的统一桌面与 Web 薄投影控制台（涵盖 14 个业务 Feature 包、8 条注册路由、每主机独立 `QueryClient` 与 14 个 Zustand Store）。

相关设计文档：
- **前端与桌面架构**：[前端架构总览](../docs/frontend/client-architecture.md) · [前端数据流与实时同步](../docs/frontend/data-flow-and-realtime-sync.md) · [Electron 40 桌面端实现](../docs/frontend/desktop-electron.md)
- **全栈特性与视觉系统**：[全仓特性方案 `docs/features/01..13`](../docs/README.md) · [前端视觉设计规范 `DESIGN.md`](../DESIGN.md) · [Client 开发规范 `client/AGENTS.md`](AGENTS.md) · [前端测试与排障手册](../docs/sop/frontend-testing-and-debugging.md)

---

## 1. 常用开发与质量门禁命令

```bash
# 日常开发（在 client/ 目录下执行）
pnpm install
pnpm desktop:dev                         # 一键启动 Electron 40 桌面端 + Vite（自动复用或拉起本机 ello-server :18421）
pnpm --filter @ello/app dev              # 启动纯 Web 开发服务器（http://127.0.0.1:5173）
pnpm --filter @ello/app storybook        # 启动本地组件沙盒 Storybook 10（http://127.0.0.1:6006）
pnpm --filter @ello/app gen:api          # 从 ../docs/openapi.json 重新生成 src/lib/api/schema.d.ts
```

在仓库根目录执行的四层验证命令：

- **`make client-check`**：三包 TypeScript 类型校验 + ESLint（`--max-warnings 0`）+ Prettier + Vitest `node`/`jsdom` 双池 **179 份**单测（含 **6 项自动化 UI 静态守卫**与 88 组对比度断言）+ 生产构建。
- **`make storybook-check`**：构建 Storybook 10 并以 6 路并发无头 Chromium 自动巡检全仓全部 **81 份 `*.stories.tsx`** 在 Light/Dark 双主题下的渲染与 `axe-core` 无障碍合规（`0 pageerror`、`0 console.error`、`0 axe-core` 违规）。
- **`make app-go-e2e`**（或 `./scripts/run-smoke.sh`）：在隔离临时 `ELLO_HOME` 与动态空闲端口下，运行对接真实编译版 Go `ello-server` + 本地 `MockOpenAIServer` 的 **10 份** Playwright Web E2E 套件（零外部模型费用）。
- **`./scripts/run-electron-smoke.sh`**：在打包态生产产物（`file://.../app/dist/index.html`，零 Vite DevServer）与非 `18421` 动态端口上验证 Electron 40 真实窗口启动、沙箱代理与本地 HTML 围栏。

---

## 2. 桌面连接与多 Worktree 并行隔离速查

- **服务发现与随包二进制暂存**：桌面端默认读取 `~/.ello/run/server.json` 复用存活的 `ello-server`（默认 `http://127.0.0.1:18421`）并安全读取 `~/.ello/api.token`；若未运行则托管拉起内置二进制。首次从新工作树启动 `pnpm desktop:dev` 前，请先在仓库根目录执行 `bash server/script/build.sh --stage-electron`（仅暂存 `ello-server` 与 `ello`）。
- **多实例端口与数据隔离**：`vite.config.ts` 启用 `strictPort: true`，多 Worktree 同机并开时通过 `ELLO_HOME=<临时目录> ELLO_DEV_APP_PORT=5199 ELLO_DESKTOP_DISABLE_SINGLE_INSTANCE=1 ELLO_DESKTOP_DISABLE_TRAY=1 pnpm --dir client desktop:dev` 彻底隔离。
- **`ELECTRON_RUN_AS_NODE` 排查**：`pnpm desktop:dev` 会自动清除父终端继承的 `ELECTRON_RUN_AS_NODE`；若在 IDE 内置终端直接调用 Electron 可执行文件遇到 `app is undefined`，请先执行 `unset ELECTRON_RUN_AS_NODE`。
