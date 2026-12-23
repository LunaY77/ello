# 前端与桌面端测试、隔离联调与排障手册

本文档提供 `client/`（`@ello/app`、`@ello/desktop-contract`、`@ello/desktop-electron`）从单元测试、Storybook 双主题巡检、Playwright 全栈回归到多实例 Electron 隔离联调的执行矩阵，以及按故障现象直达根因的排障 Runbook。
- **源码目录**：`client/packages/{app,desktop-contract,desktop-electron}/`、`scripts/run-*.sh`、`scripts/free-port.mjs`
- **关联文档**：[前端与桌面端架构总览](../frontend/client-architecture.md) · [Electron 40 桌面端实现](../frontend/desktop-electron.md) · [研发流程与三层验证 SOP](development-and-qa.md)

---

## 1. 四层验证与本地联调模式矩阵

Vitest 单元测试与静态 Storybook 仅依赖内存级轻量组件测试夹具（零网络、零外部模型）；所有 Playwright E2E 与桌面端联调统一对接默认监听 **`18421`**（或临时动态 `127.0.0.1:0`）的真实编译版 Go `ello-server`。

| 模式 | 执行命令（仓库根目录） | 对接后端与模型 | 端口与状态隔离机制 | 适用场景与验证目标 |
| :--- | :--- | :--- | :--- | :--- |
| **1. 静态门禁、4 项 UI 守卫与 Vitest 单测** | `make client-check` | 纯内存测试夹具（零网络、零模型） | `.test.ts` 跑 Node 环境，`.test.tsx` 跑 `jsdom` + 虚拟时钟 | 每次提交必跑：全量 TypeScript 类型校验、ESLint（`--max-warnings 0`）、Prettier、4 项静态 UI 守卫（`no-color-literals` / `no-sluggish-motion` / `no-raw-radius-or-fontsize` / `no-hardcoded-chinese`）、`contrast.test.ts`（88 组 Light/Dark 对比度 + 12 色相 OKLCH Bot 底板）及三包生产构建 |
| **2. Storybook 10 双主题巡检** | `make storybook-check` | 纯静态组件夹具 | 构建 `storybook-static` 后以 6 路并发无头浏览器扫描 | UI 改动必跑：对全仓全部 **85 份 `*.stories.tsx`** 自动执行 `light` + `dark` 双主题渲染，强制 `0 pageerror`、`0 console.error`、`0 axe-core` 无障碍违规 |
| **3. L1 编译版 Go Server Playwright E2E** | `./scripts/run-smoke.sh` / `make app-go-e2e`（或 `./scripts/run-live.sh go-e2e`） | **真实编译版 Go `ello-server`** + 本地 `MockOpenAIServer`（零外部模型费用） | `scripts/free-port.mjs` 动态分配 `ELLO_SMOKE_APP_PORT` + 隔离临时 `ELLO_HOME` + `127.0.0.1:0` 动态后端端口 | 运行全量 **10 份 `e2e/*.spec.ts`**：一次性检验真实 Hertz `StrictBinder`、SQLite 双池、Global/Session SSE 与刷新回放、三层变焦路由（`/` `LiveAllBotsCanvas` ↔ `/b/:botId` `LiveBotOverviewPage` ↔ `/s/:sessionId` `SessionWorkbench`）、推开式 `LiveAppSidebar`/`LiveTopBar`、`LiveProviderQuota`、`/settings/usage` `LiveUsageSection`、**四档视口宽度（`720 / 960 / 1280 / 1600px`）零溢出零裁切**、全局一叠 `LiveDeckOverlay`、`/mission-control`、每会话二叉树分屏与跨 Bot 隔离、真 PTY 终端（含 `ghostty-web`）、内置 `BrowserTab`、Composer、`/btw` 真实 `inb_*` 审批与 `Rewind/Restore`、Bot 分组持久化及双语切换 |
| **4. L3 打包态 Electron 40 冒烟与桌面联调** | `./scripts/run-electron-smoke.sh` 或 `pnpm --dir client desktop:dev` | 编译版 `ello-server`（冒烟脚本使用独立临时 `ELLO_HOME` 与非 `18421` 动态端口，直接加载生产产物 `file://.../app/dist/index.html`，零 Vite） | 独立 `ELLO_HOME`、`user-data-dir`、`ELLO_DEV_APP_PORT`、`ELLO_DESKTOP_DISABLE_SINGLE_INSTANCE=1` 全隔离 + `trap` 精确按 PID 清理 | 自动化冒烟（`./scripts/run-electron-smoke.sh`，跑 `e2e/live/electron-smoke.spec.ts`）：验证打包产物零白屏与零 `ERR_FILE_NOT_FOUND`、Preload 沙箱单文件挂载、非 `18421` 端口自动发现、主进程 `DesktopApiProxy` 无 CORS 直连、零明文 Token 泄漏、`webFrame` 缩放及 `WebContentsView` 本地 HTML 围栏与敏感目录拦截；日常桌面联调（`pnpm --dir client desktop:dev`）：联调主进程服务自启、macOS `44px` 红绿灯 `{ x: 12, y: 14 }` 对齐、`WebContentsView` 6-LRU 视口池、冻结帧遮挡过渡、Dock 角标与原生通知跳转 |

