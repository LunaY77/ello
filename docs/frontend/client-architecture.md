# 前端与桌面端架构总览

本文档定义 `client/` 工作区下 `@ello/app`、`@ello/desktop-contract`、`@ello/desktop-electron` 三包的分层边界、三层变焦路由结构、React 19 + React Compiler 1.0 单向依赖规则、14 个 Feature 出口清单，以及 7 个扁平 Zustand Store 与服务端缓存的职责切分。
- **源码目录**：`client/packages/app/src/`、`client/packages/desktop-contract/src/`、`client/packages/desktop-electron/src/`
- **关联文档**：[Electron 40 桌面端实现](desktop-electron.md) · [前端数据流与实时同步](data-flow-and-realtime-sync.md) · [前端测试与调试手册](../sop/frontend-testing-and-debugging.md) · [桌面端设计规范 `DESIGN.md`](../../DESIGN.md)

---

## 1. 三包工作区拓扑与薄投影边界

Ello 客户端是构建在 `ello-server` 有状态内核之上的**薄 GUI 投影**：客户端不持有业务 SQLite 数据库，不引入 `node-pty`，也不在前端运行多步业务编排或后台重试循环。全部会话、Bot、工作项、审批、自动化、真 PTY 终端与受管浏览器状态均由 `ello-server` 统一维护，经 `/v1/*` REST、双通道 SSE 与 WebSocket 同步至前端。

`client/` pnpm workspace 由三个职责正交的内部包组成：

| 包名 | 目录路径 | 运行环境 | 核心工程职责 |
| :--- | :--- | :--- | :--- |
| **`@ello/desktop-contract`** | `client/packages/desktop-contract` | 纯类型与常量（双端共享） | 集中声明主进程与渲染层之间的 IPC 通道常量（`DESKTOP_IPC_CHANNELS`）、请求/响应载荷类型与 `ElloDesktopBridge` 契约（含冻结帧捕获 `browserCaptureFreezeFrame`），零 Node/DOM 运行时耦合 |
| **`@ello/desktop-electron`** | `client/packages/desktop-electron` | Electron 40 主进程 + 沙箱 Preload | 负责 `~/.ello/run/server.json` 服务发现与内置 `ello-server` 自动拉起、macOS `44px` 无框红绿灯校准、`api.token` / `safeStorage` 凭据隔离、HTTP/SSE 受控代理、原生 `WebContentsView` 6-LRU 视口池与冻结帧捕获、`HostBridgeClient` 同屏自动化、Dock 未读角标与原生桌面通知 |
| **`@ello/app`** | `client/packages/app` | Web 浏览器 & Electron 渲染进程 | 基于 React 19 + React Compiler 1.0 + Vite 8（`base: './'`）+ HashRouter + Tailwind CSS 4 + Radix UI + TipTap 3 + Streamdown + `@pierre/diffs` + `@xterm/xterm`（WebGL）/`ghostty-web` 的统一控制台 |

### `AppProvider.tsx` 根部装配顺序

```text
ErrorBoundary (MainErrorFallback)
  └─ TooltipProvider (delayDuration=280ms, skipDelayDuration=350ms)
       ├─ ThemeEffect（同步 light/dark/system、根字号缩放、Bot 底板微光与桌面 nativeTheme）
       ├─ ConnectionProvider（维护当前主机 ConnectionSession、独立 QueryClient 与同步流）
       │    └─ ConnectionGate（首次握手/401 吊销/离线回退门控；连通后挂载 AppRouter）
       ├─ Toaster（Sonner 轻提示）
       └─ Announcer（ARIA 无障碍实时播报）
```

---

## 2. 三层变焦路由与桌面主壳层装配

`@ello/app` 通过 `createHashRouter`（全部路径集中声明于 `src/config/paths.ts`）构建**三层变焦工作台 + 全局全页视图**，由 `src/app/routes/Root.tsx` 统一承托 `--floor` 底板（`[data-bot-floor]`）与圆角 `--paper` 主纸面：

