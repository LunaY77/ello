# 桌面壳层、推开式侧栏与三层变焦导航规范

## 1. 业务背景与概念边界

在同时统筹多个专职 Bot、并行会话、代码文件、真 PTY 终端与内置浏览器时，桌面工作台需要在极低视觉干扰下保持清晰的空间层级：既能一览全局 Bot 动态，又能纵深钻入单个 Bot 的总览与独立分屏会话，并做到跨全局路由切换零中断不断流、键盘全链路无冲突直达。

在空间架构与视图边界上，桌面壳层严格遵循三项核心原则：
- **底板微光 + 纸面层级（`--floor` + `--paper`）**：顶层外壳以 `--floor` 底板（在单 Bot 路由 `/b/:botId` 与 `/s/:sessionId` 启用 `[data-bot-floor]`，由 Bot 头像提取的 OKLCH `--bot-hue` / `--bot-chroma` 驱动环境微光；`/` 与 `/mission-control` 等跨 Bot 全局页采用中性 `--bot-chroma: 0`）承载推开式左侧栏、`44px` 顶栏与圆角 `--paper` 主纸面；全页没有固定右侧检查器栏，所有 Bot 配置、人设与记忆均归属 `/b/:botId` 的「配置」页签，任务审阅统一由全局唯一浮层 `LiveDeckOverlay` 承接。
- **三层变焦导航（`/` ↔ `/b/:botId` ↔ `/s/:sessionId`）**：三层分别对应「所有 Bot 画布 → 单个 Bot 三页签总览 → 单个会话二叉树分屏工作台」，配合顶栏无框 `>` 面包屑与渐进式 `document.startViewTransition` 实现清晰的空间缩放定位。
- **后台工作台保活与快捷键作用域隔离**：离开 `/s/:sessionId` 进入 `/`、`/b/:botId`、`/mission-control`、`/workflows`、`/connectors` 或 `/settings` 时，最近一次活跃的 `SessionWorkbench` 保持恒定树位置 `w-0 h-0 inert` 零销毁保活（保留 PTY、内置浏览器与滚动现场）；所有全局与工作台快捷键严格按前台可见路由、焦点上下文、前景弹窗与 IME 组字状态门控，绝不暗改后台隐藏分屏。

**功能范围**：
- **当前覆盖**：`--floor` / `--paper` 桌面外壳与 Bot 环境底色微光、推开式 `AppSidebar` / `LiveAppSidebar`（`72px` ↔ `272px`、`x = 36px` 零偏移锁轴、左下角 `LiveProviderQuota` 多供应商真实额度与主机切换器）、`44px` 无框 `>` 面包屑 `TopBar` / `LiveTopBar` 与 `←/→` 历史栈、三层变焦路由与 `⌘↑`/`⌘↓`（Win/Linux `Alt+↑`/`Alt+↓`）及 `⌘⇧H`/`⌘⇧L` 快捷键、`AllBotsCanvas` 泳道画布、`⌘K` `CommandPaletteDialog`，以及统一快捷键注册表。
- **明确边界**：不设多层嵌套文件夹、不设多 Bot 同房间群聊室、不在左侧栏挂载代码仓库文件树、不同步多独立主窗口。

---

## 2. 界面布局与交互主链路

### 2.1 推开式左侧栏、`44px` 无框面包屑顶栏与三层变焦空间

![桌面主界面壳层：底板微光承载推开式左侧栏（顶部全局导航、等你处理区、Bots 分组与左下角多供应商真实额度及主机工具行）、44px 无框 > 面包屑顶栏与圆角纸面主视口](./assets/p02-app-shell-four-column.png)