### 测试与进程隔离拓扑

```mermaid
flowchart TD
  Dev["本地开发 / 并行 Worktree / CI"] --> Static["1. make client-check\n(.test.ts Node | .test.tsx jsdom | 4 项静态 UI 守卫 + contrast.test.ts)"]
  Dev --> Story["2. make storybook-check\n(*.stories.tsx x Light/Dark + axe-core)"]
  Dev --> GoFullstack["3. ./scripts/run-smoke.sh / make app-go-e2e (L1)\n(free-port.mjs -> 编译版 ello-server :0 + MockOpenAIServer + 10 份 spec)"]
  Dev --> ElectronSmoke["4. ./scripts/run-electron-smoke.sh / desktop:dev (L3)\n(Electron 40 打包产物 + 独立 ELLO_HOME 编译版 ello-server + trap PID 清场)"]
```

---

## 2. 独立端口双进程桌面联调标准步骤

日常直接运行 `pnpm --dir client desktop:dev` 时，开发脚本会自动清除父环境残留的 `ELECTRON_RUN_AS_NODE`，使用默认 `~/.ello` 与默认端口 **`18421`**（通过 `~/.ello/run/server.json` 复用或自动拉起 `ello-server`）并监听 Vite 默认端口 `5173`。

当你在独立 Git Worktree 中并行调试桌面端、不想触碰日常 `~/.ello` 数据或 `18421` / `5173` 已被宿主机正式版 Ello 占用时，按以下环境变量启动完全隔离的双进程实例：

```bash
# 1. 创建独立临时数据目录并记录路径
WT_HOME="$(mktemp -d /tmp/ello-wt.XXXXXX)"

# 2. 终端 A：在隔离目录与自定义端口拉起真实 ello-server（自动发布 $WT_HOME/run/server.json）
(cd server && go run ./cmd/ello-server serve \
  --config conf/dev.yaml \
  --data-dir "$WT_HOME" \
  --db "$WT_HOME/ello.db" \
  --addr 127.0.0.1:18499) &
SERVER_PID=$!

# 3. 终端 B：指向同一 ELLO_HOME 启动隔离 Electron 实例（自动读取 $WT_HOME/run/server.json 直连 18499）
ELLO_HOME="$WT_HOME" \
ELLO_DEV_APP_PORT=5199 \
ELLO_DESKTOP_DISABLE_SINGLE_INSTANCE=1 \
ELLO_DESKTOP_DISABLE_TRAY=1 \
pnpm --dir client desktop:dev

# 4. 联调完毕后精确按 PID 清理进程与临时目录（严禁 pkill / killall）
kill "$SERVER_PID"
rm -rf "$WT_HOME"
```

### 常用桌面联调环境变量速查

| 环境变量 | 默认行为 | 覆盖用途 |
| :--- | :--- | :--- |
| `ELLO_HOME` / `ELLO_DATA_DIR` | `~/.ello` | 重定向控制面 SQLite、`api.token`、`run/server.json` 与受管 `worktrees/` 根目录 |
| `ELLO_DEV_APP_PORT` | `5173` | 覆盖 Vite 开发服务器端口（`vite.config.ts` 开启 `strictPort: true`，冲突即报错不静默漂移） |
| `ELLO_DEV_API_PORT` | 优先读 `run/server.json`，回退 `18421` | 在自定义后端端口联调时显式指定目标 API 端口 |
| `ELLO_SERVER_BIN` / `ELLO_CLI_BIN` | 按四级资源目录自动寻址 | 强制指向指定路径下刚编译好的 `ello-server` 或 `ello` 二进制 |
| `ELLO_DESKTOP_DISABLE_SINGLE_INSTANCE` | 未设置（启用单实例锁） | 设为 `1` 允许与正式安装的桌面版 Ello 同机并开 |
| `ELLO_DESKTOP_DISABLE_TRAY` | 未设置（启用系统托盘） | 设为 `1` 在自动化冒烟或多开调试时关闭托盘驻留 |

---

## 3. 按症状直达根因的排障 Runbook

