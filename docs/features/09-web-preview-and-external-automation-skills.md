# 分屏网页预览板、人工接力与外部自动化技能边界

本文档说明 Ello 桌面端分屏网页预览板、受控本地 `.html` 预览围栏、基于 `ElectronDebuggerLease` 的同屏受控交互与 `control_epoch` 人工接力机制，以及内置预览板与外部独立自动化技能（`ego-browser` / `cua-driver`）的架构职责边界。关联桌面主进程细节见 [Electron 桌面端架构](../frontend/desktop-electron.md) 与 [权限与统一审批](./07-permissions-and-unified-approvals.md)。

---

## 1. 设计背景与边界

在全栈开发与多模态交付过程中，Agent 经常需要同屏展示两类网页内容：一是刚在受管终端拉起的本地 Web 应用（如 `http://127.0.0.1:5173`），二是生成在工作区或工作项产物目录下的本地静态 `.html` 报告与原型。将网页直接嵌在会话右侧分屏有三大工程难题：

1. **原生视口合成穿模与缩放漏缝**：Electron 中具备完整 Chromium 渲染与隔离分区能力的 `WebContentsView` 是操作系统级原生子视图，永远浮在主窗口 HTML DOM 之上。一旦主界面打开弹窗、下拉菜单或全局一叠（`LiveDeckOverlay`），原生视图就会直接遮挡浮层造成穿模；同时用户按 `⌘=/⌘-/⌘0` 缩放界面时，CSS 像素换算成设备独立像素（DIP）若简单对宽高四舍五入，会在 `1px` 分屏分割线旁留下刺眼的亮边漏缝。
2. **本地 `file://` 越权读取风险**：若直接允许预览页加载任意 `file://` 路径，页面内的脚本即可利用 `XMLHttpRequest` / `fetch` 静默读取宿主机 `~/.ssh/id_rsa` 或 `~/.ello/api.token`。
3. **浏览器自动化的边界膨胀陷阱**：真实互联网充斥着复杂反爬校验、Passkey 硬件密钥、图形验证码与日常已登录账号态。如果在 `ello-server` 控制面内部维护一套试图通吃全网的重型浏览器自动化引擎和跨平台桌面 GUI 驱动，代码体积与脆弱性会急剧失控。

因此，Ello 明确实行**「内置轻量同屏预览板 + 外部专业自动化 Skill」**的双轨分工边界：

- **内置分屏网页预览板负责什么**：管理隔离 `persist:` 分区池（`WebContentsViewPool`）与跨会话 6-LRU 隐藏保活、四边对齐 DIP 缩放、`250ms` 硬预算 JPEG85 静态冻结帧避让、`allowedLocalRoot` 双层 `webRequest` 本地 `.html` 安全围栏，以及经 `ElectronDebuggerLease`（CDP 1.3 引用计数租约）驱动的同屏页面快照、轻量受控验证交互和 `control_epoch` 人工登录/验证码接力（Handoff）。
- **明确交由外部独立 Skill 负责什么**：跨站点重型通用网页自动化（Browser Use，需复用用户日常浏览器已登录上下文、处理复杂多站点交互）统一交由外部独立的 **`ego-browser`** Skill 执行；宿主机原生桌面 GUI 应用操控（Computer Use，基于系统无障碍树与像素坐标驱动第三方桌面软件）统一交由外部独立的 **`cua-driver`** Skill 执行。控制面内核绝不重复造重型 GUI 自动化轮子。

---

## 2. 端到端业务与技术主链路

### 2.1 桌面端原生预览板与控制面模块分层

