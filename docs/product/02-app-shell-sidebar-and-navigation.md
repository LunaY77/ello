# 应用四栏壳层、左侧栏文件夹与全局导航规范

## 1. 业务背景与概念边界

在同时驱动多个专职 Bot、并行会话、代码文件、终端与内嵌浏览器时，桌面工作台需要在极低视觉干扰下保持清晰的层级定位，做到跨全页路由零等待切换不断流、键盘全链路无冲突直达，并防止历史子会话把左侧导航栏无限撑长。

在空间职责划分上，应用骨架严格遵循四栏分工与视图作用域隔离：
- **纯 Bot-First 左侧栏（`Sidebar`）**：仅负责置顶 Bot、单层 `bot_folders`、独立 Bot 以及当前正在使用或活跃待处理的会话导航；代码仓库文件树留在主区代码标签（`CodeBrowserPanel`）内，不在左栏做 `Bots | Files` 双模式切换。
- **后台保活与快捷键作用域隔离**：中央 `BotSpaceWorkspace` 与右侧 `WorkspacePanel` 在切往总控台、工作流、连接器、设置等全页路由时保持后台 `inert` 保活；所有工作区与标签页快捷键严格按当前激活视图作用域与焦点上下文判定，绝不在全页视图中暗改后台隐藏标签。

**功能范围**：
- **本次覆盖**：`36px` 单层顶栏与四栏空间骨架、四档视口自适应与非破坏性拖拽调宽、路由切换后台保活、`←/→` 历史栈（自动跳过已删实体）、置顶区与单层 `bot_folders`、左栏会话展示 4 条规则、`⌘K` 命令面板、以及 1:1 对齐 Orca 架构的统一快捷键注册表。
- **明确不做**：多层嵌套文件夹、多 Bot 群聊室、左栏直接挂载 Worktree 分支列表、多独立主窗口同步。

---

## 2. 界面布局与交互主链路

### 2.1 四栏空间骨架、单层顶栏与纯 Bot-First 左侧栏

![四栏应用壳层：40px 左缘导航轨、纯 Bot-First 左侧栏（置顶区 + 单层文件夹 + 活跃会话）、中央工作区与右侧四切页检查器](./assets/p02-app-shell-four-column.png)

1. **`36px` 固定单层顶栏（Top Chrome）**：
   - macOS 非全屏态左端自动预留系统红绿灯避让区；左区放置侧栏展开/收起按钮与 `←` / `→` 历史导航按钮（无论左栏展开或收起，空白顶栏区域均统一绑定双击系统窗口缩放）。
   - 中区在 Bots 路由下渲染 `SpaceTabBar`；切入 `/mission-control`、`/workflows`、`/connectors`、`/settings` 等全页路由时直接原位显示该页标题，严禁在顶栏下方再叠出第二层页面标题栏。
   - 右区与右侧检查器等宽对齐，放置 `主页 | 会话 | 记忆 | 设置` 四枚固定切页与收起按钮。
2. **`40px` 左缘导航轨（`AppRail`）与 `24px` 底栏（`ShellStatus`）**：
   - `AppRail` 上方依次排列 `Bots`、`Tasks`（有 `Needs you` 时右上角亮暖琥珀点）、`Automations`、`Connectors`、`More`（用量统计、快捷键速查、Skills 列表弹层），底部放置外观/语言与全局设置入口，支持键盘上下方向键循环聚焦。
   - `ShellStatus` 左侧展示 Antigravity 分组配额与当前会话上下文微芯片（`>= 90%` 转暖琥珀、`100%` 转红，点击打开用量弹窗），右侧展示实时连接状态与免打扰快速开关。
   - 拖拽左右栏 `ResizeHandle`、展开 `AppRail` 弹层、展开 `ShellStatus` 免打扰弹层以及打开 `⌘K` 面板时，全部对称调用 `useNativeBrowserOcclusion` 临时避让 Electron 原生 `WebContentsView`，防止原生浏览器视口遮挡浮层或吞掉拖拽手势。