1. **推开式左侧栏（`AppSidebar` / `LiveAppSidebar`，上图左侧）**：
   - **零偏移锁轴展收**：收起态宽 `72px`、展开态宽 `272px`（`240ms var(--ease-drawer)` 平滑推开主区）；所有 `30px` Bot 头像（`x: 21..51px`）、`22px` 待处理头像（`x: 25..47px`）、`16px` 导航图标（`x: 28..44px`）与 `14px` 分组图标（`x: 29..43px`）严格共享 `x = 36px` 视觉中轴，展收过程水平位移 `0.0px`。
   - **红绿灯安全区与悬停临时展开**：顶部预留 `44px` macOS 红绿灯安全区（`x: 12..64px` 留白 `8px` 零碰撞）；非固定态鼠标移入 `110ms` 临时推开（`hover-peek`）、移出 `220ms` 自动收回，键盘焦点进入、输入框聚焦、弹层打开（如额度浮层或主机菜单）或拖拽期间自动锁展不收回；点击收起后置 `suppressHoverUntilLeave` 防止指针仍在侧栏内时即刻重弹。
   - **Electron 冻结帧联动**：侧栏宽度过渡期间（`onAnimationTransition`）与弹层打开期间均对称调用 `useNativeBrowserOcclusion`，驱动内置 `BrowserTab` 经 `browserCaptureFreezeFrame` IPC 捕获静态冻结帧，彻底消除原生 `WebContentsView` 穿模或闪烁。
   - **自上而下四段结构**：
     1. **全局导航**：`搜索`（附 `⌘K` / `Ctrl+K` 键帽）、`任务`（`/mission-control`）、`自动化`（`/workflows`）、`连接器`（`/connectors`）。
     2. **`等你处理` 快捷区**：0 条时整块不渲染；存在待办时按等待时长升序最多展示 4 条（Bot 头像 + 标题 + Bot 纯名 + 等待时长），超出显示「还有 N 项」直达总控台；点击工作项直接唤起全局唯一 `LiveDeckOverlay`。
     3. **`Bots` 区**：标题右侧提供「新建 Bot（`+`）」与原地「新建分组（`FolderPlus`）」弹层；依次渲染未分组 Bot 与可折叠单层分组（折叠态展示成员缩略头像栈与组内待处理总数）；每个 Bot 行下方展开当前活跃会话与跨 Bot 委派子行（标注 `来自 <源 Bot 名>` 与单色未读数）。
     4. **底部两行区**：上方嵌入 **`LiveProviderQuota`** 多供应商实时额度入口（Antigravity 实时消费 `GET /v1/harnesses/agy/quota` 与 `auth/status`，其余已安装引擎消费 `GET /v1/harnesses` 与 `GET /v1/usage?window=24h` 真实计量；点击弹出 `376px` `ProviderQuotaPopover`，支持「剩余 | 已用」口径切换且健康色档位永不反转，底部直达「完整用量 `⌘U`」`/settings/usage` 与「管理供应商」`/settings/engines`）；下方为主机切换器 + 展开态免打扰（`Bell`/`BellOff`）、明暗主题（`Sun`/`Moon`）与全局设置（`Settings`）按钮。
