# Ello 前端与桌面端架构总览

> **Agent 速查卡**
> - **源码入口**：Web 与桌面渲染层 `client/packages/app/src/`；跨进程契约 `client/packages/desktop-contract/src/`；Electron 40 桌面主进程 `client/packages/desktop-electron/src/`
> - **权威契约**：`idl/public/*.proto` → `make openapi` → [`docs/openapi.json`](../openapi.json) → `pnpm --dir client --filter @ello/app gen:api` → `client/packages/app/src/lib/api/schema.d.ts`
> - **不可违反的边界**：单向依赖 `app → features → components / hooks / lib / store / utils / config`（ESLint `import-x/no-restricted-paths` 拦截）；服务端实体一律归每连接独立 `QueryClient`，Zustand 仅管本地交互与偏好态；Token 绝不进 `localStorage`；`client/` 不引入 `node-pty`（真 PTY 由 Go `ello-server` 托管）；Electron 开启 `sandbox: true` + `contextBridge` 隔离且 `extraResources` 仅内置 `ello-server` + `ello`；组件内严禁硬编码颜色字面量
> - **专题索引**：[Electron 桌面端与原生浏览器](desktop-electron.md) · [数据流、TanStack Query 与实时同步](data-flow-and-realtime-sync.md) · [核心界面模块指南](core-features-guide.md) · [前端测试与调试手册](../sop/frontend-testing-and-debugging.md) · 视觉规范权威文档 [`DESIGN.md`](../../DESIGN.md)
> - **验证命令**：`make client-check`、`make storybook-check`、`./scripts/run-smoke.sh`、`make app-go-e2e`

---

## 1. 工作区构成与整体分层

Ello 客户端位于 `client/` pnpm workspace 下，由三个内部包协同组成：

- **`@ello/app`**（`client/packages/app`）：基于 React 19、React Compiler 1.0（`babel-plugin-react-compiler`）、TypeScript 5.9、Vite 8（`base: './'`）、React Router 8（HashRouter）、Tailwind CSS 4、Radix UI、TipTap 3、Streamdown、`@pierre/diffs` 与 `@xterm/xterm` + `@xterm/addon-webgl` 的单页控制台，同时服务 Web 浏览器与 Electron 桌面端渲染层。
- **`@ello/desktop-contract`**（`client/packages/desktop-contract`）：主进程与渲染层共享的 IPC 通道常量、运行时类型与契约声明。
- **`@ello/desktop-electron`**（`client/packages/desktop-electron`）：基于 **Electron 40** 的桌面端主进程，负责内置 Go 二进制寻址（`ello-server` 与 `ello`）、本机/远端 Token 安全存取、受控 HTTP/SSE 代理、原生 `WebContentsView` 浏览器池、CDP 代理与 HostBridge 客户端。

客户端不持有业务数据库，也不运行本地 `node-pty`；一切会话、Bot、工作项、审批、工作流、真 PTY 终端与浏览器状态均经由 Go `ello-server` 的 `/v1/*` HTTP REST、Global/Session SSE 与 WebSocket 通信。

```mermaid
flowchart TB
  subgraph Renderer["@ello/app 渲染进程（React 19 + React Compiler 1.0 + Vite 8）"]
    Provider["AppProvider 装配栈（ErrorBoundary -> Tooltip -> ThemeEffect -> ConnectionProvider -> ConnectionGate）"]
    Routes["app/routes/*（懒加载 Hash 路由 + w-0 inert 保活）"]
    Features["features/*（13 个业务域）"]
    TQ["TanStack Query v5（每连接独立 QueryClient）"]
    Stores["Zustand 独立模块 Store（connection / stream-buffer / composer-drafts / prefs / overlays / workbench）"]
    ApiLib["lib/api（openapi-fetch + schema.d.ts + watchChanges + SSE 解析）"]
    DesktopLib["lib/desktop（Electron 桥接与代理适配）"]

    Provider --> Routes
    Routes --> Features
    Features --> TQ
    Features --> Stores
    Features --> DesktopLib
    TQ --> ApiLib
    Features --> ApiLib
  end

  subgraph Desktop["@ello/desktop-electron（Electron 40, sandbox: true）"]
    Preload["preload-entry.cjs（contextBridge -> window.elloDesktop）"]
    IPC["desktop-ipc.ts（IPC 通道 / OpenIn / KeepAwake / QuitHold）"]
    Binaries["runtime-binaries.ts（extraResources 仅内置 ello-server + ello）"]
    TokenStore["token-store.ts（api.token 防 TOCTOU + safeStorage）"]
    ApiProxy["api-proxy.ts（HTTP / SSE 受控代理）"]
    WinMgr["window-manager.ts & webcontents-pool.ts（主窗口 + WebContentsView 标签池）"]
    CdpProxy["cdp-proxy.ts（256-bit 令牌本地 CDP 代理）"]
    HostBridge["host-bridge-client.ts（WS /v1/hosts/bridge JSON-RPC 2.0）"]

    Preload --> IPC
    IPC --> TokenStore
    IPC --> ApiProxy
    IPC --> WinMgr
    WinMgr --> CdpProxy
    HostBridge --> WinMgr
    HostBridge --> CdpProxy
  end

  subgraph Server["Go 控制面（ello-server · CloudWeGo Hertz）"]
    HttpApi["REST API（/v1/* 154 路径）"]
    GlobalSse["Global Delta SSE（/v1/events/stream + /v1/events/changes）"]
    SessionSse["Per-Session SSE（/v1/sessions/:sid/stream）"]
    TermWs["真 PTY 终端（WS /v1/terminals/:tid/ws）"]
    BridgeWs["宿主桥接（WS /v1/hosts/bridge）"]
  end

  DesktopLib -->|"IPC 调用"| Preload
  ApiLib -->|"REST / SSE"| HttpApi
  ApiLib --> GlobalSse
  ApiLib --> SessionSse
  Features -->|"xterm.js WebGL + 30s 短票据"| TermWs
  HostBridge --> BridgeWs
  Binaries -.->|"拉起本地受管控制面"| Server
```

