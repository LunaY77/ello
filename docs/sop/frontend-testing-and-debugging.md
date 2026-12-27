# 前端与桌面端测试、隔离联调与排障手册

本文档说明 `client/`（`@ello/desktop-contract`、`@ello/desktop-electron`、`@ello/app`）的四层自动化验证矩阵（Vitest `node`+`jsdom` 双池 179 份单测与 6 项 UI 静态守卫、81 份 Storybook Light/Dark 双主题 + `axe-core` 巡检、10 份编译版 Go Web E2E、打包态无 Vite Electron 40 冒烟）、独立端口双进程桌面联调步骤及高频症状排障手册。

- **源码目录**：`client/packages/{app,desktop-contract,desktop-electron}/`、`client/packages/app/vitest.config.ts`、`scripts/run-smoke.sh`、`scripts/run-electron-smoke.sh`、`scripts/free-port.mjs`
- **关联文档**：[前端与桌面端架构总览](../frontend/client-architecture.md) · [Electron 40 桌面端实现](../frontend/desktop-electron.md) · [前端视觉设计规范 `DESIGN.md`](../../DESIGN.md) · [研发流程与三层真机验证 SOP](development-and-qa.md)

---

## 1. 前端四层验证矩阵

客户端测试严格遵循「**单测与 Story 零网络极速运行，E2E 与桌面冒烟 100% 对接真实编译版 Go `ello-server`**」的分层原则，不在 E2E 层维护假 HTTP 服务器，从而确保 Hertz `StrictBinder`、SQLite 约束与双通道 SSE 协议在每次回归中都被真实覆盖。

```mermaid
flowchart TD
  Change["client/ 代码或样式变更"]
  L_Unit["第 1 层：make client-check (TypeScript + ESLint + Vitest node/jsdom 双池 179 份单测 + 6 项 UI 静态守卫 + 三包构建)"]
  L_Story["第 2 层：make storybook-check (6 路并发无头 Chromium 跑 81 份 *.stories.tsx Light/Dark 双主题 + axe-core)"]
  L_WebE2E["第 3 层：make app-go-e2e / ./scripts/run-smoke.sh (编译版 ello-server :0 + MockOpenAIServer + 10 份 Web E2E)"]
  L_Desktop["第 4 层：./scripts/run-electron-smoke.sh (打包态 file:// 零 Vite + 非 18421 动态端口 + Electron 40 真窗口冒烟)"]

  Change --> L_Unit --> L_Story --> L_WebE2E --> L_Desktop
```

| 层级 | 执行命令（仓库根目录） | 运行环境与隔离机制 | 精确规模与放行硬标准 |
| :--- | :--- | :--- | :--- |
| **第 1 层<br>静态检查、双池单测与 6 项 UI 守卫** | `make client-check`<br>（单跑 App 测试：`pnpm --dir client --filter @ello/app test`） | 纯内存执行（零网络、零模型）；`vitest.config.ts` 按文件自动分流 **`node`** 与 **`jsdom`** 两个 Project | • 全仓 `client/` 共 **179 份 `*.test.ts(x)`** 100% 通过；<br>• `typecheck` 零错误、ESLint `--max-warnings 0`、Prettier 格式一致；<br>• **6 项自动化 UI 静态守卫**全部通过；<br>• `@ello/desktop-electron`（含 `preload-entry.cjs` 内联检查）与 `@ello/app` 生产构建成功 |
| **第 2 层<br>Storybook 10 双主题与无障碍巡检** | `make storybook-check`<br>（`build-storybook` + `verify-storybook`） | 静态构建 `storybook-static` 后，启动 **6 路并发无头 Chromium** 逐一加载扫描 | • 自动遍历全仓全部 **81 份 `*.stories.tsx`**，对每个 Story 连续执行 **Light + Dark 双主题挂载渲染**（共 162 态）与 `axe-core` 扫描；<br>• 硬门槛：**`0 pageerror`、`0 console.error`、`0 axe-core` 无障碍违规** |
| **第 3 层<br>编译版 Go 全栈 Web E2E（L1）** | `make app-go-e2e`<br>（等价于 `./scripts/run-smoke.sh`） | `scripts/free-port.mjs` 动态分配前端端口，`globalSetup` 在临时 `ELLO_HOME` 与 `127.0.0.1:0` 拉起编译版 `ello-server` + 本地 `MockOpenAIServer`（`PW_WORKERS` 默认 `4`） | • 覆盖 `client/packages/app/e2e/*.spec.ts` 全部 **10 份**套件（`agy-auth-quota`、`bot-folders`、`bot-spaces`、`browser-tab`、`composer`、`go-server-smoke`、`mission-control`、`transcript-interactions`、`workbench-panels`、`workbench`）；<br>• 覆盖四档响应式断点（`720 / 960 / 1280 / 1600px`）零横向溢出零裁切 |
| **第 4 层<br>打包态 Electron 40 桌面冒烟（L3）** | `./scripts/run-electron-smoke.sh` | 编译 `ello-server` + 构建桌面端与前端生产包（**零 Vite DevServer**），在临时 `ELLO_HOME`、独立 `user-data-dir` 与非 `18421` 动态端口启动真实 Electron 40 | • 运行 `e2e/live/electron-smoke.spec.ts`：验证 `file://.../app/dist/index.html` 零白屏零 `ERR_FILE_NOT_FOUND`、`preload-entry.cjs` 沙箱桥、`run/server.json` 动态端口自动发现、`DesktopApiProxy` 无 CORS 直连、`webFrame` 缩放与 `allowedLocalRoot` 本地 HTML 围栏；<br>• `trap` 按精确 PID 退出清场零残留 |

