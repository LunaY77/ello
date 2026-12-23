# Ello 桌面端视觉与动效设计规范（`DESIGN.md`）

本文档是 Ello 客户端（`client/packages/app/` 与 `client/packages/desktop-electron/`）的视觉灰阶体系、底板与纸面层次、Light/Dark 语义 Token 真值表、桌面壳层几何规格、硬性视觉约束、动效覆盖曲线与自动化验收门禁的权威规范。具体业务页面的交互状态机与跨端契约统一由 [`docs/product/01..13`](docs/README.md) 定义，本文档聚焦跨全站复用的设计系统与界面工程标准。

---

## 目录

1. [设计原则与双层底板纸面架构](#1-设计原则与双层底板纸面架构)
2. [六条全局硬性视觉约束](#2-六条全局硬性视觉约束)
3. [核心 Design Tokens 真值表](#3-核心-design-tokens-真值表)
4. [桌面壳层、核心交互表面与四档响应宽度](#4-桌面壳层核心交互表面与四档响应宽度)
5. [动效覆盖曲线与减动效规范](#5-动效覆盖曲线与减动效规范)
6. [业务界面与交互规范索引](#6-业务界面与交互规范索引)
7. [自动化视觉与无障碍验收门禁](#7-自动化视觉与无障碍验收门禁)

---

## 1. 设计原则与双层底板纸面架构

1. **95% 无色相中性灰阶与克制信号色**：
   - 界面骨架严格维持无色相中性灰阶，不提供高饱和装饰主题色，降低长时研发与阅读疲劳。
   - 彩色仅用于四类高信噪比语义：**暖琥珀**（`Needs you` 待拍板微点、微胶囊与计数）、**静冷蓝**（运行中呼吸点、加载细线与正文超链接）、**克制绿/红**（完成、在线、危险操作/失败、代码 Diff 增删），以及代码语法高亮。
2. **底板（`--floor`）与纸面（`--paper`）双层空间层次**：
   - 全窗底层铺设 `--floor` 环境底板，推开式侧栏、设置目录与 `44px` 主顶栏直接立于底板之上；主工作区内容以 `14px` 圆角（`--radius-paper`）的 `--paper` 纸面承托，并辅以 `--paper-lift` 轻量抬升边界（`1px` 细边 + 极克制阴影），形成清晰的「外框安静、工作纸面聚焦」层次。
   - 进入单 Bot 上下文（`/b/:botId` 或 `/s/:sessionId`）且开启 Bot 环境底色微光时，根节点 `[data-bot-floor]` 按当前 Bot 头像的 OKLCH 主色相（`--bot-hue`）与受控色度系数（`--bot-chroma`，默认中性为 `0`，有效区间 `0.35–1.3`）向底板注入极低饱和微光（Light 基准色度 `0.009`、Dark 基准色度 `0.012`），所有前景文字在全部 12 组代表色相上均满足 WCAG AA `>= 4.5:1`。
3. **Light & Dark 双主题同级一等公民**：
   - **默认深色主题（`dark`）**，支持切换 `light / dark / system`（持久化于 `localStorage['ello.prefs']`，首帧前由 `public/theme-boot.js` 同步写入 `.dark`、`color-scheme`、`[data-bot-floor]`、`--bot-hue`、`--bot-chroma` 与桌面端缩放倍率，并同步 Electron `nativeTheme` 与主窗口首帧 `backgroundColor`，彻底消除启动闪白）。
   - 双主题独立通过 WCAG 2.x AA 对比度矩阵与 Storybook 全量无障碍巡检。暗色主题依靠明度阶梯（`--background #0a0a0b` < `--sidebar #141416` < `--card #17171a` < `--paper #1a1a1d` < `--popover #1c1c20`）与 `1px` 细边区分层次。
4. **高信息密度与直入工作状态**：
   - **零首屏入场编排动画**：启动后直接呈现工作台，动效仅服务于用户触发的微交互与过渡反馈。
   - **回答正文是视觉主角**：Assistant 回复无气泡、无头像、主列最大宽度 `var(--chat-column-max-w)`（`calc(720rem / 14)`），工具执行链与思考过程折入次级竖线时间轴。
   - **内联持久状态优先于瞬态 Toast**：审批请求、会话内决策卡、乐观锁冲突（`409`）与终端退出状态均在原位持久展示；Toast 仅用于轻量结果反馈。
5. **桌面窗口几何基线**：
   - Electron 主窗口默认尺寸 `1200×800`，锁定最小尺寸 **`720×480`**；
   - macOS 采用无框内嵌红绿灯 `titleBarStyle: 'hiddenInset'` 与精确校准坐标 **`trafficLightPosition: { x: 12, y: 14 }`**（AppKit `16px` 按钮帧 + `2 × 14px = 44px`，视觉圆点落位于 `y: 16..28px`，垂直中轴严格对齐 `44px` 顶栏中轴 `y = 22px`；水平落位于 `x: 12..64px`，在 `72px` 收起侧栏内保留 `8px` 净留白）。

---

## 2. 六条全局硬性视觉约束

以下 6 条为 UI 设计与前端审查的一票否决项：

1. **全站严禁高度 `> 20px` 的琥珀/橙黄铺底（含审批卡、决策卡与 `BrowserHandoffBanner`）**：
   - `src/index.css` 中的 `--sec-surface-amber` 与 `--sec-border-amber` 严禁在任何组件中消费。
   - 严禁将 `--warning-surface` 或任何琥珀/黄色半透明底色铺在高度 `> 20px` 的卡片、横幅或容器上——包括内联审批卡 `ApprovalCallCard`、会话内决策卡 `InSessionDecisionCard`、一叠决策区以及浏览器人工接管横幅 `BrowserHandoffBanner` 在内，一律采用中性底面（`.security-surface`、`--paper`、`--card` 或 `--popover`）配微琥珀指示点，零例外。
   - 暖琥珀色严格限用于微触点：`6–10px` 状态微点（侧栏待拍板点、`StatusDot`、`7px` 审批卡与决策卡标题点、头像角标）、`<= 20px` 微胶囊（分组待处理计数、`UnreadIndicator`）、`--warning` 紧凑文字计数（对比度 `>= 4.5:1`），以及 `1.6s` `.ello-source-hit` 原话跳转瞬时高亮。
2. **具体 Bot 名称零 `@` 前缀**：
   - 全站实行统一单名制。所有展示具体 Bot 身份的位置（侧栏、顶栏面包屑、画布泳道、总控台筛选与行归属、委派胶囊、围观面板、一叠卡片、弹窗与系统通知）一律输出纯名称，严禁自动拼接 `@` 前缀（组件层统一经 `formatBotDisplayName` / `formatPureBotName` 清洗）。
   - **仅两处输入触发语法允许出现 `@`**：Composer 输入框内的 `@` 引用补全触发器，以及 `⌘K` 命令面板中键入 `@` 切换单 Bot 过滤芯片的触发器。
3. **头像只代表归属，且统一白名单与确定性回退**：
   - **「头像只代表归属」规则**：`BotAvatar` 仅用于标识「该项归属哪个 Bot」（侧栏 Bot 行、顶栏面包屑当前 Bot、画布泳道、总控台筛选与行责任人、委派队友堆叠头像与围观面板）；会话卡片顶部的**来源标记**一律使用单色线条图标（跨 Bot 委派用 `CornerDownRight`、自动化工作流用 `CalendarClock`、普通会话用 `MessageSquare`），不用头像表达来源。
   - **9 枚内置预设 + 确定性 `botId` 哈希 + 安全白名单**：内置 9 枚 `192×192` 静态 PNG 预设头像（`turtle`/`owl`/`fox`/`shiba`/`cat`/`panda`/`astronaut`/`robot`/`studio`，兼容语义别名），每枚内置人工校准 OKLCH `hue`/`chroma`；当 `avatar_ref` 为空时统一按 `botId` 做 32-bit FNV-1a 确定性哈希映射预设（跨 `AppSidebar`、`TopBar`、`MissionControlFilterBar`、`MissionControlRow` 由 `BotAvatarConsistency.test.tsx` 守卫一致）。自定义头像严格限制在 `2 MiB` 内位图 DataURL（`png/jpeg/webp/gif`）、安全站内相对位图路径、`https://` 或回环 `http://`，拒绝 `svg+xml`、`javascript:`、`blob:`、`file:`、公网明文 `http://` 与含凭据 URL；底板主色通过 `32×32` 离屏 Canvas 在 OKLCH 空间环形直方图提取并写入 `128` 条有界 LRU 缓存，无 CORS 或解码异常静默回退 `{ hue: 260, chroma: 0 }`。
4. **禁止控件下方堆砌灰色解释副标题、禁止内部字段外泄、禁止留假开关**：
   - 开关、下拉框、表单项与菜单项下方严禁堆砌灰色解释小字或快捷键推销文案（标签本身须自解释）。
   - 严禁向界面泄露后端数据库列名或协议字段名（如 `parent_item_id`、`expected_revision`、`work_items`）。
   - 后端尚未接通的配置项必须隐藏或移除，绝不保留点击无反应的空壳开关。
5. **严禁硬编码颜色字面量与新增裸像素字号/圆角**：
   - 业务 `.tsx` 严禁出现 `#hex`、`rgb()`、`rgba()`、`oklch()`、`hsl()` 字面量；生产 `.ts/.tsx` 严禁新增裸像素字号 `text-[Npx]` 或裸像素圆角 `rounded-[Npx]`；严禁裸写未接入双语的中文字符串；严禁慢速或被禁动效模式——全部由 4 项无目录豁免的静态 UI 守卫测试自动拦截。
6. **全局总控台（Mission Control）只聚焦与唤起「一叠」，不直接改状态**：
   - Mission Control 定位为纯列表分诊台：页面不设新建工作项按钮，不绑建单快捷键；点击任意父行或子行仅聚焦该行并唤起全局唯一 **`LiveDeckOverlay`**，绝不直接变更工作项状态；描述中的 Markdown `- [ ] / - [x]` 清单仅渲染为只读进度。

---

## 3. 核心 Design Tokens 真值表

全站语义 CSS 自定义属性集中定义于 **`client/packages/app/src/index.css`**，经 Tailwind CSS 4 `@theme inline` 映射为原子类名。

### 3.1 四级语义层级（Z-Index）

| Token | 数值 | 承载层 |
| :--- | :-: | :--- |
| `--z-sidebar` | `20` | 推开式左侧栏 `AppSidebar` 与设置目录 `SettingsNav` |
| `--z-deck` | `30` | 全局唯一「一叠（`LiveDeckOverlay` / `DeckDialog`）」浮层 |
| `--z-overlay` | `50` | 模态对话框（`Dialog`）、命令面板（`⌘K`）、下拉菜单与 Popover（对齐 Radix `z-50`） |
| `--z-toast` | `70` | 轻量结果反馈 Toast（Sonner） |

### 3.2 底板（Floor）、纸面（Paper）与基础语义 Token

| 分类 | Token 名称 | Light (`:root`) | Dark (`.dark`) | 语义职责与适用边界 |
| :--- | :--- | :--- | :--- | :--- |
| **底板与纸面** | `--floor` | `oklch(0.935 calc(0.009 * var(--bot-chroma, 0)) var(--bot-hue, 260))` | `oklch(0.155 calc(0.012 * var(--bot-chroma, 0)) var(--bot-hue, 260))` | 全窗环境底板；`[data-bot-floor]` 支持子树独立重算 Bot 环境微光 |
| | `--paper` | `#ffffff` | `#1a1a1d` | 主工作区圆角纸面（`--radius-paper: 14px`）、一叠卡片主体、设置内容纸面 |
| | `--paper-inset` | `var(--muted)` (`#f2f2f4`) | `color-mix(in srgb, var(--foreground) 7.5%, var(--paper))` | 纸面内嵌次级面板（如一叠右侧只读会话切片、内嵌分组槽） |
| | `--paper-lift` | `0 0 0 1px rgb(15 16 18 / 0.06), 0 1px 2px rgb(15 16 18 / 0.05)` | `0 0 0 1px rgb(255 255 255 / 0.07)` | `--paper` 纸面轻抬升阴影与边界描边（类名 `shadow-paper-lift`） |
| **基础表面** | `--background` | `#ffffff` | `#0a0a0b` | 画布基色、代码阅读视口底色 |
| | `--sidebar` | `#f5f5f6` | `#141416` | 次级侧栏背景表面 |
| | `--card` | `#fafafa` | `#17171a` | Composer 输入卡、代码块容器、设置分组卡 |
| | `--popover` | `#ffffff` | `#1c1c20` | 下拉菜单、补全浮层、`⌘K` 命令面板、额度浮层 |
| | `--secondary` | `#f0f0f2` | `#1e1e22` | 次要按钮、引用微胶囊 |
| | `--muted` | `#f2f2f4` | `#1b1b1f` | 用户消息气泡、分段切换槽、骨架屏、快捷键帽底 |
| | `--accent` | `#e9e9ec` | `#26262b` | 列表悬停态与当前激活行底色 |
| **文字** | `--foreground` | `#0f1012` | `#ededef` | 正文回答、主标题、未静音未读数字 |
| | `--muted-foreground` | `#56585f` | `#9c9ea6` | 次级元数据、时间戳、静音未读数字 |
| | `--muted-faint` | `#6e7078` | `#7f818b` | 极轻辅助符与分隔符号 |
| | `--primary` / `--primary-foreground` | `#17171a` / `#fafafa` | `#ededef` / `#141416` | 每屏唯一主动作按钮（发送、提交、主确认） |
| | `--link` | `#1f55a6` | `#82b6f6` | 正文超链接、推荐选项标识 |
| **描边** | `--border` / `--border-subtle` | `#e4e4e7` / `#ededf0` | `#27272c` / `#1e1e23` | `1px` 分隔线、卡片边框与次级导轨 |
| | `--input` | `#74767e` | `#757780` | 交互输入控件明确描边（全表面对比度 `>= 3:1`） |
| | `--ring` | `#52545c` | `#8b8d96` | 键盘 `:focus-visible` `2px` 焦点环与聚焦强调边 |
| **状态** | `--running` | `#2563eb` | `#60a5fa` | 运行中呼吸点、浏览器加载细线、活跃终端指示点 |
| | `--success` | `#146c35` | `#4ade80` | `Done` 完成绿勾、主机在线点、委派全部完成胶囊 |
| | `--warning` | `#934700` | `#f2b450` | `Needs you` 文字与计数（全表面对比度 `>= 4.5:1`） |
| | `--warning-dot` | `#d97706` | `#f59e0b` | `6–10px` 待拍板微点、`in_progress` 状态点 |
| | `--warning-surface` | `color-mix(in srgb, var(--warning-dot) 11%, var(--background))` | `color-mix(in srgb, var(--warning-dot) 12%, var(--background))` | **严格限用于高度 `<= 20px` 的微胶囊与高权限小徽标** |
| | `--destructive` / `--destructive-foreground` | `#c81e1e` / `#ffffff` | `#ff7b7b` / `#1a0505` | 运行失败、停止任务、危险删除按钮 |
| **Diff** | `--diff-add-bg` / `--diff-add-fg` / `--diff-add-word` | `#e8f8ed` / `#146c35` / `#b5e5c5` | `#143320` / `#6ee7a0` / `#215736` | 代码差异新增行与词级高亮 |
| | `--diff-del-bg` / `--diff-del-fg` / `--diff-del-word` | `#fdebec` / `#b42323` / `#f6bcc1` | `#3d181c` / `#fca5a5` / `#6e242b` | 代码差异删除行与词级高亮 |
| **语法** | `--hl-kw` / `--hl-str` / `--hl-fn` / `--hl-cls` / `--hl-com` / `--hl-num` | `#6a3fd1` / `#17784a` / `#1f5fbf` / `#0f7385` / `#7d8597` / `#b0306b` | `#b7a6ff` / `#8fd6a8` / `#7fc3ff` / `#8ad8e6` / `#6c7486` / `#f0a3c4` | 代码阅读器词法着色；Markdown 代码块采用 Shiki `['github-light', 'github-dark']` |
| **遮罩** | `--overlay` | `rgb(15 16 18 / 0.32)` | `rgb(4 5 8 / 0.62)` | 居中模态弹窗与一叠背景遮罩 |

### 3.3 宿主隔离安全面（`.security-surface`）

高危工具执行审批卡（`ApprovalCallCard`）与人工接力横幅外层挂载 `.security-surface`（定义于 `src/index.css` `@layer components`）。该类声明独立 `--sec-*` 变量并显式重映射内部宿主语义变量（`--background`、`--card`、`--muted`、`--secondary`、`--foreground`、`--border`、`--warning`、`--destructive`、`--primary`），阻断外层背景穿透干扰对比度：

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

### 3.4 局部作用域扩展 Token

- **全局一叠（`features/approvals/components/deck/deck.css`）**：`--deck-inset-border: color-mix(in srgb, var(--foreground) 12%, transparent)` 保证 `bg-paper-inset` 内部边线在明暗主题下均清晰可辨；`.ello-source-hit` 定义 `1.6s` 原话锚点跳转琥珀微光高亮（终帧平滑回落 `var(--paper)` 杜绝闪烁，减动效下退化为 `1.5px solid var(--ring)` 静态细框）。
- **多模态输入器（`features/session/components/composer/composer.css`）**：`--composer-steer` 区分运行中实时转向发送钮；`--composer-token-bg` / `--composer-token-border` 统一行内引用芯片中性底。
- **用户消息芯片（`features/session/components/transcript/transcript-tokens.css`）**：`--transcript-token-bg` 统一渲染 `bot / file / chat / cmd / skill / image` 6 类已发送原子芯片。
- **真终端主题（`--term-*` 与 `pty-theme.ts`）**：`--term-bg` 与 `--card` 对齐（Light `#fafafa` / Dark `#17171a`），`--term-fg`（`#0f1012` / `#ededef`），`--term-selection`（`#d8d8e0` / `#34343d`），完整映射 16 色 ANSI 与搜索高亮 `--term-match-bg` / `--term-match-active-bg`。
- **外观主题预览卡（`features/settings/components/theme-preview.css`）**：`.theme-preview-light` 与 `.theme-preview-dark` 独立锁定线框预览色值，不随宿主主题反转。

### 3.5 字体栈、字号阶梯、圆角与滚动条

- **零闪烁系统字体栈**：
  - `--font-sans`：`-apple-system, BlinkMacSystemFont, 'SF Pro Text', 'PingFang SC', 'Hiragino Sans GB', 'Inter', system-ui, sans-serif`
  - `--font-mono`：`ui-monospace, 'SF Mono', 'JetBrains Mono', Menlo, Consolas, monospace`
- **基准字号与等比缩放**：`html { font-size: 14px; }`，`--spacing: calc(4rem / 14)`；桌面端支持 `12–18px` 步进缩放（`⌘=` / `⌘-` / `⌘0`，Electron 内经 `webFrame.setZoomFactor(size / 14)` 实现像素级等比缩放）。`body` 全局声明 `font-variant-numeric: tabular-nums` + `antialiased`，数字与时间戳刷新零水平抖动。

| 字号类名 | 默认像素 / 行高 | 适用层级 |
| :--- | :--- | :--- |
| `text-2xs` | `11px / 16px` | 相对时间、未读计数徽标、分组小标题、快捷键帽 |
| `text-xs` | `12px / 18px` | 顶栏面包屑次级节点、工具过程行、代码行号与正文、设置目录项 |
| `text-sm` | `13px / 20px` | 侧栏 Bot 行、顶栏当前层级、工作项列表行、设置项标题 |
| `text-base` | `14px / 22px` | Assistant 回答正文、用户消息气泡、Composer 输入正文 |
| `text-lg` | `16px / 24px` | 设置分区主标题、模态框与一叠卡片标题 |
| `text-xl` | `18px / 26px` | 连接配对页主标题 |

- **同心圆角阶梯**：`--radius-xs: 5px`（微标/键帽）、`--radius-sm: 6px`（按钮/页签/会话行/芯片）、`--radius-md: 8px`（中号头像/工作项行/补全框）、`--radius-lg: 10px`（大号头像/安全审批卡/`⌘K` 面板/设置分组卡）、`--radius-xl: 12px`（Composer 外框/用户消息气泡）、`--radius-paper: 14px`（主纸面容器）、`--radius-deck: 18px`（全局一叠主卡）。
- **细滚动条**：全局 `scrollbar-width: thin; scrollbar-color: color-mix(in srgb, var(--foreground) 18%, transparent) transparent;`。

---

## 4. 桌面壳层、核心交互表面与四档响应宽度

### 4.1 推开式侧栏（`AppSidebar` / `LiveAppSidebar`）与 `44px` 无框面包屑顶栏（`TopBar` / `LiveTopBar`）

- **推开式侧栏三态（`72px` 收起 ↔ `272px` 展开）**：
  - `collapsed`（`72px`）：收起与展开共享 `x = 36px` 视觉中轴（`30px` 头像固定 `x: 21..51px`、`16px` 导航图标 `x: 28..44px`），展收水平位移严格 `0.0px`；顶栏最左承接唯一空心 `ToggleSidebarButton`。
  - `hover-peek`（`272px`，未固定）：指针移入 `110ms` 推开展示完整目录，移出 `220ms` 自动收回；键盘焦点、菜单/Popover 展开、输入框聚焦或拖拽期间自动锁展；固定态点收起后在指针离栏前抑制重弹。
  - `pinned`（`272px`，固定展开）：在侧栏右上角渲染实心左侧槽 `ToggleSidebarButton`，主顶栏自动隐藏重复开关。
  - 侧栏内容自上而下依次为：`44px` macOS 红绿灯安全区 → 全局导航（搜索 `⌘K`、任务、自动化、连接器）→ 「等你处理」待办区（空态整块不渲染，最多展示 `4` 条并折叠「还有 N 项」）→ 未分组与可折叠分组 Bot 列表（折叠态仍汇总成员叠层头像与待处理数）→ 左下角多供应商额度触发器（`LiveProviderQuota`，适配 `72px` 微瓦片与 `272px` 摘要行）→ 底部主机切换、免打扰、明暗主题与设置入口。
- **`44px` 无框 `>` 路径面包屑顶栏**：
  - 永驻左侧 `← / →` 应用内历史导航（边界 `opacity-[0.32]` 原生禁用态）与无框 `>` 三层变焦路径：`所有 Bot` `›` `[18px 头像] <Bot>的会话 N` `›` `会话标题` `· 来自 <来源>` + `⋯` 会话菜单（祖先节点 Tooltip 提示 `⌘⇧H` / `⌘⇧L` 直达键）；
  - 右侧承接当前会话分屏动作区（打开代码、终端、浏览器、切分屏）、运行中「`N` 个后台进程」胶囊与 `+` 新建会话按钮。

### 4.2 全局唯一「一叠（`LiveDeckOverlay`）」、会话内决策卡与纯净 Composer

- **全局唯一「一叠（Deck）」**：挂载于 `Root.tsx`（`--z-deck: 30`、`--radius-deck: 18px`），统一承接从会话决策卡、会话顶部任务条、Mission Control、系统通知、`⌘K` 或 Bot 概览打开的任意工作项。URL 保持不变，打开期间避让原生浏览器且返回手势/快捷键（`⌘[` / `Alt+←` / 鼠标侧键）优先关闭一叠；桌面宽屏呈左 `464px`（`<= 1080px` 为 `416px`）工作项详情与贴底 `DecisionInputBlock` + 右 `bg-paper-inset` 只读会话原话切片（按 `around_seq` 拉取上下文，点击锚点触发 `1.6s` `.ello-source-hit` 高亮定位）。
- **会话内决策卡与纯净 Composer**：`InSessionDecisionCard` / `LiveDecisionCard` 原位驻留对话流中（中性 `--paper` 卡片配 `7px` 琥珀点，已答或 `409` 冲突原位收敛为单行回执，支持 `pending / answered / superseded / voided / cancelled` 独立语义），顶部辅以 `SessionTasksBar` 进度条与滚离定位胶囊 `ScrolledAwayDecisionPill`；`SessionComposer` 严禁挂载任何审批或决策表单，始终保持纯净专注输入。
- **实时委派底部活态胶囊与右侧分屏围观**：`LiveDelegationPill` 锚定在 Composer 正上方 `8px`，与 `ScrolledAwayDecisionPill` 单行并排共存（容器 `< 520px` 自动收短次要文案，空列表完全隐藏，全完成收敛为安静绿勾胶囊）；按 `Alt+Shift+D` 或点击展开 `LiveDelegationPopover` 总览队友实况，点选任意队友即可在当前会话右侧分屏按需打开单流 `LiveDelegationPeekPane` 实时围观、引导或处理内联审批。

### 4.3 设置 `12+1` 单轨目录与内嵌用量页

- 宽屏（`>= 960px`）复用单轨 `272px` `SettingsNav` 承载 **13 个分组分区**（工作台 7 项：通用、外观、终端、工作目录、快捷键、联网搜索、引擎；服务与用量 6 项：**用量**、模型、Bot、通知、连接、服务状态），并内置跨分区全文搜索框。
- `/settings/usage` 直接铺满 `--paper` 纸面渲染宽屏 `LiveUsageSection`（`max-w-[960px]`，汇总真实 Token、按模型参考费用、44 周活跃热力图与多供应商限额），其余 12 个分区采用 `max-w-[720px]` 舒适阅读宽度。

### 4.4 四档响应宽度基线（`720 / 960 / 1280 / 1600px`）

| 视口宽度 | 壳层与布局响应行为 |
| :--- | :--- |
| **`720px`**（最小宽） | 侧栏默认收起为 `72px`；顶栏面包屑按 `@container`（`540px / 640px`）折叠祖先段防截断；全 Bot 画布呈单列泳道；全局一叠切换上下堆叠（右栏切片可折叠）；设置页切换顶部 `44px` 返回 + 分区下拉 + 搜索紧凑条，全程零横向溢出 |
| **`960px`** | 设置页恢复左侧 `272px` `SettingsNav` 单轨目录；全局一叠恢复左右双栏；侧栏支持推开展开，对话与工作项阅读留白均衡 |
| **`1280px`**（基准宽） | 推开式 `272px` 侧栏与主区圆角 `--paper` 并排舒适工作；单会话二叉树分屏轻松容纳左右双格（每格满足最小 `320 × 200px`）；顶栏面包屑与操作区完整展开 |
| **`1600px`**（宽屏） | 全 Bot 画布在 `>= 1440px` 自动展开双列泳道栅格（列下限 `672px`）；单会话二叉树分屏可并排 2–4 格（对话 + 代码 + 终端 / 浏览器 / 委派围观）；设置用量页宽幅展开热力图与趋势图 |

---

## 5. 动效覆盖曲线与减动效规范

全站曲线与时长集中声明于 `src/index.css` 与 `deck.css`。生产代码严禁引入第三方动画库、严禁散落手写 `cubic-bezier(...)`、严禁 `transition-all` / `transition: all`、严禁对退场使用 `ease-in`、严禁从 `scale(0)` 弹出，由 `no-sluggish-motion.test.ts` 全仓阻断。

| 交互场景 | 曲线、时长与物理约束 |
| :--- | :--- |
| **全局基准曲线 `--ease-out`** | `cubic-bezier(0.23, 1, 0.32, 1)`，用于浮层入退场、按压回弹、折叠与审批形变 |
| **推开式侧栏展收** | **`240ms var(--ease-drawer)`**（`cubic-bezier(0.32, 0.72, 0, 1)`），过渡期间触发冻结帧钩子避让原生浏览器视口，防闪烁穿模 |
| **分屏拖拽调宽 vs 双击复位** | 拖拽中严格 **`0ms`（`transition: none`）** 跟手且同步避让原生浏览器；双击复位 50/50 使用 `220ms var(--ease-drawer)` |
| **抽屉（`Sheet.tsx`）** | 白名单授权 **`500ms ease-in-out`** 从容过渡，其余业务源码严禁出现 `duration-500/700/1000` |
| **全局一叠发牌与原话高亮** | 一叠主卡入场 `.ello-deck-enter` **`220ms var(--ease-out)`**（`translateY(14px) scale(0.985) -> 1`）；原话锚点定位 `.ello-source-hit` **`1.6s var(--ease-out)`** 琥珀微光淡回 `--paper` |
| **三层变焦与视图过渡** | `document.startViewTransition` 渐进增强，root 过渡 **`140ms var(--ease-out)`**（`::view-transition-*`） |
| **列表行选中态过渡** | **`180ms ease`**（仅过渡 `background-color`、`border-color`、`color`） |
| **全局统一温热 Tooltip** | 根 `TooltipProvider` 固定 **`delayDuration={280}`** + `skipDelayDuration={350}`；连续扫过相邻控件严格 `0ms` 瞬切 |
| **锚定浮层（Popover / Select / Menu）** | 绑定 `--radix-*-transform-origin` 执行 `scale(0.96 -> 1)`；入场 `150ms var(--ease-out)`，退场 `110ms var(--ease-out)` |
| **居中模态对话框（Dialog）** | `origin-center`；入场 `160ms var(--ease-out)` `scale(0.97 -> 1)`，退场 `120ms var(--ease-out)` `scale(1 -> 0.98)` |
| **`⌘K` 全局命令面板** | 严格 **`0ms` 瞬开瞬关**（零过渡延迟 + `rAF` 分帧挂载 + `flushSync` 保首键不丢） |
| **触觉按压与跨态形变** | `.ello-press` `:active scale(0.97)`、`.ello-press-subtle` `:active scale(0.98)`（`120ms var(--ease-out)`）；审批双胶囊与决策收敛使用 `.ello-enter-morph`（`160ms var(--ease-out)` + `blur(2px) -> 0`） |
| **折叠容器与流式输出** | `CollapsibleRegion` 采用 CSS Grid `0fr -> 1fr`（展开 `200ms` / 收起 `150ms var(--ease-out)` + 收起态 `inert`）；流式 Markdown 段落 `opacity 300ms var(--ease-out)`；运行呼吸点 `2.2s ease-in-out infinite` |
| **精细指针门控与系统减动效** | 悬停样式统一置于 `@custom-variant pointer-hover (@media (hover: hover) and (pointer: fine))` 下；命中 `prefers-reduced-motion: reduce` 时强制全部 `transition-duration: 0s !important`、`animation-duration: 0s !important`（严禁写 `0.01ms`），`--scale-press` / `--scale-press-subtle` 归零为 `1`，`.ello-source-hit` 降级为静态 `1.5px var(--ring)` 细框 |

---

## 6. 业务界面与交互规范索引

各业务模块的界面结构、交互状态机、快捷键表与 API/CLI 契约以 `docs/product/01..13` 为准：

| 视觉表面与交互模块 | 权威纵向规范专篇 |
| :--- | :--- |
| 启动托管、连接配对、离线/401 恢复与 `HostSwitcher` 多机切换 | [01 · 启动托管、连接配对与多机节点](docs/product/01-startup-connection-and-multihost.md) |
| 推开式侧栏、`44px` 面包屑顶栏、三层变焦导航、Bot 分组、`⌘K` 命令面板与全局快捷键 | [02 · 应用壳层、左侧栏文件夹与全局导航](docs/product/02-app-shell-sidebar-and-navigation.md) |
| 三级未读口径、免打扰（DND）、P0 穿透、Dock 角标与原生桌面通知 | [03 · 未读计数、免打扰与原生桌面通知](docs/product/03-unread-dnd-and-notifications.md) |
| Bot 创建/删除/资产转交、原子提案卡与 Bot 配置页（`LiveBotConfigView`） | [04 · Bot 生命周期、原子提案卡与配置页](docs/product/04-bots-offer-and-inspector.md) |
| 四类会话、多模态 `SessionComposer`、右分屏 `/btw`、`PromptContextTab` 与 `Rewind` | [05 · 会话生命周期、多模态输入、上下文透视与时光倒流](docs/product/05-sessions-composer-and-context.md) |
| 3 层工作项树、会话内决策卡、全局唯一「一叠（`LiveDeckOverlay`）」与总控台 `MissionControlPage` | [06 · 工作项树、待你处理与全局总控台](docs/product/06-work-items-needs-you-and-mission-control.md) |
| 三层权限继承与对话流 `.security-surface` 内联审批卡（`ApprovalCallCard`） | [07 · 三层权限体系与对话流内联审批](docs/product/07-permissions-and-inline-approvals.md) |
| 每会话 `1–4` 格二叉树分屏工作台（`SplitWorkbenchCanvas`）、`StageReadyBanner`、代码审阅、Markdown 预览与真 PTY 终端 | [08 · 分屏工作台、自动铺场、代码审阅与真终端](docs/product/08-bot-spaces-code-and-terminal.md) |
| 内置浏览器 6-LRU 原生视口、冻结帧遮挡过渡、圈选批注与人工接力 | [09 · 内置浏览器、同屏自动化与人工接力](docs/product/09-builtin-browser-and-handoff.md) |
| 跨 Bot 邮箱、底部活态委派胶囊 `LiveDelegationPill`、右侧单流围观 `LiveDelegationPeekPane` 与 Swarm 编排 | [10 · 跨 Bot 邮箱与 Swarm 任务编排](docs/product/10-mailbox-and-swarm-orchestration.md) |
| 两层记忆体系、`SOUL.md` 乐观锁与记忆整理撤回 | [11 · 两层记忆体系、人设乐观锁与记忆整理](docs/product/11-layered-memory-and-tidying.md) |
| 常驻工作流、一次性条件等待与外部连接器 | [12 · 常驻工作流、一次性条件等待与外部连接器](docs/product/12-workflows-and-connectors.md) |
| 全页设置 `12+1` 分区目录、内嵌用量页（`LiveUsageSection`）与左下角多供应商额度（`LiveProviderQuota`） | [13 · 全局设置与用量统计中心](docs/product/13-settings-and-usage.md) |

---

## 7. 自动化视觉与无障碍验收门禁

任何修改 `client/` 视觉样式或交互组件的 PR 合入 `dev` 前，必须全部通过以下自动化门禁：

### 7.1 四项无豁免静态 UI 守卫与双主题对比度门禁（`make client-check`）

1. **`src/lib/theme/contrast.test.ts`**：对 `:root`（Light）与 `.dark`（Dark）分别校验全部语义前景与背景组合（**88 组明暗对比度断言**：文本与状态 `>= 4.5:1`，主操作/危险按钮 `>= 4.5:1`，Diff 增删 `>= 4.5:1`，`--input`/`--ring` `>= 3:1`），同时校验 4 级 `z-index`、12 种代表色相 + 中性默认在 `--floor` 底板上的全文本对比度（`>= 4.5:1`），以及 `--paper` / `--paper-inset` 全文本对比度（`>= 4.5:1`）。
2. **`src/components/no-color-literals.test.ts`**：静态扫描全仓非 `components/ui` 业务 `.tsx` 源码，发现任何 `#hex`/`rgb()`/`rgba()`/`oklch()`/`hsl()` 字面量立即阻断。
3. **`src/components/no-sluggish-motion.test.ts`**：静态扫描全仓 `.tsx` 与 CSS 样式表，阻断 `transition-all`、`transition: all`、`ease-in`、裸写 `cubic-bezier()`、`transition-[max-height]`、未授权 `duration-500/700/1000`，并校验 `prefers-reduced-motion: reduce` 原子归零。
4. **`src/testing/no-raw-radius-or-fontsize.test.ts`**：拦截生产 TS/TSX 中新增任何裸像素字号 `text-[Npx]` 或裸像素圆角 `rounded-[Npx]`（全仓零目录豁免，存量清单只减不增）。
5. **`src/testing/no-hardcoded-chinese.test.ts`**：基于 TypeScript AST 扫描全仓生产 TS/TSX，阻断新增任何未接入双语机制的裸写中文（存量已清零）。
6. **`src/app/BotAvatarConsistency.test.tsx`**：验证空 `avatar_ref` 下按 `botId` 解析的回退头像在 `AppSidebar`、`TopBar`、`MissionControlFilterBar`、`MissionControlRow` 四端严格一致。

### 7.2 Storybook 10 双主题与 `axe-core` 无障碍巡检（`make storybook-check`）

执行 `build-storybook` 与 `node scripts/verify-storybook.mjs`：
- 以 6 路并发无头浏览器对全仓全部 **85 份 `*.stories.tsx`** 自动在 **`light` 与 `dark` 双主题**下完整挂载渲染（严禁手工复制重复的 Light/Dark 变体 Story）。
- 硬性放行标准：**`0 pageerror`、`0 console.error`、`0 axe-core` 无障碍违规**。

### 7.3 编译版 Go 全栈 E2E 与 Electron 40 桌面真机走查（L1 / L3）

- **编译版 Go 全栈 Playwright（`./scripts/run-smoke.sh` / `make app-go-e2e`）**：覆盖 10 份 `e2e/*.spec.ts`，验证三层变焦、每会话二叉树分屏、全局一叠、`LiveProviderQuota`、`/settings/usage`、四档视口宽度（`720 / 960 / 1280 / 1600px`）零溢出零裁切、双语切换与实时 SSE 同步。
- **Electron 40 桌面真机冒烟与四象限走查（`./scripts/run-electron-smoke.sh`）**：在打包产物 `file://.../app/dist/index.html` 上验证无框窗口 `44px` 红绿灯垂直居中、冻结帧捕获与原生视口遮挡恢复、四象限（`Dark/Light × 中文/English`）与纯键盘可达性（`F6`、`⌘K`、`⌘↑`/`⌘↓`、`⌘⇧H`/`⌘⇧L`、`⌘[`/`⌘]`、`⌘⇧U`、`Alt+Shift+D`、`Esc`）。
