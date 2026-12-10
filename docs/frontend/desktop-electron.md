# Electron 桌面端架构、原生浏览器与排障专篇

> **Agent 速查卡**
> - **源码入口**：主进程与 Preload 在 `client/packages/desktop-electron/src/`（入口 `entry.ts` / `main.ts`、`desktop-ipc.ts`、`preload.ts`、`preload-entry.ts`、`token-store.ts`、`api-proxy.ts`、`window-manager.ts`、`inspect-script.ts`、`cdp-proxy.ts`、`host-bridge-client.ts`）；渲染层适配在 `client/packages/app/src/lib/desktop/`
> - **启动与构建**：`pnpm --dir client desktop:dev`（对接本机 `ello serve`）、`pnpm --dir client desktop:dev:mock`（自带 `fake-backend`）、`make app-desktop`
> - **不可违反的边界**：`sandbox: true` 下新增或修改任何 IPC 通道必须 **3 处同步**（`desktop-ipc.ts`、`preload.ts`、`preload-entry.ts`）；绝不向渲染进程暴露 `ipcRenderer` 或 Node 原语；`OpenIn` 仅接受校验后的绝对路径且禁止 shell 元字符；`client/` 不包含 `node-pty`（真 PTY 由 Python `ello serve` 托管）
> - **相关文档**：[前端总览](client-architecture.md)、[数据流与实时同步](data-flow-and-realtime-sync.md)、[测试与真机排障](../sop/frontend-testing-and-debugging.md)
> - **验证命令**：`pnpm --dir client --filter @ello/desktop-electron typecheck && pnpm --dir client --filter @ello/desktop-electron lint && pnpm --dir client --filter @ello/desktop-electron test && pnpm --dir client --filter @ello/desktop-electron build`

---

## 1. 启动链路、环境变量矩阵与生命周期

`@ello/desktop-electron` 基于 **Electron 40**，构建后由 `dist/entry.js` 启动并加载同目录的 `dist/preload-entry.cjs`。

### 页面加载优先级（`entry.ts`）

主进程按以下优先级决定渲染层来源：
1. 若设置了 `ELLO_DESKTOP_APP_URL`，加载该 URL（开发模式默认由 `scripts/dev.mjs` 传入 `http://127.0.0.1:${ELLO_DEV_APP_PORT}`）；
2. 否则若设置了 `ELLO_DESKTOP_DIST_HTML`，加载指定的本地 HTML 文件；
3. 否则检测 `../../app/dist/index.html` 是否存在，存在则加载该静态产物；
4. 以上皆无时回退到默认开发地址 `http://127.0.0.1:5173`。

### 环境变量矩阵

| 环境变量 | 生效位置 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `ELLO_DESKTOP_APP_URL` | `entry.ts` | 未设置（回退 `http://127.0.0.1:5173`） | 指定渲染进程加载的开发服 URL |
| `ELLO_DESKTOP_DIST_HTML` | `entry.ts` | 未设置（检测 `../../app/dist/index.html`） | 指定本地构建 HTML 文件路径 |
| `ELLO_DESKTOP_DISABLE_TRAY` | `entry.ts` | 未设置（默认启用托盘） | 设为 `1` 时禁用系统托盘图标 |
| `ELLO_DESKTOP_DISABLE_SINGLE_INSTANCE` | `entry.ts` | 未设置（默认启用单实例锁） | 设为 `1` 时关闭单实例锁，允许同机多开调试 |
| `ELLO_HOST_BRIDGE_URL` | `entry.ts` | 未设置（不启用） | 后端宿主桥接 WebSocket 地址（`WS /v1/hosts/bridge`） |
| `ELLO_HOST_BRIDGE_TICKET` | `entry.ts` | 未设置 | 连接宿主桥接时使用的鉴权短票据 |
| `ELLO_DEV_APP_PORT` | `scripts/dev.mjs` | `5173` | `pnpm desktop:dev` 启动 Vite 的端口（支持多 worktree 并行） |

> **排障防坑**：`scripts/dev.mjs` 在 `spawn` Electron 二进制前会显式执行 `delete electronEnv.ELECTRON_RUN_AS_NODE`。在部分 IDE 集成终端或 CI 环境中父进程可能注入 `ELECTRON_RUN_AS_NODE=1`，导致 Electron 退化为普通 Node 进程而无法初始化 GUI；若手工直接启动 Electron，务必先 `unset ELECTRON_RUN_AS_NODE`。

