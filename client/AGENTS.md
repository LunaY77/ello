# Client 开发规范（`client/`）

本文件适用于 `client/` pnpm workspace 下的 `@ello/desktop-contract`、`@ello/desktop-electron` 与 `@ello/app` 三个内部包。客户端定位为运行在 Go 控制面 `ello-server`（默认 `~/.ello` 与 `127.0.0.1:18421`）之上的薄 GUI 投影：不嵌入本地 SQLite、不引入 `node-pty`、不在前端维护业务状态机或后台重试循环。

- **横向架构与 SOP**：[前端架构总览](../docs/frontend/client-architecture.md) · [前端数据流与实时同步](../docs/frontend/data-flow-and-realtime-sync.md) · [Electron 40 桌面端实现](../docs/frontend/desktop-electron.md) · [前端测试与排障手册](../docs/sop/frontend-testing-and-debugging.md) · [前端视觉设计规范 `DESIGN.md`](../DESIGN.md)
- **纵向特性技术方案**：[`docs/features/01..13`](../docs/README.md)（重点关联：[02 · 壳层与导航](../docs/features/02-app-shell-navigation-and-shortcuts.md)、[04 · Bot 四页签概览](../docs/features/04-bots-lifecycle-offer-and-overview.md)、[06 · 扁平工作项与一叠](../docs/features/06-work-items-decisions-and-deck.md)、[08 · 分屏工作台](../docs/features/08-workbench-code-and-terminal.md)、[09 · 网页预览板](../docs/features/09-web-preview-and-external-automation-skills.md)、[13 · 八分区设置与用量](../docs/features/13-settings-usage-and-provider-quota.md)）

---

## 1. 三包结构与真实目录分层

```text
client/packages/
├── desktop-contract/src/          共享零运行时开销 IPC 契约（34 条 DesktopInvokeMap + 10 条 DesktopEventMap，ESM/CJS 双产出）
├── desktop-electron/src/          Electron 40.10.6 主进程：服务发现与托管自启、双 Preload 零外链沙箱、6 元组 TokenStore、
│                                  Uint8Array 零 Base64 API 代理、WebContentsView 6-LRU + 250ms 冻结帧 + 双层本地围栏、CDP 租约
└── app/src/
    ├── app/                       入口、AppProvider、createHashRouter 8 条路由（Root / SessionWorkbench / SessionTopBarActions）与全局快捷键
    ├── components/
    │   ├── layouts/chrome/        推开式侧栏（72px/272px AppSidebar）、44px 面包屑顶栏（TopBar）、单轨 272px SettingsNav
    │   ├── provider-quota/        左下角多供应商实时额度组件（LiveProviderQuota / ProviderQuotaPopover）
    │   ├── bot-avatar/            9 枚 192x192 PNG 预设头像、FNV-1a 确定性回退、白名单校验与 OKLCH 主色提取（avatar-hue.ts）
    │   └── announcer/ diff/ motion/ status/ theme/ ui/*   无业务归属的通用原语
    ├── features/                  14 个业务域包；每个包的 index.ts 是其唯一跨包公开出口
    │   ├── approvals/             全局唯一一叠（LiveDeckOverlay / DeckDialog）、会话内原位决策卡（LiveDecisionCard / SessionTasksBar /
    │   │                          ScrolledAwayDecisionPill）与 .security-surface 审批卡（ApprovalCallCard / SoulEditProposalCard）
    │   ├── automations/           常驻自动化规则、一次性条件等待与运行记录抽屉（AutomationsView）
    │   ├── bots/                  Bot 配置与记忆编辑器（LiveBotConfigView：通用 / 引擎 / 权限 / 两层记忆 / SOUL.md / 连接器）
    │   ├── code-review/           文件树抽屉、代码阅读器与 @pierre/diffs 行级批注（CodeBrowserPanel）
    │   ├── connection/            代际隔离 ConnectionSession、ChangeSyncBridge、SessionStreamService、HostSwitcher 与 Query Hooks
    │   ├── connectors/            飞书、QQ、GitHub 连接器管理（ConnectorsView）
    │   ├── home/                  首页所有 Bot 泳道画布（LiveAllBotsCanvas）、AttentionShortcutStrip、NewBotDialog、0ms ⌘K 命令面板
    │   ├── mission-control/       全局扁平工作项纯列表分诊台（MissionControlPage，居中 max-w-[1000px]，点击仅聚焦唤起一叠）
    │   ├── notifications/         未静音未读口径、免打扰判定与原生桌面通知定位（NotificationHost）
    │   ├── session/               对话流（SessionView）、纯净多模态输入器（SessionComposer）、底部委派胶囊（LiveDelegationPill）与单流围观（LiveDelegationPeekPane）
    │   ├── sessions/              单 Bot 四页签概览页（LiveBotOverviewPage：chats | items | memory | about）、静态缩略图卡与会话/工作树弹窗
    │   ├── settings/              全页 8 活跃分区设置中心（SettingsPage + 5 兼容路由别名 + 跨分区全文搜索）、快捷键面板、AgySignInCard
    │   ├── usage/                 内嵌于 /settings/usage 的宽幅用量统计（LiveUsageSection：趋势、44 周热力图、模型结构与限额）
    │   └── workspace-panel/       1-4 格二叉树分屏画布（SplitWorkbenchCanvas）、/btw 旁问（LiveSideQuestionPane）、BrowserTab、TerminalTab、Markdown 与上下文透视
    ├── lib/                       openapi-fetch 传输层与 10 域客户端、35/35 双语错误映射（errors.ts）、桌面桥接、i18n、主题、keymap
    ├── store/                     8 个全局扁平 Zustand Store + 纯函数二叉树布局引擎（workbench-layout.ts & workbench-space-sync.ts）
    └── hooks/  utils/  config/  testing/
```

