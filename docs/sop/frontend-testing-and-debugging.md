# 前端与桌面端测试、真机联调与排障手册

> **Agent 速查卡**
> - **核心门禁入口**：离线全套 `make client-check`；Storybook 巡检 `make storybook-check`；离线 E2E `./scripts/run-smoke.sh`；**零模型费真实后端全栈冒烟 `./scripts/run-fullstack-smoke.sh`**；真模型 E2E `./scripts/run-live.sh app-live`
> - **假后端源码**：`client/packages/app/scripts/fake-backend.ts`（默认端口 `8765`，Token `dev-token`，`FAKE_BACKEND_STEP_MS=400`，`FAKE_BACKEND_CHAR_MS=25`）
> - **不可违反的边界**：Vitest 单测不碰真实网络、不写固定 `sleep`、不 mock `ConnectionSession` 或 `ApiClient`；多 Worktree 并行跑 Playwright 务必通过 `scripts/run-*.sh` 分配动态空闲端口；Electron 真机排障绝不使用 `pkill`/`killall`
> - **相关文档**：[前端总览](../frontend/client-architecture.md)、[Electron 桌面端专篇](../frontend/desktop-electron.md)、[Client README](../../client/README.md)
> - **验证命令**：`make client-check && make storybook-check && ./scripts/run-smoke.sh && ./scripts/run-fullstack-smoke.sh`

---

## 1. 六种测试与运行模式完整对照表

| 模式 | 执行命令（仓库根目录） | 依赖后端 / 模型 | 端口与数据隔离 | 适用场景与覆盖范围 |
| --- | --- | --- | --- | --- |
| **1. 静态检查与 Vitest 单测** | `make client-check`（或 `client/` 下 `pnpm typecheck && pnpm lint && pnpm test && pnpm build`） | 内存假后端 `testing/fake-backend.ts`，无网络、无模型 | 纯内存 jsdom + 手动时钟 | 日常 PR 必过门禁：覆盖 TypeScript 严检、ESLint 单向依赖、Prettier、单元/组件/Store/Desktop 主进程测试与双包构建 |
| **2. Storybook 双主题 + a11y 巡检** | `make storybook-check` | 无后端 | 本地构建 `storybook-static` 后无头巡检 | 验证全量 Story 在 Light/Dark 双主题下零报错、零无障碍违规 |
| **3. 离线 Playwright 冒烟** | `./scripts/run-smoke.sh`（等价 `make app-smoke`） | `scripts/fake-backend.ts`（无模型费用） | `scripts/free-port.py` 动态分配 `ELLO_SMOKE_APP_PORT` / `ELLO_SMOKE_SHELL_PORT` | 验证真实浏览器里的布局、滚动、SSE、跨源与交互回归 |
| **4. 真实 `ello serve` 零模型费全栈冒烟** | `./scripts/run-fullstack-smoke.sh` | **真实 Python `ello serve`（AppRuntime），零模型 API 费用** | 独立临时 `ELLO_HOME` + `free-port.py` 动态分配 `ELLO_FULLSTACK_APP_PORT` / `ELLO_FULLSTACK_SHELL_PORT` | **改前后端契约、鉴权、SSE、数据库或工作台联调必跑**：不花模型费即可打通真实 Python 后端与真实浏览器 |
| **5. 真实模型全栈 E2E** | `./scripts/run-live.sh app-live`（或 `ELLO_LIVE_API_KEY=<key> make app-live`） | 真实 `ello serve` + 真实 LLM API | 临时 `ELLO_HOME`（`e2e/.artifacts/live-home/`）+ 独立端口（支持 `ELLO_LIVE_APP_PORT` / `ELLO_LIVE_SHELL_PORT`） | 改了流式解析、记录折叠或工具调用链路时跑一次端到端主路径 |
| **6. Electron 真机隔离联调** | `pnpm --dir client desktop:dev` 或 `pnpm --dir client desktop:dev:mock` | 本机 `ello serve` 或 `fake-backend` | 支持 `ELLO_DEV_APP_PORT`、`ELLO_HOME`、`ELLO_DESKTOP_DISABLE_SINGLE_INSTANCE=1` | 验收 `WebContentsView`、原生遮挡避让、IPC、Token 存取、托盘与 macOS 生命周期 |

### 测试分层与进程/端口隔离拓扑

```mermaid
flowchart TD
  Dev["开发者 / CI 触发"] --> Unit["1. Vitest (jsdom + 内存 fake-backend + 手动时钟)"]
  Dev --> SB["2. Storybook (storybook build + Light/Dark & a11y)"]
  Dev --> Smoke["3. ./scripts/run-smoke.sh"]
  Dev --> Fullstack["4. ./scripts/run-fullstack-smoke.sh"]
  Dev --> Live["5. ./scripts/run-live.sh app-live"]
  Dev --> Desktop["6. pnpm --dir client desktop:dev[:mock]"]

  Smoke --> FP1["free-port.py 分配 2 个空闲端口"]
  FP1 --> FakeSrv["Node fake-backend (纯内存)"]
  FP1 --> Vite1["Vite App"]
  Vite1 --> PW1["Playwright (playwright.config.ts)"]
  FakeSrv --> PW1

  Fullstack --> FP2["free-port.py 分配 2 个空闲端口"]
  FP2 --> PySrv1["真实 ello serve (临时 ELLO_HOME，零模型调用)"]
  FP2 --> Vite2["Vite App"]
  Vite2 --> PW2["Playwright (playwright.fullstack.config.ts)"]
  PySrv1 --> PW2

  Live --> PySrv2["真实 ello serve + 真实 LLM Key (临时 ELLO_HOME)"]
  PySrv2 --> PW3["Playwright (playwright.live.config.ts)"]

  Desktop --> Electron["Electron 40 主进程 (已清 ELECTRON_RUN_AS_NODE)"]
  Electron --> Vite3["Vite (ELLO_DEV_APP_PORT, strictPort)"]
  Electron -.->|"--mock 模式"| FakeSrv2["fake-backend (FAKE_BACKEND_PORT)"]
```

