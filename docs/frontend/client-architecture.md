# 前端与桌面端架构总览

本文档阐述 `client/` 工作区下 `@ello/desktop-contract`、`@ello/desktop-electron`、`@ello/app` 三包的职责切分、ESLint 单向依赖防线、14 个业务 Feature 包的出口隔离、8 条注册路由与 `SessionWorkbench` 恒定树位置 `inert` 保活机制、14 个 Zustand Store 的状态边界，以及 `workbench-layout.ts` 单一二叉树分屏引擎。

- **源码目录**：`client/packages/desktop-contract/src/`、`client/packages/desktop-electron/src/`、`client/packages/app/src/`
- **关联文档**：[前端数据流与实时同步](data-flow-and-realtime-sync.md) · [Electron 40 桌面端实现](desktop-electron.md) · [前端测试与调试手册](../sop/frontend-testing-and-debugging.md) · [前端视觉设计规范 `DESIGN.md`](../../DESIGN.md)

---

## 1. 设计背景与三包工作区拓扑

Ello 客户端定位为运行在有状态控制面 `ello-server` 之上的**薄 GUI 投影**。在多 Bot 并行执行、跨设备连接与长时终端会话同时存在的场景下，如果前端自行维护本地业务数据库、多步任务编排器或后台重试循环，必然导致桌面端、Web 端与 `ello` CLI 看到的状态互相打架。

因此，`client/` 严格遵守三条物理边界：
1. **零本地业务库**：客户端不嵌入 SQLite，也不直接读写磁盘上的 `<session_id>.v4.jsonl` 或 `MEMORY.md`；
2. **零渲染层原生重依赖**：不在 Electron 渲染层或主进程引入 `node-pty`，所有真 PTY 终端统一驻留在 `ello-server`（或远端 `ello-node`）并通过二进制 WebSocket 投射；
3. **零前端业务状态机**：会话调度、权限判定、工作项状态流转、委派续跑与消息重试全部由 `ello-server` 执行，前端只负责状态投影、即时交互输入与人工审批拍板。

`client/pnpm-workspace.yaml` 统一管理三个职责正交的内部包（核心技术栈：**React `19.3.0`**、**React Compiler `1.0.0`**、**Vite `8.3.5`**、**TypeScript `5.9.3`**、**Tailwind CSS `4.3.3`**、**React Router `8.5.0`**、**TanStack Query `5.108.4`**、**Zustand `5.0.16`**、**Electron `40.10.6`**）：

| 工作区包 | 目录路径 | 运行环境 | 核心工程职责 |
| :--- | :--- | :--- | :--- |
| **`@ello/desktop-contract`** | `client/packages/desktop-contract` | 纯类型与常量（双端共享） | 声明主进程与渲染器之间的 **34 条 `DesktopInvokeMap`** 请求通道与 **10 条 `DesktopEventMap`** 事件通道、载荷类型、`createElloDesktopBridge` 工厂及缩放边界常数；零 Node/DOM 运行时开销，编译输出 ESM + CJS 双格式供 Preload 内联 |
| **`@ello/desktop-electron`** | `client/packages/desktop-electron` | Electron `40.10.6` 主进程 + 沙箱 Preload | 负责 `$ELLO_HOME/run/server.json` 服务发现与内置 `ello-server` 托管自启、macOS `44px` 无框红绿灯校准、双 Preload 沙箱桥、`DesktopTokenStore` 凭据隔离、`DesktopApiProxy` 零 Base64 二进制代理、`WebContentsViewPool` + 6-LRU 网页预览池、`ElectronDebuggerLease` CDP 租约与 `HostBridgeClient` 同屏联动 |
| **`@ello/app`** | `client/packages/app` | Web 浏览器 & Electron 渲染进程 | 统一的 React 19 工作台界面，包含 14 个业务 Feature 包、17 组共享 UI 组件（含 `layouts/chrome/`、`provider-quota/`、`bot-avatar/`、Radix UI 原语）、`openapi-fetch` 强类型客户端、双通道 SSE 同步桥、TipTap `3.35.1` 多模态输入器、Streamdown `2.7.1` 流式渲染、`@pierre/diffs` `1.7.3` 代码审阅与 `@xterm/xterm` `6.0.0` / `ghostty-web` `0.4.0` 终端视图 |

