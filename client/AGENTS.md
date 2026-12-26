# Client 开发规范（`client/`）

本文件适用于 `client/` pnpm workspace 下的 `@ello/desktop-contract`（跨进程 IPC 契约）、`@ello/desktop-electron`（Electron 40 桌面主进程）与 `@ello/app`（React 19 + React Compiler 1.0 Web/桌面渲染层）。客户端作为薄 GUI 投影，仅通过 Go `ello-server`（默认 `~/.ello` 与 `127.0.0.1:18421`）的 HTTP/SSE/WS 接口通信，不直接读写 SQLite 或本地会话 JSONL。
- **关联文档**：[前端架构总览](../docs/frontend/client-architecture.md) · [Electron 40 桌面端实现](../docs/frontend/desktop-electron.md) · [前端数据流与实时同步](../docs/frontend/data-flow-and-realtime-sync.md) · [前端测试与调试手册](../docs/sop/frontend-testing-and-debugging.md) · [`DESIGN.md`](../DESIGN.md)

---

## 1. 包结构与真实目录分层

```text
client/packages/
├── desktop-contract/src/          共享 IPC 通道常量、载荷类型与运行时桥接声明（含冻结帧捕获通道）
├── desktop-electron/src/          Electron 40 主进程、双 Preload 沙箱桥、服务自启、6-LRU 原生视口池与 HostBridge
└── app/src/
    ├── app/                       应用入口、AppProvider、HashRouter 路由拼装（Root / SessionWorkbench / SessionTopBarActions）与全局快捷键
    ├── components/
    │   ├── layouts/chrome/        推开式侧栏（AppSidebar / LiveAppSidebar）、44px 顶栏（TopBar / LiveTopBar）、SettingsNav、ToggleSidebarButton
    │   ├── provider-quota/        左下角多供应商额度组件（LiveProviderQuota / ProviderQuotaPopover / ProviderQuotaTrigger）
    │   ├── bot-avatar/            9 枚预设头像、安全白名单与 OKLCH 主色提取（avatar-hue.ts）
    │   ├── diff/  motion/  status/  theme/  ui/*   Radix UI 基础原语与无业务归属通用组件
    ├── features/                  14 个业务领域包；每个 feature 的 index.ts 是其唯一对外出口
    │   ├── approvals/             components/{decision,deck}/（会话内决策卡 LiveDecisionCard / SessionTasksBar / ScrolledAwayDecisionPill 与全局唯一一叠 LiveDeckOverlay / DeckDialog）及 components/ 平级审批卡（ApprovalCallCard / SoulEditProposalCard）
    │   ├── bots/                  Bot 配置视图（BotConfigView / LiveBotConfigView：通用 / 引擎 / 权限 / 记忆 / SOUL / 连接器）
    │   ├── code-review/           代码阅读器（CodeBrowserPanel）与文件树抽屉
    │   ├── connection/            ConnectionSession、ChangeSyncBridge、SessionStreamService、HostSwitcher
    │   ├── connectors/            飞书、QQ 与 GitHub 连接器管理
    │   ├── home/                  所有 Bot 总览画布（AllBotsCanvas / LiveAllBotsCanvas）、NewBotDialog、CommandPaletteDialog
    │   ├── mission-control/       全局工作项分诊台（MissionControlPage / MissionControlFilterBar / MissionControlRow）
    │   ├── notifications/         三级注意力过滤、免打扰判定与原生桌面通知分发
    │   ├── session/               components/transcript/（对话时间线）、components/composer/（纯净 SessionComposer）、components/delegation/（底部活态委派胶囊 LiveDelegationPill 与 LiveDelegationPopover）及平级 SessionView / NewSessionView
    │   ├── sessions/              components/overview/（单 Bot 概览三页签 LiveBotOverviewPage / BotOverviewPage / SessionThumbnailCard）及 components/ 下管理弹窗（CreateWorktreeDialog / SessionHandoverDialog）
    │   ├── settings/              全页 12+1 设置中心（SettingsPage）与 12 个设置分区
    │   ├── usage/                 内嵌用量分析页（LiveUsageSection / UsageSection：趋势、44 周热力图、供应商占比、限额与明细表）
    │   ├── automations/           常驻自动化与一次性条件等待管理
    │   └── workspace-panel/       components/workbench/（每会话二叉树分屏画布 SplitWorkbenchCanvas、/btw 旁问 LiveSideQuestionPane）及 components/ 下平级 BrowserTab / TerminalTab / MarkdownRichPreview / PromptContextTab / StageReadyBanner
    ├── lib/                       跨业务基础设施（openapi-fetch 客户端、桌面桥接、i18n、主题、快捷键、导航）
    ├── store/                     8 个扁平 Zustand Store + 纯函数布局/同步引擎 workbench-layout.ts & workbench-space-sync.ts
    └── hooks/  utils/  config/  testing/
```

