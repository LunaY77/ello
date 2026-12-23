# 启动托管、连接配对与多机节点规范

## 1. 业务背景与概念边界

用户启动 Ello 桌面端或跨多台设备协同工作时，系统提供零配置开箱即用的本机控制面托管，并支持通过一次性加密配对安全接入远端常驻主机（如家庭服务器或云主机），在断网抖动、设备吊销与跨机切换时保证界面现场不丢失、缓存不串台。

在多进程与多机拓扑上，三类运行角色职责清晰正交：
- **控制面主脑（`ello-server`）**：唯一持有 `ello.db`（SQLite WAL）与会话 `.v4.jsonl` 正文的有状态守护进程，统一默认数据目录 `~/.ello` 与默认端口 **`18421`**。
- **界面投影端（Electron / Web / `ello` CLI）**：无业务状态的控制面消费方；本机通过 `~/.ello/run/server.json` 自动发现或拉起内置 `ello-server`，远端通过 `ello://pair?v=1` 换发独立设备令牌（`role = ui_client`）接入，并自动建立本机 `HostBridgeClient` 连接实现桌面端与控制面同屏联动。
- **无状态执行节点（`ello-node`）**：零数据库、零 HTTP 框架依赖的跨主机执行代理（`role = execution_node`），通过 WebSocket `HostBridge` 反向连入主脑，就近执行远端机器的 Shell、PTY 与文件操作。

**功能范围**：
- **当前覆盖**：Electron 内置 `ello-server` 自动发现与托管拉起、`~/.ello` 与 `18421` + `run/server.json` 发现协议、0-Bot 极简就绪卡、`ConnectScreen` 与 `ello://pair?v=1` Ed25519 挑战签名配对、`401` / WebSocket `4401` 在线吊销踢线、左侧栏底部主机切换器（`chrome-host-switcher`）`/healthz` 并发轻探与无串台切机、断线原地保活重连、桌面防休眠（`keep_awake`）与二次按键退出守卫（`quit_hold`），以及 `ello-node` 反向桥接接入边界。
- **明确边界**：不支持公网明文 `http://` 远端连接、不设云端账号密码注册中心、不在 `ello-node` 挂本地分片数据库或跨主脑分布式事务、不同步多桌面主窗并开。

---

## 2. 界面布局与交互主链路

### 2.1 冷启动自动托管、配对连接页与 0-Bot 画布就绪卡