### Electron 多实例隔离联调示例

在同一台 Mac 上同时保留日常 Ello 桌面端并调试新分支时，用独立端口与临时 `ELLO_HOME` 隔离：

```bash
# 终端 1：可选，起隔离的真实 ello serve（ello serve 不支持 --port 参数，需写入临时 config.toml）
TMP_HOME=$(mktemp -d)
cat <<'EOF' > "$TMP_HOME/config.toml"
[api]
port = 18765
cors_origins = ["http://127.0.0.1:5199"]
EOF
ELLO_HOME="$TMP_HOME" uv run --directory python ello serve

# 终端 2：起独立 Electron 开发实例（不与主实例抢单实例锁，不占 5173）
ELLO_DEV_APP_PORT=5199 \
ELLO_DESKTOP_DISABLE_SINGLE_INSTANCE=1 \
ELLO_DESKTOP_DISABLE_TRAY=1 \
pnpm --dir client desktop:dev
```

> 如在无正式签名的本地开发构建中触发 macOS Keychain 弹窗，可在直接拉起 Electron 二进制时追加 `--use-mock-keychain` 参数。

---

## 2. 按症状直达根因的排障 Runbook

| 症状 | 根因定位 | 处理方法 |
| --- | --- | --- |
| **直启 `dist/index.html` 或设置 `ELLO_DESKTOP_DIST_HTML` 后窗口白屏，控制台报 `/assets/*.js` 或 `/theme-boot.js` 404** | `client/packages/app/vite.config.ts` 当前未设置 `base: './'`（默认 `'/'`），`file://` 协议下绝对路径指向磁盘根目录 | 开发验收请走 `pnpm --dir client desktop:dev`（HTTP 加载 Vite）或用本地 HTTP 服务托管 `dist/`；正式桌面打包前需为 `vite.config.ts` 补齐 `base: './'` |
| **浏览器访问开发服报 CORS 被拒** | 后端或 `fake-backend` 默认仅放行标准本地来源（如 `http://127.0.0.1:5173`），换了端口或域名未加入白名单 | 对接假后端时设置 `FAKE_BACKEND_CORS_ORIGINS=http://127.0.0.1:5199`；对接真实服务端时在 `config.toml` 的 `[api].cors_origins` 显式追加来源（切勿改成 `*`） |
| **`vite` 启动报错 `Port 5173 is already in use` 直接退出** | `vite.config.ts` 故意启用 `strictPort: true` 防止静默漂移端口导致代理或测试连错实例 | 运行 Playwright 测试请改用 `./scripts/run-smoke.sh` 或 `./scripts/run-fullstack-smoke.sh`（自动调 `scripts/free-port.py` 选空闲端口）；运行桌面开发请传 `ELLO_DEV_APP_PORT=<空闲端口>` |
| **手工运行 Electron 时报错 `app is undefined` 或直接打印 Node 行为退出** | 父 Shell（常见于 IDE 集成终端或某些自动化工具）继承了环境变量 `ELECTRON_RUN_AS_NODE=1` | 优先使用 `pnpm --dir client desktop:dev`（`scripts/dev.mjs` 已自动 `delete electronEnv.ELECTRON_RUN_AS_NODE`）；手工启动前先执行 `unset ELECTRON_RUN_AS_NODE` |
| **macOS 反复弹出 Keychain 密码授权框** | 本地开发版 Electron 无正式 Apple 签名证书，调用 `safeStorage` 访问系统钥匙串时触发校验 | 开发调试启动 Electron 时附加 `--use-mock-keychain` 参数，或使用本机回环连接模式（读取 `$ELLO_HOME/run/api.token`，不走 `safeStorage`） |
| **打开对话框或下拉菜单时被右侧内嵌浏览器挡住** | `WebContentsView` 原生视图层级高于 DOM；若新增浮层未使用标准 Radix 语义角色或错误添加了豁免属性，不会触发隐藏 | 确认浮层带 `[role="dialog|alertdialog|menu|listbox"]` 或 `[data-radix-popper-content-wrapper]`，且不要误加 `data-ello-allow-native-browser="true"`；自定义全屏遮罩请递增 `store/ui` 的 `nativeBrowserOccludedCount` |
| **macOS 锁屏或切到后台 Space 时浏览器截图超时或失败** | 系统合成器挂起导致 `webContents.capturePage` 报 display surface 不可用 | `window-manager.ts` 已内置降级路径：捕获异常后自动借用 `ElectronDebuggerLease` 调用 CDP `Page.captureScreenshot` 并在结束后释放租约；若仍失败，检查目标标签页是否已被销毁或处于非 `http(s):` 空白页 |
