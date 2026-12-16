# 核心界面模块工程实现指南

> **Agent 速查卡**
> - **源码入口**：输入器基础设施 `client/packages/app/src/lib/composer/`；对话与流式渲染 `src/features/session/`；右侧工作台 `src/features/workspace-panel/`；代码审阅 `src/features/code-review/`；待处理中心 `src/features/mission-control/`；布局与路由保活 `src/app/routes/Root.tsx` & `src/components/layouts/layout-math.ts`；双语钩子 `src/hooks/use-i18n.ts`
> - **与 `DESIGN.md` 分工**：所有像素尺寸、颜色 Token、字号、动效和视觉标准以根目录 [`DESIGN.md`](../../DESIGN.md) 为准；本文聚焦**源码组织、扩展点与关键工程约束**
> - **不可违反的边界**：`client/` **不含 `node-pty`**（真 PTY 全部由 Go `ello-server` 托管）；禁止破坏 `w-0 inert` 路由保活与 `PaneActiveContext`（否则切页会导致快捷键串扰或终端/浏览器重连）；升级 `ello.prefs` 存储版本时必须同步检查 `public/theme-boot.js`
> - **相关文档**：[`DESIGN.md`](../../DESIGN.md)、[前端总览](client-architecture.md)、[数据流与实时同步](data-flow-and-realtime-sync.md)、[Electron 桌面端专篇](desktop-electron.md)
> - **验证命令**：`make client-check`、`make storybook-check`、`./scripts/run-smoke.sh`

---

## 1. 多模态输入器 `Composer`（`src/lib/composer/`）

输入器基础能力抽离在 `src/lib/composer/`，与具体业务页面解耦：

- **TipTap 3 原子 Token**：基于 `@tiptap/react` 3 将 `@mention`、文件引用、代码片段、Skill 与图片占位符（`Image #n`）建模为原子 inline node，退格、选中与撤销均以整体为单位处理，不会留下残缺文本。
- **粘贴解析与序列化**：粘贴图片自动生成 `Image #n` 原子 Token 并关联 `store/composer-drafts.ts` 中的草稿附件，撤销时同步回收附件；发送时统一序列化为纯文本与结构化引用/附件载荷。
- **`@` / `/` 双触发器**：输入 `@` 唤起 Bot / 文件 / 上下文候选，输入 `/` 唤起命令与 `/skill:<name>` 补全，键盘选择在 TipTap 插件层拦截，与外层发送快捷键互不干扰。

---

## 2. 右侧工作台、WebGL PTY 终端与 `@pierre/diffs` 代码审阅

### 2.1 工作台混合标签模型（`src/store/workbench.ts`）

右侧工作台由固定信息页与可动态增删的混合标签页组成，支持 `code`、`browser`、`terminal`、`pr`、`soul`、`fork`、`artifacts` 等面板类型；打开的标签列表持久化至 `localStorage` 并在启动恢复时经白名单清洗，避免无效历史值破坏界面。

### 2.2 真后端 WebGL PTY 终端（零 `node-pty`）

> **架构边界**：`client/` 不包含任何原生 `node-pty` 依赖。全部伪终端进程由 Go `ello-server` 的 `server/pkg/pty/` 托管，前端使用 `@xterm/xterm` 6 + `@xterm/addon-webgl`（配合 `@xterm/addon-fit`、`@xterm/addon-search`、`@xterm/addon-web-links`）完成高性能渲染。

- **连接与鉴权链**：
  1. 调用 `POST /v1/worktrees/:wid/terminals` 在目标 Worktree 创建或复用 PTY；
  2. 先向控制面换取 **30 秒一次性 `stream-ticket`**，再建立 `ws(s)://.../v1/terminals/:tid/ws?ticket=...`（长期 Bearer Token 绝不进入 URL）；
  3. WebSocket 建连后下行接收二进制字节流，双向控制面以 JSON 帧传递 `resize`、`signal` 与 `exit`；
  4. 离线开发、Storybook 与 jsdom 单测环境下自动降级到纯内存模拟终端，不依赖真实后端进程。

### 2.3 `@pierre/diffs` 代码审阅与大文件虚拟滚动

