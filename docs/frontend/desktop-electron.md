# Electron 40 桌面端壳（Desktop）实现指南

> **Agent 速查卡**
> - **源码入口**：主进程与 Preload 在 `client/packages/desktop-electron/src/`（`entry.ts`、`main.ts`、`runtime-binaries.ts`、`desktop-ipc.ts`、`preload.ts`、`preload-entry.ts`、`token-store.ts`、`api-proxy.ts`、`window-manager.ts`、`webcontents-pool.ts`、`visual-frame-guard.ts`、`inspect-script.ts`、`cdp-proxy.ts`、`host-bridge-client.ts`）；跨进程契约在 `client/packages/desktop-contract/src/`；渲染层适配在 `client/packages/app/src/lib/desktop/`
> - **启动与构建**：`pnpm --dir client desktop:dev`（对接本地 Go `ello-server`）、`pnpm --dir client desktop:dev:mock`（自带 `fake-backend`）、`bash server/script/build.sh --stage-electron` + `make app-desktop`
> - **不可违反的边界**：Electron `extraResources` **仅打包 `ello-server` 与 `ello`**（绝不包含 `ello-node`）；`sandbox: true` 下新增或修改任何 IPC 通道必须同步更新 `@ello/desktop-contract`、`desktop-ipc.ts`、`preload.ts` 与 `preload-entry.ts`；绝不向渲染进程暴露 `ipcRenderer` 或 Node 原语；`client/` 不包含 `node-pty`（真 PTY 由 Go `ello-server` 托管）
> - **相关文档**：[前端总览](client-architecture.md)、[数据流与实时同步](data-flow-and-realtime-sync.md)、[浏览器与宿主桥接](../backend/browser-and-host-bridge.md)、[前端测试与调试](../sop/frontend-testing-and-debugging.md)
> - **验证命令**：`pnpm --dir client --filter @ello/desktop-contract build && pnpm --dir client --filter @ello/desktop-electron typecheck && pnpm --dir client --filter @ello/desktop-electron lint && pnpm --dir client --filter @ello/desktop-electron test && pnpm --dir client --filter @ello/desktop-electron build`

---

## 1. 启动链路、内置 Go 二进制解析与生命周期

`@ello/desktop-electron` 基于 **Electron 40**，编译后由 `dist/entry.js` 启动并加载自包含预加载脚本 `dist/preload-entry.cjs`。

### 1.1 内置 Go 运行时二进制寻址（`runtime-binaries.ts`）

桌面端 `extraResources` 严格**仅打包 `ello-server` 与 `ello`**（跨主机无状态执行节点 `ello-node` 为独立部署制品，绝不随桌面安装包分发）。`resolveRuntimeBinary(name)` 按以下固定优先级寻址：

1. **显式环境变量覆盖**：`ELLO_SERVER_BIN` / `ELLO_GO_SERVER_BIN`（对应 `ello-server`），`ELLO_CLI_BIN` / `ELLO_BIN`（对应 `ello`）；
2. **Electron 打包资源目录（`process.resourcesPath`）**：`<resourcesPath>/bin/<platform>-<arch>/`（macOS 支持 `darwin-universal` 回退）→ `<resourcesPath>/bin/`；
3. **开发期暂存目录**：执行 `bash server/script/build.sh --stage-electron` 产出的 `<packageRoot>/resources/bin/<platform>-<arch>/`；
4. **仓库构建产物目录**：执行 `bash server/script/build.sh` 产出的 `<repoRoot>/dist/bin/<goos>-<goarch>/`。

Windows 平台自动附加 `.exe` 后缀并映射 `win32-x64` ↔ `windows-amd64`。

### 1.2 渲染层加载优先级与环境变量

主进程按顺序选择渲染层来源：
1. `ELLO_DESKTOP_APP_URL`（开发模式默认指向 `http://127.0.0.1:${ELLO_DEV_APP_PORT}`）；
2. `ELLO_DESKTOP_DIST_HTML`（指定本地构建的 HTML 文件）；
3. 默认检测 `../../app/dist/index.html`（`client/packages/app/vite.config.ts` 已配置 `base: './'`，原生支持 `file://` 加载静态产物）；
4. 回退开发地址 `http://127.0.0.1:5173`。

