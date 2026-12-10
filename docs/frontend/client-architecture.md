# Ello 前端与桌面端架构

> **Agent 速查卡**
> - **源码入口**：Web/桌面渲染层 [`client/packages/app/src/`](../../client/packages/app/src/)；Electron 桌面主进程 [`client/packages/desktop-electron/src/`](../../client/packages/desktop-electron/src/)
> - **权威契约**：[`docs/openapi.json`](../openapi.json) → `pnpm --filter @ello/app gen:api` 生成 `client/packages/app/src/lib/api/schema.d.ts`（`openapi-fetch` + `zod` 边界校验）
> - **不可违反的边界**：单向依赖 `app → features → components / hooks / lib / store / utils / config`（ESLint `import-x/no-restricted-paths` 守卫）；服务端数据一律归每连接独立 `QueryClient`，`store/shell` 只放 `connection / drafts / outgoing`；Token 绝不进 `localStorage`；Electron 严格 `contextBridge` 隔离且不暴露 `ipcRenderer` / Node 原语；组件内禁止硬编码颜色字面量
> - **相关文档**：视觉与组件规范唯一事实源 [`DESIGN.md`](../../DESIGN.md)；前端代码规范 [`client/AGENTS.md`](../../client/AGENTS.md)；OpenAPI 契约 [`docs/openapi.json`](../openapi.json)
> - **验证命令**：`make client-check`（typecheck + lint + test + build）、`make storybook-check`（light/dark + a11y）、`scripts/run-smoke.sh`（Playwright 冒烟）、`pnpm --filter @ello/app gen:api`

---

## 1. 架构定位与整体分层

Ello 客户端位于 `client/` pnpm workspace 下，由两个私包组成：

- **`@ello/app`**（`client/packages/app`）：基于 React 19、TypeScript 5.9、Vite 8、React Router 8（`createHashRouter`）、Tailwind CSS 4 与 shadcn/ui 的单页应用，同时打包为 Web 版与 Electron 桌面端渲染层。
- **`@ello/desktop-electron`**（`client/packages/desktop-electron`）：基于 **Electron 40** 的桌面主进程，负责受控 Token 存取、HTTP/SSE 代理、原生 `WebContentsView` 内嵌浏览器池、CDP 调试代理与宿主桥接。

客户端**不持有**任何业务持久化存储，也不运行模型推理；一切会话、Bot、工作流、审批、记忆、终端与浏览器治理状态均经由 `ello serve` 的 `/v1/*` 接口读写，本机与远端共享同一套契约与 Bearer 鉴权。

```mermaid
flowchart TB
  subgraph Renderer["@ello/app 渲染进程（React 19 + Vite 8 + HashRouter）"]
    Routes["app/routes/*（路由组装与插槽编排）"]
    Features["features/*（connection / session / sessions / workspace-panel / mission-control / workflows / connectors / settings ...）"]
    TQ["TanStack Query v5（每连接独立 QueryClient）"]
    Stores["Zustand 三大 Store（store/shell · store/prefs · store/ui）"]
    ApiLib["lib/api（openapi-fetch + schema.d.ts + watchChanges + SSE 解析）"]
    DesktopLib["lib/desktop（Electron 桌面桥接适配层）"]

    Routes --> Features
    Features --> TQ
    Features --> Stores
    Features --> DesktopLib
    TQ --> ApiLib
    Features --> ApiLib
  end

  subgraph Desktop["@ello/desktop-electron（Electron 40）"]
    Preload["preload.ts（contextBridge 暴露 window.elloDesktop）"]
    IPC["desktop-ipc.ts（IPC 路由 / KeepAwake / QuitHold / 系统通知）"]
    TokenStore["token-store.ts（本机 api.token 防 TOCTOU + safeStorage 加密 remote-token.enc）"]
    ApiProxy["api-proxy.ts（HTTP / SSE 受控代理，自动注入 Bearer）"]
    WinMgr["window-manager.ts（主窗口 + WebContentsView 原生浏览器标签池）"]
    CdpProxy["cdp-proxy.ts（256-bit 令牌认证 CDP WS 代理 + Debugger 租约）"]
    HostBridge["host-bridge-client.ts（WS /v1/hosts/bridge 宿主桥接）"]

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
    TermWs["终端流：WS /v1/terminals/{tid}/ws?ticket=..."]
    BridgeWs["宿主桥接：WS /v1/hosts/bridge"]
  end

  DesktopLib -->|"IPC 调用"| Preload
  ApiLib -->|"桌面版走受控代理 / Web 版直连 fetch"| ApiProxy
  ApiLib -.->|"Web 版直连 + 终端直连 WS"| HttpApi
  ApiLib -.->|"Web 版直连 SSE"| GlobalSse
  ApiLib -.->|"Web 版直连 SSE"| SessionSse
  Features -->|"xterm.js + 30s 短票据"| TermWs
  ApiProxy --> HttpApi
  ApiProxy --> GlobalSse
  ApiProxy --> SessionSse
  HostBridge --> BridgeWs
```