```mermaid
flowchart TB
  subgraph RootChrome["RootRoute (src/app/routes/Root.tsx · [data-bot-floor] --floor)"]
    Sidebar["LiveAppSidebar\n(72px 收起 ↔ 272px 展开推开)\n左下角挂 LiveProviderQuota"]
    TopBar["LiveTopBar (44px)\n←/→ · 无框 > 三层面包屑 · SessionTopBarActions"]
    GlobalOverlays["全局唯一浮层与宿主页\nLiveDeckOverlay (一叠) · CommandPaletteDialog · NewBotDialog\nAddProjectDialog · NewAutomationDialog · ShortcutsDialog · NotificationHost"]
    Paper["圆角 --paper 主工作纸面 (StageReadyBanner)"]
  end

  subgraph ZoomRoutes["三层变焦路由（⌘↑ / ⌘↓ 逐级变焦 · ⌘⇧H / ⌘⇧L 直达）"]
    L1["/  IndexRoute\nLiveAllBotsCanvas\n（所有 Bot 泳道总览画布）"]
    L2["/b/:botId?tab=chats|items|about  BotRoute\nLiveBotOverviewPage\n（单 Bot 三页签：会话 / 工作项 / 关于与配置）"]
    L3["/s/:sessionId  SessionWorkbench\nSplitWorkbenchCanvas (1–4 格二叉树分屏)\n主对话 + 决策卡 + /btw + 委派围观 + 代码 + 终端 + 浏览器"]
    L1 <-->|"点 Bot / ⌘↓ · ⌘↑"| L2
    L2 <-->|"点会话 / ⌘↓ · ⌘↑"| L3
  end

  subgraph FullPageRoutes["全局全页路由（切换时 SessionWorkbench 置 w-0 h-0 inert 保活）"]
    NewChat["/new  NewChatRoute"]
    MC["/mission-control  MissionControlPage"]
    Auto["/automations  AutomationsView"]
    Conn["/connectors  ConnectorsView"]
    Settings["/settings/:tab?  SettingsPage (单轨 272px SettingsNav)\n含 /settings/usage -> LiveUsageSection"]
  end

  Sidebar --> Paper
  TopBar --> Paper
  Paper --> ZoomRoutes
  Paper --> FullPageRoutes
  GlobalOverlays -.->|"URL 不变 · 遮挡避让"| Paper
```

**路由与保活不变量**：
1. **恒定树位置保活**：`SessionWorkbench` 挂载于 `Root.tsx` 固定节点（`data-testid="bots-workspace-pane"`）；当路由离开 `/s/:sessionId`（切往 `/`、`/b/:botId`、`/mission-control`、`/automations`、`/connectors` 或 `/settings/*`）时，仅切换为 `w-0 h-0 inert` 并通过 `PaneActiveContext` 通知终端/浏览器失活，不卸载 WebGL 终端与对话状态；若对应 Bot 或会话被删除，则同步清理 `keptSessionContext`。
2. **设置页单轨替换**：进入 `/settings/:tab?` 时，隐藏工作台 `LiveAppSidebar` 与 `LiveTopBar`，由 `SettingsPage` 在同一 `--floor` 底板上铺设单轨 `272px` `SettingsNav`（窄屏 `< 960px` 切至顶部 `44px` 紧凑条），按 `Esc` 或点返回恢复 `previousWorkspaceRoute`。
3. **全局快捷键作用域守卫**：`src/app/use-global-shortcuts.ts` 严格校验当前路由类型、焦点是否位于输入/终端控件、IME 组字态与前台打开的浮层/一叠，绝不在非会话页误改隐藏分屏或吞掉浏览器/系统快捷键。

---

## 3. 目录分层、单向依赖边界与 14 个 Feature 出口清单

`@ello/app` 在编译与 ESLint 阶段通过 `import-x/no-restricted-paths` 与 `no-restricted-imports` 强制执行单向依赖与封装边界：

```text
app  ──▶  features/* (跨包仅限导入顶层 @/features/<name>)  ──▶  components / hooks / lib / store / utils / config
```

1. **禁止跨 Feature 深层导入**：`no-restricted-imports` 硬拦截任何 `@/features/*/*` 深路径，跨模块复用的能力一律经对方 `index.ts` 导出；同 Feature 内部使用相对路径导入。
2. **禁止共享层反向依赖**：`components/`、`hooks/`、`lib/`、`store/`、`utils/`、`config/` 严禁导入 `features/*` 或 `app/*`；`lib/` 严禁反向导入 `store/*`。
3. **测试隔离边界**：`src/testing/**` 仅允许测试文件、Storybook 文件与显式白名单的 Story 辅助文件引用，严禁进入生产构建产物。
4. **共享桌面壳层组件（`src/components/`）**：
   - `components/layouts/chrome/`：导出 `AppSidebar`、`LiveAppSidebar`、`TopBar`、`LiveTopBar`、`SettingsNav`、`ToggleSidebarButton` 及共享状态与常量（`CHROME_TOP_HEIGHT = 44`、`SIDEBAR_COLLAPSED_WIDTH = 72`、`SIDEBAR_EXPANDED_WIDTH = 272`）；
   - `components/provider-quota/`：导出 `LiveProviderQuota`、`ProviderQuotaApiProvider`、`ProviderQuotaPopover`、`ProviderQuotaTrigger` 与额度映射器；
   - `components/bot-avatar/`：导出 `BotAvatar`、`BotAvatarPicker`、`BOT_AVATAR_PRESETS`（9 枚预设）、安全白名单解析器与 OKLCH 主色提取器 `avatar-hue.ts`。