### 1.1 Vitest `node` + `jsdom` 双 Project 自动分流机制（`vitest.config.ts`）

在大型前端仓库中，如果给所有纯函数单测都初始化 `jsdom` 与 `@testing-library/jest-dom`，单测冷启动耗时与内存占用会翻数倍。`client/packages/app/vitest.config.ts` 在启动时读取 `src/**/*.test.ts` 文件头前 512 字节做机械分流：
1. **`node` Project（默认极速通道）**：所有未声明特殊注释的 `src/**/*.test.ts`（如 `workbench-layout.test.ts`、`change-sync-bridge.test.ts`、`errors.test.ts`、`contrast.test.ts` 及 4 项静态源码扫描守卫）自动进入原生 `node` 环境，零 `jsdom`、零 `setup-tests.ts` 开销；
2. **`jsdom` Project（DOM 渲染通道）**：所有 `src/**/*.test.tsx` 组件测试，以及文件首部显式声明 `// @vitest-environment jsdom`（确实需要浏览器 `window` / `localStorage` / DOM API）的少量 `.test.ts` 自动路由至 `jsdom` 环境。

### 1.2 六项自动化 UI 静态守卫清单

每次运行 `make client-check` 时，以下 6 份测试会直接扫描源码与样式表拦截视觉退化：
1. **`src/lib/theme/contrast.test.ts`**：44 组前景/表面语义配对 × Light/Dark 双主题 = **88 组 WCAG AA 对比度断言**（正文与状态文本 `>= 4.5:1`，`--input` / `--ring` 描边 `>= 3:1`），外加 4 级递增 `--z-*`、12 种代表色相 OKLCH `[data-bot-floor]` 底板、`--paper` / `--paper-inset` 与 `.security-surface` 隔离校验；
2. **`src/components/no-color-literals.test.ts`**：拦截非 `src/components/ui/**` 业务 `.tsx` 中的任何 `#hex`、`rgb()`、`rgba()`、`oklch()`、`hsl()` 硬编码颜色；
3. **`src/components/no-sluggish-motion.test.ts`**：拦截 `transition-all`、`transition: all`、`ease-in`、裸写 `cubic-bezier()`、`transition-[max-height]`、未授权长时动画（仅 `Sheet.tsx` 允许 `500ms`），并校验 `prefers-reduced-motion: reduce` 强制 `0s !important`；
4. **`src/testing/no-raw-radius-or-fontsize.test.ts`**：全仓零目录豁免拦截新增裸像素字号 `text-[Npx]` 与圆角 `rounded-[Npx]`（存量棘轮只减不增）；
5. **`src/testing/no-hardcoded-chinese.test.ts`**：基于 TypeScript AST 扫描拦截未接入 `useI18n()` 或双语映射的裸写中文文案；
6. **`src/app/BotAvatarConsistency.test.tsx`**：验证空 `avatar_ref` 下基于 `botId` 的 32-bit FNV-1a 回退预设头像在 `AppSidebar`、`TopBar`、`MissionControlFilterBar`、`MissionControlRow` 四处严格一致。

---

## 2. 独立端口双进程桌面联调

在独立 Worktree 中调试 Electron 主进程或渲染层，且宿主机已经运行着日常使用的 Ello（占用了 `~/.ello`、`:18421` 或 `:5173`）时，按以下步骤拉起完全隔离的双进程联调环境：

```bash
# 1. 确保已将最新 Go 二进制暂存至 Electron 资源目录（若刚改过 server/ 或 cli/）
bash server/script/build.sh --stage-electron

# 2. 创建临时隔离 ELLO_HOME 并后台启动自定义端口 ello-server
WT_HOME="$(mktemp -d /tmp/ello-wt-ui.XXXXXX)"
(cd server && go run ./cmd/ello-server serve \
  --config conf/dev.yaml \
  --data-dir "$WT_HOME" \
  --db "$WT_HOME/ello.db" \
  --addr 127.0.0.1:18499) &
SERVER_PID=$!

# 3. 启动隔离 Electron 40 + Vite（自动通过 $WT_HOME/run/server.json 发现 :18499）
ELLO_HOME="$WT_HOME" \
ELLO_DEV_APP_PORT=5199 \
ELLO_DESKTOP_DISABLE_SINGLE_INSTANCE=1 \
ELLO_DESKTOP_DISABLE_TRAY=1 \
pnpm --dir client desktop:dev

# 4. 联调结束精确按 PID 清理（严禁 pkill / killall）
kill "$SERVER_PID"
rm -rf "$WT_HOME"
```