3. **四档视口响应与非破坏性挤压**：
   - **宽屏（`>= 1280px`）**：四栏完整并存（左栏可拖范围 `200–360px`、默认 `252px`；右栏可拖范围 `320–760px`、默认 `440px`）。
   - **中屏（`1024–1279px`）**：四栏并存，空间不足时按「先收紧右栏显示上限 → 再收紧左栏显示上限」顺序让位，优先保障中央主区可读宽度。
   - **紧凑屏（`768–1023px`）**：左右侧栏互斥展开，展开一侧自动收起另一侧。
   - **窄屏（`< 768px`，含桌面最小窗宽 `720px` 边界）**：左右侧栏转为遮罩互斥抽屉。
   - **偏好保护**：拖拽分割线保持 `0ms` 跟手（双击或聚焦按 `Enter` 复位默认宽），按钮展开/收起采用 `500ms` 过渡；窗口临时拉窄引发的自动挤压仅作用于渲染期计算值，拉回宽屏后立即还原用户此前拖好的偏好宽度。
4. **纯 Bot-First 左侧栏层级与会话 4 条规则（上图左栏）**：
   - 自上而下依次为：`Search` 搜索触发条 → `Bots` 分区头（行内轻搜、最近/活跃度/手动排序与未读/暂停筛选、`+` 新建 Bot/文件夹菜单） → **置顶区（`Pinned`）** → **单层文件夹（`BotFolderRow`）** → **未分组 `BotRow`** → 底部 **`HostSwitcher`**。
   - **置顶与单层文件夹交互**：置顶 Bot 仅在顶部置顶区单份渲染，不在原所属文件夹内重复出现，取消置顶后按 `folder_id` 自动归回原文件夹；点击「新建文件夹」在列表顶部直接插入自动聚焦行内输入框（回车/失焦创建、`Esc` 取消）；双击文件夹名原地改名；点击「解散文件夹」零弹窗立即将成员释放回未分组区，并在底部弹出 `4.8s` 撤销 Toast（鼠标悬停或窗口失焦暂停计时）。
   - **文件夹「所见即所清」规则**：文件夹折叠态右侧按 `Needs you > 未静音未读 > 静音未读 > 成员数` 择一展示聚合标（有成员运行时亮呼吸点），且折叠统计与菜单「全部标记已读」严格只作用于当前留在文件夹内的未置顶成员。
   - **左栏会话展示 4 条硬规则**：
     1. 展示该 Bot 工作区当前已打开为标签页（含右分屏）的会话；
     2. 展示其他 Bot 经邮箱、会话移交或 Swarm 派入的活跃或未读会话，并在标题旁标注纯名来源 `← <源 Bot 名>`；
     3. 在顶栏点 `×` 关闭标签且处于空闲已读态的会话立即从左栏撤出，完整保留在右侧栏 `会话` 历史树内（行内轻搜可跨全量历史检索并临时展开命中项）；
     4. 跨 Bot 委派会话（`delegation`）拥有完整独立底部输入框，用户可直接打字干预、排队或打断，无需切回发起方父会话。

### 2.2 `⌘K` 全局命令面板与统一快捷键体系

![⌘K 全局命令面板：按待你处理、Bot、会话、工作区与全局命令五组聚合检索，支持 @ 单 Bot 过滤与数字直达](./assets/p02-command-palette-search.png)

1. **`⌘K` 命令面板（`CommandPaletteDialog`）**：
   - 按下 `⌘K`（Windows/Linux `Ctrl+K`）`0ms` 瞬开，按 `Esc` 关闭并将键盘焦点精确归还触发前元素；空输入时敲 `@` 切换为单 Bot 作用域过滤芯片。
   - 结果固定按 5 组优先级排序：**`Needs you`**（汇总全部 `status = 'needs_you'` 工作项与挂起审批） → **`Bots`** → **`Sessions`**（含主会话与已归档历史会话） → **`Workspaces & Worktrees`**（点选次级 Worktree 精准定位该目标 Worktree，不误跳 `is_primary` 主目录） → **`Commands`**（直达 `/mission-control`、`/workflows`、`/connectors`、用量弹窗、快捷键表、切换/添加主机）。
   - 面板打开期间按 `⌘1`–`⌘9`（Windows/Linux `Ctrl+1`–`Ctrl+9`）直接跳往列表前 9 条结果，同时屏蔽底层工作区切 Bot 动作。
