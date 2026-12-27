# 02 · 桌面壳层、三层变焦导航与全局快捷键

## 1. 设计背景与边界

当一名工程师同时调度十几个命名 Bot、几十条活跃开发会话以及内嵌的终端、代码审阅和网页预览面板时，传统的「左侧固定聊天列表 + 右侧单层对话窗」布局会迅速暴露两个硬伤：一是缺乏宏观态势视图，无法一眼看清哪些 Bot 正在运行、哪些卡在等待拍板；二是频繁在总览页与单会话工作台之间跳转时，如果卸载工作台 DOM 树，会导致 WebGL 终端丢失渲染上下文、内置网页白屏重刷以及长对话滚动位置跳变。

本方案定义 Ello 客户端的外层窗口壳层、空间导航与键盘控制体系，覆盖范围包括：

- **桌面无框窗口几何与首帧零闪白启动**：`1200×800` 默认尺寸（最小锁定 `720×480`）、macOS `44px` 顶栏与 `54px` 红绿灯集群 `6px` 留白、主进程与 `public/theme-boot.js` 双端首帧主题/色相预注入；
- **推开式侧栏与 `bot_folders` 编排**：`72px` 收起态 / `272px` 展开态 / `hover-peek` 悬停临时展开同步机制，以及单层侧栏文件夹分组管理；
- **Finder / Linear 风格无框面包屑顶栏与 `store/nav-history.ts`**：`44px` 顶栏 `← / →` 导航、100 条去重且自动跳过已删实体的应用内历史栈；
- **三层变焦路由与 `SessionWorkbench` 恒定树位置 `inert` 保活**：从 `/`（All Bots 总览画布）→ `/b/:botId`（单 Bot 四页签概览）→ `/s/:sessionId`（单会话分屏工作区）的连续缩放，以及离开 `/s/:sessionId` 时的零销毁 DOM 保活；
- **`⌘K` 瞬开命令面板与 `lib/keymap.ts` 全局快捷键体系**。

> **明确不做什么**：单会话工作台内部的二叉树分屏算法（`store/workbench-layout.ts`）、文件编辑器与 PTY 终端实现详见 [`08-workbench-code-and-terminal.md`](./08-workbench-code-and-terminal.md)；全局色彩、字号阶梯、动效曲线与 88 组对比度静态守卫详见根目录 [`DESIGN.md`](../../DESIGN.md)。

---

## 2. 端到端业务与技术主链路

### 2.1 无框窗口几何、首帧零闪白与推开式侧栏

1. **窗口几何与红绿灯精密对齐**：
   - Electron 主进程在 `buildMainBrowserWindowOptions()`（`desktop-electron/src/electron-types.ts`）中将主窗口默认设为 `1200×800`，硬锁定最小宽高 `720×480`。
   - macOS（`darwin`）启用 `titleBarStyle: 'hiddenInset'`，设置 `MAC_TRAFFIC_LIGHT_POSITION = { x: 12, y: 14 }`（`16px` 控件高度精确居中于 `44px` 顶栏中轴 `y = 22px`）；红绿灯水平集群宽 `MAC_TRAFFIC_LIGHT_CLUSTER_WIDTH_PX = 54`（覆盖 `x: 12..66px`），在 `72px` 收起态侧栏右边界前精确留出 **`6px` 净空**，杜绝按钮叠压。
   - 建窗前主进程同步读取 `<userData>/window-theme.json` 与 `window-locale.json` 设置原生 `backgroundColor`；渲染层首帧绘制前由 `public/theme-boot.js` 同步解析 `localStorage['ello.prefs']`（schema `VERSION = 6`），提前写入 `.dark`、`[data-bot-floor]`、`--bot-hue`、`--bot-chroma` 及桌面 `setZoomFactor(fontSize / 14)`，彻底消除暗色冷启动闪白。
