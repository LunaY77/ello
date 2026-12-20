# 前端与桌面端架构总览

本文档定义 `client/` 工作区下 `@ello/app`、`@ello/desktop-contract`、`@ello/desktop-electron` 三包的分层边界、React 19 + React Compiler 1.0 单向依赖规则，以及本地 Zustand Store 与服务端缓存的职责切分。
- **源码目录**：`client/packages/app/src/`、`client/packages/desktop-contract/src/`、`client/packages/desktop-electron/src/`
- **关联文档**：[Electron 40 桌面端实现](desktop-electron.md) · [前端数据流与实时同步](data-flow-and-realtime-sync.md) · [前端测试与调试手册](../sop/frontend-testing-and-debugging.md) · [桌面端设计规范 `DESIGN.md`](../../DESIGN.md)

---

## 1. 三包工作区拓扑与薄投影边界

Ello 客户端是构建在 `ello-server` 有状态内核之上的**薄 GUI 投影**：客户端不持有业务 SQLite 数据库，不引入 `node-pty`，也不在前端运行多步业务编排或后台重试循环。全部会话、Bot、工作项、审批、工作流、真 PTY 终端与受管浏览器状态均由 `ello-server` 统一维护，经 `/v1/*` REST、双通道 SSE 与 WebSocket 同步至前端。

`client/` pnpm workspace 由三个职责正交的内部包组成：

| 包名 | 目录路径 | 运行环境 | 核心工程职责 |
| :--- | :--- | :--- | :--- |
| **`@ello/desktop-contract`** | `client/packages/desktop-contract` | 纯类型与常量（双端共享） | 集中声明主进程与渲染层之间的 IPC 通道常量（`DESKTOP_IPC_CHANNELS`）、请求/响应载荷类型与桥接契约，零 Node/DOM 运行时耦合 |
| **`@ello/desktop-electron`** | `client/packages/desktop-electron` | Electron 40 主进程 + 沙箱 Preload | 负责 `~/.ello/run/server.json` 服务发现与内置 `ello-server` 自动拉起、`api.token` / `safeStorage` 凭据隔离、HTTP/SSE 受控代理、原生 `WebContentsView` 6-LRU 视口池、`HostBridgeClient` 同屏自动化、Dock 未读角标与原生桌面通知 |
| **`@ello/app`** | `client/packages/app` | Web 浏览器 & Electron 渲染进程 | 基于 React 19 + React Compiler 1.0 + Vite 8（`base: './'`）+ HashRouter + Tailwind CSS 4 + Radix UI + TipTap 3 + Streamdown + `@pierre/diffs` + `@xterm/xterm`（WebGL / `ghostty-web`）的统一控制台 |

```mermaid
flowchart TB
  subgraph Renderer["@ello/app 渲染进程（React 19 + React Compiler 1.0 + Vite 8）"]
    AppEntry["app/（AppProvider 装配栈 · HashRouter · 后台保活 · 全局快捷键作用域守卫）"]
    Features["features/*（13 个业务域模块，仅经各自 index.ts 暴露）"]
    Query["TanStack Query v5（每主机连接独占 QueryClient, staleTime: Infinity）"]
    Stores["store/*（6 个核心扁平 Zustand Store + nav-history 路由历史栈）"]
    Shared["components/ · hooks/ · lib/{api,desktop,i18n,theme} · utils/ · config/"]

    AppEntry --> Features
    Features --> Query
    Features --> Stores
    Features --> Shared
    Query --> Shared
  end

  subgraph Contract["@ello/desktop-contract"]
    IpcSchema["IPC 通道注册表与强类型载荷契约"]
  end

  subgraph MainProc["@ello/desktop-electron（Electron 40 主进程, sandbox: true）"]
    Preload["preload-entry.cjs（contextBridge -> window.elloDesktop）"]
    DaemonMgr["runtime-binaries + 服务发现（~/.ello/run/server.json & :18421）"]
    SecBridge["token-store + api-proxy（防 TOCTOU / safeStorage / Bearer 注入）"]
    BrowserMgr["window-manager + webcontents-pool（6-LRU 视口池 + 受控 file:// + 遮挡避让）"]
    HostBridge["cdp-proxy + host-bridge-client（WS /v1/hosts/bridge 同屏联动）"]
  end

  subgraph Kernel["Go 控制面（ello-server · CloudWeGo Hertz）"]
    PublicRest["REST API（/v1/* · 158 路径 / 207 操作）"]
    DualSse["Global Delta SSE + Per-Session SSE（15s 心跳）"]
    PtyAndHostWs["PTY WebSocket（/v1/terminals/:tid/ws）+ HostBridge（/v1/hosts/bridge）"]
  end

  Shared -.->|"类型约束"| IpcSchema
  MainProc -.->|"类型约束"| IpcSchema
  Shared <-->|"window.elloDesktop"| Preload
  Preload <--> SecBridge
  Preload <--> BrowserMgr
  DaemonMgr -->|"发现或自动拉起"| Kernel
  Shared -->|"REST / SSE（Web 直连或桌面受控代理）"| PublicRest
  Shared --> DualSse
  Features -->|"30s 一次性票据"| PtyAndHostWs
  HostBridge <-->|"JSON-RPC 2.0"| PtyAndHostWs
```