2. **对齐 Orca 架构的全局与分域快捷键表**：
   - 采用单一声明式命令注册表（`KeybindingDefinition`）管理全部快捷键，主进程 `before-input-event` 仅拦截显式窗口级白名单组合键（防止内嵌 `WebContentsView` 或富文本吞键），同时将 `Ctrl+R / Ctrl+U / Ctrl+E / Ctrl+C` 等终端 Readline 组合键原样放行至 PTY，并规避 Windows/Linux 上 `Ctrl+Alt+<字母>` 与 `AltGr` 输入法的冲突。

| 动作 ID | 功能说明 | 生效作用域（`scope`） | macOS 默认键位 | Windows / Linux 默认键位 |
| :--- | :--- | :---: | :---: | :---: |
| `palette.toggle` | 打开全局搜索与命令面板 | `global` | `⌘K` | `Ctrl+K` |
| `workspace.new` | 进入新建对话画布（`/new`） | `global` | `⌘N` / `⌘⇧O` | `Ctrl+N` / `Ctrl+Shift+O` |
| `sidebar.left.toggle` | 展开或收起左侧栏 | `global` | `⌘B` | `Ctrl+B` |
| `sidebar.right.toggle` | 展开或收起右侧检查器（仅 Bots 视图可触发） | `bots` | `⌘L` | `Ctrl+L` |
| `history.back` / `forward` | 跨页面与工作区历史后退 / 前进 | `global` | `⌘⌥←` / `⌘⌥→` | `Ctrl+Alt+←` / `Ctrl+Alt+→` |
| `view.missionControl` | 急跳全局总控台（`/mission-control`） | `global` | `⌘⇧U` | `Ctrl+Shift+U` |
| `view.usage` | 打开用量与成本统计弹窗 | `global` | `⌘U` | `Ctrl+U` |
| `app.settings` | 打开全局设置（预留终端 `Ctrl+,`） | `global` | `⌘,` | 未默认占用（可自定义） |
| `app.shortcuts` | 打开键盘快捷键速查表 | `global` | `⌘/` | `Ctrl+/` |
| `zoom.in` / `out` / `reset` | 放大 / 缩小 / 重置界面字号（`12–18px`） | `global` | `⌘=` / `⌘-` / `⌘0` | `Ctrl+=` / `Ctrl+-` / `Ctrl+0` |
| `focus.cycleRegion` | 在当前可见区域间循环切焦点（跳过隐藏区） | `global` | `F6` / `⇧F6` | `F6` / `Shift+F6` |
| `bot.selectByIndex` | 跳转左栏第 `1–9` 个可见 Bot（面板开时跳结果） | `bots` / `palette` | `⌘1`–`⌘9` | `Ctrl+1`–`Ctrl+9` |
| `tab.selectByIndex` | 切换当前工作区第 `1–9` 个标签并同步路由 URL | `tabs`（仅 Bots） | `⌃1`–`⌃9` | `Alt+1`–`Alt+9` |
| `tab.newTerminal` | 在当前工作区新建/聚焦终端标签（`⌘J` 对称打开或收起当前终端标签） | `tabs`（仅 Bots） | `⌘T` / `⌘J` | `Ctrl+T` / `Ctrl+J` |
| `tab.newBrowser` | 在当前工作区新建内置浏览器标签 | `tabs`（仅 Bots） | `⌘⇧B` | `Ctrl+Shift+B` |
| `tab.newBrowserSplitRight` | 在右分屏新建内置浏览器标签 | `tabs`（仅 Bots） | `⌘⌥B` | 未默认占用（防 `AltGr`） |
| `space.splitRight` | 开启或切换中央工作区左右双分屏 | `tabs`（仅 Bots） | `⌘D` / `⌘\` | `Ctrl+Shift+D` / `Ctrl+\` |
| `tab.close` | 关闭当前激活子标签（非可关标签时放行原生关窗） | `tabs`（仅 Bots） | `⌘W` | `Ctrl+W` |
| `tab.reopenClosed` | 恢复最近关闭的工作区标签 | `tabs`（仅 Bots） | `⌘⇧T` | `Ctrl+Shift+T` |
| `tab.prevAll` / `nextAll` | 跨所有类型循环切换上一 / 下一标签 | `tabs`（仅 Bots） | `⌘⇧[` / `⌘⇧]` | `Ctrl+Shift+[` / `Ctrl+Shift+]` |
| `tab.previousRecent` | 按最近使用顺序（MRU）切换工作区标签 | `tabs`（仅 Bots） | `⌃Tab` | `Ctrl+Tab` |
| `browser.focusAddressBar` | 聚焦内置浏览器地址栏（优先于右栏 `⌘L`） | `browser` | `⌘L` | `Ctrl+L` |
| `browser.back` / `forward` | 内置浏览器网页后退 / 前进（与右栏设置返回同级） | `browser` / `inspector` | `⌘[` / `⌘]` | `Alt+←` / `Alt+→` |
| `editor.save` | 保存当前编辑文件或 `SOUL.md` / 记忆文稿 | `editor` | `⌘S` | `Ctrl+S` |

---

## 3. 状态流转与端到端调用时序

### 3.1 路由切换后台保活与视口自适应状态机

```mermaid
stateDiagram-v2
    [*] --> cold_restore: 冷启动进入根路径 /
    cold_restore --> bots_space_active: 恢复上次有效 /b/{botId} 或 /s/{sid} (禁止自动恢复到 /settings)
    cold_restore --> home_canvas: 无历史记录或显式访问 /new

    bots_space_active --> fullpage_with_inert_space: 切往 /mission-control | /workflows | /connectors | /settings
    bots_space_active --> new_canvas_with_inert_space: 按 ⌘N 进入 /new 新建画布

    state "全页视图激活 (BotSpaceWorkspace + WorkspacePanel 保持 w-0 inert 保活)" as fullpage_with_inert_space
    state "新建画布激活 (原 BotSpaceWorkspace 保持后台挂载不销毁)" as new_canvas_with_inert_space

    fullpage_with_inert_space --> bots_space_active: 点击 AppRail Bots / ⌘K 跳转 / 历史后退 (0ms 还原滚动、PTY 与 WebContentsView)
    new_canvas_with_inert_space --> bots_space_active: 发送首条消息落入会话或切回原 Bot

    state bots_space_active {
        [*] --> wide_four_col: 视口 >= 1280px (四栏展开，应用用户拖拽偏好宽)
        wide_four_col --> medium_clamped: 1024px..1279px (先钳制右栏再钳制左栏，不改偏好存储)
        medium_clamped --> compact_mutex: 768px..1023px (左右侧栏互斥展开)
        compact_mutex --> narrow_drawer: < 768px (遮罩互斥抽屉)
        narrow_drawer --> wide_four_col: 拉回 >= 1280px (无损还原原拖拽偏好宽)
    }