### 单实例锁与 macOS 生命周期

- **单实例锁**：默认调用 `app.requestSingleInstanceLock()`；未抢到锁的第二个实例直接 `app.quit()` 并返回 `acquiredLock: false`，已运行实例收到 `second-instance` 事件时唤醒并聚焦主窗口。
- **macOS 关窗与唤醒**：macOS 上关闭主窗口不会退出应用，而是隐藏窗口并保持后台常驻；点击 Dock 图标（`activate`）或托盘菜单重新显示并聚焦主窗口，只有按 `⌘Q` 或通过托盘退出菜单才会触发 `before-quit` 彻底清理并退出。非 macOS 平台在 `window-all-closed` 时直接退出。

### 四方通信边界

```mermaid
flowchart LR
  subgraph Renderer["渲染进程（@ello/app, sandbox: true）"]
    UI["React UI / BrowserTab / ConnectionProvider"]
    DesktopBridge["lib/desktop/bridge.ts"]
    UI --> DesktopBridge
  end

  subgraph Main["Electron 主进程（@ello/desktop-electron）"]
    Preload["preload-entry.cjs（contextBridge -> window.elloDesktop）"]
    Ipc["desktop-ipc.ts（39 通道 / OpenIn / KeepAwake / QuitHold）"]
    Token["token-store.ts（api.token + safeStorage）"]
    Proxy["api-proxy.ts（HTTP / SSE 受控代理）"]
    Win["window-manager.ts（WebContentsView 标签池）"]
    Cdp["cdp-proxy.ts（127.0.0.1 随机端口 + 256-bit 令牌）"]
    Bridge["host-bridge-client.ts（JSON-RPC 2.0）"]

    Preload <-->|"ipcRenderer.invoke / on"| Ipc
    Ipc --> Token
    Ipc --> Proxy
    Ipc --> Win
    Win --> Cdp
    Bridge --> Win
    Bridge --> Cdp
  end

  subgraph NativeBrowser["原生浏览器视图（WebContentsView）"]
    WebPage["目标网页（persist:ello-profile-<id>）"]
    Inspect["inspect-script.ts（Closed Shadow DOM + Nonce）"]
    WebPage --- Inspect
  end

  subgraph Backend["Python 后端（ello serve）"]
    RestSse["REST /v1/* + Global & Session SSE"]
    PtyWs["WS /v1/terminals/{tid}/ws"]
    HostWs["WS /v1/hosts/bridge"]
  end

  DesktopBridge <-->|"window.elloDesktop"| Preload
  UI -.->|"当前默认：loadToken + 渲染层 fetch"| RestSse
  UI -->|"xterm.js + 30s 短票据"| PtyWs
  Proxy -.->|"可选代理路径（createProxyFetch）"| RestSse
  Win <-->|"addChildView / setBounds / console-message"| NativeBrowser
  Bridge <-->|"双向 JSON-RPC 2.0"| HostWs
```

---

## 2. 双 Preload 架构与 39 个 IPC 通道

### 为什么有两份 Preload 文件

Electron 开启 `sandbox: true` 后，Preload 脚本在受限沙箱里执行，**不能在运行时 `import` 或 `require` 其他相对路径模块**，因此项目维护了两份职责清晰的源码：

1. **`src/preload.ts`**：面向对象/依赖注入形态的工厂函数，导入共享类型与 `DESKTOP_IPC_CHANNELS`，专供 Vitest 单元测试和类型推导。
2. **`src/preload-entry.ts`**：**零外部相对导入的单文件自包含入口**，内联同一套通道常量并直接调用 `contextBridge.exposeInMainWorld('elloDesktop', ...)`。编译阶段由 `tsconfig.preload.json` 编译为 CommonJS，再经 `scripts/finalize-preload.mjs` 重命名为 `dist/preload-entry.cjs`。

> **3 处同步铁律**：凡新增、删除或改名任何 IPC 通道，必须同时更新 `src/desktop-ipc.ts`、`src/preload.ts` 和 `src/preload-entry.ts`（并同步调整 `client/packages/app/src/lib/desktop/` 封装），否则单测通过但真实 Electron 运行时报错。

### 全部 39 个 IPC 通道分类表（30 `invoke` + 9 主进程推送）

