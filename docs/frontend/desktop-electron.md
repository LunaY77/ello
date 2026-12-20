# Electron 40 桌面端主进程与原生浏览器实现

本文档详述 `@ello/desktop-electron` 主进程的服务发现与守护进程自启机制、`sandbox: true` 双 Preload IPC 安全桥、凭据隔离与 API 代理、原生 `WebContentsView` 6-LRU 视口池、受管本地 HTML 安全预览、本机 `HostBridgeClient` 同屏联动以及 Dock 角标与系统通知路由。
- **源码目录**：`client/packages/desktop-electron/src/`、`client/packages/desktop-contract/src/`、`client/packages/app/src/lib/desktop/`
- **关联文档**：[前端与桌面端架构总览](client-architecture.md) · [启动、连接与多机节点规范](../product/01-startup-connection-and-multihost.md) · [内置浏览器与人工接力规范](../product/09-builtin-browser-and-handoff.md) · [未读、免打扰与桌面通知规范](../product/03-unread-dnd-and-notifications.md)

---

## 1. 服务发现、守护进程托管启动与生命周期

为保证新用户双击桌面应用即可零配置进入工作台，同时避免重复拉起控制面或退出窗口时误杀后台长跑任务，Electron 主进程实现了基于 `$ELLO_HOME/run/server.json` 的探测与托管机制。

### 1.1 内置 Go 二进制打包与四级寻址（`runtime-binaries.ts`）

Electron `extraResources` 严格**仅随包分发 `ello-server` 与 `ello`**（跨主机执行节点 `ello-node` 独立部署，绝不混入桌面安装包）。`resolveRuntimeBinary(name)` 按固定优先级定位可执行文件（Windows 自动处理 `.exe` 与 `win32-x64 ↔ windows-amd64` 映射）：

1. **显式环境变量**：`ELLO_SERVER_BIN` / `ELLO_GO_SERVER_BIN`（控制面），`ELLO_CLI_BIN` / `ELLO_BIN`（CLI）；
2. **安装包资源目录**：`<process.resourcesPath>/bin/<platform>-<arch>/`（macOS 支持 `darwin-universal` 回退）→ `<process.resourcesPath>/bin/`；
3. **开发期暂存目录**：`bash server/script/build.sh --stage-electron` 写入的 `<packageRoot>/resources/bin/<platform>-<arch>/`；
4. **仓库构建产物目录**：`make build` 产出的 `<repoRoot>/dist/bin/<goos>-<goarch>/`。

### 1.2 本机控制面发现与自动拉起流程

主进程在打包态与开发态统一以 **`~/.ello`**（可经 `ELLO_HOME` 覆盖）为默认数据目录、以 **`18421`** 为默认端口：

1. **探测存活实例**：安全读取 `$ELLO_HOME/run/server.json`（`{ url, pid, started_at }`），校验文件非符号链接、`pid` 进程存活且 `GET <url>/healthz` 返回健康状态；若已运行则直接复用该实例。
2. **自动托管拉起**：若无存活实例，主进程合并用户登录 Shell 环境变量（确保 `claude` / `codex` / `agy` / `git` / `PATH` 可见），拉起内置 `ello-server serve --data-dir <ELLO_HOME> --addr 127.0.0.1:18421`，等待就绪文件与 `run/server.json` 落盘后加载主窗口。
3. **首帧防白屏与窗口生命周期**：主窗口创建时预设与当前主题匹配的 `backgroundColor` 并同步 `nativeTheme.themeSource`；应用默认启用 `app.requestSingleInstanceLock()` 单实例锁；macOS 点击左上角关闭钮默认隐藏至后台，通过 `⌘Q`（开启 `quit_hold` 时需 1200ms 长按或二次确认）或托盘菜单退出时优雅断开连接。