---

## 2. 单向依赖与跨进程同步铁律

```text
app  ──▶  features/* (跨包仅限引用对方 index.ts)  ──▶  components / hooks / lib / store / utils / config
```

- **模块边界强拦截**：feature 之间严禁深挖彼此内部子文件（`no-restricted-imports` 硬拦截 `@/features/*/*`）；feature 不导入 `app`；共享层（`components`、`hooks`、`lib`、`store`、`utils`、`config`）严禁反向导入 `features` 或 `app`；`lib/` 不反向导入 `store/`。`testing/` 仅用于测试与 Story，绝不进入生产构建产物。上述边界由 ESLint `import-x/no-restricted-paths` 强制阻断。
- **路由层组合**：跨 feature 组合界面统一在 `app/routes/*`（`Root.tsx`、`SessionWorkbench.tsx`、`Index.tsx`、`Bot.tsx`、`Settings.tsx`）通过 props/slots 拼装，不在一个 feature 内直接耦合另一个重业务面板。
- **Electron IPC 同步铁律**：在 `sandbox: true` 下新增、删除或修改任何桌面 IPC 通道（如 `browserCaptureFreezeFrame` / `ello:desktop:browser:capture-freeze-frame`）时，必须在同一提交内同步更新 `@ello/desktop-contract`、`desktop-electron/src/desktop-ipc.ts`、`src/preload.ts`、单文件自包含入口 `src/preload-entry.ts` 以及渲染层 `app/src/lib/desktop/`。

---

## 3. 路由模型、状态边界与实时同步

- **三层变焦与全页路由（`createHashRouter`，路径集中于 `src/config/paths.ts`）**：
  - `/`（`LiveAllBotsCanvas`）↔ `/b/:botId?tab=chats|items|about`（`LiveBotOverviewPage`）↔ `/s/:sessionId`（`SessionWorkbench` + `SplitWorkbenchCanvas`）；
  - 全局页面：`/new`、`/mission-control`（`MissionControlPage`）、`/automations`、`/connectors`、`/settings/:tab?`（13 个分区含 `/settings/usage` 渲染 `LiveUsageSection`）。
  - 根壳层 `Root.tsx` 统一挂载 `LiveAppSidebar`、`LiveTopBar`、`LiveProviderQuota`、`LiveDeckOverlay` 与 `StageReadyBanner`；离开 `/s/:sessionId` 切往其他路由时，当前会话分屏工作台在恒定树位置以 `w-0 h-0 inert` 保活，返回瞬时恢复现场。
