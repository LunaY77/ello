# 内置浏览器、同屏自动化与人工接力规范

## 1. 业务背景与概念边界

前端联调、交互原型验收与受保护网页操作如果频繁在外部浏览器与工作台之间来回切换，既丢失会话上下文，又无法让运行中的 Bot 与人类共享同一页面状态。Ello 在单会话分屏工作台（`SplitWorkbenchCanvas`）内直接集成基于 Electron 原生 `WebContentsView` 的受管内置浏览器（`BrowserTab`）：既支持预览本地服务与受管工作树 `.html` 原型、圈选页面元素带局部截图发给 Bot 修改，也支持 Agent 通过 `ello browser *` 经本机 `HostBridge` 与人类同屏查看和操控网页，并在遇到登录、Passkey、双因素认证或验证码时将控制权平滑移交人类完成接力（`Handoff`）。

在架构职责上，内置浏览器的两条入口共享同一套底层视图池与 Profile 分区：
- **工作台预览与圈选批注（`BrowserTab` / `ello space browser open`）**：聚焦页面浏览、受管工作树本地 HTML 渲染与元素级截图批注，批注采用前端内存草稿加裁剪图随消息直发多模态模型。
- **Agent 语义自动化与人工接力（`ello browser *`）**：桌面端在线时优先通过本机 `HostBridge` 驱动用户眼前的 `WebContentsView`（增量语义快照 `@e1`/`@e2` + 实时动作光标），桌面端离线时自动回退至服务端无头浏览器池（`HeadlessBrowserPool`）。

**功能范围**：
- **当前覆盖**：Electron `WebContentsView` 视口几何同步、侧栏动画与浮层遮挡自动避让（含 `captureBrowserFreezeFrame` 静态冻结帧防闪烁穿模）与 `6-LRU` 隐藏标签回收池、受管 `~/.ello/worktrees/` 本地 `.html` 安全预览、元素圈选裁剪图批注随消息直发、服务端启动自动初始化 `default` Profile、本机 `HostBridge` 桌面优先同屏操控（基于 `ElectronDebuggerLease` CDP 执行核心动作与真实 `effects.*` 副作用采集）及无头 CDP 自动回退、浏览器人工接管归属展示与 Agent 触发本地文件下载放行确认条（`BrowserDownloadBanner`）、`ello browser screenshot --selector <css> --out <file>` 按目标扩展名编码落盘与 `--action dialog --prompt-text` 原生弹窗处理、以及带 `expected_control_epoch` 乐观锁的人工接力恢复唤醒。
- **明确边界**：严禁任何自动破解或绕过 CAPTCHA / 2FA / 反爬门禁的行为；不开放系统级外部桌面窗口 GUI 操控接口。

---

## 2. 界面布局与交互主链路

### 2.1 同屏预览、视口冻结帧避让与元素圈选截图批注

![单会话分屏内置浏览器预览与左栏按站点分组的网页元素批注浮层](./assets/p09-builtin-browser-inspect-comments.png)

1. **极简工具栏与视口几何同步（`BrowserTab`）**：
   - 从会话顶栏 `SessionTopBarActions` 或 `ello space browser open` 打开内置浏览器标签页。顶栏采用单行布局：左侧为后退、前进、刷新/停止，中间为带协议安全锁标识与失焦校验的地址栏（输入 `localhost:5173` 自动补全 `http://`，公网域名默认补全 `https://`），右侧固定 3 个高频动作：`元素批注拾取（Inspect）`、`截取当前视口入输入框` 与 `更多菜单`（外部浏览器打开、独立打开 DevTools）。
   - **视口跟随与冻结帧无闪烁避让**：视口区域由 `ResizeObserver` 联合布局过渡事件将 CSS 像素矩形按帧同步至 Electron 主进程 `WebContentsView`。当左侧栏执行 `240ms` 推开/收起动画，或检测到顶层弹窗、下拉菜单、命令面板、全局一叠（`LiveDeckOverlay`）、图片全屏灯箱、分屏拖拽态及切往全页路由（总控台/自动化/连接器/设置）时，先调用 `captureBrowserFreezeFrame` 抓取静态画面贴在占位层，再将原生视图置为 `visible: false`，杜绝原生窗口穿透浮层或动画过程白闪，避让结束立即无缝恢复（展开左侧 `BrowserCommentsPopover` 批注详情浮层时豁免隐藏，便于边看批注边核对右侧页面）。
   - **受管工作树本地 HTML 预览**：直接点击工作树中的 `.html`/`.htm` 文件或调用 `ello space browser open` 时，主进程与服务端 `AllowedFileRoots` 统一放行已绑定项目根目录及 `~/.ello/worktrees/<project>/<wt>/` 受管工作树下的本地文件预览。