```

### 3.2 快捷键多级门控与单层文件夹「所见即所清」时序

```mermaid
sequenceDiagram
    participant User as 用户键鼠输入
    participant Main as Electron Main (window-shortcut-policy)
    participant Dispatch as Renderer (app-commands & nav-history)
    participant Server as ello-server (BotFolderService)
    participant DB as SQLite + Outbox SSE

    Note over User,Dispatch: 场景 A：跨视图快捷键作用域门控与历史回退跳删
    User->>Main: 按下快捷键 (如 Ctrl+1 / ⌘W / ⌘⌥←)
    Main->>Main: resolveWindowShortcutAction 匹配窗口白名单 (非白名单直接放行至 PTY/网页)
    Main-->>Dispatch: IPC 转发命令动作 ID
    Dispatch->>Dispatch: 校验 IME 组字、模态框状态与 activeRoute 作用域
    alt 当前位于 /settings 且按下 tab.close (⌘W) 或 tab.selectByIndex
        Dispatch-->>Main: handler 返回 false (不调 preventDefault，保留系统原生行为且不改隐藏标签)
    else 按下 history.back (⌘⌥←)
        Dispatch->>Dispatch: 沿 nav-history 向前扫描并执行 isLiveEntry(bots, sessions) 跳过已删实体
        Dispatch->>Dispatch: 执行 history.go(delta) 同步 URL 与 SpaceTabBar 激活标签
    end

    Note over User,DB: 场景 B：文件夹「全部标记已读」（排除顶部置顶 Bot）
    User->>Dispatch: 点击文件夹菜单「全部标记已读」
    Dispatch->>Server: POST /v1/bot-folders/:folder_id/mark-read (exclude_bot_ids: pinnedBotIds)
    Server->>DB: WriteTx 仅将该文件夹下未置顶且未归档 Bot 的未读会话推进 last_read_seq = latest_seq
    DB-->>Dispatch: Global SSE 推送 session 与 bot 未读计数清零事件