### 全部 14 个 Feature 业务包与公共出口清单

| Feature 包 | 核心对外出口（`src/features/<name>/index.ts`） | 职责定位 |
| :--- | :--- | :--- |
| **`approvals`** | `LiveDeckOverlay`、`DeckDialog`、`InSessionDecisionCard`、`LiveDecisionCard`、`DecisionInputBlock`、`SessionTasksBar`、`ScrolledAwayDecisionPill`、`ApprovalCallCard`、`SoulEditProposalCard`、`useAttention` | 全局唯一一叠审阅台、会话内决策卡与安全审批卡 |
| **`bots`** | `BotConfigView`、`LiveBotConfigView`、`BotConfig{General,Engine,Permissions,Memory,Soul,Connectors}Section`、`useLiveBotConfig` | 单 Bot 完整配置视图（通用、引擎、权限、两层记忆、SOUL 乐观锁与连接器授权） |
| **`code-review`** | `CodeBrowserPanel` | 定高虚拟切片代码阅读器、文件树抽屉与 `@pierre/diffs` 行级代码批注 |
| **`connection`** | `ConnectionProvider`、`ConnectionGate`、`ConnectionBanner`、`HostSwitcher`、`ConnectionSession`、`ChangeSyncBridge`、`useBootstrap`/`useBots`/`useSessions`/`useSession`/`useSessionDelegations`/`useWorkItems` 等 Query Hooks | 每主机代际隔离连接会话、双通道实时同步、跨工作台指令分发与全量 Query 钩子 |
| **`connectors`** | `ConnectorsView` | 飞书、QQ 与 GitHub 外部连接器配置、白名单与 Bot 授权管理 |
| **`home`** | `AllBotsCanvas`、`LiveAllBotsCanvas`、`BotSwimlaneCard`、`AttentionShortcutStrip`、`NewBotDialog`、`AddProjectDialog`、`CommandPaletteDialog` | 首页 `/` 所有 Bot 泳道总览画布、新建 Bot/项目弹窗与 `⌘K` 命令面板 |
| **`mission-control`** | `MissionControlPage`、`MissionControlFilterBar`、`MissionControlRow`、`WorkItemPrBadge`、`WorkItemStatusGlyph`、`ProgressRing` | 全局工作项分诊台（多 Bot 筛选、全 3 层 `Needs you` 顶层浮出，点击聚焦并唤起一叠） |
| **`notifications`** | `NotificationHost`、`NotificationSinkContext`、`useNotificationPermission` | 三级注意力过滤、免打扰判定与原生桌面通知跳转分发 |
| **`session`** | `SessionView`、`NewSessionView`、`SessionComposer`、`Composer`、`ContextPopover`、`LiveDelegationPill`、`LiveDelegationPopover`、`LiveDelegationPeekPane`、`DelegatedSessionPeekPane`、`Markdown`、`useSideChatStore` | 单会话对话时间线、纯净多模态输入器、底部活态委派胶囊与右侧按需单流委派围观 |
| **`sessions`** | `LiveBotOverviewPage`、`BotOverviewPage`、`BotOverview{Chats,Items,About}Tab`、`SessionThumbnailCard`、`DeleteBotDialog`、`CreateWorktreeDialog`、`SessionHandoverDialog`、`ResetHomeChatDialog` | 单 Bot 概览页（`/b/:botId` 三页签与会话缩略卡）及 Bot/会话生命周期弹窗 |
| **`settings`** | `SettingsPage`、`ShortcutsDialog`、`AgySignInCard` | 全页 `12+1` 设置中心（含跨分区全文搜索与窄屏紧凑条）及快捷键面板 |
| **`usage`** | `LiveUsageSection`、`UsageSection`、`UsageTrendCard`、`UsageHeatmap`、`UsageProviderMixCard`、`UsageLimitsCard`、`UsageBreakdownTable`、`useLiveUsage` | 内嵌于 `/settings/usage` 的真实 Token/估算成本趋势、44 周活跃热力图与供应商限额分析 |
| **`automations`** | `AutomationsView`、`NewAutomationDialog` | Cron/Interval/Event 常驻自动化与一次性条件等待管理 |
| **`workspace-panel`** | `SplitWorkbenchCanvas`、`LiveSideQuestionPane`、`SideQuestionPane`、`SideQuestionFoldRow`、`BrowserTab`、`BrowserHandoffBanner`、`TerminalTab`、`PtyTerminalPane`、`TerminalPortPill`、`MarkdownRichPreview`、`PromptContextTab`、`StageReadyBanner`、`usePtyStore` | 每会话 1–4 格二叉树分屏画布、`/btw` 旁问、原生/无头浏览器、真 PTY 终端池、Markdown 预览与上下文透视 |