- **服务端状态唯一归属**：所有服务端实体均由当前 `ConnectionSession` 独占的 TanStack `QueryClient`（`staleTime: Infinity`、`refetchOnWindowFocus: false`）托管；切换主机或断开连接时立即中止旧流并销毁旧 `QueryClient`，彻底杜绝跨主机串台与组件私自轮询。
- **双通道实时同步**：
  - **通道一（Global Delta SSE）**：`ChangeSyncBridge` 从 `bootstrap.latest_change_seq` 起步订阅 `GET /v1/events/stream`（断流走 `GET /v1/events/changes` 追平），原地修补实体缓存、即时更新 `run.activity` 委派实况，并驱动 `workbench-command-dispatcher` 执行跨工作台铺场与租约清场；
  - **通道二（Per-Session SSE）**：`SessionStreamService` 订阅 `GET /v1/sessions/:sid/stream` 写入 `store/stream-buffer.ts`，流式工具事件实时驱动内存草稿，到达终态时以 `GET /v1/sessions/:sid/records` 权威落盘记录对齐（增量游标循环追平 `has_more_after`，收到 `resync_required` 重置并全量对齐基线）。
- **纯客户端扁平 Zustand Store（`src/store/`）**：
  - **`connection.ts`**：连接握手状态机、目标地址与离线/吊销原因（纯内存，严禁存 Token）；
  - **`stream-buffer.ts`**：按会话组织的流式增量与待发幂等对账队列（纯内存）；
  - **`composer-drafts.ts`**：按会话隔离的未发草稿与图片附件引用（淘汰/清空自动 `URL.revokeObjectURL`）；
  - **`delegation-visibility.ts`**：父会话委派条目可见性过滤、新轮次翻篇水位线与 120 条有界 LRU（按主机隔离持久化于 `localStorage['ello.session.delegationVisibility']`）；
  - **`prefs.ts`**：主题、语言、字号缩放、Bot 底色微光（`botFloor` 对应 `[data-bot-floor]`）、侧栏折叠态、免打扰、主机书签与终端偏好（持久化于 `localStorage['ello.prefs']`，更新字段时同步 `public/theme-boot.js`）；
  - **`overlays.ts`**：全局弹窗、全局唯一 `deck` 队列与状态、全页设置目标分区与返回路径、原生浏览器遮挡引用计数及动作请求序号（纯内存）；
  - **`workbench.ts`**（配合纯函数布局/同步引擎 **`workbench-layout.ts`** 与 **`workbench-space-sync.ts`**）：唯一每会话二叉树分屏布局真源 `spacesByKey`（上限 `4` 格、单格最小 `320 × 200px`、受保护主对话叶节点不可关闭）、纯函数派生 Selector、工具标签元数据与有界 LRU 折叠/滚动记录；
  - **`nav-history.ts`**：顶栏 `← / →` 最多 `100` 条应用内路由历史栈（纯内存）。
  - 组件内统一使用细粒度 selector `useXxxStore((s) => s.field)`，组件树外使用 `getXxxState()` / `getXxxActions()`。
- **凭据安全隔离**：Bearer Token 严禁写入 `localStorage` 或任何 Zustand Store；桌面端由主进程经防 TOCTOU 本机 `api.token` 读取与 `safeStorage` 系统钥匙串管理，纯 Web 端仅存标签页内存。

---

## 4. 四项无豁免静态 UI 守卫、视觉约束与双语规范

1. **4 项无目录豁免静态守卫（`make client-check` 强制拦截）**：
   - `src/components/no-color-literals.test.ts`：禁止业务 `.tsx` 出现硬编码颜色字面量；
   - `src/components/no-sluggish-motion.test.ts`：禁止 `transition-all` / `transition: all`、`ease-in`、源码外裸 `cubic-bezier()`、`transition-[max-height]` 与未授权 `duration-500/700/1000`，校验减动效归零；
   - `src/testing/no-raw-radius-or-fontsize.test.ts`：禁止新增裸像素字号 `text-[Npx]` 或裸像素圆角 `rounded-[Npx]`（全仓零目录豁免，存量只减不增）；
   - `src/testing/no-hardcoded-chinese.test.ts`：TS AST 扫描拦截任何未接入双语的裸写中文（存量已清零）。