| 观察到的故障症状 | 一手根因定位 | 精确修复方法 |
| :--- | :--- | :--- |
| **Vite 报错 `Port 5173 is already in use` 立即退出** | `vite.config.ts` 强制开启 `strictPort: true`，防止端口静默递增后 Electron 主窗口加载到旧实例 | 跑自动化用 `./scripts/run-smoke.sh` 或 `./scripts/run-live.sh go-e2e`（经 `free-port.mjs` 取端口）；手工联调传 `ELLO_DEV_APP_PORT=5199` |
| **在 IDE 内置终端手工跑 `electron` 报 `app is undefined`** | VS Code / Electron 系宿主终端向子进程继承了 `ELECTRON_RUN_AS_NODE=1`，导致 Electron 退化为普通 Node 运行时 | 统一走 `pnpm --dir client desktop:dev`（内置剥离逻辑），或手工执行 `env -u ELECTRON_RUN_AS_NODE ...` |
| **桌面端冷启动连错旧后端或卡在离线重试** | 目标 `ELLO_HOME` 与正在运行的 `ello-server --data-dir` 不一致，或手动填地址时末尾多加了 `/v1` | 核对 `$ELLO_HOME/run/server.json` 中的 `url` 与 `pid`；手动连接地址格式固定为 `http://127.0.0.1:18421`（不带 `/v1`） |
| **桌面端提示未找到内置 `ello-server` / `ello` 二进制** | 刚拉取新分支尚未编译 Go 产物或未同步至桌面资源目录 | 在仓库根目录执行 `bash server/script/build.sh --stage-electron`（或 `make build`） |
| **内置浏览器打开本地 `.html` 报 `Refused to authorize sensitive local directory`** | 目标文件不在已授权项目目录或 `~/.ello/worktrees/<project>/<wt>/` 围栏内，或文件名命中凭据黑名单（如 `.env`、`*.pem`、`api.token`） | 将待预览的原型或报告生成在绑定 Worktree（含 `~/.ello/worktrees/` 受管子目录）中，且不要引用围栏外子资源 |
| **弹窗、下拉菜单被内置网页盖住，或推开侧栏/拖分屏条时闪黑、松手失灵** | 原生 `WebContentsView` 位于操作系统窗口合成层顶层；自定义浮层未挂标准 ARIA role，或动画/拖拽未登记原生遮挡 | 标准 Radix `Dialog/Popover/DropdownMenu` 由 `BrowserTab.tsx` 的 `MutationObserver` 自动识别；自定义浮层、侧栏推开动画（`LiveAppSidebar` `onAnimationTransition`）、全局一叠（`DeckDialog`）与拖拽交互必须通过 `useNativeBrowserOcclusion()` 对称增减计数。遮挡触发时 `BrowserTab.tsx` 会先调用 `captureBrowserFreezeFrame`（主进程 `250ms` 超时 / JPEG 85 编码）将静态画面绘入 `BrowserViewportStage.freezeFrameDataUrl`，下一帧隐藏原生 `WebContentsView`，遮挡归零后自动恢复并清空冻结帧 |
| **Agent 执行 `ello browser *` 没有在桌面窗口同屏动作，而是退回后台无头池** | 桌面端未连接同一控制面实例，或 `HostBridgeClient`（`WS /v1/hosts/bridge`）握手凭据失效 | 打开 `Settings -> 服务状态` 核查桌面宿主在线状态，确认桌面端与 Agent 运行在同一 `ello-server`（`:18421`）实例上 |
| **`make client-check` 挂在 4 项静态 UI 守卫或 `contrast.test.ts`** | 生产源码出现硬编码颜色（`no-color-literals`）、禁止动效或超预算时长（`no-sluggish-motion`）、新增裸像素字号/圆角 `text-[Npx]`/`rounded-[Npx]`（`no-raw-radius-or-fontsize`）、未接入双语的裸写中文（`no-hardcoded-chinese`），或修改 `src/index.css` 后亮/暗对比度低于 WCAG AA（文本 `< 4.5:1`、控件描边 `< 3:1`） | 颜色/圆角/字号/动效统一使用 `src/index.css` 语义 Token 与标准工具类，中文文案接入 `src/lib/i18n/**` 或双语分支；调整色值后单跑 `pnpm --dir client --filter @ello/app test contrast` 校验 88 组对比度矩阵与 12 色相 OKLCH 底板 |
| **`make storybook-check` 报 `axe-core` 违规或执行超时** | 出现 `<button>` 嵌套 `<button>`（如行容器与行内操作钮嵌套）、图标按钮缺 `aria-label`，或手写了重复 Light/Dark 变体及超大列表循环 | 用兄弟定位布局消除交互元素嵌套（参考 `DelegationCard`），补齐双语无障碍标签，删除手动重复主题变体 Story |
| **真实后端联调返回 `422 VALIDATION_ERROR` 但 Vitest 单测没报错** | 前端请求体多传了 `idl/public/*.proto` 未声明的字段，被 Go Hertz `pack.NewStrictBinder()`（`DisallowUnknownFields`）拦截 | 以 `idl/public/*.proto` 为准补齐字段并执行 `make openapi && pnpm --dir client --filter @ello/app gen:api`，同时跑通 `make app-go-e2e` 验证真实控制面校验 |