### `AppProvider.tsx` 根级挂载顺序

`@ello/app` 在 `src/app/AppProvider.tsx` 中按严格由外向内的依赖顺序装配全局上下文：

```text
ErrorBoundary (MainErrorFallback)
  └─ TooltipProvider (delayDuration=280ms, skipDelayDuration=350ms)
       ├─ ThemeEffect（同步 dark/light/system、字号缩放、Bot 底板 OKLCH 微光与桌面 nativeTheme）
       ├─ ConnectionProvider（管理当前主机 ConnectionSession、独立 QueryClient 与双通道 SSE）
       │    └─ ConnectionGate（首次握手 / 401 吊销重配对 / 离线退避门控；连通后挂载 AppRouter）
       ├─ Toaster（Sonner 轻量反馈提示，--z-toast: 70）
       └─ Announcer（全局 aria-live 屏幕阅读器播报区）
```

---

## 2. 单向依赖防线与 14 个 Feature 包出口隔离

随着工作台涵盖会话、审批、代码审阅、真 PTY 终端、网页预览板、自动化与用量统计等多个子系统，若任由跨模块深层互相引用，组件树会迅速退化为网状耦合。`@ello/app` 在 ESLint 中通过 `import-x/no-restricted-paths` 与 `no-restricted-imports` 强制执行自顶向下的单向依赖规则：

```mermaid
flowchart TD
  App["src/app/* (路由拼装 Root / SessionWorkbench / 全局快捷键)"]
  Features["src/features/<name>/index.ts (14 个独立业务域包 · 唯一公开出口)"]
  SharedUI["src/components/* & src/hooks/* (无业务耦合的壳层与通用组件)"]
  Core["src/store/* (8 个全局 Zustand Store + 纯函数分屏引擎)"]
  Infra["src/lib/* & src/utils/* & src/config/* (API 客户端 / 桌面桥 / 双语 / 主题 / 键位)"]

  App --> Features
  App --> SharedUI
  App --> Core
  Features --> SharedUI
  Features --> Core
  Features --> Infra
  SharedUI --> Core
  SharedUI --> Infra
  Core --> Infra
```

**四条机械拦截规则（`pnpm --dir client lint` 零警告阻断）**：
1. **跨 Feature 严禁深层导入**：`no-restricted-imports` 硬性拦截一切 `@/features/*/*` 路径。一个 Feature 需要暴露给外部路由或其他模块的组件与 Hook，必须显式写入自身的 `src/features/<name>/index.ts`；Feature 内部文件之间一律使用相对路径。
2. **共享层严禁反向依赖**：`components/`、`hooks/`、`lib/`、`store/`、`utils/`、`config/` 严禁导入 `features/*` 或 `app/*`；跨业务面板的拼装统一上移至 `src/app/routes/*` 通过 props 或插槽完成。
3. **基础设施层不依赖状态层**：`src/lib/` 严禁反向导入 `src/store/`，确保 API 传输层、错误码解析、桌面桥接与快捷键纯函数可独立在 Node 环境下运行单测。
4. **测试夹具物理隔离**：`src/testing/**`（含 `fake-backend.ts`）仅允许 `*.test.ts(x)` 与 `*.stories.tsx` 导入，严禁进入任何生产构建产物。

### 全部 14 个 Feature 业务包与公共出口清单