| 分组 | 方向 | 通道清单（前缀 `ello:desktop:`） | 说明 |
| --- | --- | --- | --- |
| **系统与应用控制（6）** | 渲染 → 主进程（`invoke`） | `open-in`、`open-external-url`、`set-keep-awake`、`set-quit-hold`、`confirm-quit`、`get-state` | 外部工具打开、防休眠、二次确认退出、桌面态快照 |
| **Token 凭据（4）** | 渲染 → 主进程（`invoke`） | `token:local`、`token:remote-load`、`token:remote-save`、`token:remote-clear` | 本机 Token 读取与远端 Token 加密存取/清理 |
| **HTTP/SSE 代理（4）** | 渲染 → 主进程（`invoke`） | `proxy:has-token`、`proxy:http`、`proxy:sse-start`、`proxy:sse-stop` | 主进程代发请求与 SSE 建流/停流 |
| **通知与日志（2）** | 渲染 → 主进程（`invoke`） | `notification:show`、`log` | 原生系统通知与结构化日志落盘 |
| **原生浏览器控制（14）** | 渲染 → 主进程（`invoke`） | `browser:create-tab`、`browser:set-bounds`、`browser:navigate`、`browser:history`、`browser:reload`、`browser:stop`、`browser:toggle-devtools`、`browser:switch-profile`、`browser:close-tab`、`browser:get-cdp-endpoint`、`browser:capture-screenshot`、`browser:set-inspect-mode`、`browser:sync-comments`、`browser:focus-comment` | `WebContentsView` 生命周期、几何布局、Profile 切换、截图与网页批注 |
| **主进程事件推送（9）** | 主进程 → 渲染（`on`） | `event:agent-cursor`、`event:handoff-required`、`event:tab-updated`、`event:element-comment-added`、`event:element-comment-updated`、`event:element-comment-deleted`、`event:quit-hold-prompt`、`event:proxy-sse`、`event:notification-click` | Agent 指针、人工接管、标签页快照、元素批注、退出提示、SSE 块与通知点击 |

### 关键安全与交互守卫（`desktop-ipc.ts`）

- **`OpenIn` 安全防护**：仅接受 `finder`、`vscode`、`terminal`、`custom` 四种目标；路径经 `validateOpenInPath` 校验（必须为绝对路径或 `~/` 开头，拒绝控制字符与 `..` 路径穿越）；`custom` 应用名经 `CUSTOM_APP_SAFE_PATTERN` 与 `SHELL_META_PATTERN` 双重过滤；底层全部使用 `execFile`（不经 shell 解释），杜绝命令注入。
- **`KeepAwakeController`**：封装 `powerSaveBlocker.start('prevent-display-sleep')`，幂等开关并在应用退出时自动释放。
- **`QuitHoldGuard`**：默认窗口期 `1200ms`。开启后首次触发 `before-quit` 会拦截退出并向渲染器推送 `event:quit-hold-prompt`（带 `remainingMs`），只有在 1200ms 窗口内二次触发退出，或渲染器显式调用 `confirmQuit()` 才真正放行。

---

## 3. 凭据存储、受控代理与当前真实接线现状

### `DesktopTokenStore`（`token-store.ts`）

- **本机 Token（`$ELLO_HOME/run/api.token`）**：先对直接父目录与目标文件执行 `lstatSync` 拒绝符号链接；在 POSIX 下以 `O_RDONLY | O_NOFOLLOW | O_NONBLOCK` 打开后立即 `fstatSync` 对比 `dev` / `ino` 防止 TOCTOU 竞争；限制最大 `4096` 字节并拒绝换行与空值。
- **远端手工 Token（`remote-token.enc`）**：调用 Electron `safeStorage.encryptString` 加密后原子写入 App `userData` 目录（权限 `0600`）。
- **macOS 开发版防 Keychain 弹窗**：无正式签名证书的本地开发构建调用 `safeStorage` 时，macOS 可能反复弹出 Keychain 授权框；开发调试启动 Electron 时可附带 `--use-mock-keychain` 规避。

### `DesktopApiProxy`（`api-proxy.ts`）与真实接线现状