2. **底板与圆角纸面层次 + 推开式侧栏（`LiveAppSidebar`）**：
   - 桌面外框铺设随当前上下文 Bot 头像动态微调的底板色 `--floor`（OKLCH 低色度微光），主内容区右侧与底部留出 `10px` 边距，内部包裹 `--radius-paper: 14px` 圆角纸面 `--paper`（暗色 `#1a1a1d`、亮色 `#ffffff`）与 `--paper-lift` 描边微阴影。
   - 侧栏收起态固定宽 **`72px`**（全部图标与头像严格对齐 `x = 36px` 垂直中轴），展开态标准导航宽 **`272px`**（支持在 `200–360px` 范围内拖拽微调，左下角常驻自适应形态的 `LiveProviderQuota` 多供应商额度组件）。
   - **同帧 `hover-peek` 同步**：收起侧栏后鼠标移入边缘触发临时展开预览时，局部 Store `components/layouts/chrome/chrome-shell-state.ts` 在同一 React 渲染帧内向并列挂载的 `LiveAppSidebar` 与 `LiveTopBar` 同步 `hoverPeek: boolean` 状态，避免顶栏与侧栏同时渲染两个侧栏切换按钮。
3. **无框 `>` 面包屑顶栏（`LiveTopBar`）**：
   - 高度恒定 `44px`（桌面端预留 `-webkit-app-region: drag` 拖拽区并支持双击标题栏走 `windowTitlebarDoubleClick` IPC 触发系统缩放/最大化）。
   - 左侧常驻 `← / →` 历史后退前进按钮（栈边界以 `opacity-[0.32]` 禁用）加 Finder / Linear 风格无框 `>`（`ChevronRight`）面包屑路径：`所有 Bot › [18px 归属头像] <Bot>的会话 N › 会话标题 · 来自 <来源>` 及 `⋯` 会话动作菜单；右侧按路由上下文挂载分屏工具开关（代码/终端/浏览器/切分屏）、后台运行进程胶囊与 `+` 新建会话按钮（始终绑定明确归属 Bot，不产生无主空白会话）。

### 2.2 三层变焦导航、历史栈记录与工作台 `inert` 保活时序

```mermaid
sequenceDiagram
    autonumber
    participant User as "工程师键盘 / 鼠标"
    participant Router as "HashRouter & Root.tsx"
    participant History as "store/nav-history.ts (上限 100)"
    participant Workbench as "SessionWorkbench (恒定 DOM 宿主)"
    participant Outlet as "非会话路由 Outlet (/ 或 /b/:botId)"

    User->>Router: 打开应用进入 L1 所有 Bot 画布 (/)
    Router->>History: recordNavLocation("/", "PUSH") -> entries=["/"], index=0
    Router->>Outlet: 渲染 LiveAllBotsCanvas (文件夹分组 + 每 Bot 最多 3 张 184x116 缩略图)

    User->>Router: 点击某 Bot 或按 ⌘↓ 下钻进入 L2 (/b/bot_01)
    Router->>History: recordNavLocation("/b/bot_01", "PUSH") -> index=1
    Router->>Outlet: 渲染 LiveBotOverviewPage (chats | items | memory | about 四页签)

    User->>Router: 点击会话卡进入 L3 (/s/sess_01)
    Router->>History: recordNavLocation("/s/sess_01", "PUSH") -> index=2
    Router->>Workbench: keptSessionHostRef 移除 w-0 h-0，置 el.inert = false，激活 PaneActiveContext

    User->>Router: 按 ⌘↑ 向上变焦回 /b/bot_01 (或按 ⌘, 进入全页 /settings)
    Router->>History: recordNavLocation("/b/bot_01", "PUSH") -> index=3
    Router->>Workbench: 保持同一树节点不卸载！切为 pointer-events-none h-0 w-0 且 el.inert = true
    Router->>Outlet: 挂载 LiveBotOverviewPage (WebGL 终端与对话滚动条在后台零损保活)

    User->>History: 按 ⌘[ (或鼠标侧键 / 顶栏 ←) 触发后退
    History->>History: findPrevLiveNavIndex 校验 validBotIds/validSessionIds，跳过已删实体
    History->>Router: 写入 pendingTraversalTarget="/s/sess_01" 并导航
    Router->>History: 命中 pendingTraversalTarget，消费标记且绝不重复压栈
    Router->>Workbench: el.inert = false，0ms 瞬时恢复原工作台现场
```