2. **元素圈选拾取与随消息多模态直发**：
   - 点击工具栏拾取按钮进入 `inspect_mode`：鼠标悬停网页元素时高亮边框与标签选择器，点击目标元素弹出轻量批注框；提交评语后，主进程先撤除高亮框再按元素包围盒截取高清局部图，在页面右侧边缘挂上蓝色定位图钉，并将草稿写入配对会话的前端内存状态。
   - 左栏 `Composer` 顶部随即出现 `N 条网页批注` 汇总胶囊，点击展开按站点分组的批注浮层（展示局部裁剪图、选择器文本片段、定位编辑与删除按钮）。
   - 发送消息时，前端自动将每条批注的局部裁剪图附件与元素定位元数据拼入多模态消息体送达当前引擎；已发出的 `UserMessage` 气泡将其渲染为干净的只读 `N 条网页批注` 触发胶囊（点击可随时回看分组截图，不裸露底层序列化文本）。

### 2.2 Agent 同屏操控光标与登录/2FA 人工接力（`Handoff`）

![内置浏览器触发 Passkey 人工接管横幅、Agent 动作光标提示及左栏已发送批注气泡](./assets/p09-browser-handoff-takeover.png)

1. **同屏动作光标（`BrowserAgentCursor`）**：
   - Electron 桌面端启动时默认建立与本机 `ello-server` 的 `HostBridge` 连接。当 Agent 执行 `ello browser action` 或 `batch` 操作该桌面标签时，服务端经会话实时流推送 `browser.agent_cursor`（目标坐标、动作类型与目标元素摘要），视口上方同步渲染轻量化动作光标标签，让用户直观掌握 Agent 正在点击或填写的位置。
2. **人工接力归属明确展示与文件下载放行拦截（`BrowserHandoffBanner` & `BrowserDownloadBanner`）**：
   - 当 Agent 操作命中登录页、Passkey 生物认证、短信/TOTP 双因素验证、CAPTCHA 挑战或支付确认等 18 类需人工介入边界时（仅基于真实页面 DOM/URL 判定，不会由截图 base64 误触发），服务端立即暂停自动化步骤，将该标签的 `control_owner` 原子切换为 `human` 并递增 `control_epoch`，并在事件载荷中记录归属字段（`initiated_by_bot_id`、`initiated_by_bot_name`、`trigger_action`、`category`、`reason_label`、`domain`）。
   - **三态清晰提示条（严禁大面积琥珀铺底）**：
     - **Agent 正在操控态**（`control_owner === 'agent'` 且活跃）：渲染紧凑状态条与「接管控制」按钮，人类可随时原子抢占控制权；
     - **本地文件下载确认态**（`BrowserDownloadBanner`，`category === 'download'`）：当 Agent 操控页面触发文件下载时默认拦截挂起，横幅采用 `.security-surface` 中性底 + `7px` 暖琥珀圆点，明确展示触发 Bot 纯名（零 `@` 前缀）、动作 `download`、目标文件名与文件体积，提供一键 **「拦截」** 或 **「允许下载」**（放行后由 Electron 主进程受控完成下载落盘）；
     - **人工接力 / 主动接管态**：同样使用 `.security-surface` 中性底 + `7px` 暖琥珀圆点，单行展示触发 Bot 纯名、动作芯片与面向终端用户的可读原因短语（绝不裸露内部英文规则码），同时在对话流当前轮次插入永久锚定的单行接力跳转条。