`DesktopApiProxy` 已在主进程完整实现，同时渲染层在 `client/packages/app/src/lib/desktop/bridge.ts` 也已封装 `createProxyFetch`：
- 仅允许 `GET`/`POST`/`PUT`/`PATCH`/`DELETE`/`HEAD`；
- 剥离渲染进程传入的 `authorization`、`host`、`cookie`、`proxy-authorization`、`content-length`，统一由主进程根据 `source`（`local` / `manual`）注入 `Authorization: Bearer`；
- 路径强制限定 `/v1` 前缀且拒绝 `..`、`.`、反斜杠、`@` 与控制字符；`local` 仅放行回环地址，`manual` 仅放行 `https:` 或回环 `http:`；
- 单次响应体上限 `32 MB`，SSE 流以 `chunkBase64` 通过 `event:proxy-sse` 通道逐块回推渲染进程。

> **重要现状说明（切勿误读）**：截至当前版本，生产路径 `ConnectionProvider.tsx` 仍调用 `loadToken(credentials, saved)` 读取明文 Token 后交给渲染层原生 `fetch` 直连后端，**尚未将 `createProxyFetch` 切换为默认传输层**。因此在桌面端现状下，渲染进程在内存中仍短暂持有 Token；后续计划是将 `ConnectionProvider` 切至 `createProxyFetch` 实现“凭据完全不出主进程”。

---

## 4. `WebContentsView` 原生浏览器池与双保险遮挡避让

### 生命周期、隔离与降级（`window-manager.ts`）

- **会话分区隔离**：每个浏览器 Profile 绑定独立持久化分区 `persist:ello-profile-<profileId>`（ID 限制 `[a-zA-Z0-9_-]{1,64}`），导航 URL 仅放行 `http:` 与 `https:`。
- **忽略正常重定向中断**：`loadURL` 与 `did-fail-load` 自动忽略 `errorCode === -3`（`ERR_ABORTED`）及子 frame 失败，避免 SSO 跳转或 SPA 路由切换误报加载错误页。
- **截图双路径降级**：`captureTabScreenshotResult` 优先调用 `webContents.capturePage(rect)`；在 macOS 锁屏或后台 Space 下 `capturePage` 可能因 display surface 不可用而抛错，此时自动临时租用 `ElectronDebuggerLease` 降级调用 CDP `Page.captureScreenshot`（并在 `finally` 中释放租约），确保截图零中断。

### DOM 浮层遮挡避让双保险机制

Electron 原生 `WebContentsView` 由操作系统合成在页面 DOM 之上，若不主动隐藏，任何模态框或下拉菜单都会被原生浏览器盖住。前端在 `BrowserTab.tsx` 采用**显式计数 + DOM 自动探测**双保险避让：

1. **显式遮挡计数**：读取 `store/ui` 的 `nativeBrowserOccludedCount`（打开全屏遮罩或主动声明遮挡的组件递增计数）。
2. **DOM `MutationObserver` 自动探测**：`hasActiveDomOverlay()` 扫描活跃的 `[role="dialog"]`、`[role="alertdialog"]`、`[role="menu"]`、`[role="listbox"]` 及打开态 `[data-radix-popper-content-wrapper]`。
3. **精准豁免**：显式忽略纯悬停提示（`[data-slot="tooltip-content"]`）与标注 `data-ello-allow-native-browser="true"` 的不重叠浮窗（如左侧批注详情 Popover），防止悬停图标或看批注时右侧浏览器闪烁。

```mermaid
sequenceDiagram
  participant User as 用户 / 界面操作
  participant DOM as Radix 浮层 / UI Store
  participant Tab as BrowserTab.tsx
  participant IPC as Preload + desktop-ipc
  participant WM as WindowManager

  User->>DOM: 打开弹窗 / 下拉菜单（非 Tooltip 且无豁免标记）
  DOM-->>Tab: MutationObserver 触发或 nativeBrowserOccludedCount > 0
  Tab->>IPC: setBrowserTabBounds({ x, y, width, height, visible: false })
  IPC->>WM: 更新标签几何并检测 visible=false
  WM->>WM: mainWindow.contentView.removeChildView(tab.view)
  Note over DOM,WM: 原生浏览器临时移出，DOM 浮层完整可见

  User->>DOM: 关闭弹窗 / 菜单
  DOM-->>Tab: MutationObserver 检测无活跃遮挡浮层
  Tab->>IPC: setBrowserTabBounds({ x, y, width, height, visible: true })
  IPC->>WM: 恢复挂载并重设边界
  WM->>WM: addChildView(tab.view) + tab.view.setBounds(...)
```