### 2.3 全仓 8 条注册路由与视图层次

`@ello/app` 使用 `createHashRouter`（兼顾 Electron 本地 `file://` 协议与 Web 静态部署），共注册 **8 条顶层路由**：

| 空间层级 | 路由路径 | 核心视图组件 | 壳层与布局行为 |
| :--- | :--- | :--- | :--- |
| **L1 远景总览** | `/` | `LiveAllBotsCanvas` | 顶部置顶 `AttentionShortcutStrip` 待处理信号条，下方按 `bot_folders` 与双列泳道（视口 `>= 1440px` 双列，列宽下限 `672px`）平铺各 Bot 最多 3 张 `184×116px` 静态会话缩略图。 |
| **L2 中景概览** | `/b/:botId` | `LiveBotOverviewPage` | 单 Bot 四页签概览（`?tab=chats\|items\|memory\|about`），随 Bot 头像色相平滑切换外框 `[data-bot-floor]` 环境底色。 |
| **L3 近景工作区** | `/s/:sessionId` | `SessionWorkbench` | 激活 `<main>` 内恒定位置的保活宿主容器，挂载对话流与二叉树分屏面板（最多 4 窗格，单窗格最小 `320×200px`）。 |
| **显式新建会话** | `/new` | `NewSessionView` | 支持 `?botId=` 锁定归属 Bot、选择项目工作树与初始模型覆盖后发起新对话。 |
| **全局任务分诊** | `/mission-control` | `MissionControlPage` | 居中 `max-w-[1000px]` 纯列表工作项分诊台，点击任意行原地唤起全局唯一 `LiveDeckOverlay`。 |
| **自动化规则** | `/automations` | `AutomationsView` | 管理 Cron / Interval / Event 自动化规则、一次性事件等待与运行审计抽屉。 |
| **外部连接器** | `/connectors` | `ConnectorsView` | 管理飞书、QQ、GitHub 连接器配置、白名单与 Bot ACL。 |
| **全页设置中心** | `/settings/:tab?` | `SettingsPage` + `SettingsNav` | 隐藏主侧栏与 `44px` 顶栏，切换为单轨 `272px` 设置侧栏（`< 960px` 自动折为顶部 `44px` 紧凑条），提供 **8 个活跃分区 + 5 个向后兼容路由别名**，按 `Esc` 回到 `previousWorkspaceRoute`。 |

---

## 3. 核心状态机与并发控制

### 3.1 变焦层级、侧栏形态与历史栈指针状态机

```mermaid
stateDiagram-v2
    state "三层变焦与全页覆盖路由" as ZoomHierarchy {
        [*] --> AllBots_L1: "/ (⌘⇧H)"
        AllBots_L1 --> BotOverview_L2: "点击 Bot / ⌘↓ / ⌘1-9"
        BotOverview_L2 --> AllBots_L1: "面包屑 / ⌘↑ / ⌘⇧H"
        BotOverview_L2 --> SessionWorkbench_L3: "点击会话卡 / ⌘↓"
        AllBots_L1 --> SessionWorkbench_L3: "点击缩略图 / ⌘K 直达"
        SessionWorkbench_L3 --> BotOverview_L2: "⌘↑ / ⌘⇧L (Workbench 转入 w-0 h-0 inert 保活)"
        SessionWorkbench_L3 --> AllBots_L1: "⌘⇧H (Workbench 转入 w-0 h-0 inert 保活)"
        SessionWorkbench_L3 --> FullPageSettings: "⌘, / ⌘U (记录 previousWorkspaceRoute)"
        FullPageSettings --> SessionWorkbench_L3: "Esc / 返回按钮"
    }

    state "推开式侧栏视觉状态 (SidebarVisualState)" as SidebarFSM {
        Expanded_272 --> Collapsed_72: "⌘B 或点击折叠按钮"
        Collapsed_72 --> Expanded_272: "⌘B 固定展开"
        Collapsed_72 --> HoverPeek_272: "精细指针移入左缘 (hoverPeek=true)"
        HoverPeek_272 --> Collapsed_72: "指针移出且未打开额度浮层 (lockExpanded=false)"
    }
```