2. **`44px` 无框 `>` 面包屑顶栏（`TopBar` / `LiveTopBar`）**：
   - **唯一侧栏开关与历史栈**：侧栏收起态由顶栏最左承接 `ToggleSidebarButton`（展开态移入侧栏顶栏最右，绝不双开关并存）；紧邻永驻 `←` / `→` 前进后退按钮（边界呈禁用态，自动跳过已删 Bot 或会话）；顶栏空白区双击触发系统窗口缩放。
   - **无框 `>` 路径面包屑**：按当前变焦层级渲染 `所有 Bot` `›` `[18px 头像] <Bot>的会话 N` `›` `会话标题 · 来自 <来源>` + `⋯` 会话菜单（内含重命名、在终端中继续、移交会话、三档过程显示切换与复制路径）；祖先可跳转节点悬停 Tooltip 明确标注全局直达快捷键（`⌘⇧H` / `⌘⇧L`，Win/Linux 为 `Ctrl+Shift+H` / `Ctrl+Shift+L`）。
   - **右侧扩展操作区**：在 `/s/:sessionId` 注入 `SessionTopBarActions`（活跃后台进程胶囊与巡检浮层、一键打开代码/终端/内置浏览器、分屏切换 `⌘\`），末尾常驻 `+` 新建会话按钮。
3. **三层变焦视图与 Bot 环境底色微光**：
   - **第一层 `/`（所有 Bot 画布 · `AllBotsCanvas`）**：中性 `--floor` 底板；顶部按需展示断线横幅与 `AttentionShortcutStrip`（最多 6 条待拍板项 + 「查看全部 N 项 ↗」）；下方保留 `未分组` 与各用户文件夹（支持折叠/重命名/解散），展开态以自适应栅格（列下限 `672px`，`>= 1440px` 双列、`1280/960/720px` 平滑退让单列）展示各 Bot 泳道卡与会话缩略卡，并通过 `IntersectionObserver` 懒挂载保障大量 Bot 流畅滚动。
   - **第二层 `/b/:botId`（单 Bot 三页签总览 · `BotOverviewPage`）**：启用该 Bot 的 `[data-bot-floor]` 环境底色微光，顶部展示 `60px` 头像、纯名、一句话职责与 `会话 | 任务 | 配置` 三页签（详见 [04 Bot 生命周期、提案卡与配置工作区规范](./04-bots-offer-and-inspector.md)）。
   - **第三层 `/s/:sessionId`（单会话分屏工作台 · `SessionWorkbench`）**：同样承接该 Bot 环境底色微光，在圆角 `--paper` 纸面内承载 1–4 格二叉树分屏工作台（详见 [05 会话生命周期、分屏工作台与上下文透视规范](./05-sessions-composer-and-context.md)）。
   - **冷启动底色首帧防闪**：通过 `theme-boot.js` 与本地持久化记住上次单 Bot 环境的 OKLCH 色相参数，冷启动直达 `/b/:botId` 或 `/s/:sessionId` 时在关联查询返回前保持平滑微光不闪灰。

### 2.2 `⌘K` 全局命令面板与统一快捷键体系

![⌘K 全局命令面板：按待你处理、Bot、会话、工作区与全局命令五组聚合检索，支持 @ 单 Bot 过滤芯片与数字直达](./assets/p02-command-palette-search.png)

1. **`⌘K` 命令面板（`CommandPaletteDialog`）**：
   - 按下 `⌘K`（Windows/Linux `Ctrl+K`）`0ms` 瞬开独立 Portal，全程启用 `useNativeBrowserOcclusion` 避让原生浏览器；按 `Esc` 关闭并将焦点精确归还触发前元素；空输入时敲 `@` 切换单 Bot 作用域过滤芯片。
   - 结果固定按 5 组有序聚合：**`Needs you`**（由统一 `useAttention()` 去重排序；点选工作项决策打开 `LiveDeckOverlay`，点选命令审批直达原会话） → **`Bots`**（跳 `/b/:botId`） → **`Sessions`**（含 Home 与已归档历史会话） → **`Workspaces & Worktrees`**（支持定位次级 Worktree、添加本地项目与新建 Worktree） → **`Commands`**（新建 Bot/会话、总控台、自动化、连接器、用量与成本 `/settings/usage`、快捷键表、主机设置、明暗/语言/免打扰切换）。
   - 面板打开期间支持 `⌘1`–`⌘9`（Windows/Linux `Ctrl+1`–`Ctrl+9`）直达前 9 条结果。
2. **统一快捷键注册表（单一数据源 `keymap.ts` + `use-global-shortcuts.ts`）**：
   - 软件内 `⌘/` 弹窗（`ShortcutsDialog`）与 `/settings/shortcuts`（`ShortcutsSection`）共用 `buildShortcutGroups()` 同一份定义；每个处理器仅在命中可见路由作用域且无前景弹窗、无 `LiveDeckOverlay`、无 IME 组字冲突时才认领并调用 `preventDefault()`。

| 动作 ID | 功能说明 | 生效作用域 | macOS 默认键位 | Windows / Linux 默认键位 |
| :--- | :--- | :---: | :---: | :---: |
| `app.new-session-desktop` / `app.new-session` | 新建会话（桌面端 `⌘/` 展示 `⌘N`/`Ctrl+N`，Web 端展示 `⌘⇧O`/`Ctrl+Shift+O`） | 全局 | `⌘N`（桌面）/ `⌘⇧O` | `Ctrl+N`（桌面）/ `Ctrl+Shift+O` |
| `app.sidebar` | 收起或展开推开式左侧栏（`/settings` 外生效） | 非设置路由 | `⌘B` | `Ctrl+B` |
| `app.palette` | 打开或关闭命令面板与搜索（对称开关） | 全局 | `⌘K` | `Ctrl+K` |
| `app.zoom-all-bots` | 全局直达 `/` 所有 Bot 画布（自动收起一叠并触发 View Transition） | 全局（无模态弹窗） | `⌘⇧H` | `Ctrl+Shift+H` |
| `app.zoom-bot-overview` | 全局直达当前上下文 Bot 的 `/b/:botId` 三页签总览 | 全局（无模态弹窗） | `⌘⇧L` | `Ctrl+Shift+L` |
| `zoom.out` / `zoom.in` | 三层逐级向上/向下变焦（`/s/:sid` ↔ `/b/:botId` ↔ `/`） | 浏览态（非编辑/终端/浮层） | `⌘↑` / `⌘↓` | `Alt+↑` / `Alt+↓` |
| `nav.back` / `nav.forward` | 后退上一视图 / 前进下一视图（自动跳过已删实体；一叠打开时优先关一叠；另支持鼠标侧键 3/4） | 全局（非编辑/弹窗） | `⌘[` / `⌘]` | `Alt+←` / `Alt+→` |
| `app.split-pane` | 开启或收起当前会话分屏 | `/s/:sessionId` | `⌘\` | `Ctrl+\` |
| `app.terminal` | 聚焦、打开或切回当前会话工作区终端 | `/s/:sessionId` | `⌘J` | `Ctrl+J` |
| `app.usage` | 直达设置页内嵌用量与成本分析（`/settings/usage`） | 全局 | `⌘U` | `Ctrl+U` |
| `app.mission-control-urgent` | 急跳总控台最紧急待拍板工作项并打开一叠 | 全局 | `⌘⇧U` | `Ctrl+Shift+U` |
| `app.settings` | 打开全局设置（仅桌面端绑定） | 全局（桌面端） | `⌘,` | `Ctrl+,` |
| `app.shortcuts` | 打开或关闭键盘快捷键速查表（对称开关） | 全局 | `⌘/` | `Ctrl+/` |
| `app.zoom-in` / `app.zoom-out` / `app.zoom-reset` | 放大 / 缩小 / 恢复界面字号（仅桌面端绑定） | 全局（桌面端） | `⌘=` / `⌘-` / `⌘0` | `Ctrl+=` / `Ctrl+-` / `Ctrl+0` |
| `space.new-tab` | 新建会话并进入 `/new` | `/b/:id`、`/s/:id` | `⌘T` | `Ctrl+T` |
| `space.close-tab` | 关闭当前聚焦分屏的非主会话标签页（聚焦受保护主会话时不误关） | `/s/:sessionId` | `⌘W` | `Ctrl+W` |
| `workspace.select-by-index` | 切换侧栏第 `1–9` 个可见 Bot 概览（收起态自动展开；命令面板开时跳前 9 条） | Bots 工作区 / 命令面板 | `⌘1–9` | `Ctrl+1–9` |
| `space.switch-tab` | 切换当前分屏第 `1–9` 个标签页并同步 URL | `/s/:sessionId` | `⌃1–9` | `Alt+1–9` |
| `app.focus-cycle` | 在可见 `sidebar` 与 `main` 地标区域间循环切换焦点 | 全局 | `F6` / `⇧F6` | `F6` / `Shift+F6` |
| `delegation.toggle` | 展开或收起当前会话底部委派活态清单 | `/s/:sessionId`（非编辑） | `⌥⇧D` | `Alt+Shift+D` |

   - **输入框分组（实时跟随发送键设置）**：
     - Enter 发送模式：`↩` 发送、`⇧↩` 换行、`⌘↩` / `Ctrl+↩` 运行中反转 Steer ↔ Queue；
     - `⌘Enter` 发送模式：`⌘↩` / `Ctrl+↩` 发送、`↩` 换行、`⌥⌘↩` / `Ctrl+Alt+↩` 运行中反转 Steer ↔ Queue；
     - 队列与历史：`⇧⌘↩` / `Ctrl+Shift+↩` 立即发射队首项、`⌥↑` / `Alt+↑` 取回末条排队消息编辑、`↑ / ↓` 空输入浏览已发送历史、`Esc` 关闭浮层或返回应用（`SOUL.md` 与主题笔记编辑态另支持 `⌘S` / `Ctrl+S` 保存）。

---

## 3. 状态流转与端到端调用时序

### 3.1 三层变焦、后台工作台保活与推开式侧栏状态机

```mermaid
stateDiagram-v2
    [*] --> all_bots: 冷启动进入 / (AllBotsCanvas，中性底板)
    all_bots --> bot_overview: 点击 Bot / ⌘↓ / ⌘1-9 (/b/:botId，启用 Bot 环境微光)
    bot_overview --> session_workbench: 点击会话 / ⌘↓ (/s/:sessionId，挂载二叉树分屏工作台)

    session_workbench --> bot_overview: 点击面包屑 Bot / ⌘↑ / ⌘⇧L (工作台置 w-0 h-0 inert 保活)
    bot_overview --> all_bots: 点击面包屑所有 Bot / ⌘↑ / ⌘⇧H
    session_workbench --> all_bots: 点击面包屑所有 Bot / ⌘⇧H (工作台置 w-0 h-0 inert 保活)

    session_workbench --> fullpage_view: 进入 /mission-control | /workflows | /connectors | /settings
    fullpage_view --> session_workbench: 历史后退 / ⌘K 跳转 / 点回会话 (0ms 还原 PTY 与滚动现场)

    state "推开式左侧栏 (AppSidebar)" as sidebar_fsm {
        [*] --> collapsed_72px: 默认收起 72px (x=36px 锁轴)
        collapsed_72px --> hover_peek_272px: 悬停 110ms (触发冻结帧避让)
        hover_peek_272px --> collapsed_72px: 移出 220ms 且无锁展守卫
        collapsed_72px --> pinned_272px: 点击 TopBar 展开钮或 ⌘B
        hover_peek_272px --> pinned_272px: 点击侧栏固定钮或 ⌘B
        pinned_272px --> collapsed_72px: 点击侧栏收起钮或 ⌘B (置 suppressHoverUntilLeave)
    }