```mermaid
flowchart LR
  subgraph Renderer["渲染进程（@ello/app · sandbox: true）"]
    AppUI["React 19 UI / BrowserTab / Notifier"]
    BridgeAdapter["lib/desktop/"]
    AppUI --> BridgeAdapter
  end

  subgraph Main["Electron 40 主进程（@ello/desktop-electron）"]
    Preload["preload-entry.cjs（contextBridge -> window.elloDesktop）"]
    Ipc["desktop-ipc.ts（IPC 路由 / OpenIn / KeepAwake / QuitHold / Badge & Notify）"]
    Daemon["runtime-binaries + server.json 发现与自启"]
    Token["token-store.ts（防 TOCTOU api.token + safeStorage）"]
    Proxy["api-proxy.ts（HTTP / SSE 白名单代理）"]
    WinMgr["window-manager.ts + webcontents-pool.ts（6-LRU 视口池 + file:// 围栏）"]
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
  WinMgr <-->|"addChildView / setBounds"| NativeViews
  HostClient <-->|"本机优先同屏联动"| BridgeWs
```

---

## 2. 双 Preload 沙箱桥与 IPC 安全边界

Electron 渲染进程强制开启 `sandbox: true`、`contextIsolation: true`、`nodeIntegration: false`。由于沙箱化 Preload 禁止在运行期按相对路径加载本地模块，桌面桥采用**共享契约 + 双入口**结构：

| 模块文件 | 职责与构建产物 |
| :--- | :--- |
| `packages/desktop-contract/src/` | 唯一 IPC 通道名与请求/事件类型定义，主进程与渲染层共同引用 |
| `packages/desktop-electron/src/preload.ts` | 纯依赖注入工厂函数，无 Electron 全局耦合，供 Vitest 直接注入假 `ipcRenderer` 单测 |
| `packages/desktop-electron/src/preload-entry.ts` | 零外部相对导入的自包含入口，经 `tsconfig.preload.json` 与 `scripts/finalize-preload.mjs` 编译为单文件 `dist/preload-entry.cjs`，仅通过 `contextBridge.exposeInMainWorld('elloDesktop', ...)` 暴露白名单方法 |

**IPC 变更铁律与系统命令防注入**：
- 新增、修改或删除任何 IPC 通道，必须在同一提交内同步更新 `@ello/desktop-contract`、`desktop-ipc.ts`、`preload.ts`、`preload-entry.ts` 与 `app/src/lib/desktop/`，绝不直接向 `window` 暴露原始 `ipcRenderer`。
- `OpenIn` 外部打开能力仅接受枚举目标（`finder` / `vscode` / `terminal` / `custom`），主进程强制校验绝对路径、拒绝 `..` 与控制字符，自定义应用名拒绝 Shell 元字符，并一律调用 `execFile` 直接拉起可执行文件，禁止经过 Shell 拼接解释。
- `KeepAwakeController`（`powerSaveBlocker` 防休眠）与 `QuitHoldGuard`（长按 `⌘Q` 二次确认退出）与通用设置实时联动，主进程退出时无条件释放系统电源锁。

---

## 3. 凭据安全存储与受控 HTTP/SSE 代理

为确保 Bearer Token 永不落地 `localStorage` 且不被渲染层第三方脚本窃取，主进程提供两层凭据保护：

1. **`DesktopTokenStore`（`token-store.ts`）**：
   - **本机 `api.token` 防竞争读取**：校验 `$ELLO_HOME` 与目标文件非符号链接，POSIX 下以 `O_RDONLY | O_NOFOLLOW | O_NONBLOCK` 打开句柄并通过 `fstatSync` 比对 `dev` / `ino`，阻断 TOCTOU 符号链接替换攻击。
   - **远端主机凭据钥匙串加密**：配对换发或手动保存的远端主机 Token 按主机书签隔离，经系统钥匙串 `safeStorage.encryptString` 加密后以 `0600` 权限原子写入磁盘。
