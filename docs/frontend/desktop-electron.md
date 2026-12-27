# Electron 40 桌面端主进程、安全沙箱与网页预览板实现

本文档深入拆解 `@ello/desktop-electron`（Electron `40.10.6`）的五大核心子系统：`ManagedElloServerSupervisor` 服务发现与登录 Shell 托管自启、macOS `44px` 顶栏与 `54px` 红绿灯几何校准、双 Preload 零外链沙箱与全通道 `senderFrame === mainFrame` 硬校验、`DesktopTokenStore` 六元组缓存加 `DesktopApiProxy` 零 Base64 `Uint8Array` 二进制直传，以及 `WebContentsViewPool` 6-LRU 网页预览板（含 DIP 四边取整缩放、`250ms` JPEG 85 冻结帧避让、`allowedLocalRoot` 双层 `file://` 围栏与 `ElectronDebuggerLease` CDP `1.3` 租约）。

- **源码目录**：`client/packages/desktop-electron/src/`、`client/packages/desktop-contract/src/`、`client/packages/app/src/lib/desktop/`
- **关联文档**：[前端与桌面端架构总览](client-architecture.md) · [前端数据流与实时同步](data-flow-and-realtime-sync.md) · [启动托管、配对与多机节点](../features/01-startup-pairing-and-multihost.md) · [网页预览板与外部自动化技能](../features/09-web-preview-and-external-automation-skills.md)

---

## 1. `ManagedElloServerSupervisor`：服务发现、登录 Shell 托管自启与优雅排空

核心源码：`entry.ts`、`main.ts`、`managed-server.ts`、`runtime-binaries.ts`、`electron-types.ts`。

桌面用户双击打开 Ello.app 时，既期望零配置秒进工作台，又可能在终端里已经手工跑着一个自定义端口的 `ello-server`（例如多 Worktree 调试或常驻后台守护进程）。主进程围绕默认数据目录 **`~/.ello`**（可由 `ELLO_HOME` 覆盖）与默认回环端口 **`18421`** 实现了「先发现复用、未命中再托管拉起」的确定性状态机。

### 1.1 `--stage-electron` 双二进制边界与四级寻址（`runtime-binaries.ts`）

`bash server/script/build.sh --stage-electron` 严格**只将 `ello-server` 与 `ello` CLI 两个二进制暂存进 Electron 打包资源目录**（`client/packages/desktop-electron/resources/bin/<platform>-<arch>/`），**绝不打包跨主机无状态执行节点 `ello-node`**。`resolveRuntimeBinary(name)` 按四级优先级定位可执行文件（自动处理 Windows `.exe` 后缀与 `win32-x64 ↔ windows-amd64` 平台名映射）：
1. 显式环境变量：`ELLO_SERVER_BIN` / `ELLO_GO_SERVER_BIN`、`ELLO_CLI_BIN` / `ELLO_BIN`；
2. 安装包 `process.resourcesPath/bin/<platform>-<arch>/`（macOS 支持 `darwin-universal` 回退）；
3. 开发期 `--stage-electron` 暂存目录 `<packageRoot>/resources/bin/<platform>-<arch>/`；
4. 仓库编译输出目录 `<repoRoot>/dist/bin/<goos>-<goarch>/`。

### 1.2 服务发现、登录 Shell 环境继承与 `before-quit` 防孤儿顺序不变量

