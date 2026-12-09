# Ello Desktop Design System (`DESIGN.md`)

> **文档状态**：Frozen v1.0（Single Source of Truth）  
> **代码基线**：`origin/dev` @ `5f2b2b6f6c1c2e7187469bb5fa2623fd4deab09a`  
> **覆盖范围**：Ello 桌面端全部 32 个核心模块（`C01–C32`，含 `ItemDetailView` 方案 B 终版、PR #97 / PR #99 / PR #101 整改落地）  
> **适用代码**：`client/packages/app/`（React 19 + Tailwind CSS 4 + Radix UI + Tiptap + xterm.js + Streamdown）与 `client/packages/desktop-electron/`

---

## 目录

1. [设计哲学与视觉方向](#1-设计哲学与视觉方向)
2. [全局不可妥协红线（一票否决条款）](#2-全局不可妥协红线一票否决条款)
3. [核心 Design Tokens 权威清单](#3-核心-design-tokens-权威清单)
4. [32 组件（`C01–C32`）架构与交互定稿索引](#4-32-组件c01c32架构与交互定稿索引)
   - [4.1 全局外壳、微件与导航（`C01–C08`）](#41-全局外壳微件与导航c01c08)
   - [4.2 100% Bot-First 左侧栏、Plan A 群聊与 `0ms ⌘K`（`C09–C12`, `C28`）](#42-100-bot-first-左侧栏plan-a-群聊与-0ms-kc09c12-c28)
   - [4.3 核心对话与多模态输入（`C13–C20`）](#43-核心对话与多模态输入c13c20)
   - [4.4 右侧上下文工作台（`C21–C26`）](#44-右侧上下文工作台c21c26)
   - [4.5 双端共享 `ItemDetailView`（方案 B 终版）](#45-双端共享-itemdetailview方案-b-终版)
   - [4.6 全局 Mission Control（`C27` · 列表分诊台）](#46-全局-mission-controlc27--列表分诊台)
   - [4.7 全页设置中心（`C29–C32`）](#47-全页设置中心c29c32)
5. [全局与页内快捷键总表](#5-全局与页内快捷键总表)
6. [自动化视觉与工程验收门禁契约](#6-自动化视觉与工程验收门禁契约)

---

## 1. 设计哲学与视觉方向

1. **95% 中性单色克制（Orca / Linear / Zed 级桌面生产力审美）**：界面骨架完全收敛于无色相中性灰阶。彩色严格限定在四类高信噪比语义：暖琥珀（`Needs you` 待拍板）、冷蓝（运行中 / 正文链接）、克制绿/红（完成与破坏/失败、代码 Diff）、以及代码语法高亮。全仓零品牌彩色强调预设（无自定义 Accent 色板），不以彩色装饰争夺长时阅读注意力。
2. **Light & Dark 双主题同级一等公民**：默认读取系统 `prefers-color-scheme`，并保留显式 `light / dark / system` 三态切换（写入 `localStorage['ello.prefs']`，首帧前由 `public/theme-boot.js` 同步挂 `.dark` 与 `color-scheme`，零闪烁）。双主题均须独立通过 WCAG 2.x AA 对比度门禁与 Storybook 双主题全量巡检；暗色主题同步利用表面阶梯（`--background #0a0a0b` < `--sidebar #141416` < `--card #17171a` < `--popover #1c1c20`）与 `1px` 发丝边表达层级，不依赖厚重阴影。
3. **高信息密度、零视觉噪声、Operate 直入工作态**：
   - **首屏零入场编排动画**：打开 App 直接恢复上次活跃 Bot 会话；无会话起点呈极净居中对话画布（零审批流瀑布、零装饰插画），动效严格收敛在用户触发的微交互与同层抽屉过渡。
   - **答案是主角**：Assistant 正文无气泡、无头像、宽 `max-w-[min(72ch,100%)]`，工具过程（`ProcessTrace`）与思考退居次级竖线折叠层。
   - **持久状态 > 自动消失 Toast**：审批请求、决策答复、版本冲突（409）与终端进程退出均内联持久化呈现；Toast 仅作辅助反馈。
4. **桌面窗口壳层基线**：`client/packages/desktop-electron/src/electron-types.ts` 锁定最小窗口 `720×480`；macOS 采用 `titleBarStyle: 'hiddenInset'` 与 `trafficLightPosition: { x: 12, y: 12 }`，配合全站统一 `36px`（`h-9`）顶栏与左侧 `76px` 红绿灯安全区（全屏自动归零）。

---

## 2. 全局不可妥协红线（一票否决条款）

以下 5 条为全团队设计审验与 PR Code Review 的硬性阻断红线，触发任一条直接判 `DESIGN REWORK`：

1. **全仓零大面积橙黄铺底**：
   - `client/packages/app/src/index.css` 中的 `--sec-surface-amber` 与 `--sec-border-amber` 已标记 `@deprecated` 且全局零消费，严禁任何卡片或容器启用。
   - 禁止将 `--warning-surface` 用于高度 `> 20px` 的常规容器或卡片铺底（注：现状唯一既有存量例外为浏览器人工接管临时横幅 `BrowserHandoffBanner`，新增及改版组件严禁效仿）。
   - 暖琥珀（`--warning-dot` / `--warning` / `bg-warning/15`）严格限定在 4 类微观触点：
     1. **状态微点**：`6px`（`size-1.5`）点（`AppRail` `rail-tasks-dot`、`StatusDot`、`MissionControl` 分组点）、`7px`（`size-[7px]`）审批卡标题点、`8px / 10px` 头像角标；
     2. **`Needs you` 微胶囊**：高度 `<= 20px`（`BotGroupRow` `h-4`、`UnreadIndicator` `h-[18px]`、`ItemDetailView` `h-[18px]`、`NeedsYouInlinePrompt` `h-[20px]`）；
     3. **计数与摘要纯文本**：`--warning`（Light `#934700` / Dark `#f2b450`）；
     4. **吸底 `Replying to` 提示点**：`ItemDetailView` 回复条左侧 `6px`（`size-1.5`）`bg-warning-dot`。
2. **全界面具体 Bot 名称零强加 `@` 前缀**：
   - 所有呈现具体 Bot 身份的位置（侧栏 `BotRow` / `BotGroupRow`、`BotGroupMembersDialog`、`BotGroupRoomView`、`DelegationStreamRow`、`BotInfoPanel`、`ItemDetailView`、`BotMultiSelectBar`、`WorkItemRow`）统一经 `pureBotName()` / `botDisplayName()` 输出纯名（如 `lead`、`designer`、`acceptance`），严禁拼接 `@`。
   - **唯一允许保留 `@` 符号的两处**：Composer `@` 提及触发语法（`ComposerSuggestPopover`）与 `⌘K` 命令面板的 `@` Bot 过滤芯片触发器。
3. **零冗余教学小字、零内部技术字段外泄、零空壳按钮**：
   - 严禁在标题右侧、输入框占位符、副文案中塞入功能说明小字、快捷键推销或后端实现词（如 `parent_item_id`、`work_items`、`expected_revision`、`跨 Harness`、`点击直跳…`）。
   - 严禁放置无真实行为的空壳入口或假功能开关。
4. **严禁硬编码颜色字面量**：
   - `client/packages/app/src/**/*.tsx`（`components/ui/**`、`*.test.tsx`、`*.stories.tsx` 除外）严禁出现 `#hex`、`rgb()`、`rgba()`、`oklch()`、`hsl()`，全部消费 `src/index.css` 语义 Token，由 `no-color-literals.test.ts` 与 `contrast.test.ts` 自动门禁强制锁死。
5. **Mission Control 彻底去表单化与严禁列表点击改态**：
   - Mission Control 仅保留已合入 `dev` 的**列表分诊台形态**，贯彻「对话即派活」心智：顶栏与页面**彻底无 `+ New Item` 按钮、无 `C` / `e` 快捷键、单会话顶栏不加 Global Pulse Pill**。
   - 主列表 2 层树仅表达真实父子 Work Item 协作链；**点击任意父行或子行一律只做 Spotlight 聚焦并打开其 `ItemDetailView`，严禁点击改状态**；单任务内部 `Checklist` 以纯只读 `<div>` 清单收进右侧 `ItemDetailView`。

---

## 3. 核心 Design Tokens 权威清单

全站语义 CSS 自定义属性统一声明于 **`client/packages/app/src/index.css`**（经 Tailwind CSS 4 `@theme inline` 直接映射为工具类，仓库无独立 `styles/tokens.css`）。对比度测试 `src/lib/theme/contrast.test.ts` 要求基础色写 6 位 `#hex`。

### 3.1 基础语义表面、文字、边框与状态 Token（`src/index.css`）

| 分类 | Token | Light (`:root`) | Dark (`.dark`) | 语义与使用边界 |
| :--- | :--- | :--- | :--- | :--- |
| **表面** | `--background` | `#ffffff` | `#0a0a0b` | 主对话区、代码视口、Mission Control 列表底色 |
| | `--sidebar` | `#f5f5f6` | `#141416` | `40px` `AppRail`、左栏、底部 `StatusBar`（同色静默） |
| | `--card` | `#fafafa` | `#17171a` | 右侧工作台、Composer 卡片、`ItemDetail` 抽屉、设置卡 |
| | `--popover` | `#ffffff` | `#1c1c20` | 下拉菜单、浮层、命令面板、`ItemDetail` 聚焦行与回复框 |
| | `--secondary` | `#f0f0f2` | `#1e1e22` | 次要按钮、链接微胶囊、头像降级底色 |
| | `--muted` | `#f2f2f4` | `#1b1b1f` | 用户消息气泡、分段控件槽、骨架屏、键帽底 |
| | `--accent` | `#e9e9ec` | `#26262b` | Hover 与选中激活态底色 |
| **文字** | `--foreground` | `#0f1012` | `#ededef` | 主正文、标题、高对比未读数字 |
| | `--muted-foreground` | `#56585f` | `#9c9ea6` | 次级文案、时间戳、元数据键、静音未读 |
| | `--primary` / `--primary-foreground` | `#17171a` / `#fafafa` | `#ededef` / `#141416` | 每屏克制使用的主动作按钮（发送、主确认） |
| | `--link` | `#1f55a6` | `#82b6f6` | 正文链接、推荐选项星标 `★` |
| **边框** | `--border` | `#e4e4e7` | `#27272c` | 1px 分隔线、卡片发丝边、树状导轨（装饰性） |
| | `--input` | `#74767e` | `#757780` | 需辨识边界的交互控件描边（全表面 `>= 3:1`） |
| | `--ring` | `#52545c` | `#8b8d96` | 键盘 `:focus-visible` 焦点环（`2px solid`）与聚焦描边 |
| **状态** | `--running` | `#2563eb` | `#60a5fa` | 运行中呼吸点、浏览器加载进度细线、终端活跃点 |
| | `--success` | `#146c35` | `#4ade80` | `Done` 状态图标、`All clear` 绿勾、代码新增标记 |
| | `--warning` | `#934700` | `#f2b450` | `Needs you` 文本与计数（全表面 `>= 4.5:1`） |
| | `--warning-dot` | `#d97706` | `#f59e0b` | `Needs you` 6–10px 微点、`in_progress` 几何图标、回复提示点 |
| | `--warning-surface` | `color-mix(in srgb, var(--warning-dot) 11%, var(--background))` | `color-mix(in srgb, var(--warning-dot) 12%, var(--background))` | 仅限 `<= 20px` `Needs you` 微胶囊与危险权限徽章（禁用于常规大容器） |
| | `--destructive` / `--destructive-foreground` | `#c81e1e` / `#ffffff` | `#ff7b7b` / `#1a0505` | 失败状态、停止运行、危险删除动作 |
| **Diff** | `--diff-add-bg` / `--diff-add-fg` / `--diff-add-word` | `#ecf7ef` / `#146c35` / `#c8ecd3` | `#102618` / `#6ee7a0` / `#1c472d` | 代码差异新增行与词级高亮 |
| | `--diff-del-bg` / `--diff-del-fg` / `--diff-del-word` | `#fdeeef` / `#b42323` / `#f6c9cc` | `#301316` / `#fca5a5` / `#5c2026` | 代码差异删除行与词级高亮 |
| **代码高亮** | `--hl-kw` / `--hl-str` / `--hl-fn` / `--hl-cls` / `--hl-com` / `--hl-num` | `#6a3fd1` / `#17784a` / `#1f5fbf` / `#0f7385` / `#7d8597` / `#b0306b` | `#b7a6ff` / `#8fd6a8` / `#7fc3ff` / `#8ad8e6` / `#6c7486` / `#f0a3c4` | `CodeBrowserPanel` 词法高亮；Markdown 代码块走 Shiki `['github-light', 'github-dark']` |
| **遮罩** | `--overlay` | `rgb(15 16 18 / 0.32)` | `rgb(4 5 8 / 0.62)` | 模态对话框背景遮罩 |

### 3.2 宿主隔离安全面（`.security-surface`，`src/index.css:194-259`）

审批与高危执行确认卡外层必须挂载 `.security-surface`（置于 `@layer components`）。该类同时声明独立 `--sec-*` 变量并**显式重映射全部宿主语义变量**（`--background`、`--card`、`--card-foreground`、`--muted`、`--muted-foreground`、`--secondary`、`--secondary-foreground`、`--foreground`、`--border`、`--warning`、`--destructive`、`--primary`、`--primary-foreground`），彻底阻断宿主主题或扩展样式穿透至内部 `ActionDetail` / `AnswerButtons` / `Kbd`：

| Token | Light | Dark | 用途 |
| :--- | :--- | :--- | :--- |
| `--sec-bg` / `--sec-surface` | `#ffffff` | `#16161a` | 中性冷静安全卡底面（零琥珀铺底） |
| `--sec-code-bg` | `#f5f5f7` | `#0f0f12` | 待审命令代码块与 `#id` 徽章底 |
| `--sec-option-bg` / `--sec-option-hover` | `#f4f4f6` / `#ebebef` | `#1e1e23` / `#26262c` | 选项槽位与悬停底 |
| `--sec-border` | `#e2e2e6` | `#2c2c33` | 1px 中性卡框 |
| `--sec-fg` / `--sec-muted` | `#0f1012` / `#56585f` | `#ededef` / `#9c9ea6` | 审批主次文字 |
| `--sec-dot-amber` / `--sec-warning` | `#d97706` / `#934700` | `#f59e0b` / `#f2b450` | 仅 `7px` 标题微点与警告文字 |
| `--sec-danger` | `#c81e1e` | `#ff7b7b` | 危险拒绝态 |
| `--sec-primary-bg` / `--sec-primary-fg` | `#17171a` / `#fafafa` | `#ededef` / `#141416` | 主审批「允许」按钮 |
| `--sec-shadow` | `0 1px 2px rgba(0,0,0,0.04), 0 6px 18px -8px rgba(0,0,0,0.08)` | `inset 0 1px 0 rgba(255,255,255,0.05), 0 8px 24px -10px rgba(0,0,0,0.6)` | 极轻浮雕层级 |

### 3.3 局部作用域扩展 Token

- **Composer（`features/session/components/composer/composer.css`）**：
  - `--composer-steer`：Light `color-mix(in srgb, var(--running) 82%, var(--foreground))` / Dark `var(--running)`；`--composer-steer-fg`：Light `var(--primary-foreground)` / Dark `var(--background)`。
  - `--composer-token-bg` / `--composer-token-border`：`color-mix(in srgb, var(--foreground) 7% / 12%, transparent)`（全部行内原子芯片统一 95% 中性底）。
- **Transcript 用户消息芯片（`features/session/components/transcript/transcript-tokens.css`）**：
  - `--transcript-token-bg`：Light `color-mix(in srgb, var(--background) 82%, var(--card))` / Dark `color-mix(in srgb, var(--background) 68%, var(--card))`，统一作用于 `bot / file / chat / cmd / skill / image` 6 类芯片。
- **终端 xterm.js（`src/index.css` `--term-*` + `workspace-panel/model/pty-theme.ts`）**：
  - `--term-bg` 与 `--card` 精确一致（Light `#fafafa` / Dark `#17171a`），`--term-fg`（`#0f1012` / `#ededef`），`--term-selection`（`#d8d8e0` / `#34343d`），16 色 ANSI 完整映射，以及搜索高亮 `--term-match-bg`（`#fde68a` / `#52411c`）、`--term-match-active-bg`（`#f59e0b` / `#b45309`）。
- **外观预览卡（`features/settings/components/theme-preview.css`）**：`.theme-preview-light` 与 `.theme-preview-dark` 独立锁定预览线框卡变量，确保外层切换 `.dark` 时浅卡恒浅、深卡恒深。

### 3.4 排版阶梯、字体栈与 `tabular-nums`

- **系统无闪烁字体栈**（不加载 Web Font，零 FOIT/FOUT）：
  - `--font-sans`：`-apple-system, BlinkMacSystemFont, 'SF Pro Text', 'PingFang SC', 'Hiragino Sans GB', 'Inter', system-ui, sans-serif`
  - `--font-mono`：`ui-monospace, 'SF Mono', 'JetBrains Mono', Menlo, Consolas, monospace`
- **根字号与整体缩放数学**：`html { font-size: 14px; }`，`--spacing: calc(4rem / 14)`（缺省 `14px` 下 `1` Tailwind 间距单位精确等于 `4px`）。桌面端支持 `12–18px` 步进缩放（`⌘=` / `⌘-` / `⌘0`），界面字号与间距等比联动。
- **全局数字等宽**：`body` 全局声明 `font-variant-numeric: tabular-nums` + `antialiased`，确保未读数、时间、`#编号`、进度环比例、终端退出码与搜索命中计数在刷新时不抖动。
- **字号阶梯**（默认 `14px` 基准下）：

| Token | 实际字号 / 行高 | 典型用途 |
| :--- | :--- | :--- |
| `text-2xs` | `11px / 16px` | 底部 `StatusBar`、时间、未读数、徽标、分组小标题 |
| `text-xs` | `12px / 18px` | 工具行、`TabBar`、元数据表、审批副文案、代码视图 |
| `text-sm` | `13px / 20px` | 侧栏 `BotRow` 标题、菜单项、`WorkItemRow`、设置正文 |
| `text-base` | `14px / 22px` | Assistant 回答正文、用户消息正文、Composer 输入框 |
| `text-lg` | `16px / 24px` | 设置分区标题、弹窗标题 |
| `text-xl` | `18px / 26px` | 连接页主标题 |

### 3.5 圆角、阴影与滚动条策略

- **圆角阶梯**（`--radius: 8px`）：`--radius-xs: 5px`（微标/键帽）、`--radius-sm: 6px`（按钮/Tab/会话行/芯片）、`--radius-md: 8px`（`BotAvatar md`/工作项行/补全浮层）、`--radius-lg: 10px`（`BotAvatar lg`/审批卡/命令面板/设置卡）、`--radius-xl: 12px`（Composer 外壳/用户气泡）。遵循嵌套同心原则（内圆角 ≈ 外圆角 − 内边距）。
- **克制阴影策略**：常驻面板（侧栏、右栏、Composer 静止态、补全弹层、权限/模型/回复 Popover）均为 `shadow-none`，依靠 `1px` `--border` 与中性明度差区分层次；阴影仅授予悬浮层：
  - `--shadow-sm`：Light `0 1px 2px rgb(0 0 0 / 0.05)` / Dark `0 1px 2px rgb(0 0 0 / 0.35)`
  - `--shadow-md`：Light `0 6px 20px -4px rgb(0 0 0 / 0.1), 0 0 0 1px color-mix(in srgb, var(--foreground) 4%, transparent)` / Dark `0 8px 24px -4px rgb(0 0 0 / 0.48), inset 0 1px 0 color-mix(in srgb, var(--foreground) 6%, transparent)`
  - `--shadow-lg`：弹窗、Lightbox、高优先级浮层
- **克制滚动条**：全局 `* { scrollbar-width: thin; scrollbar-color: color-mix(in srgb, var(--foreground) 18%, transparent) transparent; }`，保留系统原生滚动物理。

### 3.6 动效物理曲线、减动效降级与 Braille 活态帧

| 动效场景 | 精确曲线与时长 | 落地位置 |
| :--- | :--- | :--- |
| 全局默认微交互 `--ease-out` | `cubic-bezier(0.23, 1, 0.32, 1)`（按钮 `120ms` + `active:scale-[0.97]`，Popover/Select 入 `150ms scale(0.96)->1`、出 `120ms`） | `index.css`、`Button.tsx`、`Popover.tsx`、`Select.tsx` |
| Tooltip 悬停延迟 | `delayDuration = 280ms`；同组连续扫过走 `data-[state=instant-open]:duration-0` 零延迟 | `Tooltip.tsx` |
| Mission Control 推挤抽屉 | `transition-[width,opacity] duration-[280ms] ease-[cubic-bezier(0.32,0.72,0,1)]`（`0 ↔ 356px`） | `MissionControlPage.tsx:994` |
| Composer 动作按钮变形 | `140ms cubic-bezier(0.22, 1, 0.36, 1)`（`transform 120ms`、`active:scale(0.97)`） | `composer.css:130-140` |
| 流式 Markdown 段落淡入 | `.ello-markdown-streaming > *` `opacity 300ms var(--ease-out)` + `@starting-style { opacity: 0 }` | `index.css:436-442` |
| `⌘K` 命令面板 | **严格 `0ms` 瞬开瞬关**（零入场/退场过渡 + `rAF` 延迟挂载列表 + `flushSync` 防丢键） | `CommandPaletteDialog.tsx` |
| 运行中呼吸点 | `breathe 2.2s ease-in-out infinite`（opacity `1 → 0.35 → 1`） | `index.css:347-355`、`StatusDot.tsx` |
| **Braille 单色活态帧** | 10 帧 `['⠋','⠙','⠹','⠸','⠼','⠴','⠦','⠧','⠇','⠏']`，间隔 **`95ms`**（`font-mono`），仅 `hasAnyRunning` 启用 | `BotMultiSelectBar.tsx:24-82` |
| **`prefers-reduced-motion: reduce`** | 全部 `transition-duration: 0s !important`（**严禁 `0.01ms`**，防 Radix Select 锁滚水平抖动）、`animation: none !important`；Braille 静止为 `'⠋'`；终端光标停止闪烁 | `index.css:399-415`、`BotMultiSelectBar.tsx`、`PtyTerminalPane.tsx` |

---

## 4. 32 组件（`C01–C32`）架构与交互定稿索引

### 4.1 全局外壳、微件与导航（`C01–C08`）

| ID | 模块 | 权威源码路径 | 定稿规格与关键约束 |
| :--- | :--- | :--- | :--- |
| **C01** | 中性 Token 与安全面 | `src/index.css`、`components/theme/ThemeEffect.tsx`、`public/theme-boot.js` | 全中性双主题 Token、`.security-surface` 宿主隔离、零旧版彩色 Accent 残留 |
| **C02** | 基础交互原语 | `components/ui/{button,popover,tooltip,dialog,switch,kbd,select}/` | 统一 Radix UI 原语（彻底消灭原生 checkbox/select）；`Button` 按压 `scale-[0.97]`；`Popover`/`Select` 原点缩放入场；`Tooltip` `280ms` + `instant-open` |
| **C03** | Q3 状态点、未读三层与 `BotItemStatusIcon` | `components/status/{StatusDot,AvatarStatusOverlay,UnreadIndicator,BotItemStatusIcon,Breathing}.tsx` | **三层未读权重**：Tier 1 `Needs you`（`h-[18px]` 暖琥珀微签或 `6px` 琥珀点）> Tier 2 未静音未读（中性高对比 `text-foreground/80` 纯数字，无红点）> Tier 3 静音/DND 未读（`text-muted-foreground` + `BellOff`）。**头像状态分层**：`xs(18px)/sm(22px)` 禁叠角标改行内相邻 `6px` 点；`md(32px)` 叠 `8px` 点 + `5.5–6.5px` 同心径向镂空；`lg(48px)` 叠 `10px` 点 + `6.5–7.5px` 镂空。`BotItemStatusIcon` 为 `10×10px` 6 态几何 SVG |
| **C04** | Bot 默认头像体系与选择器 | `components/bot-avatar/{BotAvatar,BotAvatarPicker,avatar-presets}.ts` | 9 枚静态打包 `192×192` 日系扁平角色 PNG（`preset:turtle/lead`、`owl/researcher`、`fox/designer`、`shiba/acceptance`、`cat/ops`、`panda/backend`、`astronaut/frontend`、`robot/backend-reviewer`、`studio/frontend-reviewer`），向下兼容全部旧 `preset:<id>`。四档尺寸：`xs 18px(r5)`、`sm 22px(r6)`、`md 32px(r8)`、`lg 48px(r10)`，内置 `ring-1 ring-inset ring-foreground/[0.08] dark:ring-foreground/[0.10]` 防暗底融边。`BotAvatarPicker` 为 `3×3` 网格 + 本地图片上传（`<= 2MB`）+ 重置默认 |
| **C05** | `40px` 同色静默 `AppRail` | `components/layouts/AppRail.tsx` | 固定宽 `40px`（`w-10 bg-sidebar border-r border-border`），5 项纵向 `role="toolbar"` 支持 Roving `tabIndex`（`↑/↓/Home/End`）：① `Bots` (`/`) ② `Tasks` (`/mission-control`，挂 `6px` `bg-[var(--warning-dot)]` 全局待拍板点，受 `!dnd.enabled \|\| dnd.allowP0Bypass` 门控，Tooltip 上限 `99+`) ③ `Automations` (`/workflows`) ④ `Connectors` (`/connectors`) ⑤ `More`（Usage / Shortcuts / Skills）。底端 `size-7` 圆形账户菜单含主题/语言/设置入口 |
| **C06** | `36px` 通栏顶栏、`TabBar` 与 4 档无级 `AppShell` | `components/layouts/{AppShell,PageHeader,TabBar,ResizeHandle,layout-math,use-mac-traffic-lights}.ts` | 全站顶栏严格 **`36px`（`h-9`）** 齐平（非 Bots 路由经 `PageHeader` Portal 挂载防双顶栏叠高）；Bots 工作区切换路由时用 `w-0 inert` + `PaneActiveContext` 零延迟保活。**4 档响应式断点**（运行时无损夹紧，不改写用户偏好）：`narrow(<768px)` 左右互斥 `Sheet`、`compact(768–1023px)` 左右栏互斥、`medium(1024–1279px)` 四栏共存（主区 `>=360px`）、`wide(>=1280px)`（侧栏 `200–360px` 默认 `252px`，右栏 `320–760px` 默认 `440px`，主区 `>=380px`）。`ResizeHandle` 流内仅占 `1px`，左右 `7px` 隐形热区（总 `15px`），双击还原默认/50-50 分屏。`TabBar` 支持滚轮横滑、12px 边缘渐隐、中键关闭与尾端拖拽区 |
| **C07** | `24px` 底部 `StatusBar` | `features/connection/components/ShellStatus.tsx` | 固定高 `24px`（`h-6 bg-sidebar border-t text-[11px] tabular-nums`），左呈配额微条与刷新钮（点击弹 `UsageDialog`），右呈守护进程状态、运行计数与极简素色 **Q8 DND 快捷开关**（`30m / 1h / 次日 09:00`），`⌘B` 收起侧栏时始终可见 |
| **C08** | 极净首屏起始画布 | `features/home/components/HomeView.tsx` | 彻底移除旧版首屏 `InboxCard` 审批瀑布流；冷启动一次性 `didBootRestore` 自动恢复上次活跃会话；`/new` 显式新建仅呈极净居中目标 Bot 选择 + 真实 `Composer`，0 项目冷启动在下方展示单行绑定本地仓库引导条 |

### 4.2 100% Bot-First 左侧栏、Plan A 群聊与 `0ms ⌘K`（`C09–C12`, `C28`）

- **`C09` 纯 Bot-First 侧栏（`features/sessions/components/Sidebar.tsx`）**：
  - 彻底移除 `Projects` 树与 `WorktreeRow`（源码已完全删除），上方为 `h-7` `⌘K` 检索条，下方为 `Bots` 分区头（行内轻搜、排序与过滤 `Recent / Activity / Manual` + `onlyUnread / showArchived / hidePausedBots`、以及 **`+` 整合下拉菜单**：合并 `New bot` 与 `New group`）。
  - 独立 `Pinned` 置顶区（`pinnedSet` 去重，下方 `1px` 发丝边分隔），支持原生 Pointer Events 拖拽重排（`>=4px` 阈值）与键盘 `⌥↑/⌥↓`。
- **`C10` Plan A 可折叠群聊容器（`BotGroupRow.tsx`、`BotGroupFaces.tsx`、`BotGroupMembersDialog.tsx`、`BotGroupRoomView.tsx`）**：
  - 群聊行高 `44px`，与下方未分组 Bot 之间**零横线分割**，共享同一 `10.0px` 左轴；展开后成员缩进并挂 **`1px` 竖向导轨**（`ml-[9.5px] border-l border-border pl-[6px]`）。
  - 严格零嵌套按钮无障碍结构：底层全行按钮进群聊（`/g/:groupId`），左上独立 `w-4` 箭头切成员折叠，右端 `⋯` 与右键菜单提供 5 项动作（Rename / Manage members… / Mark Read·Unread / Mute group room / Delete group…）。
  - `BotGroupFaces` 采用 Orca 28px 基准坐标按比例缩放（侧栏 `32px` / 弹窗 `108px`）：`0` 成员虚线圆、`1–3` 成员错落叠放、`>=4` 成员在 3 号位显 `+N`；折叠态按 `Needs you`（`h-4` 暖琥珀微签）> 静音 > 未读（`5px` 单色点）汇总。
  - `Manage members` 弹窗（`max-w-[416px] rounded-[13px]`）：顶部实时 `108px` 叠放头像预览、居中下划线群名输入、超 10 位 Bot 自动展示筛选框、至少勾选 `2` 位成员方可保存。
- **`C11–C12` `BotRow` + 显式 `Home` 行 + Side Chats（`BotRow.tsx`、`SessionRow.tsx`）**：
  - 顶层 `BotRow` 高 `44px`（`32px` 头像），群内 `BotRow` 紧凑为 `38px`（`26px` 头像）。Hover/Focus 原位切换为 `+`（一键 `New Side Chat`）与 `⋯`（含 `Start Fresh Home Chat`，运行中遇 `409 HOME_SESSION_BUSY` 弹 `ResetHomeChatDialog` 支持原子停 Run 归档）。
  - 展开 Bot 后首行为**显式 `Home` 会话行**，其下为 Side Chats（`h-6` `24px`，默认显示 5 条，超出折为 `Show N older`；置顶、当前激活、运行中与 `waiting_for_user` 永久免折叠）。全仓 `waiting_for_user` 统一映射为暖琥珀 `needs_you`（彻底清零蓝色运行态误报）。
- **`C28` `0ms` 瞬开全局命令面板 `⌘K`（`features/home/components/CommandPaletteDialog.tsx`）**：
  - 独立 `createPortal` 表面（`w-[min(600px,calc(100vw-32px))] top-[14vh] rounded-[10px]`），**零开闭动画**；开启/关闭对称调用 `pushNativeBrowserOcclusion()` / `popNativeBrowserOcclusion()` 避让 Electron 原生浏览器视图。
  - 首帧延迟一帧 `rAF` 挂载长列表，首帧按键经 `flushSync` 同步落盘，零丢键；`onMouseMove` 坐标差分防鼠标静置抢焦点。
  - 空输入键入 `@` 自动转为可删 `Bots` 过滤芯片（选中 Bot 触发远程 `GET /v1/sessions` `include_archived=true&include_home=true` 全量检索）；5 组固定顺序：`Needs you → Bots → Sessions → Workspaces（含 Add project / Create worktree）→ Commands`；前 9 项支持 `⌘1–9` 直跳，底部 `32px` 双区提示条。

### 4.3 核心对话与多模态输入（`C13–C20`）

- **`C13–C16` 单/群聊统一复用核心 `Composer`（`features/session/components/composer/`）**：
  - **单/群聊一套内核**：`BotGroupRoomView` 直接复用核心 `Composer`，仅透传 `draftKeyOverride="group:${id}"`、`mentionBots={members}` 与 `groupReplies`；单聊工具栏为 `+ / ModelPicker | ContextRing / Permission / Send`，群聊工具栏为 `+ / GroupRepliesPopover / Permission | ModelPicker / Send`。
  - **编辑器与焦点纪律**：Tiptap/ProseMirror 内核（`min-height: 1.6lh`，`max-height: min(14lh, 40vh)`），恒定 `1px` 边框，仅键盘落焦（`data-focus-modality='keyboard'`）显 `1px` `--ring`，鼠标点击不闪烁边框。全部行内原子芯片统一 `h-[22px]` 95% 中性微底。
  - **队列召回与图片无损保留**：运行中入队提交保护附件 ObjectURL 不被 revoke；`⌥↑` 或点击编辑钮召回队列项时完整恢复文本、行内芯片与图片附件；`⇧⌘↩` 即时发射队首。运行中 `Stop` 按钮内置 `280ms` 跃迁保护窗与 `event.detail > 1` 防双击误停。
  - **图片粘贴与光标内联 `Image #n`（`C14`）**：粘贴/拖拽/上传图片时顶部呈现 `56×56px` 缩略图（左下 `#N`、右上 `×`，点击开 Lightbox），并在光标处插入原子 `image_ref` 芯片；`Image #1..#N` 由 `buildLiveImageIndexMap` 实时派生不污染 Undo 栈；删图进 30 条 LRU 支持 `⌘Z` 复活；失效图呈虚线芯片并在发送前拦截定位重绑。
  - **双触发器 `@` / `/` 全宽静默补全（`C15`）**：**彻底移除 `$` 触发器**；`/` 禁止含 `/`（杜绝路径 `/Users/foo` 误弹），文档首展示 `Commands + Skills`，句中仅展示 `Skills`（选中 Skill 仍发射 `SkillSegment` 兼容后端）；`@` 展示 `Bots + Files` 并支持 `→` 二级钻取该 Bot 会话；零匹配时静默返回 `null` 不弹空框。浮层全宽贴合 Composer（`-inset-x-px w-[calc(100%+2px)] shadow-none`），按剩余高度自动上下翻转。
  - **工具栏浮层（`C16`）**：
    - `ModelPickerPopover`（`w-[276px]`）：仅列当前 Bot 所属 Harness 模型，悬浮/`→` 展 `w-[192px]` 思考强度二级菜单（`150ms` 桥接防误关，空间不足依次回退 `right → left → inline`），按模型隔离思考强度，开关维护 `nativeBrowserOccludedCount`。
    - `PermissionPopover`（`size-7`）：冻结四级 `ask → accept_edits → smart_auto → full_access`（仅 `full_access` 启微琥珀警示）。
    - `ContextPopover`（`size-7` `16px` 进度环）：`<90%` 灰、`90–94%` 琥珀、`>=95%` 红；Hover `150ms` 预览 `w-[288px]` 7 项精确整型明细 + `Compact`。
    - `GroupRepliesPopover`（`w-[236px]`）：群聊默认回复路由（具体成员 / `All bots` / `Only when mentioned`），显式 `@` 提及优先级高于默认路由，开关维护 `nativeBrowserOccludedCount`。
  - **四档 `@container` 窄容器收敛**：`<=520px` 收窄内边距；`<=400px` 隐藏项目名、快捷键提示与底栏 Stop 文字；`<=360px` 紧缩工具栏间距与 Replies 宽度（`max-w-[132px]`）；`<=340px` 隐藏思考强度字样；`<=320px` 隐藏 Replies 前缀。
  - **发送键模式**：`Enter` 模式（`Enter` 发送、`⌘Enter` 运行中反转 Steer↔Queue）；`⌘Enter` 模式（`⌘Enter` 发送、`Enter` 换行、`⌥⌘Enter` 运行中反转 Steer↔Queue）。
- **`C17–C18` 对话流、安全 `Rewind / Edit & Fork` 与 `ProcessTrace`**：
  - `UserMessage`（`C17`）：右对齐 `max-w-[min(82%,560px)] rounded-[12px] bg-muted border-border`，超 `12` 行默认折叠；Hover 操作条含 `Copy`、`Rewind`（原生不支持自动隐藏；弹窗默认聚焦 `Cancel`；支持原子恢复横幅 `RewindRestoreBanner`）与 `Edit & Fork`（始终可用，非原生引擎自动降级并提示）；同源多分支底部挂 `h-5` `< 1 / 2 >` 分支切换胶囊。
  - `Assistant` 与 `ProcessTrace`（`C18`）：`Streamdown` 同实例流式渲染 + `@starting-style 300ms` 柔和淡入，代码块强制 `overflow-x-auto whitespace-pre` 不切碎单词；`AssistantItemRefChip`（`h-[20px]` 带 `BotItemStatusIcon` + `#N`）联动右栏 `ItemDetail`。`ProcessTrace` 无框三级渐进展开（`L1` 单行竖线摘要 → `L2` 同类 `>=2` 归并 → `L3` `h-6` 无框工具行），3 档过程降噪下报错与审批永不隐藏。
- **`C19` 无框 Incoming / Outgoing 委派流（`DelegationCard.tsx`）**：
  - 整行无外框融入对话流（Incoming `min-h-[30px]` `[18px 头像] <sender> <summary>`；Outgoing `min-h-[28px]` `Send + Asked / Handed to + <target> · <summary>`），**纯 Bot 名零 `@` 前缀**。
  - 兄弟层定位实现零嵌套按钮（点 Bot 名直跳来源/子会话，点行其余区域展开无框抽屉）；抽屉正文设 `[overflow-wrap:anywhere] break-words` 保障 `360px` 窄屏不破版，超 `110` 字或 `4` 行渐隐折叠，子执行数纯文本扁平呈现绝不套娃。
- **`C20` 决策分流与安全审批（`NeedsYouInlinePrompt.tsx`、`ApprovalCallCard.tsx`）**：
  - `approval.kind === 'choice'` 一律收口为对话流单行 **`NeedsYouInlinePrompt`**：待决态 `[Needs you]`（`h-[20px]` 暖琥珀微标）+ 单行截断标题 + 中性 `Open` 钮（定位右栏 `ItemDetail`）；已答复态永久内联收敛为 `✓ 已答复 · <标题> → <答案>` + `View`。
  - 高危执行审批（`cmd` / `browser_write` / `computer_foreground`）就地渲染 `.security-surface` 精工中性卡（纯白/深灰底 + `7px` 琥珀标题微点 + `ActionDetail` + `AnswerButtons` 携带 `expected_revision` / `expected_args_hash` / 稳定 `Idempotency-Key`）；审批完成后永久收敛为单行可展开无框记录。

### 4.4 右侧上下文工作台（`C21–C26`）

- **`C21` `36px` 可拖拽顶部标签栏与容器壳（`WorkspacePanel.tsx`、`WorkspaceTabBar.tsx`、`NewTabLauncher.tsx`）**：
  - 左端固定 `Home` Tab（`data-tab-id="info"`，不可关/不可拖，`homeNeedsCount > 0` 显中性计数徽标）+ `1px` 分隔线 + 动态 Tab 轨（`min-w-[76px] max-w-[164px]`）+ 窄宽自动溢出 `⋯ +N` + 右端 3 枚 `size-7` 钮（`+` / 最大化 `⇧⌘M` / 收起 `⌘\`）。
  - **7 种合法动态 `PanelTabKind`**：`'code' | 'browser' | 'terminal' | 'pr' | 'soul' | 'fork' | 'artifacts'`（本地缓存自动清洗已废弃的 `diff` / `items`）。
  - **原生 Pointer Events 拖拽重排**（`DRAG_THRESHOLD_PX = 5`，`2px` 垂直落点线）+ 全键盘重排（`Space` 抓取 → `←/→` 移动 → `Enter/Space` 落位、`Esc` 回滚）+ 中键关闭；关闭含活跃进程的终端 Tab 弹确认 Dialog（默认聚焦 Cancel）。
- **`C22` 文件浏览器与代码视图（`features/code-review/components/{CodeBrowserPanel,CodeTreeDrawer,CodeCommentCard}.tsx`）**：
  - 未绑定 Worktree 时展示安静空态 +「绑定工作目录」按钮（绝不静默错显其他仓库）。
  - `32px` 单行路径面包屑栏；代码视口超 `500` 行启用虚拟滚动（行高 `20px`），动态 `ch` 行号槽 + `4px` 绿槽修改标记；支持拖拽/`Shift+点选` 多行批注（`C`）与引用（`⌘L`）直接注入 Composer。
  - `CodeTreeDrawer`：宽屏右侧 `220px` 停靠、`<460px` 自动转顶部覆盖层；支持 `Files | Search`（全文检索）与 `24px` 文件行，行尾单字母 `M / A / D` 极简微标绝不染整行底色。
- **`C23` 内置浏览器 Browser（`BrowserTab.tsx`、`BrowserToolbar.tsx`、`BrowserViewportStage.tsx`、`BrowserHandoffBanner.tsx`）**：
  - 单行 `36px` 极简工具栏：左 `Back / Forward / Reload(Stop)`，中 `28px` 地址栏（失焦/回车校验），右严格 **3 枚高频钮**（Inspect 元素批注 / Screenshot 截图入草稿 / `⋯` 更多菜单含新子 Tab、外部打开、Detach DevTools）；多于 1 个子 Tab 时上方展 `28px` 子 Tab 条，统一 `browser_tab_id`（`btab_*`）。
  - **原子人工接管**：`POST /v1/browser/tabs/{id}/handoff/takeover` 与 `/resume` 强制携带 `expected_control_epoch` + `Idempotency-Key`，遇 `409` 自动刷新同步。
  - **双保险原生 `WebContentsView` 遮挡避让**：显式引用计数（`pushNativeBrowserOcclusion()` / `popNativeBrowserOcclusion()`）+ DOM `MutationObserver` 自动探测浮层（白名单排除 Tooltip 与 `[data-ello-allow-native-browser="true"]`），确保任何模态/下拉菜单永不被原生视图遮挡。
- **`C24` 极简真终端 Terminal（`TerminalTab.tsx`、`PtyTerminalPane.tsx`、`TerminalSearchBar.tsx`、`TerminalExitBanner.tsx`）**：
  - **彻底极简**：无内层嵌套 Tab、无底部命令输入框、无头部放大镜、无常驻连接灰胶囊；新终端统一经外层 `WorkspaceTabBar` `+` / `⌘J` 打开。
  - 单 Tab 支持 `1–4` 分屏（`⌘D` 左右 / `⇧⌘D` 上下），直连真 `zsh` PTY（`POST /v1/worktrees/{wid}/terminals` + WS），装载 `@xterm/xterm` + `FitAddon` + `SearchAddon` + `WebLinksAddon` + 文件路径行号直跳 `CodeBrowserPanel`。
  - `⌘F` 唤出右上角 `30px` 轻浮查找条（`Aa` / `.*` / `tabular-nums` 命中计数 / 上下跳转）；实时同步 `Settings → Terminal` 字体/字号/光标/缓冲配置与 Light/Dark `--term-*` 主题；退出或断连仅在底部渲染 `TerminalExitBanner` 重启条。
- **`C25` 架构收敛（已永久移除 `WorkspaceDiffPanel`）**：
  - PR #93 已永久删除 `WorkspaceDiffPanel` 独立变更面板，`PanelTabKind` 不再包含 `'diff'`；代码变更指示与审查统一收口至 `C22` `CodeBrowserPanel`（目录树 `M/A/D` 微标 + 行号绿槽 + 选行批注）与 `PrTab` / 对话内 `DiffView`。
- **`C26` `Bot Home`、`Bot Settings`、无框 `ItemsPanel`、`Soul`、`Artifacts` 与 `btw` 旁路线程**：
  - `BotInfoPanel` Sticky 顶栏：`32px` 头像 + 纯名（零 `@`）+ 单行状态摘要 + **严格 3 枚 `28px` 幽灵钮**（Filter / Settings 原地钻取 / More）。
  - `BotSettingsView` + `BotInfoDrills`：`38px` 面包屑原位钻取（`Esc`/`⌘[` 逐层回退），含 6 组圆角设置卡（头像/纯名、Agent、Project、Schedule、Soul & Memory、Access、Notifications）+ 无框红字删除入口。
  - `ItemsPanel`：无边框 4 分组（`Needs you → In progress → Waiting → Closed`，`Closed` 默认 5 条折叠），单行 `30px`（`BotItemStatusIcon` + `#编号` + 标题 + 进度微签/未读点/极短相对时间，Hover 展 `✓ Done` / `× Cancel` 携带 `expected_revision`），底部极简 `Automations` 行。
  - `SoulCard`（`Read / Edit` + `⌘S` + `expected_etag`）、`ArtifactsPanel`（`36px` 顶栏 + 可折叠 `TOC` + `72ch` 正文）、`ForkThreadTab`（`btw` 旁路对话支持 `Add to chat` 与 `Promote` 转正）。

### 4.5 双端共享 `ItemDetailView`（方案 B 终版）

源码：`features/workspace-panel/components/ItemDetailView.tsx`、`item-detail-helpers.ts`、`items-helpers.ts`。一套组件经 `mode?: 'panel' | 'drawer'` 100% 共享于单会话右栏（`panel`）与 Mission Control 右侧推挤抽屉（`drawer`）：

1. **顶栏 100% 净空策略**：
   - **`drawer` 模式**：彻底省略顶部 `34px` 返回栏，关闭按钮 `×`（`size-6`）直接与 `14.5px` 标题首行右端顶对齐（净省 `34px` 垂直空间，零多余横条）。
   - **`panel` 模式**：顶部仅保留 `34px` 极简 `← Home` 返回条，无 `×`，切换 item 时自动归焦 `rootRef`。
2. **MVP 6 态几何图标下拉框（严禁 P1 Snooze）**：
   - 严格 6 态（`MVP_STATUS_MENU_ITEMS`）：`Planned`（虚线空心圆）、`In progress`（琥珀右半实心圆）、`Waiting…`（中性下半实心圆）、`Needs you`（琥珀实心圆）、`Done`（绿浅底对勾圆）、`Canceled`（灰斜线圆）。`pending_inbox_count > 0` 时图标强制呈现 `needs_you`。
   - 变更调用 `patchWorkItem(id, { status, expected_revision: item.revision })`；遇 `409 / REVISION_CONFLICT` 呈现内联 `role="alert"` 冲突提示并自动 `getWorkItem` 刷新至最新修订号。
3. **统一四元组元数据表（`<dl>` `grid-cols-[76px_minmax(0,1fr)]`）**：
   - 按固定顺序呈现（空字段自动省略）：① `Assignee`（`18px` 缩写头像 + 纯名）→ ② `Chat`（可点直跳绑定会话，自动写入 `pendingItemDetailId`）→ ③ `Parent`（`BotItemStatusIcon` + `#编号` + 父标题 + `ArrowUpRight`，点击切换至父项详情）→ ④ `Done means`（纯文本验收标准）。
4. **精准落点 `协作链`（`honest-relay-strip`）**：
   - 诚实构造：仅存在跨 Bot 上游交接或真实下游子项时展示，单 Bot 自建无下游自动隐藏。
   - **点击精准落点（严禁改状态）**：点击上游节点在 `drawer` 模式下原地切换父项详情，在 `panel` 模式下同 Bot 原地切换、跨 Bot 则设 `pendingItemDetailId` 并跳转上游会话；`drawer` 下游直出可点子项胶囊原地聚焦，`panel` 下游仅呈现虚线不可点 `待开始` 规划节点。
5. **双端 `Sub-items` 边界 & 纯只读 `Checklist`**：
   - `Sub-items / 委派子项`：`drawer` 模式下子项为纯导航按钮（零状态切换、零内联新增框，严格守住去表单化）；`panel` 模式下允许勾选切换（携带 `expected_revision`）与快速新增子步骤。
   - **`Checklist`（`readonly-checklist-card`）**：从 `description` 自动解析 Markdown `- [x]` / `- [ ]` 步骤（步骤数为 0 自动隐藏），渲染 `14px` `MicroProgressRing` + `{done}/{total}` 与纯只读 `<div>` 行（`cursor-default select-text`，永非按钮，永不改状态）。
6. **审批投影、中性卡片化 `Activity` 与吸底 `Replying to` 回复条**：
   - 挂起审批以 `.security-surface` 卡片置顶投影（`drawer` 模式支持 `Allow → 仅此次 / 本会话允许` 与 `Deny → 确认拒绝 / 附原因拒绝` 内联形变）。
   - `Activity` 5 类中性卡片（`rounded-[11px] border-border`）：系统单行卡、普通评论卡、Bot 提问卡（`h-[18px]` `Needs you` 胶囊 + `1–9` 编号选项 + `★` 推荐标 + `Shift/Alt+Click` 预填草稿 + `N+1` `Other…` 内联输入 + `1–9` 键盘速选）、用户引用回复卡（点击滚跳高亮原评论 `1500ms`）、已答提问折叠卡。
   - 吸底回复条：存在未答提问时展示 `h-[22px]` `Replying to` 提示条（左侧 **`6px` `bg-warning-dot` 暖琥珀提示点**，点击滚跳原提问，右侧可 `×` 隐藏）；下方单行自适应输入框（有草稿首次 `Esc` 仅失焦）+ `{stepIndex} / {stepTotal}` 上下项步进器（`[` / `]`）+ `26px` 圆形发送钮。

### 4.6 全局 Mission Control（`C27` · 列表分诊台）

源码：`features/mission-control/components/{MissionControlPage,MissionControlHeader,BotMultiSelectBar,WorkItemRow,WorkItemStatusGlyph,ProgressRing,MissionControlDetailPanel}.tsx` 及 `model/{work-item-helpers,work-item-queries}.ts`。

- **单层 `36px` 统一顶栏（`MissionControlHeader`）**：经 `PageHeader` Portal 挂载至 `AppShell` 顶栏（`h-9 = 36px`，与单会话/右栏 `0.0px` 齐平），左为 `Mission Control` + `{activeCount} missions`，中为窗口拖拽区，右为 `150ms` 防抖搜索框 + `Active | All` 分段切换。**彻底无 `+ New Item` 按钮**。
- **`40px` 9+ Bot 零横滑多选筛选条（`BotMultiSelectBar`）**：
  - 严禁横向滚动条（`overflow-hidden`）；左侧三态触发钮（`0` 选 `全部 Bots N` / `1` 选单头像+纯名 / `2+` 选最多 3 枚叠放头像 + `N Bots`）+ `B` 键可搜索纵向多选 Popover（`w-[292px] max-h-[360px]`，分 `活跃中` 与 `其余常驻` 两节，连续勾选保持展开）。
  - 右侧 `1px × 16px` 竖隔线后由 **`ResizeObserver`** 动态测量可用宽度并贪心铺满 Active-Only 活态微胶囊（`h-[26px]`，绝不渲染空闲 Bot，仅真实溢出时收敛为 `+{K} 活跃`）；运行中 Bot 显示 **`95ms` 10 帧 Braille 单色活态帧**（减动效静止为 `'⠋'`）。
- **2 层 L 形父子协作树 + Spotlight 聚焦（`WorkItemRow`）**：
  - 严格分组顺序：`Needs you → In progress → Waiting → Planned`（`scope === 'all'` 追加 `Done`）；`depth === 2` 的待拍板子项若父项未在 `Needs you`，自动投影置顶并带 `↳ {parentTitle}` 面包屑。
  - 父行 `min-h-[38px]`（`ProgressRing` `14px`，分母剔除 `cancelled`，含待拍板子项时挂 `6px` 琥珀微点）；子行 `min-h-[34px]` 左侧绘制 `1px` 精确 L 形导轨（末项 `h-[19px]` 无悬尾），行内接力 `{origin} → {owner}`（零 `@`）。
  - **Spotlight 轻降噪聚焦**：抽屉打开时聚焦行使用 `bg-popover` + `border-border`（暗色 `border-[var(--ring)]`），非聚焦行整体降为 `opacity-[0.82]`（Hover/Focus 恢复 `1`）+ 标题 `text-muted-foreground`、仅状态图标降为 `opacity-[0.56]`，兼顾聚焦层次与 WCAG AA `>= 4.5:1` 对比度。
  - **点击铁律**：点击任何父/子行仅聚焦并打开其 `ItemDetailView`，绝不改状态。
- **5 重守卫键盘分诊与 `All clear` 收工条**：
  - 5 层守卫（`paneActive` → 跳过 IME/修饰键 → 跳过输入焦点 → 跳过打开浮层 → Detail 内仅放行 `Escape`）支持 `B`（Bot 多选）、`/`（搜索）、`j/k`（`↓/↑`）、`Enter`、`Esc`，以及跨界面全局 **`⌘⇧U`**（清空筛选急跳最紧急待拍板项）；**严禁绑定 `C` / `e`**。
  - `Needs you` 清零且仍有活跃事项时展示安静绿勾 `All clear` 收工条；单选空闲 Bot 0 结果提供「查看全部 Bots」与「去和 `{bot}` 对话 ↗」双出口。
  - 右侧 **`w-[356px]` 同层推挤抽屉**（零暗色遮罩，`280ms cubic-bezier(0.32, 0.72, 0, 1)`）直接承载 `ItemDetailView`（`mode="drawer"`）。

### 4.7 全页设置中心（`C29–C32`）

源码：`features/settings/components/`（彻底取代旧版 `760×620px` 局促弹窗）。

- **`C29` 全页设置框架（`SettingsPage.tsx`、`SettingsParts.tsx`）**：`36px` `PageHeader`（`← 返回应用`）；宽屏左 `280px` `bg-sidebar` 分两组（`WORKSPACE` 7 项、`SERVICES` 5 项），`ResizeObserver` 监测 `<960px` 自动折叠为顶部 `Select (172px) + Search` 窄条；右内容列居中 `max-w-[720px]`；`SettingsGroup` 标题置卡外、`[&:has(>div:empty)]:hidden` 空搜索自动隐藏；`CollapsibleSettingsList` 默认 `limit={5}`；捕获阶段三层 `Esc`（关浮层 → 清搜索 → 返回应用）。
- **`C30` 通用、外观、工作区、终端、快捷键与联网搜索**：
  - `GeneralSection`：发送键模式（`Enter` vs `⌘Enter` 实时联动 Composer）、乐观锁 `PATCH /v1/settings` 默认权限与通知开关。
  - `AppearanceSection`：3 张主题无关中性线框预览卡（Light / Dark / System，无任何强调色圆点）、中/EN 语言切换、桌面端 `12–18px` 基准字号步进。
  - `WorkspacesSection`：统一承接本地仓库与 Worktree 生命周期管理（增删 Worktree、嵌套子仓、设默认、安全移出确认默认聚焦 Cancel）。
  - `TerminalSection`：4 组实时同步至 xterm.js（Shell 与参数、字体/字号 `11–18px`/行高/光标样式与实时预览、交互与 macOS Option-as-Meta、渲染引擎与 `500–50,000` 滚动缓冲）。
  - `ShortcutsSection`（随 `sendKeyMode` 动态更新键帽）与 `SearchSection`（Gemini Grounding / DeepSeek 联网搜索配置与连通性测试）。
- **`C31` 引擎、模型、Agent 与连接诊断**：`EnginesSection`（Harness 探测）、`ModelsSection`（全局备选模型 + 引擎筛选）、`AgentsSection`（去中心化 Bot 只读总览）、`ConnectionSection`（端点校验/探活/Token 管理）、`StatusSection`（健康度、异常诊断与跳转修复、WAL/可观测性面板）。
- **`C32` Q8 分级通知与 DND 矩阵（`NotificationsSection.tsx`、`notifications-schedule.ts`、`TimePickerInput.tsx`）**：
  - **4 档预设**：`all`（P0+P1+P2）、`mentions`（P0+P1）、`p0-only`（仅 P0 紧急审批/报错）、`custom`（手动细调自动切入），彻底消灭原生 checkbox。
  - **立即 DND 与 `P0 Needs you` 穿透**：支持手动 / `1h` / `2h` / 次日 `08:00`；`dnd.allowP0Bypass`（默认 `true`）控制 DND 下是否保留暖琥珀紧急提示，关闭时同步将侧栏、`AppRail` `rail-tasks-dot` 与 Mission Control `mc-needs-you-dot` 降噪为中性灰。
  - **跨午夜定时 DND**：默认 `22:00–08:00`，自定义 `TimePickerInput`（`100px` 等宽直输 + 双列时/分滚轮），校验禁止 `start === end`，自动识别 `s > e` 跨午夜时段。
  - **按分组 / 按 Bot 独立静音**：独立列表折叠管理，乐观更新缓存并支持按失败项精确回滚。

---

## 5. 全局与页内快捷键总表

macOS 主修饰键为 `⌘`，Windows/Linux 对应 `Ctrl`；所有快捷键在 IME 组字（`isComposing`）期间自动跳过。

| 作用域 | 快捷键 | 行为 | 来源 |
| :--- | :--- | :--- | :--- |
| **全局导航** | `⌘K` | `0ms` 瞬开/关闭全局命令面板 | `keymap.ts` |
| | `⌘⇧U` | 急跳 Mission Control 并聚焦最紧急待拍板项 | `keymap.ts` |
| | `⌘B` | 展开/收起左侧 Bot 侧栏 | `keymap.ts` |
| | `⌘\` / `⌘⇧M` | 展开/收起右侧工作台 / 最大化右栏 | `keymap.ts` |
| | `⌘J` | 聚焦/新建右侧 Terminal Tab（已在终端时收起右栏） | `keymap.ts` |
| | `⌘⇧O` / `⌘N`（桌面） | 打开极净新建会话画布 `/new` | `keymap.ts` |
| | `⌘U` / `⌘,`（桌面）/ `⌘/` | 打开 Usage / Settings / Shortcuts | `keymap.ts` |
| | `⌘=` / `⌘-` / `⌘0`（桌面） | 根字号放大 / 缩小 / 复位 `14px` | `keymap.ts` |
| | `F6` / `⇧F6` | 在 `app-rail → sidebar → main → right-panel → status-bar` 间循环跳焦点 | `use-global-shortcuts.ts` |
| **Composer** | `Enter` / `⌘Enter` | 按 `sendKeyMode` 发送（另一键在运行中单次反转 Steer↔Queue，`⌘Enter` 模式下为 `⌥⌘Enter`） | `Composer.tsx` |
| | `⌥↑` / `⇧⌘↩` | 召回队列项（保留图片） / 即时发射队首 | `Composer.tsx` |
| **右栏工具** | `C` / `⌘L`（Files 选行） | 写入行内代码批注 / 引用选行至 Composer | `CodeBrowserPanel.tsx` |
| | `⌘D` / `⇧⌘D` / `⌘F`（Terminal） | 终端左右分屏 / 上下分屏 / 唤出悬浮查找条 | `TerminalTab.tsx` |
| **Mission Control** | `B` / `/` | 开关 9+ Bot 多选筛选 Popover / 聚焦搜索框 | `MissionControlPage.tsx` |
| | `j`/`↓`、`k`/`↑`、`Enter`、`Esc` | 上下移动焦点、打开/关闭右侧 `ItemDetail` 抽屉 | `MissionControlPage.tsx` |
| **`ItemDetailView`** | `[` / `]`、`1–9`、`Esc`/`⌘[` | 上/下一项步进、速选 Ask 选项（`Shift+Click` 预填）、返回列表 | `ItemDetailView.tsx` |

---

## 6. 自动化视觉与工程验收门禁契约

任何触及 `client/` 的 UI 改动合入 `dev` 前，必须依次通过以下 3 级自动化门禁与 5 维 Design QA 审验：

### 6.1 静态工程与 Token 守门：`make client-check`

执行 `typecheck` → `eslint (--max-warnings 0)` → `vitest run` → `@ello/desktop-electron build` → `@ello/app build`，内含两条强制设计单测：

1. **`src/lib/theme/contrast.test.ts`**：对 `:root` 与 `.dark` 各自验证 **44 组**（共 **88 组**）WCAG 2.x 对比度组合——6 类文本色 × 5 类表面色 `>= 4.5:1`、主按钮与破坏按钮前景/背景 `>= 4.5:1`、Diff 增删前后景 `>= 4.5:1`、`--input` / `--ring` 在三类表面 `>= 3:1`。
2. **`src/components/no-color-literals.test.ts`**：扫描全仓业务 `.tsx`（排除 `components/ui/**`、`*.test.tsx`、`*.stories.tsx`），出现任何 `#hex`、`rgb()`、`rgba()`、`oklch()`、`hsl()` 即直接失败。

### 6.2 全量组件双主题与无障碍巡检：`make storybook-check`

执行 `build-storybook` + `node scripts/verify-storybook.mjs`：
- 覆盖仓库全部 **78 个 `*.stories.tsx` 文件**生成的全部 story（每条 story 同时在 `1280×820` 视口下以 `light` 与 `dark` 双主题渲染，6 路并发）。
- 硬性通过标准：**0 `pageerror`、0 `console.error`、0 `axe-core` 无障碍违规**（包含颜色对比度、零嵌套可交互元素、ARIA 角色与标签完整性）。

### 6.3 端到端冒烟与真机全栈门禁

- **离线 Playwright 冒烟（`./scripts/run-smoke.sh`）**：自动分配动态空闲端口对接 `scripts/fake-backend.ts`，运行 `client/packages/app/e2e/` 全部 **6 份**核心回归 spec（`browser-tab.spec.ts`、`composer.spec.ts`、`mission-control.spec.ts`、`transcript-interactions.spec.ts`、`workbench-panels.spec.ts`、`workbench.spec.ts`）。
- **真机全栈 E2E（`make app-live`）**：隔离临时 `ELLO_HOME` 启动真实 `ello serve`，运行 `e2e/live/` 7 份全栈回归 spec（`activity`、`approvals`、`delegation`、`fullstack`、`main-path`、`memory`、`settings`）。

### 6.4 5 维 Design QA 人工终审标尺（`@designer` 裁决 `DESIGN PASS / DESIGN REWORK`）

1. **中性单色与色温克制**：检查 Light & Dark 双主题无大面积橙黄铺底、无紫蓝或彩虹色残留、暗色下头像与卡片无融边。
2. **几何对齐与窄宽韧性**：核验全站顶栏 `36px` 底边 `0.0px` 齐平、侧栏 `10.0px` 轴线对齐、`1px` 导轨无悬尾、以及 `320px / 360px / 460px / 768px / 960px` 窄容器无溢出或错行。
3. **红线与文案纯净度**：逐字排查零强加 `@` 前缀、零冗余教学小字、零内部技术字段、零空壳按钮、中/EN 双语均无裁切崩坏。
4. **五态与微交互物理**：覆盖空态、加载态、正常态、错误态（含 409 冲突）与极端数据（`WorstCase` 长名称/长路径/99+ 溢出）；核验 `scale(0.97)` 按压、`0ms ⌘K`、同层推挤抽屉曲线、`prefers-reduced-motion` 与原生浏览器遮挡避让。
5. **键盘与无障碍闭环**：纯键盘走通 `F6` 地标切换、`⌘K`、`⌘⇧U`、`j/k/Enter/Esc`、`1–9` 速选与 `Space + ←/→` Tab 重排，确认 `:focus-visible` 清晰且焦点归位准确。
