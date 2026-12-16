# 前端与桌面端测试、联调与排障手册

> **Agent 速查卡**
> - **核心门禁入口**：离线全套 `make client-check`；Storybook 10 双主题巡检 `make storybook-check`；离线 E2E `./scripts/run-smoke.sh`；**编译版 Go `ello-server` 全栈 E2E `make app-go-e2e` / `./scripts/run-fullstack-smoke.sh`**（零模型费）；真模型 E2E `./scripts/run-live.sh app-live`
> - **假后端源码**：单测内存版 `client/packages/app/src/testing/fake-backend.ts` 与 E2E/Storybook 服务版 `client/packages/app/scripts/fake-backend.ts`（改动公开 API 须同步更新两份）
> - **不可违反的边界**：纯逻辑单测使用 `.test.ts`（Node 环境），仅 React 组件渲染使用 `.test.tsx`（jsdom）；禁止手动重复编写 Light/Dark 变体 Story（`verify-storybook` 自动覆盖双主题）；多 Worktree 并行跑 Playwright 务必通过 `scripts/run-*.sh` 调用 `scripts/free-port.mjs` 分配空闲端口；清理临时进程严禁使用 `pkill` / `killall`
> - **相关文档**：[前端总览](../frontend/client-architecture.md)、[Electron 40 桌面端专篇](../frontend/desktop-electron.md)、[Client README](../../client/README.md)
> - **验证命令**：`make client-check && make storybook-check && ./scripts/run-smoke.sh && make app-go-e2e`

---

## 1. 七种测试与本地运行模式对照表

| 模式 | 执行命令（仓库根目录） | 依赖后端 / 模型 | 端口与数据隔离 | 覆盖范围与适用场景 |
| --- | --- | --- | --- | --- |
| **1. 静态检查与 Vitest 单测** | `make client-check` | 内存 `testing/fake-backend.ts`，无网络、无模型 | 纯内存 Node / jsdom + 手动时钟 | 日常必过门禁：TypeScript 严检、ESLint（`--max-warnings 0`）、Prettier、单测与 `@ello/desktop-contract` / `@ello/desktop-electron` / `@ello/app` 构建 |
| **2. Storybook 10 双主题 + a11y** | `make storybook-check` | 无后端 | 本地构建 `storybook-static` 后无头巡检 | 自动巡检全部 93 份 Story 在 Light/Dark 双主题下零报错、零 `axe-core` 违规 |
| **3. 离线 Playwright 冒烟** | `./scripts/run-smoke.sh`（等价 `make app-smoke`） | `client/packages/app/scripts/fake-backend.ts`（无模型费用） | `scripts/free-port.mjs` 动态分配 `ELLO_SMOKE_APP_PORT` / `ELLO_SMOKE_SHELL_PORT` | 9 份离线 spec，验证真实浏览器中的布局、滚动、SSE 与交互回归 |
| **4. 编译版 Go `ello-server` 冒烟 E2E** | `make app-go-e2e`（或 `./scripts/run-live.sh go-e2e`） | **编译版 Go `ello-server`，零模型费用** | `playwright.go-server.config.ts`：临时 `ELLO_HOME` + 动态 `127.0.0.1:0` 后端端口 + 可配置 `ELLO_GO_E2E_APP_PORT` | **改前后端契约、鉴权、SSE 或 Go 控制面必跑**：快速端到端验证 Go 服务端与前端联调 |
| **5. Go 控制面全栈 Playwright 冒烟** | `./scripts/run-fullstack-smoke.sh` | **编译版 Go `ello-server`，零模型费用** | 独立临时 `ELLO_HOME` + `scripts/free-port.mjs` 动态分配 `ELLO_FULLSTACK_APP_PORT` / `ELLO_FULLSTACK_SHELL_PORT` | 完整全栈回归（`playwright.fullstack.config.ts`），验证真实 SQLite、WebSocket 与工作台联调 |
| **6. 真模型全栈 E2E** | `./scripts/run-live.sh app-live`（或 `make app-live`） | 真实 Go `ello-server` + 真实 LLM API | 加载 `.env.live` + 临时 `ELLO_HOME` + 自动脱敏输出 + 动态空闲端口 | 改动流式解析、工具调用或上下文压缩后跑真模型主路径 |
| **7. Electron 40 桌面端联调与冒烟** | `pnpm --dir client desktop:dev[:mock]` 或 `./scripts/run-electron-smoke.sh` | 本机 Go `ello-server` 或 `fake-backend` | 支持 `ELLO_DEV_APP_PORT`、`ELLO_HOME`、`ELLO_DESKTOP_DISABLE_SINGLE_INSTANCE=1` | 验收 `WebContentsView`、遮挡避让、IPC、内置二进制寻址与桌面生命周期 |

### 测试分层与端口隔离拓扑

