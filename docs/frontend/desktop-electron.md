# Electron 40 桌面端主进程与原生浏览器实现

本文档详述 `@ello/desktop-electron` 主进程的服务发现与守护进程托管自启、macOS `44px` 无框窗口红绿灯校准、`sandbox: true` 双 Preload IPC 安全桥、凭据隔离与 API 代理、原生 `WebContentsView` 6-LRU 视口池、**`browserCaptureFreezeFrame` 冻结帧捕获与遮挡恢复全链路**、受管本地 HTML 安全预览、本机 `HostBridgeClient` 同屏联动以及 `./scripts/run-electron-smoke.sh` 自动化冒烟。
- **源码目录**：`client/packages/desktop-electron/src/`、`client/packages/desktop-contract/src/`、`client/packages/app/src/lib/desktop/`
- **关联文档**：[前端与桌面端架构总览](client-architecture.md) · [启动、连接与多机节点规范](../product/01-startup-connection-and-multihost.md) · [内置浏览器与人工接力规范](../product/09-builtin-browser-and-handoff.md) · [未读、免打扰与桌面通知规范](../product/03-unread-dnd-and-notifications.md)

---

## 1. 服务发现、守护进程托管启动与无框窗口校准

### 1.1 内置 Go 二进制四级寻址（`runtime-binaries.ts`）

Electron `extraResources` 严格**仅随包分发 `ello-server` 与 `ello`**（跨主机执行节点 `ello-node` 独立部署）。`resolveRuntimeBinary(name)` 按固定优先级定位可执行文件（Windows 自动处理 `.exe` 与 `win32-x64 ↔ windows-amd64` 映射）：

1. **显式环境变量**：`ELLO_SERVER_BIN` / `ELLO_GO_SERVER_BIN`（控制面），`ELLO_CLI_BIN` / `ELLO_BIN`（CLI）；
2. **安装包资源目录**：`<process.resourcesPath>/bin/<platform>-<arch>/`（macOS 支持 `darwin-universal` 回退）→ `<process.resourcesPath>/bin/`；
3. **开发期暂存目录**：`bash server/script/build.sh --stage-electron` 写入的 `<packageRoot>/resources/bin/<platform>-<arch>/`；
4. **仓库构建产物目录**：`make build` 产出的 `<repoRoot>/dist/bin/<goos>-<goarch>/`。

### 1.2 本机控制面发现与自动托管拉起

主进程在打包态与开发态统一以 **`~/.ello`**（可经 `ELLO_HOME` 覆盖）为默认数据目录、以 **`18421`** 为默认端口：

1. **探测存活实例**：安全读取 `$ELLO_HOME/run/server.json`（`{ url, pid, started_at }`），校验非符号链接、`pid` 存活且 `GET <url>/healthz` 返回健康状态；命中则直接复用（非 `18421` 动态端口同样自动发现）。
2. **自动托管拉起**：无存活实例时，合并用户登录 Shell 环境变量（确保 `claude` / `codex` / `agy` / `git` / `PATH` 可见），拉起内置 `ello-server serve --data-dir <ELLO_HOME> --addr 127.0.0.1:18421`，等待就绪文件与 `run/server.json` 原子落盘后加载主窗口。
3. **单实例与退出保护**：默认启用 `app.requestSingleInstanceLock()`；macOS 点击关闭钮默认隐藏至后台，`QuitHoldGuard` 在开启 `quit_hold` 时要求二次确认 `⌘Q` 防止误杀；主进程退出时无条件释放 `KeepAwakeController`（`powerSaveBlocker`）电源锁。

### 1.3 无框窗口几何与 macOS `44px` 红绿灯精确校准（`electron-types.ts` & `window-manager.ts`）