---

## 4. 七个扁平 Zustand Store 与每会话二叉树布局引擎

客户端纯交互状态与本机偏好严格拆分为 **7 个扁平 Zustand Store**（搭配纯函数布局引擎 `workbench-layout.ts`），严禁存入任何服务端实体副本或访问令牌：

| Store 模块（`src/store/`） | 职责与核心状态 | 持久化策略 | 关键边界约束 |
| :--- | :--- | :--- | :--- |
| **`overlays.ts`** | 全局模态弹窗（`dialog`）、**全局唯一 `deck` 浮层队列与开闭序号**（`openDeckItem` 自动过滤 `inb_*` 非工作项 ID、`scopedQueue` 锁定筛选队列、`lastClosedDeckItemId` 供列表恢复焦点）、全页 `settingsTab` 与 `previousWorkspaceRoute`、**`nativeBrowserOccludedCount` 原生浏览器避让计数**，以及 `⌘W`/聚焦 Composer/打开 Worktree 强类型请求序号 | 纯内存 | `openSettings` 自动关闭弹窗与一叠并记录返回路径；关闭一叠不修改 URL |
| **`workbench.ts` + `workbench-layout.ts`** | **每会话独立二叉树分屏布局引擎**（叶节点 `group` 持非空有序 `tabs` 与 `active`，内部节点 `split` 持 `dir: 'row' | 'col'` 与 `ratio`；单会话上限 `MAX_PANES = 4`，单格最小 `MIN_PANE_WIDTH = 320` × `MIN_PANE_HEIGHT = 200`；主对话受保护叶节点永不可关闭，空组自动向兄弟折叠）、工具标签元数据、自动铺场提示 `StageReadyNotice` 及有界 LRU 折叠态（`500`）/滚动位（`200`） | 200ms 防抖写入 `localStorage`（启动按白名单清洗瞬态标签，不保留 `home`/`launcher`/`draft`） | 布局纯函数零 React/DOM 副作用；删除 Bot/会话或租约到期时经 `registerWorkbenchTabDisposer` 统一回收浏览器与 PTY 资源 |
| **`prefs.ts`** | 主题（`light/dark/system`）、双语（`zh-CN/en`）、字号缩放（`12–18px`）、**`botFloor`（`{ enabled, hue, chroma }` 驱动 `[data-bot-floor]` 环境微光并供 `public/theme-boot.js` 首帧恢复）**、侧栏折叠与排序、折叠分组 ID、免打扰配置、非敏感多主机书签（`hostProfiles`）及终端偏好（含 `xterm` / `ghostty` 渲染器开关） | `localStorage['ello.prefs']`（改 schema 版本时必须同步 `public/theme-boot.js`） | 严禁写入任何 Bearer Token；与跨设备同步的服务端配置清晰分离 |
| **`connection.ts`** | 当前连接目标、握手阶段（连接中/在线/重连倒计时/401 吊销）与代际号 | 纯内存 | 切主机时整体重置；严禁存凭据 |
| **`stream-buffer.ts`** | 按 `session_id` 组织的 Per-Session SSE 高频流式增量与待发幂等对账队列 | 纯内存 | 已落盘历史记录归 `QueryClient`，到达终态即原子替换裁剪 |
| **`composer-drafts.ts`** | 按会话隔离的未发富文本草稿、代码批注芯片、网页批注与图片附件 | 纯内存（有界容量） | 淘汰或清空自动调用 `URL.revokeObjectURL` 防内存泄漏 |
| **`nav-history.ts`** | 顶栏 `← / →` 应用内导航历史栈（上限 `100` 条、连续同路径去重），配合 `matchNavHistoryShortcut` 与鼠标侧键 | 纯内存 | 回退时跳过已删除实体；全局一叠打开时优先关闭一叠 |

**React Compiler 1.0 协同约定**：`client/packages/app/vite.config.ts` 通过 `@rolldown/plugin-babel` 启用 `babel-plugin-react-compiler`。组件内读取 Store 一律使用原子 selector Hook（如 `useDeckOverlay()`、`useBotFloorPrefs()`），组件树外调用 `getXxxState()` / `getXxxActions()`，严守渲染纯度而不手写冗余 `useMemo` / `useCallback`。