```mermaid
sequenceDiagram
  autonumber
  participant Main as "main.ts (Electron 主进程)"
  participant Sup as "ManagedElloServerSupervisor"
  participant Disc as "$ELLO_HOME/run/server.json"
  participant Shell as "capturePosixLoginShellEnv (3s 限时)"
  participant Server as "ello-server serve (:18421)"

  Main->>Main: "1. 先行注册 app.on('before-quit') 停机钩子 (防启动窗口期孤儿进程)"
  Main->>Sup: "2. ensureStarted()"
  Sup->>Disc: "读取 server.json (校验非符号链接、<= 64 KiB、PID 存活)"
  alt 发现存活实例且 1,500ms 内 GET /healthz 健康
    Sup-->>Main: "进入 external 直连复用模式 (原生兼容非 18421 动态端口)"
  else 未命中或旧 PID 已死
    Sup->>Shell: "POSIX 下捕获用户登录 Shell 环境 (确保 claude/codex/agy/git/PATH 可见)"
    Sup->>Server: "前置随包 bin 至 PATH、注入 ELLO_CLI_BIN，带 --ready-file 拉起守护进程"
    Server-->>Sup: "15,000ms 内原子写入 ready-file 与 run/server.json"
    Sup-->>Main: "进入 managed 托管模式并创建主窗口"
  end
  Main->>Sup: "3. 应用退出触发 before-quit -> stop() (等待 6,500ms 优雅排空)"
```

**三条关键生命周期不变量**：
1. **登录 Shell 环境补齐**：macOS 从 Finder / Dock 启动 GUI 应用时，系统只提供极简 `PATH`（往往找不到用户通过 Homebrew、nvm、uv 或 cargo 安装的 `claude`、`codex`、`agy`、`git`）。`capturePosixLoginShellEnv` 以 `3s` 硬超时执行非交互登录 Shell 提取完整环境，并将随包二进制目录前置到 `PATH` 顶部、显式写入 `ELLO_CLI_BIN`，确保子进程调用的 `ello` CLI 与当前桌面端版本严格一致。
2. **`before-quit` 必须在 `ensureStarted()` 之前注册**：`main.ts` 在调用 `ensureStarted()` **之前**即绑定 `before-quit` 回收钩子。如果用户恰好在 `ello-server` 刚 `spawn` 出来、尚未写完 `ready-file` 的几百毫秒窗口期内按 `⌘Q` 退出，先行注册的钩子依然能精准终止在途子进程，杜绝后台孤儿进程占用 `:18421`。
3. **`6,500ms` 停机排空预算严格大于 Hertz `5,000ms` 窗口**：主进程终止托管 `ello-server` 时设置 `DEFAULT_SHUTDOWN_TIMEOUT_MS = 6_500`，给足 Go 控制面 5 秒 HTTP/SSE 优雅排空时间以完成 SQLite WAL checkpoint 并清理 `run/server.json`，超时未退才升级强制终止信号。外部复用（`external`）模式下桌面端退出仅断开连接，绝不误杀用户独立启动的守护进程。

---

## 2. 首帧零闪白与 macOS `44px` 顶栏 / `54px` 红绿灯精确几何

核心源码：`electron-types.ts`、`window-manager.ts`。

1. **窗口尺寸与冷启动零闪白**：
   - 主窗口默认尺寸 **`1200×800`**，最小锁定 **`720×480`**；
   - 创建 `BrowserWindow` 前，主进程同步读取 `<userData>/window-theme.json` 与 `window-locale.json`，提前设置 `nativeTheme.themeSource` 并将窗口原生底色设为 `#0a0a0b`（暗色默认）或 `#ffffff`（亮色），配合渲染层首帧前同步执行的 `public/theme-boot.js`，彻底消除暗色模式下启动瞬间的白屏闪烁。