- **默认与最小尺寸**：主窗口默认 `1200×800`，最小尺寸锁定 `720×480`；创建前从用户缓存同步 `window-theme.json`（匹配 `backgroundColor` 与 `nativeTheme.themeSource`）防止冷启动闪白。
- **macOS `44px` 红绿灯校准**：`buildMainBrowserWindowOptions()` 在 `platform === 'darwin'` 时启用 `titleBarStyle: 'hiddenInset'` 并设置 **`MAC_TRAFFIC_LIGHT_POSITION = { x: 12, y: 14 }`**（非 macOS 平台不设置这两项）：
  - **垂直居中不变量**：AppKit 交通灯按钮帧高 `16px`（内含 `12px` 视觉圆点），`16 + 2 × 14 = 44px` 严格匹配全站 `44px` 顶栏高度（`MAC_TOPBAR_HEIGHT_PX = 44`），视觉圆点落位于 `y: 16..28px`，中轴精准对齐 `y = 22px`；
  - **水平安全留白**：三颗红绿灯视觉集群占 `x: 12..64px`（宽 `52px`），在 `72px` 收起态侧栏（`MAC_COLLAPSED_SIDEBAR_WIDTH_PX = 72`）内右侧保留 `8px` 净留白，零碰撞；当窗口进入 macOS 全屏或运行于 Windows/Linux 时，前端 `useMacTrafficLightInset` 自动回收安全带留白。

```mermaid
flowchart LR
  subgraph Renderer["渲染进程（@ello/app · sandbox: true）"]
    AppUI["React 19 UI / BrowserTab / LiveAppSidebar"]
    BridgeAdapter["lib/desktop/"]
    AppUI --> BridgeAdapter
  end

  subgraph Main["Electron 40 主进程（@ello/desktop-electron）"]
    Preload["preload-entry.cjs（contextBridge -> window.elloDesktop）"]
    Ipc["desktop-ipc.ts（IPC 路由 / OpenIn / KeepAwake / QuitHold / Badge & Notify）"]
    Daemon["runtime-binaries + managed-server（server.json 发现与自启）"]
    Token["token-store.ts（防 TOCTOU api.token + safeStorage）"]
    Proxy["api-proxy.ts（HTTP / SSE 白名单无 CORS 代理）"]
    WinMgr["window-manager.ts + webcontents-pool.ts（6-LRU 池 + 冻结帧 + file:// 围栏）"]
    Cdp["cdp-proxy.ts（127.0.0.1:0 + 256-bit 令牌）"]
    HostClient["host-bridge-client.ts（JSON-RPC 2.0 同屏驱动）"]

    Preload <--> Ipc
    Ipc --> Token
    Ipc --> Proxy
    Ipc --> WinMgr
    WinMgr --> Cdp
    HostClient --> WinMgr
    HostClient --> Cdp
  end

  subgraph NativeViews["原生浏览器视口池（WebContentsView）"]
    View["persist:ello-profile-{id}（默认 default）"]
    Inspect["inspect-script.ts（Closed Shadow DOM + 随机 Nonce）"]
    View --- Inspect
  end

  subgraph Server["Go 控制面（ello-server · :18421）"]
    HttpSse["REST /v1/* + Global & Session SSE"]
    PtyWs["WS /v1/terminals/:tid/ws"]
    BridgeWs["WS /v1/hosts/bridge"]
  end

  BridgeAdapter <--> Preload
  Daemon -->|"复用或自动拉起"| Server
  Proxy -->|"注入 Bearer 转发"| HttpSse
  AppUI -->|"30s 短票据"| PtyWs
  WinMgr <-->|"addChildView / setBounds / capturePage"| NativeViews
  HostClient <-->|"本机优先同屏联动"| BridgeWs
```

---

## 2. 双 Preload 沙箱桥与 IPC 安全边界

渲染进程强制开启 `sandbox: true`、`contextIsolation: true`、`nodeIntegration: false`。桌面桥采用**共享契约 + 双入口**结构：