### 目录与单向依赖

```text
client/packages/app/src/
├── Main.tsx
├── app/                   入口、AppProvider、AppRouter、routes/*、全局快捷键
├── features/              13 个业务域，对外只经各自 index.ts 暴露
│   ├── approvals/         审批列表与对话内审批卡片
│   ├── code-review/       代码评审与 Diff 视图
│   ├── connection/        ConnectionSession、双通道同步、凭据存取、连接状态页
│   ├── connectors/        连接器管理（QQ / 飞书）
│   ├── home/              冷启动首页与工作区入口
│   ├── mission-control/   待办任务与 Needs you 中心
│   ├── notifications/     桌面/Web 系统通知调度
│   ├── session/           对话视图、记录折叠、Composer（Tiptap）、流式渲染（Streamdown）
│   ├── sessions/          左侧会话树、置顶与未读状态
│   ├── settings/          全页设置（外观 / 连接 / 服务状态 / Agent / 模型 / Skills / 通知）
│   ├── usage/             用量统计视图
│   ├── workflows/         工作流与定时任务管理
│   └── workspace-panel/   右侧工作台（Bot 信息、文件、真 PTY 终端、原生浏览器标签）
├── components/            跨 feature 复用组件与 ui/（shadcn/ui 源码）
├── lib/                   api/、desktop/、i18n/、composer/、theme/、navigation、keymap、notify
├── store/                 shell/、prefs/、ui/
├── hooks/  utils/  config/  testing/
```

- **单向依赖红线**：`app → features → components / hooks / lib / store / utils / config`。feature 之间只能经对方 `index.ts` 引用，严禁深挖内部文件；共享层（`components`、`hooks`、`lib`、`store`、`utils`、`config`、`testing`）禁止反向导入 `features` 或 `app`。
- 需要跨 feature 组合时，在 `app/routes/*` 中通过插槽组装，而不是让两个 feature 互相导入。上述约束由 ESLint `import-x/no-restricted-paths` 强制拦截。

---

## 2. 路由与状态管理

### 路由表（`src/config/paths.ts` + `src/app/AppRouter.tsx`）

采用 `createHashRouter`（兼顾 Electron 本地文件加载与 Web 静态部署），所有路由懒加载且统一定义在 `paths.ts`：

| 路由 | 对应页面 | 说明 |
| --- | --- | --- |
| `/` | `Index` | 首页：冷启动恢复入口或起始画布 |
| `/new` | `NewChat` | 显式新建对话画布（不触发自动恢复重定向） |
| `/b/:botId` | `Bot` | Bot 主聊页，右侧面板默认展示 Bot 信息 |
| `/g/:groupId` | `Group` | Bot 群聊房间页 |
| `/s/:sessionId` | `Session` | 项目或 Bot 对话页 |
| `/mission-control` | `MissionControl` | 待处理中心（Needs you / 工作项） |
| `/workflows` | `Workflows` | 工作流与定时任务页 |
| `/connectors` | `Connectors` | 连接器管理页（QQ / 飞书） |
| `/settings/:tab?` | `Settings` | 全页设置路由，统一承接 `⌘,` 与诊断深链 |

当前会话由路由决定，不写入 Zustand Store；React 组件之外的跳转统一调用 `lib/navigation.ts` 的 `navigate()`。

### 数据层与三大 Zustand Store

客户端彻底分离**服务端状态**与**本地 UI 状态**：

1. **服务端状态：TanStack Query v5 + `openapi-fetch`**
   - API 类型完全由 `docs/openapi.json` 生成到 `src/lib/api/schema.d.ts`（`pnpm --filter @ello/app gen:api`），绝不手写重复的接口类型；运行时边界结合 `zod` 校验。
   - 每个 `ConnectionSession`（`features/connection/model/connection-session.ts`）独占一个 `QueryClient`（默认 `staleTime: Infinity`、`refetchOnWindowFocus: false`、关闭自动重试，由同步通道精准驱动更新）。断线切换服务器或停止连接时整体 `queryClient.clear()` 并销毁重建，防止跨实例数据泄漏。
   - 写操作经 `ConnectionSession` 方法发起，由其协调缓存更新、乐观态或失效。
2. **本地状态：三个纯函数 `StateCreator` Zustand Store**