| 模块路径 | 所在进程 | 核心职责 |
| :--- | :--- | :--- |
| `desktop-electron/src/webcontents-pool.ts` | Electron 主进程 | `WebContentsViewPool`：按 `persist:<partition_key>` 隔离分区预热与复用视图，空闲池上限 `DEFAULT_MAX_IDLE_VIEWS = 2`，归池强制重置至空白 `data:text/html`（`5,000ms` 超时销毁） |
| `desktop-electron/src/window-manager.ts` | Electron 主进程 | `WindowManager`：跨会话维护最多 `MAX_HIDDEN_KEEP_ALIVE_TABS = 6` 个后台隐藏保活视图、`scaleCssBoundsToDip` 四边取整排版、`250ms` JPEG85 冻结帧截取与 `allowedLocalRoot` 双层 `webRequest` 围栏 |
| `desktop-electron/src/cdp-proxy.ts` | Electron 主进程 | `ElectronDebuggerLease`：按 `consumerId` 引用计数管理 `webContents.debugger.attach('1.3')`，同时服务于 `HostBridgeClient`、本地回环 `CdpWsProxy` 与后台截图降级 |
| `desktop-electron/src/host-bridge-*.ts` | Electron 主进程 | 持 `host_bridge` 短票据连接 `GET /v1/hosts/bridge`，直接复用 `ElectronDebuggerLease` 在同屏预览板内执行快照与受控 DOM 动作 |
| `app/src/hooks/use-native-browser-occlusion.ts` | 渲染进程 | 追踪弹窗/一叠/菜单/拖拽遮挡引用计数 `nativeBrowserOccludedCount`，驱动冻结帧捕获与原生视图摘除/挂回 |
| `app/src/features/workspace-panel/model/browser-session-store.ts` | 渲染进程 | 纯内存有界 `Map`（上限 `32` 条 LRU，非 Zustand），按 `browserTabId` 保活子标签列表、地址栏历史栈及 `controlOwner` / `controlEpoch` 状态 |
| `server/biz/service/automation/browser/` | `ello-server` | 管理 `browser_profiles` / `browser_tabs`、增量可访问性语义快照、15 种受控动作、18 类人工接力信号识别与 `PageLedger` `control_epoch` 互斥切换 |

### 2.2 同屏预览、CDP 受控交互与人工接力（Handoff）主链路

```mermaid
sequenceDiagram
    participant Agent as "Agent (ello browser)"
    participant Server as "ello-server (automation/browser)"
    participant Bridge as "Electron Main (HostBridge & CDP)"
    participant View as "WebContentsView (persist:*)"
    participant UI as "Renderer (BrowserTab & DecisionCard)"

    Agent->>Server: POST /v1/browser/open (url, profile_id 自动解析)
    Server->>Server: WriteTx 落库 browser_tabs (control_owner="agent", control_epoch=1)
    Server-->>UI: Global SSE browser.tab_updated
    UI->>Bridge: IPC browserEnsureTab + browserSetBounds (cssBounds, allowedLocalRoot)
    Bridge->>View: 分配/复用隔离分区视图 + scaleCssBoundsToDip 四边取整挂载

    Agent->>Server: POST /v1/browser/action (action="click", ref="@e4")
    Server->>Server: permission.Engine 校验写权限 + PageLedger.TabMutex 加锁
    Server->>Bridge: HostBridge WS 下发动作请求
    Bridge->>View: ElectronDebuggerLease.acquire("1.3") 执行 CDP 输入并采集副作用
    Server-->>UI: Session SSE browser.agent_cursor (同屏渲染虚拟光标轨迹)

    alt 页面触发登录 / Passkey / 验证码 / 支付等 18 类人工接力边界
        Bridge-->>Server: 回传页面信号与增量快照
        Server->>Server: WriteTx 递增 control_epoch=2, control_owner="human", 建 inbox_items(kind="browser_handoff")
        Server-->>UI: Session SSE browser.handoff_required + approval.requested
        Server-->>Agent: 返回 paused_for_handoff=true (Agent 结束当前回合并释放并发槽)
        Note over View,UI: 人类直接在右侧原生 WebContentsView 内完成登录或验证码
        UI->>Server: POST /v1/browser/tabs/:id/handoff/resume (expected_control_epoch=2)
        Server->>Server: WriteTx 校验并递增 control_epoch=3, control_owner="agent", 结单 inbox_items
        Server->>Server: 触发 approval_resume 唤醒原会话继续执行
    end
```

### 2.3 原生视口几何换算与 `250ms` 冻结帧避让细节

1. **四边对齐 DIP 坐标换算（消除 `1px` 漏缝）**：
   渲染层测量分屏容器的 CSS 矩形 `{x, y, width, height}` 上报主进程。`scaleCssBoundsToDip(cssBounds, zoomFactor)` 不对 `width` 和 `height` 单独取整，而是独立对四条边取整后再求差：
   `left = round(x * z)`、`right = round((x + width) * z)`、`dipWidth = right - left`（上下边同理）。这样相邻分屏的公共边界映射到完全相同的整数物理 DIP 坐标，彻底消除缩放下的 `1px` 缝隙；主进程同时缓存原始 `cssBounds`，当用户按下 `⌘=` / `⌘-` / `⌘0` 改变 `zoomFactor` 时立即重算并批量重排所有可见原生视图。
