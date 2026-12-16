# Ello 桌面端设计规范（`DESIGN.md`）

> **Agent 速查卡**
> - **适用范围**：`client/packages/app/`（React 19 + Tailwind CSS 4 + Radix UI + Tiptap + xterm.js + Streamdown）与 `client/packages/desktop-electron/`（桌面端壳 Desktop）。
> - **视觉基线**：95% 无色相中性灰阶 + Light/Dark 双主题同级一等公民，全站统一 `36px` 顶栏与 `40px` 左侧应用栏。
> - **绝对红线**：零大面积橙黄铺底、具体 Bot 名称零强加 `@` 前缀、零硬编码颜色字面量、任务分诊台列表点击只聚焦不改状态。
> - **自动化门禁**：`make client-check`（含对比度测试与零颜色字面量扫描）、`make storybook-check`（全部 `*.stories.tsx` 双主题 + axe 零违规）、`./scripts/run-smoke.sh`（离线 E2E）与 `./scripts/run-fullstack-smoke.sh`（零模型费用真后端全栈冒烟）。
> - **关联文档**：[前端架构](docs/frontend/client-architecture.md)、[Client 开发规范](client/AGENTS.md)、[研发与测试 SOP](docs/sop/development-and-qa.md)。

---

## 目录

1. [设计原则与视觉方向](#1-设计原则与视觉方向)
2. [全局硬性设计约束](#2-全局硬性设计约束)
3. [核心 Design Tokens 清单](#3-核心-design-tokens-清单)
4. [核心界面与组件交互规范](#4-核心界面与组件交互规范)
   - [4.1 全局框架、状态微件与导航](#41-全局框架状态微件与导航)
   - [4.2 Bot 优先左侧栏、单层文件夹分类与命令面板](#42-bot-优先左侧栏单层文件夹分类与命令面板)
   - [4.3 对话流与多模态输入器](#43-对话流与多模态输入器)
   - [4.4 右侧上下文工作台](#44-右侧上下文工作台)
   - [4.5 双端共享工作项详情（`ItemDetailView`）](#45-双端共享工作项详情itemdetailview)
   - [4.6 全局任务分诊台（Mission Control）](#46-全局任务分诊台mission-control)
   - [4.7 全页设置中心](#47-全页设置中心)
5. [全局与页内快捷键总表](#5-全局与页内快捷键总表)
6. [自动化视觉与工程验收门禁](#6-自动化视觉与工程验收门禁)

---

## 1. 设计原则与视觉方向

1. **95% 中性单色克制**：界面骨架收敛在无色相中性灰阶中，彩色只用于四类高信息量语义：暖琥珀（`Needs you` 待拍板）、冷蓝（运行中 / 正文链接）、克制绿/红（完成、破坏与失败、代码 Diff），以及代码语法高亮。不提供彩色主题强调色预设，不让装饰色分散长时阅读注意力。
2. **Light & Dark 双主题同等对待**：**默认深色主题（`dark`）**，支持显式切换 `light / dark / system`（`system` 跟随系统 `prefers-color-scheme`，持久化于 `localStorage['ello.prefs']`，首帧前由 `public/theme-boot.js` 同步挂载 `.dark` 与 `color-scheme`，无闪烁）。双主题均须独立通过 WCAG 2.x AA 对比度测试与 Storybook 全量巡检；暗色主题通过表面明度阶梯（`--background #0a0a0b` < `--sidebar #141416` < `--card #17171a` < `--popover #1c1c20`）与 `1px` 细边表达层次，不依赖厚重阴影。
3. **高信息密度、打开即进入工作状态**：
   - **首屏无入场编排动画**：打开应用直接恢复上次活跃 Bot 会话；无会话起点时呈现干净的居中对话画布（无审批流瀑布、无装饰插画），动效仅用于用户触发的微交互与抽屉过渡。
   - **正文回答是主角**：Assistant 回复无气泡、无头像、最大宽度 `max-w-[min(72ch,100%)]`，工具调用过程（`ProcessTrace`）与思考过程收进次级竖线折叠层。
   - **持久状态优先于自动消失的 Toast**：审批请求、决策答复、版本冲突（409）与终端进程退出均在界面内联持久呈现；Toast 仅作轻提示。
4. **桌面端壳（Desktop）窗口基线**：`client/packages/desktop-electron/src/electron-types.ts` 锁定最小窗口尺寸 `720×480`；macOS 使用 `titleBarStyle: 'hiddenInset'` 与 `trafficLightPosition: { x: 12, y: 12 }`，配合全站统一 `36px`（`h-9`）顶栏与左侧 `76px` 红绿灯安全区（全屏自动归零）。

---

## 2. 全局硬性设计约束

以下 5 条为设计与代码审查的硬性阻断条件，违反任意一条必须返工：

1. **全站禁止大面积橙黄铺底**：
   - `client/packages/app/src/index.css` 中的 `--sec-surface-amber` 与 `--sec-border-amber` 已废弃且全局零使用，严禁在任何卡片或容器中启用。
   - 禁止将 `--warning-surface` 用于高度 `> 20px` 的常规容器或卡片底色（现有唯一存量例外是浏览器人工接管临时横幅 `BrowserHandoffBanner`，新增与改版组件不得效仿）。
   - 暖琥珀色（`--warning-dot` / `--warning` / `bg-warning/15`）严格限定在 4 类小面积触点：
     1. **状态微点**：`6px`（`size-1.5`）点（`AppRail` `rail-tasks-dot`、`StatusDot`、`MissionControl` 分组点）、`7px`（`size-[7px]`）审批卡标题点、`8px / 10px` 头像角标；
     2. **`Needs you` 微胶囊**：高度 `<= 20px`（`BotFolderRow` 折叠态 `7px` 琥珀点 + 紧凑计数、`UnreadIndicator` `h-[18px]`、`ItemDetailView` `h-[18px]`、`NeedsYouInlinePrompt` `h-[20px]`）；
     3. **计数与摘要文字**：`--warning`（Light `#934700` / Dark `#f2b450`）；
     4. **吸底 `Replying to` 提示点**：`ItemDetailView` 回复条左侧 `6px`（`size-1.5`）`bg-warning-dot`。
2. **具体 Bot 名称不强加 `@` 前缀**：
   - 所有展示具体 Bot 身份的位置（侧栏 `BotRow` / `BotFolderRow`、`DelegationStreamRow`、`BotInfoPanel`、`ItemDetailView`、`BotMultiSelectBar`、`WorkItemRow`）统一经 `pureBotName()` / `botDisplayName()` 输出纯名（如 `lead`、`designer`、`acceptance`），不拼接 `@`。
   - **唯一允许保留 `@` 符号的两处**：输入框 `@` 提及触发语法（`ComposerSuggestPopover`）与 `⌘K` 命令面板的 `@` Bot 过滤芯片触发器。
3. **无冗余教学小字、无内部技术字段外泄、无空壳按钮**：
   - 禁止在标题右侧、输入框占位符或副文案中塞入功能说明小字、快捷键推销或后端内部字段名（如 `parent_item_id`、`work_items`、`expected_revision` 等）。
   - 禁止放置没有真实后端或交互行为的占位入口与假开关。
4. **严禁硬编码颜色字面量**：
   - `client/packages/app/src/**/*.tsx`（排除 `components/ui/**`、`*.test.tsx`、`*.stories.tsx`）禁止出现 `#hex`、`rgb()`、`rgba()`、`oklch()`、`hsl()`，一律使用 `src/index.css` 语义 Token，由 `no-color-literals.test.ts` 与 `contrast.test.ts` 自动检查。
5. **任务分诊台（Mission Control）去表单化与列表点击只聚焦不改状态**：
   - Mission Control 采用纯列表分诊形态，延续“对话即派活”的交互方式：顶栏与页面**不提供 `+ New Item` 按钮、不绑定 `C` / `e` 快捷键、单会话顶栏不加全局状态胶囊**。
   - 主列表 2 层树只表达真实的父子工作项协作链；**点击任意父行或子行只做聚焦并打开右侧 `ItemDetailView`，绝不直接修改状态**；单任务内部 `Checklist` 以纯只读 `<div>` 清单收进右侧 `ItemDetailView`。

---

## 3. 核心 Design Tokens 清单

全站语义 CSS 自定义属性统一定义在 **`client/packages/app/src/index.css`**（经 Tailwind CSS 4 `@theme inline` 映射为工具类，仓库无独立 `styles/tokens.css`）。对比度测试 `src/lib/theme/contrast.test.ts` 要求基础色使用 6 位 `#hex`。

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
| **边框** | `--border` | `#e4e4e7` | `#27272c` | `1px` 分隔线、卡片细边、树状导轨 |
| | `--input` | `#74767e` | `#757780` | 需要明确边界的交互控件描边（全表面 `>= 3:1`） |
| | `--ring` | `#52545c` | `#8b8d96` | 键盘 `:focus-visible` 焦点环（`2px solid`）与聚焦描边 |
| **状态** | `--running` | `#2563eb` | `#60a5fa` | 运行中呼吸点、浏览器加载进度细线、终端活跃点 |
| | `--success` | `#146c35` | `#4ade80` | `Done` 状态图标、`All clear` 绿勾、代码新增标记 |
| | `--warning` | `#934700` | `#f2b450` | `Needs you` 文本与计数（全表面 `>= 4.5:1`） |
| | `--warning-dot` | `#d97706` | `#f59e0b` | `Needs you` 6–10px 微点、`in_progress` 几何图标、回复提示点 |
| | `--warning-surface` | `color-mix(in srgb, var(--warning-dot) 11%, var(--background))` | `color-mix(in srgb, var(--warning-dot) 12%, var(--background))` | 仅限 `<= 20px` `Needs you` 微胶囊与危险权限徽章 |
| | `--destructive` / `--destructive-foreground` | `#c81e1e` / `#ffffff` | `#ff7b7b` / `#1a0505` | 失败状态、停止运行、危险删除动作 |
| **Diff** | `--diff-add-bg` / `--diff-add-fg` / `--diff-add-word` | `#ecf7ef` / `#146c35` / `#c8ecd3` | `#102618` / `#6ee7a0` / `#1c472d` | 代码差异新增行与词级高亮 |
| | `--diff-del-bg` / `--diff-del-fg` / `--diff-del-word` | `#fdeeef` / `#b42323` / `#f6c9cc` | `#301316` / `#fca5a5` / `#5c2026` | 代码差异删除行与词级高亮 |
| **代码高亮** | `--hl-kw` / `--hl-str` / `--hl-fn` / `--hl-cls` / `--hl-com` / `--hl-num` | `#6a3fd1` / `#17784a` / `#1f5fbf` / `#0f7385` / `#7d8597` / `#b0306b` | `#b7a6ff` / `#8fd6a8` / `#7fc3ff` / `#8ad8e6` / `#6c7486` / `#f0a3c4` | `CodeBrowserPanel` 词法高亮；Markdown 代码块使用 Shiki `['github-light', 'github-dark']` |
| **遮罩** | `--overlay` | `rgb(15 16 18 / 0.32)` | `rgb(4 5 8 / 0.62)` | 模态对话框背景遮罩 |

### 3.2 宿主隔离安全面（`.security-surface`，`src/index.css`）

审批与高危执行确认卡外层必须挂载 `.security-surface`（位于 `@layer components`）。该类声明独立的 `--sec-*` 变量并显式重映射全部宿主语义变量（`--background`、`--card`、`--card-foreground`、`--muted`、`--muted-foreground`、`--secondary`、`--secondary-foreground`、`--foreground`、`--border`、`--warning`、`--destructive`、`--primary`、`--primary-foreground`），阻断外层样式穿透至内部 `ActionDetail` / `AnswerButtons` / `Kbd`：

| Token | Light | Dark | 用途 |
| :--- | :--- | :--- | :--- |
| `--sec-bg` / `--sec-surface` | `#ffffff` | `#16161a` | 中性安全卡底面（无琥珀铺底） |
| `--sec-code-bg` | `#f5f5f7` | `#0f0f12` | 待审命令代码块与 `#id` 徽章底 |
| `--sec-option-bg` / `--sec-option-hover` | `#f4f4f6` / `#ebebef` | `#1e1e23` / `#26262c` | 选项槽位与悬停底 |
| `--sec-border` | `#e2e2e6` | `#2c2c33` | `1px` 中性卡框 |
| `--sec-fg` / `--sec-muted` | `#0f1012` / `#56585f` | `#ededef` / `#9c9ea6` | 审批主次文字 |
| `--sec-dot-amber` / `--sec-warning` | `#d97706` / `#934700` | `#f59e0b` / `#f2b450` | 仅 `7px` 标题微点与警告文字 |
| `--sec-danger` | `#c81e1e` | `#ff7b7b` | 危险拒绝态 |
| `--sec-primary-bg` / `--sec-primary-fg` | `#17171a` / `#fafafa` | `#ededef` / `#141416` | 主审批「允许」按钮 |
| `--sec-shadow` | `0 1px 2px rgba(0,0,0,0.04), 0 6px 18px -8px rgba(0,0,0,0.08)` | `inset 0 1px 0 rgba(255,255,255,0.05), 0 8px 24px -10px rgba(0,0,0,0.6)` | 极轻浮雕层级 |

### 3.3 局部作用域扩展 Token

- **输入器（`features/session/components/composer/composer.css`）**：
  - `--composer-steer`：Light `color-mix(in srgb, var(--running) 82%, var(--foreground))` / Dark `var(--running)`；`--composer-steer-fg`：Light `var(--primary-foreground)` / Dark `var(--background)`。
  - `--composer-token-bg` / `--composer-token-border`：`color-mix(in srgb, var(--foreground) 7% / 12%, transparent)`（全部行内原子芯片统一中性微底）。
- **对话流用户消息芯片（`features/session/components/transcript/transcript-tokens.css`）**：
  - `--transcript-token-bg`：Light `color-mix(in srgb, var(--background) 82%, var(--card))` / Dark `color-mix(in srgb, var(--background) 68%, var(--card))`，统一作用于 `bot / file / chat / cmd / skill / image` 6 类芯片。
- **终端 xterm.js（`src/index.css` `--term-*` + `workspace-panel/model/pty-theme.ts`）**：
  - `--term-bg` 与 `--card` 一致（Light `#fafafa` / Dark `#17171a`），`--term-fg`（`#0f1012` / `#ededef`），`--term-selection`（`#d8d8e0` / `#34343d`），16 色 ANSI 完整映射，搜索高亮 `--term-match-bg`（`#fde68a` / `#52411c`）、`--term-match-active-bg`（`#f59e0b` / `#b45309`）。
- **外观预览卡（`features/settings/components/theme-preview.css`）**：`.theme-preview-light` 与 `.theme-preview-dark` 独立锁定预览线框卡变量，外层切换 `.dark` 时浅卡保持浅色、深卡保持深色。

### 3.4 排版阶梯、字体栈与等宽数字

- **系统字体栈**（不加载 Web Font，无字体闪烁）：
  - `--font-sans`：`-apple-system, BlinkMacSystemFont, 'SF Pro Text', 'PingFang SC', 'Hiragino Sans GB', 'Inter', system-ui, sans-serif`
  - `--font-mono`：`ui-monospace, 'SF Mono', 'JetBrains Mono', Menlo, Consolas, monospace`
- **根字号与缩放**：`html { font-size: 14px; }`，`--spacing: calc(4rem / 14)`（默认 `14px` 下 `1` Tailwind 间距单位精确等于 `4px`）。桌面端支持 `12–18px` 步进缩放（`⌘=` / `⌘-` / `⌘0`），界面字号与间距等比联动。
- **全局等宽数字**：`body` 全局声明 `font-variant-numeric: tabular-nums` + `antialiased`，确保未读数、时间、`#编号`、进度环比例、终端退出码与搜索命中计数在刷新时不抖动。
- **字号阶梯**（默认 `14px` 基准）：

| Token | 实际字号 / 行高 | 典型用途 |
| :--- | :--- | :--- |
| `text-2xs` | `11px / 16px` | 底部 `StatusBar`、时间、未读数、徽标、分组小标题 |
| `text-xs` | `12px / 18px` | 工具行、`TabBar`、元数据表、审批副文案、代码视图 |
| `text-sm` | `13px / 20px` | 侧栏 `BotRow` 标题、菜单项、`WorkItemRow`、设置正文 |
| `text-base` | `14px / 22px` | Assistant 回答正文、用户消息正文、Composer 输入框 |
| `text-lg` | `16px / 24px` | 设置分区标题、弹窗标题 |
| `text-xl` | `18px / 26px` | 连接页主标题 |

### 3.5 圆角、阴影与滚动条策略

- **圆角阶梯**（`--radius: 8px`）：`--radius-xs: 5px`（微标/键帽）、`--radius-sm: 6px`（按钮/Tab/会话行/芯片）、`--radius-md: 8px`（`BotAvatar md`/工作项行/补全浮层）、`--radius-lg: 10px`（`BotAvatar lg`/审批卡/命令面板/设置卡）、`--radius-xl: 12px`（Composer 容器/用户气泡）。嵌套圆角遵循同心原则（内圆角 ≈ 外圆角 − 内边距）。
- **克制阴影策略**：常驻面板（侧栏、右栏、Composer 静止态、补全弹层、权限/模型/回复 Popover）均为 `shadow-none`，依靠 `1px` `--border` 与中性明度差区分层次；阴影仅用于悬浮层：
  - `--shadow-sm`：Light `0 1px 2px rgb(0 0 0 / 0.05)` / Dark `0 1px 2px rgb(0 0 0 / 0.35)`
  - `--shadow-md`：Light `0 6px 20px -4px rgb(0 0 0 / 0.1), 0 0 0 1px color-mix(in srgb, var(--foreground) 4%, transparent)` / Dark `0 8px 24px -4px rgb(0 0 0 / 0.48), inset 0 1px 0 color-mix(in srgb, var(--foreground) 6%, transparent)`
  - `--shadow-lg`：弹窗、Lightbox、高优先级浮层
- **克制滚动条**：全局 `* { scrollbar-width: thin; scrollbar-color: color-mix(in srgb, var(--foreground) 18%, transparent) transparent; }`，保留系统原生滚动物理。

### 3.6 动效曲线、高频微交互与减动效降级

全站动效曲线、时长与物理幅度 Token 统一收敛在 `client/packages/app/src/index.css`（禁在业务组件手写散落 `cubic-bezier(...)`、禁对任何 UI 退场使用 `ease-in`、禁从 `scale(0)` 弹出、禁引入第三方动画库）。

| 动效场景 | 精确曲线、时长与物理规则 | 落地位置 |
| :--- | :--- | :--- |
| 全局主力曲线 `--ease-out` | `cubic-bezier(0.23, 1, 0.32, 1)`，用于浮层入退场、按压阻尼、折叠与跨态桥接 | `index.css` |
| Radix 锚定型浮层（Popover / Select / DropdownMenu / ContextMenu） | 绑定 `--radix-*-transform-origin` 执行 `scale(0.96 → 1)`；入场 `150ms var(--ease-out)`、退场 `110ms var(--ease-out)`（严禁 `ease-in` 与无原点 `slide-in-from-bottom-1`） | `Popover.tsx`、`Select.tsx`、`DropdownMenu.tsx`、`ContextMenu.tsx` |
| 居中模态框（Dialog） | 保持 `origin-center`；入场 `160ms var(--ease-out)` `scale(0.97 → 1)`、退场 `120ms var(--ease-out)` `scale(1 → 0.98)`（严禁 `ease-in`） | `Dialog.tsx` |
| 顶栏工具条温热 Tooltip | 根 `TooltipProvider` 配置 `delayDuration={280}` + `skipDelayDuration={350}`；首次淡入 `125ms var(--ease-out)` `scale(0.97 → 1)`，相邻连续扫过 `instant-open` 严格 `0ms`，退场 `90ms var(--ease-out)` | `AppProvider.tsx`、`Tooltip.tsx` |
| Split 分屏分隔条拖拽 vs 双击复位（Owner 裁决 ①） | 拖拽调宽严格 **`0ms`（`transition: none`）** 零延迟贴手；双击复位 50/50 保留 `220ms var(--ease-drawer)` 平滑过渡，结束自动回落 `transition: none` | `BotSpaceWorkspace.tsx`、`AppShell.tsx`、`ResizeHandle.tsx` |
| 抽屉 / Sheet / 侧栏展开收起（Owner 裁决 ①） | 保留 **`500ms ease-in-out`** 从容柔和过渡，并配合内部定宽防文字重排壳（绝不改短或叠加侧滑位移）；拖拽调宽期间立即切 `transition-none` | `MissionControlPage.tsx`、`Sheet.tsx`、`AppShell.tsx` |
| Bot Spaces 顶栏标签切换（Owner 裁决 ②） | **`220ms ease-in-out`**（含 `background-color`、`color` 与激活态轻盈上浮 `transform: translateY(-1px)`）；拖拽排序中切 `transition-none` | `SpaceTabBar.tsx`、`TabBar.tsx`、`WorkspaceTabBar.tsx` |
| 列表行选中态切换（Owner 裁决 ②） | **`180ms ease`**（`background-color`、`border-color`、`color` 柔和渐变），用于 Mission Control `WorkItemRow`、Composer `@`/`/` 补全列表及侧栏 `BotRow`/`SessionRow` | `WorkItemRow.tsx`、`ComposerSuggestPopover.tsx`、`BotRow.tsx`、`SessionRow.tsx` |
| `⌘K` 命令面板 | **严格 `0ms` 瞬开瞬关**（无开闭过渡 + `rAF` 延迟挂载列表 + `flushSync` 防丢键） | `CommandPaletteDialog.tsx` |
| 按钮与胶囊触觉按压 | 标准按钮/图标钮 `120ms var(--ease-out)` + `:active scale(0.97)`；较宽触发器/产物/引用胶囊 `:active scale(0.98)` | `Button.tsx`、`Select.tsx`、`composer.css`、`DeliverablePillsBar.tsx`、`AssistantRefChip.tsx` |
| 审批双胶囊与 `NeedsYou` 跨态桥接 | `.ello-enter-morph`：`160ms var(--ease-out)` + `blur(2px) → 0` 跨态过渡（返回 `idle` 为 `120ms`），严格保持中性安全面（禁 >20px 琥珀底色） | `index.css`、`ItemDetailView.tsx`、`NeedsYouInlinePrompt.tsx`、`ApprovalCallCard.tsx` |
| 折叠区与产物/附件落位 | `CollapsibleRegion` 统一 CSS Grid `0fr → 1fr`（开 `200ms` / 关 `150ms var(--ease-out)` + `inert`）；新产物/附件/排队条使用 `.ello-enter-chip`（`160ms var(--ease-out)` 从 `scale(0.96)` 落位）；进度条使用 GPU `transform: scaleX()` | `CollapsibleRegion.tsx`、`BotFolderRow.tsx`、`Sidebar.tsx`、`SettingsParts.tsx`、`DeliverablePillsBar.tsx`、`Attachments.tsx`、`ComposerQueueBar.tsx` |
| 精细指针悬停门控 | 使用 `@custom-variant pointer-hover (@media (hover: hover) and (pointer: fine))` 保护悬停态，避免触控伪悬停 | `index.css` |
| 流式 Markdown / 呼吸点 / 盲文运行帧 | `.ello-markdown-streaming > *` `opacity 300ms var(--ease-out)`；呼吸点 `breathe 2.2s ease-in-out infinite`；盲文 10 帧 `95ms`（`font-mono`） | `index.css`、`StatusDot.tsx`、`BotMultiSelectBar.tsx` |
| `prefers-reduced-motion: reduce` | 全部 `transition-duration: 0s !important`（**严禁 `0.01ms`**，避免 Radix Select 锁滚水平抖动）与 `animation-duration: 0s !important`；盲文静止为 `'⠋'`；终端光标停止闪烁 | `index.css`、`Select.test.tsx`、`BotMultiSelectBar.tsx`、`PtyTerminalPane.tsx` |

---

## 4. 核心界面与组件交互规范

### 4.1 全局框架、状态微件与导航

> **模块导语**：这一层搭起了 Ello 的“外框”——最左侧 `40px` 一级导航栏、顶栏、底栏与基础状态点。打开应用直接恢复上次活跃会话，不堆欢迎页和弹窗，窗口拉宽拉窄时自动收起或展开侧栏。

| 模块 | 权威源码路径 | 核心规格与约束 |
| :--- | :--- | :--- |
| **中性 Token 与安全面** | `src/index.css`、`components/theme/ThemeEffect.tsx`、`public/theme-boot.js` | 全中性双主题 Token、`.security-surface` 宿主隔离、无彩色 Accent 预设 |
| **基础交互原语** | `components/ui/{button,popover,tooltip,dialog,switch,kbd,select}/` | 统一 Radix UI 原语（禁用原生 checkbox/select）；`Button` 按压 `scale-[0.97]`；`Popover`/`Select` 原点缩放入场；`Tooltip` 组件默认 `280ms`（`AppProvider` 当前显式配置为 `400ms`）+ `instant-open` |
| **状态点与三层未读** | `components/status/{StatusDot,AvatarStatusOverlay,UnreadIndicator,BotItemStatusIcon,Breathing}.tsx` | 未读按优先级分三层：`Needs you`（琥珀微签/点）> 未静音未读（中性高对比纯数字，无红点）> 静音/免打扰未读（淡灰 + `BellOff`）。小头像 `xs/sm` 不叠角标改行内 `6px` 点；`md/lg` 叠 `8px/10px` 径向镂空角标；`BotItemStatusIcon` 为 `10×10px` 6 态几何 SVG |
| **Bot 头像与选择器** | `components/bot-avatar/{BotAvatar,BotAvatarPicker,avatar-presets}.ts` | 9 枚静态打包 `192×192` 扁平角色 PNG，四档尺寸 `xs(18px)`/`sm(22px)`/`md(32px)`/`lg(48px)`，内置细内描边防暗底融边；`BotAvatarPicker` 支持 `3×3` 网格、本地上传（`<= 2MB`）与重置 |
| **`40px` 左侧应用栏** | `components/layouts/AppRail.tsx` | 固定宽 `40px`（`bg-sidebar`），5 项纵向 `toolbar` 支持方向键切换：`Bots`、`Tasks`（挂 `6px` 琥珀待拍板点，受 DND 穿透门控，Tooltip 上限 `99+`）、`Automations`、`Connectors`、`More`；底端圆形账户菜单含主题/语言/设置 |
| **`36px` 顶栏与 `TabBar`** | `components/layouts/{AppShell,PageHeader,TabBar,ResizeHandle,layout-math,use-mac-traffic-lights}.ts` | 全站顶栏严格 `36px`（`h-9`）齐平（非 Bots 路由经 `PageHeader` Portal 挂载防叠高）；Bots 切路由用 `w-0 inert` 保活；`ResizeHandle` 占 `1px` 配 `15px` 隐形热区，双击还原默认或 50/50 分屏；`TabBar` 支持滚轮横滑、中键关闭与窗口拖拽区 |
| **`24px` 底部状态栏** | `features/connection/components/ShellStatus.tsx` | 固定高 `24px`（`bg-sidebar`，`tabular-nums`），左侧配额微条点击弹 `UsageDialog`，右侧展示连接状态、运行计数与免打扰（DND）快捷开关（`30m / 1h / 次日 09:00`），`⌘B` 收起侧栏时始终可见 |
| **首屏起始画布** | `features/home/components/HomeView.tsx` | 冷启动一次性恢复上次活跃会话；`/new` 显式新建仅展示居中目标 Bot 选择 + `Composer`，无项目冷启动时在下方展示单行绑定本地仓库引导条 |

**`AppShell` 4 档响应式断点**（运行时按窗口宽度无损夹紧，不覆盖用户保存的偏好宽度）：

| 断点档位 | 窗口宽度 | 布局行为与宽度约束 |
| :--- | :--- | :--- |
| **`narrow`** | `< 768px` | 左右侧栏均转为互斥抽屉（`Sheet`），主对话区占满视口 |
| **`compact`** | `768–1023px` | 左侧栏与右侧工作台互斥展开，避免挤压主对话区 |
| **`medium`** | `1024–1279px` | 四栏可共存，优先保障主对话区 `>= 360px` |
| **`wide`** | `>= 1280px` | 左栏 `200–360px`（默认 `252px`）、右栏 `320–760px`（默认 `440px`）、主对话区 `>= 380px` |

### 4.2 Bot 优先左侧栏、单层文件夹分类与命令面板

> **模块导语**：左侧栏直接围绕“你要找哪个 Bot 干活”组织，提供单层 `BotFolderRow` 文件夹分类（新建、重命名、拖拽归类、安全解散撤销），把项目目录和仓库管理收进设置与命令面板；想快速跳会话、切工作区或搜指令，随时按 `⌘K` 零延迟直达。

- **纯 Bot-First 左侧栏（`features/sessions/components/Sidebar.tsx`）**：
  - 上方为 `h-7` `⌘K` 检索条，下方为 `Bots` 分区头（行内轻搜同时匹配 Bot / 文件夹 / 会话、排序与过滤 `Recent / Activity / Manual` + `onlyUnread / showArchived / hidePausedBots`、以及 `+` 整合下拉菜单：合并 `新建 Bot` 与 `新建文件夹`）。
  - 独立 `Pinned` 置顶区（`pinnedSet` 去重，下方 `1px` 分隔线）：置顶 Bot 仅在顶部置顶区单份展示，数据库保留原 `folder_id` 以便取消置顶自动归回原文件夹；拖入或移入文件夹时自动解除置顶；若某文件夹所有成员均处于置顶态，展开时显示单行轻量提示 `已置顶` / `Pinned above`。
- **单层 Bot 文件夹分类（`BotFolderRow.tsx`、`SidebarFolderOverlays.tsx`）**：
  - 文件夹行高 `30px`，与下方未分组 Bot 之间无横线分割，旋转箭头中心与顶层 `BotRow` 箭头中心及展开态 `1px` 纵向引导线严格落于 `10.0px`（`0.0px` 共轴，容器 `ml-[9.5px] border-l border-border pl-[6px]`）。
  - 展收使用 CSS Grid `0fr -> 1fr`（`200ms var(--ease-out)`）；折叠态右端按需呈现运行呼吸点（`6px --running`）+ 琥珀 `Needs you` 计数（`7px --warning-dot`）或紧凑未读徽标/成员计数，展开后自动隐藏；悬停或聚焦原位展示 `+`（在此新建 Bot）与 `⋯`（4 项菜单：重命名 / 在此新建 Bot / 全部标记已读 / 解散文件夹）。
  - 零弹窗原地新建与重命名（顶栏 `+ → 新建文件夹`、双击文件夹名或右键 `重命名` 均原地聚焦全选输入框，`Enter` 保存、`Esc` 取消）；全排序模式下支持原生 Pointer Events 跟手拖入/拖出、折叠态悬停 `500ms` 自动展开与文件夹重排，并辅以 `BotRow` 右键 `移至文件夹 ▸` 单行子菜单（含 `✓` 标记、`移出文件夹` 与 `+ 新建文件夹并移入`）。
  - 安全解散文件夹：立即释放全部成员 Bot 回未分组区（服务端 `ON DELETE SET NULL`，0 Bot 被删），同时弹出 `4800ms` 底部撤销 Toast（悬停或窗口失焦暂停倒计时，点击 `撤销` 完整复原文件夹与成员）。
- **Bot 行、显式 `Home` 行与侧边会话（`BotRow.tsx`、`SessionRow.tsx`）**：
  - 顶层 `BotRow` 高 `44px`（`32px` 头像），文件夹内 `BotRow` 紧凑为 `38px`（`26px` 头像）。Hover/Focus 原位切换为 `+`（一键新建 Side Chat）与 `⋯`（含 `移至文件夹 ▸` 与 `Start Fresh Home Chat`，运行中遇 `409 HOME_SESSION_BUSY` 弹 `ResetHomeChatDialog` 支持原子停 Run 归档）。
  - 展开 Bot 后首行为显式 `Home` 会话行，其下为 Side Chats（`h-6` `24px`，默认显示 5 条，超出折为 `Show N older`；置顶、当前激活、运行中与 `waiting_for_user` 永久免折叠）。全站 `waiting_for_user` 统一映射为暖琥珀 `needs_you`。
- **`0ms` 瞬开全局命令面板 `⌘K`（`features/home/components/CommandPaletteDialog.tsx`）**：
  - 独立 `createPortal` 表面（`w-[min(600px,calc(100vw-32px))] top-[14vh] rounded-[10px]`），无开闭动画；开启/关闭对称调用 `pushNativeBrowserOcclusion()` / `popNativeBrowserOcclusion()` 避让桌面端原生浏览器视图。
  - 首帧延迟一帧 `rAF` 挂载长列表，首帧按键经 `flushSync` 同步落盘，不丢键；`onMouseMove` 坐标差分防止鼠标静置抢焦点。
  - 空输入键入 `@` 自动转为可删 `Bots` 过滤芯片（选中 Bot 触发远程 `GET /v1/sessions` `include_archived=true&include_home=true` 全量检索）；5 组固定顺序：`Needs you → Bots → Sessions → Workspaces（含 Add project / Create worktree）→ Commands`；前 9 项支持 `⌘1–9` 直跳，底部 `32px` 双区提示条。

### 4.3 对话流与多模态输入器

> **模块导语**：中间主区是每天停留最久的地方——富文本输入器支持 `@` 提及 Bot/文件、`/` 调 Skill、粘贴图片并随时在运行中插话或排队；回答正文平铺展开，工具执行和跨 Bot 委派都安静收进次级折叠行。

- **核心富文本输入器 `Composer`（`features/session/components/composer/`）**：
  - **工具栏布局**：单聊工具栏为 `+ / ModelPicker | ContextRing / Permission / Send`，紧凑一致，无冗余弹窗。
  - **编辑器与焦点纪律**：Tiptap/ProseMirror 内核（`min-height: 1.6lh`，`max-height: min(14lh, 40vh)`），恒定 `1px` 边框，仅键盘落焦（`data-focus-modality='keyboard'`）显 `1px` `--ring`，鼠标点击不闪烁边框。全部行内原子芯片统一 `h-[22px]` 中性微底。
  - **队列召回与图片无损保留**：运行中入队提交保护附件 ObjectURL 不被提前回收；`⌥↑` 或点击编辑按钮召回队列项时完整恢复文本、行内芯片与图片附件；`⇧⌘↩` 即时发射队首。运行中 `Stop` 按钮内置 `280ms` 跃迁保护窗与 `event.detail > 1` 防双击误停。
  - **图片粘贴与光标内联 `Image #n`**：粘贴/拖拽/上传图片时顶部呈现 `56×56px` 缩略图（左下 `#N`、右上 `×`，点击打开 Lightbox），并在光标处插入原子 `image_ref` 芯片；`Image #1..#N` 由 `buildLiveImageIndexMap` 实时派生不污染 Undo 栈；删图进 30 条 LRU 支持 `⌘Z` 恢复；失效图呈虚线芯片并在发送前拦截定位重绑。
  - **双触发器 `@` / `/` 全宽补全**：`/` 禁止含 `/`（避免路径 `/Users/foo` 误弹），文档首展示 `Commands + Skills`，句中仅展示 `Skills`；`@` 展示 `Bots + Files` 并支持 `→` 二级钻取该 Bot 会话；零匹配时静默返回 `null` 不弹空框。浮层全宽贴合输入器（`-inset-x-px w-[calc(100%+2px)] shadow-none`），按剩余高度自动上下翻转。
  - **工具栏浮层**：
    - `ModelPickerPopover`（`w-[276px]`）：仅列当前 Bot 所属 Harness 模型，悬浮/`→` 展开 `w-[192px]` 思考强度二级菜单（`150ms` 桥接防误关，空间不足依次回退 `right → left → inline`），按模型隔离思考强度，开关维护 `nativeBrowserOccludedCount`。
    - `PermissionPopover`（`size-7`）：固定四级 `ask → accept_edits → smart_auto → full_access`（仅 `full_access` 启微琥珀警示）。
    - `ContextPopover`（`size-7` `16px` 进度环）：`<90%` 灰、`90–94%` 琥珀、`>=95%` 红；Hover `150ms` 预览 `w-[288px]` 7 项精确整型明细 + `Compact`。
  - **窄容器 `@container` 响应式收敛**：`<=520px` 收窄内边距；`<=400px` 隐藏项目名、快捷键提示与底栏 Stop 文字；`<=360px` 紧缩工具栏间距；`<=340px` 隐藏思考强度字样。
  - **发送键模式**：`Enter` 模式（`Enter` 发送、`⌘Enter` 运行中反转 Steer↔Queue）；`⌘Enter` 模式（`⌘Enter` 发送、`Enter` 换行、`⌥⌘Enter` 运行中反转 Steer↔Queue）。
- **对话流、安全回退与过程折叠（`Transcript` / `ProcessTrace`）**：
  - `UserMessage`：右对齐 `max-w-[min(82%,560px)] rounded-[12px] bg-muted border-border`，超 `12` 行默认折叠；Hover 操作条含 `Copy`、`Rewind`（原生不支持自动隐藏；弹窗默认聚焦 `Cancel`；支持原子恢复横幅 `RewindRestoreBanner`）与 `Edit & Fork`（始终可用，非原生引擎自动降级并提示）；同源多分支底部挂 `h-5` `< 1 / 2 >` 分支切换胶囊。
  - `Assistant` 与 `ProcessTrace`：`Streamdown` 同实例流式渲染 + `@starting-style 300ms` 柔和淡入，代码块强制 `overflow-x-auto whitespace-pre` 不切碎单词；`AssistantItemRefChip`（`h-[20px]` 带 `BotItemStatusIcon` + `#N`）联动右栏 `ItemDetail`。`ProcessTrace` 无框三级渐进展开（单行竖线摘要 → 同类 `>=2` 归并 → `h-6` 无框工具行），任何过程降噪档位下报错与审批永不隐藏。
- **无框委派流（`features/session/components/transcript/DelegationCard.tsx`）**：
  - 整行无外框融入对话流（Incoming `min-h-[30px]` `[18px 头像] <sender> <summary>`；Outgoing `min-h-[28px]` `Send + Asked / Handed to + <target> · <summary>`），纯 Bot 名无 `@` 前缀。
  - 兄弟层定位实现零嵌套按钮（点 Bot 名直跳来源/子会话，点行其余区域展开无框抽屉）；抽屉正文设 `[overflow-wrap:anywhere] break-words` 保障 `360px` 窄屏不破版，超 `110` 字或 `4` 行渐隐折叠，子执行数以扁平纯文本呈现。
- **决策分流与安全审批（`features/approvals/components/NeedsYouInlinePrompt.tsx`、`features/approvals/components/ApprovalCallCard.tsx`）**：
  - `approval.kind === 'choice'` 统一收口为对话流单行 **`NeedsYouInlinePrompt`**：待决态 `[Needs you]`（`h-[20px]` 暖琥珀微标）+ 单行截断标题 + 中性 `Open` 钮（定位右栏 `ItemDetail`）；已答复态永久内联收敛为 `✓ 已答复 · <标题> → <答案>` + `View`。
  - 高危执行审批（`cmd` / `browser_write` / `computer_foreground`）就地渲染 `.security-surface` 中性卡（纯白/深灰底 + `7px` 琥珀标题微点 + `ActionDetail` + `AnswerButtons` 携带 `expected_revision` / `expected_args_hash` / 稳定 `Idempotency-Key`）；审批完成后永久收敛为单行可展开无框记录。

### 4.4 右侧上下文工作台

> **模块导语**：右侧面板把写代码时的辅助工具都聚在一起——固定 `Home` 页看 Bot 状态和工作项，旁边可以按需开代码浏览、内置浏览器、真终端、PR、Soul、产物文档或 `btw` 旁路线程，不必切出应用。

- **`36px` 可拖拽顶部标签栏与容器（`WorkspacePanel.tsx`、`WorkspaceTabBar.tsx`、`NewTabLauncher.tsx`）**：
  - 左端固定 `Home` Tab（`data-tab-id="info"`，不可关闭/不可拖拽，`homeNeedsCount > 0` 显示中性计数徽标）+ `1px` 分隔线 + 动态 Tab 轨（`min-w-[76px] max-w-[164px]`）+ 窄宽自动溢出 `⋯ +N` + 右端 3 枚 `size-7` 按钮（`+` / 最大化 `⇧⌘M` / 收起 `⌘\`）。
  - **7 种动态 `PanelTabKind`**：`'code' | 'browser' | 'terminal' | 'pr' | 'soul' | 'fork' | 'artifacts'`。
  - 原生 Pointer Events 拖拽重排（`DRAG_THRESHOLD_PX = 5`，`2px` 垂直落点线）+ 全键盘重排（`Space` 抓取 → `←/→` 移动 → `Enter/Space` 落位、`Esc` 回滚）+ 中键关闭；关闭含活跃进程的终端 Tab 弹确认对话框（默认聚焦 `Cancel`）。
- **文件浏览器与代码视图（`features/code-review/components/{CodeBrowserPanel,CodeTreeDrawer,CodeCommentCard}.tsx`）**：
  - 未绑定 Worktree 时展示空态与“绑定工作目录”按钮，不错误显示其他仓库。
  - `32px` 单行路径面包屑栏；代码视口超过 `500` 行启用虚拟滚动（行高 `20px`），动态 `ch` 行号槽 + `4px` 绿槽修改标记；支持拖拽/`Shift+点选` 多行批注（`C`）与引用（`⌘L`）直接注入输入器。
  - `CodeTreeDrawer`：宽屏右侧 `220px` 停靠、`<460px` 自动转顶部覆盖层；支持 `Files | Search`（全文检索）与 `24px` 文件行，行尾单字母 `M / A / D` 微标不染整行底色。代码变更与审查统一收口在文件浏览器、PR 面板与对话内 `DiffView` 中，不单独设 Diff 标签页。
- **内置浏览器（`BrowserTab.tsx`、`BrowserToolbar.tsx`、`BrowserViewportStage.tsx`、`BrowserHandoffBanner.tsx`）**：
  - 单行 `36px` 工具栏：左 `Back / Forward / Reload(Stop)`，中 `28px` 地址栏（失焦/回车校验），右严格 3 枚高频钮（Inspect 元素批注 / Screenshot 截图入草稿 / `⋯` 更多菜单含新子 Tab、外部打开、Detach DevTools）；多于 1 个子 Tab 时上方展开 `28px` 子 Tab 条，统一 `browser_tab_id`（`btab_*`）。
  - **原子人工接管**：`POST /v1/browser/tabs/{id}/handoff/takeover` 与 `/resume` 强制携带 `expected_control_epoch` + `Idempotency-Key`，遇 `409` 自动刷新同步。
  - **双保险原生 `WebContentsView` 遮挡避让**：显式引用计数（`pushNativeBrowserOcclusion()` / `popNativeBrowserOcclusion()`）+ DOM `MutationObserver` 自动探测浮层（白名单排除 Tooltip 与 `[data-ello-allow-native-browser="true"]`），确保模态框与下拉菜单永不被原生视图遮挡。
- **内置终端（`TerminalTab.tsx`、`PtyTerminalPane.tsx`、`TerminalSearchBar.tsx`、`TerminalExitBanner.tsx`）**：
  - 无内层嵌套 Tab、无底部命令输入框、无常驻连接胶囊；新终端统一经外层 `WorkspaceTabBar` `+` 或 `⌘J` 打开。
  - 单 Tab 支持 `1–4` 分屏（`⌘D` 左右 / `⇧⌘D` 上下），直连真实 `zsh` PTY（`POST /v1/worktrees/{wid}/terminals` + WS），集成 `@xterm/xterm` + `FitAddon` + `SearchAddon` + `WebLinksAddon` + 文件路径行号直跳 `CodeBrowserPanel`。
  - `⌘F` 唤出右上角 `30px` 轻浮查找条（`Aa` / `.*` / `tabular-nums` 命中计数 / 上下跳转）；实时同步 `Settings → Terminal` 配置与 Light/Dark `--term-*` 主题；退出或断连仅在底部渲染 `TerminalExitBanner` 重启条。
- **Bot 详情、设置、无框工作项列表、`Soul`、`Artifacts` 与 `btw` 旁路线程**：
  - `BotInfoPanel` 顶栏：`32px` 头像 + 纯名（无 `@`）+ 单行状态摘要 + 3 枚 `28px` 幽灵钮（Filter / Settings 原地钻取 / More）。
  - `BotSettingsView` + `BotInfoDrills`：`38px` 面包屑原位钻取（`Esc`/`⌘[` 逐层回退），由 **1 张顶部单行身份卡**（头像 / 纯名 / 分享）+ **下方 6 组设置卡**（Agent / Project / Schedule / Soul & Memory / Access / Notifications）+ 无框红字删除入口组成。
  - `ItemsPanel`：无边框 4 分组（`Needs you → In progress → Waiting → Closed`，`Closed` 默认 5 条折叠），单行 `30px`（`BotItemStatusIcon` + `#编号` + 标题 + 进度微签/未读点/极短相对时间，Hover 展示 `✓ Done` / `× Cancel` 携带 `expected_revision`），底部附极简 `Automations` 行。
  - `SoulCard`（`Read / Edit` + `⌘S` + `expected_etag`）、`ArtifactsPanel`（`36px` 顶栏 + 可折叠 `TOC` + `72ch` 正文）、`ForkThreadTab`（`btw` 旁路对话支持 `Add to chat` 与 `Promote` 转正）。

### 4.5 双端共享工作项详情（`ItemDetailView`）

> **模块导语**：不管是在单聊右栏点开工作项，还是在全局 Mission Control 里点开抽屉，看到的都是同一套 `ItemDetailView`：上面看状态、负责人和上下游协作链，中间看审批与活动记录，底部直接回复 Bot 提问。

源码：`features/workspace-panel/components/ItemDetailView.tsx`、`item-detail-helpers.ts`、`items-helpers.ts`。一套组件经 `mode?: 'panel' | 'drawer'` 共享于单会话右栏（`panel`）与 Mission Control 右侧推挤抽屉（`drawer`）：

1. **顶栏净空策略**：
   - `drawer` 模式：省略顶部 `34px` 返回栏，关闭按钮 `×`（`size-6`）直接与 `14.5px` 标题首行右端顶对齐，节省垂直空间。
   - `panel` 模式：顶部保留 `34px` `← Home` 返回条，无 `×`，切换工作项时自动归焦 `rootRef`。
2. **6 态几何图标状态菜单**：
   - 严格 6 态（`MVP_STATUS_MENU_ITEMS`）：`Planned`（虚线空心圆）、`In progress`（琥珀右半实心圆）、`Waiting…`（中性下半实心圆）、`Needs you`（琥珀实心圆）、`Done`（绿浅底对勾圆）、`Canceled`（灰斜线圆）。`pending_inbox_count > 0` 时图标强制呈现 `needs_you`。
   - 状态变更调用 `patchWorkItem(id, { status, expected_revision: item.revision })`；遇 `409 / REVISION_CONFLICT` 呈现内联 `role="alert"` 冲突提示并自动 `getWorkItem` 刷新最新修订号。
3. **四元组元数据表（`<dl>` `grid-cols-[76px_minmax(0,1fr)]`）**：
   - 按固定顺序呈现（空字段自动省略）：① `Assignee`（`18px` 头像 + 纯名）→ ② `Chat`（可点击直跳绑定会话，自动写入 `pendingItemDetailId`）→ ③ `Parent`（`BotItemStatusIcon` + `#编号` + 父标题 + `ArrowUpRight`，点击切换至父项详情）→ ④ `Done means`（纯文本验收标准）。
4. **上下游协作链（`honest-relay-strip`）**：
   - 仅在存在跨 Bot 上游交接或真实下游子项时展示，单 Bot 自建且无下游时自动隐藏。
   - 点击节点只做聚焦跳转，绝不修改状态：点击上游节点在 `drawer` 模式下原地切换父项详情，在 `panel` 模式下同 Bot 原地切换、跨 Bot 则设置 `pendingItemDetailId` 并跳转上游会话；`drawer` 下游直接呈现可点击子项胶囊原地聚焦，`panel` 下游呈现虚线只读规划节点。
5. **双端 `Sub-items` 边界与只读 `Checklist`**：
   - `Sub-items / 委派子项`：`drawer` 模式下子项为纯导航按钮（无状态切换、无内联新增框）；`panel` 模式下允许勾选切换（携带 `expected_revision`）与快速新增子步骤。
   - `Checklist`（`readonly-checklist-card`）：从 `description` 自动解析 Markdown `- [x]` / `- [ ]` 步骤（0 条时隐藏），渲染 `14px` `MicroProgressRing` + `{done}/{total}` 与纯只读 `<div>` 行（`cursor-default select-text`，不可点击改状态）。
6. **审批投影、中性 `Activity` 卡片与吸底 `Replying to` 回复条**：
   - 挂起审批以 `.security-surface` 卡片置顶呈现（`drawer` 模式支持 `Allow → 仅此次 / 本会话允许` 与 `Deny → 确认拒绝 / 附原因拒绝` 内联展开）。
   - `Activity` 包含 5 类中性卡片（`rounded-[11px] border-border`）：系统单行卡、普通评论卡、Bot 提问卡（`h-[18px]` `Needs you` 胶囊 + `1–9` 编号选项 + `★` 推荐标 + `Shift/Alt+Click` 预填草稿 + `N+1` `Other…` 内联输入 + `1–9` 键盘速选）、用户引用回复卡（点击滚跳高亮原评论 `1500ms`）、已答提问折叠卡。
   - 吸底回复条：存在未答提问时展示 `h-[22px]` `Replying to` 提示条（左侧 `6px` `bg-warning-dot` 暖琥珀提示点，点击滚跳原提问，右侧可 `×` 隐藏）；下方为单行自适应输入框（有草稿时首次 `Esc` 仅失焦）+ `{stepIndex} / {stepTotal}` 上下项步进器（`[` / `]`）+ `26px` 圆形发送钮。

### 4.6 全局任务分诊台（Mission Control）

> **模块导语**：当同时有多个 Bot 在后台并行干活时，Mission Control 是集中“分诊”的总控台——一眼看出哪些卡在 `Needs you` 等你拍板，按 Bot 筛选、用 `j/k` 和 `Enter` 逐条处理，不在这里填表建单。

源码：`features/mission-control/components/{MissionControlPage,MissionControlHeader,BotMultiSelectBar,WorkItemRow,WorkItemStatusGlyph,ProgressRing,MissionControlDetailPanel}.tsx` 及 `model/{work-item-helpers,work-item-queries}.ts`。

- **单层 `36px` 顶栏（`MissionControlHeader`）**：经 `PageHeader` Portal 挂载至 `AppShell` 顶栏（`h-9 = 36px`），左为 `Mission Control` + `{activeCount} missions`，中为窗口拖拽区，右为 `150ms` 防抖搜索框 + `Active | All` 分段切换。不放置 `+ New Item` 按钮。
- **`40px` 多 Bot 零横滑筛选条（`BotMultiSelectBar`）**：
  - 禁止横向滚动条（`overflow-hidden`）；左侧三态触发钮（`0` 选 `全部 Bots N` / `1` 选单头像+纯名 / `2+` 选最多 3 枚叠放头像 + `N Bots`）+ `B` 键可搜索纵向多选 Popover（`w-[292px] max-h-[360px]`，分 `活跃中` 与 `其余常驻` 两节，连续勾选保持展开）。
  - 右侧 `1px × 16px` 竖隔线后由 `ResizeObserver` 动态测量可用宽度并铺满活跃 Bot 微胶囊（`h-[26px]`，不渲染空闲 Bot，仅溢出时收敛为 `+{K} 活跃`）；运行中 Bot 显示 `95ms` 10 帧盲文单色动画（减动效下静止为 `'⠋'`）。
- **2 层 L 形父子协作树与焦点降噪（`WorkItemRow`）**：
  - 分组顺序：`Needs you → In progress → Waiting → Planned`（`scope === 'all'` 追加 `Done`）；`depth === 2` 的待拍板子项若父项不在 `Needs you`，自动投影置顶并带 `↳ {parentTitle}` 面包屑。
  - 父行 `min-h-[38px]`（`ProgressRing` `14px`，分母剔除 `cancelled`，含待拍板子项时挂 `6px` 琥珀微点）；子行 `min-h-[34px]` 左侧绘制 `1px` L 形导轨（末项 `h-[19px]` 无悬尾），行内接力 `{origin} → {owner}`（无 `@`）。
  - **抽屉打开时的聚焦降噪**：聚焦行使用 `bg-popover` + `border-border`（暗色 `border-[var(--ring)]`），非聚焦行整体降为 `opacity-[0.82]`（Hover/Focus 恢复 `1`）+ 标题 `text-muted-foreground`、仅状态图标降为 `opacity-[0.56]`，兼顾聚焦层次与 WCAG AA `>= 4.5:1` 对比度。
  - **点击规则**：点击任何父/子行仅聚焦并打开右侧 `ItemDetailView`，绝不改状态。
- **键盘分诊与 `All clear` 状态**：
  - 5 重守卫（`paneActive` → 跳过 IME/修饰键 → 跳过输入焦点 → 跳过打开浮层 → Detail 内仅放行 `Escape`）支持 `B`（Bot 多选）、`/`（搜索）、`j/k`（`↓/↑`）、`Enter`、`Esc`，以及跨界面全局 `⌘⇧U`（清空筛选急跳最紧急待拍板项）；不绑定 `C` / `e`。
  - `Needs you` 清零且仍有活跃事项时展示绿勾 `All clear` 收工条；单选空闲 Bot 0 结果提供“查看全部 Bots”与“去和 `{bot}` 对话 ↗”双入口。
  - 右侧 `w-[356px]` 同层推挤抽屉（无暗色遮罩，`280ms cubic-bezier(0.32, 0.72, 0, 1)`）直接承载 `ItemDetailView`（`mode="drawer"`）。

### 4.7 全页设置中心

> **模块导语**：所有全局偏好、工作区仓库、终端参数、执行引擎、模型列表与分级免打扰规则都在独立全页设置中心管理，左侧分组导航支持全文检索，窄屏自动折叠为顶部下拉栏。

源码：`features/settings/components/`。

- **全页设置框架（`SettingsPage.tsx`、`SettingsParts.tsx`）**：`36px` `PageHeader`（`← 返回应用`）；宽屏左 `280px` `bg-sidebar` 分两组（`WORKSPACE` 7 项、`SERVICES` 5 项），`ResizeObserver` 监测 `<960px` 自动折叠为顶部 `Select (172px) + Search` 窄条；右内容列居中 `max-w-[720px]`；`SettingsGroup` 标题置卡外、`[&:has(>div:empty)]:hidden` 空搜索自动隐藏；`CollapsibleSettingsList` 默认 `limit={5}`；捕获阶段三层 `Esc`（关浮层 → 清搜索 → 返回应用）。
- **工作区与交互设置（`WORKSPACE` 7 项）**：
  - `GeneralSection`：发送键模式（`Enter` vs `⌘Enter` 实时联动输入器）、乐观锁 `PATCH /v1/settings` 默认权限与通知开关。
  - `AppearanceSection`：3 张主题无关中性线框预览卡（Light / Dark / System，无彩色强调点）、中/EN 语言切换、桌面端 `12–18px` 基准字号步进。
  - `TerminalSection`：4 组实时同步至 xterm.js（Shell 与参数、字体/字号 `11–18px`/行高/光标样式与实时预览、交互与 macOS Option-as-Meta、渲染引擎与 `500–50,000` 滚动缓冲）。
  - `WorkspacesSection`：统一管理本地仓库与 Worktree 生命周期（增删 Worktree、嵌套子仓、设默认、安全移出确认默认聚焦 `Cancel`）。
  - `ShortcutsSection`（随 `sendKeyMode` 动态更新键帽）、`SearchSection`（Gemini Grounding / DeepSeek 联网搜索配置与连通性测试）与 `EnginesSection`（本地 Harness 引擎探测与状态检查）。
- **服务与诊断设置（`SERVICES` 5 项）**：`ModelsSection`（全局备选模型 + 引擎筛选）、`AgentsSection`（Bot 只读总览）、`NotificationsSection`（分级通知与 DND，见下）、`ConnectionSection`（端点校验/探活/Token 管理）、`StatusSection`（健康度、异常诊断与跳转修复、WAL/可观测性面板）。
- **分级通知与免打扰（DND）设置（`NotificationsSection.tsx`、`notifications-schedule.ts`、`TimePickerInput.tsx`）**：
  - **4 档预设**：`all`（P0+P1+P2）、`mentions`（P0+P1）、`p0-only`（仅 P0 紧急审批/报错）、`custom`（手动细调自动切入），统一使用 Radix Switch/Select。
  - **立即免打扰与 `P0 Needs you` 穿透**：支持手动 / `1h` / `2h` / 次日 `08:00`；`dnd.allowP0Bypass`（默认 `true`）控制免打扰期间是否保留暖琥珀紧急提示，关闭时同步将侧栏、`AppRail` `rail-tasks-dot` 与 Mission Control `mc-needs-you-dot` 降噪为中性灰。
  - **跨午夜定时免打扰**：默认 `22:00–08:00`，自定义 `TimePickerInput`（`100px` 等宽直输 + 双列时/分滚轮），校验禁止 `start === end`，自动识别 `s > e` 跨午夜时段。
  - **按群组 / 按 Bot 独立静音**：独立列表折叠管理，乐观更新缓存并支持按失败项回滚。

---

## 5. 全局与页内快捷键总表

macOS 主修饰键为 `⌘`，Windows/Linux 对应 `Ctrl`；所有快捷键在输入法组字（`isComposing`）期间自动跳过。

| 作用域 | 快捷键 | 行为 | 来源 |
| :--- | :--- | :--- | :--- |
| **全局导航** | `⌘K` | `0ms` 瞬开/关闭全局命令面板 | `keymap.ts` |
| | `⌘⇧U` | 急跳 Mission Control 并聚焦最紧急待拍板项 | `keymap.ts` |
| | `⌘B` | 展开/收起左侧 Bot 侧栏 | `keymap.ts` |
| | `⌘\` / `⌘⇧M` | 展开/收起右侧工作台 / 最大化右栏 | `keymap.ts` |
| | `⌘J` | 聚焦/新建右侧 Terminal Tab（已在终端时收起右栏） | `keymap.ts` |
| | `⌘⇧O` / `⌘N`（桌面） | 打开新建会话画布 `/new` | `keymap.ts` |
| | `⌘U` / `⌘,`（桌面）/ `⌘/` | 打开 Usage / Settings / Shortcuts | `keymap.ts` |
| | `⌘=` / `⌘-` / `⌘0`（桌面） | 根字号放大 / 缩小 / 复位 `14px` | `keymap.ts` |
| | `F6` / `⇧F6` | 在 `app-rail → sidebar → main → right-panel → status-bar` 间循环跳焦点 | `use-global-shortcuts.ts` |
| **Composer** | `Enter` / `⌘Enter` | 按 `sendKeyMode` 发送（另一键在运行中单次反转 Steer↔Queue，`⌘Enter` 模式下为 `⌥⌘Enter`） | `Composer.tsx` |
| | `⌥↑` / `⇧⌘↩` | 召回队列项（保留图片） / 即时发射队首 | `Composer.tsx` |
| **右栏工具** | `C` / `⌘L`（Files 选行） | 写入行内代码批注 / 引用选行至 Composer | `CodeBrowserPanel.tsx` |
| | `⌘D` / `⇧⌘D` / `⌘F`（Terminal） | 终端左右分屏 / 上下分屏 / 唤出悬浮查找条 | `TerminalTab.tsx` |
| **Mission Control** | `B` / `/` | 开关多 Bot 筛选 Popover / 聚焦搜索框 | `MissionControlPage.tsx` |
| | `j`/`↓`、`k`/`↑`、`Enter`、`Esc` | 上下移动焦点、打开/关闭右侧 `ItemDetail` 抽屉 | `MissionControlPage.tsx` |
| **`ItemDetailView`** | `[` / `]`、`1–9`、`Esc`/`⌘[` | 上/下一项步进、速选提问选项（`Shift+Click` 预填）、返回列表 | `ItemDetailView.tsx` |

---

## 6. 自动化视觉与工程验收门禁

任何触及 `client/` 的 UI 改动合入 `dev` 前，必须依次通过以下 3 级自动化门禁与 5 项设计走查：

### 6.1 静态工程与 Token 守门：`make client-check`

执行 `typecheck` → `eslint (--max-warnings 0)` → `vitest run` → `@ello/desktop-electron build` → `@ello/app build`，内含两条强制设计单测：

1. **`src/lib/theme/contrast.test.ts`**：对 `:root` 与 `.dark` 各自验证全套 WCAG 2.x 对比度组合（当前基线各 44 组、共 88 组）——6 类文本色 × 5 类表面色 `>= 4.5:1`、主按钮与破坏按钮前景/背景 `>= 4.5:1`、Diff 增删前后景 `>= 4.5:1`、`--input` / `--ring` 在三类表面 `>= 3:1`。
2. **`src/components/no-color-literals.test.ts`**：扫描全仓业务 `.tsx`（排除 `components/ui/**`、`*.test.tsx`、`*.stories.tsx`），出现任何 `#hex`、`rgb()`、`rgba()`、`oklch()`、`hsl()` 即直接失败。

### 6.2 全量组件双主题与无障碍巡检：`make storybook-check`

执行 `build-storybook` + `node scripts/verify-storybook.mjs`：
- 覆盖 `client/packages/app/src/` 下全部 `*.stories.tsx` 生成的所有 story（每条 story 同时在 `1280×820` 视口下以 `light` 与 `dark` 双主题渲染，6 路并发）。
- 硬性通过标准：**0 `pageerror`、0 `console.error`、0 `axe-core` 无障碍违规**（包含颜色对比度、零嵌套可交互元素、ARIA 角色与标签完整性）。

### 6.3 端到端冒烟与全栈验收门禁

- **离线 Playwright 冒烟（`./scripts/run-smoke.sh`）**：自动分配动态空闲端口对接本地假后端（`scripts/fake-backend.ts`），运行 `client/packages/app/e2e/*.spec.ts` 全部离线回归用例（覆盖 Bot 文件夹分类、Bot Space 分屏、内置浏览器、输入器、Mission Control、对话交互与工作台面板）。
- **零模型费用全栈冒烟（`./scripts/run-fullstack-smoke.sh`）**：在独立临时 `ELLO_HOME` 与动态端口启动编译版 Go `ello-server serve` + `@ello/app`，验证前后端真实契约且不消耗模型额度。
- **真机全栈 E2E（`make app-live`）**：在隔离临时 `ELLO_HOME` 启动编译版 Go 服务端（`ello-server serve`）并调用真实模型，运行 `client/packages/app/e2e/live/*.spec.ts` 全部全栈回归用例。

### 6.4 设计走查 5 项标尺

1. **中性单色与色温克制**：检查 Light & Dark 双主题无大面积橙黄铺底、无多余彩色装饰、暗色下头像与卡片无融边。
2. **几何对齐与窄宽适应性**：核验全站顶栏 `36px` 底边齐平、侧栏 `10.0px` 轴线对齐、`1px` 导轨无悬尾，以及 `320px / 360px / 460px / 768px / 960px` 窄容器无溢出或错行。
3. **文案纯净度与双语完整**：排查无强加 `@` 前缀、无冗余教学小字、无内部技术字段外泄、无空壳按钮，中/EN 双语均无裁切崩坏。
4. **五态覆盖与微交互物理**：覆盖空态、加载态、正常态、错误态（含 409 冲突）与极端数据（超长名称/长路径/99+ 溢出）；核验 `scale(0.97)` 按压、`0ms ⌘K`、同层推挤抽屉曲线、`prefers-reduced-motion` 与原生浏览器遮挡避让。
5. **键盘与无障碍闭环**：纯键盘走通 `F6` 地标切换、`⌘K`、`⌘⇧U`、`j/k/Enter/Esc`、`1–9` 速选与 `Space + ←/→` Tab 重排，确认 `:focus-visible` 清晰且焦点归位准确。