### `AppProvider.tsx` 根部装配顺序

```text
ErrorBoundary (MainErrorFallback)
  └─ TooltipProvider (delayDuration=280ms, skipDelayDuration=350ms)
       ├─ ThemeEffect（同步 light/dark/system、根字号缩放与桌面 nativeTheme）
       ├─ ConnectionProvider（维护当前主机 ConnectionSession、独立 QueryClient 与同步流）
       │    └─ ConnectionGate（首次握手/401 吊销/离线回退门控；连通后挂载 AppRouter）
       ├─ Toaster（Sonner 轻提示）
       └─ Announcer（ARIA 无障碍实时播报）
```

---

## 2. 目录分层与单向依赖铁律

`@ello/app` 通过目录物理分层与 ESLint `import-x/no-restricted-paths` 规则，在编译与 Lint 阶段强制阻断循环引用和跨模块内部耦合：

```text
client/packages/app/src/
├── Main.tsx               浏览器/渲染进程挂载入口
├── app/                   顶层装配（AppProvider、AppRouter、routes/* 路由拼装、全局快捷键分发）
├── features/              13 个按领域内聚的业务包（每个包仅以 index.ts 作为对外公共 API）
│   ├── approvals/         对话流内联审批卡（.security-surface）与 NeedsYou 单行锚点
│   ├── code-review/       定高虚拟切片代码阅读器、文件树抽屉与 @pierre/diffs 行级批注
│   ├── connection/        ConnectionSession、ChangeSyncBridge、SessionStreamService、HostSwitcher
│   ├── connectors/        飞书与 GitHub 连接器配置、白名单与 Bot 授权管理
│   ├── home/              冷启动首页（含 0-Bot 轻量 3 步就绪卡）、NewBotDialog、⌘K 命令面板
│   ├── mission-control/   全局工作项分诊台（全 3 层 Needs you 顶层浮出与多 Bot 筛选）
│   ├── notifications/     三级注意力过滤、免打扰判定与原生桌面通知跳转分发
│   ├── session/           对话时间线、Streamdown 流式渲染、TipTap 多模态输入器、旁路 btw 线程
│   ├── sessions/          纯 Bot-First 左侧栏、置顶区、单层 BotFolderRow 与活跃会话列表
│   ├── settings/          全页设置中心 12 个分区
│   ├── usage/             真实 Token 统计、按模型参考费用估算、44 周活跃热力图与并发槽位监控
│   ├── workflows/         Cron/Interval/Event 工作流管理与「等待中（一次）」列表
│   └── workspace-panel/   右侧固定四切页检查器（主页|会话|记忆|设置）、ItemDetailView、内置浏览器与终端面板
├── components/            无业务领域归属的通用布局（AppShell、SpaceTabBar）与 Radix UI 基础原语（ui/*）
├── hooks/                 跨模块通用 React Hooks（含 use-i18n.ts 类型安全双语钩子）
├── lib/                   纯技术基础设施（api/、desktop/、i18n/、composer/、theme/、keymap、navigation）
├── store/                 客户端本地状态（6 个核心扁平 Zustand Store + nav-history 路由历史栈）
├── utils/ & config/       纯函数工具与 HashRouter 路径表（paths.ts）
└── testing/               单元/组件测试支撑层（内存 fake-backend、构造器与 RenderWithProviders）
```

### 2.1 单向导入规则

```text
app  ──▶  features/* (仅限跨包导入对方 index.ts)  ──▶  components / hooks / lib / store / utils / config
```

1. **禁止深挖兄弟 Feature**：`features/A` 如需复用 `features/B` 的能力，只能通过 `@/features/B`（即 `index.ts`）导入；两个重组件的跨业务组合一律上提至 `app/routes/*` 通过插槽（props/slots）拼装。
2. **禁止共享层反向依赖**：`components/`、`hooks/`、`lib/`、`store/`、`utils/`、`config/` 严禁导入 `features/*` 或 `app/*`；`lib/` 保持无状态纯逻辑，严禁反向导入 `store/*`。
3. **测试隔离豁免**：`testing/` 仅供 `*.test.ts(x)` 与 `*.stories.tsx` 引用，禁止进入任何生产构建文件。