| 模块文件 | 职责与构建产物 |
| :--- | :--- |
| `packages/desktop-contract/src/contract.ts` | 唯一 IPC 请求/事件通道映射表（`DesktopInvokeMap` / `DesktopEventMap`）与 `ElloDesktopBridge` 接口，明确不包含任何明文 Token 读取通道 |
| `packages/desktop-electron/src/preload.ts` | 纯依赖注入工厂函数，无 Electron 全局耦合，供 Vitest 直接注入假 `ipcRenderer` 单测 |
| `packages/desktop-electron/src/preload-entry.ts` | 零外部相对导入的自包含入口，经 `tsconfig.preload.json` 与 `packages/desktop-electron/scripts/finalize-preload.mjs` 编译为单文件 `dist/preload-entry.cjs`，仅通过 `contextBridge.exposeInMainWorld('elloDesktop', ...)` 暴露白名单方法 |

**安全铁律**：
- 任何 IPC 通道增删改（如 `browserCaptureFreezeFrame`）必须在同一提交内同步更新 `@ello/desktop-contract`、`desktop-ipc.ts`、`preload.ts`、`preload-entry.ts` 与 `app/src/lib/desktop/`；
- `OpenIn` 外部打开能力仅接受枚举目标（`finder` / `vscode` / `terminal` / `custom`），主进程校验绝对路径、拒绝 `..` 与控制字符，一律经 `execFile` 直接执行，禁止 Shell 拼接。

---

## 3. 凭据安全存储与本地无 CORS 受控代理

1. **`DesktopTokenStore`（`token-store.ts`）**：
   - **本机 `api.token` 防竞争读取**：校验 `$ELLO_HOME` 与文件非符号链接，POSIX 下以 `O_RDONLY | O_NOFOLLOW | O_NONBLOCK` 打开并通过 `fstatSync` 核对 `dev` / `ino`，阻断 TOCTOU 符号链接替换；
   - **远端主机凭据钥匙串加密**：按主机书签 ID（经 `validateProfileId` 过滤路径字符与 Windows 保留设备名）隔离存储，经系统钥匙串 `safeStorage.encryptString` 加密后以 `0600` 原子落盘。
2. **`DesktopApiProxy`（`api-proxy.ts`）**：
   - 校验 HTTP 方法白名单与 `/v1/*` 规范路径（阻断 `..`、反斜杠、`@` 用户信息走私与控制字符）；
   - 远端仅放行 `https://` 或受信任的 Tailscale（`100.64.0.0/10`、`*.ts.net`）/ 私网地址，拒绝公网明文 `http://`；
   - 剥离渲染层伪造的 `Authorization` 头，由主进程按目标书签注入真实 Bearer Token，支持 `32 MB` 单次响应上限与流式分块 SSE 转发，打包态 `file://` 页面经该代理访问本机 `ello-server` 零 CORS 阻碍。

---

## 4. 原生 `WebContentsView` 6-LRU 视口池、`file://` 围栏与冻结帧遮挡全链路

### 4.1 6-LRU 视口保活池与双路径截图

- **Profile 隔离**：每个浏览器 Profile 映射到独立 Chromium 持久化分区 `persist:ello-profile-<profileId>`（默认 `default`）。
- **6-LRU 跨空间后台保活（`MAX_HIDDEN_KEEP_ALIVE_TABS = 6`）**：用户在多会话/多 Bot 间切换时，按 `lastAccessedSeq` 保留最近访问的最多 **6 个**隐藏 `WebContentsView` 实例免重载；超出上限时自动解绑、清空并归还 `WebContentsViewPool` 预热池。
- **内嵌可视化沙箱守卫（`visual-frame-guard.ts`）**：拦截 `ello-visual:*` 沙箱 iframe 的越权顶层跳转与弹窗派生。
- **业务截图双路径**：常规截图走 `webContents.capturePage(rect)`；macOS 锁屏或后台 Space 导致合成器不可用时，临时租用 `ElectronDebuggerLease` 回退至 CDP `Page.captureScreenshot`。

### 4.2 受管 Worktree 本地 `file://` HTML 安全围栏

`window-manager.ts` 对主文档导航与子资源加载执行双向围栏校验：