2. **macOS `44px` 顶栏与 `54px` 红绿灯像素级对齐**：
   - 在 `platform === 'darwin'` 下，`buildMainBrowserWindowOptions()` 启用 `titleBarStyle: 'hiddenInset'` 并配置 **`MAC_TRAFFIC_LIGHT_POSITION = { x: 12, y: 14 }`**（非 macOS 平台不传该项）：
   - **垂直中轴对齐（`y = 14`）**：macOS AppKit `NSWindow.standardWindowButton` 单个按钮帧高度 `MAC_TRAFFIC_LIGHT_BUTTON_FRAME_HEIGHT_PX = 16`（内含 `12px` 视觉圆点与上下各 `2px` 帧留白）。Electron 原生 `titleBarContainer` 高度公式为 `16 + 2 × 14 = 44px`，精准贴合 `MAC_TOPBAR_HEIGHT_PX = 44`；内部 `12px` 视觉圆点落位于 `y: 16..28px`，几何中心严格落在顶栏中轴 **`y = 22px`**。
   - **水平净空保护（`x: 12..66px`，留白 `6px`）**：三颗原生按钮帧总宽 **`MAC_TRAFFIC_LIGHT_CLUSTER_WIDTH_PX = 54`**（`14 + 6 + 14 + 6 + 14 = 54px`），从 `x = 12px` 起占据 **`x: 12..66px`**。在宽度为 **`72px`** 的收起态左侧栏（`MAC_COLLAPSED_SIDEBAR_WIDTH_PX = 72`）内部，右侧恰好保留 **`6px` 安全净留白**，与主顶栏 `x = 76px` 起的 `ToggleSidebarButton` 零碰撞；进入 macOS 全屏或运行在 Windows/Linux 时，前端 `useMacTrafficLightInset` 自动回收顶栏安全留白。

---

## 3. 双 Preload 零外链沙箱与 34 Invoke / 10 Event `senderFrame` 硬校验

核心源码：`@ello/desktop-contract/src/contract.ts`、`preload.ts`、`preload-entry.ts`、`scripts/finalize-preload.mjs`、`desktop-ipc.ts`。

```mermaid
flowchart LR
  subgraph Renderer["渲染进程 (@ello/app · sandbox: true / contextIsolation: true)"]
    UI["React 19 业务组件"]
    DesktopLib["src/lib/desktop/bridge.ts"]
    UI --> DesktopLib
  end

  subgraph Preload["零外链单文件沙箱桥 (dist/preload-entry.cjs)"]
    CtxBridge["contextBridge.exposeInMainWorld('elloDesktop', frozenApi)"]
  end

  subgraph MainProc["Electron 40 主进程 (@ello/desktop-electron)"]
    Guard["assertTrustedMainRendererSender (校验 webContents + senderFrame === mainFrame)"]
    Store["DesktopTokenStore (api.token 6 元组 stat 缓存 + safeStorage profileId.enc)"]
    Proxy["DesktopApiProxy (Uint8Array 零 Base64 直传 HTTP / SSE)"]
    Views["WindowManager + WebContentsViewPool + ElectronDebuggerLease"]
    Guard --> Store
    Guard --> Proxy
    Guard --> Views
  end

  DesktopLib <-->|"34 Invoke / 10 Event"| CtxBridge
  CtxBridge <-->|"IPC Structured Clone"| Guard
```

### 3.1 为什么采用双 Preload 文件与内联构建？

当 `BrowserWindow` 开启 **`sandbox: true`**、`contextIsolation: true`、`nodeIntegration: false` 时，Chromium 沙箱中的 Preload 脚本**无权使用常规 Node 文件系统加载外部相对模块或 workspace 包**（仅拥有受限的内置 `require('electron')`）。

为此，`@ello/desktop-electron` 采用双入口职责分离：
- **`src/preload.ts`**：纯 TypeScript 依赖注入工厂（`createPreloadApi` / `exposeDesktopBridge`），不直接耦合全局 Electron 单例，便于在 Vitest Node 环境下注入假 `ipcRenderer` 做 100% 通道契约单测；
- **`src/preload-entry.ts` + `scripts/finalize-preload.mjs`**：生产构建时经 `tsc -p tsconfig.preload.json` 与 `finalize-preload.mjs` 将 `@ello/desktop-contract` 的通道表与 `createElloDesktopBridge` 内联打包为零外部依赖的单文件 **`dist/preload-entry.cjs`**（运行时仅含唯一一句 `require('electron')`），将冻结后的只读 API 暴露到 `window.elloDesktop`。

### 3.2 34 Invoke + 10 Event 通道与 `senderFrame === mainFrame` 硬校验

