# Ello 前端视觉与动效设计系统（`DESIGN.md`）

本文档定义 Ello 客户端（`client/packages/app/` 与 `client/packages/desktop-electron/`）的纯前端视觉设计系统：纸墨无框空间几何、Light 与 Dark 全量语义色彩与表面 Token 真值表、硬性视觉与信息克制禁令、字体字号与同心圆角阶梯、Emil 动效曲线体系，以及无障碍标准与自动化静态守卫门禁。

- **真值源码**：`client/packages/app/src/index.css`、`client/packages/app/src/features/approvals/components/deck/deck.css`、`client/packages/desktop-electron/src/electron-types.ts`、`client/packages/app/public/theme-boot.js`
- **边界声明**：本文档仅定义跨全站通用的视觉、排版、空间、动效与无障碍规范；各业务特性的交互状态机与全栈接口契约统一见 [`docs/features/01..13`](docs/README.md)。

---

## 目录

1. [纸墨无框视觉语言与桌面空间几何](#1-纸墨无框视觉语言与桌面空间几何)
2. [Light 与 Dark 全量语义色彩与表面 Token 真值表](#2-light-与-dark-全量语义色彩与表面-token-真值表)
3. [硬性视觉与信息克制禁令](#3-硬性视觉与信息克制禁令)
4. [排版字体栈、6 档字号阶梯与 7 档同心圆角](#4-排版字体栈6-档字号阶梯与-7-档同心圆角)
5. [Emil 动效曲线体系与系统减动效规范](#5-emil-动效曲线体系与系统减动效规范)
6. [无障碍标准、6 项自动化 UI 静态守卫与 Storybook 门禁](#6-无障碍标准6-项自动化-ui-静态守卫与-storybook-门禁)

---

## 1. 纸墨无框视觉语言与桌面空间几何

### 1.1 纸墨双层空间与 95% 中性灰阶骨架

1. **95% 无色相中性灰阶 + 四类高信噪比语义色**：
   - 工作台骨架采用无色相中性灰阶，不引入装饰性高饱和品牌底色，确保工程师长时间阅读代码 Diff、终端输出与多轮长文本时不产生视觉疲劳。
   - 彩色仅在表达明确系统状态时出现：**暖琥珀**（`Needs you` 待人工拍板微点与 `<= 20px` 微计数）、**静冷蓝**（运行中呼吸点、加载细线与超链接）、**克制绿 / 克制红**（完成/在线/Diff 新增 vs 失败/危险删除/Diff 删除）以及代码块词法高亮。
2. **环境底板（`--floor`）与工作纸面（`--paper`）双层结构**：
   - 窗口最底层铺设 `--floor` 环境底板；推开式侧栏、全页设置单轨目录与顶部 `44px` 面包屑无框顶栏直接立于 `--floor` 之上，不画冗余分割外框。
   - 主工作区内容装入圆角为 `14px`（`--radius-paper`）的 `--paper` 主纸面，依靠 `--paper-lift`（`1px` 微透明描边叠加极轻阴影，映射类名 `shadow-paper-lift`）自然浮起；纸面内部的次级对照区（如一叠右栏只读原话面板）则下沉至 `--paper-inset`。
   - 当路由处于单 Bot 上下文且用户开启底色微光偏好时，标记了 `[data-bot-floor]` 的容器会按该 Bot 头像提取的 OKLCH 色相（`--bot-hue`）与色度系数（`--bot-chroma`，默认 `0` 为纯中性灰，开启后有效区间 `0.35–1.3`）注入极低饱和环境微光（Light 基准色度 `0.009`、Dark 基准色度 `0.012`）。
3. **默认深色与首帧零闪白启动**：
   - 默认启用深色主题（`dark`），支持 `dark / light / system` 三态切换。
   - 首帧绘制前，`public/theme-boot.js` 同步读取 `localStorage['ello.prefs']`，在浏览器首次光栅化前写入 `<html class="dark">`、`color-scheme`、`lang`、`[data-bot-floor]`、`--bot-hue`/`--bot-chroma` 与桌面端缩放倍率；Electron 主进程在创建窗口前同步读取 `window-theme.json` 设置 `nativeTheme.themeSource` 与原生首帧 `backgroundColor`（Dark `#0a0a0b` / Light `#ffffff`），冷启动与调窗全程零白屏闪烁。

### 1.2 桌面窗口、macOS `44px` 顶栏与 `54px` 红绿灯精确几何

所有壳层几何常数在 `electron-types.ts` 与 `components/layouts/chrome/` 中严格锁定：

```text
x: 0          12                  66    72   76                                  W
   ┌──────────┬───────────────────┬─────┬────┬───────────────────────────────────┐ y: 0
   │          │  ●     ●     ●    │ 6px │    │  ←  →   面包屑导航路径      动作区 │
   │   12px   │   54px 红绿灯集群  │ 留白│    │          44px 无框顶栏            │
   │          │  (y: 14..30px)    │     │    │      (垂直中轴 y = 22px)          │
   ├──────────┴───────────────────┴─────┤    ├───────────────────────────────────┤ y: 44
   │   72px 收起侧栏 ↔ 272px 展开侧栏    │    │    --paper 主工作纸面 (r = 14px)   │
   │       (共享视觉中轴 x = 36px)       │    │                                   │
```

| 空间维度 | 精确几何真值 | 对齐与防碰撞不变量 |
| :--- | :--- | :--- |
| **主窗口尺寸** | 默认 **`1200 × 800`**，最小锁定 **`720 × 480`** | 任意视口在 `>= 720px` 宽度下保证零横向滚动溢出、零控件文字截断重叠 |
| **无框顶栏高度** | **`44px`**（`MAC_TOPBAR_HEIGHT_PX = 44`） | 顶栏可拖拽区挂载 `.app-drag-region`（`-webkit-app-region: drag`），内部所有按钮、输入框、链接、页签与角色控件自动强制 `no-drag` |
| **macOS 红绿灯坐标与占宽** | `titleBarStyle: 'hiddenInset'`<br>**`MAC_TRAFFIC_LIGHT_POSITION = { x: 12, y: 14 }`**<br>**`MAC_TRAFFIC_LIGHT_CLUSTER_WIDTH_PX = 54`** | • **垂直居中**：AppKit 按钮帧高 `16px`（内含 `12px` 圆点），`16 + 2 × 14 = 44px`；圆点落位于 `y: 16..28px`，中轴精准对齐 **`y = 22px`**；<br>• **水平留白**：三颗按钮帧（`14 + 6 + 14 + 6 + 14`）占据 **`x: 12..66px`**，在 `72px` 收起态侧栏右界前留出 **`6px` 安全净空**；全屏或 Windows/Linux 下自动回收留白 |
| **推开式侧栏双态宽度** | 收起 **`72px`** ↔ 展开 **`272px`**（全页设置单轨目录同为 `272px`） | 收起与展开严格共享 **`x = 36px`** 视觉中轴（`30px` 头像固定 `x: 21..51px`，`16px` 导航图标固定 `x: 28..44px`），展收过程图标水平位移为 **`0.0px`** |
| **三档纸面阅读最大宽度** | • **`720px`**（`--chat-column-max-w: calc(720rem / 14)`）<br>• **`960px`**（宽幅数据图表区）<br>• **`1000px`**（高密度全局列表区） | • `720px` 用于对话主列（无气泡 Assistant 正文与 Composer 右缘 `0px` 对齐）及常规表单设置分区（8 个活跃分区中的 7 个）；<br>• `960px` 用于宽幅趋势图与 44 周热力图（如 `/settings/usage`）；<br>• `1000px` 用于全局多列筛选表格纸面（如 `/mission-control`） |
| **分屏与浮层容器约束** | • 分屏单格下限 **`320 × 200px`**（单会话上限 `4` 格）<br>• 全局一叠左栏 **`484px`**（`<= 1080px` 收窄为 **`416px`**）<br>• 双列泳道单列下限 **`672px`** | 窄于阈值时自动合并标签或切换单列/上下堆叠，绝不挤压出不可读的细条窗格 |

### 1.3 四档响应式视口断点（`720 / 960 / 1280 / 1600px`）

| 断点档位 | 空间布局自适应规则 |
| :--- | :--- |
| **`720px`**（桌面最小锁定宽） | 侧栏默认收起为 `72px`；顶栏路径按 `@container` 容器宽度折叠中间层级；首页画布采用单列泳道；全局一叠（`@container` 与 `@media (max-width: 959px)` 双保险）切换为上下堆叠；全页设置隐藏左侧 `272px` 导航栏，切换为顶部 `44px` 紧凑导航条 |
| **`960px`**（双栏展开阈值） | 全页设置恢复左侧 `272px` 单轨目录与右侧内容纸面并排；全局一叠恢复左详情栏 + 右 `bg-paper-inset` 原话切片左右分栏 |
| **`1280px`**（标准研发基准宽） | `272px` 固定展开侧栏与主工作区 `--paper` 并排宽裕显示；会话二叉树分屏可并排展开左右双格（均充裕高于 `320px` 下限） |
| **`1600px`**（大屏多任务宽） | 视口 `>= 1440px` 时首页画布自动展开双列泳道栅格（每列 `>= 672px`）；会话二叉树分屏可从容并排 2–4 个工具窗格；`960px` 与 `1000px` 宽幅纸面完整舒展 |

---

## 2. Light 与 Dark 全量语义色彩与表面 Token 真值表

所有色彩与层次 Token 唯一定义于 `client/packages/app/src/index.css`，通过 Tailwind CSS `4.3.3` `@theme inline` 映射为语义工具类。暗色主题不靠厚重投影，而是靠严密的表面明度阶梯区分空间前后关系：
`#0a0a0b`（`--background`） < `#101013`（`--surface-expanded`） < `#141416`（`--sidebar`） < `#17171a`（`--card`） < **`#1a1a1d`（`--paper`）** < `#1b1b1f`（`--muted`） < `#1c1c20`（`--popover`） < `#1e1e22`（`--secondary`） < `#26262b`（`--accent`）。

### 2.1 四级语义 Z-Index 层级

| CSS Token | 数值 | 空间归属层 |
| :--- | :-: | :--- |
| `--z-sidebar` | `20` | 推开式侧栏（含 `hover-peek` 浮出态）与设置导航栏 |
| `--z-deck` | `30` | 全局唯一「一叠」审阅台浮层 |
| `--z-overlay` | `50` | 居中模态对话框、`⌘K` 命令面板、Popover、Select 与下拉菜单（对齐 Radix `z-50`） |
| `--z-toast` | `70` | 顶层轻量结果提示 Toast（Sonner） |

### 2.2 底板、纸面、基础表面、文本与状态色完整真值表

| 语义类别 | CSS Token | Light (`:root`) | Dark (`.dark`) | 视觉用途与对比度约束 |
| :--- | :--- | :--- | :--- | :--- |
| **底板与纸面** | `--floor` | `oklch(0.935 calc(0.009 * var(--bot-chroma, 0)) var(--bot-hue, 260))` | `oklch(0.155 calc(0.012 * var(--bot-chroma, 0)) var(--bot-hue, 260))` | 全窗环境底板；`[data-bot-floor]` 支持子树按 `--bot-hue`/`--bot-chroma` 独立重算 |
| | `--paper` | **`#ffffff`** | **`#1a1a1d`** | 主工作区圆角纸面（`14px`）、一叠主体、设置主纸面 |
| | `--paper-inset` | `var(--muted)`（`#f2f2f4`） | `color-mix(in srgb, var(--foreground) 7.5%, var(--paper))` | 纸面内嵌凹槽面（如一叠右侧只读原话面板） |
| | `--paper-lift` | `0 0 0 1px rgb(15 16 18 / 0.06), 0 1px 2px rgb(15 16 18 / 0.05)` | `0 0 0 1px rgb(255 255 255 / 0.07)` | 纸面边缘描边与微抬升阴影（`shadow-paper-lift`） |
| **基础灰阶表面** | `--background` | `#ffffff` | `#0a0a0b` | 根画布基色与代码编辑器视口底色 |
| | `--sidebar` | `#f5f5f6` | `#141416` | 次级侧栏与抽屉表面 |
| | `--card` | `#fafafa` | `#17171a` | Composer 输入框、代码块容器（`[data-streamdown='code-block']`）、分组卡片 |
| | `--popover` | `#ffffff` | `#1c1c20` | 菜单、自动补全、`⌘K` 命令面板与额度浮层 |
| | `--secondary` | `#f0f0f2` | `#1e1e22` | 次级操作按钮与行内中性胶囊 |
| | `--muted` | `#f2f2f4` | `#1b1b1f` | 用户消息气泡、分段切换底槽、行内 `code`、骨架屏 |
| | `--accent` | `#e9e9ec` | `#26262b` | 列表行指针悬停与激活态高亮底 |
| | `--surface-expanded` | `#f6f6f8` | `#101013` | 折叠行展开后的内嵌详情底面 |
| **前景与文字** | `--foreground` | `#0f1012` | `#ededef` | 主标题、正文、未静音未读数（全表面 `>= 4.5:1`） |
| | `--muted-foreground` | `#56585f` | `#9c9ea6` | 时间戳、工具过程行、次级元数据（全表面 `>= 4.5:1`） |
| | `--muted-faint` | `#6e7078` | `#7f818b` | 面包屑分隔符与弱装饰标点 |
| | `--primary` / `--primary-foreground` | `#17171a` / `#fafafa` | `#ededef` / `#141416` | 每屏主操作按钮（对比度 `>= 4.5:1`） |
| | `--link` | `#1f55a6` | `#82b6f6` | 正文链接与推荐项标记（全表面 `>= 4.5:1`） |
| **描边与焦点** | `--border` / `--border-subtle` | `#e4e4e7` / `#ededf0` | `#27272c` / `#1e1e23` | `1px` 容器分隔线与次级细导轨 |
| | `--input` | `#74767e` | `#757780` | 表单输入控件显式边界（全表面对比度 **`>= 3:1`**） |
| | `--ring` | `#52545c` | `#8b8d96` | `:focus-visible` `2px` 键盘焦点环（全表面对比度 **`>= 3:1`**） |
| **语义状态色** | `--running` | `#2563eb` | `#60a5fa` | 运行中呼吸圆点、加载进度细线 |
| | `--success` | `#146c35` | `#4ade80` | 完成勾选、在线状态点（全表面 `>= 4.5:1`） |
| | `--warning` | `#934700` | `#f2b450` | 待拍板文字与紧凑数字（全表面 `>= 4.5:1`） |
| | `--warning-dot` | `#d97706` | `#f59e0b` | `6–10px` 待拍板状态圆点 |
| | `--warning-surface` | `color-mix(in srgb, var(--warning-dot) 11%, var(--background))` | `color-mix(in srgb, var(--warning-dot) 12%, var(--background))` | **仅限高度 `<= 20px` 的微胶囊与小计数徽标，严禁铺大容器** |
| | `--destructive` / `--destructive-foreground` | `#c81e1e` / `#ffffff` | `#ff7b7b` / `#1a0505` | 错误警示、终止运行、危险删除按钮（`>= 4.5:1`） |
| **上下文分布条** | `--bar-prompt` / `--bar-tools` / `--bar-messages` / `--bar-free` | `#18181b` / `#767882` / `#b8bac2` / `#ececf0` | `#e4e4e8` / `#7b7d87` / `#45464f` / `#222228` | 上下文窗口分段占用条四色阶梯 |
| **代码 Diff** | `--diff-add-bg` / `--diff-add-gutter` / `--diff-add-fg` / `--diff-add-word` | `#e8f8ed` / `#d6f1df` / `#146c35` / `#b5e5c5` | `#143320` / `#193d27` / `#6ee7a0` / `#215736` | 新增代码行底、行号槽、前景字（`>= 4.5:1`）与词级差异 |
| | `--diff-del-bg` / `--diff-del-gutter` / `--diff-del-fg` / `--diff-del-word` | `#fdebec` / `#fad8db` / `#b42323` / `#f6bcc1` | `#3d181c` / `#491b20` / `#fca5a5` / `#6e242b` | 删除代码行底、行号槽、前景字（`>= 4.5:1`）与词级差异 |
| **语法与终端** | `--hl-kw` / `--hl-str` / `--hl-fn` / `--hl-cls` / `--hl-com` / `--hl-num` | `#6a3fd1` / `#17784a` / `#1f5fbf` / `#0f7385` / `#7d8597` / `#b0306b` | `#b7a6ff` / `#8fd6a8` / `#7fc3ff` / `#8ad8e6` / `#6c7486` / `#f0a3c4` | 代码阅读器词法高亮；`--term-*` 同步映射终端底色（`#fafafa` / `#17171a`）与 16 色 ANSI |
| **遮罩与阴影** | `--overlay` | `rgb(15 16 18 / 0.32)` | `rgb(4 5 8 / 0.62)` | 模态弹窗与全局一叠背景遮罩（配 `--shadow-sm` / `--shadow-md` / `--shadow-lg`） |

### 2.3 宿主隔离安全面（`.security-surface`）与局部派生变量

权限审批卡与安全确认横幅外层统一挂载 `.security-surface`（定义于 `index.css` `@layer components`）。该作用域不仅定义独立的 `--sec-*` 纯中性色板，还将内部 `--background`、`--card`、`--muted`、`--secondary`、`--foreground`、`--border`、`--warning`、`--destructive`、`--primary` 显式重映射回 `--sec-*`，防止外层 Bot 环境色或自定义容器变量穿透破坏高危审批信息的可读性：

| 安全面 Token | Light | Dark | 说明 |
| :--- | :--- | :--- | :--- |
| `--sec-bg` / `--sec-surface` | `#ffffff` | `#16161a` | 纯中性安全卡片底色（`--sec-surface-amber` / `--sec-border-amber` 已 `@deprecated`，严禁组件消费） |
| `--sec-code-bg` | `#f5f5f7` | `#0f0f12` | 待审 Shell 命令与路径摘要代码块底色 |
| `--sec-option-bg` / `--sec-option-hover` | `#f4f4f6` / `#ebebef` | `#1e1e23` / `#26262c` | 候选动作项与悬停态底色（选中态 `--sec-selected-bg`：`#ffffff` / `#222228`） |
| `--sec-border` | `#e2e2e6` | `#2c2c33` | `1px` 中性安全边界描边 |
| `--sec-fg` / `--sec-muted` | `#0f1012` / `#56585f` | `#ededef` / `#9c9ea6` | 审批标题与参数说明文字 |
| `--sec-dot-amber` / `--sec-warning` / `--sec-danger` | `#d97706` / `#934700` / `#c81e1e` | `#f59e0b` / `#f2b450` / `#ff7b7b` | `7px` 状态圆点、风险文字与拒绝警示色 |
| `--sec-primary-bg` / `--sec-primary-fg` | `#17171a` / `#fafafa` | `#ededef` / `#141416` | 主确认按钮前后景 |

此外，`deck.css` 在 `.ello-deck-stage` 容器内全部通过纯 `color-mix` 派生局部层次变量（零颜色字面量）：`--deck-inset-border`（Light `11%` / Dark `10%` 前景混入透明，防止 `bg-paper-inset` 融边）、`--deck-activity-rail`（`16%` 连续 `1px` 时间竖轨，精准穿过 `left: 23.5px` 的 `20px` 头像中心线）以及 `--deck-card-quiet` / `--deck-card-body`。

---

## 3. 硬性视觉与信息克制禁令

以下 6 条是全仓 UI 设计与代码审查的一票否决红线：

1. **严禁在高度 `> 20px` 的任何容器铺设琥珀/橙黄底色**：
   - 严禁在卡片、横幅、弹窗区域或通知条上铺设 `--warning-surface`、`--sec-surface-amber` 或任何半透明橙黄背景——包括工具权限审批卡、对话内决策卡、一叠决策区与网页人工接力横幅在内，一律采用纯中性底面（`.security-surface`、`--paper`、`--card`、`--popover`）搭配 `6–10px` `--warning-dot` 微圆点。
   - 琥珀色仅允许出现在四类微元素上：`6–10px` 状态圆点、高度 `<= 20px` 的紧凑计数微胶囊、`--warning` 文字数字，以及 `1.6s` `.ello-source-hit` 原话跳转瞬时高亮动画。
2. **头像 Ownership 唯一原则**：
   - `BotAvatar` 的视觉语义唯一锁定为**「当前对象归属哪个 Bot」**。
   - 会话缩略图卡片顶部的来源角标与来源过滤芯片**严禁混渲染发起方或其他 Bot 的彩色头像**，避免用户误判会话归属；来源标记一律使用单色线条图标（跨 Bot 委派使用 `CornerDownRight`，定时/事件自动化使用 `CalendarClock`，普通会话使用 `MessageSquare`）。
   - 系统内置 **9 枚 `192×192` 静态 PNG 预设头像**（`turtle`、`owl`、`fox`、`shiba`、`cat`、`panda`、`astronaut`、`robot`、`studio`，每枚绑定人工校准的 OKLCH `hue` / `chroma`）；当 `avatar_ref` 为空时，统一对 `botId` 计算 32-bit FNV-1a 哈希做确定性回退，确保全站任意位置头像完全一致。自定义头像严格限制在 `2 MiB` 内位图 DataURL（`png/jpeg/webp/gif`）、站内相对位图、`https://` 或本机回环 `http://`，硬性拒绝 `svg+xml`、`javascript:`、`blob:`、`file:` 与公网明文 `http://`；头像主色经 `32×32` 离屏 Canvas 提取并缓存于 128 条 LRU，跨域或异常时静默回退 `{ hue: 260, chroma: 0 }`。
3. **具体 Bot 单名零 `@` 前缀**：
   - 全站所有界面元素（侧栏、顶栏面包屑、画布泳道、总控台、委派胶囊、一叠、设置与系统通知）展示具体 Bot 名称时一律输出纯名称，严禁拼接 `@` 前缀（统一经 `formatBotDisplayName` 净化）。
   - 仅两处键盘输入触发语法保留 `@`：Composer 编辑器内输入 `@` 唤起引用菜单，以及 `⌘K` 命令面板输入 `@` 筛选特定 Bot。
4. **零灰色说明副行与零按钮快捷键印字**：
   - 开关（Switch）、下拉框（Select）、设置项与菜单项下方**严禁堆砌灰色解释副标题小字**，控件主标签本身必须简明自解释。
   - 按钮表面严禁直接印上 `⌘K`、`⌘Enter` 等快捷键字符；快捷键提示仅允许出现在悬停 Tooltip 或下拉菜单项右侧的紧凑键帽中。
5. **零后端字段外泄与零假开关**：
   - 严禁向用户界面直接暴露数据库表名、列名、乐观锁字段名或内部枚举键（如 `expected_revision`、`work_items`、`owner_bot_id`、`inbox_items`）。
   - 后端尚未真实接通的配置项或动作入口必须彻底隐藏，绝不在界面上保留点击无反应的空壳开关或占位灰钮。
6. **零硬编码色值、零新增裸像素字号/圆角、零单语裸中文**：
   - 业务 `.tsx` 禁止手写任何 `#hex` / `rgb()` / `oklch()` / `hsl()`；生产 `.ts/.tsx` 禁止新增 `text-[Npx]` 或 `rounded-[Npx]` 任意值类名；所有用户可见字符串必须同步接入 `zh-CN` 与 `en` 双语词典。

---

## 4. 排版字体栈、6 档字号阶梯与 7 档同心圆角

### 4.1 零闪烁原生系统字体栈与等比缩放

- **无衬线界面字体栈（`--font-sans`）**：
  `-apple-system, BlinkMacSystemFont, 'SF Pro Text', 'PingFang SC', 'Hiragino Sans GB', 'Inter', system-ui, sans-serif`
- **等宽代码与终端字体栈（`--font-mono`）**：
  `ui-monospace, 'SF Mono', 'JetBrains Mono', Menlo, Consolas, monospace`
- **基准字号与数字对齐**：`html { font-size: 14px; }`，间距基准 `--spacing: calc(4rem / 14)`；`body` 全局开启 `antialiased` 与 **`font-variant-numeric: tabular-nums`**，使倒计时、Token 计数、百分比与时间戳刷新时零水平跳动。桌面端 `12–18px` 字号调整（`⌘=` / `⌘-` / `⌘0`）通过 Electron `webFrame.setZoomFactor(size / 14)` 连同圆角、图标与间距做整体像素级等比缩放。

### 4.2 六档字号阶梯（`11px–18px`）

| 工具类名 | CSS 变量定义（基于 `14px = 1rem`） | 默认像素 / 行高 | 标准适用层级 |
| :--- | :--- | :---: | :--- |
| **`text-2xs`** | `calc(11rem / 14)` · 行高 `16 / 11` | **`11px / 16px`** | 相对时间戳、未读微胶囊数字、侧栏分组小标、快捷键帽 |
| **`text-xs`** | `calc(12rem / 14)` · 行高 `18 / 12` | **`12px / 18px`** | 面包屑祖先节点、工具调用折叠行、代码行号与代码正文、设置导航项 |
| **`text-sm`** | `calc(13rem / 14)` · 行高 `20 / 13` | **`13px / 20px`** | 侧栏 Bot 行、顶栏当前节点、工作项列表行、表单控件标签、按钮文字 |
| **`text-base`** | `1rem` · 行高 `22 / 14` | **`14px / 22px`** | Assistant 回答正文、用户消息气泡、Composer 多模态输入正文 |
| **`text-lg`** | `calc(16rem / 14)` · 行高 `24 / 16` | **`16px / 24px`** | 设置分区一级标题、模态对话框标题、全局一叠工作项主标题 |
| **`text-xl`** | `calc(18rem / 14)` · 行高 `26 / 18` | **`18px / 26px`** | 独立引导页与连接配对页主标题 |

### 4.3 七档同心圆角阶梯（`5px–18px`）

内外嵌套容器遵循同心圆角递减（外层半径 ≈ 内层半径 + 内边距），全站固定 **7 档**圆角 Token：

| 圆角 Token | 像素值 | 标准适用组件 |
| :--- | :---: | :--- |
| `--radius-xs` | **`5px`** | 行内 `code` 标签、快捷键帽（`Kbd`）、极小状态徽标 |
| `--radius-sm` | **`6px`** | 常规按钮、分屏标签页、侧栏会话行、行内引用芯片 |
| `--radius-md` | **`8px`** | 默认基准圆角（`--radius`）、中号头像、工作项行、自动补全列表框 |
| `--radius-lg` | **`10px`** | 大号头像、`.security-surface` 审批卡、Streamdown 代码块、`⌘K` 面板、设置分组卡、`.ello-source-hit` 高亮框 |
| `--radius-xl` | **`12px`** | Composer 输入外框、用户消息气泡、一叠时间轴动态卡（`.ello-deck-activity-card`） |
| `--radius-paper` | **`14px`** | 主工作区 `--paper` 圆角纸面容器 |
| `--radius-deck` | **`18px`** | 全局唯一「一叠」顶层审阅大卡 |

### 4.4 代码块右缘对齐与细滚动条细节

- **代码块 `0px` 对齐与整行 Diff 导轨**：`.ello-markdown [data-streamdown='code-block']` 清除默认外层内缩（`padding: 0; border-radius: 10px; background-color: var(--card)`），使其与单轮文件变更卡及底部 Composer 右边缘保持精确 `0px` 垂直对齐；代码块强制 `white-space: pre; overflow-x: auto`，严禁硬折断标识符；围栏 `diff` 代码块的增删行铺满横向滚动总宽并带 `inset 2px 0 0` 高对比左色条。
- **全局细滚动条**：统一使用原生轻量样式 `scrollbar-width: thin; scrollbar-color: color-mix(in srgb, var(--foreground) 18%, transparent) transparent;`。

---

## 5. Emil 动效曲线体系与系统减动效规范

Ello 遵循克制、跟手、高响应的动效工程准则：**零首屏入场编排动画**，严禁引入重型第三方动画库，严禁 `transition-all` / `transition: all`，严禁对 UI 元素使用迟钝的 `ease-in`，严禁从 `scale(0)` 放大弹出（所有浮层与芯片起始缩放均 `>= 0.96`），严禁在业务文件手写裸 `cubic-bezier(...)`。

### 5.1 全局缓动曲线与时长 Token 表（`index.css` & `deck.css`）

| 动效 Token / 原语类名 | 精确 CSS 真值 | 适用交互场景与物理边界 |
| :--- | :--- | :--- |
| **`--ease-out`** | `cubic-bezier(0.23, 1, 0.32, 1)` | 全站主力响应曲线：按压回弹、浮层入退场、芯片落位、跨态形变、原话闪烁 |
| **`--ease-drawer`** | `cubic-bezier(0.32, 0.72, 0, 1)` | 推开式侧栏展收（`240ms`）与分屏分隔条双击 50/50 复位（`220ms`） |
| **`--ease-in-out`** | `cubic-bezier(0.77, 0, 0.175, 1)` | 对称位移过渡（另设 `--ease-tab: ease-in-out`、`--ease-row: ease`、`--ease-hover: ease`） |
| **`--duration-instant`** | **`0ms`** | **`⌘K` 命令面板瞬开瞬关**（零过渡延迟，首键零丢失）；分屏拖拽调宽过程严格 `0ms` 实时跟手 |
| **`--duration-exit`** | **`110ms`** | Radix Popover / Select / DropdownMenu 锚定浮层快速干净退场 |
| **`--duration-press`** | **`120ms`** | **触觉按压阻尼**：`.ello-press`（`:active` 独立 `scale: var(--scale-press)` 即 **`0.97`**）、`.ello-press-subtle`（**`0.98`**），及 Dialog 退场 |
| 自定位浮层入场 | **`130ms var(--ease-out)`** | `.ello-enter-popover`（`@` / `/` 补全菜单、二级模型选择器）按 `data-placement` / `data-flyout-side` 绑定触发器原点 `scale(0.985/0.97 -> 1)` |
| 视图变焦过渡 | **`140ms var(--ease-out)`** | `::view-transition-old(root)` / `::view-transition-new(root)` 跨层级变焦过渡 |
| **`--duration-micro`** | **`150ms`** | 锚定浮层按 `--radix-*-transform-origin` 入场（`--scale-popover-from: 0.96 -> 1`）及折叠区收起 |
| **`--duration-morph`** | **`160ms`** | 居中 Dialog 入场（`--scale-dialog-from: 0.97 -> 1`）、`.ello-enter-chip` 附件胶囊落位、`.ello-enter-morph` 审批与决策收敛（配 `--blur-morph: 2px -> 0` 柔化桥接） |
| **`--duration-row`** | **`180ms`** | 列表行悬停与选中态过渡（仅限 `background-color`、`border-color`、`color`） |
| **`--duration-expand`** | **`200ms`** | CSS Grid `0fr -> 1fr` 容器展开（收起态同步设置 `inert` 阻断隐藏焦点） |
| **`--duration-tab`** | **`220ms`** | **标签页切换**、分屏双击复位、以及全局一叠发牌入场 `.ello-deck-enter`（`translateY(14px) scale(0.985) -> 1`） |
| 流式段落淡入 | **`300ms var(--ease-out)`** | `.ello-markdown-streaming > *` 利用 CSS `@starting-style` 实现新增段落柔和显现 |
| **`--duration-drawer`** | **`500ms`** | **仅限 `src/components/ui/Sheet.tsx` 侧滑抽屉白名单授权使用**；其余业务源码严禁出现 `duration-500/700/1000` |
| **原话跳转闪烁 `.ello-source-hit`** | **`1.6s var(--ease-out)`** | 一叠或引用锚点定位到目标消息时，以 `color-mix(in srgb, var(--warning-dot) 13%, var(--paper))` + `8px` 同色外晕停留前 45% 时长后平滑回落至 `var(--paper)`；通过 `data-hit-cycle="odd"` 在 `ello-source-hit-a/b` 双关键帧间切换实现连续点击即时重触发 |
| **温热 Tooltip 节奏** | `delayDuration={280}`<br>`skipDelayDuration={350}` | 首次悬停等待 `280ms` 防扫屏干扰；`350ms` 温热窗口内滑过相邻图标按钮严格 `0ms` 瞬切 |

### 5.2 精细指针门控与 `prefers-reduced-motion: reduce` 强制 `0s !important`

1. **精细指针悬停门控**：`index.css` 定义 `@custom-variant pointer-hover (@media (hover: hover) and (pointer: fine))`，悬停高亮仅在真实鼠标/触控板环境激活，避免触屏点击残留粘滞悬停态。
2. **系统减动效强制 `0s !important`（严禁 `0.01ms`）**：
   - 当操作系统开启「减弱动态效果」（`@media (prefers-reduced-motion: reduce)`）时，全局强制设置 `animation-duration: 0s !important`、`transition-duration: 0s !important`、`transition-delay: 0s !important`，关闭呼吸/旋转循环动画，将 `:root` 的 `--scale-press` 与 `--scale-press-subtle` 双重归零为 `1`，清除 `.ello-enter-*` 与 `::view-transition-*` 动画，并将 `.ello-source-hit` 降级为无闪烁的 **`outline: 1.5px solid var(--ring); outline-offset: 4px`** 静态指示框。
   - **为什么必须写 `0s` 而严禁写常见的 `0.01ms`**：若对通配符 `*` 设置 `0.01ms`，会隐式激活 `body` 上原本为 `0s` 的过渡计时，导致 Radix Select 等组件打开锁滚（`overflow: hidden` + `margin-right` 滚动条补白）时补白延迟一帧生效，引起整个工作台产生肉眼可见的水平抖动。

---

## 6. 无障碍标准、6 项自动化 UI 静态守卫与 Storybook 门禁

### 6.1 键盘可达性与屏幕阅读器规范

- **显式焦点环**：全局 `:focus-visible` 统一绘制 `2px solid var(--ring)`（`outline-offset: 2px`），且 `--ring` 与 `--input` 在所有背景表面上均满足非文本控件 WCAG AA `>= 3:1` 对比度。
- **地标循环与实时播报**：支持 `F6` / `⇧F6` 在侧栏、顶栏、主对话流、Composer 与右侧工具分屏间循环跳转焦点；异步状态变化通过根级 `Announcer`（`aria-live`）向屏幕阅读器播报。
- **交互语义纯净**：严禁在 `<button>` 或 `role="button"` 容器内部嵌套子 `<button>`（行容器与行内快捷操作采用兄弟定位结构）；所有纯图标按钮必须提供随当前语言切换的 `aria-label`；后台保活的隐藏 `SessionWorkbench` 与收起的折叠面板必须挂载 HTML `inert` 属性，防止键盘 `Tab` 焦点落入不可见区域。

### 6.2 六项自动化 UI 静态守卫（随 `make client-check` 每次必跑）

| 守卫测试文件 | 自动化检查范围与阻断标准 |
| :--- | :--- |
| **`src/lib/theme/contrast.test.ts`** | 解析 `src/index.css` 真实色值，对 Light 与 Dark 双主题执行 **44 组前景/表面配对 × 2 = 88 组 WCAG AA 对比度断言**（正文/次级文本/链接/状态色/主按钮/危险按钮/Diff 增删 `>= 4.5:1`，`--input`/`--ring` `>= 3:1`），并校验 4 级递增 `--z-*`、12 种代表色相 OKLCH `[data-bot-floor]` 底板对比度、`--paper` / `--paper-inset` 与 `.security-surface` 变量隔离 |
| **`src/components/no-color-literals.test.ts`** | 扫描全仓非 `src/components/ui/**` 的业务 `.tsx` 源码，发现任何 `#hex`、`rgb()`、`rgba()`、`oklch()`、`hsl()` 字面量立即报错 |
| **`src/components/no-sluggish-motion.test.ts`** | 扫描全仓 `.tsx` 与 `.css`，阻断 `transition-all`、`transition: all`、`ease-in`、裸写 `cubic-bezier()`、`transition-[max-height]`、未授权 `duration-500/700/1000`，并校验减动效 `0s !important` 规则 |
| **`src/testing/no-raw-radius-or-fontsize.test.ts`** | 全仓零目录豁免拦截新增 `text-[Npx]` 裸像素字号与 `rounded-[Npx]` 裸像素圆角（存量棘轮只减不增） |
| **`src/testing/no-hardcoded-chinese.test.ts`** | 基于 TypeScript AST 扫描生产 `.ts/.tsx`，阻断任何未接入 `src/lib/i18n/**` 双语机制的裸写中文字符串 |
| **`src/app/BotAvatarConsistency.test.tsx`** | 验证空 `avatar_ref` 下按 `botId` 计算的确定性预设头像在 `AppSidebar`、`TopBar`、`MissionControlFilterBar`、`MissionControlRow` 四处严格一致 |

### 6.3 81 份 Storybook Light/Dark 双主题与 `axe-core` 无障碍门禁（`make storybook-check`）

- 全仓维护 **81 份 `*.stories.tsx`**，按稳定领域分组覆盖组件的常规、空态、加载、错误与长文本溢出态；**严禁手工编写重复的 Light/Dark 变体 Story**。
- 运行 `make storybook-check` 时，`scripts/verify-storybook.mjs` 启动 6 路并发无头 Chromium，对全部 **81 份套件**自动在 **Light 与 Dark 双主题**下逐一挂载渲染并运行 `axe-core` 审计。
- 放行硬门槛：**`0 pageerror`、`0 console.error`、`0 axe-core` 无障碍违规**；跨端 UI 改动同时通过 `make app-go-e2e` 四档断点（`720 / 960 / 1280 / 1600px`）零裁切回归与 `./scripts/run-electron-smoke.sh` 打包态真机窗口验证。