3. **完成验证交还与自动唤醒续跑**：
   - 人工接管期间（`control_owner = 'human'`），原生视图完全交由人类自由点击与输入，服务端拒绝一切并发的 Agent 自动化写指令。
   - 用户完成登录或验证后点击横幅右侧 **「继续执行」**（或点击「取消」中止任务），前端携带 `expected_control_epoch` 调用 `/v1/browser/tabs/:browser_tab_id/handoff/resume`；服务端校验版本号通过后将控制权切回 `agent`（`control_epoch + 1`），收起接管横幅，并自动唤醒正在等待或已空闲的关联会话继续推进后续步骤。

---

## 3. 状态流转与端到端调用时序

### 3.1 标签视口生命周期与人机控制权状态机

```mermaid
stateDiagram-v2
    state "桌面视口 6-LRU 生命周期" as ViewportSM {
        [*] --> visible_active: 打开或切换到前台 BrowserTab
        visible_active --> hidden_warm: 切去其他标签 / 侧栏动画或遮挡浮层 (冻结帧覆盖, 后台保留 <= 6 个)
        hidden_warm --> visible_active: 切回标签 / 关闭浮层 (0ms 恢复原页面状态)
        hidden_warm --> evicted_cold: 隐藏标签超出 6 个触发 LRU 淘汰 (回收视图归还预热池)
        evicted_cold --> visible_active: 用户再次点开该标签 (按持久化 URL 重新挂载)
    }

    state "人机控制权流转 (control_owner + control_epoch)" as ControlSM {
        [*] --> agent_owned: Agent 打开或操作受管标签 (owner=agent, epoch=0)
        [*] --> human_owned: 人类手动新建浏览器标签 (owner=human, epoch=0, 禁止 Agent 关闭)

        agent_owned --> human_handoff: 命中 18 类认证/验证码边界或人类主动点接管 (owner=human, epoch+1)
        human_handoff --> agent_owned: 人类点「继续执行」校验 expected_control_epoch 通过 (owner=agent, epoch+1, 唤醒 Bot)
        human_handoff --> human_owned: 人类点「取消」终止自动化接力 (owner=human, epoch+1)
    }
```

### 3.2 桌面优先 `HostBridge` 操控与 `Handoff` 接力唤醒时序

```mermaid
sequenceDiagram
    participant Agent as Bot Run (ello browser)
    participant Server as ello-server (browser.Service & PageLedger)
    participant Bridge as Electron HostBridge & WebContentsView
    participant SSE as Session & Global SSE
    participant UI as Electron UI (Transcript & BrowserTab)

    Note over Server,Bridge: 服务启动自动初始化 default Profile 并加载 PageLedger；Electron 启动自动注册 HostBridge
    Agent->>Server: POST /v1/browser/snapshot (browser_tab_id, delta=true)
    Server->>Bridge: HostBridge RPC browser.snapshot (优先路由在线桌面视图；离线才回退 HeadlessPool)
    Bridge-->>Server: 返回无障碍语义树 (密码框掩码脱敏)
    Server-->>Agent: 返回增量 Unified-Diff 快照 (@e1, @e2...)

    Agent->>Server: POST /v1/browser/action (action="click", ref="@e3")
    Server-->>SSE: 推送 browser.agent_cursor (x, y, label)
    Server->>Bridge: HostBridge RPC browser.action
    Bridge-->>Server: 检测到跳转至 https://github.com/login (命中 Passkey / Login 边界)

    Server->>Server: TabMutex 串行加锁：置 control_owner="human", control_epoch += 1, 持久化 PageLedger
    Server-->>SSE: 发射 browser.handoff_required (reason, origin, control_epoch) + 写入对话流单行跳转提示
    Server-->>Agent: 返回 status="handoff_required", control_epoch
    SSE-->>UI: 对话流渲染单行接力跳转条 + BrowserTab 顶部展开 BrowserHandoffBanner

    UI->>UI: 人类在原生 WebContentsView 内完成登录 / Passkey 验证，点击「继续执行」
    UI->>Server: POST /v1/browser/tabs/:id/handoff/resume (action="completed", expected_control_epoch)
    Server->>Server: 校验 expected_control_epoch 匹配 (失配返 409) -> 置 control_owner="agent", control_epoch += 1
    Server-->>SSE: 广播 browser.tab_updated (owner="agent", control_epoch)
    Server->>Agent: 自动向关联会话投递接力完成通知并唤醒新一轮 Run 继续执行
```

