# Ello 前端与桌面端架构总览

> **Agent 速查卡**
> - **源码入口**：Web/桌面渲染层 `client/packages/app/src/`；Electron 桌面主进程 `client/packages/desktop-electron/src/`
> - **权威契约**：[`docs/openapi.json`](../openapi.json) → `pnpm --dir client --filter @ello/app gen:api` 生成 `client/packages/app/src/lib/api/schema.d.ts`（`openapi-fetch` + 4 处 `zod` 运行时边界）
> - **不可违反的边界**：单向依赖 `app → features → components / hooks / lib / store / utils / config`（ESLint `import-x/no-restricted-paths` 守卫，`testing/` 单独作为测试装配辅助层）；服务端实体一律归每连接独立 `QueryClient`，`store/shell` 只放 `connection / drafts / outgoing`；Token 绝不进 `localStorage`；`client/` 无 `node-pty`（真 PTY 归 Python `ello serve`）；Electron 严格 `sandbox: true` + `contextBridge` 隔离且修改 IPC 通道须 3 处同步；组件内禁止硬编码颜色字面量
> - **专题索引**：[Electron 桌面端与原生浏览器](desktop-electron.md) · [数据流、TanStack Query 与实时同步](data-flow-and-realtime-sync.md) · [核心界面模块指南](core-features-guide.md) · [测试与真机排障手册](../sop/frontend-testing-and-debugging.md) · 视觉规范唯一事实源 [`DESIGN.md`](../../DESIGN.md)
> - **验证命令**：`make client-check`、`make storybook-check`、`./scripts/run-smoke.sh`、`./scripts/run-fullstack-smoke.sh`

---

## 1. 架构定位与整体分层

Ello 客户端位于 `client/` pnpm workspace 下，由两个私包组成：

- **`@ello/app`**（`client/packages/app`）：基于 React 19、TypeScript 5.9、Vite 8、React Router 8（`createHashRouter`）、Tailwind CSS 4、shadcn/ui、Tiptap 3、Streamdown 与 `@xterm/xterm` 6 的单页应用，同时服务 Web 端与 Electron 桌面端渲染层。
- **`@ello/desktop-electron`**（`client/packages/desktop-electron`）：基于 **Electron 40** 的桌面主进程，负责本机/远端 Token 存取、HTTP/SSE 受控代理、原生 `WebContentsView` 浏览器池、CDP 调试代理与宿主桥接。

客户端**不持有**任何业务持久化数据库，也不运行模型推理或本地 `node-pty`；一切会话、Bot、工作流、审批、记忆、真 PTY 终端与浏览器治理状态均经由 `ello serve` 的 `/v1/*` 接口读写，本机与远端共享同一套契约与 Bearer 鉴权。

```mermaid
flowchart TB
  subgraph Renderer["@ello/app 渲染进程（React 19 + Vite 8 + HashRouter）"]
    Provider["AppProvider 装配栈（ErrorBoundary -> Tooltip -> ThemeEffect -> ConnectionProvider -> ConnectionGate）"]
    Routes["app/routes/*（9 条懒加载 Hash 路由 + w-0 inert 保活）"]
    Features["features/*（13 个业务域）"]
    TQ["TanStack Query v5（每连接独立 QueryClient）"]
    Stores["Zustand 三大 Store（store/shell · store/prefs · store/ui）"]
    ApiLib["lib/api（openapi-fetch + schema.d.ts + watchChanges + SSE 解析）"]
    DesktopLib["lib/desktop（Electron 桥接与可选 createProxyFetch）"]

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
    IPC["desktop-ipc.ts（39 通道 / OpenIn / KeepAwake / QuitHold）"]
    TokenStore["token-store.ts（api.token 防 TOCTOU + safeStorage）"]
    ApiProxy["api-proxy.ts（HTTP / SSE 受控代理，已实现待切换默认）"]
    WinMgr["window-manager.ts（主窗口 + WebContentsView 标签池）"]
    CdpProxy["cdp-proxy.ts（256-bit 令牌 CDP WS 代理 + Debugger 租约）"]
    HostBridge["host-bridge-client.ts（WS /v1/hosts/bridge JSON-RPC 2.0）"]

    Preload --> IPC
    IPC --> TokenStore
    IPC --> ApiProxy
    IPC --> WinMgr
    WinMgr --> CdpProxy
    HostBridge --> WinMgr
    HostBridge --> CdpProxy
  end

  subgraph Server["ello serve 后端服务"]
    HttpApi["REST API（/v1/*）"]
    GlobalSse["通道一：GET /v1/events/stream + 兜底 /v1/events/changes"]
    SessionSse["通道二：GET /v1/sessions/{sid}/stream"]
    TermWs["真 PTY 终端：WS /v1/terminals/{tid}/ws?ticket=..."]
    BridgeWs["宿主桥接：WS /v1/hosts/bridge"]
  end

  DesktopLib -->|"IPC 调用"| Preload
  ApiLib -->|"当前默认：loadToken + 渲染层 fetch"| HttpApi
  ApiLib -->|"通道一 SSE"| GlobalSse
  ApiLib -->|"通道二 SSE"| SessionSse
  ApiLib -.->|"可选代理路径（createProxyFetch）"| ApiProxy
  Features -->|"xterm.js + 30s 短票据"| TermWs
  ApiProxy -.-> HttpApi
  ApiProxy -.-> GlobalSse
  ApiProxy -.-> SessionSse
  HostBridge --> BridgeWs
```

### `AppProvider.tsx` 启动装配栈

入口 `src/app/AppProvider.tsx` 按固定顺序挂载全局能力，在连通后端之前由 `ConnectionGate` 拦截并呈现连接页或断线状态页：

