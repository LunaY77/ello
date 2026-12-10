# 浏览器自动化、双宿主路由与人工接力（Browser & HostBridge）

> **Agent 速查卡**
> - **源码入口**：`python/packages/ello/src/ello/services/browser/`（`service.py`、`driver.py`、`snapshot.py`、`action_executor.py`、`batch_executor.py`、`ledger.py`、`handoff.py`、`headless_pool.py`、`guards.py`）与 `services/host_bridge/`（`bridge.py`、`registry.py`、`router.py`）、`api/v1/{browser,browser_ws}.py`
> - **关键数据表 / API**：`browser_profiles`、`browser_tabs`、`page_annotations` + `$ELLO_HOME/browser/ledger.json`；HTTP 见 `docs/openapi.json`（`/v1/browser/*`），桌面宿主桥接为 **`WS /v1/hosts/bridge`**
> - **不可违反的边界**：全仓标签页标识统一使用 **`browser_tab_id`**（严禁 `browser_page_id`）；Bot 严禁越权关闭 `opened_by == "user"` 的用户标签页；命中登录/2FA/CAPTCHA/支付等 18 类场景必须立即暂停进入人工接力，严禁绕过；控制权交接强依赖单调递增 `control_epoch` 防竞态覆写
> - **核心验证命令**：`cd python && uv run pytest tests/unit/services/browser/ -q`

---

## 1. 双宿主执行路由：`ExecutionHostRouter`

**防什么事故**：用户坐在桌面 App 前时，希望直接在右侧内置浏览器里盯着 Agent 点按钮，并能随时接管登录；而半夜跑的定时巡检工作流或关闭桌面端后的纯服务端部署没有桌面窗口——如果硬绑桌面端，后台任务就会全部挂掉；如果桌面 GUI 动作（`computer_*`）在无桌面时默默假装成功，则会误导模型。

`ExecutionHostRouter`（`services/host_bridge/router.py`）对两类能力采用明确区分的路由策略：

1. **`browser_*`（桌面优先 + 无头同构降级）**：
   - 若请求来自后台工作流（`is_background_workflow=True`），或会话目标显式设为 `headless` / `cloud` → 直接路由至服务端内置的 **`HeadlessBrowserPool`**；
   - 否则在 `ExecutionHostRegistry` 中查找具备 `webview_browser` 能力的在线桌面宿主（通过 `WS /v1/hosts/bridge` 接入的 Electron `WebContentsView`）；在线则走 **`desktop`**，离线则无缝降级为 **`headless`**。
2. **`computer_*`（离线诚实报错）**：
   - 本机原生桌面 GUI 操控无法在无头环境模拟；当没有在线桌面宿主时，绝不静默伪造，直接抛出 **`503 DESKTOP_HOST_UNAVAILABLE`**。

---

## 2. 数据持久层（3 张表）与 `PageLedger` 归属账本

浏览器域由 3 张数据库表（`models/browser.py`）加 1 份原子落盘账本协同维护：

| 存储 | 标识 / 路径 | 核心职责 |
| :--- | :--- | :--- |
| `browser_profiles` | `bprof_<ULID>` | 持久化登录态与 Cookie 配置档，支持 `global` / `project` / `bot` 三级作用域 |
| `browser_tabs` | `btab_<ULID>` | 标签页元数据、当前 URL/标题、宿主类型（`desktop`/`headless`）、置顶与控制权状态 |
| `page_annotations` | `pann_<ULID>` | 用户在页面上画的视觉批注（`intent: change | question`、`priority: low | normal | high`、`status: draft | sent | resolved`）；写入强制校验 `payload_json["anchor"]` 包含 `{kind, uri, quote?, selector?, rect?}` |
| `$ELLO_HOME/browser/ledger.json` | `services/browser/ledger.py` | 原子写（临时文件 + `fsync` + `os.replace`）的轻量归属账本，记录每个 `browser_tab_id` 的 `opened_by`、`handoff_active`、`control_owner`、`control_epoch`，防止 Bot 误关用户手工打开的标签页（越权关闭抛 `TabOwnershipError`） |

---

## 3. 增量快照（`--delta` + `@e1`）、虚拟光标与批量动作

**防什么事故**：直接把整张网页的原始 HTML DOM 塞给大模型，动辄消耗 30,000+ Token，既贵又慢；而纯靠 CSS 选择器点击，遇到动态类名页面极易点偏。