| 访问目标类别 | 判定策略 | 安全校验细则 |
| :--- | :--- | :--- |
| **`http://` 与 `https://`** | 放行 | 经 URL 解析校验合法协议与主机格式 |
| **已授权项目目录与 `~/.ello/worktrees/<project>/<wt>/` 受管工作树** | **受控放行** | 经 `realpathSync` 消除全部软链/NTFS Junction 后严格位于授权根目录之内 |
| **`~/.ello` 根与控制面敏感区**（`api.token`、`ello.db`、`run/`、`secrets/`、`bots/`） | **硬性拒绝** | 落入 `$ELLO_HOME` 非 `worktrees/` 子目录的路径一律拦截 |
| **系统与用户凭据目录 / 敏感文件名** | **硬性拒绝** | 拦截 `/`、`C:\`、用户主目录根、`/etc`、`~/.ssh`、`~/.aws`、`~/.gnupg`、`~/.kube`，以及 `.env*`、`*.pem`、`*.key`、`id_ed25519`、`*secret*`、`*credential*` |

### 4.3 `browserCaptureFreezeFrame` 冻结帧捕获与遮挡恢复全链路

Electron 原生 `WebContentsView` 位于操作系统窗口合成层顶层。当推开式侧栏展开/悬停、全局唯一一叠（`LiveDeckOverlay`）、`⌘K` 命令面板、左下角额度/主机浮层、Radix 下拉菜单或分屏拖拽手柄激活时，直接隐藏原生视图会暴露空白底槽造成闪黑。为此，Ello 打通了全链路静态冻结帧过渡：

```mermaid
sequenceDiagram
  participant Trigger as "遮挡触发源（侧栏悬停/动画 · 一叠 · 弹窗 · 菜单 · 拖拽）"
  participant Guard as "overlays.nativeBrowserOccludedCount + MutationObserver"
  participant Tab as "BrowserTab (渲染进程)"
  participant Bridge as "preload-entry.cjs -> desktop-ipc.ts"
  participant WM as "WindowManager.captureTabFreezeFrame"
  participant Stage as "BrowserViewportStage (静态 img 槽)"

  Trigger->>Guard: "pushNativeBrowserOcclusion() 或 DOM 出现可见 dialog/menu/popper"
  Guard-->>Tab: "nativeViewVisible 由 true 转为 false（occludedWhileStageShown = true）"
  Tab->>Tab: "递增 freezeSeqRef，置 freezeCaptureInFlightRef = true，设 280ms 兜底定时器"
  Tab->>Bridge: "invoke('ello:desktop:browser:capture-freeze-frame', browserTabId)"
  Bridge->>WM: "captureTabFreezeFrame(browserTabId, { timeoutMs: 250 })"
  WM->>WM: "瞬时调用 wc.capturePage()（250ms 预算，优先 JPEG 85 / 回退 PNG；空帧或超时返回 null）"
  WM-->>Tab: "{ dataUrl, width, height } 或 null"
  Tab->>Stage: "写入 freezeFrameDataUrl，在 DOM 槽绘出静态画面"
  Tab->>Tab: "等待一帧 requestAnimationFrame 确保静态图已合成"
  Tab->>WM: "setBrowserTabBounds({ visible: false }) -> removeChildView(view)"
  Note over Trigger,Stage: 原生视图平滑离场，DOM 浮层叠绘于静态冻结帧之上，零穿模、零闪黑、拖拽指针零丢失

  Trigger->>Guard: "关闭浮层 / 侧栏动画结束 / 松开拖拽手柄"
  Guard-->>Tab: "遮挡归零，nativeViewVisible 恢复 true"
  Tab->>Tab: "递增 freezeSeqRef 取消任何在途捕帧，清空 freezeFrameDataUrl"
  Tab->>WM: "scheduleSettle -> addChildView + setBounds 精准贴回实时视口"