2. **对称遮挡计数与 `250ms` 硬预算 JPEG85 冻结帧**：
   由于 OS 原生子视图无法被 DOM 浮层盖住，所有模态对话框、全局一叠、下拉菜单、侧栏悬停抽屉及分屏拖拽手柄均调用 `useNativeBrowserOcclusion(active)` 维护全局计数 `nativeBrowserOccludedCount`。当计数从 `0` 变为 `1` 时，渲染层先请求 `captureBrowserFreezeFrame`：主进程在 **`250ms` 硬超时预算**（`DEFAULT_FREEZE_FRAME_CAPTURE_TIMEOUT_MS`）内直接对当前帧缓冲调用 `wc.capturePage()`，编码为质量 `85` 的 JPEG Data URL（失败回退 PNG，绝不等待 `did-finish-load` 或阻塞在 CDP 上）垫入 DOM 占位图，随后立即将原生 `WebContentsView` 从主窗口摘除；用户肉眼看到的是毫无闪烁的平滑网页背景与浮层阴影，待所有浮层关闭（计数归 `0`）后再无缝挂回真实交互视图。

---

## 3. 核心状态机与并发控制

### 3.1 受控标签页控制权与视口池状态机

```mermaid
stateDiagram-v2
    state "标签页人机控制权流转 (PageLedger + control_epoch)" as ControlSM {
        [*] --> AgentControlled : 创建标签页 (owner=agent, epoch=1)
        AgentControlled --> AwaitingApproval : 外部站点写操作命中 ask 策略 (browser_write)
        AwaitingApproval --> AgentControlled : 人类批准 (校验 args_hash)
        AwaitingApproval --> AgentControlled : 人类拒绝 (返回拦截结果，不越权执行)
        AgentControlled --> HumanHandoff : 命中 18 类接力边界或人类主动点接管 (epoch+1, owner=human)
        HumanHandoff --> AgentControlled : 人类点交回控制权 / handoff-resume (epoch+1, owner=agent)
        AgentControlled --> Closed : browser close / 会话销毁
        HumanHandoff --> Closed : 人类强制关闭标签页
    }

    state "Electron WebContentsView 视口池生命周期" as PoolSM {
        [*] --> IdlePool : 预热或归池重置 data:text/html (上限 2)
        IdlePool --> VisibleAttached : 分配给当前可见分屏
        VisibleAttached --> FrozenDetached : nativeBrowserOccludedCount > 0 (250ms JPEG85 占位)
        FrozenDetached --> VisibleAttached : nativeBrowserOccludedCount == 0
        VisibleAttached --> HiddenKeepAlive : 切换会话或切走标签 (6-LRU 后台保活)
        HiddenKeepAlive --> VisibleAttached : 切回原会话秒开恢复
        HiddenKeepAlive --> IdlePool : 超出 6 个隐藏上限按 lastAccessedSeq 驱逐回收
    }
```

### 3.2 并发互斥与多消费者 CDP 租约保护

1. **单标签互斥锁与 `control_epoch` 防踩踏围栏**：
   - `ello-server` 在内存页面状态表（`PageLedger`）中为每个 `browser_tab_id` 维护独立 `TabMutex`，串行化同一标签页上的导航、点击、输入与快照采集。
   - 当标签页处于 `control_owner == "human"` 期间，任何携带旧 `control_epoch` 或由 Agent 发起的写动作一律在入口处被拒绝，确保人类正在输入账号密码或滑动验证码时，后台延迟到达的 Agent 指令绝不会乱点页面。
2. **`ElectronDebuggerLease` 引用计数共享调试器**：
   - Chromium 限制同一个 `WebContents` 同一时刻只能挂载一个 `debugger.attach('1.3')` 会话，直接裸调 `attach/detach` 会导致多个模块互相踢掉对方的调试连接。
   - `cdp-proxy.ts` 实现基于 `consumerId` 引用计数的 `ElectronDebuggerLease`（支持 `acquire`、`release`、`sendCommand`、`onEvent`、`onDetach`）：`HostBridgeClient` 同屏自动化、本地回环 `CdpWsProxy`（绑定 `127.0.0.1:0` + 256 位随机令牌 + `Host`/`Origin` 校验）以及锁屏/后台 Space 截图降级共用同一调试会话；仅当最后一个消费者 `release` 归零时才真正执行 `debugger.detach()`，若开发者手动打开外部 DevTools 抢占导致底层断开，租约管理器同步广播清理所有挂起请求。