---

## 2. 单向依赖与跨进程安全边界

```text
app  ──▶  features/* (跨包仅限导入顶层 @/features/<name>)  ──▶  components / hooks / lib / store / utils / config
```

1. **ESLint 单向依赖硬拦截**：`no-restricted-imports` 阻断一切 `@/features/*/*` 深层路径；`import-x/no-restricted-paths` 阻断共享层（`components`/`hooks`/`lib`/`store`/`utils`/`config`）反向导入 `features` 或 `app`，阻断 `lib/` 反向导入 `store/`，并阻断 `src/testing/**` 进入生产包。
2. **Electron IPC 五处同步与沙箱校验**：主窗口开启 `sandbox: true`、`contextIsolation: true`、`nodeIntegration: false`，生产 Preload 经 `finalize-preload.mjs` 内联打包为零外链单文件 `dist/preload-entry.cjs`。任何 IPC 通道变更必须在同一提交同步更新 `@ello/desktop-contract`、`desktop-ipc.ts`（每条 handler 强制经 `assertTrustedMainRendererSender` 校验 `sender === mainWindow.webContents` 且 `senderFrame === mainFrame`）、`preload.ts`、`preload-entry.ts` 与 `app/src/lib/desktop/`。
3. **凭据与二进制直传代理**：明文 Bearer Token 严禁进入 `localStorage`、Zustand 或渲染进程 IPC 返回值；桌面端由主进程 `DesktopTokenStore`（本机 `api.token` 6 元组 stat 缓存 + 远端按 `profileId` 隔离的 `safeStorage` 钥匙串 `.enc`）托管，并经 `DesktopApiProxy` 以 **`Uint8Array` 零 Base64 Structured Clone** 直传 HTTP 响应体与 SSE 流分片。

---

## 3. 八条路由、每主机 `QueryClient` 与 14 个 Zustand Store