### 3.2 历史栈防循环入栈、幽灵实体清理与文件夹乐观锁

1. **`store/nav-history.ts` 的 4 条不变量**：
   - **有界容量与连续去重**：历史栈硬上限 `MAX_NAV_HISTORY_ENTRIES = 100`，超出时从头部裁剪最老记录；规范化路径（`normalizeNavPath`）与栈顶相同时原地忽略，`REPLACE` 跳转原位覆写并在与前一项相同时自动折叠。
   - **`pendingTraversalTarget` 防死循环**：点击顶栏 `← / →` 或按 `⌘[` / `⌘]` 回退时，Store 先将 `index` 移到目标槽位并记录 `pendingTraversalTarget`。当 React Router 异步完成跳转回调 `recordNavLocation` 时，命中该标记即直接清除标记返回，绝不把一次“后退”误记成新的 `PUSH` 截断前方历史。
   - **跨输入源去重守卫（`createNavHistoryTriggerGuard`）**：在 Electron 桌面端，按下鼠标侧键或系统前进后退手势可能同时触发主进程 `nav-history` IPC 事件与 DOM `mouseup`/`popstate` 事件；触发守卫在短时间窗内合并同向重复信号，保证按一次只退一步。
   - **已删实体自动跳跃（`isLiveNavPath`）**：当某个 Bot 或会话被删除后，`findPrevLiveNavIndex` 与 `findNextLiveNavIndex` 对照已水合的 `validBotIds` 与 `validSessionIds` 集合实时过滤，后退时自动跨过已失效的 `/b/:botId` 或 `/s/:sessionId`，不会把用户带进 404 错误页；同时 `Root.tsx` 检测到被保活的 Bot 或会话已归档/删除时，立即清空 `keptSessionContext` 释放后台 DOM。
2. **浮层优先级与原生预览板遮挡避让**：
   - 全局唯一「一叠（`LiveDeckOverlay`）」处于打开状态时，按下 `⌘[` 或 `Esc` 优先关闭一叠浮层而不意外触发底层路由后退。
   - `⌘K` 命令面板（`instant 0ms` 瞬开瞬关）、模态弹窗、一叠浮层与悬停侧栏打开期间，统一调用 `useNativeBrowserOcclusion(active)` 递增 `store/overlays.ts` 的 `nativeBrowserOccludedCount`，通知 Electron 主进程在 `250ms` 预算内截取 JPEG 冻结帧并临时摘除顶层 `WebContentsView`，防止原生浏览器视口刺穿前端浮层。
3. **`bot_folders` 并发写保护**：
   - 文件夹重命名与位置调整（`PATCH /v1/bot-folders/{folder_id}`）支持传入 `expected_revision` 乐观锁；并发冲突返回 `409 common.revision_conflict`，前端收到 Global SSE `entity.changed (entity="bot_folder")` 后增量刷新缓存。

---

## 4. 数据库结构与存储不变量

### 4.1 精确对齐 `00001_init.sql` 的实体关系图