| Feature 包 | 核心公开出口（`src/features/<name>/index.ts`） | 职责边界 |
| :--- | :--- | :--- |
| **`approvals`** | `LiveDeckOverlay`、`DeckDialog`、`InSessionDecisionCard`、`LiveDecisionCard`、`DecisionInputBlock`、`SessionTasksBar`、`ScrolledAwayDecisionPill`、`ApprovalCallCard`、`SoulEditProposalCard`、`useAttention` | 全局唯一「一叠」工作项审阅台、对话流内联决策卡（Scheme A）与 `.security-surface` 工具权限审批卡 |
| **`automations`** | `AutomationsView`、`NewAutomationDialog` | Cron / Interval / Event 常驻自动化规则、一次性条件等待与运行记录抽屉 |
| **`bots`** | `BotConfigView`、`LiveBotConfigView`、`BotConfig{General,Engine,Permissions,Memory,Soul,Connectors}Section`、`useLiveBotConfig` | 单 Bot 配置与记忆编辑器（通用资料、引擎模型、权限档位、两层记忆、`SOUL.md` 乐观锁与连接器授权） |
| **`code-review`** | `CodeBrowserPanel` | 文件树浏览、定高代码阅读器与基于 `@pierre/diffs` 的行级 `code_comments` 批注面板 |
| **`connection`** | `ConnectionProvider`、`ConnectionGate`、`ConnectionBanner`、`HostSwitcher`、`ConnectionSession`、`ChangeSyncBridge`、`useBootstrap`/`useBots`/`useSessions`/`useSession`/`useSessionDelegations`/`useWorkItems` 等 Query Hooks | 每主机代际隔离会话、Global/Session 双通道同步桥、工作台指令分发器与服务端实体 Query Hooks |
| **`connectors`** | `ConnectorsView` | 飞书、QQ 与 GitHub 外部连接器配置、白名单与按 Bot ACL 授权管理 |
| **`home`** | `AllBotsCanvas`、`LiveAllBotsCanvas`、`BotSwimlaneCard`、`AttentionShortcutStrip`、`NewBotDialog`、`AddProjectDialog`、`CommandPaletteDialog` | 首页 `/` 所有 Bot 泳道画布、置顶待拍板快捷条、Bot 文件夹分组、新建 Bot/项目弹窗与 `⌘K` 命令面板 |
| **`mission-control`** | `MissionControlPage`、`MissionControlFilterBar`、`MissionControlRow`、`WorkItemPrBadge`、`WorkItemStatusGlyph`、`ProgressRing` | 全局扁平工作项列表分诊台（多维过滤、PR 状态徽章，点击行仅聚焦并唤起全局一叠，绝不直接改状态） |
| **`notifications`** | `NotificationHost`、`NotificationSinkContext`、`useNotificationPermission` | 未读口径汇总、免打扰与 P0 穿透判定、原生桌面通知触发与点击定位 |
| **`session`** | `SessionView`、`NewSessionView`、`SessionComposer`、`Composer`、`ContextPopover`、`LiveDelegationPill`、`LiveDelegationPopover`、`LiveDelegationPeekPane`、`DelegatedSessionPeekPane`、`Markdown`、`useSideChatStore` | 单会话对话流、纯净多模态 TipTap 输入器、底部实时委派胶囊与右侧按需单流队友围观面板 |
| **`sessions`** | `LiveBotOverviewPage`、`BotOverviewPage`、`BotOverview{Chats,Items,About}Tab`、`SessionThumbnailCard`、`DeleteBotDialog`、`CreateWorktreeDialog`、`SessionHandoverDialog`、`ResetHomeChatDialog` | 单 Bot 4 页签概览页（`/b/:botId`）、静态会话缩略图卡片与 Bot/会话生命周期管理弹窗 |
| **`settings`** | `SettingsPage`、`ShortcutsDialog`、`AgySignInCard` | 全页 8 活跃分区设置中心（含 5 个兼容路由别名、跨分区全文搜索与窄屏顶部紧凑条）及快捷键速查框 |
| **`usage`** | `LiveUsageSection`、`UsageSection`、`UsageTrendCard`、`UsageHeatmap`、`UsageProviderMixCard`、`UsageLimitsCard`、`UsageBreakdownTable`、`useLiveUsage` | 内嵌于 `/settings/usage` 的 Token 与参考成本趋势、44 周活跃热力图、模型结构分布与限额监控 |
| **`workspace-panel`** | `SplitWorkbenchCanvas`、`LiveSideQuestionPane`、`SideQuestionPane`、`SideQuestionFoldRow`、`BrowserTab`、`BrowserHandoffBanner`、`TerminalTab`、`PtyTerminalPane`、`TerminalPortPill`、`MarkdownRichPreview`、`PromptContextTab`、`usePtyStore` | 每会话 1–4 格二叉树分屏画布、`/btw` 旁问面板、轻量网页预览板、WebGL/`ghostty-web` 终端面板、Markdown 预览与上下文透视 |

