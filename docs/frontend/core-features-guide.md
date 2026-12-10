# 核心界面模块工程实现指南

> **Agent 速查卡**
> - **源码入口**：输入器基础设施 `client/packages/app/src/lib/composer/`；对话与输入 `src/features/session/`；右侧工作台 `src/features/workspace-panel/`；代码审阅 `src/features/code-review/`；待处理中心 `src/features/mission-control/`；布局与路由保活 `src/app/routes/Root.tsx` & `src/components/layouts/layout-math.ts`；双语钩子 `src/hooks/use-i18n.ts`
> - **与 `DESIGN.md` 分工**：所有像素、颜色 Token、字号、动效和视觉规范以根目录 [`DESIGN.md`](../../DESIGN.md) 为唯一事实源；本文只讲**源码结构、扩展点与隐性工程约束**
> - **不可违反的边界**：`client/` **没有 `node-pty`**（真 PTY 全部由 Python `ello serve` 托管）；禁止破坏 `w-0 inert` 路由保活与 `PaneActiveContext`（否则切页会触发快捷键串扰或终端/浏览器重连）；改 `ello.prefs` 版本号时必须同步更新 `public/theme-boot.js`
> - **相关文档**：[`DESIGN.md`](../../DESIGN.md)、[前端总览](client-architecture.md)、[数据流与实时同步](data-flow-and-realtime-sync.md)、[Electron 桌面端专篇](desktop-electron.md)
> - **验证命令**：`make client-check`、`make storybook-check`、`./scripts/run-smoke.sh`

---

## 1. 单聊与群聊共享的 `Composer` 架构

输入器基础设施抽离在 `src/lib/composer/`（不依赖具体 feature），由单聊对话页与多 Bot 群聊室共同复用：

- **Tiptap 原子 Token（`token-node.ts`、`types.ts`）**：基于 `@tiptap/react` 3 将 `@mention`、文件引用、代码片段、Skill 与图片占位符（`Image #n`）建模为原子 inline node，退格或选中时按整体操作，避免半截残留。
- **粘贴解析与序列化（`paste-parser.ts`、`serializer.ts`）**：粘贴图片自动生成 `Image #n` 原子 Token 并绑定草稿附件，`Cmd+Z` Undo 同步回滚 Token 与附件列表；提交时由 `serializer.ts` 将编辑器文档统一序列化为纯文本 + 结构化附件/引用元数据。
- **`@` / `/` 双触发器（`suggest.ts`）**：输入 `@` 唤起 Bot / 文件 / 上下文候选，输入 `/` 唤起命令或 Skill 候选，键盘上下选择与回车确认均在 Tiptap 插件层截获，不与外层发送快捷键冲突。
- **群聊复用契约**：单聊与群聊共享同一套 `Composer` 渲染与附件状态流，通过 `capabilities.ts` 与 `permissions.ts` 声明不同场景下允许的触发器与提交模式（如群聊启用 `@bot` 路由解析、隐藏仅单聊可用的队列操作）。

---

## 2. 右侧工作台、真后端 PTY 终端与代码审阅

### 7 种 `PanelTabKind` 混合标签模型

右侧工作台定义在 `src/store/ui/slices/workbench/initial-state.ts`，严格收敛为 7 种动态标签类型（`VALID_PANEL_TAB_KINDS`）：

`code` | `browser` | `terminal` | `pr` | `soul` | `fork` | `artifacts`

左侧固定信息页（`info`）与右侧动态标签（`+` 启动器新建、可关闭、启动时从 `localStorage` 的 `ello.workbench.tabs` 恢复并经白名单清洗）共同组成工作台。

### 真后端 PTY 终端（明确无 `node-pty`）

> **架构红线**：前端工程 `client/` **完全没有引入 `node-pty`**。真正的伪终端进程由 Python `ello serve` 在服务端托管，前端仅负责 `@xterm/xterm` 6 渲染与 WebSocket 传输。

- **连接与鉴权链（`workspace-panel/model/pty-transport.ts`、`PtyTerminalPane.tsx`）**：
  1. 先调用 `POST /v1/worktrees/{wid}/terminals` 在目标 Worktree 创建或复用 PTY；
  2. 通过 `ApiClient` 签发 **30 秒一次性短票据**，拼接 `ws(s)://.../v1/terminals/{tid}/ws?ticket=...`（绝不在 URL 暴露长期 Bearer Token）；
  3. WebSocket 建立后，下行接收二进制 UTF-8 终端输出帧，双向控制面通过 JSON 帧传递 resize、信号等事件；
  4. 关闭含活跃进程的终端标签前触发防误关确认。
- **离线降级（`mock-zsh.ts`）**：在无真实 PTY 后端的离线开发、Storybook 或 jsdom 单测环境下，`pty-transport.ts` 自动降级到纯内存 `createMockZshSession`，保证界面交互与测试无需依赖真终端。

### 代码浏览、500 行虚拟滚动与批注引用

- **大文件虚拟滚动（`features/code-review/components/CodeBrowserPanel.tsx`）**：当文件超过 **`VIRTUALIZE_LINE_THRESHOLD = 500`** 行时自动切换虚拟列表渲染（配合 `VIRTUAL_OVERSCAN_ROWS = 30` 缓冲区），避免大文件撑爆 DOM；对话记录 `Transcript.tsx` 同样使用 `@tanstack/react-virtual` 做虚拟滚动。
- **批注与引用回填**：在代码行或 Diff 块中发起的批注与引用，既可通过 `code_comment` 持久化到后端，也可一键把路径+行号范围作为原子引用写入当前会话的 `Composer`。