```mermaid
erDiagram
    bot_folders {
        TEXT id PK "bfld_* 前缀 ULID"
        TEXT name "CHECK: length(trim(name)) BETWEEN 1 AND 64"
        INTEGER position "CHECK: position >= 0"
        INTEGER revision "乐观锁版本号 (>= 1)"
        TEXT created_at "UTC ISO8601"
        TEXT updated_at "UTC ISO8601"
    }

    bots {
        TEXT id PK "bot_* 前缀 ULID"
        TEXT name "Bot 显示名 (零 @ 前缀)"
        TEXT name_key "大小写折叠唯一键"
        TEXT folder_id FK "REFERENCES bot_folders(id) ON DELETE SET NULL"
        INTEGER folder_position "CHECK: folder_position >= 0"
        INTEGER muted "0 | 1"
        INTEGER paused "0 | 1"
        TEXT archived_at "软删归档时刻"
        INTEGER revision "乐观锁版本号"
    }

    sessions {
        TEXT id PK "sess_* 前缀 ULID"
        TEXT bot_id FK "REFERENCES bots(id) ON DELETE RESTRICT"
        TEXT session_kind "CHECK: home | project | btw | delegation | automation"
        INTEGER ephemeral "0 | 1"
        INTEGER pinned "0 | 1"
        INTEGER muted "0 | 1"
        INTEGER latest_seq "最新记录序号"
        INTEGER last_read_seq "已读水位序号"
        TEXT archived_at "归档时刻"
    }

    bot_folders ||--o{ bots : "folder_id (ON DELETE SET NULL)"
    bots ||--o{ sessions : "bot_id (ON DELETE RESTRICT)"
```

### 4.2 索引约束与壳层存储不变量

1. **严格单层文件夹与安全解散不变量**：`bot_folders` 表无 `parent_folder_id` 列，从 Schema 层锁定单层分组深度，排序由复合索引 `idx_bot_folders_position (position ASC, created_at ASC, id ASC)` 与 `idx_bots_folder (folder_id, folder_position ASC)` 确定；外键 `bots.folder_id` 配置 `ON DELETE SET NULL`，删除文件夹仅解除归组关系，绝不级联删除或归档文件夹内的任何 Bot。
2. **首帧偏好双写同步不变量**：`localStorage['ello.prefs']`（`store/prefs.ts`）存储侧栏宽度、折叠状态、`collapsedFolderIds`、`sidebarCollapsedBotIds`、`pinnedBotIds`、`sidebarSort`、主题、字号（`12–18px`，默认 `14px`）与 `botFloor` 色相；任何 `VERSION` 结构升级必须同步更新 `public/theme-boot.js`；桌面态修改主题或语言时同步通过 `setThemeSource` / `setLocale` IPC 落盘 `<userData>/window-theme.json` 与 `window-locale.json`。
3. **减动效零抖动不变量**：`⌘K` 命令面板严格保持 `0ms` 瞬开瞬关；当操作系统开启 `prefers-reduced-motion: reduce` 时，全局 CSS 强制写入 `0s !important` 并将按压缩放 `--scale-press` 归为 `1`（由 `no-sluggish-motion.test.ts` 静态守卫检查）。

---

## 5. 接口、实时流与 CLI 契约

### 5.1 侧栏文件夹与壳层相关 HTTP 路由

| 方法与路径 | 允许角色 | Scope / 幂等 | 功能说明 |
| :--- | :--- | :--- | :--- |
| `GET /v1/bot-folders` | `local_admin`, `ui_client` | `api:read` | 按 `position ASC` 返回全部侧栏 Bot 文件夹列表。 |
| `POST /v1/bot-folders` | `local_admin`, `ui_client` | `api:write`（幂等） | 新建侧栏文件夹，支持在请求体 `bot_ids` 中一次性迁入初始成员 Bot。 |
| `POST /v1/bot-folders/reorder` | `local_admin`, `ui_client` | `api:write`（幂等） | 按 `ordered_ids` 在单次 `WriteTx` 内原子重排全部文件夹的 `position`。 |
| `PATCH /v1/bot-folders/{folder_id}` | `local_admin`, `ui_client` | `api:write`（幂等） | 在可选 `expected_revision` 保护下重命名文件夹或调整单个 `position`。 |
| `DELETE /v1/bot-folders/{folder_id}` | `local_admin`, `ui_client` | `api:write`（幂等） | 解散文件夹，原成员 Bot 自动回落到未分组区（`folder_id = NULL`）。 |
| `POST /v1/bot-folders/{folder_id}/mark-read` | `local_admin`, `ui_client` | `api:write`（幂等） | 一键将该文件夹下所有 Bot 的未读会话批量标记为已读，返回 `marked_session_count`。 |