`@ello/desktop-contract/src/contract.ts` 集中声明全量受控 IPC 通道，**明确不包含任何读取明文 Bearer Token 的通道**：
- **34 条 `DesktopInvokeMap`**：系统控制（`openIn`、`openExternalUrl`、`setKeepAwake`、`setQuitHold`、`localApiPort`、`notificationShow`、`desktopLog`、`readLocalTextFile`、`windowTitlebarDoubleClick`、`windowFocus`、`setThemeSource`、`setLocale`、`setUnreadBadge`、`setZoomFactor`）、凭据与代理（`remoteTokenSave`、`remoteTokenClear`、`proxyHasToken`、`proxyHttp`、`proxySseStart`、`proxySseStop`）以及 14 条网页预览板控制通道（`browserCreateTab`、`browserSetBounds`、`browserNavigate`、`browserHistory`、`browserReload`、`browserStop`、`browserToggleDevTools`、`browserCloseTab`、`browserCaptureScreenshot`、`browserCaptureFreezeFrame`、`browserSetInspectMode`、`browserSyncComments`、`browserFocusComment`、`browserResolveDownload`）。
- **10 条 `DesktopEventMap`**：`eventAgentCursor`、`eventHandoffRequired`、`eventTabUpdated`、`eventElementCommentAdded`、`eventElementCommentUpdated`、`eventElementCommentDeleted`、`eventQuitHoldPrompt`、`eventProxySse`、`eventNotificationClick`、`eventNavHistory`。

**两条主进程硬安全边界（`desktop-ipc.ts`）**：
1. **`assertTrustedMainRendererSender()` 全通道帧级校验**：每一条 `ipcMain.handle` 入口都会同步校验 **`event.sender === mainWindow.webContents`** 且 **`event.senderFrame === event.sender.mainFrame`**。即便页面中存在沙箱子 `<iframe>`（如内嵌可视化图表）或同窗挂载的第三方网页 `WebContentsView`，任何非主窗口顶层主帧发起的 IPC 调用都会被无条件拒绝。
2. **`readSafeLocalTextFile` 与 `OpenIn` 路径净化**：本地文本读取对原始入参与 `fs.promises.realpath` 解析后的真实路径做双向黑名单拦截（阻断 `.env*`、`.ssh`、`*.pem`、`*.key`、`ello.db*`、`api.token`、`connector.key`、`server_identity.json`、`$ELLO_HOME/run/` 与系统钥匙串目录）；`openIn` 严格限制枚举目标并使用 `execFile` 直调参数数组，严禁拼装 Shell 命令串。

---

## 4. `DesktopTokenStore` 与 `DesktopApiProxy` 零 Base64 二进制直传

### 4.1 本机 6 元组 stat 缓存与远端分 `profileId` 钥匙串加密（`token-store.ts`）

1. **本机 `$ELLO_HOME/api.token`**：主进程防符号链接打开读取（`MAX_TOKEN_BYTES = 4096`，POSIX 下使用 `O_RDONLY | O_NOFOLLOW | O_NONBLOCK` 并核验 `fstat`），内存缓存以 **`(mtimeMs, ctimeMs, size, mode, uid, gid)` 六元组**做新鲜度校验——日常高频代理请求零磁盘重复读取，而一旦 `ello-server` 重置或轮换了令牌文件，六元组失配立即自动重读刷新。
2. **远端配对主机 Token**：先经 `validateProfileId` 严格校验主机书签 ID（仅允许 `/^[A-Za-z0-9_-]{1,96}$/` 并拦截 Windows 保留设备名），再调用操作系统原生钥匙串 **`safeStorage.encryptString`** 加密后以 `0600` 权限原子写入 `<userData>/profile-tokens/<profileId>.enc`，按主机物理隔离存储杜绝跨主机串用；若运行环境 `safeStorage.isEncryptionAvailable()` 为 `false`，严格 Fail-Closed 报错拒绝明文落盘（本地开发脚本 `scripts/dev.mjs` 默认传入 `--use-mock-keychain` 避免未签名开发包反复弹系统授权框，可通过 `ELLO_DESKTOP_USE_SYSTEM_KEYCHAIN=1` 切回真实系统钥匙串测试）。