---

## 5. 网页元素拾取、跨页批注 Pin、CDP 代理与宿主桥接

### `inspect-script.ts` 拾取与跨页批注

- **Closed Shadow DOM 隔离**：注入目标网页的高亮框、拾取工具栏和批注 Pin 全部挂载在 `host.attachShadow({ mode: 'closed' })` 内，既不污染宿主页面样式，也不被目标网页 CSS 覆盖。
- **Nonce 校验与 `console-message` 回传**：每次启用拾取或同步 Pin 时主进程生成随机 Nonce；注入脚本仅将带 Nonce 前缀的结构化 JSON 输出到 `console`，主进程监听 `webContents` 的 `console-message` 事件并严格校验 Nonce 后才解析为批注事件（新增/更新/删除）转发给渲染进程。
- **跨页匹配**：通过 `normalizeCommentPageKey(rawUrl)` 规范化 URL（归一化 origin + pathname + search、忽略无意义的 hash/尾斜杠差异），在页面跳转时仅渲染属于当前页的批注 Pin。

### `CdpWsProxy`（`cdp-proxy.ts`）

- 启动时绑定 `127.0.0.1:0`（动态回环端口），生成 **256-bit CSPRNG** 认证令牌，提供 `ws://127.0.0.1:<port>/cdp/<browserTabId>?token=<token>`。
- **安全校验**：升级握手时校验 `Host` 头（`isLoopbackHostHeader` 防 DNS Rebinding）、校验 `Origin` 头（`isAllowedOriginHeader` 防跨站 WebSocket 劫持 CSWSH）、使用 `timingSafeEqual` 比对令牌，单帧上限 16 MB。
- **`ElectronDebuggerLease`**：以引用计数管理单个标签页的 `webContents.debugger`（CDP 1.3），允许多消费者（CDP 代理、锁屏截图降级等）共享附加会话，归零或视图销毁时自动分离。

### `HostBridgeClient`（`host-bridge-client.ts`）

配置 `ELLO_HOST_BRIDGE_URL` 后，桌面主进程主动连接 Python 后端的 `WS /v1/hosts/bridge`，上行通告 `capabilities: ["webview_browser"]` 与周期心跳，下行响应后端发起的 **JSON-RPC 2.0** 方法：

| RPC 方法 | 作用 |
| --- | --- |
| `browser.tabs.list` | 列出当前托管的所有 `WebContentsView` 标签页快照 |
| `browser.tabs.create` | 按指定 Profile 与 URL 创建新标签页 |
| `browser.tabs.navigate` | 控制指定标签页跳转到目标 URL |
| `browser.tabs.close` | 关闭指定标签页并释放调试租约 |
| `browser.tabs.cdp_endpoint` | 获取该标签页带令牌的本地 CDP WebSocket 地址 |
| `browser.tabs.set_profile` | 切换标签页的持久化会话分区 Profile |
| `browser.tabs.toggle_devtools` | 打开或关闭该标签页的 DevTools |
| `browser.agent_cursor` | 向渲染进程转发 Agent 操作光标叠加层坐标与动作 |
| `browser.handoff_required` | 通知渲染进程展示人工接管提示（验证码、登录、Passkey、支付等） |

---

## 6. 打包与 `file://` 加载注意点

- **当前 `vite.config.ts` 的 `base` 现状**：`client/packages/app/vite.config.ts` 目前未显式配置 `base: './'`（Vite 默认 `base: '/'`），因此构建产出的 `dist/index.html` 引用的是 `/assets/...` 与 `/theme-boot.js` 绝对根路径。
- **直接影响**：如果仅通过 `ELLO_DESKTOP_DIST_HTML` 或默认 `file://` 协议直接打开 `packages/app/dist/index.html`，Electron 渲染进程会按文件系统根目录解析 `/assets/...` 导致静态资源 404 与白屏。
- **当前应对与后续演进**：本地开发与验收请优先走 `pnpm --dir client desktop:dev`（HTTP 加载 Vite 开发服）或使用静态 HTTP 服务承载 `dist/`；后续做正式桌面安装包（dmg / appimage）前，需先为 `vite.config.ts` 补齐 `base: './'` 并调整 `public/theme-boot.js` 相对路径引用。