```

**防闪烁与竞态不变量**：
1. **瞬时预算与安全降级**：主进程 `captureTabFreezeFrame` 绝不等待 `did-finish-load` 或触发 CDP 回退，默认 `DEFAULT_FREEZE_FRAME_CAPTURE_TIMEOUT_MS = 250ms`、JPEG 质量 `FREEZE_FRAME_JPEG_QUALITY = 85`；标签已关闭、进程崩溃、空帧或超时均安全返回 `null`，绝不阻断交互。
2. **渲染侧代际与重叠保护**：同一轮遮挡内若 `overlayOpen` 与 `nativeBrowserOccludedCount` 先后变化，已在途或已落帧的捕获保持完整不被二次副作用误清；`280ms` 渲染侧兜底超时确保即使 `rAF` 暂停也会强制隐藏原生视图，避免遮挡 DOM 浮层；切换子标签或卸载组件时立即递增 `freezeSeqRef` 并清空状态，杜绝跨页残影。
3. **无交集豁免**：纯悬停 Tooltip 与显式声明 `data-ello-allow-native-browser="true"` 的左侧无交集批注浮窗不触发遮挡避让。

---

## 5. 本机 `HostBridgeClient` 同屏自动化、系统通知与 `run-electron-smoke.sh`

### 5.1 本机同屏联动与人工接力

- 桌面端连上本机控制面后自动激活 `HostBridgeClient`（`WS /v1/hosts/bridge`）与本机回环 `CdpWsProxy`（`127.0.0.1:0` + 256-bit 随机令牌 + `Host`/`Origin` 校验，单帧上限 16 MB）。
- Bot 调用 `ello browser open|snapshot|action|batch` 时，在线桌面端优先同屏驱动当前 `BrowserTab` 渲染 `browser.agent_cursor` 虚拟光标并执行快照/交互；离线时控制面自动回退至后台无头浏览器池。
- 人工批注元素通过 `inspect-script.ts` 封装在 Closed Shadow DOM 内并以随机 Nonce 验签回传；遇到登录/MFA 触发 `browser.handoff_required` 后，用户在 `BrowserTab` 完成操作并携带 `expected_control_epoch` 归还控制权。

### 5.2 Dock 角标与原生桌面通知路由

- `Root.tsx` 汇总「未静音的未读会话数」与有效 `Needs you` 标志（遵循免打扰与 P0 穿透策略），经 `desktopSetUnreadBadge` 同步 macOS Dock 角标与窗口状态。
- 后台系统通知标题标明发送方 Bot 纯名与事件类型、正文展示真实摘要；点击通知后主进程唤起并置顶主窗口，经 `DesktopNotificationClickEvent` 精准导航至目标会话或打开全局唯一 `LiveDeckOverlay` 定位对应工作项。

### 5.3 打包态自动化冒烟（`./scripts/run-electron-smoke.sh`）

`./scripts/run-electron-smoke.sh` 执行端到端 L3 桌面冒烟（`client/packages/app/e2e/live/electron-smoke.spec.ts`）：
1. 编译真实 Go `ello-server` 与 `@ello/desktop-electron` / `@ello/app` 生产构建产物（直接通过 `file://.../app/dist/index.html` 加载，零 Vite 开发服）；
2. 在隔离临时 `ELLO_HOME` 与非 `18421` 动态端口启动 `ello-server`，并启用 `ELLO_DESKTOP_DISABLE_SINGLE_INSTANCE=1` 与独立 `user-data-dir`；
3. 端到端验证：零白屏与零 `ERR_FILE_NOT_FOUND`、Preload 沙箱单文件正常挂载、非 `18421` 端口经 `run/server.json` 自动发现、`DesktopApiProxy` 无 CORS 代理请求与零明文 Token 泄漏、`webFrame` 缩放生效、`WebContentsView` 本地 HTML 围栏放行与敏感目录拒绝，退出时 `trap` 按精确 PID 清场零残留。

---

## 6. `electron-builder` 安装包构建、`ello://` 深链协议与轻量更新检测

### 6.1 安装包构建与无悬空链接组装（`electron-builder.yml` & `scripts/stage-electron-app.mjs`）