---

## 3. Mission Control 二层树与双端共享 `ItemDetailView`

- **二层树与深层 `needs_you` 置顶投影**：Mission Control（`features/mission-control/`）展示最多两层任务树（父工作项 → 子工作项）；当更深层级出现 `needs_you` 状态项时，前端投影层会将其置顶浮出到可见区，确保需要人工拍板的事项不被折叠淹没。
- **5 重键盘守卫（`MissionControlPage.tsx` `evaluateKeyboardGuard`）**：支持 `j`/`k`/`ArrowDown`/`ArrowUp` 移动焦点、`Enter` 打开详情、`/` 聚焦搜索、`B` 开关 Bot 筛选、`Esc` 逐级关闭浮层/详情；通过 5 重守卫（是否处于活跃 Pane、是否正在中文输入法合成 `isComposing`、焦点是否在输入控件/`contentEditable`、修饰键判断、详情抽屉内优先 `Esc` 失焦再关抽屉）杜绝误触快捷键。
- **双端共享 `ItemDetailView`（`panel` vs `drawer`）**：右侧工作台的 `ItemsPanel` 以 `panel` 模式内嵌渲染，Mission Control 以侧滑 `drawer` 模式渲染，两者共享同一组件。跨路由跳转时（例如从 Mission Control 点进某条 Item 对应的 Bot 对话），通过 `store/ui` 的 `pendingItemDetailId` 接力：切到目标 Bot 路由后，右侧工作台自动消费该 ID 并展开对应工作项详情。

---

## 4. 四栏响应钳制、路由保活、双语与零闪烁主题

### `AppShell` 四栏钳制与 `w-0 inert` 路由保活

1. **四档无损钳制（`src/components/layouts/layout-math.ts`）**：`computeShellLayout` 按视口宽度实时计算四栏（`AppRail` 40px + 左栏 `Sidebar` + 主区 `Main` + 右侧工作台 `RightPanel`）的有效宽度，**绝不覆写用户持久化在 `store/prefs` 中的偏好宽度**：
   - `< 768px`（`narrow`）：左右均变为互斥 Sheet 抽屉；
   - `768–1023px`（`compact`）：左右强制互斥（按 `lastActiveSide` 决定保留哪一侧），`Main >= 360px`；
   - `1024–1279px`（`medium`）：四栏共存，左栏 `200..260px`，右栏 `320..400px`，`Main >= 360px`；
   - `>= 1280px`（`wide`）：四栏宽松共存，左栏 `200..360px`，右栏 `320..760px`，`Main >= 380px`。
2. **Bots 对话区路由保活（`src/app/routes/Root.tsx`）**：当用户从对话页切往 `/mission-control`、`/workflows`、`/connectors` 或 `/settings` 时，`Root.tsx` 用 `lastBotsOutletRef` 缓存最近一次 Bots 工作区子树，并将其容器设为 `w-0` + 原生 `inert` 属性，同时经 `PaneActiveContext` 向下广播 `active = false`。这样既保留了终端连接、滚动位置与未提交草稿，又让后台保活的 `BrowserTab`、`TerminalTab` 与快捷键监听器自动暂停响应，切回时零延迟恢复。

```mermaid
flowchart LR
  Viewport["视口宽度 viewportWidth"] --> Calc["computeShellLayout (layout-math.ts)"]
  Prefs["store/prefs (用户拖拽宽度，永不覆写)"] --> Calc
  Calc --> Tier{"四档视口断点"}

  Tier -->|"< 768px (narrow)"| Narrow["左右均为互斥 Sheet 抽屉"]
  Tier -->|"768-1023px (compact)"| Compact["左右互斥 (lastActiveSide) + Main >= 360px"]
  Tier -->|"1024-1279px (medium)"| Medium["四栏共存 (Sidebar 200-260 / Right 320-400)"]
  Tier -->|">= 1280px (wide)"| Wide["四栏宽松 (Sidebar 200-360 / Right 320-760)"]

  Route{"当前路由类型"}
  Route -->|"Bots 工作区 (/ /new /b /g /s)"| ActivePane["Bots 子树可见 + PaneActiveContext=true"]
  Route -->|"全页路由 (/mission-control /workflows /connectors /settings)"| KeepAlive["lastBotsOutletRef 挂在 w-0 inert 容器 + PaneActiveContext=false"]
  KeepAlive -.->|"保持 PTY/草稿/滚动不销毁，暂停快捷键与原生视图"| ActivePane
```

### 双语 `useI18n()` 与零闪烁主题链

- **双语双轨 API（`src/hooks/use-i18n.ts` + `src/lib/i18n/`）**：`useI18n()` 暴露 `locale`、`setLocale` 与两个读取函数：
  - `t(key, vars?)`：读取字典内强类型文案键（`MessageKey`）；
  - `pick({ zh, en })`：针对后端动态返回或局部结构化双语对象（`LocalizedText`）按当前 `locale` 择优取值。
- **零闪烁首帧主题链**：`index.html` 在加载应用 JS 前同步执行 `public/theme-boot.js`，直接解析 `localStorage` 中的 `ello.prefs`（兼容 `version` 3/4/5），立即写入 `document.documentElement` 的 `dark` class、`lang`、`colorScheme` 与（Electron 下）根 `fontSize`。因此**凡升级 `store/prefs` 的 `VERSION` 或变更 `PREFS_KEY`，必须同步更新 `public/theme-boot.js`**。