---

## 3. 八条注册路由、三层变焦与 `SessionWorkbench` 恒定树位置保活

`@ello/app` 使用 `createHashRouter`（`src/app/AppRouter.tsx` + `src/config/paths.ts`）以同时适配 Electron 打包态 `file://` 协议与纯 Web 静态托管。全站共注册 **8 条路由**，统一由 `RootRoute`（`src/app/routes/Root.tsx`）包裹在 `[data-bot-floor]` 环境底板（`--floor`）与圆角主纸面（`--paper`）之中：

```mermaid
flowchart LR
  subgraph Shell["Root.tsx 桌面主壳层 (--floor 底板 + --paper 圆角纸面)"]
    Sidebar["LiveAppSidebar (72px / 272px) + LiveProviderQuota"]
    TopBar["LiveTopBar (44px 后退前进 + 无框 > 面包屑)"]
    Deck["全局唯一浮层 LiveDeckOverlay (--z-deck: 30)"]
    KeepAlive["恒定 DOM 槽位 SessionWorkbench (离开 /s/:sid 时置 w-0 h-0 inert)"]
  end

  subgraph Zoom["三层变焦工作区 (⌘↑ / ⌘↓ 逐级 · ⌘⇧H / ⌘⇧L 直达)"]
    R1["/ (LiveAllBotsCanvas 所有 Bot 画布)"]
    R2["/b/:botId (LiveBotOverviewPage 单 Bot 四页签)"]
    R3["/s/:sessionId (激活 KeepAlive 分屏工作台)"]
    R1 <--> R2
    R2 <--> R3
  end

  subgraph Pages["全局视图与全页设置"]
    R4["/new (NewSessionView)"]
    R5["/mission-control (MissionControlPage)"]
    R6["/automations (AutomationsView)"]
    R7["/connectors (ConnectorsView)"]
    R8["/settings/:tab? (SettingsPage · 8 活跃分区 + 5 别名)"]
  end

  Sidebar --> Zoom
  TopBar --> Zoom
  KeepAlive --- R3
  Sidebar --> Pages
  Deck -.-> Zoom
  Deck -.-> Pages
```

### 3.1 八条注册路由精确职责真值表