- **8 条注册路由与保活机制（`createHashRouter`）**：
  - **三层变焦**：`/`（`LiveAllBotsCanvas`）↔ `/b/:botId?tab=chats|items|memory|about`（**单 Bot 4 页签 `LiveBotOverviewPage`**，无右栏检查器；`chats` 缩略图仅消费 `SessionView` 列表投影字段，零 `/records` 请求；`memory` 与 `about` 直接内嵌 `LiveBotConfigView`）↔ `/s/:sessionId`（`SessionWorkbench` + `SplitWorkbenchCanvas`）；
  - **全局与设置路由**：`/new`、`/mission-control`、`/automations`、`/connectors`、`/settings/:tab?`（**8 个活跃侧栏分区**：工作台 `general`/`appearance`/`terminal`/`workspaces`/`engines` + 服务与用量 `notifications`/`usage`/`connections`；以及 **5 个向后兼容路由别名**：`shortcuts`/`search` → `general`，`models`/`agents` → `engines`，`status` → `connections`）；
  - **恒定 DOM 槽位保活**：`Root.tsx` 将 `SessionWorkbench` 固定在恒定树位置，离开 `/s/:sessionId` 时仅置 `w-0 h-0 inert` 并通知 `PaneActiveContext` 摘除原生 `WebContentsView`，返回时瞬时恢复 WebGL 终端与分屏现场。
- **服务端状态与双通道 SSE**：
  - 每次连接或切换主机递增 `epoch`，新建独占 `ConnectionSession` 与 `QueryClient`（`staleTime: Infinity`、`refetchOnWindowFocus: false`）并立即 `abort()` 销毁旧会话防串号；
  - **Global Delta SSE**（`change-sync-bridge.ts`）按单调 `revision` 原地修补或定向失效受影响 QueryKey（含 `run.activity` 零额外 SSE 驱动委派胶囊、`workbench.command` 自动铺场、`ui.navigate` 焦点导航及 `resync_required` 追平）；
  - **Per-Session SSE** 写入 `store/stream-buffer.ts`，对高频 `text.delta`/`thinking.delta`/`tool.delta` 按 `requestAnimationFrame`（`<= 60fps`）合帧渲染，控制与终态事件同步直冲 FIFO 并在终态拉取 `GET /v1/sessions/:sid/records` 原子替换缓冲。
- **14 个 Zustand Store 精确清单（8 全局 + 6 局部）**：
  - **`src/store/` 8 个全局 Store**：`connection.ts`（连接状态机与待发映射，纯内存）、`prefs.ts`（`localStorage['ello.prefs']`，schema `VERSION = 6`，变更须同步 `public/theme-boot.js`）、`overlays.ts`（弹窗、全局一叠队列、设置分区与 `nativeBrowserOccludedCount`，纯内存）、`nav-history.ts`（100 条历史栈与防重守卫，纯内存）、`composer-drafts.ts`（会话草稿与附件 URL 回收，纯内存）、`delegation-visibility.ts`（`localStorage['ello.session.delegationVisibility']` 按主机隔离 120 条 LRU）、`stream-buffer.ts`（60fps 合帧流式缓冲，纯内存）、`workbench.ts`（配纯函数 `workbench-layout.ts` 与 `workbench-space-sync.ts`，4 格上限 / 最小 `320×200px` / 主对话页签保护，200ms 防抖存 `localStorage['ello.workbench.spaces.v3']`）；
  - **6 个局部 Store**：`announce-store.ts`（无障碍播报）、`chrome-shell-state.ts`（侧栏瞬时悬停锁展）、`side-chat-store.ts`（`/btw` 旁问态）、`transcript-state.ts`（记忆整理与工具折叠态）、`workbench-worktrees.ts`（侧栏过滤偏好）、`pty-store.ts`（单终端标签内 4 子窗格分屏）；另配非 Zustand 纯内存 32-LRU Map `browser-session-store.ts`。

---

## 4. 视觉设计系统、6 项自动化 UI 守卫与 81 份 Storybook 门禁