| Store | Slices | 职责 | 持久化 |
| --- | --- | --- | --- |
| `store/shell` | `connection`、`drafts`、`outgoing` | 连接阶段与健康摘要、会话 SSE 实时草稿、待发消息队列 | 否 |
| `store/prefs` | `appearance`、`composer`、`connection`、`layout`、`notifications`、`terminal` | 主题、字号、语言（`zh-CN`/`en`）、侧栏与工作台布局、连接地址与 Token 来源、通知与终端偏好 | `localStorage`（绝不含 Token） |
| `store/ui` | `drafts`、`overlays`、`view`、`workbench` | 各会话输入草稿、浮层开关、展开与滚动状态、右侧工作台标签页（对 `expanded` / `scroll` / `drafts` 实施有界 LRU 并回收 `ObjectURL`） | 否 |

首帧前由 `public/theme-boot.js` 读取 `localStorage` 中的外观偏好，直接设置暗色 class 与根字号，避免白屏闪烁。

---

## 3. 实时双通道同步与终端 WebSocket

客户端不再使用单一长轮询，而是按数据特征拆分为**双 SSE 通道 + 独立 PTY WebSocket**：

| 通道 | 端点 | 前端承接模块 | 核心机制 |
| --- | --- | --- | --- |
| **通道一：全局增量同步** | 主通道 `GET /v1/events/stream`（SSE）<br>兜底 `GET /v1/events/changes` | `lib/api/watch-changes.ts`<br>`ChangeSyncBridge` | 携带 `Last-Event-ID` 接收全局实体 Delta，精准 patch 或失效 `QueryClient` 对应缓存；断流或首次补偿自动经 `/v1/events/changes` 追平；`resync_required` 或游标倒退触发 `onReset()` 定向重拉；失败 1s→30s 指数退避，页面后台降频（30s）、回前台立即 `poke()`；401 立刻停止并进入 `unauthorized`。另设 15s 周期健康检查兜底。 |
| **通道二：单会话实时流** | `GET /v1/sessions/{sid}/stream`（SSE） | `SessionStreamService`<br>`eventsource-parser` | 统一承载 `native` / `claude` / `codex` / `agy` 与 `btw` 会话的逐字增量、上下文统计、审批与状态变更；支持 `Last-Event-ID` 断点续传；实时内容写入 `store/shell` 的 `drafts`，当 `run.state` 进入终态（`completed` / `failed` / `cancelled` / `interrupted`）或收到 `resync` 时失效 `transcript` query，以服务端落盘记录整步替换。 |
| **终端 PTY 流** | `POST /v1/worktrees/{wid}/terminals`<br>`WS /v1/terminals/{tid}/ws?ticket=...` | `workspace-panel/model/pty-transport.ts`<br>`@xterm/xterm` 6 | 先签发 **30 秒一次性短票据**再建立 WebSocket（绝不在 URL 中暴露长期 Bearer Token）；下行接收二进制 UTF-8 输出帧，控制面收发 JSON 控制帧（resize / signal 等）。 |

消息发送由 `OutgoingDeliveryService` 负责：前端生成 UUID `client_id` 写入 `store/shell` 的 `outgoing`（`sending` → `queued`），服务端按 `client_id` 去重，待落盘记录出现对应事件 ID 后移除待发项；网络错误可原 `client_id` 安全重发，400/403/413 标记为 `rejected`。

---

## 4. Electron 桌面端架构与安全边界

`@ello/desktop-electron` 基于 **Electron 40**，核心安全原则是**渲染进程零特权、凭据不出主进程、原生视图可受控避让**。

### Preload 与 IPC 隔离

- `preload.ts` 通过 `contextBridge.exposeInMainWorld('elloDesktop', ...)` 仅暴露白名单方法（`openIn`、`openExternalUrl`、`setKeepAwake`、`setQuitHold`、Token 管理、HTTP/SSE 代理、浏览器标签管理与系统通知）。
- 绝不向渲染进程暴露 `ipcRenderer`、Node `fs` 或任意文件系统路径参数。

### 凭据存取与 `safeStorage`

所有读取凭据的路径统一经过 `features/connection/model/credentials.ts` 的 `loadToken`：

| 运行模式与来源 | Token 来源 | 存储方式与安全约束 |
| --- | --- | --- |
| 桌面端 · 本机服务（`local`） | 每次启动由主进程读取 `$ELLO_HOME/run/api.token`（默认 `~/.ello/run/api.token`） | 不落盘复制；`token-store.ts` 先 `lstat` 校验父目录与目标均非符号链接，再以 `O_RDONLY \| O_NOFOLLOW \| O_NONBLOCK` 打开并对比 `dev`/`ino` 防 TOCTOU，上限 4096 字节。若目标地址非 `127.0.0.1`/`localhost`，直接抛出 `LocalAddressError` 拒绝读取。 |
| 桌面端 · 远端手工（`manual`） | 用户在连接页输入 | 主进程通过 Electron `safeStorage` 加密写入 App 数据目录 `remote-token.enc`（权限 `0600`）。 |
| Web 版 | 用户在连接页输入 | 仅存于 `sessionStorage`（key `ello.token`），关闭标签页即失效，绝不写 `localStorage`。 |