---

## 4. 核心领域模型与字段关系

### 4.1 存储结构（SQLite 控制表 + 本地 JSON 页面控制权记录 `PageLedger`）

```mermaid
erDiagram
    BROWSER_PROFILES ||--o{ BROWSER_TABS : "1:N Cookie/Storage 分区隔离"
    SESSIONS ||--o{ BROWSER_TABS : "1:N 会话关联标签"
    PROJECTS ||--o{ BROWSER_TABS : "1:N 项目关联标签"
    BROWSER_TABS ||--|| PAGE_LEDGER_ENTRIES : "1:1 本地持久化 JSON 控制权记录"

    BROWSER_PROFILES {
        string id PK "启动自动初始化 default"
        string name
        string scope_kind "global | project | bot"
        string owner_id "global 时为空"
        string partition_key UK "统一为 persist:ello-profile-{id}"
        string created_at
    }
    BROWSER_TABS {
        string id PK "固定前缀 btab_"
        string session_id FK
        string project_id FK
        string profile_id FK
        string url
        string title
        string host_kind "desktop | headless"
        int is_pinned "置顶保护"
        string last_active_at
    }
    PAGE_LEDGER_ENTRIES {
        string browser_tab_id PK "本地持久化 JSON 主键 (对应 browser_tabs.id)"
        string profile_id
        string opened_by "user 或 bot:{bot_id}"
        int handoff_active "布尔标记: 当前是否处于人工接力态"
        string handoff_inbox_item_id "关联待办项 ID (可空)"
        string control_owner "agent | human"
        int control_epoch "单调递增乐观锁版本号"
    }
```

> **存储形态说明**：`browser_profiles` 与 `browser_tabs` 为 SQLite 表；`PageLedgerEntry` 为服务端本地持久化 JSON 文件记录（启动调用 `ledger.Load()` 恢复标签 `opened_by` 归属、`handoff_active`、`handoff_detection` 与 `control_epoch` 状态；`BrowserTabView.handoff_detection` 随标签视图返回当前接力详情，实时事件 `browser.handoff_required` 同步广播 `reason`、`reason_label`、`origin`、`domain` 与触发 Bot 归属）。动作执行回执中的 `effects` 真实采集 `console_errors`、`dialogs`、`downloads`（结构化 `BrowserDownloadEffect`，包含 `filename`/`url`/`mime_type`/`size_bytes`/`initiated_by_bot_id`/`initiated_by_bot_name`）、`new_tab_ids` 与 `blocked_print`。网页元素批注统一采用前端会话级内存草稿（`BrowserElementComment`）加局部裁剪图随消息直发，不额外落库持久化草稿表。

### 4.2 关键字段与动作枚举