![连接与配对页：顶部展示本机服务快捷入口，主路径实时解析 ello://pair 配对链接的主机端点、角色标签与公钥指纹，底部提供手动填写地址与 Token 折叠区](./assets/p01-connect-screen-pairing.png)

1. **桌面端零配置自动进场（本机默认路径）**：
   - Electron 主进程启动后由 `ManagedElloServerSupervisor` 优先读取 `$ELLO_HOME/run/server.json`（默认 `~/.ello/run/server.json`，Windows 为 `%USERPROFILE%\.ello\run\server.json`），校验 `pid` 进程存活并探测 `GET <url>/healthz`。
   - 若本机服务已存活，主进程直接通过受控代理通道读取 `$ELLO_HOME/api.token`（明文令牌永不离开主进程，不写入渲染层存储）静默进入工作台，并自动向本机 `/v1/hosts/bridge` 建立 `HostBridgeClient` 双向连接；若本机未运行或 `pid` 已失效，主进程继承用户登录 Shell `PATH` 自动拉起随包内置的 `ello-server serve --addr 127.0.0.1:18421 --data-dir ~/.ello --ready-file <tmp>`，就绪后直接进入工作台。
   - 仅当本机服务不可达、当前运行于纯浏览器 Web 模式、或用户在侧栏/设置中主动点击「+ 添加主机」时，才渲染 `ConnectScreen`。
2. **0-Bot 极简就绪卡（零强制拦截）**：
   - 首次连入控制面且尚未创建任何 Bot 时，首页 `/` 的 `AllBotsCanvas` 不弹出全屏模态向导，也不展示空分组标题；在画布中央居中呈现极简圆角纸面就绪卡（「还没有 Bot」+ 主按钮「创建第一个 Bot」），点击直接唤起 `NewBotDialog`，同时左侧栏与全局设置入口完全开放。
3. **添加远端主机与 `ello://pair?v=1` 配对（上图）**：
   - **本机快捷入口**：当探测到本机服务可用时，卡片顶部显示带绿点与监听地址的「本机服务」一行入口，点击即可直连本机主脑。
   - **主路径（配对链接）**：在「粘贴配对链接」输入框粘入 `ello://pair?v=1&...` 后，客户端即时离线解析并在下方展示目标主机端点、角色胶囊（「客户端」或「执行节点」，粘贴节点码到界面端时即时报错提示角色不匹配）与公钥指纹 `fp:`；点击「连接」生成 128-bit 随机 `challenge` 提交换发并完成 Ed25519 服务端验签。
   - **次级路径（手动连接）**：展开底部「手动填写地址与 Token」折叠区（`CollapsibleRegion`），填入服务端地址与 Bearer Token，前端先请求 `GET /v1/health` 核验连通与鉴权通过后才写入主机书签。
   - **传输安全校验**：非回环远端地址仅放行 `https://` 或受信任私网（Tailscale `100.64.0.0/10`、`*.ts.net` 与 RFC1918 局域网）`http://`，公网明文 `http://` 在客户端与 CLI 传输层直接拒绝。

### 2.2 侧栏底部主机切换器、断线保活与 401 吊销恢复

![多主机切换浮层与侧栏底栏实时连接态：位于推开式左侧栏最底部，保存多台主脑书签并在展开时并发轻探在线状态](./assets/p01-host-switcher-multihost.png)

1. **左下角主机切换器与真实 `/healthz` 轻探（上图左下）**：
   - 推开式左侧栏（`LiveAppSidebar`）最底部固定主机切换按钮（位于多供应商额度入口下方），收起态仅展示 `7px` 状态圆点，展开态展示实时状态点、主机名与展开箭头。
   - 点击展开主机书签列表时，对所有非当前激活主机并发发起 `GET <host>/healthz` 轻探（`1.5s` 超时，关闭弹层时通过 `AbortController` 立即中止在途探测）：探测中显示琥珀点「探测中」，`200 OK` 显示绿点「在线」，超时或拒绝连接显示红点「离线」，彻底避免未激活主机常亮假在线状态。
   - 切换至另一台主机书签时：立即中止当前主机的 Global SSE、Per-Session SSE 与 WebSocket 连接 → 销毁旧主机独立 `QueryClient` 内存缓存 → 切换激活 `SavedHostProfile` 并拉取新主机 `GET /v1/bootstrap`（以 `bootstrap.latest_change_seq` 作为增量同步起始位点，避免从 `0` 重放）。
2. **断线原地保活 vs 首次离线页**：
   - **首次建连失败**：尚未拿到首屏 `bootstrap` 时断网或遇 `503` 排水停机，`ConnectionGate` 展示单色离线重试页（显示当前重试轮次、倒计时秒数、「立即重试」与「更改连接」）。
   - **已连通后断线**：不切回 `ConnectScreen`，完整保留当前长对话、输入框草稿与分屏工作台现场；在会话视图顶部挂载单行 `ConnectionBanner`（首页 `AllBotsCanvas` 顶部挂载中性纸面 `all-bots-offline-banner`），按指数退避自动重连并支持一键「立即重试」，窗口切回前台时即时触发重连，恢复后通过 `GET /v1/events/changes?after=<last_seq>` 无损补齐增量。
3. **`401` / `4401` 设备吊销即时拦截卡（`RevokedUnauthorizedCard`）**：
   - 当某台设备在主脑被管理员吊销，在线 WebSocket 立即收到关闭码 **`4401`**、后续 HTTP 请求返回 **`401 UNAUTHORIZED`**。
   - 客户端立刻停掉自动重连，从主进程 `DesktopTokenStore`（或 Web `sessionStorage`）清除该主机失效令牌，并切换为纯单色 `.security-surface` 吊销卡（零大面积红/琥珀铺底），清晰列出主机地址与设备信息，提供 **「重新配对」**（携带 `replaceProfileId` 原位更新当前主机凭据）与 **「切换其他主机」/「返回连接页」** 出口。
4. **健康诊断与桌面驻留开关**：
   - 客户端每 `15s` 轮询 `GET /v1/health` 同步健康快照，并在 `/settings/status` 呈现详细诊断。
   - 连入主机后，`bootstrap.settings` 中的 `keep_awake`（通过 Electron `powerSaveBlocker` 的 `prevent-display-sleep` 阻止长跑任务期间息屏休眠）与 `quit_hold`（通过 `QuitHoldGuard` 拦截首次退出并在 `1200ms` 窗口内弹轻提示要求二次按下 `⌘Q` / `Ctrl+Q`）实时同步至 Electron 主进程生效。

---

## 3. 状态流转与端到端调用时序

### 3.1 客户端连接与鉴权生命周期状态机

```mermaid
stateDiagram-v2
    [*] --> discovering: 应用启动
    discovering --> bootstrapping: 命中 run/server.json 或托管拉起内置 ello-server
    discovering --> unconfigured: 无有效本机实例且无已存主机凭据

    unconfigured --> pairing_exchange: 提交一次性配对码 URI
    unconfigured --> bootstrapping: 手动填入 URL + Token 并探活通过
    pairing_exchange --> bootstrapping: Ed25519 验签通过并写入主进程安全存储
    pairing_exchange --> unconfigured: 配对码过期 / 角色不符 / 签名校验失败 / 429

    bootstrapping --> live: GET /v1/bootstrap 成功并建立 Global SSE
    bootstrapping --> initial_offline: 网络不可达 / 503 服务排水
    bootstrapping --> revoked_401: 返回 HTTP 401

    initial_offline --> bootstrapping: 指数退避到期或点击立即重试
    initial_offline --> unconfigured: 点击更改连接

    live --> reconnecting_in_place: SSE/健康检查断连 (保留界面现场与草稿)
    reconnecting_in_place --> live: 重连成功并通过 /v1/events/changes 补齐增量
    live --> degraded: /v1/health 报告 draining 或子系统异常
    degraded --> live: 子系统恢复正常

    live --> revoked_401: 收到 WS 4401 踢线或 HTTP 401
    reconnecting_in_place --> revoked_401: 重连返回 HTTP 401
    revoked_401 --> pairing_exchange: 点击重新配对 (原位更新书签)
    revoked_401 --> bootstrapping: 切换至其他有效主机书签
```

### 3.2 `ello://pair` Ed25519 配对换发与在线 `4401` 吊销时序

```mermaid
sequenceDiagram
    participant Admin as 主脑管理端 (UI / Public API)
    participant Server as ello-server (DeviceAuthService)
    participant DB as SQLite (pairing_sessions / paired_devices)
    participant Remote as 新接入设备 (Electron / ello-node)

    Admin->>Server: POST /v1/pairing/codes (role=ui_client, label, ttl_seconds)
    Server->>Server: 确保 server_identity.json Ed25519 密钥对已初始化
    Server->>DB: 写入 pairing_sessions (仅存 SHA-256 code_hash, expires_at)
    Server-->>Admin: 返回 ello://pair?v=1&e=...&c={code}&fp={ed25519_fp}&r=u&x={exp}

    Remote->>Remote: 离线校验 URI 格式、角色 r=u、过期时间 x，生成随机 challenge
    Remote->>Server: POST /v1/pairing/exchange (code, challenge, device_name, platform)
    Server->>Server: IP 滑动窗口限流校验 (60s <= 5 次) + 单事务消费一次性 code_hash
    Server->>DB: 更新 pairing_sessions.consumed_at + 插入 paired_devices (仅存 token_hash)
    Server-->>Remote: 返回 device_id, device_token(ello_dev_*), server_public_key, challenge_signature

    Remote->>Remote: 校验公钥指纹 == URI fp 且 Ed25519 Verify(challenge_signature) 通过
    Remote->>Remote: 将 device_token 存入主进程 safeStorage (或 node.json 0600)
    Remote->>Server: GET /v1/bootstrap + POST /v1/auth/stream-ticket + 建立 SSE / WS

    Note over Admin,Remote: 后续管理员在线吊销该设备
    Admin->>Server: DELETE /v1/devices/:device_id
    Server->>DB: WriteTx 置 paired_devices.revoked_at 并写 change_events
    Server->>Server: 递增 revocationGen + 写入防复活墓碑 + 剔除 activeCache
    Server-->>Remote: 立即关闭活跃 SSE 流 & 向活跃 WS 发送 Close 4401 (device_revoked)
    Remote->>Remote: 停掉重连定时器、清除本地失效令牌、展示 RevokedUnauthorizedCard
```

---

## 4. 核心领域模型与字段不变量

### 4.1 实体与本地运行文件关联结构

```mermaid
erDiagram
    PAIRED_DEVICES ||--o| PAIRING_SESSIONS : "1:1 由一次性配对会话换发"
    PAIRED_DEVICES {
        string id PK "dev_* 前缀唯一标识"
        string name "设备可读名称"
        string role "ui_client | execution_node"
        json scopes_json "授予的权限域列表"
        string token_hash "HMAC-SHA256(server_pepper, raw_secret)"
        string token_prefix "设备 ULID 截取的 8 字符非敏感前缀"
        string platform "macos | windows | linux | android | web"
        string public_key "节点可选公钥"
        string host_id "execution_node 绑定的稳定主机 ID"
        string last_seen_at "60s 节流刷新的最近活跃时间"
        string revoked_at "非空表示已吊销"
        string last_ip "最近接入来源 IP"
    }
    PAIRING_SESSIONS {
        string id PK "pair_* 前缀唯一标识"
        string code_hash UK "128-bit 一次性配对码 SHA-256"
        string role "ui_client | execution_node"
        string label "可选设备备注"
        string transport_hint "direct | relay"
        string expires_at "UTC RFC3339 过期时间"
        string consumed_at "非空表示已单次消费"
        string consumed_by_device_id FK "换发生成的设备 ID"
    }
    APP_SETTINGS {
        string key PK "单行主键 global"
        json value_json "全局配置 JSON (keep_awake, quit_hold 等)"
        int revision "乐观锁版本号"
        string updated_at "更新时间"
    }
```

### 4.2 本机运行目录（`$ELLO_HOME`，默认 `~/.ello`）关键发现与凭据文件

| 相对路径 | 权限 | 生成与消费方 | 核心字段与职责 |
| :--- | :---: | :--- | :--- |
| `run/server.json` | `0600` | `ello-server` 监听成功后原子发布；Electron 主进程与 `ello` CLI 读取 | `{ "url": "http://127.0.0.1:18421", "pid": 41026, "started_at": "..." }`；仅在绑定回环/通配地址时发布可直连回环 URL |
| `api.token` | `0600` | `ello-server` 首次启动原子生成；本机 Electron 主进程与 `ello` CLI 读取 | 本机管理员主令牌（永不随网络广播，支持 `--token` 临时覆盖） |
| `server_identity.json` | `0600` | `ello-server` `ServerIdentityStore` 独占初始化（带符号链接/Junction 防御） | `{ "version", "server_id", "server_name", "server_pepper_b64", "ed25519_private_key_b64", "ed25519_public_key_b64", "created_at" }`（公钥指纹 `fingerprint` 由运行期动态派生不落盘），用于令牌 HMAC 加盐与 `ello://pair` Ed25519 身份锚定 |
| `node.json` | `0600` | `ello-node join` 配对落盘；`ello-node start` 读取 | 保存远端主脑 URL、`server_fingerprint`、`host_id`、`device_id`、`device_token` 与声明能力集 |
| `node-jobs.json` | `0600` | `ello-node` 本地进程组租约记录 | 记录节点托管中的子进程 PID/PGID/Job Object，供节点重启后孤儿清理 |

### 4.3 `ello-node` 无状态执行节点职责边界

| 维度 | `ello-server`（控制面主脑） | `ello-node`（无状态执行节点） |
| :--- | :--- | :--- |
| **二进制依赖边界** | 完整 `biz/`、`dal/`（SQLite WAL）、公开/内部双 Hertz、四引擎调度器 | 禁止 import `biz/dal`、GORM、SQLite 或 Hertz（由 `server/script/check_arch.sh` 强制校验） |
| **持久化状态** | 持有全部控制表与会话 `.v4.jsonl` | 仅持有本地 `node.json` 配对配置与 `node-jobs.json` 进程租约，零业务数据落盘 |
| **支持的能力标签** | 全局编排与策略判定 | `linux_shell`、`local_git`、`local_fs`、`docker_ops`（支持 `--cwd` 限定沙箱根目录） |
| **心跳与吊销行为** | 维护在线主机注册表；吊销设备时下发 WS `4401` | 按 `heartbeat-interval`（`1s..60s`）发送 `host.heartbeat`；收到 `4401` 立即以非零退出码停机，禁止盲目重连 |

### 4.4 核心领域不变量

1. **明文凭据零落库、零暴露至渲染层**：服务端数据库仅存储一次性配对码的 SHA-256 `code_hash` 与设备密钥的 `HMAC-SHA256(server_pepper, raw_secret)` `token_hash`（`token_prefix` 仅保存设备 ULID 截取的 8 字符非敏感前缀），绝不落盘明文配对码或 `ello_dev_*` 令牌；桌面端令牌由主进程 `DesktopTokenStore` 经 `safeStorage` 按主机书签 ID 加密隔离并通过主进程 `DesktopApiProxy` 注入请求头，渲染层无明文读取通道，Web 端仅存当前标签页 `sessionStorage`。
2. **一次性配对与服务端指纹强绑定**：同一 `pairing_sessions` 记录在 `WriteTx` 内严格单次消费（重复提交或超时一律拒绝）；客户端必须先验证 `server_public_key` 指纹与 URI 中 `fp` 一致且 `challenge_signature` 验签通过，才可信任该连接并持久化令牌，彻底阻断中间人替换。
3. **吊销防复活不变量（Anti-Resurrection）**：`RevokeDevice` 必须在加锁状态下先递增 `revocationGen` 并写入有界墓碑队列，再驱逐 `activeCache` 并踢断活跃 SSE/WS；任何在吊销前发起、吊销后才返回的并发冷缓存数据库读取，检测到 `revocationGen` 变化或命中墓碑时一律丢弃，严禁将已吊销设备写回活跃缓存。
4. **流票据单次短寿隔离**：浏览器 `EventSource` 与 `WebSocket` 无法自定义 `Authorization` 请求头，必须先凭 Bearer Token 调用 `POST /v1/auth/stream-ticket` 换取 `30s` 有效的一次性 `stk_*` 票据建流，避免长期令牌暴露在 URL 查询参数或日志中。
5. **跨主机零缓存污染**：前端每一个激活的 `SavedHostProfile` 拥有完全隔离的 `QueryClient` 实例与 SSE 游标（`lastChangeSeq`）；切换主机时先断流再换实例，旧主机的延迟网络响应不得写入新主机状态树。

---

## 5. 跨端接口、SSE 事件与 CLI 契约

### 5.1 Public Control Plane 接口

- **无鉴权探活与一次性换发**：
  - `GET /healthz`：极简存活探针（`200 OK`），供本机拉起就绪检测与侧栏主机切换器并发轻探使用。
  - `POST /v1/pairing/exchange`：提交 `{ code, challenge, device_name, platform, host_id?, public_key? }` 换取 `{ device_id, device_token, role, scopes, server_id, server_name, server_public_key, server_fingerprint, challenge_signature }`（同 IP `60s` 超 `5` 次返 `429 RATE_LIMITED`）。
- **需鉴权控制面启动、配对与设备管理**：
  - `GET /v1/health`：返回完整子系统健康快照（`status`、`api_schema_version`、`version`、`draining`、`db_ok`、`active_runs`、`connectors_connected`、`desktop_host_online`、`observability`）。
  - `GET /v1/bootstrap`：首屏聚合快照，一次返回 `latest_change_seq`、`bots`、`bot_folders`、`projects`（含 `worktrees`）、`inbox_pending_count`、`settings`、`harnesses`、`observability`。
  - `POST /v1/auth/stream-ticket?channel=<events|session|terminal|host_bridge>`：按调用方角色签发 `30s` 一次性流票据 `stk_*`（`execution_node` 仅允许申请 `host_bridge` 通道）。
  - `POST /v1/pairing/codes` / `DELETE /v1/pairing/codes/:pair_id`：签发或作废未使用的配对码。
  - `GET /v1/devices?include_revoked=false` / `PATCH /v1/devices/:device_id` / `DELETE /v1/devices/:device_id`：查询、重命名或在线吊销已配对设备。
  - `GET /v1/hosts`：查询当前在线的桌面宿主与 `ello-node` 执行节点及其实时能力集。
  - `GET /v1/settings` / `PATCH /v1/settings`：读写包含 `keep_awake`、`quit_hold` 在内的全局控制面配置（携带 `expected_revision` 乐观锁）。

### 5.2 实时流与踢线协议

- **Global Delta SSE（`GET /v1/events/stream?after=<seq>&ticket=<stk>`）** 与 **增量补偿轮询（`GET /v1/events/changes?after=<seq>&limit=<n>`）**：
  - 每 `15s` 发送 `: ping\n\n` 保活帧；设备新增、改名、吊销或全局设置变更时推送 `entity = "device" | "settings"` 增量事件；当客户端游标落后于历史清理水位时返回 `resync_required = true` 触发重新拉取 `/v1/bootstrap`。
- **实时流与专用 WebSocket 端点**：
  - 通用实时事件 WebSocket（`GET /v1/ws?ticket=<stk>`，`channel=events`）、终端 PTY WebSocket（`GET /v1/terminals/:tid/ws?ticket=<stk>`，`channel=terminal`）与 **HostBridge 专用双向隧道（`GET /v1/hosts/bridge?ticket=<stk>`，`channel=host_bridge`）** 物理分路由挂载；其中 `GET /v1/hosts/bridge` 专供桌面端同屏桥接与 `ello-node` 反向注册（`host.register` / `host.heartbeat`）；
  - 设备被吊销时服务端主动下发 WebSocket Close **`4401`**（`WSCloseDeviceRevoked`），服务进入优雅停机排水时统一主动下发 **`1001`**（`WSCloseGoingAway`）。

### 5.3 三二进制 CLI 契约

```bash
# 1. 控制面守护进程与离线应急运维（ello-server，默认 --addr 127.0.0.1:18421 --data-dir ~/.ello）
ello-server version
ello-server serve [--addr 127.0.0.1:18421] [--data-dir ~/.ello] [--ready-file <path>] [--allow-public|--refuse-public]
ello-server db migrate [--data-dir ~/.ello]
ello-server devices list [--all] [--data-dir ~/.ello]
ello-server devices revoke <device_id> --offline [--data-dir ~/.ello]

# 2. 独立控制面 CLI（ello，优先读取 ~/.ello/run/server.json + api.token，支持 --json|--text）
ello version [--json|--text]
ello doctor [--json|--text]
ello config check [--ping] [--json|--text]
ello token [--data-dir <dir>] [--json|--text]
ello devices list [--all] [--json|--text]
ello devices revoke <device_id> [--json|--text]

# 3. 跨机无状态执行节点（ello-node）
ello-node version
ello-node join 'ello://pair?v=1&...&r=n&...' [--name '<node_name>'] [--host-id '<id>'] [-c linux_shell,local_git,local_fs]
ello-node start [--config ~/.ello/node.json] [--heartbeat-interval 15s] [--cwd /srv/workspaces]
ello-node status [--config ~/.ello/node.json] [--json]
ello-node doctor [--config ~/.ello/node.json]
ello-node probe [--config ~/.ello/node.json]
```

> 配对码签发（`POST /v1/pairing/codes`）与设备改名（`PATCH /v1/devices/:device_id`）通过控制面 HTTP API 与桌面端 `Settings → 连接与设备`（`AddDeviceModal` / `DevicesPanel`）操作。

---

## 6. 关键设计取舍

1. **Electron 自动发现/托管内置 `ello-server` + 统一 `18421` 与 `run/server.json`，而非首次必停在手动连接页**：桌面用户双击安装包的预期是立即开始使用；统一 `~/.ello/run/server.json` 发现协议后，桌面端、服务端与终端 `ello` CLI 自动对齐同一本机实例，并将远端配对保留在左下角主机切换器按需扩展。
2. **0-Bot 采用首页画布居中极简就绪卡，而非全屏强制分步向导**：熟手用户可能一上来只想切去远端主脑或直接进设置配置引擎与连接器；非阻塞居中卡片既提供「创建第一个 Bot」的最短入口，又不阻断任何全局导航。
3. **已连通后的网络抖动坚持「原地保现场 + 轻横幅」，与 401 吊销严格区分**：服务重启或网络切换属于可自愈瞬态，留在原页面并在连回后用 `change_events` 静默补齐增量能最大化保护阅读与输入状态；而 `401` / `4401` 属于明确的权限终止信号，必须立即停连清令牌并切到独立单色吊销卡，避免后台死循环重试污染审计日志。
4. **`ello-node` 坚持纯无状态反向隧道，不挂本地 SQLite 分库**：让 `ello-server` 保持唯一有状态控制面，`ello-node` 只做受沙箱约束的进程/PTY/文件原语执行器，既省去跨机双向数据库同步的一致性风险，又能通过单条 `DELETE /v1/devices/:id` 在毫秒级吊销远端节点权限。