### 5.2 实时流导航指令与 `ello open` CLI 联动

- **Global / Session SSE 壳层控制事件**：当 Bot 在终端或会话中执行 `ello open ...` 命令时，控制面校验调用方权限后在 Global SSE 与对应 Session SSE 推送 `ui.navigate` 或 `workbench.command` 事件；前端 `change-sync-bridge.ts` 收到后自动跳转路由、在右分屏打开对应文件/Diff/网页预览或拉起目标工作项的一叠浮层（无桌面在线时 CLI 仍正常返回资源 URI）。
- **`ello open` 可执行子命令（7 条）**：
  ```bash
  ello open bot <name|bot_id>          # 桌面端导航至 /b/:botId
  ello open session <session_id>       # 桌面端导航至 /s/:sessionId
  ello open item <item_id>             # 桌面端唤起全局 LiveDeckOverlay 聚焦该工作项
  ello open file <path>[:line]         # 在当前会话右分屏打开文件并滚至指定行
  ello open diff [path]                # 在当前会话右分屏打开 Git Diff 审阅视图
  ello open url <url|local.html>       # 在内置网页预览板打开 URL 或受控本地 HTML
  ello open terminal <terminal_id>     # 在当前会话右分屏聚焦指定 PTY 终端标签
  ```
  退出码遵循全仓 7 档契约（`0` 成功，`2` 参数格式错误，`3` Scope 不足，`4` 目标实体或文件不存在）。

### 5.3 全局与输入框快捷键总表（单一数据源 `src/lib/keymap.ts`）