| 字段 / 参数 | 合法取值 | 约束与行为语义 |
| :--- | :--- | :--- |
| `browser_tab_id` | `btab_<id>` | 全链路唯一标签主键；请求体或查询参数仅接受 `browser_tab_id`，非法别名由路由中间件直接拒绝返回 `422` |
| `partition_key` | `persist:ello-profile-<id>` | Electron `session.fromPartition` 与服务端 `browser_profiles` 严格使用同一命名格式；默认初始化 `persist:ello-profile-default` |
| `action` | `goto`, `click`, `fill`, `type`, `select`, `press`, `scroll`, `hover`, `wait`, `upload`, `dialog`, `eval`, `read`, `screenshot`, `snapshot` | 桌面端统一经 `ElectronDebuggerLease`（CDP）串行执行并支持离屏默认 `1280×800` 视口度量与 DevTools detach 恢复：`scroll` 支持 `direction`/`amount`/`value`；`hover` 经 CDP `Input.dispatchMouseEvent` 触发原生 `:hover`；`press` 严格校验目标与焦点后经 `Input.dispatchKeyEvent` 发送按键；`select` 兼容 React 受控组件触发原生 setter 与 `input`/`change`；`dialog` 经 `Page.handleJavaScriptDialog` 支持 `accept`/`dismiss` 与 `extra_args.prompt_text`；`upload` 经 `DOM.setFileInputFiles` / `Page.setInterceptFileChooserDialog` 并执行 `realpath` 敏感路径黑名单校验；`fill`/`type` 支持 `--secret-ref` 仅在最终执行进程经 `stdin` 注入凭据；`screenshot` 支持 `--selector` 区域截图与 `--out <file>` 按扩展名真实编码落盘（`.png` 必写合法 PNG 字节，`0600` 权限）；任何动作或步骤失败均返回非 0 退出码与顶层 `ok: false` |
| `expected_control_epoch` | `int64 >= 0` | `takeover` 与 `resume` 接口显式声明的乐观锁版本号（新建标签初始 `control_epoch = 0`）；与服务端当前 `control_epoch` 不一致时返回 `409 common.revision_conflict` |

### 4.3 核心领域不变量

1. **禁止触碰反爬与验证码红线**：当检测到 CAPTCHA、人机验证门禁（Cloudflare Turnstile / reCAPTCHA / hCaptcha）、Passkey 或 2FA 时，Agent 严禁尝试点击验证框、计算挑战或换缓存绕过，必须 100% 切换至 `handoff_required` 交由人类在可见视图内完成。
2. **本地 `file://` 单次解码与受管目录白名单**：`file://` URL 只允许执行**单次**百分号解码并剥离扩展路径前缀，仅放行已注册项目目录与 `~/.ello/worktrees/` 受管工作树下的静态 `.html`/`.htm` 及同目录静态资源；无条件拦截 `$ELLO_HOME` 下其他目录（`api.token`、SQLite 库、`bots/`、`connector.key`、`run/`）、宿主机 `~/.ssh` / `~/.aws` / `~/.claude` / `~/.codex` / Keychain、目录外符号链接/Junction，并在 Electron `WebContentsView` 层阻断 `file://` 页面向外发起跨源或任意本地路径 `fetch`/`XHR`；`upload` 动作复用同一路径安全校验与敏感文件黑名单。
3. **标签归属、公网面提权围栏与控制权串行互斥**：每张标签的状态变更受 `PageLedger.TabMutex` 串行保护，`opened_by` 严格区分 `"user"`（人类手动打开）与 `"bot:<bot_id>"`（Bot 打开）；若调用方身份为 `RoleAgentRun`（`ert_`），服务端在公开 `/v1/browser/*` 接口硬覆写 `HostControl = false`，禁止 Agent 冒充 `"user"`、创建/删除 Profile、修改或关闭 `opened_by = 'user'` 或其他 Bot 的标签页；`control_owner = 'human'` 期间一切来自 Agent 的 `action` / `batch` 请求直接拒绝。
4. **凭据零回显脱敏**：`--secret-ref` 引用的密码或密钥绝不拼入命令行 `argv`、绝不写入操作回执或错误详情；无障碍语义快照对 `input[type="password"]` 及敏感凭据域强制执行掩码替换。