- **应用标识与品牌图标**：`appId: ai.ello.desktop`、`productName: Ello`，品牌图标资产位于 `packages/desktop-electron/build/{icon.png,icon.icns,icon.ico}`（可由 `pnpm --filter @ello/desktop-electron generate:icons` 确定性生成）。
- **零悬空符号链接组装**：`scripts/stage-electron-app.mjs` 在执行 `electron-builder` 前将 `dist/`（主进程与单文件 `preload-entry.cjs`）、`../app/dist`（映射至 `renderer/`）以及 `../desktop-contract/dist` 解引用复制至临时 `.pack-stage/` 目录，`entry.ts`（`resolveDesktopEntryTarget`）在 `app.isPackaged` 模式下优先加载 `app.asar/renderer/index.html`，若静态资源缺失则直接报错终止，绝不回退至 `127.0.0.1:5173`。
- **`extraResources` 双二进制与签名钩子（`scripts/after-pack.cjs` & `scripts/run-builder.mjs`）**：
  - 严格仅将 `resources/bin/<platform>-<arch>/{ello-server,ello}`（Windows 带 `.exe`）打入安装包 `Resources/bin/<platform>-<arch>/`，并在 `afterPack` 阶段强校验 Unix `0755` 权限与零 `ello-node` 混入；
  - macOS 输出 `.dmg` + `.zip`（默认 `arm64`，支持追加 `--x64`）：未配置 `CSC_LINK` 时自动关闭本地随机证书搜索并执行 `codesign --force --deep -s -` 补齐 Apple Silicon ad-hoc 签名；配置 `CSC_LINK` 与 `APPLE_API_KEY`（含 `APPLE_API_KEY_ID` / `APPLE_API_ISSUER`）时自动启用 Developer ID 签名与 Apple 公证；
  - Windows 输出用户态自选目录 NSIS 安装器 `Ello-Setup-<ver>-x64.exe` 与免安装便携包 `Ello-<ver>-x64-portable.zip`（配置 `WIN_CSC_LINK` 时自动签名）。
- **常用打包脚本**：`pack:dir`（未压缩目录包）、`pack:mac`（macOS `.dmg` + `.zip`）、`pack:win`（Windows NSIS + 便携 `.zip`），完整发行链路见 [跨平台双二进制打包与持续发行指南](../operations/packaging-and-release.md)。

### 6.2 `ello://` 自定义协议深链（`protocol-url.ts` & `main.ts`）

- `electron-builder.yml` 注册 `ello://` 系统协议，主进程通过 `app.setAsDefaultProtocolClient('ello')` 兼容打包态与开发态协议绑定；
- 统一监听冷启动 `process.argv`、macOS `open-url` 与 Windows/Linux `second-instance` 参数，经 `sanitizeElloProtocolUrl` 严格校验 `ello://` scheme、拒绝控制字符/空白符/反斜杠/userinfo 后排入有界队列；
- 渲染层挂载后经 `consumePendingDeepLinks` + `onDeepLink` IPC 消费深链并路由至配对弹窗（`ello://pair`）、目标会话（`ello://sessions/<id>`）、目标 Bot（`ello://bots/<id>`）或设置分区（`ello://settings/<tab>`）。

### 6.3 无证书友好的轻量更新检测（`update-checker.ts`）

- 主进程 `DesktopUpdateChecker` 在窗口启动后延迟 5 秒非阻塞查询一次 GitHub Releases API（设置 `ELLO_DISABLE_UPDATE_CHECK=1` 或在测试环境中自动禁用），校验 `releaseUrl` 严格指向 `https://github.com/...` 并缓存只读状态 `{ currentVersion, latestVersion, updateAvailable, releaseUrl, checkedAt }`；
- 渲染层在「设置 -> 通用 -> 关于」分区通过 `desktopGetUpdateStatus` 低调展示当前版本与可用更新下载外链，无干扰弹窗，也不在无证书 macOS 上触发 `Squirrel.Mac` 签名报错；`electron-builder.yml` 已预置 `publish: github` 配置槽位供后续正式签名证书无缝切换增量自动更新。