```

### 3.2 快捷键作用域门控、侧栏冻结帧避让与历史栈跳删时序

```mermaid
sequenceDiagram
    participant User as 用户键鼠操作
    participant Shell as Renderer (Root / LiveAppSidebar / LiveTopBar)
    participant Electron as Electron Main (WebContentsView FreezeFrame)
    participant Server as ello-server (FolderService & SessionService)

    Note over User,Electron: 场景 A：推开式侧栏展开动画与原生浏览器冻结帧避让
    User->>Shell: 悬停侧栏 110ms 或按 ⌘B 切换 72px ↔ 272px
    Shell->>Shell: onAnimationTransition('start') -> useNativeBrowserOcclusion(+1)
    Shell->>Electron: IPC browserCaptureFreezeFrame(browserTabId)
    Electron-->>Shell: 返回瞬时静态帧 dataUrl 覆盖视口并隐藏原生 WebContentsView
    Shell->>Shell: 240ms 推开过渡结束 (onTransitionEnd) -> onAnimationTransition('end') 释放避让并恢复真实视口

    Note over User,Server: 场景 B：历史栈后退自动跳删与三层变焦快捷键守卫
    User->>Shell: 按下 ⌘↑ (Win Alt+↑) 或 ⌘[ (Win Alt+←)
    Shell->>Shell: 校验 IME、repeat、dialog/deck 浮层、编辑区/.xterm 焦点与路由种类
    alt LiveDeckOverlay 处于打开态且按下后退 (⌘[ / Alt+← / 鼠标侧键)
        Shell-->>User: 优先关闭一叠浮层，URL 保持不变
    else 常规历史后退 (nav.back)
        Shell->>Shell: 依据全量加载的 liveCatalog (validBotIds/validSessionIds) 跳过已删实体并步进历史栈
    else 浏览态三层变焦 (⌘↑ / ⌘↓)
        Shell->>Shell: 解析目标层 (/s/:sid ↔ /b/:botId ↔ /) 并执行 navigateWithViewTransition()
    end
```

---

## 4. 核心领域模型与字段不变量

### 4.1 侧栏分组、Bot 排序与跨端偏好模型

```mermaid
erDiagram
    BOT_FOLDERS ||--o{ BOTS : "1:N 单层分组归属 (ON DELETE SET NULL)"
    BOTS ||--o{ SESSIONS : "1:N 拥有主会话与子会话"

    BOT_FOLDERS {
        string id PK "bfld_* 前缀唯一标识"
        string name "1..64 字符组名 (允许同名)"
        int position "非负从 0 连续排序序号"
        int revision "乐观锁版本号"
        string created_at "创建时间"
        string updated_at "更新时间"
    }
    BOTS {
        string id PK "bot_* 前缀唯一标识"
        string name "唯一单名 (零 @ 前缀)"
        bool paused "是否暂停自动任务"
        bool muted "是否静音常规提醒"
        string folder_id FK "所属单层文件夹 ID (未分组为 null)"
        int folder_position "组内或未分组区排序序号"
        int revision "乐观锁版本号"
    }
    APP_SETTINGS {
        string key PK "单行主键 global"
        json value_json "全局配置 JSON (pinned_bot_ids, sidebar_sort_mode 等)"
        int revision "乐观锁版本号"
    }
```

### 4.2 导航与布局状态存储分层表

| 状态字段 | 存储归属 | 跨端同步 | 作用域与更新规则 |
| :--- | :--- | :---: | :--- |
| `bot_folders` 与 `bots.folder_id / folder_position` | 服务端 SQLite 控制库 | 是 | 单层分组与手动排序权威顺序；解散文件夹时 `ON DELETE SET NULL` 自动释放成员，绝不级联删 Bot |
| `pinned_bot_ids`、`sidebar_sort_mode` | 服务端 `app_settings`（`key = 'global'`） | 是 | 跨桌面端与 Web 同步侧栏排序与偏好 |
| `sidebar.collapsed`、`collapsedFolderIds`、`botFloor`、`fontSize`、`theme` | 本机 `ello.prefs` | 否 | 绑定当前设备阅读习惯；`botFloor` 持久化最近单 Bot OKLCH 色相保障冷启动首帧不闪烁 |
| 每会话二叉树分屏布局（`workbench` Store）、`navHistory`（路由历史栈） | 本机按 `SavedHostProfile` 隔离存储 | 否 | 按主机书签物理隔离；删除 Bot 或会话后同步裁剪失效引用与后台 `keptSessionContext` |

### 4.3 核心领域不变量

1. **单层文件夹无级联误删不变量**：`bot_folders` 无 `parent_folder_id` 列，物理表结构保证严格单层分组；删除文件夹仅将组内 `bots.folder_id` 置 `NULL`，绝不删除或暂停组内 Bot。
2. **侧栏视觉轴零漂移与遮挡对称不变量**：`AppSidebar` 展开与收起必须严格共用 `x = 36px` 视觉中轴且顶部恒定预留 `44px` macOS 红绿灯区；所有浮层、弹层与侧栏推开动画均须经 `useNativeBrowserOcclusion` 对称计数（打开/启动 `+1`，关闭/结束/卸载归 `0`），防止 Electron `WebContentsView` 永久隐藏或穿模。
3. **后台保活工作台零幽灵突变不变量**：离开 `/s/:sessionId` 后，`SessionWorkbench` 置入 `w-0 h-0 inert` 容器保活；所有会话分屏、终端与 `⌘W` 快捷键必须校验前台路由为 `session` 且无前景弹窗/一叠，绝不在全局页暗改隐藏分屏或误关受保护主会话叶节点。
4. **历史栈全量门控跳删不变量**：`LiveTopBar` 仅在 `allBotsLoaded` / `allSessionsLoaded` 全量就绪后才向 `nav-history` 发布 `validBotIds` / `validSessionIds`，杜绝分页未完时误将存活子会话判定为已删条目；执行 `←/→`、`⌘[`/`⌘]` 或鼠标侧键导航时自动跳过已删实体。

---

## 5. 跨端接口、SSE 事件与 CLI 契约

### 5.1 Public Control Plane 接口（文件夹、额度与导航数据源）

- **单层文件夹管理**：
  - `GET /v1/bot-folders`：按 `position ASC` 返回全部单层文件夹列表（随 `GET /v1/bootstrap` 一并下发）。
  - `POST /v1/bot-folders`：请求 `{ name: string, position?: number, bot_ids?: string[] }`，单事务创建文件夹并可选移入成员。
  - `PATCH /v1/bot-folders/:folder_id`：请求 `{ name?: string, position?: number, expected_revision?: number }`，原地重命名或调序。
  - `POST /v1/bot-folders/reorder`：请求 `{ ordered_ids: string[] }`，单事务批量重排文件夹。
  - `POST /v1/bot-folders/:folder_id/mark-read`：将该文件夹内成员名下的未静音、非临时未读会话批量推进至已读。
  - `DELETE /v1/bot-folders/:folder_id`：解散文件夹，成员自动回归未分组列表。
- **多供应商实时额度（供左下角 `LiveProviderQuota` 消费）**：
  - `GET /v1/harnesses`：列出全部已注册执行引擎及其安装与登录态。
  - `GET /v1/harnesses/agy/quota` 与 `GET /v1/harnesses/agy/auth/status`：实时拉取 Antigravity 各模型池周期配额与重置倒计时。
  - `GET /v1/usage?window=24h`：按引擎聚合近 24 小时真实 Token 与费用计量。

### 5.2 实时同步事件

- **Global Delta SSE（`GET /v1/events/stream`）**：
  - 文件夹新建、改名、重排、解散均通过 `WriteTx` 发射 `entity = "bot_folder"`（`action = "created" | "updated" | "deleted"`）事件；
  - Bot 分组变动、全局设置更新与会话未读变更分别发射 `entity = "bot" | "settings" | "session"` 事件，多端侧栏与画布实时对齐。

### 5.3 `ello` CLI 契约

> 窗口尺寸、推开式侧栏展收、Bot 底色微光、本地路由历史与 `⌘K` 面板属于桌面 GUI 视图层状态；Bot 按文件夹筛选列表与会话查询提供对应 CLI 契约（文件夹 CRUD 与排序通过 `/v1/bot-folders*` Public API 与侧栏管理）：

```bash
# 1. 按文件夹 ID 筛选 Bot 列表
ello bot list [--folder-id <folder_id>] [--limit 1..200] [--json|--text]

# 2. 按归属 Bot、来源 Bot、父会话、工作流或活跃状态筛选会话列表
ello session list [--bot <id|name>] [--from <bot>] [--parent-session <sid>] [--workflow <wf_id>] [--live] [--q '<keyword>'] [--include-archived] [--limit 50] [--json|--text]

# 3. 运行期查看当前会话身份与实时委派清单
ello whoami [--json|--text]
ello session show [--json|--text]
ello session delegations [session_id] [--json|--text]
```

---

## 6. 关键设计取舍

1. **推开式单侧栏 + 三层变焦，而不采用常驻多栏检查器**：常驻右侧面板和双层标签栏会大幅挤占主会话和分屏工作台的水平空间；将 Bot 配置、人设与记忆安排在 `/b/:botId` 独立大画布，将任务审阅统一于不改 URL 的全局 `LiveDeckOverlay`，让 `/s/:sessionId` 获得最大化净宽承载 1–4 格分屏。
2. **侧栏折叠/展开锁定 `x = 36px` 共轴并联动 Electron 冻结帧**：常见侧栏在展开/收起时头像与图标会左右跳动，且 Electron `WebContentsView` 在宽度动画中易出现黑边穿模；统一 `x = 36px` 像素中轴并在宽度过渡起止成对捕获/释放冻结帧，兼顾丝滑推开动效与视觉稳态。
3. **左下角多供应商额度仅展示真实数据源，绝不编造假进度条**：Antigravity 有真实周期配额接口则展示模型池进度条与重置倒计时；其余无远端配额窗口的引擎则按 `GET /v1/usage?window=24h` 诚实呈现近 24 小时 Token 与费用计量（无预算不画假条），并保持「剩余 | 已用」切换不反转健康色档位。