### 4.2 `DesktopApiProxy` + `bridge.ts` 零 Base64 `Uint8Array` 直传（`api-proxy.ts`）

打包态 Electron 主窗口加载自 `file://.../app/dist/index.html`，若由渲染进程直接 `fetch('http://127.0.0.1:18421/v1/...')`，不仅受浏览器 CORS 与混合内容策略掣肘，还不得不把高权限 `api.token` 暴露给渲染层内存。因此桌面端一切 HTTP 与 SSE 请求均经 `DesktopApiProxy` 在主进程内代发：
- **目标与头部净化**：仅放行 `GET/POST/PUT/PATCH/DELETE/HEAD` 与规范路径（拒绝 `..`、反斜杠、控制字符与 URL 用户信息走私）；远端目标仅允许 `https://` 或受信任的局域网私网与加密组网隧道网段（拒绝公网明文 `http://`）；自动剥离渲染层传入的 `authorization`/`cookie`/`host` 头并由主进程注入真实 Bearer Token；单次响应上限 `MAX_RESPONSE_BYTES = 32 MiB`，超时 `30s`（上限 `120s`）。
- **零 Base64 `Uint8Array` 二进制直传**：如果将数十兆的响应体或高频 SSE 文本块先编码成 Base64 字符串跨 IPC 传递、再在渲染层 `atob` 解码，会产生约 33% 的体积膨胀与剧烈的 V8 短命字符串 GC 停顿。`api-proxy.ts` 将 HTTP 响应体（`bodyBytes: new Uint8Array(rawBuffer)`）与 SSE 流分片直接包装为纯 **`Uint8Array`**，利用 Electron IPC 底层的 V8 Structured Clone 传至渲染进程；渲染层 `app/src/lib/desktop/bridge.ts` 使用跨 Realm 安全的 `ArrayBuffer.isView` 直接零拷贝解码消费，并对 `proxySseStart` 异步返回 `streamId` 前抢先抵达的事件帧维护有界预缓冲队列，确保首帧零丢失、流关闭零内存残留。

---

## 5. `WebContentsView` 网页预览板：6-LRU、DIP 取整缩放、冻结帧、本地围栏与 CDP 租约

核心源码：`window-manager.ts`、`webcontents-pool.ts`、`cdp-proxy.ts`、`host-bridge-client.ts`、`host-bridge-cdp-session.ts`、`host-bridge-browser-exec.ts`、`visual-frame-guard.ts`。

架构定位上，桌面端分屏内置的网页预览板专注于**研发同屏实时预览（本地前端开发服与受控静态 `.html` 原型）、元素圈选批注、人工接力登录（`control_epoch`）与轻量同屏受控交互**；而跨站点重型通用网页自动化与宿主机原生 GUI 操控则交由独立外部技能（`ego-browser` / `cua-driver`）承担，不在桌面主进程内堆砌重型浏览器自动化框架。

### 5.1 预热池、6-LRU 保活与 `scaleCssBoundsToDip` 四边取整缩放

1. **隔离分区预热池与 6-LRU 保活**：`WebContentsViewPool` 按 Profile 映射独立持久化分区（默认 `persist:ello-profile-default`），维持最多 `DEFAULT_MAX_IDLE_VIEWS = 2` 个空闲预热视图（归池时在 `5,000ms` 预算内重置至空文档）；`WindowManager` 在多会话切换时按 `lastAccessedSeq` 后台保活最多 **`MAX_HIDDEN_KEEP_ALIVE_TABS = 6`** 个隐藏 `WebContentsView`，超出上限自动回收最久未访问的非可见标签。
2. **`scaleCssBoundsToDip` 四边对齐取整**：当用户使用 `⌘=` / `⌘-` / `⌘0` 调整界面字号缩放倍率（`zoomFactor`）时，渲染层上报的是 CSS 逻辑像素矩形，而 Electron `view.setBounds()` 需要主窗口 DIP 坐标。若分别对 `x` 和 `width` 独立 `Math.round(w * z)`，在 `1.14x` 等非整数倍率下会在 `1px` 分屏分割线旁产生 `1px` 露底白缝或重叠。`scaleCssBoundsToDip(cssBounds, zoomFactor)` 采用**四边坐标独立取整再相减**（`x = round(rawX * z)`、`right = round((rawX + width) * z)`、`width = right - x`，`y`/`bottom` 同理），并在调用 `setRendererZoomFactor` 时利用缓存的 `cssBounds` 即刻重排全部可见视图；当标签不可见或宽高 `<= 0` 时立即从 `contentView` 摘除。