---

## 5. 跨端接口、SSE 事件与 CLI 契约

### 5.1 统一 `/v1/browser/*` 动作控制面（宿主与 `RoleAgentRun` 共用）

- **`GET /v1/browser/profiles`** / **`GET /v1/browser/tabs`** / **`POST /v1/browser/{open,snapshot,action,batch,close,handoff-resume}`**：
  - 未显式传 `profile_id` 时，服务端按 `Bot 专属 Profile -> Project Profile -> 全局 default Profile` 优先级自动解析，开箱即用。
  - 桌面 `HostBridge` 在线时优先路由至桌面 `WebContentsView`（`host_kind="desktop"`），离线时自动落入无头池（`host_kind="headless"`）。
  - `RoleAgentRun` 调用时自动受限于可见配置档安全字段与本人打开的标签页，硬覆写 `HostControl=false` 并执行 8 处敏感上传路径拦截。
- **`POST /v1/workbench/browser/open`**：
  - 在目标会话分屏打开预览 URL 或工作树本地 `.html`，支持 `reuse_origin` 同源标签复用与 `lease_id` 绑定。

### 5.2 Public Control Plane & HostBridge（供桌面端 / Web UI 调用）

- **Profile 与标签管理**：
  - `GET /v1/browser/profiles`、`POST /v1/browser/profiles`、`GET /v1/browser/profiles/:profile_id`、`DELETE /v1/browser/profiles/:profile_id`
  - `GET /v1/browser/tabs`、`POST /v1/browser/tabs`、`GET /v1/browser/tabs/:browser_tab_id`、`PATCH /v1/browser/tabs/:browser_tab_id`、`DELETE /v1/browser/tabs/:browser_tab_id`
- **快照、动作与人工接力（含 `expected_control_epoch` 契约）**：
  - `GET /v1/browser/tabs/:browser_tab_id/snapshot`
  - `POST /v1/browser/tabs/:browser_tab_id/action`、`POST /v1/browser/tabs/:browser_tab_id/batch`
  - `POST /v1/browser/tabs/:browser_tab_id/handoff/takeover`：请求 `{ expected_control_epoch?: int64, reason?: string }`，成功返回最新 `control_owner="human"` 与递增后的 `control_epoch`（版本失配返 `409`）。
  - `POST /v1/browser/tabs/:browser_tab_id/handoff/resume`：请求 `{ action: "completed" | "cancel", note?: string, expected_control_epoch?: int64 }`，成功将控制权交回并触发会话唤醒。
- **桌面桥接通道（`GET /v1/hosts/bridge` WebSocket）**：
  - Electron 主进程内置 `HostBridgeClient` 默认自动连接本机控制面，处理 `browser.tabs.create`、`browser.tabs.close`、`browser.tabs.navigate`、`browser.tabs.list`、`browser.tabs.cdp_endpoint`、`browser.tabs.set_profile`、`browser.tabs.toggle_devtools`、`browser.snapshot`、`browser.action` 双向 RPC，并同步更新 `Bootstrap` 中的 `desktop_host_online = true`；服务端在 `browser.action` RPC 中完整透传 `extra_args`、`timeout_ms`、`initiated_by_bot_id` 与 `initiated_by_bot_name`。

### 5.3 实时同步事件

- **Session SSE（`GET /v1/sessions/:sid/stream`）**：
  - `browser.agent_cursor`：`{ browser_tab_id, x, y, action, label }`，驱动 `BrowserTab` 渲染实时动作光标；
  - `browser.handoff_required`：`{ browser_tab_id, category, reason, reason_label, origin, domain, initiated_by_bot_id, initiated_by_bot_name, trigger_action, filename?, size_bytes?, control_epoch }`，驱动对话流单行接力提示、`BrowserHandoffBanner` 归属展示及 `BrowserDownloadBanner` 本地下载放行确认条。