| 路由路径 | `RouteKind` | 路由组件 | 视图结构与关键交互约束 |
| :--- | :--- | :--- | :--- |
| `/` | `home` | `Index.tsx` → `LiveAllBotsCanvas` | **所有 Bot 总览画布**：顶部置顶 `AttentionShortcutStrip` 待拍板快捷条，支持 `bot_folders` 分组折叠/重命名，按 Bot 泳道展示最多 3 张 `184×116px`（`overview` 档）静态会话缩略图；视口 `>= 1440px` 自动展开双列泳道（列下限 `672px`） |
| `/b/:botId` | `bot` | `Bot.tsx` → `LiveBotOverviewPage` | **单 Bot 四页签概览页**（`?tab=chats\|items\|memory\|about`，定义于 `bot-overview-types.ts`，无右侧独立检查器栏）：<br>① `chats`：首张主对话卡（`home` `292×150px`）+ 活跃子会话卡（`active` `220×136px`），按 `asking > unread > running > quiet` 排序，**仅消费 `SessionView` 列表投影字段，零 `/records` 额外请求**；<br>② `items`：该 Bot 名下扁平工作项列表，点击唤起全局一叠；<br>③ `memory`：内嵌双栏 `LiveBotConfigView`，管理 `SOUL.md` 乐观锁与两层 `MEMORY.md` / `memory/<topic>.md`；<br>④ `about`：内嵌单栏 `LiveBotConfigView`，配置通用信息、引擎模型、权限档位、项目目录、连接器与启停/静音开关 |
| `/s/:sessionId` | `session` | `Session.tsx` + `SessionWorkbench.tsx` | **单会话分屏工作台**：主分屏为 `SessionView`（纯净多模态 Composer 不挂审批表单；对话流原位挂载 `LiveDecisionCard`，顶部配 `SessionTasksBar` 与滚离胶囊 `ScrolledAwayDecisionPill`，Composer 上方 `8px` 并排挂载 `LiveDelegationPill`）；辅分屏按需挂载 `CodeBrowserPanel`、`TerminalTab`、`BrowserTab`、`LiveSideQuestionPane`（`/btw`）、`LiveDelegationPeekPane`、`MarkdownRichPreview` 或 `PromptContextTab` |
| `/new` | `new` | `NewChat.tsx` → `NewSessionView` | **显式新建会话页**：支持 `?botId=` 锁定归属 Bot，首条消息发出后才创建真实会话并跳转 `/s/:sessionId`，杜绝空白幽灵会话 |
| `/mission-control` | `mission-control` | `MissionControl.tsx` → `MissionControlPage` | **全局工作项纯列表分诊台**（居中 `max-w-[1000px]`）：支持按 Bot、状态、优先级过滤；无建单按钮，点击任意行仅聚焦并唤起 `LiveDeckOverlay` |
| `/automations` | `automations` | `Automations.tsx` → `AutomationsView` | **自动化中心**：管理定时（Cron/Interval）、事件触发规则与一次性条件等待，支持侧滑抽屉查看历史运行记录 |
| `/connectors` | `connectors` | `Connectors.tsx` → `ConnectorsView` | **连接器中心**：管理飞书、QQ、GitHub 连接器凭据、通信白名单与 Bot 访问控制列表 |
| `/settings/:tab?` | `settings` | `Settings.tsx` → `SettingsPage` | **全页 8 活跃分区设置中心**（进入时隐藏 `LiveAppSidebar` 与 `LiveTopBar`，铺设单轨 `272px` `SettingsNav` + 跨分区全文搜索，`< 960px` 切换顶部 `44px` 紧凑条；按 `Esc` 恢复 `previousWorkspaceRoute`）：<br>• **工作台（5 项）**：`general`（通用与快捷键）、`appearance`（外观主题与底色微光）、`terminal`（终端字体与渲染器）、`workspaces`（项目与工作目录）、`engines`（四引擎、模型与技能）；<br>• **服务与用量（3 项）**：`notifications`（通知与免打扰）、`usage`（宽幅 `max-w-[960px]` `LiveUsageSection`）、`connections`（主机连接与服务诊断）；<br>• **5 个向后兼容路由别名**（`resolveCanonicalSettingsTab`）：`shortcuts`/`search` → `general`，`models`/`agents` → `engines`，`status` → `connections` |

### 3.2 `Root.tsx` 恒定 DOM 位置 `inert` 保活机制

在研发工作流中，用户经常在 `/s/:sessionId` 里开着 WebGL 终端跑编译、开着代码 Diff 写批注，中途按 `⌘⇧U` 去 `/mission-control` 批一张工作项，或按 `⌘,` 去 `/settings/usage` 看一眼 Token 消耗，几秒后再切回来。如果采用常规路由切换卸载子树，会导致三大破坏性后果：WebGL 终端画布上下文销毁重排、代码阅读器与长对话滚动条丢失、Electron 原生 `WebContentsView` 反复触发解绑与重算闪烁。