### `AppProvider.tsx` 启动装配栈

```text
ErrorBoundary (MainErrorFallback)
  └─ TooltipProvider
       ├─ ThemeEffect（同步主题与根字号）
       ├─ ConnectionProvider（管理 ConnectionSession、QueryClient 与凭据）
       │    └─ ConnectionGate（未连上时展示连接/离线/401 页，连上后渲染路由）
       ├─ Toaster（Sonner 全局提示）
       └─ Announcer（无障碍播报区）
```

---

## 2. 目录结构与单向依赖边界

```text
client/packages/app/src/
├── Main.tsx
├── app/                   入口、AppProvider、AppRouter、routes/*、全局快捷键
├── features/              13 个业务域，对外仅经各自 index.ts 暴露
│   ├── approvals/         审批列表与对话内审批卡片
│   ├── code-review/       代码浏览（大文件虚拟滚动）与 @pierre/diffs 差异批注
│   ├── connection/        ConnectionSession、双通道同步、凭据与状态页
│   ├── connectors/        外部渠道连接器配置、白名单与 ACL
│   ├── home/              冷启动首页与工作区入口
│   ├── mission-control/   任务树与 Needs you 待处理中心
│   ├── notifications/     桌面/Web 系统通知调度
│   ├── session/           对话视图、TipTap Composer、Streamdown 流式渲染
│   ├── sessions/          左侧 Bot/文件夹/会话树、置顶与未读状态
│   ├── settings/          全页设置（外观 / 连接 / 服务状态 / Agent / 模型 / Skills / 通知）
│   ├── usage/             用量统计视图
│   ├── workflows/         工作流与定时任务管理
│   └── workspace-panel/   右侧工作台（代码、浏览器、WebGL 终端、PR、Soul、Fork、产物）
├── components/            跨 feature 复用组件与 ui/（Radix UI 基础组件）
├── hooks/                 通用钩子（含 use-i18n.ts 双语钩子）
├── lib/                   api/、desktop/、i18n/、composer/、theme/、navigation、keymap、notify
├── store/                 扁平 Zustand Store：connection / stream-buffer / composer-drafts / prefs / overlays / workbench
├── utils/  config/        纯工具函数与路由常量
└── testing/               测试装配辅助层（内存 fake-backend、record-builder、RenderWithProviders）
```

- **单向依赖规则**：`app → features → components / hooks / lib / store / utils / config`。feature 间只允许通过对方 `index.ts` 引用，共享层禁止反向导入 `features` 或 `app`，由 ESLint `import-x/no-restricted-paths` 强制拦截。
- **构建与自动记忆化**：`vite.config.ts` 开启 `base: './'`（支持桌面端 `file://` 与任意子路径部署）与 React Compiler 1.0（`@rolldown/plugin-babel` + `reactCompilerPreset()`），并对 React、Router、Radix、Streamdown、Markdown AST、Shiki、`@pierre/diffs` 进行细粒度分包，减少首屏与热更新开销。

---

## 3. 核心规范摘要

- **状态职责分离**：服务端实体全部由 `ConnectionSession` 独占的 `QueryClient`（`staleTime: Infinity`）托管；本地 UI 与草稿分别由 `src/store/` 下 6 个独立 Store 管理，详见 [数据流与实时同步专篇](data-flow-and-realtime-sync.md)。
- **视觉与双语**：亮/暗双主题语义 Token 与交互细则以 [`DESIGN.md`](../../DESIGN.md) 为准；所有新增或修改界面文案均须支持 `中文 / English` 双语切换。
- **质量与测试**：纯逻辑单测使用 `.test.ts`（Node 环境），React 组件单测使用 `.test.tsx`（jsdom），全仓 93 份 Storybook 10 用例由 `verify-storybook` 自动覆盖双主题与 a11y，并配有离线 `fake-backend` 冒烟与真实 Go `ello-server` 全栈 Playwright E2E（详见 [前端测试与调试手册](../sop/frontend-testing-and-debugging.md)）。