- **结构化代码差异视图**：`features/code-review/` 集成 **`@pierre/diffs`** 与词级对比能力，呈现高可读性的 Unified / Split Diff、Hunk 级暂存/撤销与行级代码批注（`code_comments`）。
- **大文件与长对话虚拟滚动**：大代码文件与对话记录 `Transcript` 均借助 `@tanstack/react-virtual` 做虚拟列表渲染，避免数千行代码或长对话拖垮 DOM 性能。
- **批注与引用回填**：在代码行或 Diff 块中创建的批注既可持久化至后端，也可一键把文件路径与行号范围作为原子引用插入当前会话的 `Composer`。

---

## 3. Mission Control 任务树与共享 `ItemDetailView`

- **跨 Bot 任务总控**：`features/mission-control/` 聚合展示跨 Bot 工作项（`work_items`）层级树、进度环与上游阻塞状态；深层节点进入 `needs_you` 时在可见区突出浮出，避免待人工拍板的事项被折叠忽略。
- **键盘导航与输入法保护**：支持 `j`/`k`/`ArrowDown`/`ArrowUp` 移动焦点、`Enter` 打开详情、`/` 聚焦搜索、`B` 切换 Bot 筛选与 `Esc` 逐级关闭；内置活跃 Pane 检查与中文输入法合成态（`isComposing`）守卫，防止输入时误触快捷键。
- **双端共享 `ItemDetailView`**：右侧工作台面板与 Mission Control 侧滑抽屉共用同一详情组件，跨路由跳转时通过状态接力自动展开目标工作项详情。

---

## 4. 四栏响应钳制、路由保活、双语与零闪烁主题

### 4.1 四档视口钳制与 `w-0 inert` 路由保活

1. **四档无损钳制（`src/components/layouts/layout-math.ts`）**：`computeShellLayout` 按视口宽度实时计算 `AppRail` + 左栏 + 主区 + 右侧工作台的有效宽度，**不覆写用户在 `store/prefs.ts` 保存的拖拽宽度**：
   - `< 768px`（`narrow`）：左右均转为互斥抽屉；
   - `768–1023px`（`compact`）：左右栏互斥，保留主区最小可读宽度；
   - `1024–1279px`（`medium`）：四栏紧凑共存；
   - `>= 1280px`（`wide`）：四栏宽松共存。
2. **对话工作区路由保活（`src/app/routes/Root.tsx`）**：切换至 `/mission-control`、`/workflows`、`/connectors` 或 `/settings` 等全页路由时，对话工作区子树保留在 `w-0` + 原生 `inert` 容器中，并通过 `PaneActiveContext` 广播 `active = false`。切页不销毁终端连接、草稿与滚动位置，同时自动暂停隐藏页的快捷键监听和原生 `WebContentsView` 挂载。

```mermaid
flowchart LR
  Viewport["视口宽度 viewportWidth"] --> Calc["computeShellLayout (layout-math.ts)"]
  Prefs["store/prefs.ts (用户拖拽宽度，永不覆写)"] --> Calc
  Calc --> Tier{"四档视口断点"}

  Tier -->|"< 768px (narrow)"| Narrow["左右均为互斥抽屉"]
  Tier -->|"768-1023px (compact)"| Compact["左右互斥 + 保障主区宽度"]
  Tier -->|"1024-1279px (medium)"| Medium["四栏紧凑共存"]
  Tier -->|">= 1280px (wide)"| Wide["四栏宽松共存"]

  Route{"当前路由类型"}
  Route -->|"对话与空间工作区"| ActivePane["工作区可见 + PaneActiveContext=true"]
  Route -->|"全页视图 (/mission-control /workflows /connectors /settings)"| KeepAlive["工作区挂在 w-0 inert 容器 + PaneActiveContext=false"]
  KeepAlive -.->|"保留 PTY/草稿/滚动，暂停快捷键与原生视图"| ActivePane
```

### 4.2 双语 `useI18n()` 与零闪烁主题链

- **双语 API（`src/hooks/use-i18n.ts` + `src/lib/i18n/`）**：提供强类型字典查找 `t(key, vars?)` 与动态结构化双语对象选取 `pick({ zh, en })`。
- **首帧零闪烁主题链**：`index.html` 在主应用包执行前同步运行 `public/theme-boot.js`，读取 `localStorage` 的 `ello.prefs` 并在首帧前设置 `dark` class、`lang`、`colorScheme` 与根字号；升级偏好版本号时必须同步维护该脚本。