常用运行环境变量：`ELLO_DESKTOP_DISABLE_TRAY=1`（禁用系统托盘）、`ELLO_DESKTOP_DISABLE_SINGLE_INSTANCE=1`（允许同机多开调试）、`ELLO_HOST_BRIDGE_URL` / `ELLO_HOST_BRIDGE_TICKET`（启用宿主桥接）、`ELLO_DEV_APP_PORT`（Vite 开发端口）。

> **排障提示**：`client/packages/desktop-electron/scripts/dev.mjs` 在启动 Electron 前会自动移除 `ELECTRON_RUN_AS_NODE` 环境变量；若手工启动 Electron，务必先清除该变量，避免 Electron 退化为纯 Node 进程无法拉起窗口。

### 1.3 四方通信边界图

```mermaid
flowchart LR
  subgraph Renderer["渲染进程（@ello/app, sandbox: true）"]
    UI["React 19 UI / BrowserTab / ConnectionProvider"]
    DesktopBridge["lib/desktop/"]
    UI --> DesktopBridge
  end

  subgraph Main["Electron 40 主进程（@ello/desktop-electron）"]
    Preload["preload-entry.cjs（contextBridge -> window.elloDesktop）"]
    Ipc["desktop-ipc.ts（IPC / OpenIn / KeepAwake / QuitHold）"]
    Runtime["runtime-binaries.ts（内置 ello-server + ello）"]
    Token["token-store.ts（api.token + safeStorage）"]
    Proxy["api-proxy.ts（HTTP / SSE 受控代理）"]
    Win["window-manager.ts & webcontents-pool.ts"]
    Cdp["cdp-proxy.ts（127.0.0.1:0 + 256-bit 令牌）"]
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

  subgraph Backend["Go 控制面（ello-server）"]
    RestSse["REST /v1/* + Global & Session SSE"]
    PtyWs["WS /v1/terminals/:tid/ws"]
    HostWs["WS /v1/hosts/bridge"]
  end

  DesktopBridge <-->|"window.elloDesktop"| Preload
  UI --> RestSse
  UI -->|"xterm.js WebGL + 30s 短票据"| PtyWs
  Proxy -.-> RestSse
  Win <-->|"addChildView / setBounds"| NativeBrowser
  Bridge <-->|"双向 JSON-RPC 2.0"| HostWs
  Runtime -.->|"托管启动"| Backend
```

---

## 2. 双 Preload 架构、共享契约与 IPC 安全守卫

Electron 开启 `sandbox: true` 后，预加载脚本不能在运行时按相对路径动态 `require` 其他模块，因此通过 `@ello/desktop-contract` 与两份 Preload 文件兼顾可测性与沙箱约束：

1. **`@ello/desktop-contract`**（`client/packages/desktop-contract/src/`）：集中声明 IPC 通道名、请求/响应类型与运行时接口；
2. **`src/preload.ts`**：依赖注入形态的工厂函数，专供 Vitest 单元测试；
3. **`src/preload-entry.ts`**：零外部相对导入的自包含单文件入口，由 `tsconfig.preload.json` 与 `client/packages/desktop-electron/scripts/finalize-preload.mjs` 打包为 `dist/preload-entry.cjs`，仅通过 `contextBridge.exposeInMainWorld('elloDesktop', ...)` 暴露白名单 API。

### 核心安全守卫

- **`OpenIn` 路径与命令防注入（`desktop-ipc.ts`）**：仅支持受控目标（`finder` / `vscode` / `terminal` / `custom`），严格校验绝对路径并拒绝 `..` 穿越与控制字符；自定义应用名禁止 Shell 元字符，底层一律使用 `execFile`（不经 shell 解释）。
- **防休眠与二次确认退出**：`KeepAwakeController` 封装 `powerSaveBlocker` 并在退出时自动释放；`QuitHoldGuard` 默认 1200ms 窗口二次确认，防止误按快捷键关闭工作台。
- **单实例锁与平台生命周期**：默认通过 `app.requestSingleInstanceLock()` 防止重复实例；macOS 关闭主窗口默认隐藏后台常驻，点击 Dock 或托盘唤醒，`⌘Q` 或托盘退出才彻底清理。

