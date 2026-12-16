# 受管浏览器、宿主桥接与无状态节点（Browser, HostBridge & `ello-node`）

> **Agent 速查卡**
> - **源码入口**：`server/biz/service/automation/`（`browser_*.go`、`computer_*.go`）、`server/biz/service/hostbridge/`（`bridge*.go`、`router.go`、`registry*.go`、`node_*.go`、`policy.go`、`pathguard.go`）、`server/cmd/ello-node/`（`main.go`、`commands.go`）
> - **关键数据表 / API**：`browser_profiles`、`browser_tabs`、`page_annotations`、`paired_devices`、`pairing_sessions`；HTTP 契约见 `docs/openapi.json`（`/v1/browser/*`、`/v1/hosts/*`）；双向桥接隧道为 **`WS /v1/hosts/bridge`**
> - **不可违反的边界**：标签页主键统一使用 **`browser_tab_id`**；Bot 严禁越权关闭用户手动打开的标签页；命中登录、2FA、CAPTCHA 或支付等人工接力场景必须立即暂停并递增 `control_epoch` 交由人工处理；`ello-node` 二进制严禁依赖 SQLite、GORM、Hertz 或 `server/biz/dal/`
> - **核心验证命令**：`cd server && CGO_ENABLED=0 go test -count=1 ./biz/service/automation/... ./biz/service/hostbridge/... ./cmd/ello-node/...`

---

## 1. 宿主路由架构：`hostbridge.Router`

Ello 将实际执行能力抽象为通过 `WS /v1/hosts/bridge` 接入的在线宿主节点（包括本机 Electron 40 桌面端与远端无状态执行节点 **`ello-node`**），由 `server/biz/service/hostbridge/router.go` 统一路由：

1. **浏览器操作（`browser_*`：桌面优先 + 无头兜底）**：
   - 后台工作流（`is_background_workflow = true`）或显式指定无头模式时，直接路由至服务端内置的 `HeadlessBrowserPool`（`browser_headless_pool.go`）；
   - 否则优先查找在线且声明 `webview_browser` 能力的桌面宿主（Electron `WebContentsView`），在线时实时联动桌面端可视化浏览器，离线时无缝回退至无头浏览器池。
2. **桌面 GUI 操作（`computer_*`：离线诚实报错）**：
   - 原生窗口操控（`computer_service.go`、`computer_guardrails.go`、`computer_action_exec.go`）无法在无头环境模拟；当没有在线桌面宿主时直接返回 **`503 DESKTOP_HOST_UNAVAILABLE`**，绝不伪造成功结果。
3. **跨主机远端执行（`--on <host>`）**：
   - 指定目标节点时严格按 `host_id` 定向投递至对应已配对的 `ello-node`，节点离线时直接拒绝执行，不静默漂移到其他主机。

```mermaid
flowchart LR
    Agent["Agent / 前端请求"] --> Router["hostbridge.Router"]
    Router -->|"browser_* (桌面在线)"| Desktop["Electron Desktop Host\n(WS /v1/hosts/bridge · WebContentsView)"]
    Router -->|"browser_* (后台工作流/桌面离线)"| Headless["HeadlessBrowserPool\n(控制面内置无头池)"]
    Router -->|"computer_* (桌面在线)"| Desktop
    Router -->|"computer_* (无桌面宿主)"| Err503["503 DESKTOP_HOST_UNAVAILABLE"]
    Router -->|"远端执行 (--on host_id)"| Node["ello-node 无状态执行节点\n(WS /v1/hosts/bridge · PTY/FS/Proc)"]
```

---

## 2. 受管浏览器持久层、增量快照与人工接力

### 2.1 数据模型与归属管理

| 存储 | 标识 / 模块 | 核心职责 |
| :--- | :--- | :--- |
| `browser_profiles` | `bprof_<ULID>` | 持久化登录态与 Cookie 配置档，支持 `global` / `project` / `bot` 作用域 |
| `browser_tabs` | `btab_<ULID>` | 标签页 URL、标题、宿主类型（`desktop`/`headless`）、置顶与控制权元数据 |
| `page_annotations` | `pann_<ULID>` | 页面可视化批注（锚点定位、意图、优先级与状态流转） |
| `browser_ledger.go` | 原子落盘归属记录 | 维护每个 `browser_tab_id` 的 `opened_by`、`handoff_active`、`control_owner` 与单调递增 **`control_epoch`**，拦截 Bot 误关用户标签页 |

### 2.2 语义快照（`--delta` + `@e1`）、虚拟光标与批量操作