- **Global Delta SSE（`GET /v1/events/stream`）**：
  - `browser.tab_updated`：广播标签 URL、标题、`host_kind`、`is_pinned`、`control_owner`、`control_epoch` 与 `bot_id` 作用域变更，确保多窗口、CLI `open`/`close` 同屏视图以及 `takeover`/`resume` 后状态一致。

### 5.4 `ello` CLI 契约

```bash
# 1. 查看可用浏览器 Profile（启动即自带 default Profile，双模支持人类终端与 Agent Run）
ello browser profiles [--scope-kind global|bot|project] [--json|--text]

# 2. 打开网页或受管工作树本地 HTML（桌面在线时直接在用户同屏 BrowserTab 打开）
ello browser open 'http://127.0.0.1:5173' [--profile-id default] [--title '本地预览'] [--pinned] --json
ello space browser open './design/prototype.html' --split right --reuse-origin --json

# 3. 获取增量无障碍语义快照或页面/区域截图（省略 --tab-id 时自动默认当前会话最近活跃的打开标签页；--out .png 保证写入真实 PNG 字节）
ello browser snapshot [--tab-id btab_01JFD...] --delta=true --interactive-only=true --compact=true --json
ello browser screenshot [--tab-id btab_01JFD...] [--out './page.png'] [--selector '<css>'] --json

# 4. 执行单步或批量自动化操作（支持 --secret-ref、scroll --direction/--amount、dialog --prompt-text、wait --ms、screenshot --selector --out 与 upload）
ello browser action --tab-id btab_01JFD... --action click --ref '@e4' --timeout-ms 15000 --json
ello browser action --tab-id btab_01JFD... --action scroll --direction down --amount 600 --json
ello browser action --tab-id btab_01JFD... --action fill --ref '@e2' --secret-ref 'env:TEST_ACCOUNT_PWD' --json
ello browser action [--tab-id btab_01JFD...] --action screenshot [--selector '#card'] --out './page.png' --json
ello browser action --tab-id btab_01JFD... --action dialog --value 'accept' [--prompt-text '确认文本'] --json
ello browser action --tab-id btab_01JFD... --action upload --selector 'input[type=file]' --value '/path/to/file.pdf' --json
ello browser batch --tab-id btab_01JFD... --steps-json '[{"action":"click","ref":"@e1"},{"action":"wait","value":"500"}]' --bail=true --json

# 5. 查询标签列表、恢复人工接力或关闭 Agent 自建标签
ello browser tabs [--session-id <sid>] --json
ello browser handoff-resume --tab-id btab_01JFD... --action completed [--expected-control-epoch 1] [--note '已完成 Passkey 登录'] --json
ello browser close --tab-id btab_01JFD... [--force] --json
```

---

## 6. 关键设计取舍

1. **桌面 `HostBridge` 优先同屏联动、离线才退回无头池**：如果 `ello browser *` 始终在看不见的后台无头浏览器里跑，遇到登录或二次验证时人类根本无法插手。默认打通本机桌面 `WebContentsView` 同屏操控，使“平时看 Agent 自动点、遇认证墙人类原地接手点两下再交回去”真正跑通，无头池仅作为纯服务端无桌面环境下的兜底。
2. **网页元素批注采用前端内存草稿加局部裁剪图直发**：UI 视觉走查是典型的高频即圈即发动作，把元素裁剪截图和 CSS 选择器直接随当轮用户消息送入多模态上下文，既省去了前后端维护草稿 CRUD 同步表的复杂度，又能让全部四套引擎立即看懂局部截图与目标节点。
3. **增量语义树快照（`@e1` + `--delta`）优先于连续全屏截图驱动**：全屏图片多轮往返既慢又消耗大量视觉 Token；默认用紧凑无障碍语义树及其 Unified Diff 驱动常规点击与填表，仅在视觉样式核验或人类圈选批注时按需传递截图。