2. **对比度与头像一致性门禁**：
   - `src/lib/theme/contrast.test.ts`：校验 88 组 Light/Dark 语义对比度、4 级 `z-index`、12 色相 OKLCH `--floor` 底板及 `--paper` / `--paper-inset` 全文本对比度；
   - `src/app/BotAvatarConsistency.test.tsx`：校验空 `avatar_ref` 下跨表面按 `botId` 确定性回退头像完全一致。
3. **双语（`zh-CN` / `en`）**：所有可见文案统一经 `useI18n()` 的 `t(key, vars?)` 或 `pick({ zh, en })` 输出；按钮表面不印快捷键字符（仅展示在 Tooltip 或菜单项右侧）。
4. **原生浏览器冻结帧与遮挡避让**：侧栏推开动画、全局一叠、命令面板、下拉菜单或分屏拖拽期间，通过 `useNativeBrowserOcclusion()` 对称增减计数，由 `BrowserTab` 经 `captureBrowserFreezeFrame` 先捕帧铺底再隐藏原生 `WebContentsView`，遮挡解除后自动恢复可见并清空冻结帧。

---

## 5. 命名、Storybook 分组与测试卫生

- **命名与格式**：纯 TS 模块用 `kebab-case.ts`，React 组件用 `PascalCase.tsx`，目录用 `kebab-case`（`eslint-plugin-check-file` 校验）；跨目录导入走 `@/` 别名，由 Prettier + `prettier-plugin-tailwindcss` 格式化。
- **测试环境分离**：纯逻辑、状态机、同步器与映射器单测写为 **`.test.ts`**（Node 环境，零 DOM 开销）；仅挂载 React 组件的测试写为 **`.test.tsx`**（`jsdom`），严禁固定 `sleep`。
- **Storybook 10 规范分组（全仓 81 份 `*.stories.tsx`）**：
  - 按稳定业务域前缀归类（如 `Foundation/`、`UI/`、`Shared/`、`Chrome/`、`Home/`、`Sessions/`、`Bots/`、`Session/`、`Transcript/`、`Approvals/`、`Workbench/`、`CodeReview/`、`MissionControl/`、`Automations/`、`Connectors/`、`Settings/`、`Connection/`、`Notifications/` 及工作台工具组件组）；
  - 严禁手工复制重复的 Light/Dark 变体 Story（`make storybook-check` 自动在双主题下全量扫描全部套件并执行 `axe-core` 无障碍检查）；删除组件时同步删除对应 Story。

---

## 6. 常用开发与校验命令

```bash
# 在仓库根目录执行
make client-check                              # typecheck + ESLint + Prettier + Vitest（含 4 项 UI 守卫与对比度）+ 三包构建
make storybook-check                           # 构建 Storybook 10 并自动巡检全部 81 份 Story 双主题渲染与 axe-core
./scripts/run-smoke.sh                         # 动态空闲端口 + 临时 ELLO_HOME + 编译版 Go ello-server 全量 10 份 Playwright E2E
make app-go-e2e                                # 等价于 ./scripts/run-smoke.sh（编译版 Go ello-server + 本地 MockOpenAIServer）
./scripts/run-electron-smoke.sh                # 打包态 Electron 40 桌面端真实窗口冒烟（e2e/live/electron-smoke.spec.ts）

# 在 client/ 目录下执行日常开发
pnpm install
pnpm --filter @ello/app gen:api                # 从 docs/openapi.json 生成 src/lib/api/schema.d.ts
pnpm desktop:dev                               # 启动 Electron 40 桌面端（自动探测 ~/.ello/run/server.json 或拉起 :18421）
pnpm --filter @ello/app dev                    # 启动纯 Web 开发服务器（http://127.0.0.1:5173）
pnpm --filter @ello/app storybook              # 启动本地 Storybook（http://127.0.0.1:6006）
```