---

## 3. 凭据安全存储与受控 API 代理

- **`DesktopTokenStore`（`token-store.ts`）**：
  - 本机管理 Token（`api.token`）读取前检查父目录与文件非符号链接，在 POSIX 下配合 `O_RDONLY | O_NOFOLLOW | O_NONBLOCK` 与 `fstatSync` 校验 `dev` / `ino` 防止 TOCTOU 竞争；
  - 远端手工 Token 经 Electron `safeStorage.encryptString` 加密后原子落盘为 `remote-token.enc`（权限 `0600`）；macOS 无证书本地开发可附加 `--use-mock-keychain` 避免重复 Keychain 弹窗。
- **`DesktopApiProxy`（`api-proxy.ts`）**：校验 HTTP 方法白名单与 `/v1` 路径边界（拒绝 `..`、反斜杠、`@` 与控制字符），剥离渲染层传入的敏感头并由主进程按来源注入 `Authorization: Bearer`，支持 `32 MB` 单响应上限与分块 SSE 转发。

---

## 4. 原生 `WebContentsView` 浏览器池、遮挡避让与 CDP 代理

### 4.1 标签池与双路径截图（`window-manager.ts`、`webcontents-pool.ts`、`visual-frame-guard.ts`）

- 每个浏览器 Profile 隔离在独立持久化分区 `persist:ello-profile-<profileId>`，导航 URL 仅允许 `http:` / `https:`；
- `visual-frame-guard.ts` 与 `window-manager.ts` 协同管理视觉帧安全与截图降级：优先 `webContents.capturePage(rect)`，当锁屏或后台 Space 导致显示表面不可用时自动临时租用 `ElectronDebuggerLease` 回退至 CDP `Page.captureScreenshot`。

### 4.2 DOM 浮层遮挡避让双保险

原生 `WebContentsView` 由系统合成在页面 DOM 之上，前端通过“显式遮挡计数（`store/overlays.ts`）+ DOM `MutationObserver` 自动探测弹窗/菜单”双保险动态切换 `visible: false` 临时移除子视图，同时豁免纯 Tooltip 与显式声明 `data-ello-allow-native-browser="true"` 的无重叠浮窗。

```mermaid
sequenceDiagram
  participant User as "用户操作"
  participant DOM as "Radix 浮层 / store/overlays"
  participant Tab as "BrowserTab.tsx"
  participant IPC as "Preload + desktop-ipc"
  participant WM as "WindowManager"

  User->>DOM: "打开弹窗或下拉菜单"
  DOM-->>Tab: "MutationObserver 触发或遮挡计数 > 0"
  Tab->>IPC: "setBrowserTabBounds({ visible: false })"
  IPC->>WM: "mainWindow.contentView.removeChildView(tab.view)"
  Note over DOM,WM: 原生浏览器临时移出，DOM 浮层完整显示

  User->>DOM: "关闭弹窗或菜单"
  DOM-->>Tab: "无活跃遮挡浮层"
  Tab->>IPC: "setBrowserTabBounds({ x, y, width, height, visible: true })"
  IPC->>WM: "addChildView + setBounds 恢复显示"
```

### 4.3 网页批注拾取、CDP 代理与 HostBridge 客户端

- **Closed Shadow DOM 批注拾取（`inspect-script.ts`）**：注入高亮与批注 Pin 均隔离在 Closed Shadow DOM 中，通过每次生成的随机 Nonce 校验 `console-message` 回传事件，避免目标网页样式干扰或脚本伪造。
- **`CdpWsProxy`（`cdp-proxy.ts`）**：绑定 `127.0.0.1:0` 与 256-bit 随机令牌，升级握手校验 `Host` 与 `Origin` 防 DNS Rebinding 与 CSWSH，单帧上限 16 MB，经引用计数租约复用 `webContents.debugger`。
- **`HostBridgeClient`（`host-bridge-client.ts`）**：连接 Go `ello-server` 的 `WS /v1/hosts/bridge`，声明 `webview_browser` 能力，响应 `browser.tabs.*`、`browser.agent_cursor` 与 `browser.handoff_required` 等 JSON-RPC 2.0 指令。