为此，`Root.tsx` 将 `SessionWorkbench` 固定挂载在组件树同一层级（`data-testid="bots-workspace-pane"`），不随 React Router `<Outlet />` 卸载：
1. **离开会话路由时零卸载休眠**：当活跃路由从 `/s/:sessionId` 切往其余 7 条路由时，外层容器切换为 `w-0 h-0 overflow-hidden inert`，并通过 `PaneActiveContext` 向子树广播 `isActive = false`；`BrowserTab` 立即通知主进程摘除原生 `WebContentsView` 防止穿透遮挡，而 `TerminalTab` 的 xterm 实例与 DOM 树完整保留在内存中；
2. **返回时零重挂载瞬切**：切回同一 `/s/:sessionId` 时移除 `inert` 并恢复 `isActive = true`，终端光标、未提交草稿与分屏比例在 `0ms` 内原位呈现；
3. **实体删除自动回收**：`Root.tsx` 订阅 Bot 与会话存活状态，一旦保活中的 `keptSessionContext` 所属会话或 Bot 被删除/归档，立即清空保活引用并触发 `registerWorkbenchTabDisposer` 释放对应的 PTY 与网页视口资源。

---

## 4. 全部 14 个 Zustand Store 职责边界与持久化策略

服务端实体（Bot、会话、消息节点、工作项、审批单、自动化、连接器）严禁复制进 Zustand，统一归每主机独立的 TanStack `QueryClient` 管理。客户端本地交互状态与视图偏好拆分为 **`src/store/` 下 8 个全局 Store** 与 **6 个 Feature/组件级局部 Store**（另配 1 个非 Zustand 的纯内存有界 LRU Map）：

### 4.1 `src/store/` 八个全局核心 Store

| Store 文件 | 持久化策略 | 核心状态与严格职责边界 |
| :--- | :--- | :--- |
| **`store/connection.ts`** | 纯内存 | 连接握手状态机（`connecting` / `live` / `offline` / `unauthorized`）、指数退避倒计时、`/v1/health` 快照、乐观待发消息队列 `outgoing` 与已落盘映射 `deliveredClientMap`；**严禁存储任何明文 Bearer Token** |
| **`store/prefs.ts`** | `localStorage['ello.prefs']`（schema `VERSION = 6`，变更字段须同步 `public/theme-boot.js`） | 主题（默认 `dark` / `light` / `system`）、界面语言（`zh-CN` / `en`）、字号缩放（`12–18px`）、Bot 底板微光 `botFloor`（`{ enabled, hue, chroma }`）、发送键模式、侧栏折叠/排序、免打扰偏好、多主机非敏感书签 `hostProfiles`、终端偏好（含 `xterm` / `ghostty` 渲染引擎切换） |
| **`store/overlays.ts`** | 纯内存 | 全局模态弹窗 `dialog`、全局唯一 `deck` 浮层队列与单调开闭序号（`openSeq` / `deckCloseSeq` / `lastClosedDeckItemId`，自动过滤 `inb_*` 非工作项 ID）、`settingsTab`（13 个 slug 含 5 别名）与 `previousWorkspaceRoute`、**`nativeBrowserOccludedCount` 原生网页视口遮挡引用计数**、跨组件动作信号（`⌘W` 关标签、`browserNavRequest`、`newBotOfferDraft`） |
| **`store/nav-history.ts`** | 纯内存 | 顶栏 `← / →` 应用内路由历史栈（上限 `100` 条、相邻同路径去重）及跨 Electron IPC / 键盘快捷键 / 鼠标侧键的 `createNavHistoryTriggerGuard` 防双触发守卫 |
| **`store/composer-drafts.ts`** | 纯内存 | 按 `sessionId` 或工作项草稿键隔离的未发送富文本、代码行引用芯片、网页元素批注与本地图片预览 URL（淘汰或清空时自动调用 `URL.revokeObjectURL` 防泄漏） |
| **`store/delegation-visibility.ts`** | `localStorage['ello.session.delegationVisibility']`（按主机隔离，120 条有界 LRU） | 父会话底部委派胶囊 `LiveDelegationPill` 的条目可见性过滤、用户发送新指令后的翻篇水位线与已完成委派收起状态 |
| **`store/stream-buffer.ts`** | 纯内存 | 按 `sessionId` 组织的 Per-Session SSE 实时流式响应缓冲（`StreamBuffer`）与运行期错误（`StreamRunError`）；通过 `requestAnimationFrame` 合帧批量刷入 React，终态由落盘记录对齐后清退 |
| **`store/workbench.ts`** | 200ms 防抖写入 `localStorage['ello.workbench.spaces.v3']` | 每会话独立二叉树分屏工作台状态 `spacesByKey`、后台自动铺场横幅通知、标签卸载回调注册表 `registerWorkbenchTabDisposer`，以及有界 LRU 折叠态（`500` 条）与滚动位置（`200` 条） |