若仅调整纯前端组件样式与交互，可运行 `pnpm --dir client --filter @ello/app storybook`（监听 `http://127.0.0.1:6006`）在组件沙盒中即时预览亮/暗双主题与多语言状态。

---

## 3. 高频症状排障手册

| 故障症状 | 一手根因 | 精确处置方法 |
| :--- | :--- | :--- |
| **启动 Vite 报错 `Port 5173 is already in use` 立即退出** | `vite.config.ts` 开启了 `strictPort: true`，防止端口静默漂移导致 Electron 主窗口连到错误的开发服 | 自动化测试统一跑 `./scripts/run-smoke.sh`（自动调 `free-port.mjs`）；手工多开传 `ELLO_DEV_APP_PORT=5199` |
| **在编辑器内置终端跑 Electron 报 `TypeError: Cannot read properties of undefined (reading 'whenReady')`** | Electron 系 IDE 终端向子进程继承了 `ELECTRON_RUN_AS_NODE=1`，导致 Electron 二进制退化为普通 Node 进程 | 使用 `pnpm --dir client desktop:dev`（脚本已内置清除该变量），或手动执行 `env -u ELECTRON_RUN_AS_NODE ...` |
| **桌面端冷启动提示找不到 `ello-server` 二进制** | 新工作树尚未编译 Go 二进制或未暂存到 `desktop-electron/resources/bin/` | 在仓库根目录执行 `bash server/script/build.sh --stage-electron`（或 `make build`） |
| **纯 Web 模式连接后端反复报 `401` 或 `404`** | 连接表单末尾误填了 `/v1`（导致请求变成 `/v1/v1/bootstrap`），或连接到了另一个 `ELLO_HOME` 下的服务实例 | 连接地址固定填写 `http://127.0.0.1:18421`（末尾不加 `/v1`），并用 `ello doctor --ping` 核对当前 `api.token` 所属目录 |
| **弹窗、一叠或侧栏展开时被网页预览板盖住，或拖拽分屏条卡顿闪黑** | `WebContentsView` 位于 OS 原生窗口顶层合成面，新写的自定义浮层或拖拽交互未登记遮挡计数 | 标准 Radix `Dialog`/`Popover`/`Menu` 会被自动检测；自定义浮层、侧栏过渡动画与分屏拖拽手柄必须调用 `useNativeBrowserOcclusion(active)` 对称维护 `nativeBrowserOccludedCount`，触发 `250ms` JPEG 85 冻结帧平滑过渡 |
| **网页预览板打开本地 `.html` 白屏或被取消加载** | 命中了 `WindowManager` 的双层 `webRequest` 本地围栏：① 页面脚本发起了 `file://` 的 `fetch`/XHR；② 文件真实路径越出了 `allowedLocalRoot` 或命中敏感文件名 | 本地预览文件须放在已绑定工作区或 `$ELLO_HOME/worktrees/<project>/<wt>/` 内，并将页面所需数据内联在 HTML 中而非通过 `file://` XHR 异步读取 |
| **开关多次分屏终端后画布黑屏或报 WebGL Context Lost** | 组件销毁路径绕过了 `pty-pool.ts` / `pty-webgl.ts` 的标准释放流程，未调用 `WEBGL_lose_context.loseContext()` | 确保终端面板关闭与工作台标签回收统一走 `registerWorkbenchTabDisposer`，也可在 `设置 -> 终端` 切换 `ghostty-web`（Canvas2D + WASM）交叉验证 |
| **`make client-check` 挂在 UI 静态守卫测试** | 新增代码含裸颜色、裸像素 `text-[Npx]`/`rounded-[Npx]`、禁用动效类名、未国际化中文，或改 CSS Token 跌破 WCAG AA 对比度 | 改用 `src/index.css` 语义 Token 与 `useI18n()`；修改主题色值后单跑 `pnpm --dir client --filter @ello/app test contrast` 核验 88 组对比度 |
| **`make storybook-check` 报 `axe-core` `nested-interactive` 或 `button-name` 违规** | 可点击行 `<button>` 内部嵌套了子操作 `<button>`，或纯图标按钮缺少双语 `aria-label` | 将外层容器与子操作按钮改为兄弟定位结构，并为所有纯图标交互控件补齐 `aria-label={t(...)}` |
| **Vitest 单测全绿，但 `make app-go-e2e` 真后端返回 `422 common.validation_error`** | 前端请求 Payload 多带了 `idl/public/*.proto` 未定义的额外字段，被 Go Hertz `pack.NewStrictBinder()`（`DisallowUnknownFields`）拒绝 | 对照 `idl/public/*.proto` 清理多余字段，或更新 Proto 后重新运行 `make openapi && pnpm --dir client --filter @ello/app gen:api` |