### 5.2 `250ms` 硬预算 JPEG 85 冻结帧避让全链路

Electron `WebContentsView` 是挂载在操作系统原生窗口合成层的子视图，层级永远压在主窗口 HTML DOM 之上。当推开式侧栏悬停展开、全局一叠 `LiveDeckOverlay` 弹出、`⌘K` 打开、下拉菜单展开或用户拖拽分屏分隔条时，若直接摘除原生视图会露出空白底槽闪烁，若不摘除则会把 DOM 浮层挡在底下甚至吞掉拖拽指针事件。

```mermaid
sequenceDiagram
  autonumber
  participant Overlay as "侧栏动画 / 一叠 / 弹窗 / 菜单 / 分屏拖拽"
  participant Count as "overlays.nativeBrowserOccludedCount"
  participant Tab as "BrowserTab (渲染进程)"
  participant IPC as "WindowManager.captureTabFreezeFrame"

  Overlay->>Count: "useNativeBrowserOcclusion(true) 计数 0 -> 1"
  Count-->>Tab: "触发遮挡过渡，启动 280ms 渲染侧兜底定时器"
  Tab->>IPC: "invoke('ello:desktop:browser:capture-freeze-frame', browserTabId)"
  IPC->>IPC: "250ms 硬预算直调 wc.capturePage() (优先 JPEG 85，不等加载、不回退 CDP)"
  IPC-->>Tab: "返回静态帧 dataUrl (超时或空帧安全返回 null)"
  Tab->>Tab: "绘入 DOM 占位 <img> 并等待一帧 requestAnimationFrame 合成"
  Tab->>IPC: "setBrowserTabBounds({ visible: false }) -> removeChildView"
  Overlay->>Count: "浮层关闭或拖拽结束，计数归 0"
  Count-->>Tab: "清空静态占位图，addChildView + setBounds 贴回实时原生视口"
```

### 5.3 `allowedLocalRoot` 双层 `webRequest` 本地 `.html` 围栏

为支持在分屏中安全预览工作区生成的静态 `.html` 报告或原型图，同时彻底阻断恶意本地 HTML 利用同源 `file://` 特权偷读用户私钥（如 `~/.ssh/id_ed25519` 或 `~/.ello/api.token`），`WindowManager` 在隔离分区的 `session.webRequest.onBeforeRequest` 上挂载了不可绕过的双层门禁：
1. **第一层：无条件封禁 `file://` 的脚本异步读取**：凡 `url` 为 `file://` 且 `resourceType === 'xhr'`（涵盖页面 JS 发起的 `fetch('file:///...')` 与 `XMLHttpRequest`）一律返回 `{ cancel: true }`，切断脚本探测本地文件系统的通道；
2. **第二层：全资源 `realpathSync.native` 物理根目录围栏**：对所有 `file://` 主文档与图片/样式/脚本子资源解析消除软链接与 Windows NTFS Junction 后的真实物理路径，必须严格落在该标签显式授权的 `allowedLocalRoot`（如已绑定的项目目录或 `$ELLO_HOME/worktrees/<project>/<wt>/`）内部，且一旦命中敏感目录或文件名（`$ELLO_HOME` 控制面根、`~/.ssh`、`~/.aws`、`~/.gnupg`、`~/.kube`、`.env*`、`*.pem`、`*.key`、`api.token`）立即硬性拦截。