---

## 4. 数据库结构与存储不变量

### 4.1 浏览器控制域 ER 图（对齐 `00001_init.sql`）

```mermaid
erDiagram
    browser_profiles ||--o{ browser_tabs : "profile_id CASCADE"
    sessions ||--o{ browser_tabs : "session_id CASCADE"
    projects ||--o{ browser_tabs : "project_id SET NULL"
    sessions ||--o{ inbox_items : "session_id CASCADE"

    browser_profiles {
        TEXT id PK "bprof_*"
        TEXT name
        TEXT scope_kind "global | project | bot"
        TEXT owner_id
        TEXT partition_key UK "映射 Electron persist:{key}"
        TEXT created_at
    }

    browser_tabs {
        TEXT id PK "btab_*"
        TEXT session_id FK
        TEXT project_id FK
        TEXT profile_id FK
        TEXT url "默认 about:blank"
        TEXT title
        TEXT host_kind "desktop | headless"
        INTEGER is_pinned
        TEXT last_active_at
        TEXT created_at
    }

    inbox_items {
        TEXT id PK "inb_*"
        TEXT kind "browser_handoff | browser_write | ..."
        TEXT state "pending | approved | rejected | resolved | ..."
        TEXT bot_id FK
        TEXT session_id FK
        TEXT payload_json
        TEXT args_hash
        INTEGER revision
    }
```

### 4.2 安全围栏与存储不变量

1. **三层 Profile 分区物理隔离**：`browser_profiles.scope_kind` 支持 `global`、`project`、`bot` 三级，`partition_key` 具备全局 `UNIQUE` 约束并一一映射为 Electron `session.fromPartition('persist:' + partition_key)`，确保不同项目或不同 Bot 的 Cookie、IndexedDB 与 LocalStorage 互不串号；Agent 打开标签页未传 `profile_id` 时，服务端按 `project > bot > global` 优先级自动解析可见默认分区。
2. **`allowedLocalRoot` 本地 `.html` 双层 `webRequest` 围栏**：当预览工作区或产物目录内的本地 `.html` 文件时，主进程向对应隔离分区的 `session.webRequest.onBeforeRequest` 挂载不可绕过的双层拦截器：
   - **第一层（禁绝本地脚本探测）**：凡 `file://` 协议且 `resourceType === 'xhr'`（涵盖 `fetch` 与 `XMLHttpRequest`）的请求，无条件返回 `cancel: true`；
   - **第二层（真实路径沙箱收敛）**：对一切 `file://` 主文档、样式、脚本与图片执行 `fs.realpathSync.native` 解析符号链接，凡真实路径越出当前会话绑定的 `allowedLocalRoot`，或命中 `~/.ello`、`~/.ssh`、`~/.aws` 等敏感凭据目录，一律返回 `cancel: true`。
3. **主渲染器 `senderFrame` 硬隔离**：主进程 `desktop-ipc.ts` 的全部 34 条 `ipcMain.handle` 均经过 `assertTrustedMainRendererSender()` 校验，强制断言 `event.sender === mainWindow.webContents` 且 `event.senderFrame === event.sender.mainFrame`，任何内嵌 `WebContentsView` 或子 iframe 均无法触达 `window.elloDesktop` 特权桥。
4. **统一 `btab_*` 标识与密钥代填零外泄**：全链路唯一合法标签页标识为 `browser_tab_id`（`btab_*`）；表单填充动作传入 `secret_ref` 时，仅在服务端执行边界取密代填，绝不将明文凭据写入可访问性快照、会话 `.v4.jsonl` 日志或错误详情。

---

## 5. 接口、实时流与 CLI 契约

### 5.1 `/v1/browser/*` HTTP 路由契约（`AutomationService` 共 20 条路由）