```text
ErrorBoundary (MainErrorFallback)
  └─ TooltipProvider (delayDuration=400)
       ├─ ThemeEffect（同步主题与根字号）
       ├─ ConnectionProvider（管理 ConnectionSession、QueryClient 与凭据）
       │    └─ ConnectionGate（未连上时展示连接/离线/401页，连上后渲染路由）
       ├─ Toaster（Sonner 全局提示）
       └─ Announcer（无障碍播报区）
```

---

## 2. 目录结构与单向依赖边界

```text
client/packages/app/src/
├── Main.tsx
├── app/                   入口、AppProvider、AppRouter、routes/*、全局快捷键
├── features/              13 个业务域，对外只经各自 index.ts 暴露
│   ├── approvals/         审批列表与对话内审批卡片
│   ├── code-review/       代码浏览（>500 行虚拟滚动）与 Diff 批注
│   ├── connection/        ConnectionSession、双通道同步、凭据与状态页
│   ├── connectors/        连接器管理（UI 预设 Feishu / QQ / Slack / Webhook；当前后端已实装 Feishu 适配器）
│   ├── home/              冷启动首页与工作区入口
│   ├── mission-control/   二层任务树与 Needs you 待处理中心
│   ├── notifications/     桌面/Web 系统通知调度
│   ├── session/           对话视图、Tiptap Composer、Streamdown 流式渲染
│   ├── sessions/          左侧会话树、置顶与未读状态
│   ├── settings/          全页设置（外观 / 连接 / 服务状态 / Agent / 模型 / Skills / 通知）
│   ├── usage/             用量统计视图
│   ├── workflows/         工作流与定时任务管理
│   └── workspace-panel/   右侧工作台（固定信息 + 7 种动态标签：code/browser/terminal/pr/soul/fork/artifacts）
├── components/            跨 feature 复用组件与 ui/（shadcn/ui 源码）
├── hooks/                 通用钩子（含 use-i18n.ts 双语钩子）
├── lib/                   api/、desktop/、i18n/、composer/、theme/、navigation、keymap、notify
├── store/                 shell/、prefs/、ui/
├── utils/  config/        纯工具函数与路由路径常量
└── testing/               测试装配辅助层（内存 fake-backend、record-builder、renderWithProviders）
```

- **单向依赖规则**：`app → features → components / hooks / lib / store / utils / config`。feature 之间只能经对方 `index.ts` 引用，共享层（`components`、`hooks`、`lib`、`store`、`utils`、`config`）禁止反向导入 `features` 或 `app`，由 ESLint `import-x/no-restricted-paths` 强制拦截。
- **`testing/` 特殊定位**：`src/testing/` 是测试装配辅助层，不受共享层 ESLint 禁令拦截（需组装 `ConnectionProvider` 等测试上下文），且不进入生产构建产物。

---

## 3. 路由、状态、数据流与桌面端核心摘要

- **Hash 路由与导航（`src/config/paths.ts`、`src/lib/navigation.ts`）**：9 条懒加载路由（`/`、`/new`、`/b/:botId`、`/g/:groupId`、`/s/:sessionId`、`/mission-control`、`/workflows`、`/connectors`、`/settings/:tab?`）。React 之外的跳转：`navigate(sessionId)` 专用于跳转会话，通用路由跳转请用 `navigateTo(path)`，另有 `navigateBot(botId)` 与 `navigateGroup(groupId)`。
- **数据层与三大 Store**：服务端实体归 `ConnectionSession` 独占 `QueryClient`（`staleTime: Infinity` + 48 个 Query Key 家族）；本地状态分为 `store/shell`（仅 `connection / drafts / outgoing`，外发遇到 `400/403/413/422` 标记为不可重试 `rejected`）、`store/prefs`（`localStorage` 的 `ello.prefs` v5，绝不含 Token）和 `store/ui`（有界 LRU + `blob:` 回收，且启动时读取 `localStorage` 的 `ello.workbench.tabs` 恢复右侧标签）。详见 [数据流、TanStack Query 与实时同步专篇](data-flow-and-realtime-sync.md)。
- **桌面端凭据与代理现状**：
  - `features/connection/model/credentials.ts` 的 `loadToken` 守卫“本机模式（`local`）只允许回环地址，否则抛出 `LocalAddressError`”；
  - `@ello/desktop-electron` 的 `token-store.ts` 负责防符号链接/TOCTOU 读取 `$ELLO_HOME/run/api.token` 与 `safeStorage` 加密存储 `remote-token.enc`；
  - `api-proxy.ts` 与渲染层 `createProxyFetch` 已实现受控 HTTP/SSE 代理校验，但**当前生产 `ConnectionProvider.tsx` 仍走 `loadToken` + 渲染层原生 `fetch` 直连**，尚未切为默认代理路径。详见 [Electron 桌面端架构、原生浏览器与排障专篇](desktop-electron.md)。
- **视觉、多语言与核心交互**：色彩与组件规范唯一事实源在 [`DESIGN.md`](../../DESIGN.md)（`index.css` Token + `no-color-literals.test.ts` + `contrast.test.ts`）；双语通过 `src/hooks/use-i18n.ts` 的 `useI18n()` 提供 `t(key, vars?)` 与 `pick({ zh, en })` 双轨 API。详见 [核心界面模块工程实现指南](core-features-guide.md)。
- **测试与联调体系**：覆盖 Vitest、Storybook、离线冒烟 `./scripts/run-smoke.sh`、**零模型费真实后端全栈冒烟 `./scripts/run-fullstack-smoke.sh`**、真模型 E2E `./scripts/run-live.sh app-live` 与 Electron 多实例隔离联调。详见 [前端与桌面端测试、真机联调与排障手册](../sop/frontend-testing-and-debugging.md)。