| 类别 | macOS 组合键 | Windows / Linux 组合键 | 精确行为 |
| :--- | :--- | :--- | :--- |
| **三层变焦** | `⌘↑` / `⌘↓` | `Alt+↑` / `Alt+↓` | 沿 `会话 ↔ Bot 概览 ↔ 所有 Bot 画布` 逐级向上或向下变焦 |
| **直达锚点** | `⌘⇧H` / `⌘⇧L` | `Ctrl+Shift+H` / `Ctrl+Shift+L` | 任意位置直达 `/` 所有 Bot 画布 / 直达当前上下文 `/b/:botId` 概览 |
| **历史导航** | `⌘[` / `⌘]` | `Alt+←` / `Alt+→` | 沿 `nav-history` 后退 / 前进（一叠浮层打开时 `⌘[` 优先关闭一叠） |
| **命令与侧栏** | `⌘K` / `⌘B` / `⌘1–9` | `Ctrl+K` / `Ctrl+B` / `Ctrl+1–9` | 瞬开命令面板（支持 `@` 筛 Bot）/ 收展侧栏 / 切换第 1–9 个 Bot |
| **会话与分屏** | `⌘N`（桌面）或 `⌘⇧O` / `⌘\` / `⌘J` | `Ctrl+N`（桌面）或 `Ctrl+Shift+O` / `Ctrl+\` / `Ctrl+J` | 新建会话 / 开关双栏分屏 / 开关工作区 PTY 终端 |
| **标签与委派** | `⌘T` / `⌘W` / `⌃1–9` / `⌥⇧D` | `Ctrl+T` / `Ctrl+W` / `Ctrl+1–9`（或标签切键） / `Alt+Shift+D` | 新建分屏标签 / 关闭当前标签 / 切分屏第 1–9 个标签 / 展开或收起委派胶囊 |
| **分诊与设置** | `⌘⇧U` / `⌘U` / `⌘,`（桌面） / `⌘/` | `Ctrl+Shift+U` / `Ctrl+U` / `Ctrl+,`（桌面） / `Ctrl+/` | 急跳 `/mission-control` 待拍板项 / 打开 `/settings/usage` / 打开设置 / 快捷键速查表 |
| **缩放与焦点** | `⌘=` / `⌘-` / `⌘0` / `F6` | `Ctrl+=` / `Ctrl+-` / `Ctrl+0` / `F6` | 桌面级界面字号缩放（同步重算 `WebContentsView` DIP 边界）/ 跨区域地标焦点循环 |
| **Composer** | `↩` 或 `⌘↩`（可切换） | `↩` 或 `Ctrl+↩` | 发送消息；运行中按修饰组合键实时反转 `Steer ↔ Queue`；空框按 `↑/↓` 回溯已发历史 |

---

## 6. 关键工程取舍

### 6.1 `Root.tsx` 恒定树位置 `w-0 h-0 inert` 保活 `SessionWorkbench` vs 路由切换卸载重建
- **备选路线**：按常规 React Router 嵌套 `<Outlet />` 写法，进入 `/s/:sessionId` 时挂载 `SessionWorkbench`，切去 `/`、`/b/:botId` 或 `/settings` 时直接卸载组件树。
- **当前取舍**：将当前活跃的 `SessionWorkbench` 提升并钉死在 `Root.tsx` `<main>` 的固定节点下，离开会话路由时仅将宿主容器设为 `h-0 w-0 overflow-hidden` 并置原生 DOM `inert = true`。这样用户在工作台敲了一半终端命令、滚到 Diff 第 300 行时，按 `⌘↑` 回总览扫一眼再按 `⌘[` 回来，切换耗时为 `0ms` 且 WebGL 上下文零丢失；代价是后台会保留一个活跃会话工作台的 React 组件实例内存，并且需要额外监听 Bot/会话删除事件主动清理 `keptSessionContext`。

### 6.2 推开式侧栏 + `chrome-shell-state` 同帧 `hover-peek` vs 悬浮遮罩抽屉侧栏
- **备选路线**：侧栏收起后始终采用绝对定位悬浮层覆盖在主内容区上方，或者完全取消收起态的悬停预览。
- **当前取舍**：宽屏采用固定推开式几何（`72px` ↔ `272px`），并在收起态保留精细指针触发的 `hover-peek` 临时展开，由轻量内存 Store 在同一帧内同步侧栏与 `44px` 顶栏按钮显隐。推开式布局保证了常驻展开时绝不遮挡主画布左侧正文与代码行号，而同帧状态共享消除了过渡期间顶栏与侧栏同时闪现两个折叠图标的视觉毛刺；代价是在桌面端打开 `hover-peek` 时需联动 `useNativeBrowserOcclusion` 短暂冻结右侧原生 `WebContentsView`。

### 6.3 自维护 100 条 `store/nav-history.ts` 历史栈 vs 裸调浏览器 `window.history.back()`
- **备选路线**：顶栏 `← / →` 直接绑定 `window.history.back()` 与 `window.history.forward()`。
- **当前取舍**：在应用内独立维护有界 100 条规范化历史栈，记录对应的 `window.history.state.idx` 并叠加 `isLiveNavPath` 存活校验。浏览器原生历史栈既无法预知前方或后方是否还有属于本应用的有效路由（导致顶栏 `← / →` 禁用态无法准确置灰），更无法在某个临时会话或 Bot 被删除后自动跳过失效 URL；自建栈以极小的纯函数状态开销换取了与原生桌面 IDE 完全一致的前进后退体验。

### 6.4 `createHashRouter` 统一路由 vs `createBrowserRouter` History API
- **备选路线**：Web 采用 History API 路径（`/b/bot_01`），Electron 打包态单独在主进程起一个本地静态文件 HTTP 服务器或自定义 `app://` 协议拦截所有深链回退。
- **当前取舍**：Web 与 Electron 渲染层统一采用 `createHashRouter`。在打包态 Electron 40 中，主窗口直接以 `file://.../app/dist/index.html` 零网络栈加载静态产物（由 `./scripts/run-electron-smoke.sh` 真机冒烟长期验证），无论页面刷新还是系统通知深链跳转都不会触发 `ERR_FILE_NOT_FOUND`，省去了自定义协议在 Chromium Service Worker 与 CSP 边界上的潜在隐患；代价是浏览器地址栏 URL 带有 `#` 前缀。