```mermaid
flowchart TD
  Dev["开发者 / CI"] --> Unit["1. Vitest (.test.ts Node / .test.tsx jsdom)"]
  Dev --> SB["2. Storybook 10 (build + Light/Dark & axe-core)"]
  Dev --> Smoke["3. ./scripts/run-smoke.sh"]
  Dev --> GoE2E["4. make app-go-e2e (playwright.go-server.config.ts)"]
  Dev --> Fullstack["5. ./scripts/run-fullstack-smoke.sh"]
  Dev --> Live["6. ./scripts/run-live.sh app-live"]
  Dev --> Desktop["7. pnpm --dir client desktop:dev[:mock]"]

  Smoke --> FP1["free-port.mjs 分配空闲端口"]
  FP1 --> FakeSrv["client/packages/app/scripts/fake-backend.ts"]
  FP1 --> Vite1["Vite App"]
  Vite1 --> PW1["Playwright (playwright.config.ts)"]
  FakeSrv --> PW1

  GoE2E --> GoBin1["编译版 Go ello-server (127.0.0.1:0 + 临时 ELLO_HOME)"]
  GoBin1 --> PWGo["Playwright Go E2E"]

  Fullstack --> FP2["free-port.mjs 分配空闲端口"]
  FP2 --> GoBin2["编译版 Go ello-server (临时 ELLO_HOME)"]
  FP2 --> Vite2["Vite App"]
  Vite2 --> PW2["Playwright (playwright.fullstack.config.ts)"]
  GoBin2 --> PW2

  Live --> GoBin3["Go ello-server + 真实 LLM Key (输出自动脱敏)"]
  GoBin3 --> PW3["Playwright (playwright.live.config.ts)"]

  Desktop --> Electron["Electron 40 主进程 (已清除 ELECTRON_RUN_AS_NODE)"]
  Electron --> Vite3["Vite (ELLO_DEV_APP_PORT, strictPort)"]
  Electron -.->|"--mock 模式"| FakeSrv2["fake-backend"]
```

### Electron 多实例隔离联调示例

```bash
TMP_HOME="$(mktemp -d)"

# 终端 1：启动隔离 Go ello-server
(cd server && go run ./cmd/ello-server serve \
  --config conf/dev.yaml \
  --data-dir "$TMP_HOME" \
  --db "$TMP_HOME/ello.db" \
  --addr 127.0.0.1:18499)

# 终端 2：启动独立 Electron 开发实例（不抢单实例锁与 5173 端口）
ELLO_HOME="$TMP_HOME" \
ELLO_DEV_APP_PORT=5199 \
ELLO_DESKTOP_DISABLE_SINGLE_INSTANCE=1 \
ELLO_DESKTOP_DISABLE_TRAY=1 \
pnpm --dir client desktop:dev
```

---

## 2. 按症状直达根因的排障 Runbook

| 症状 | 根因定位 | 解决方法 |
| --- | --- | --- |
| **`vite` 启动报 `Port 5173 is already in use`** | `vite.config.ts` 开启了 `strictPort: true`，防止端口漂移连错后端 | Playwright 改用 `./scripts/run-smoke.sh` 或 `./scripts/run-fullstack-smoke.sh`（自动调用 `scripts/free-port.mjs`）；桌面开发传 `ELLO_DEV_APP_PORT=<空闲端口>` |
| **手工启动 Electron 报 `app is undefined` 或直接退出** | 父终端注入了 `ELECTRON_RUN_AS_NODE=1` | 优先使用 `pnpm --dir client desktop:dev`（`client/packages/desktop-electron/scripts/dev.mjs` 自动删除该变量）；手工启动前先 `unset ELECTRON_RUN_AS_NODE` |
| **桌面端提示找不到 `ello-server` 或 `ello` 二进制** | 尚未执行 Go 构建或未暂存桌面端资源目录 | 运行 `bash server/script/build.sh --stage-electron`，或通过 `ELLO_SERVER_BIN` / `ELLO_CLI_BIN` 显式指向编译产物 |
| **macOS 开发构建反复弹出 Keychain 密码框** | 无正式签名证书时 `safeStorage` 触发系统钥匙串校验 | 本地调试启动 Electron 时附加 `--use-mock-keychain`，或使用本机回环连接读取 `api.token` |
| **弹窗或下拉菜单被右侧原生浏览器挡住** | `WebContentsView` 层级高于页面 DOM；新增浮层未带标准 ARIA 角色或误加了豁免属性 | 确认浮层具备 `[role="dialog|alertdialog|menu|listbox"]` 或 `[data-radix-popper-content-wrapper]`，未误标 `data-ello-allow-native-browser="true"`；自定义遮罩请递增 `store/overlays.ts` 遮挡计数 |
| **macOS 锁屏或后台 Space 时浏览器截图失败** | 系统合成器挂起导致 `webContents.capturePage` 不可用 | `window-manager.ts` 已自动降级租用 `ElectronDebuggerLease` 调用 CDP `Page.captureScreenshot`；若仍失败请确认目标标签页未销毁且为 `http(s):` 页面 |
| **Storybook 巡检超时或内存暴涨** | Story 内写了超大规模 DOM 压测循环或重复亮/暗变体 | 移除手动重复的 Light/Dark Story，避免把万行级压测放进默认 axe 巡检列表 |