- **语义可访问性快照与 `--delta`（`snapshot.py`）**：将页面可交互元素压缩为简洁的语义树，并为每个可交互节点分配短引用 **`@e1`、`@e2`...**；后续操作开启 `--delta` 时仅返回相比上一帧变化的节点差异，大幅省 Token。
- **批量执行（`batch_executor.py`）**：支持 `ello browser batch` 一次下发多步动作（如 `click` → `fill` → `press`），配合 `--bail` 遇错即停，减少往返 RTT。
- **实时虚拟光标**：Agent 每次移动/点击时经通道二 Session SSE 广播 `browser.agent_cursor`（含 `browser_tab_id`、`x`、`y`、`action`、`label`），桌面端在 `WebContentsView` 上实时渲染跟随光标，让用户一眼看清 Agent 正在点哪里。

---

## 4. 安全红线、18 类人工接力与 `control_epoch` 原子接管

**防什么事故**：Agent 在网页上遇到登录框、2FA 验证码、Passkey、CAPTCHA 或支付确认页时，如果自己乱点或试图绕过，轻则锁账号、重则造成资金损失；而当用户接管页面手动输入密码时，如果后台刚好有一个延迟到达的 Agent `click` 指令继续打进来，就会发生“人机抢鼠标”的并发竞态。

### 三道安全护栏

1. **L3 密钥库与凭据红线（`guards.py`）**：严禁浏览器驱动读取系统密钥链、浏览器本地密码库文件或注入敏感凭据路径。
2. **外站写操作审批（`browser_write`）**：`PermissionEngine` 区分本机 `localhost` 写（L1）与外站写（L2，需经 `inbox_items` `kind="browser_write"` 审批）。
3. **18 类人工接力检测器（`handoff.py` `HandoffDetector`）**：在导航、快照与动作响应中持续检测 URL、DOM 文本与信号键，覆盖 Passkey/WebAuthn、OAuth/SSO、2FA/OTP、CAPTCHA、支付结算、隐私授权等 **18 类场景**。一旦命中：
   - 标签页立即进入 `paused_for_handoff`，将 `control_owner` 切给 `"human"` 并递增 **`control_epoch`**；
   - 同步创建一条 `inbox_items`（`kind = "browser_handoff"`）并通过 Session SSE 广播 `browser.handoff_required`；
   - **原子 `control_epoch` 护栏**：所有来自 Agent 的后续动作请求都携带或比对当前 `control_epoch`；只要 `control_owner == "human"` 或 `epoch` 已过期，动作立即被拒绝，彻底杜绝人机抢焦点。用户完成登录/验证后点击 Resume（或调用 `ello browser handoff-resume`），`control_epoch` 再次递增并将控制权交还 `"agent"`。

### 浏览器自动化与人工接力时序

```mermaid
sequenceDiagram
    participant Bot as "Agent (ello browser CLI)"
    participant Bridge as "Internal Bridge (/internal/v1/browser/{action})"
    participant Router as "ExecutionHostRouter"
    participant Host as "Desktop HostBridge (WS /v1/hosts/bridge)"
    participant Handoff as "HandoffDetector / PageLedger"
    participant Human as "人类用户 (Desktop + Inbox)"

    Bot->>Bridge: "ello browser action --tab-id btab_1 --action click --ref @e1"
    Bridge->>Router: "resolve_browser_route() -> desktop (或降级 headless)"
    Router->>Host: "JSON-RPC 2.0 转发动作 + 广播 browser.agent_cursor"
    Host-->>Handoff: "返回页面状态 (命中 2FA / 登录 / CAPTCHA)"
    Handoff->>Handoff: "control_owner='human', control_epoch += 1, handoff_active=True"
    Handoff-->>Human: "落盘 inbox_items(browser_handoff) + 推送 browser.handoff_required"
    Note over Human: 用户在桌面 WebContentsView 手动完成验证 (期间任何旧 epoch 的 Agent 动作全部被拒)
    Human->>Handoff: "点击 Resume (POST /v1/inbox/{id}/resolve 或 handoff-resume)"
    Handoff->>Handoff: "control_owner='agent', control_epoch += 1, handoff_active=False"
    Handoff-->>Bot: "返回恢复结果 -> Agent 继续后续步骤"
```

### 浏览器控制权状态机

```mermaid
stateDiagram-v2
    [*] --> agent_controlled : "创建标签页 (control_owner='agent', epoch=0)"
    agent_controlled --> paused_for_handoff : "命中 18 类 Handoff 检测 (epoch += 1, owner='human')"
    agent_controlled --> human_takeover : "用户主动接管标签页 (epoch += 1, owner='human')"
    paused_for_handoff --> agent_controlled : "用户完成验证点击 Resume (epoch += 1, owner='agent')"
    paused_for_handoff --> closed : "用户取消接力并关闭标签页"
    human_takeover --> agent_controlled : "用户交还控制权 (epoch += 1, owner='agent')"
    agent_controlled --> closed : "关闭标签页 (仅允许关闭非 user 或 force)"
    closed --> [*]
```