*(各业务模块的界面布局与交互细则详见纵向规范 [`docs/product/01..13`](../product/01-startup-connection-and-multihost.md)；全局色彩与动效 Token 详见 [`DESIGN.md`](../../DESIGN.md)。)*

---

## 3. React 19 + React Compiler 1.0 与工程构建策略

- **自动记忆化与纯度纪律**：`client/packages/app/vite.config.ts` 通过 `@rolldown/plugin-babel` 启用 `babel-plugin-react-compiler`（React Compiler 1.0）。组件与自定义 Hook 必须严守渲染期纯函数不变量（不在渲染路径修改外部引用，Zustand 读取统一走细粒度 selector `useXxxStore((s) => s.field)`，组件树外走 `getXxxState()` / `getXxxActions()`），无需手写冗余的 `useMemo` / `useCallback` 样板代码。
- **双端兼容静态基路径**：Vite 固定配置 `base: './'` 与 `createHashRouter`，确保同一套构建产物既能由 Electron 主进程通过本地 `file://.../dist/index.html` 直接加载，也能挂载在任意反向代理子路径下运行。
- **后台保活与作用域隔离**：从 Bots 工作台切换至总控台、工作流、连接器或设置等全页视图时，当前活跃的 Bot Space（含终端 WebGL 上下文、对话滚动条与原生浏览器句柄）与右侧检查器保持后台挂载并标记 `inert`，切回时 `0ms` 恢复现场；全局快捷键分发器严格校验当前激活路由作用域，防止在非工作台页面误改隐藏标签或吞掉系统关窗键。
- **按职责拆包**：构建配置将 React 核心、Router、Radix 原语、Streamdown / Markdown AST、Shiki 语法高亮、`@pierre/diffs` 与终端渲染引擎拆分为独立 Chunk，降低冷启动解析体积。

---

## 4. 六个扁平 Zustand Store 与状态边界

Ello 彻底废除了早期多层嵌套的巨型 `shell / ui` Store，将纯客户端状态按生命周期拆解为 **6 个核心扁平 Zustand Store**（外加轻量路由历史栈 `nav-history.ts`）：

| Store 模块 | 生命周期与容量治理 | 持久化位置 | 严禁放入的内容 |
| :--- | :--- | :--- | :--- |
| **`connection.ts`** | 当前连接目标、握手阶段（连接中/在线/重连倒计时/401 吊销）与代际号；切主机时整体重置 | 纯内存 | **严禁存入任何明文或加密 Bearer Token** |
| **`stream-buffer.ts`** | 按 `session_id` 组织的单会话 SSE 高频流式增量（文本/思考/工具片段）与待发对账队列；`beginConnection` 时清空 | 纯内存 | 已完结落盘的历史会话全文（归 `QueryClient`） |
| **`composer-drafts.ts`** | 按会话隔离的未发送富文本草稿、代码批注引用芯片与图片附件；淘汰或清空时自动调用 `URL.revokeObjectURL` 释放内存（入队移交所有权时显式保留） | 纯内存（有界容量） | 服务端排队运行项（归 `sessionQueue` Query） |
| **`prefs.ts`** | 界面主题、语言（`zh-CN`/`en`）、根字号缩放、侧栏宽度、终端外观偏好等本机视图偏好 | `localStorage['ello.prefs']`（改版本号须同步 `public/theme-boot.js`） | API 凭据，以及应跨设备同步的服务端配置（如免打扰、Bot 置顶/静音、全局默认权限） |
| **`overlays.ts`** | 全局弹窗开关、`⌘K` 面板状态、以及 Electron 原生 `WebContentsView` 显式遮挡引用计数 | 纯内存 | 具体业务表单字段 |
| **`workbench.ts`** | 每个 Bot Space 的打开标签页、左右 1–2 分屏比例、激活标签、右侧四切页当前页签，以及有界 LRU 折叠态（上限 500）与滚动位置（上限 200） | `localStorage['ello.workbench.spaces.v2']`（启动时按白名单清洗瞬态草稿与启动器标签） | 服务端 `bots` / `sessions` / `work_items` 实体副本 |
| *`nav-history.ts`* *(辅助历史栈)* | 顶栏左上角 `← / →`（`⌘[` / `⌘]`）应用内导航历史栈，上限 100 条、连续同路径去重，协调 `PUSH / REPLACE / POP` 与原生鼠标侧键 | 纯内存 | 已删除实体的无效驻留跳转（回退时自动校验并跳过） |

**核心状态不变量**：凡属服务端持久化的实体列表与详情，一律仅存于当前 `ConnectionSession` 独占的 TanStack `QueryClient` 中，通过 Global Delta SSE 增量更新；Zustand 只保存纯客户端交互态与本机视图偏好，彻底杜绝双源状态失步。