### 4.2 六个局部 Zustand Store 与一个内存浏览器会话池

| 文件路径 | 类型与持久化 | 职责边界 |
| :--- | :--- | :--- |
| `components/announcer/announce-store.ts` | Zustand · 纯内存 | 全局无障碍 `aria-live` 屏幕阅读器排队播报队列 |
| `components/layouts/chrome/chrome-shell-state.ts` | Zustand · 纯内存 | 推开式侧栏 `collapsed` / `hover-peek` / `pinned` 瞬时悬停、菜单锁展与收起防重弹状态 |
| `features/session/components/transcript/side-chat-store.ts` | Zustand · 纯内存 | `/btw` 旁问对话轮次、独立模型覆盖（`SideChatModelOverride`）、StrictMode 启动去重与旁问内联审批态 |
| `features/session/components/transcript/transcript-state.ts` | Zustand · 纯内存 | 对话流内记忆整理运行态与 Diff 摘要、续跑提示覆写及局部工具组展开态 |
| `features/sessions/model/workbench-worktrees.ts` | Zustand · 纯内存 | 侧栏工作树与 Bot 列表纯视图过滤开关（`hideBotWorkspaces` / `hidePausedBots` / `hideSleepingWorktrees`） |
| `features/workspace-panel/model/pty-store.ts` | Zustand · 纯内存 | 单个终端标签页内的多子窗格分屏树（`MAX_PANES_PER_TAB = 4`、水平/垂直切分、活跃子进程标签） |
| `features/workspace-panel/model/browser-session-store.ts` | 纯内存有界 Map（**非 Zustand**，32 条 LRU） | 按 `browserTabId` 缓存轻量网页预览板的子标签列表、地址栏历史栈与 `controlOwner` / `controlEpoch` 控制权快照 |

**React Compiler 1.0 消费规范**：`client/packages/app/vite.config.ts` 启用了 `babel-plugin-react-compiler`。组件内读取 Zustand 必须订阅最小原子切片（如 `useOverlaysStore((s) => s.deck)` 或封装好的原子 Hook），事件回调与非 React 模块统一调用 `getXxxState()` / `getXxxActions()`，既避免无关重渲染，也无需在业务组件中手写大量防御性 `useMemo` / `useCallback`。

---

## 5. `workbench-layout.ts` 单一二叉树分屏引擎

每个会话（`/s/:sessionId`）都拥有一套互不干扰的分屏工作台。为彻底杜绝可变树引用引发的标签重复、空窗格残留或把主对话意外关掉，`src/store/workbench-layout.ts`（搭配 `src/store/workbench-space-sync.ts`）将分屏布局实现为**零 React/DOM 依赖的不可变纯函数二叉树引擎**。

### 5.1 树节点代数结构与几何不变量

布局树由两类判别联合节点构成：
- **叶节点 `WorkbenchGroupNode`（`kind: 'group'`）**：持有非空有序 `tabs: readonly WorkbenchTabId[]` 与当前激活标签 `active: WorkbenchTabId`（`active` 必须属于 `tabs`）；
- **内部切分节点 `WorkbenchSplitNode`（`kind: 'split'`）**：持有切分方向 `dir: 'row' | 'col'`、分割比例 `ratio`（钳制在合理区间支持双击复位 `0.5`）以及左右/上下两棵子树 `first` 与 `second`。