```

---

## 4. 核心领域模型与字段关系

### 4.1 左侧栏文件夹与跨端导航偏好模型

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
        int folder_position "组内或未分组区手动排序序号"
        int revision "乐观锁版本号"
    }
    APP_SETTINGS {
        string key PK "单行主键 global"
        json value_json "全局配置 JSON (扩展 pinned_bot_ids[], sidebar_sort_mode)"
        int revision "乐观锁版本号"
    }
```

### 4.2 导航与布局状态存储分层表

| 状态字段 | 存储归属 | 跨端同步 | 作用域与更新规则 |
| :--- | :--- | :---: | :--- |
| `bot_folders` 与 `bots.folder_id / folder_position` | 服务端 SQLite 控制库 | 是 | 单层分组与手动排序权威顺序；解散文件夹时 `ON DELETE SET NULL` 自动释放成员，绝不级联删 Bot |
| `pinned_bot_ids`、`sidebar_sort_mode` | 服务端 `app_settings`（`key = 'global'`） | 是 | 跨桌面端、Web 与移动端同步主力置顶 Bot 列表（保留原 `bots.folder_id` 以便取消置顶归位） |
| `sidebarWidth`、`rightPanelWidth`、`collapsedFolderIds`、`fontSize`、`theme` | 本机 `ello.prefs` | 否 | 绑定当前显示器尺寸与本机阅读习惯，窗口缩窄时仅临时钳制渲染宽度而不覆写存储值 |
| `spacesByKey`（工作区已开标签与分屏布局）、`navHistory`（最近 100 条路由栈） | 本机按 `HostProfile` 隔离存储 | 否 | 按主机书签物理隔离；冷启动打开 `/` 时仅恢复最近有效 `/b/:id` 或 `/s/:id`，忽略 `/settings` 等工具页 |

### 4.3 核心领域不变量

1. **单层文件夹无级联误删不变量**：`bot_folders` 无 `parent_folder_id` 列，从物理表结构根绝多层嵌套；删除文件夹仅将组内 `bots.folder_id` 置 `NULL`，任何情况下不会删除或暂停组内 Bot。
2. **置顶单份渲染与「所见即所清」不变量**：处于 `pinned_bot_ids` 中的 Bot 在左栏仅渲染于顶部置顶区，不计入原文件夹折叠态的未读/待处理数字，也不被原文件夹的「全部标记已读」操作清掉未读状态。
3. **后台保活视图零幽灵突变不变量**：当 `isBotsWorkspaceRoute(route.kind) === false` 或顶层模态框打开时，所有 `scope === 'tabs'` 的动作处理器必须拒绝执行且不得阻断浏览器默认事件，后台 `w-0 inert` 容器内的标签集合、分屏开关与滚动位点保持严格只读。
4. **历史栈存活可达不变量**：通过 `←/→` 或 `history.back/forward` 移动历史游标时，目标条目关联的 `botId` 或 `sessionId` 必须在当前主机存活缓存中存在；已删除条目在导航时即时跳过，且切标签动作（包括 `⌃1–9` / `Alt+1–9`）必须同步调用 `syncRouteToTab` 保持地址栏与激活标签一致。

---

## 5. 跨端接口、SSE 事件与 CLI 契约

### 5.1 Public Control Plane 接口（文件夹与侧栏排序）