| 路由端点 | 允许角色 | 所需 Scope | 说明 |
| :--- | :--- | :--- | :--- |
| `GET /v1/browser/profiles`<br>`POST /v1/browser/profiles` · `GET\|DELETE /v1/browser/profiles/{profile_id}` | `GET /profiles`: 含 `agent_run`<br>其余仅 `local_admin`, `ui_client` | `browser:read` / `api:read` / `api:write` | 查询或管理隔离浏览器 Profile 分区；`agent_run` 仅可见自身作用域允许的分区 |
| `GET\|POST /v1/browser/tabs`<br>`GET\|PATCH\|DELETE /v1/browser/tabs/{browser_tab_id}` | `PATCH` 仅管理端/GUI；其余含 `agent_run` | `browser:read` / `browser:write` / `api:write` | 受控标签页生命周期管理；`agent_run` 仅能操作自身会话作用域下的标签页 |
| `GET /v1/browser/tabs/{browser_tab_id}/snapshot`<br>`POST /v1/browser/tabs/{browser_tab_id}/{action,batch}` | `local_admin`, `ui_client`, `agent_run` | `browser:read` / `browser:write` | 采集完整/紧凑/增量语义快照，执行单步或有序批处理动作（共 15 种动作：`goto`, `click`, `fill`, `type`, `select`, `press`, `scroll`, `hover`, `wait`, `upload`, `dialog`, `eval`, `read`, `screenshot`, `snapshot`） |
| `POST /v1/browser/tabs/{browser_tab_id}/handoff/{takeover,resume}` | `local_admin`, `ui_client` | `api:write` | 人类操作员主动接管标签页控制权或完成人工操作后交回给 Agent（校验 `expected_control_epoch`） |
| `POST /v1/browser/{open,snapshot,action,batch,close,handoff-resume}` | `local_admin`, `ui_client`, `agent_run` | `browser:read` / `browser:write` | 面向 CLI 与 Agent 的紧凑动作路由：省略 `profile_id` 自动选默认分区，快照/截图省略 `browser_tab_id` 自动定位当前会话最近活跃标签页 |

> **权限联动规则**：对回环地址（`127.0.0.1` / `localhost`）的写操作归类为 `browser_localhost_write`（`smart_auto` 及以上模式直接放行，`accept_edits` 下仍需审批）；对外部公网站点的写操作归类为 `browser_external_write`，在非 `full_access` 模式下挂起生成 `inbox_items(kind='browser_write', args_hash=...)` 审批卡，CLI 自动预留 `5min` 交互审批窗口等待人类确认。

### 5.2 实时流、桌面 IPC 与内置 / 外部自动化工具选型契约

- **实时事件流**：
  - Global SSE：`browser.tab_updated`（同步标签页 URL、标题、`control_owner` 与 `control_epoch`）。
  - Per-Session SSE：`browser.agent_cursor`（实时投射 Agent 操作坐标与标签）、`browser.handoff_required`（携带 6 类标准化接力原因：`passkey`、`captcha`、`login`、`payment`、`permission`、`other`）。
  - HostBridge WS（`GET /v1/hosts/bridge`）：节点通过 `browser.event` 上报页面生命周期与接力检测事件，控制面通过 `host.exec.start` / `host.exec.cancel` 调度动作执行。
- **桌面端 Preload IPC 通道（`@ello/desktop-contract`）**：

| 方向 | 通道分类 | 职责说明 |
| :--- | :--- | :--- |
| 渲染器 → 主进程 (`DesktopInvokeMap`) | 14 条 `browser*` 调用通道 | 覆盖标签页创建/关闭（携带 `allowedLocalRoot` 与 `partition_key`）、`cssBounds` 矩形同步、前进/后退/刷新/地址跳转、`250ms` 静态冻结帧捕获、元素拾取批注开关及人工接力状态同步（全部强制校验 `senderFrame === mainFrame`） |
| 主进程 → 渲染器 (`DesktopEventMap`) | 6 条浏览器事件通道 | `agent-cursor`（虚拟光标位置）、`handoff-required`（触发接力横幅）、`tab-updated`（URL/标题/加载态变更）、`element-comment-{added,updated,deleted}`（页面元素可视化审阅批注同步） |

- **`ello browser` CLI 与外部自动化 Skill 分工对照**：