- **语义可访问性快照（`browser_snapshot.go`）**：把网页可交互元素提炼为紧凑语义树并分配短引用 `@e1`、`@e2`...；启用 `--delta` 时仅输出相对上一帧的变化节点，大幅节省上下文 Token。
- **批量执行（`browser_batch.go`）**：支持通过 `ello browser batch` 一次下发多步动作，配合遇错即停降低往返延迟。
- **实时虚拟光标**：Agent 每次点击/输入都通过单会话 SSE 广播 `browser.agent_cursor`（含 `browser_tab_id` 与坐标），桌面端在 `WebContentsView` 上实时渲染跟随光标。

### 2.3 安全护栏与 `control_epoch` 原子人工接力（`browser_guards.go`、`browser_handoff.go`）

1. **凭据与敏感路径隔离**：禁止浏览器驱动读取系统密钥链或浏览器本地密码库文件；外站高影响写操作需走 `inbox_items(kind="browser_write")` 审批。
2. **人工接力检测与防抢焦点**：当导航、快照或动作命中 Passkey/WebAuthn、OAuth/SSO、2FA/OTP、CAPTCHA、支付结算或隐私授权等场景时：
   - 立即将标签页置为 `paused_for_handoff`，把 `control_owner` 切给 `"human"` 并递增 **`control_epoch`**；
   - 落库 `inbox_items(kind="browser_handoff")` 并向单会话 SSE 推送 `browser.handoff_required`；
   - 人工操作期间，任何携带旧 `control_epoch` 或在 `control_owner == "human"` 期间到达的 Agent 动作一律被拒绝；人工完成验证点击 Resume（或调用 `ello browser handoff-resume`）后，再次递增 `control_epoch` 并将控制权交还 `"agent"`。

```mermaid
sequenceDiagram
    participant Bot as "Agent (ello browser)"
    participant Auto as "Automation Service & Handoff"
    participant Host as "Desktop HostBridge (WS /v1/hosts/bridge)"
    participant Human as "人类用户 (Desktop + Inbox)"

    Bot->>Auto: "ello browser action --tab-id btab_1 --action click --ref @e1"
    Auto->>Host: "JSON-RPC 2.0 转发动作 + 广播 browser.agent_cursor"
    Host-->>Auto: "返回页面状态 (命中 2FA / 登录 / CAPTCHA)"
    Auto->>Auto: "control_owner='human', control_epoch += 1, handoff_active=true"
    Auto-->>Human: "落盘 inbox_items(browser_handoff) + 推送 browser.handoff_required"
    Note over Human: 用户在桌面端完成验证（期间旧 epoch 的 Agent 动作全部拒绝）
    Human->>Auto: "点击 Resume (resolve / handoff-resume)"
    Auto->>Auto: "control_owner='agent', control_epoch += 1, handoff_active=false"
    Auto-->>Bot: "返回恢复状态 -> Agent 继续执行"
```

```mermaid
stateDiagram-v2
    [*] --> agent_controlled : "打开标签页 (owner='agent', epoch=0)"
    agent_controlled --> paused_for_handoff : "命中人工接力 (epoch += 1, owner='human')"
    agent_controlled --> human_takeover : "用户主动接管 (epoch += 1, owner='human')"
    paused_for_handoff --> agent_controlled : "人工完成并 Resume (epoch += 1, owner='agent')"
    paused_for_handoff --> closed : "取消并关闭标签页"
    human_takeover --> agent_controlled : "交还给 Agent (epoch += 1, owner='agent')"
    agent_controlled --> closed : "关闭标签页 (校验归属权限)"
    closed --> [*]
```

---

## 3. 无状态跨主机执行节点：`ello-node`

`server/cmd/ello-node/` 与 `server/biz/service/hostbridge/node_*.go` 实现轻量、无状态的远端执行节点：

- **严格物理隔离**：编译时零 SQLite、零 GORM、零 Hertz、零 `server/biz/dal/` 依赖（由 `bash server/script/check_arch.sh` 强制校验），并且**不打包进 Electron `extraResources`**，面向独立服务器/工作站按需部署。
- **内置子命令（支持 `--json`）**：
  - `ello-node join <pairing-uri>`（别名 `pair`）：使用控制面签发的一次性配对 URI 完成设备注册并保存节点本地配置；
  - `ello-node start`：建立到控制面 `WS /v1/hosts/bridge` 的双向 JSON-RPC 2.0 长连接，接受远端命令执行、受沙箱保护的文件操作（`node_executor_fs.go`、`pathguard.go`）与子进程管理（`node_executor_proc.go`、`pkg/proc`）；
  - `ello-node status` / `doctor` / `probe` / `version`：查询节点连接状态、能力清单与健康诊断。
- **执行策略与产物中转**：节点侧执行严格受 `hostbridge/policy.go` 路径与命令策略约束，大文件产物可通过专用路由 `POST /v1/hosts/:host_id/artifacts`（独立请求体上限覆写）安全中转。