### 5.4 `ElectronDebuggerLease` CDP `1.3` 引用计数租约

Chromium 限制同一个 `WebContents` 在同一时刻只能建立一条 `webContents.debugger.attach('1.3')` 会话；若多处逻辑各自直接 `attach/detach`，会互相踢断报错。`src/cdp-proxy.ts` 中的 **`ElectronDebuggerLease`** 实现了按 `consumerId` 引用计数的共享调试器租约（首个租户触发 `attach('1.3')`，多租户共享 `sendCommand` 与 `onEvent` 广播，最后一个租户 `release` 时自动 `detach`，用户在外部关闭 DevTools 触发被动 `detach` 时自动清理租约状态），统一支撑三类消费者：
1. **`HostBridgeClient` 同屏受控联动**（`host-bridge-client.ts` + `host-bridge-cdp-session.ts` + `host-bridge-browser-exec.ts`）：桌面端连上本机 `ello-server` 后持 `host_bridge` 短票据连接 `WS /v1/hosts/bridge`，直接借用 `ElectronDebuggerLease` 在当前同屏 `BrowserTab` 上执行 `browser.snapshot`（无障碍树快照）与 `browser.action` 交互，并向界面推送 `browser.agent_cursor` 虚拟光标与 `browser.handoff_required` 人工接力横幅；
2. **本机回环 `CdpWsProxy`**：绑定 `127.0.0.1:0` 动态端口，强制校验 256-bit 随机令牌与 `Host`/`Origin` 头（单帧上限 16 MiB）；
3. **后台 Space / 锁屏截图降级**：当常规 `wc.capturePage()` 因系统锁屏或窗口处于非活跃桌面空间返回空帧时，临时申请 CDP 租约调用 `Page.captureScreenshot` 完成截图并立即释放租约。

---

## 6. 关键工程取舍

| 决策维度 | 当前工程方案 | 常见备选路线 | 取舍理由与收益代价 |
| :--- | :--- | :--- | :--- |
| **网页预览容器选型** | **主进程原生 `WebContentsView` + 6-LRU 池 + `250ms` JPEG 85 冻结帧避让** | 渲染层 `<webview>` 标签或普通 `<iframe>` | 需自建 DIP 四边取整坐标同步与 DOM 浮层弹出时的冻结帧遮挡过渡；但彻底规避了 `<iframe>` 被目标站 `X-Frame-Options` 拒绝加载的问题，也避免了已废弃 `<webview>` 标签的进程通信性能瓶颈与沙箱缺陷 |
| **桌面 API 访问路径** | **主进程 `DesktopApiProxy` 注入凭据 + `Uint8Array` 零 Base64 Structured Clone 直传** | 将 `api.token` 传给渲染进程直接 `fetch` 本机 HTTP 端口，或用 Base64 字符串跨 IPC 转发 | 增加一层主进程受控代理转发；换来 `api.token` 与远端主机令牌永不进入渲染器 V8 堆内存、`file://` 生产包零 CORS 阻碍，且大体积二进制/流式分片无 Base64 编解码 CPU 与内存膨胀 |
| **Preload 构建形态** | **`finalize-preload.mjs` 内联 `@ello/desktop-contract` 产出零外链 `preload-entry.cjs` + 全通道 `senderFrame === mainFrame`** | 关闭 `sandbox: true` 以允许 Preload 直接 `require` 外部 workspace 包 | 构建脚本多一步单文件内联收敛检查；换来主窗口开启完整 Chromium OS 级渲染沙箱，配合帧级发送方校验阻断一切子帧越权调用 |
| **托管守护进程停机** | **`before-quit` 先于 `ensureStarted()` 注册 + `6,500ms` 排空预算（外部复用实例不误杀）** | 窗口关闭直接 `SIGKILL` 子进程，或不区分外部/托管实例统一强杀 | 托管模式退出时最多等待数秒优雅排空；换来启动竞态期零孤儿进程泄漏，且正常退出时 SQLite WAL checkpoint 与 `run/server.json` 清理 100% 完整 |
