# Ello 桌面端视觉与动效设计规范（`DESIGN.md`）

本文档是 Ello 客户端（`client/packages/app/` 与 `client/packages/desktop-electron/`）的全局视觉灰阶哲学、Light/Dark 语义 Token 真值表、5 条硬性视觉约束、Emil 动效覆盖曲线与无障碍自动化门禁的唯一权威规范。各具体业务页面的功能布局、交互状态机与跨端契约统一由 [`docs/product/01..13`](docs/README.md) 定义，本文档不再重复抄写具体业务流程。

---

## 目录

1. [设计原则与视觉灰阶哲学](#1-设计原则与视觉灰阶哲学)
2. [五条全局硬性视觉约束](#2-五条全局硬性视觉约束)
3. [核心 Design Tokens 真值表](#3-核心-design-tokens-真值表)
4. [Emil 动效覆盖曲线与减动效规范](#4-emil-动效覆盖曲线与减动效规范)
5. [业务界面与交互规范索引](#5-业务界面与交互规范索引)
6. [自动化视觉与无障碍验收门禁](#6-自动化视觉与无障碍验收门禁)

---

## 1. 设计原则与视觉灰阶哲学

1. **95% 无色相中性灰阶克制**：
   - 界面骨架严格保持在无色相中性灰阶中，不提供彩色主题强调色（Accent）预设，避免装饰色彩干扰长时编码与阅读。
   - 彩色仅用于四类高信噪比语义：**暖琥珀**（`Needs you` 待拍板微点与微标）、**静冷蓝**（运行中呼吸点、加载细线与正文链接）、**克制绿/红**（完成、破坏性操作/报错、代码 Diff 增删），以及代码语法高亮。
2. **Light & Dark 双主题同级一等公民**：
   - **默认深色主题（`dark`）**，支持切换 `light / dark / system`（持久化于 `localStorage['ello.prefs']`，首帧前由 `public/theme-boot.js` 同步写入 `.dark` 与 `color-scheme`，并同步 Electron `nativeTheme` 与主窗口首帧 `backgroundColor`，彻底杜绝启动闪白）。
   - 双主题均须独立通过 WCAG 2.x AA 对比度矩阵与 Storybook 全量巡检。暗色主题依靠表面明度阶梯（`--background #0a0a0b` < `--sidebar #141416` < `--card #17171a` < `--popover #1c1c20`）与 `1px` 细边区分层级，不依赖厚重投影。
3. **高信息密度与直入工作状态**：
   - **零首屏入场编排动画**：启动后直接恢复上次活跃 Bot 会话（0 个 Bot 时仅在画布中央放置可跳过的极简 3 步就绪卡），动效仅服务于用户触发的微交互与面板过渡。
   - **回答正文是视觉主角**：Assistant 回复无气泡、无头像、最大行宽 `max-w-[min(72ch,100%)]`，工具执行链与思考过程折入次级竖线层。
   - **内联持久状态优先于瞬态 Toast**：审批请求、提问答复、乐观锁冲突（`409`）与终端退出状态均在原位持久展示；Toast 仅用于轻量结果反馈。
4. **桌面窗口几何基线**：
   - Electron 主窗口锁定最小尺寸 `720×480`；macOS 采用 `titleBarStyle: 'hiddenInset'` 与 `trafficLightPosition: { x: 12, y: 12 }`。
   - 全站严格保持单层 **`36px`（`h-9`）顶栏**（非 Bots 全页视图通过 `PageHeader` Portal 复用顶栏中区，严禁叠出双层标题头）、左侧 **`40px` 应用导航轨（`AppRail`）**、非全屏 macOS 左上角 `76px` 红绿灯避让区以及底部 **`24px` 状态条（`ShellStatus`）**。

---

## 2. 五条全局硬性视觉约束

以下 5 条为 UI 设计与前端代码审查的一票否决项，任何新增或改版组件违反任一条均须返工：

1. **全站严禁高度 `> 20px` 的琥珀/橙黄铺底（含 `BrowserHandoffBanner`）**：
   - `src/index.css` 中的历史变量 `--sec-surface-amber` 与 `--sec-border-amber` 已永久废弃，严禁在任何组件中启用。
   - **严禁将 `--warning-surface` 或任何琥珀/黄色半透明底色铺在高度 `> 20px` 的卡片、横幅或容器上**——包括内联审批卡、提问卡以及浏览器人工接管横幅 `BrowserHandoffBanner` 在内，一律采用中性单色底面（`.security-surface`、`--card` 或 `--popover`）配微琥珀指示点，零例外。
   - 暖琥珀色（`--warning-dot` / `--warning` / `--warning-surface`）严格限制在 4 类微触点：
     1. **状态微点**：`6px`（`size-1.5`）圆点（`AppRail` 待拍板点、`StatusDot`、总控台分组点）、`7px`（`size-[7px]`）安全审批卡与人工接力条标题点、`8px / 10px` 头像镂空角标；
     2. **`<= 20px` 微胶囊**：折叠文件夹 `Needs you` 计数、`UnreadIndicator`（`h-[18px]`）、`ItemDetailView` 提问状态签（`h-[18px]`）、对话流单行 `NeedsYouInlinePrompt` 微标（`h-[20px]`）；
     3. **计数与紧凑状态文字**：`--warning`（Light `#934700` / Dark `#f2b450`，全表面对比度 `>= 4.5:1`）；
     4. **吸底 `Replying to` 提示点**：`ItemDetailView` 底部回复提示条左侧 `6px` `bg-warning-dot`。
2. **具体 Bot 名称零 `@` 前缀**：
   - 全站实行统一单名制。所有展示具体 Bot 身份的位置（左侧栏、右侧检查器、对话流委派行 `DelegationStreamRow`、工作项详情、总控台筛选条、重置会话弹窗与桌面系统通知）一律输出用户设定的纯名称，严禁自动拼接 `@` 前缀。
   - **仅允许出现 `@` 符号的两处触发语法**：Composer 输入框内的 `@` 引用补全触发器，以及 `⌘K` 命令面板中键入 `@` 切换单 Bot 过滤芯片的触发器。
3. **禁止控件下方堆砌灰色解释副标题、禁止内部字段外泄、禁止留假开关**：
   - 开关、下拉框、表单项与菜单项下方**严禁堆砌灰色解释小字或快捷键推销文案**（标签本身必须自解释）。
   - 严禁向界面泄露后端数据库列名或协议字段名（如 `parent_item_id`、`expected_revision`、`work_items`）。
   - 后端尚未接通调度的配置项必须诚实隐藏或移除，绝不在现网界面保留点了不生效的空壳按钮与假开关。
4. **严禁硬编码颜色字面量**：
   - `client/packages/app/src/**/*.tsx`（排除基础原语封装 `components/ui/**`、`*.test.tsx`、`*.stories.tsx`）严禁出现 `#hex`、`rgb()`、`rgba()`、`oklch()`、`hsl()` 字面量，所有颜色必须引用 `src/index.css` 语义 Token（可配合 `color-mix()`），由 `no-color-literals.test.ts` 自动拦截。
5. **全局总控台（Mission Control）只聚焦不直接改状态**：
   - Mission Control 定位为纯列表分诊台：顶栏与页面**不设 `+ New Item` 建单按钮，不绑 `C` / `e` 快捷键，单会话顶栏不挂全局状态胶囊**。
   - 主列表点击任意父行或子行**仅聚焦该行并展开右侧 `ItemDetailView` 抽屉，绝不直接变更工作项状态**；工作项描述中的 Markdown `- [ ] / - [x]` 清单在 `ItemDetailView` 内仅渲染为只读进度列表。

---

## 3. 核心 Design Tokens 真值表

全站语义 CSS 自定义属性统一定义于 **`client/packages/app/src/index.css`**，经 Tailwind CSS 4 `@theme inline` 映射为原子类名。

### 3.1 基础语义表面、文字、描边与状态 Token

| 分类 | Token 名称 | Light (`:root`) | Dark (`.dark`) | 语义职责与适用边界 |
| :--- | :--- | :--- | :--- | :--- |
| **表面** | `--background` | `#ffffff` | `#0a0a0b` | 主对话画布、代码阅读视口、Mission Control 列表底色 |
| | `--sidebar` | `#f5f5f6` | `#141416` | `40px` `AppRail`、左侧栏、底部 `24px` 状态条（同色静默边框衔接） |
| | `--card` | `#fafafa` | `#17171a` | 右侧四切页检查器、Composer 输入卡、`ItemDetailView`、设置分组卡 |
| | `--popover` | `#ffffff` | `#1c1c20` | 下拉菜单、补全浮层、`⌘K` 命令面板、总控台当前聚焦行与吸底回复框 |
| | `--secondary` | `#f0f0f2` | `#1e1e22` | 次要按钮、引用微胶囊、无图头像底色 |
| | `--muted` | `#f2f2f4` | `#1b1b1f` | 用户消息气泡、分段切换槽、骨架屏、快捷键帽底 |
| | `--accent` | `#e9e9ec` | `#26262b` | 列表悬停态与当前激活行底色 |
| **文字** | `--foreground` | `#0f1012` | `#ededef` | 正文回答、主标题、未静音高对比未读数字 |
| | `--muted-foreground` | `#56585f` | `#9c9ea6` | 次级元数据、时间戳、静音未读数字 |
| | `--primary` / `--primary-foreground` | `#17171a` / `#fafafa` | `#ededef` / `#141416` | 每屏唯一主动作按钮（发送、主确认） |
| | `--link` | `#1f55a6` | `#82b6f6` | 正文超链接、推荐选项星标 `★` |
| **描边** | `--border` | `#e4e4e7` | `#27272c` | `1px` 栏间分隔线、卡片边框、父子树状导轨 |
| | `--input` | `#74767e` | `#757780` | 交互输入控件明确描边（全表面对比度 `>= 3:1`） |
| | `--ring` | `#52545c` | `#8b8d96` | 键盘 `:focus-visible` `2px` 焦点环与聚焦强调边 |
| **状态** | `--running` | `#2563eb` | `#60a5fa` | 运行中呼吸点、浏览器加载细线、活跃终端指示点 |
| | `--success` | `#146c35` | `#4ade80` | `Done` 完成图标、`All clear` 绿勾、新增代码标记 |
| | `--warning` | `#934700` | `#f2b450` | `Needs you` 文字与计数（全表面对比度 `>= 4.5:1`） |
| | `--warning-dot` | `#d97706` | `#f59e0b` | `6–10px` 待拍板微点、`in_progress` 半圆图标、吸底回复提示点 |
| | `--warning-surface` | `color-mix(in srgb, var(--warning-dot) 11%, var(--background))` | `color-mix(in srgb, var(--warning-dot) 12%, var(--background))` | **严格限用于高度 `<= 20px` 的微胶囊与高权限小徽标** |
| | `--destructive` / `--destructive-foreground` | `#c81e1e` / `#ffffff` | `#ff7b7b` / `#1a0505` | 运行失败、停止任务、危险删除按钮 |
| **Diff** | `--diff-add-bg` / `--diff-add-fg` / `--diff-add-word` | `#ecf7ef` / `#146c35` / `#c8ecd3` | `#102618` / `#6ee7a0` / `#1c472d` | 代码差异新增行与词级高亮 |
| | `--diff-del-bg` / `--diff-del-fg` / `--diff-del-word` | `#fdeeef` / `#b42323` / `#f6c9cc` | `#301316` / `#fca5a5` / `#5c2026` | 代码差异删除行与词级高亮 |
| **语法** | `--hl-kw` / `--hl-str` / `--hl-fn` / `--hl-cls` / `--hl-com` / `--hl-num` | `#6a3fd1` / `#17784a` / `#1f5fbf` / `#0f7385` / `#7d8597` / `#b0306b` | `#b7a6ff` / `#8fd6a8` / `#7fc3ff` / `#8ad8e6` / `#6c7486` / `#f0a3c4` | 代码阅读器词法着色；Markdown 代码块采用 Shiki `['github-light', 'github-dark']` |
| **遮罩** | `--overlay` | `rgb(15 16 18 / 0.32)` | `rgb(4 5 8 / 0.62)` | 居中模态弹窗背景遮罩 |

### 3.2 宿主隔离安全面（`.security-surface`）

高危工具执行审批卡与人工接力条外层挂载 `.security-surface`（定义于 `src/index.css` `@layer components`）。该类声明独立的 `--sec-*` 变量并显式重映射内部宿主语义变量（`--background`、`--card`、`--muted`、`--secondary`、`--foreground`、`--border`、`--warning`、`--destructive`、`--primary`），防止外层气泡或面板底色穿透影响安全确认区对比度：

| Token 名称 | Light | Dark | 用途 |
| :--- | :--- | :--- | :--- |
| `--sec-bg` / `--sec-surface` | `#ffffff` | `#16161a` | 纯中性安全卡片底面（严禁铺琥珀底） |
| `--sec-code-bg` | `#f5f5f7` | `#0f0f12` | 待审命令代码块与参数摘要底色 |
| `--sec-option-bg` / `--sec-option-hover` | `#f4f4f6` / `#ebebef` | `#1e1e23` / `#26262c` | 选项槽位与悬停高亮底 |
| `--sec-border` | `#e2e2e6` | `#2c2c33` | `1px` 中性安全卡细边 |
| `--sec-fg` / `--sec-muted` | `#0f1012` / `#56585f` | `#ededef` / `#9c9ea6` | 审批主标题与辅助参数文字 |
| `--sec-dot-amber` / `--sec-warning` | `#d97706` / `#934700` | `#f59e0b` / `#f2b450` | `7px` 标题微点与高危提示文字 |
| `--sec-danger` | `#c81e1e` | `#ff7b7b` | 拒绝与高危警示色 |
| `--sec-primary-bg` / `--sec-primary-fg` | `#17171a` / `#fafafa` | `#ededef` / `#141416` | 主确认「允许」按钮前后景 |
| `--sec-shadow` | `0 1px 2px rgba(0,0,0,0.04), 0 6px 18px -8px rgba(0,0,0,0.08)` | `inset 0 1px 0 rgba(255,255,255,0.05), 0 8px 24px -10px rgba(0,0,0,0.6)` | 轻量卡片边缘层次 |

### 3.3 局部作用域扩展 Token

- **多模态输入器（`composer.css`）**：`--composer-steer`（Light `color-mix(in srgb, var(--running) 82%, var(--foreground))` / Dark `var(--running)`）区分运行中实时转向发送钮；`--composer-token-bg` / `--composer-token-border`（`color-mix(in srgb, var(--foreground) 7% / 12%, transparent)`）统一行内引用芯片中性底。
- **用户消息芯片（`transcript-tokens.css`）**：`--transcript-token-bg`（Light `color-mix(in srgb, var(--background) 82%, var(--card))` / Dark `color-mix(in srgb, var(--background) 68%, var(--card))`）统一渲染 `bot / file / chat / cmd / skill / image` 6 类已发送芯片。
- **真终端主题（`--term-*` & `pty-theme.ts`）**：`--term-bg` 与 `--card` 对齐（Light `#fafafa` / Dark `#17171a`），`--term-fg`（`#0f1012` / `#ededef`），`--term-selection`（`#d8d8e0` / `#34343d`），完整映射 16 色 ANSI 与搜索高亮 `--term-match-bg` / `--term-match-active-bg`。
- **外观主题预览卡（`theme-preview.css`）**：`.theme-preview-light` 与 `.theme-preview-dark` 独立锁定线框预览色值，不随宿主切换发生反转。

### 3.4 字体栈、字号阶梯与等宽数字

- **零闪烁系统字体栈**（不加载外部 Web Font）：
  - `--font-sans`：`-apple-system, BlinkMacSystemFont, 'SF Pro Text', 'PingFang SC', 'Hiragino Sans GB', 'Inter', system-ui, sans-serif`
  - `--font-mono`：`ui-monospace, 'SF Mono', 'JetBrains Mono', Menlo, Consolas, monospace`
- **基准字号与等比缩放**：`html { font-size: 14px; }`，`--spacing: calc(4rem / 14)`（默认 `14px` 下 `1` 间距单位精确等于 `4px`）；桌面端支持 `12–18px` 步进缩放（`⌘=` / `⌘-` / `⌘0`），字号与间距等比联动。
- **全局等宽数字**：`body` 统一声明 `font-variant-numeric: tabular-nums` + `antialiased`，保证未读数、时间戳、`#编号`、上下文百分比、端口与搜索计数刷新时零水平跳动。

| 字号类名 | 默认像素 / 行高 | 适用层级 |
| :--- | :--- | :--- |
| `text-2xs` | `11px / 16px` | 底部状态栏、相对时间、未读计数徽标、分组小标题 |
| `text-xs` | `12px / 18px` | 顶栏标签、工具过程行、元数据键值、代码行号与正文 |
| `text-sm` | `13px / 20px` | 侧栏 Bot 行、菜单条目、工作项列表行、设置项标题 |
| `text-base` | `14px / 22px` | Assistant 回答正文、用户消息气泡、Composer 输入正文 |
| `text-lg` | `16px / 24px` | 设置分区主标题、模态框标题 |
| `text-xl` | `18px / 26px` | 连接配对页主标题 |

### 3.5 圆角阶梯、阴影与滚动条

- **同心圆角阶梯**（`--radius: 8px`）：`--radius-xs: 5px`（微标/键帽）、`--radius-sm: 6px`（按钮/页签/会话行/芯片）、`--radius-md: 8px`（中号头像/工作项行/补全框）、`--radius-lg: 10px`（大号头像/安全审批卡/`⌘K` 面板/设置分组卡）、`--radius-xl: 12px`（Composer 外框/用户消息气泡）。
- **克制阴影**：所有常驻面板（左栏、右栏、顶底栏、静止 Composer）一律 `shadow-none`，仅靠 `1px` `--border` 与表面明度差界定；`--shadow-sm` / `--shadow-md` / `--shadow-lg` 仅赋予浮动弹层、下拉菜单与模态对话框。
- **细滚动条**：全局 `scrollbar-width: thin; scrollbar-color: color-mix(in srgb, var(--foreground) 18%, transparent) transparent;`，保留原生滚动惯性。

---

## 4. Emil 动效覆盖曲线与减动效规范

全站曲线与时长集中声明于 `src/index.css`。业务组件严禁引入第三方动画库、严禁散落手写 `cubic-bezier(...)`、严禁对任何退场动画使用 `ease-in`、严禁从 `scale(0)` 放大弹出。在遵循 Emil 微交互原则的基础上，Ello 执行以下定稿覆盖参数：

| 交互场景 | 定稿曲线、时长与物理约束 |
| :--- | :--- |
| **全局基准曲线 `--ease-out`** | `cubic-bezier(0.23, 1, 0.32, 1)`，用于浮层入退场、按压回弹、网格折叠与审批按钮变形 |
| **分屏与侧栏拖拽调宽 vs 双击复位** | 拖拽过程中严格 **`0ms`（`transition: none`）** 零延迟贴手，同时临时隐藏原生浏览器视口防丢指针；双击复位 50/50 或默认栏宽使用 `220ms var(--ease-drawer)` 平滑回位 |
| **抽屉 / Sheet / 左右侧栏展开与收起** | 统一采用 **`500ms ease-in-out`** 从容平滑过渡，内部包裹定宽容器防止展收途中文字折行跳动；一旦进入手动拖拽立即切换 `transition-none` |
| **Bot Spaces 顶栏标签切换** | **`220ms ease-in-out`**（`background-color`、`color` 与激活页签轻微上浮 `transform: translateY(-1px)`）；标签拖拽重排期间切换 `transition-none` |
| **列表行选中态过渡** | **`180ms ease`**（`background-color`、`border-color`、`color` 柔和渐变），统一作用于总控台 `WorkItemRow`、左侧栏 `BotRow` / `SessionRow` 与 `@`/`/` 补全列表 |
| **全局统一温热 Tooltip** | 根 `TooltipProvider` 统一固定 **`delayDuration={280}`**（`280ms`）+ `skipDelayDuration={350}`；首次悬停 `125ms var(--ease-out)` `scale(0.97 -> 1)` 淡入，相邻控件连续扫过（`instant-open`）严格 **`0ms`**，移出 `90ms var(--ease-out)` 退场 |
| **锚定浮层（Popover / Select / Menu）** | 绑定 `--radix-*-transform-origin` 原点执行 `scale(0.96 -> 1)`；入场 `150ms var(--ease-out)`，退场 `110ms var(--ease-out)`（严禁无原点平移动画） |
| **居中模态对话框（Dialog）** | `origin-center`；入场 `160ms var(--ease-out)` `scale(0.97 -> 1)`，退场 `120ms var(--ease-out)` `scale(1 -> 0.98)` |
| **`⌘K` 全局命令面板** | 严格 **`0ms` 瞬开瞬关**（零过渡延迟 + `rAF` 分帧挂载长列表 + `flushSync` 保证首键零丢失） |
| **触觉按压与审批状态变形** | 标准按钮/图标钮 `:active scale(0.97)`（`120ms var(--ease-out)`），宽胶囊触发器 `:active scale(0.98)`；审批按钮跨态切换使用 `.ello-enter-morph`（`160ms var(--ease-out)` + `blur(2px) -> 0`） |
| **折叠容器与流式输出** | `CollapsibleRegion` 统一使用 CSS Grid `0fr -> 1fr`（展开 `200ms` / 收起 `150ms var(--ease-out)` + 收起态 `inert`）；流式 Markdown 段落采用 `opacity 300ms var(--ease-out)`；运行呼吸点 `2.2s ease-in-out infinite`；盲文运行指示 10 帧 `95ms` |
| **精细指针门控与系统减动效** | 悬停样式统一置于 `@custom-variant pointer-hover (@media (hover: hover) and (pointer: fine))` 下；命中 `prefers-reduced-motion: reduce` 时强制全部 `transition-duration: 0s !important` 与 `animation-duration: 0s !important`（严禁写 `0.01ms`），盲文固定为 `'⠋'` 且终端光标停止闪烁 |

---

## 5. 业务界面与交互规范索引

所有业务页面的具体界面结构、组件行为、键盘快捷键表、状态流转与 API/CLI 契约均以 `docs/product/` 纵向专篇为唯一准绳：

| 视觉表面与交互模块 | 权威纵向规范专篇 |
| :--- | :--- |
| 连接门控页、0-Bot 3 步就绪卡、离线/401 单色恢复卡与左下角 `HostSwitcher` | [01 · 启动托管、连接配对与多机节点](docs/product/01-startup-connection-and-multihost.md) |
| 四栏响应式断点（`<768` / `768–1023` / `1024–1279` / `>=1280`）、`36px` 顶栏、`←/→` 历史栈、纯 Bot-First 左栏与单层文件夹、`⌘K` 命令面板及**全局快捷键总表** | [02 · 四栏壳层、左侧栏文件夹与全局导航](docs/product/02-app-shell-sidebar-and-navigation.md) |
| 三级未读视觉层级（暖琥珀 `Needs you` > 单色数字 > 浅灰静音）、底栏免打扰弹层、Dock 角标与原生桌面通知 | [03 · 未读体系、免打扰与原生桌面通知](docs/product/03-unread-dnd-and-notifications.md) |
| 一屏 `NewBotDialog`、安全删除弹窗、对话内 `BotCreateOfferCard` 与右侧固定四切页检查器（`主页 \| 会话 \| 记忆 \| 设置`） | [04 · Bot 生命周期、原子提案卡与右侧检查器](docs/product/04-bots-offer-and-inspector.md) |
| 对话时间线、过程折叠、多模态 TipTap `Composer`、右分屏 `btw`、`PromptContextTab` 透视与 `Rewind` 弹窗 | [05 · 四类会话、多模态输入器、压缩与时光倒流](docs/product/05-sessions-composer-and-context.md) |
| 双端共享 `ItemDetailView`（时间线提问卡 + 唯一吸底 `Replying to` 回复栏）与全局总控台 `MissionControlPage` | [06 · 工作项树、`Needs you` 拍板与全局总控台](docs/product/06-work-items-needs-you-and-mission-control.md) |
| 权限档位选择器与对话流内联 `.security-surface` 审批卡（`ApprovalCallCard`） | [07 · 三层权限体系与对话流内联审批](docs/product/07-permissions-and-inline-approvals.md) |
| 主区 `SpaceTabBar`（最左钉住 `Home` + 溢出收纳 + `1–2` 分屏）、`NewTabLauncher`、`StageReadyBanner`、代码阅读批注、Markdown 预览与真 PTY 终端 | [08 · 分屏工作台、自动铺场、代码批注与真终端](docs/product/08-bot-spaces-code-and-terminal.md) |
| 内置浏览器工具栏、6-LRU 原生视口、圈选截图批注、虚拟光标与登录/2FA 人工接力 | [09 · 内置浏览器、同屏自动化与人工接力](docs/product/09-builtin-browser-and-handoff.md) |
| 无框委派流 `DelegationStreamRow` 与 `ItemDetailView` 内的轻量 Swarm 子任务状态投影 | [10 · 跨 Bot 邮箱与 Swarm 任务编排](docs/product/10-mailbox-and-swarm-orchestration.md) |
| 右侧栏 `SOUL.md` 编辑器、只读索引 `MEMORY.md`、单篇 Topic 编辑、整理回执与顶部 `memory_candidate` 建议条 | [11 · 两层记忆体系、`SOUL.md` 与记忆整理](docs/product/11-layered-memory-and-tidying.md) |
| 工作流管理页、「等待中（一次）」列表与飞书/GitHub 连接器配置面板 | [12 · 定时/事件工作流、一次性等待与外部连接器](docs/product/12-workflows-and-connectors.md) |
| 全页设置中心 12 个分区与 `UsageDialog` 用量/热力图/配额监控弹窗 | [13 · 全局设置 12 分区与用量统计中心](docs/product/13-settings-and-usage.md) |

---

## 6. 自动化视觉与无障碍验收门禁

任何修改 `client/` 视觉样式或交互组件的 PR 合入 `dev` 前，必须通过以下三道自动化门禁与五项人工/真机走查：

### 6.1 颜色字面量与双主题对比度单测（`make client-check`）

1. **`src/lib/theme/contrast.test.ts`**：对 `:root`（Light）与 `.dark`（Dark）分别校验全部语义前景与背景组合（共 88 组对比度断言）——正文与状态文字对比度 `>= 4.5:1`，主操作与危险按钮前后景 `>= 4.5:1`，Diff 增删前后景 `>= 4.5:1`，`--input` 与 `--ring` 在三类表面上 `>= 3:1`。
2. **`src/components/no-color-literals.test.ts`**：静态扫描全仓业务 `.tsx` 源码，发现任何硬编码颜色字面量立即报错阻断。

### 6.2 Storybook 10 双主题与 `axe-core` 无障碍巡检（`make storybook-check`）

执行 `build-storybook` 与 `node scripts/verify-storybook.mjs`：
- 在 `1280×820` 标准视口下，以 6 路并发无头浏览器对全仓全部 `*.stories.tsx`（当前 94 份套件）自动分别在 **`light` 与 `dark` 双主题**下完整挂载渲染（严禁手工编写重复的 Light/Dark 变体 Story）。
- 硬性放行标准：**`0 pageerror`、`0 console.error`、`0 axe-core` 无障碍违规**（自动拦截对比度不足、`<button>` 嵌套交互元素、缺失 ARIA 标签与非法焦点树）。

### 6.3 全栈与桌面端真实视口验收（L3）

- **离线与编译版 Go 全栈 Playwright**：通过 `./scripts/run-smoke.sh`、`make app-go-e2e` 与 `./scripts/run-fullstack-smoke.sh` 验证响应式断点、键盘快捷键、分屏拖拽与实时 SSE 同步。
- **Electron 40 桌面真机走查（`./scripts/run-electron-smoke.sh`）**：在真实桌面窗口覆盖四象限（`Dark/Light × 中文/English`）与窄宽容器（`320px / 360px / 768px / 1024px / 1440px`），逐项核验：
  1. **色温克制**：零 `> 20px` 琥珀铺底（含人工接力横幅）、暗色下卡片与头像边界清晰无融边；
  2. **几何对齐**：全站 `36px` 单层顶栏底线齐平、左栏文件夹与 Bot 引导线 `10.0px` 共轴、窄容器文字无横向溢出；
  3. **文案洁净**：零强加 `@` 前缀、零控件下方灰色解释副标题、零内部字段泄露、零空壳假开关；
  4. **动效与遮挡**：拖拽分屏/侧栏 `0ms` 跟手、抽屉 `500ms` 顺滑、Tooltip `280ms` 统一延迟、浮层与拖拽期间原生 `WebContentsView` 准确避让；
  5. **纯键盘可达**：`F6` 区域循环、`⌘K`、`⌘[`/`⌘]`、`⌘⇧U`、`j/k/Enter/Esc` 与 `1–9` 提问速选全程焦点环清晰、关闭浮层后焦点准确归还触发源。