- **`GET /v1/bot-folders`**：按 `position ASC` 返回全部单层文件夹列表（亦随首屏 `GET /v1/bootstrap` 一并下发）。
- **`POST /v1/bot-folders`**：请求 `{ name: string, bot_ids?: string[] }`，单事务创建文件夹并可选将一批活跃/暂停 Bot 移入该组。
- **`PATCH /v1/bot-folders/:folder_id`**：请求 `{ name: string, expected_revision: number }`，原地重命名文件夹。
- **`POST /v1/bot-folders/reorder`**：请求 `{ ordered_ids: string[] }`，单事务按传入顺序批量重排全部单层文件夹（仅重排文件夹顺序；组内 Bot 手动排序通过 `PATCH /v1/bots/:bot_id` 更新 `folder_id` 与 `folder_position`）。
- **`POST /v1/bot-folders/:folder_id/mark-read`**：请求 `{ exclude_bot_ids?: string[] }`，将该文件夹内未排除（非置顶）成员名下的未静音未读会话批量推进至已读。
- **`DELETE /v1/bot-folders/:folder_id`**：解散文件夹，组内成员自动回到未分组列表。

### 5.2 实时同步事件

- **Global Delta SSE（`GET /v1/events/stream`）**：
  - 文件夹新建、改名、重排、解散均通过 `WriteTx` 发射 `entity = "bot_folder"`（`action = "created" | "updated" | "deleted"`）事件；
  - Bot 跨文件夹拖拽或置顶偏好更新分别发射 `entity = "bot"` 与 `entity = "settings"` 事件，多窗口与跨端侧栏实时对齐。

### 5.3 `ello` CLI 契约

> 窗口尺寸、分屏开关、本地路由历史与 `⌘K` 面板属于纯 GUI 视图层状态，不设服务端接口或 CLI 命令；文件夹组织、Bot 归组与会话列表提供完整 CLI 对等能力：

```bash
# 1. 查看与管理单层 Bot 文件夹
ello bot folder list [--json|--text]
ello bot folder create --name '核心研发组' [--bot <bot_id_or_name>]... [--json|--text]
ello bot folder rename <folder_id> --name '基础架构组'
ello bot folder reorder <folder_id_1> <folder_id_2> ...
ello bot folder mark-read <folder_id> [--exclude-pinned]
ello bot folder ungroup <folder_id>

# 2. 将 Bot 移入文件夹、移回未分组或置顶/取消置顶
ello bot move <bot_id_or_name> --folder <folder_id|none>
ello bot pin <bot_id_or_name>
ello bot unpin <bot_id_or_name>

# 3. 按文件夹、未读或活跃态筛选 Bot 与会话
ello bot list [--folder-id <folder_id>] [--include-paused] [--limit 1..200] [--json|--text]
ello session list [--bot <bot_id_or_name>] [--unread-only] [--include-archived] [--json|--text]
```

---

## 6. 关键设计取舍

1. **维持纯 Bot-First 左侧栏，不做左栏 `Bots | Files` 双模式切换**：部分 Bot 并未绑定代码仓库（如日常资讯、飞书助理或运维巡检 Bot），若把代码树塞进左栏会产生大量无意义的空态切换，还会与主区 `CodeBrowserPanel` 的代码树形成两套重复控件；让左栏专注管人与当前活跃对话、主区标签专注管代码与终端，职责边界最清晰。
2. **全页路由采用 `w-0 inert` 后台同时保活中栏与右栏，而非路由卸载重建**：终端 PTY 输出流、内嵌浏览器登录态与万行对话滚动位置一旦随路由切换卸载就会引发重连闪烁与现场丢失；保留后台挂载并通过统一 `app-commands` 作用域门控切断隐藏区的键盘与焦点响应，兼顾 0ms 秒切体验与键盘安全性。
3. **对齐 Orca 统一命令注册表拆分快捷键作用域，彻底终结硬编码抢键**：将左栏（`⌘B`）、右栏（`⌘L`）、工作区双分屏（`⌘D` / `⌘\`）、跳 Bot（`⌘1–9`）与切标签（`⌃1–9` / `Alt+1–9`）按平台与活跃焦点域正交分配，既消除两段监听器争抢同一组合键的死锁，又避免在 Windows/Linux 上误踩 `AltGr` 与 Shell Readline 热键。