引擎在每一次纯函数变换（打开标签、拖拽分屏、移动标签、关闭标签）后强制维持四条结构不变量：
1. **四格容量上限与最小可读尺寸**：单个会话空间最多允许 **`MAX_PANES = 4`** 个叶节点分屏，且每个叶节点受 **`MIN_PANE_WIDTH = 320`**（px）与 **`MIN_PANE_HEIGHT = 200`**（px）约束；当窗格数已达上限或容器尺寸不足以继续切分时，新打开的工具面板自动并入目标现有分屏组并激活，绝不挤爆小屏布局。
2. **主对话页签受保护不可关闭**：展示当前会话主对话流的根标签拥有受保护标记，`closeTab` 纯函数遇到受保护主对话标签直接保持原节点不变；`⌘W` 快捷键仅关闭右侧工具标签或辅分屏组。
3. **空组自动向兄弟节点折叠**：当某个辅分屏组的最后一个工具标签被关闭时，父级 `split` 节点自动坍缩并由另一侧兄弟子树无缝接替父节点位置，树中永远不存在 `tabs.length === 0` 的僵尸空窗格。
4. **跨组同实体唯一与持久化白名单清洗**：`workbench-space-sync.ts` 确保同一个文件 Diff、`terminal_id`、`browserTabId` 或 `/btw` `side_id` 在同一会话分屏树中只出现一次（重复打开自动聚焦已有所在窗格）；写入 `localStorage['ello.workbench.spaces.v3']`（200ms 防抖）及冷启动恢复时，按白名单剔除 `home`、`draft`、`launcher` 等瞬态伪标签，并在标签销毁时触发 `registerWorkbenchTabDisposer` 同步释放底层终端连接与原生网页视口。

---

## 6. 关键工程取舍

| 决策维度 | 当前工程方案 | 常见备选路线 | 取舍理由与收益代价 |
| :--- | :--- | :--- | :--- |
| **客户端状态厚度** | **薄 GUI 投影 + 服务端集中状态机**（所有业务实体归 `QueryClient`，前端零 SQLite） | 胖客户端本地 SQLite 同步引擎（Local-First CRDT / 双端离线写库） | 放弃无服务端进程时的纯前端离线编辑；换来桌面端、Web 端与 `ello` CLI 共享同一套权限校验、SQLite 事务约束与 SSE 事件流，彻底消除多端状态分叉与双份业务逻辑维护成本 |
| **跨路由工作台保活** | **`Root.tsx` 恒定 DOM 槽位 + `w-0 h-0 inert` + `PaneActiveContext`** | 随 React Router 路由切换卸载并在返回时从缓存重建组件树 | 承担最多 1 个当前活跃会话工作台常驻内存的轻量开销，并需显式通知原生 `WebContentsView` 在失活时摘除视口；换来切去总控台/设置页再切回时 WebGL 终端、代码滚动位与输入草稿 `0ms` 无损恢复 |
| **分屏布局模型** | **每会话独立 4 格上限纯函数二叉树（`workbench-layout.ts`）** | 任意多格浮动停靠窗口（IDE 级无限自由 Dock 网格） | 放弃超过 4 格的任意嵌套网格；换来 `720px–1600px` 视口下每格严格满足 `320×200px` 可读下限、键盘焦点循环可预测，且布局算法 100% 可在 Node 纯函数单测中穷举验证 |
| **状态库粒度** | **14 个按职责隔离的扁平 Zustand Store + React Compiler 1.0** | 单一全局巨型 Store 树 + 手写 Reselect 记忆化选择器 | 需要通过 ESLint 严格约束 `lib/` 与 `store/` 的单向引用；换来高频 60fps 流式缓冲（`stream-buffer.ts`）、200ms 防抖分屏持久化（`workbench.ts`）与瞬时侧栏悬停（`chrome-shell-state.ts`）互不触发跨树重渲染 |