2. **`DesktopApiProxy`（`api-proxy.ts`）**：
   - 严格校验 HTTP 方法白名单与 `/v1/*` 路径规范（拦截 `..`、反斜杠、`@` 用户信息走私与控制字符）；
   - 远端连接仅放行 `https://` 或受信任的 Tailscale（`100.64.0.0/10`、`*.ts.net`）/ 私网局域网地址，拒绝公网明文 `http://`；
   - 剥离渲染层伪造的鉴权头，由主进程按目标书签注入 `Authorization: Bearer`，支持 `32 MB` 单次响应上限与流式分块 SSE 转发。

---

## 4. 原生 `WebContentsView` 视口池、受管本地 HTML 预览与遮挡避让

### 4.1 6-LRU 视口保活池与双路径截图

- **Profile 会话隔离**：每个浏览器 Profile 映射到独立的 Chromium 持久化分区 `persist:ello-profile-<profileId>`（默认自动使用 `default` Profile，与服务端初始化对齐）。
- **6-LRU 跨空间后台保活（`MAX_HIDDEN_KEEP_ALIVE_TABS = 6`）**：用户在多个 Bot Space 间切换时，主进程通过 `lastAccessedSeq` 保留最近访问的最多 **6 个**隐藏 `WebContentsView` 实例免重载；超出上限的最久未访问隐藏视图自动解绑事件、清空导航并归还 `WebContentsViewPool` 预热池，兼顾多空间秒切与内存上限。
- **沙箱内嵌帧隔离（`visual-frame-guard.ts`）**：拦截 `ello-visual:*` 内联可视化沙箱 iframe 的越权顶层跳转与新窗口派生。
- **双路径可靠截图**：常规状态直接调用 `webContents.capturePage(rect)`；当 macOS 处于锁屏或后台桌面 Space 导致合成器表面不可用时，自动临时租用 `ElectronDebuggerLease` 回退至 CDP `Page.captureScreenshot`。

### 4.2 受管 Worktree 本地 `file://` HTML 安全守卫

Agent 在开发前端原型或验收报告时，经常需要在内置浏览器直接预览本地生成的 `.html` 文件，但无约束开放 `file://` 会导致本地私钥与 `api.token` 泄露。`window-manager.ts` 对主文档导航与子资源加载实施双向围栏校验：

| 访问目标类别 | 判定策略 | 安全校验细则 |
| :--- | :--- | :--- |
| **`http://` 与 `https://`** | 放行 | 经 URL 解析校验合法协议与主机格式 |
| **用户授权项目目录与 `~/.ello/worktrees/<project>/<wt>/` 受管工作树** | **受控放行** | 必须经 `realpathSync` 消除全部符号链接/NTFS Junction 后严格位于授权工作树根目录之内，专门豁免 `$ELLO_HOME/worktrees/` 子树下的合法静态页面与相对子资源 |
| **`~/.ello` 根与控制面敏感区**（`api.token`、`ello.db`、`run/`、`secrets/`、`bots/`） | **硬性拒绝** | 任何落入 `$ELLO_HOME` 非 `worktrees/` 子目录的路径一律拦截 |
| **系统与用户凭据目录 / 敏感文件名** | **硬性拒绝** | 拦截 `/`、`C:\`、用户主目录根、`/etc`、`~/.ssh`、`~/.aws`、`~/.gnupg`、`~/.kube`，以及匹配 `.env*`、`*.pem`、`*.key`、`id_ed25519`、`*secret*`、`*credential*` 的一切文件 |

### 4.3 DOM 浮层遮挡避让双保险

由于 Electron 原生 `WebContentsView` 由操作系统窗口合成器直接叠绘在网页 DOM 之上，前端与主进程通过双重信号协同控制原生视口显隐：

```mermaid
sequenceDiagram
  participant User as "用户交互（弹窗 / 菜单 / 拖拽分屏或侧栏）"
  participant Guard as "store/overlays 计数 + DOM MutationObserver"
  participant Tab as "BrowserTab 视口同步器"
  participant WM as "主进程 WindowManager"

  User->>Guard: "打开命令面板/设置弹层，或按住 ResizeHandle 拖拽"
  Guard-->>Tab: "occludedCount > 0 或命中 dialog/menu/popper 选择器"
  Tab->>WM: "setBrowserTabBounds({ visible: false })"
  WM->>WM: "mainWindow.contentView.removeChildView(view)"
  Note over User,WM: 原生视口移出窗口合成层，DOM 浮层完整显示且拖拽事件零丢失

  User->>Guard: "关闭浮层或松开拖拽手柄"
  Guard-->>Tab: "遮挡归零"
  Tab->>WM: "setBrowserTabBounds({ x, y, width, height, visible: true })"
  WM->>WM: "addChildView + setBounds 精确贴合占位容器"
