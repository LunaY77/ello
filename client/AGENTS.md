# Client 开发规范（`client/`）

本文件适用于 `client/` pnpm workspace 下的 `@ello/desktop-contract`（跨进程 IPC 契约）、`@ello/desktop-electron`（Electron 40 桌面主进程）与 `@ello/app`（React 19 + React Compiler 1.0 Web/桌面渲染层）。客户端作为薄 GUI 投影，仅通过 Go `ello-server`（默认 `~/.ello` 与 `127.0.0.1:18421`）的 HTTP/SSE/WS 接口通信，不直接读写 SQLite 或本地会话 JSONL。
- **关联文档**：[前端架构总览](../docs/frontend/client-architecture.md) · [Electron 40 桌面端实现](../docs/frontend/desktop-electron.md) · [前端数据流与实时同步](../docs/frontend/data-flow-and-realtime-sync.md) · [前端测试与调试手册](../docs/sop/frontend-testing-and-debugging.md) · [`DESIGN.md`](../DESIGN.md)

---

## 1. 包结构与目录分层

```text
client/packages/
├── desktop-contract/src/  共享 IPC 通道常量、载荷类型与运行时桥接声明
├── desktop-electron/src/  Electron 40 主进程、双 Preload 沙箱桥、服务自启、6-LRU 原生视口池与 HostBridge
└── app/src/
    ├── app/               应用入口、AppProvider、HashRouter 路由拼装与全局快捷键作用域分发
    ├── features/          13 个业务领域包；每个 feature 的 index.ts 是其唯一对外出口
    ├── components/        无业务归属的通用布局（AppShell、SpaceTabBar）与 Radix UI 原语（ui/*）
    ├── lib/               跨业务基础设施（openapi-fetch 客户端、桌面桥接、i18n、主题、快捷键、导航）
    ├── store/             6 个核心扁平 Zustand Store + nav-history 应用内路由历史栈
    └── hooks/  utils/  config/  testing/
```

---

## 2. 单向依赖与跨进程同步铁律

```text
app  ──▶  features/* (跨包仅限引用对方 index.ts)  ──▶  components / hooks / lib / store / utils / config
```

- **模块边界强拦截**：feature 之间严禁深挖彼此内部子文件；feature 不导入 `app`；共享层（`components`、`hooks`、`lib`、`store`、`utils`、`config`）严禁反向导入 `features` 或 `app`；`lib/` 不反向导入 `store/`。`testing/` 仅用于测试与 Story，绝不进入生产构建产物。上述边界由 ESLint `import-x/no-restricted-paths` 强制阻断。
- **路由层组合**：需要跨两个 feature 组合界面时，统一在 `app/routes/*` 中通过插槽（props/slots）拼装，不在一个 feature 内直接耦合渲染另一个重业务面板。
- **Electron IPC 同步铁律**：在 `sandbox: true` 下新增、删除或修改任何桌面 IPC 通道时，必须在同一提交内同步更新 `@ello/desktop-contract`、`desktop-electron/src/desktop-ipc.ts`、`src/preload.ts`、单文件自包含入口 `src/preload-entry.ts` 以及渲染层 `app/src/lib/desktop/`。

---

## 3. 状态边界与双通道实时同步

- **服务端状态唯一归属**：所有服务端实体均由当前 `ConnectionSession` 独占的 TanStack `QueryClient`（`staleTime: Infinity`、`refetchOnWindowFocus: false`）托管；切换主机或断开连接时立即中止旧流并销毁旧 `QueryClient`，彻底杜绝跨主机串台与组件私自定时轮询。
- **双通道实时同步**：
  - **通道一（Global Delta SSE）**：`ChangeSyncBridge` 从 `bootstrap.latest_change_seq` 起步订阅 `GET /v1/events/stream`（断流自动走 `GET /v1/events/changes` 批量追平），原地修补或定向失效对应 Query，并处理跨工作台 `workbench.command` 铺场/租约清场指令。
  - **通道二（Per-Session SSE）**：`SessionStreamService` 订阅 `GET /v1/sessions/:sid/stream`，将高频流式增量写入内存 `store/stream-buffer.ts`；当运行到达终态或重同步时，拉取 `GET /v1/sessions/:sid/records` 以服务端 JSONL v4 落盘记录整步替换内存草稿。
- **纯客户端扁平 Zustand Store（`src/store/`）**：
  - **`connection.ts`**：连接握手状态机、目标地址与离线/吊销原因（纯内存，严禁存 Token）；
  - **`stream-buffer.ts`**：按会话组织的流式增量与待发幂等对账队列（纯内存）；
  - **`composer-drafts.ts`**：按会话隔离的未发草稿与图片附件引用（淘汰/清空时自动调用 `URL.revokeObjectURL` 释放 `blob:`）；
  - **`prefs.ts`**：主题、语言、字号缩放、侧栏宽度与终端本机外观偏好（持久化于 `localStorage['ello.prefs']`，升级版本号须同步 `public/theme-boot.js`）；
  - **`overlays.ts`**：全局弹窗与原生浏览器显式遮挡引用计数（纯内存）；
  - **`workbench.ts`**：Bot Spaces v2 多标签/左右 1–2 分屏快照（持久化于 `localStorage['ello.workbench.spaces.v2']` 并按白名单清洗瞬态标签）、右侧四切页当前页签及有界 LRU 展开/滚动记录；
  - **`nav-history.ts`**：顶栏左上角 `← / →` 最多 100 条路由历史栈（纯内存）。
  - 组件内统一通过细粒度 selector `useXxxStore((s) => s.field)` 订阅，组件树外使用 `getXxxState()` / `getXxxActions()`。