| 场景类型 | 推荐工具入口 | 典型命令 / 调用方式 | 语义退出码 / 边界说明 |
| :--- | :--- | :--- | :--- |
| 同屏开发服自测与本地 `.html` 产物预览 | `ello open url` / `ello terminal stage` / `ello browser` | `ello browser open http://127.0.0.1:5173`<br>`ello browser snapshot --delta`<br>`ello browser action --tab-id btab_xxx --action click --ref @e2`<br>`ello browser screenshot --out ./check.png` | `0` 成功；`2` 参数校验失败；`3` 外部写策略拦截；`6` 浏览器驱动错误（`502 browser.driver_error`） |
| 同屏受控页面登录 / 验证码人工接力 | `ello browser handoff-resume` 或 GUI 预览栏按钮 | 人类在分屏内完成验证后点击「继续交由 Bot 执行」或运行 `ello browser handoff-resume --tab-id btab_xxx` | 推进 `control_epoch` 并自动唤醒被挂起的会话 |
| 跨站点重型通用网页自动化（复用个人已登录账号态、复杂多站采集与表单流） | 外部 **`ego-browser`** Skill | 按需加载 `ego-browser` Skill CLI 驱动独立 Chromium（ego-lite）实例 | 与控制面物理隔离，不占用 Electron 主窗口 `WebContentsView` 池 |
| 宿主机原生桌面应用 GUI 自动化（macOS / Windows / Linux 第三方客户端） | 外部 **`cua-driver`** Skill | 按需加载 `cua-driver` Skill，经系统无障碍树快照令牌、原生菜单路径与窗口几何驱动宿主软件 | 跨应用前台操作受权限引擎 `computer_foreground` 门控保护 |

---

## 6. 关键工程取舍

1. **内置轻量预览板 + 外部 `ego-browser` / `cua-driver` 分治 vs 控制面内建重型全能自动化引擎**
   - **取舍**：不在 `ello-server` 与 Electron 壳层内自研通用反爬浏览器内核和跨平台 OS 无障碍 GUI 驱动，内置能力严格聚焦于「同屏开发服联调、本地受控 `.html` 预览、轻量语义快照与人工接力」，重型跨站 Browser Use 与桌面 Computer Use 全部交由外部独立 Skill 演进。
   - **收益与代价**：执行重型跨站任务时需依赖宿主机安装对应外部 Skill 工具，但彻底保持了 `ello-server` 单二进制控制面的轻量与高可靠，避免因外部网站反爬升级或操作系统 GUI API 变动频繁拖垮核心守护进程。
2. **原生 `WebContentsView` + `250ms` JPEG85 冻结帧 vs HTML `<iframe>` 或 `<webview>`**
   - **取舍**：放弃无需处理遮挡的普通 DOM `<iframe>` 以及 Electron 已废弃的 `<webview>` 标签，采用主进程原生 `WebContentsView` 搭配对称遮挡计数与 `250ms` `capturePage()` 静态冻结帧切换。
   - **收益与代价**：主进程与渲染层需协同维护 DIP 四边取整重排和浮层遮挡生命周期，但换来了真正的完整 Chromium 渲染能力（不受目标站点 `X-Frame-Options: DENY` / CSP `frame-ancestors` 阻断）、独立的 `persist:` 分区隔离，以及与弹窗/一叠完全零穿模、零闪黑的视觉体验。
3. **`allowedLocalRoot` 双层 `webRequest` 拦截围栏 vs 临时启动本地静态 HTTP 服务器**
   - **取舍**：预览工作区或产物目录内的本地 `.html` 时，不为每个目录动态分配端口拉起静态文件 HTTP 服务，而是在隔离分区的 `webRequest.onBeforeRequest` 层直接实施「全拦 `file://` XHR + `realpathSync.native` 根目录与敏感路径校验」。
   - **收益与代价**：本地静态 HTML 无法使用相对路径 `fetch('./data.json')`（需内联数据或走真实开发服 `ello terminal stage`），但实现了零额外监听端口、零后台文件服务泄漏，同时从根源上封死了通过恶意本地 HTML 窃取宿主机私钥与控制面 Token 的攻击面。
4. **默认增量可访问性语义快照（`--delta --interactive-only --compact`）vs 纯截图多模态坐标点击**
   - **取舍**：`ello browser snapshot` 默认输出带 `@e1`、`@e2` 引用锚点的紧凑可访问性树增量 Diff（由服务端有界 LRU 缓存上一帧对比计算 `savings_ratio`），仅在样式验收时按需调用 `screenshot`。
   - **收益与代价**：相比每一步都截全屏 PNG 送入视觉模型，语义增量快照将单步上下文开销降低一个数量级以上，且元素定位不受窗口细微缩放影响；视觉样式核对则由显式 `screenshot --out` 补充。