```

- **覆盖范围**：除 Radix Dialog/Menu/Popover 自动监测外，`⌘K` 命令面板、`HostSwitcher`、`AppRail` 底部菜单、`ShellStatus` 免打扰浮层以及左右侧栏与中栏分屏 `ResizeHandle` 拖拽期间均显式递增遮挡计数，彻底消除浮层被挡和拖拽指针被原生视图吞噬问题（纯 Tooltip 与声明 `data-ello-allow-native-browser="true"` 的无交集微浮窗予以豁免）。

---

## 5. 本机 `HostBridgeClient` 同屏自动化与人工接力

桌面端启动并连接本机或受信任控制面时，默认自动激活 `HostBridgeClient`（`WS /v1/hosts/bridge`）与本机随机回环端口的 `CdpWsProxy`（`127.0.0.1:0` + 256-bit 随机令牌 + `Host`/`Origin` 防重绑校验，单帧上限 16 MB）：

1. **桌面优先同屏联动**：`HostBridgeClient` 向 `ello-server` 注册 `webview_browser` 能力与受控 CDP/动作处理器。当 Bot 调用 `ello browser open|snapshot|action|batch` 时，若桌面宿主在线，控制面优先驱动用户眼前对应的 `BrowserTab`（`WebContentsView`）实时同步导航、渲染 `browser.agent_cursor` 虚拟光标并执行快照/点击；仅当桌面端离线时，服务端才自动回退至后台无头浏览器池。
2. **Closed Shadow DOM 元素拾取（`inspect-script.ts`）**：人工开启元素批注时，高亮框与编号图钉全部封装在 Closed Shadow DOM 内，并以单次随机 Nonce 签名校验回传消息，杜绝目标网页 CSS 污染或恶意页面脚本伪造批注事件。
3. **登录/2FA 人工接力（Handoff）**：遇到登录态失效、MFA 或验证码时，服务端推送 `browser.handoff_required`，对话流展示单行跳转提示引导用户切入该 `BrowserTab` 手动完成验证；点击“我已完成”后携带 `expected_control_epoch` 归还控制权并自动唤醒 Bot 继续后续步骤（完整交互与状态机见 [内置浏览器与人工接力规范](../product/09-builtin-browser-and-handoff.md)）。

---

## 6. 原生桌面通知、Dock 角标与精准跳转

主进程与渲染层通知中心紧密配合，提供克制且信息明确的原生提醒（业务分级与免打扰规则见 [未读、免打扰与桌面通知规范](../product/03-unread-dnd-and-notifications.md)）：

- **macOS Dock 角标与窗口标题同步**：渲染层按统一口径汇总当前 `P0 Needs you` 与「未静音的未读会话数」，经 IPC 实时同步 `app.dock.setBadge` / `app.setBadgeCount` 与窗口标题未读提示；系统托盘使用清晰实体矢量图标并反映在线/未读状态。
- **高信噪比原生通知与一键直达**：后台触发系统通知前严格执行免打扰（含定时与倒计时到期判定）、P0 穿透、Bot/会话静音以及前台窗口获焦静默过滤。每条系统通知标题明确标出**发送方 Bot 纯名与事件类型**，正文展示**真实回复摘要或具体提问标题**；用户点击系统通知后，主进程唤起并置顶主窗口，经 `DesktopNotificationClickEvent` 将路由精准导航至目标会话或右侧对应的 `ItemDetailView` 工作项详情。