1. **视觉与双语硬规则（详见 [`DESIGN.md`](../DESIGN.md)）**：
   - macOS `44px` 顶栏配 `{ x: 12, y: 14 }` 红绿灯（`54px` 集群占 `x: 12..66px`，在 `72px` 收起侧栏内留白 `6px`）；暗色主纸面 `--paper: #1a1a1d`，阴影 `--paper-lift`，一叠原话定位闪烁 `.ello-source-hit`（`1.6s`）；
   - 严禁在高度 `> 20px` 的容器铺设任何琥珀色底；`BotAvatar` 仅代表归属（会话来源标一律用单色线条图标）；具体 Bot 名称零 `@` 前缀；控件下方零灰色说明副行；零后端字段外泄与零假开关；所有可见文案经 `useI18n()` 双语输出；
   - 浮层、一叠、侧栏动画与分屏拖拽期间必须通过 `useNativeBrowserOcclusion(active)` 触发 `250ms` JPEG 85 冻结帧过渡避让原生 `WebContentsView`。
2. **6 项自动化静态 UI 守卫（随 `make client-check` 强制运行）**：
   - `src/lib/theme/contrast.test.ts`：**88 组 Light/Dark WCAG AA 对比度断言** + 4 级 `--z-*` + 12 色相 OKLCH `[data-bot-floor]` + `--paper`/`--paper-inset` + `.security-surface`；
   - `src/components/no-color-literals.test.ts`：业务 `.tsx` 零硬编码颜色字面量；
   - `src/components/no-sluggish-motion.test.ts`：阻断 `transition-all`、`ease-in`、裸 `cubic-bezier()`、`transition-[max-height]`、未授权长时动画，并校验 `prefers-reduced-motion: reduce` 强制 `0s !important`；
   - `src/testing/no-raw-radius-or-fontsize.test.ts`：全仓无豁免拦截新增 `text-[Npx]` / `rounded-[Npx]`；
   - `src/testing/no-hardcoded-chinese.test.ts`：TS AST 扫描阻断未接入双语的裸写中文；
   - `src/app/BotAvatarConsistency.test.tsx`：跨 4 个核心壳层组件校验空 `avatar_ref` 确定性回退一致。
3. **测试分流与 Storybook 81 份套件**：
   - `vitest.config.ts` 自动将无 pragma 的 `.test.ts` 分流至零 DOM 的 `node` Project，将 `.test.tsx` 与声明 `@vitest-environment jsdom` 的 `.test.ts` 分流至 `jsdom` Project（全仓 `client/` 共 **179 份**单测，零固定 `sleep`）；
   - 全仓维护 **81 份 `*.stories.tsx`**，严禁手工复制 Light/Dark 重复变体，由 `make storybook-check` 6 路并发无头 Chromium 自动巡检双主题渲染与 `axe-core`（`0 pageerror`、`0 console.error`、`0 axe-core` 违规）。

---

## 5. 常用命令速查

```bash
# 在仓库根目录执行
make client-check                              # typecheck + ESLint + Prettier + 179 份双池 Vitest（含 6 项 UI 守卫）+ 三包构建
make storybook-check                           # 6 路并发无头 Chromium 巡检全部 81 份 *.stories.tsx Light/Dark 双主题 + axe-core
make app-go-e2e                                # 隔离 ELLO_HOME + 编译版 Go ello-server + MockOpenAIServer 全量 10 份 Playwright Web E2E
./scripts/run-electron-smoke.sh                # 打包态 Electron 40（file:// 零 Vite）+ 非 18421 动态端口真实窗口冒烟

# 在 client/ 下执行日常开发
pnpm install
pnpm --filter @ello/app gen:api                # 从 ../docs/openapi.json 重新生成 src/lib/api/schema.d.ts
pnpm desktop:dev                               # 启动 Electron 40 桌面开发态（自动发现 ~/.ello/run/server.json 或托管自启 :18421）
pnpm --filter @ello/app dev                    # 启动纯 Web 开发服务器（http://127.0.0.1:5173）
pnpm --filter @ello/app storybook              # 启动本地 Storybook 10（http://127.0.0.1:6006）
```