### 主进程 HTTP / SSE 代理与 CDP 代理

- **HTTP / SSE 代理（`api-proxy.ts`）**：桌面端 API 请求可经主进程 `DesktopApiProxy` 转发，主进程按 `source` 注入 `Authorization: Bearer` 并剥离渲染进程传入的 `authorization` / `cookie` / `host` 等敏感头。目标 URL 强制校验：路径必须以 `/v1` 开头且禁止 `..`、反斜杠、`@` 与控制字符；`local` 仅放行回环地址，`manual` 仅放行 `https:` 或回环 `http:`；单次响应体上限 32 MB。
- **CDP 代理（`cdp-proxy.ts`）**：`CdpWsProxy` 为后端或自动化工具提供受控 Chrome DevTools Protocol 通道，使用 **256-bit CSPRNG 令牌**鉴权，并通过引用计数的 `ElectronDebuggerLease`（CDP 1.3）统一管理 `webContents.debugger` 附加与释放，防止多消费者冲突或泄漏。
- **宿主桥接（`host-bridge-client.ts`）**：可选连接 `WS /v1/hosts/bridge`，将桌面端的原生浏览器标签池与 CDP 代理能力桥接给服务端调度。

### `WebContentsView` 原生浏览器与遮挡避让机制

桌面端右侧工作台内嵌的浏览器标签由 `WindowManager`（`window-manager.ts`）使用 Electron 原生 `WebContentsView` 管理：

- **会话分区隔离**：每个浏览器 Profile 映射到独立持久分区 `persist:ello-profile-<profileId>`；导航 URL 严格白名单，仅允许 `http:` 与 `https:` 协议。
- **DOM 浮层遮挡避让**：由于原生 `WebContentsView` 绘制层级高于页面 DOM，若直接渲染弹窗或下拉菜单会被原生浏览器盖住。`features/workspace-panel/components/BrowserTab.tsx` 会实时监听页面上的活跃浮层（`[role="dialog"]`、`[role="alertdialog"]`、`[role="menu"]`、`[role="listbox"]` 及打开态 `[data-radix-popper-content-wrapper]`），一旦检测到遮挡风险，立即经 `setBrowserTabBounds({ ..., visible: false })` 通知主进程临时 `removeChildView`，浮层关闭后再恢复 `addChildView`。
- **精准豁免**：纯悬停提示（`[data-slot="tooltip-content"]`）以及显式标注 `data-ello-allow-native-browser="true"` 的不重叠浮窗（如左侧批注详情 Popover）会被豁免，避免用户悬停按钮或查看批注时右侧浏览器闪烁消失。

---

## 5. 视觉规范、多语言与质量门禁

- **视觉与组件唯一事实源**：所有色彩、排版、间距、交互密度与组件规范统一维护在仓库根目录 [`DESIGN.md`](../../DESIGN.md)，本文不重复抄写。
- **颜色 Token 与对比度守卫**：颜色只允许定义在 `client/packages/app/src/index.css`；`no-color-literals.test.ts` 禁止组件内出现硬编码色值，`contrast.test.ts` 守卫亮/暗模式对比度。
- **多语言（i18n）**：`src/lib/i18n/` 提供类型安全的 `zh-CN` / `en` 双语字典（默认 `zh-CN`，持久化于 `store/prefs`），组件统一经 `useI18n()` / `t()` 读取文案。

### 常用开发与验证命令

在仓库根目录或 `client/` 下执行：

```bash
# 安装依赖
cd client && pnpm install

# 本地开发（Web 版 + 内存假后端 / Electron 桌面版）
pnpm --filter @ello/app fake-backend        # 127.0.0.1:8765，默认 token: dev-token
pnpm --filter @ello/app dev                 # Web 开发服 127.0.0.1:5173
pnpm desktop:dev                            # Electron 桌面版开发模式
pnpm desktop:dev:mock                       # Electron 桌面版 + 假后端

# OpenAPI 类型同步（后端变更 docs/openapi.json 后执行）
pnpm --filter @ello/app gen:api

# 分层质量门禁（仓库根目录执行）
make client-check                           # typecheck + lint + format:check + Vitest + app & desktop build
make storybook-check                        # Storybook 构建 + 全量 story light/dark 与 a11y 巡检
scripts/run-smoke.sh                        # Playwright 冒烟测试（对接 fake-backend，验证布局/滚动/跨源）
scripts/run-live.sh app-live                # Playwright 真实后端端到端测试（临时 ELLO_HOME 启动 ello serve）
```

> **测试约束**：Vitest 单元测试（jsdom）一律对接 `src/testing/fake-backend.ts` 内存假后端与可控手动时钟，不碰真实网络、不写固定 `sleep`，不 mock `ConnectionSession` 或 `ApiClient`。