- **凭据安全隔离**：Bearer Token 严禁写入 `localStorage` 或任何 Zustand Store；桌面端由 Electron 主进程通过防 TOCTOU 本机 `api.token` 读取与 `safeStorage` 系统钥匙串管理，纯 Web 端仅存当前标签页会话内存。

---

## 4. 路由、视觉约束与中英双语（i18n）

- **路由与作用域**：统一采用 `createHashRouter`，全部路径集中在 `src/config/paths.ts` 构造，组件树外跳转统一调 `lib/navigation.ts`；从 Bots 切往全页路由时后台保活面板必须标记 `inert` 并隔离工作区快捷键作用域。
- **五条硬性视觉红线（详见 [`DESIGN.md`](../DESIGN.md)）**：
  1. 业务 `.tsx` 严禁硬编码任何颜色字面量（由 `no-color-literals.test.ts` 与 `contrast.test.ts` 88 组双主题对比度测试守门）；
  2. 严禁在高度 `> 20px` 的容器或横幅（含 `BrowserHandoffBanner`）铺设琥珀底色；
  3. 具体 Bot 名称一律显示纯名，严禁自动拼接 `@` 前缀；
  4. 严禁在开关、菜单或表单控件下方堆砌灰色解释副标题，严禁暴露未实现后端逻辑的假开关；
  5. 全局总控台列表行点击只聚焦并展开右侧 `ItemDetailView`，不直接修改工作项状态。
- **双语（`zh-CN` / `en`）**：所有可见文案统一经 `useI18n()` 的 `t(key, vars?)` 或 `pick({ zh, en })` 输出，严禁散落硬编码语言分支；按钮表面不印快捷键字符（仅展示在 Tooltip 或菜单项右侧）。
- **原生浏览器遮挡避让**：弹出模态框、命令面板、底栏/左轨菜单或按住 `ResizeHandle` 拖拽分屏与侧栏期间，必须对称调用 `pushNativeBrowserOcclusion()` / `popNativeBrowserOcclusion()` 避让 Electron 原生 `WebContentsView`。

---

## 5. 命名、格式与测试分层卫生

- **文件命名与导入顺序**：纯 TS 模块用 `kebab-case.ts`，React 组件用 `PascalCase.tsx`，目录用 `kebab-case`（`eslint-plugin-check-file` 校验）；跨目录导入走 `@/` 别名，由 Prettier + `prettier-plugin-tailwindcss` 统一格式化。
- **测试卫生硬规则**：
  - **环境严格分离**：纯逻辑、解析器、同步器与 Store 测试必须写为 **`.test.ts`**（Node 环境，零 DOM 开销）；仅挂载 React 组件的测试写为 **`.test.tsx`**（`jsdom`）；
  - **零固定 `sleep` 与零重复主题 Story**：异步测试使用虚拟时钟与确定性事件驱动，对接内存 `testing/fake-backend.ts`（不 mock `ApiClient`）；每个组件维护覆盖五态的 `*.stories.tsx`，严禁手工复制 Light/Dark 重复变体（由 `make storybook-check` 自动在双主题下扫描全部 94 份套件并执行 `axe-core` 检查）。

---

## 6. 常用开发与校验命令

```bash
# 在仓库根目录执行
make client-check                              # typecheck + ESLint + Prettier + Vitest + 桌面端与 App 构建
make storybook-check                           # 构建 Storybook 10 并自动巡检 Light/Dark 双主题与 axe-core
./scripts/run-smoke.sh                         # 动态空闲端口运行 Playwright 离线冒烟（scripts/fake-backend.ts）
make app-go-e2e                                # 临时 ELLO_HOME + 编译版 Go ello-server 契约 Playwright E2E
./scripts/run-fullstack-smoke.sh               # 临时 ELLO_HOME + 编译版 Go ello-server 全栈工作台 Playwright 冒烟
./scripts/run-electron-smoke.sh                # Electron 40 桌面端真实窗口冒烟
ELLO_LIVE_LLM=1 ./scripts/run-live.sh app-live # 真模型端到端验收

# 在 client/ 目录下执行日常开发
pnpm install
pnpm --filter @ello/app gen:api                # 从 docs/openapi.json 生成 src/lib/api/schema.d.ts
pnpm desktop:dev                               # 启动 Electron 桌面端（自动探测 ~/.ello/run/server.json 或拉起 :18421）
pnpm desktop:dev:mock                          # 启动 Electron 桌面端 + 本地假后端（默认 :8765）
pnpm --filter @ello/app dev                    # 启动纯 Web 开发服务器（http://127.0.0.1:5173）
pnpm --filter @ello/app storybook              # 启动本地 Storybook（http://127.0.0.1:6006）
```
