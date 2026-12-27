# 01 · 服务发现、设备配对与多主机连接

## 1. 设计背景与边界

Ello 采用单一有状态控制面加多投影客户端的物理拓扑，所有持久化状态集中在 `ello-server` 守护进程内。围绕启动、鉴权与跨机连接，系统需要同时满足三类真实工程场景：

1. **桌面端零配置开箱即用，且不与开发者外部调试实例抢端口**：普通用户双击打开 Electron 桌面应用时，主进程必须自动拉起随包分发的 `ello-server` 并在退出时干净回收；而研发人员在终端手动启动自定义端口或调试版 `ello-server` 时，桌面端又能自动识别并直连复用，退出界面时绝不误杀外部守护进程。
2. **多台远端控制面毫秒级切换且渲染层零明文凭据暴露**：同一台笔记本既可能连接本机回环 `127.0.0.1:18421`，也可能连接云端开发机或团队共享主机。一旦渲染层（Chromium Renderer）被第三方页面脚本或 XSS 污染，存储在 `localStorage` 中的明文 Token 就会泄漏，且多主机共用同一前端缓存极易引发跨主机数据串台。
3. **跨机器执行能力扩展无需复制数据库**：当控制面需要操作另一台 macOS、Windows 或 Linux 机器上的本地文件、Git 仓库、Docker 容器或桌面 GUI 时，远端机器只需接入执行能力，不应维护第二份 SQLite 状态库。

### 核心职责与组件边界

- **`ello-server`（单一有状态控制面）**：独占持有 `$ELLO_HOME/ello.db`（41 张 SQLite 表）、`$ELLO_HOME/sessions/*.v4.jsonl` 会话轨迹、本机管理员凭据 `$ELLO_HOME/api.token` 与服务端 Ed25519 身份密钥 `$ELLO_HOME/server_identity.json`，对外仅暴露单一 `/v1/` 控制面（加 5 条运行时路由）。
- **`@ello/desktop-electron`（Electron 40 主进程）**：通过 `ManagedElloServerSupervisor` 管理本机服务发现与子进程生命周期；通过 `DesktopTokenStore` 保管本机 `api.token` 内存缓存与系统钥匙串 `safeStorage` 加密的远端凭据；通过 `DesktopApiProxy` 在主进程内注入 `Authorization: Bearer` 请求头并以 `Uint8Array` 二进制直传响应数据。
- **`@ello/app`（Web / Electron 渲染层）**：在 `localStorage['ello.prefs']` 的 `hostProfiles` 中仅保存非敏感主机元数据与公钥指纹；每次激活主机时由 `ConnectionProvider` 创建物理隔离的 `ConnectionSession` 与 `QueryClient`。
- **`ello-node`（无状态远程执行节点）**：独立编译的轻量二进制，传递依赖中零 SQLite、零 GORM、零 Hertz、零 `biz/dal`（由 `server/cmd/archcheck` 的 `node-stateless-isolation` 规则在编译期强制校验；Electron 桌面分发包仅内置 `ello-server` 与 `ello`，绝不打包 `ello-node`）。`ello-node` 通过 `GET /v1/hosts/bridge` WebSocket 反向接入控制面，按 JSON-RPC 2.0 协议执行受控指令。

> **明确不做什么**：渲染层不提供任何读取明文 Token 的 IPC 通道；`ello-node` 不落盘业务表，也不开放独立的业务 HTTP 端口；多台 `ello-server` 之间不做主主数据库同步。底层进程拓扑与安全模型可参见 [`../architecture/overview.md`](../architecture/overview.md) 与 [`../frontend/desktop-electron.md`](../frontend/desktop-electron.md)。

---

## 2. 端到端业务与技术主链路

### 2.1 本机服务发现、环境继承与托管启停

Electron 主进程启动时遵循严格的生命周期顺序：

1. **先行注册退出回收钩子**：`main.ts` 在调用 `supervisor.ensureStarted()` **之前**即注册 `app.on('before-quit')`。即便应用在等待后端就绪的半途被用户强行退出，主进程也能准确捕获并终止尚处于启动窗口期的托管子进程，杜绝残留孤儿 `ello-server`。
2. **探测 `$ELLO_HOME/run/server.json`**：`ManagedElloServerSupervisor` 先定位数据根目录（`ELLO_DATA_DIR` > `ELLO_HOME` > `~/.ello`），读取 `run/server.json`。读取前校验目标路径非符号链接、文件大小 `<= 64 KiB`、JSON 内记录的 `pid` 在当前操作系统中存活，并以 `1,500ms` 硬超时请求回环地址 `GET <url>/healthz`。四项全过即进入 **`external` 模式**直连复用（天然支持外部实例监听任意非 `18421` 动态端口）。
3. **POSIX 登录 Shell 环境继承与托管拉起**：未命中外部存活实例且未显式配置远端控制面时，主进程在 macOS/Linux 上执行 `capturePosixLoginShellEnv`（`3,000ms` 超时），提取用户登录 Shell 的完整环境变量，确保图形界面双击启动的应用依然能找到用户安装的 `claude`、`codex`、`agy`、`git` 与语言工具链；随后把随包二进制目录前置写入 `PATH` 并注入 `ELLO_CLI_BIN`，启动 `ello-server serve --addr 127.0.0.1:18421 --data-dir <ELLO_HOME> --ready-file <tmp>`，轮询等待临时 `ready-file` 原子写入 `{"event":"server_listening","url":"..."}`（超时 `15,000ms`），进入 **`managed` 模式**。
4. **6.5s 优雅停机排空**：桌面退出时，仅当处于 `managed` 模式才向自身拉起的子进程发送停机信号，等待上限设为 `DEFAULT_SHUTDOWN_TIMEOUT_MS = 6,500ms`。该阈值严格大于 `ello-server` 内部 Hertz 的 `5,000ms` 排空窗口，留出充足余量供后端完成在途请求收尾、SQLite WAL checkpoint 与 `run/server.json` 清理。

### 2.2 本机六元组缓存、Ed25519 配对换发与多主机代理链路

```mermaid
sequenceDiagram
    autonumber
    participant Admin as "管理员端 (local_admin / ui_client)"
    participant Server as "ello-server (/v1/)"
    participant Main as "Electron 主进程 (TokenStore + ApiProxy)"
    participant Renderer as "渲染层 (@ello/app ConnectionProvider)"
    participant Node as "远端客户端或 ello-node"

    Admin->>Server: POST /v1/pairing/codes (role, label, ttl_seconds)
    Server->>Server: 生成 128-bit code，落库 SHA-256(code) 至 pairing_sessions
    Server-->>Admin: 200 OK (ello://pair?v=1&fp={Ed25519指纹}&code=...)

    Node->>Server: POST /v1/pairing/exchange (code, 128-bit challenge, platform, device_name)
    Server->>Server: IP 限流 + WriteTx 原子消费配对码并写入 paired_devices (HMAC token_hash)
    Server->>Server: 用 server_identity.json Ed25519 私钥签名 challenge 载荷
    Server-->>Node: 200 OK (device_id, ello_dev_* token, server_public_key, challenge_signature)

    Node->>Node: 核验 SHA-256(server_public_key)[:8] == fp 且 Ed25519 签名合法
    alt 桌面端新增远端主机书签
        Renderer->>Main: IPC remoteTokenSave(profileId, device_token)
        Main->>Main: safeStorage.encryptString -> 0600 原子写 profile-tokens/{profileId}.enc
        Renderer->>Renderer: 递增连接 epoch，销毁旧 QueryClient 并新建独立实例
        Renderer->>Main: IPC proxyHttp / proxySseStart (profileId, /v1/bootstrap)
        Main->>Server: 注入 Authorization: Bearer ello_dev_* 发起请求
        Server-->>Main: HTTP 响应字节流 / SSE 分片
        Main-->>Renderer: Uint8Array 二进制零拷贝 Structured Clone 直传
    else 管理员吊销已配对设备
        Admin->>Server: DELETE /v1/devices/{device_id}
        Server->>Server: 置 revoked_at + 递增 revocationGen 写墓碑 + 作废未消费票据
        Server-->>Node: 毫秒级主动断开 WS (关闭码 4401) 与活跃 SSE 连接
    end
```

### 2.3 桌面与前端核心模块分层

| 层级与模块 | 源码位置 | 核心工程职责 |
| :--- | :--- | :--- |
| **本机托管守护器** | `desktop-electron/src/managed-server.ts` | `ManagedElloServerSupervisor`：探测 `run/server.json`、继承登录 Shell 环境拉起随包 `ello-server`、执行 `6.5s` 停机排空。 |
| **安全凭据仓库** | `desktop-electron/src/token-store.ts` | `DesktopTokenStore`：防 TOCTOU 读取 `$ELLO_HOME/api.token` 并按 `(mtimeMs, ctimeMs, size, mode, uid, gid)` 六元组校验内存缓存；调用系统钥匙串 `safeStorage` 分 `profileId` 加密读写 `<userData>/profile-tokens/<profileId>.enc`。 |
| **零拷贝请求代理** | `desktop-electron/src/api-proxy.ts` + `app/src/lib/desktop/bridge.ts` | `DesktopApiProxy` 校验目标 URL 白名单、剥离危险头、注入 Bearer 凭据绕过 CORS；响应体与 SSE 流统一封装为 `Uint8Array`（单响应上限 `32 MiB`）直传渲染层，消除 Base64 编解码开销与握手期抢跑丢帧。 |
| **每主机隔离会话** | `app/src/features/connection/components/ConnectionProvider.tsx` | 为当前激活的 `SavedHostProfile` 创建独立 `ConnectionSession` 与独立 `QueryClient`（`staleTime: Infinity`）；收到 `401` 或 `WS 4401` 时仅清理当前失效主机凭据，不影响其他已保存主机。 |
| **主机执行桥客户端** | `desktop-electron/src/host-bridge-client.ts` / `server/cmd/ello-node` | 申请 30s 单次 `host_bridge` 流票据接入 `GET /v1/hosts/bridge`，上报宿主能力并执行 JSON-RPC 2.0 远程命令或同屏 CDP 浏览器操作。 |

---

## 3. 核心状态机与并发控制

### 3.1 配对码、设备会话与前端连接状态流转

```mermaid
stateDiagram-v2
    state "配对与设备生命周期 (ello-server)" as ServerSide {
        [*] --> PairingPending: "POST /v1/pairing/codes"
        PairingPending --> PairingExpired: "超过 expires_at 或 DELETE /v1/pairing/codes/:id"
        PairingPending --> DeviceActive: "POST /v1/pairing/exchange (WriteTx 单次消费)"
        DeviceActive --> DeviceRevoked: "DELETE /v1/devices/:id (写墓碑 + WS 4401 踢线)"
    }

    state "前端连接会话状态机 (store/connection.ts)" as ClientSide {
        [*] --> connecting: "初始化或切换 HostProfile (epoch++)"
        connecting --> live: "GET /v1/bootstrap + Global SSE 建连成功"
        connecting --> offline: "网络不可达 / 超时退避重连"
        connecting --> unauthorized: "401 auth.unauthenticated"
        live --> offline: "SSE/WS 断线或健康探针失联 (指数退避)"
        offline --> connecting: "退避倒计时归零或手动重连"
        live --> unauthorized: "收到 HTTP 401 或 WS 4401 (设备被吊销)"
        unauthorized --> connecting: "重新输入 Token 或完成新配对"
    }
```

### 3.2 关键并发竞态防线与故障恢复

1. **配对码单次消费与防枚举统一报错**：
   - `POST /v1/pairing/exchange` 先经过基于真实对端 `c.RemoteAddr()` 的滑动窗口限流器（忽略客户端伪造的 `X-Forwarded-For`），再在单次 SQLite `WriteTx`（`BEGIN IMMEDIATE`）内执行 `ConsumeByIDAndCreateDevice`：条件更新 `WHERE id = ? AND consumed_at IS NULL AND expires_at > ?`。
   - 无论配对码不存在、格式错误、已过期还是已被并发请求抢先消费，接口一律返回相同的 **`401 auth.pairing_invalid`**，防止攻击者通过状态码差异探测有效配对码。
2. **Ed25519 双向绑定防中间人劫持**：
   - 配对 URI `ello://pair?v=1&...` 内嵌服务端公钥指纹 `fp = base64url(SHA-256(rawServerPubKey)[:8])`（11 字符）。
   - 客户端发起 `exchange` 时附带本地随机生成的 128-bit（22 字符 base64url）`challenge`；服务端用 `$ELLO_HOME/server_identity.json` 私钥对固定域分隔串 `pairing_exchange_v1|<challenge>|<server_id>|<device_id>|<sha256_hex(code)>` 签名。客户端必须同时验证返回公钥的指纹等于 URI 中的 `fp` 且签名合法，才承认该主机身份并落盘 `device_token`。
3. **防死灰复燃的设备吊销缓存（Anti-Resurrection Cache）与毫秒级 `4401` 踢线**：
   - `DeviceAuthService` 维护 `activeCache`（默认 `4,096` 条 LRU）以加速高频 Bearer 鉴权。若请求 A 在冷缓存未命中时刚从 `ReaderDB` 读出某设备的未吊销旧快照，此时管理员请求 B 执行 `DELETE /v1/devices/{device_id}`，单纯删除 `activeCache` 会被请求 A 随后的回填覆盖，导致被吊销设备“复活”。
   - 为彻底封死该时间窗，所有缓存读写统一受 `cacheMu` 保护：每次 `RevokeDevice` 原子递增单调代数 `revocationGen`，向有界 `revokedDevices` LRU 写入墓碑并剔除 `activeCache`；冷读线程在 `ReaderDB` 查询前记录起始代数，回填时一旦发现 `revocationGen` 已推进或命中 `revokedDevices` 墓碑，立即丢弃冷读结果。
   - 事务提交后，控制面立即作废该设备名下所有未消费的 30s 流票据，并向该设备关联的全部 WebSocket（`/v1/ws`、`/v1/terminals/:tid/ws`、`/v1/hosts/bridge`）发送关闭码 **`4401`（`WSCloseDeviceRevoked`）**，同时强制取消其活跃 SSE 流。
4. **HostBridge 租约代数与参数安全拦截**：
   - `HostBridge` Hub 最多允许 `16` 台宿主同时在线，默认每 `15s` 心跳、`45s` 失联判定离线、单次远程 RPC `30s` 超时，每次重连递增单调 `lease_epoch` 淘汰旧连接状态。
   - 控制面与 `ello-node` 执行前后端双重参数校验：对 `local_git` 等能力严禁传入 `-c`、`--upload-pack`、`--ext-diff` 等可触发任意代码执行的危险标志，并在子进程环境净化层拦截 `LD_*`、`DYLD_*`、`GIT_*`、`DOCKER_*`、`PYTHON*` 注入。

---

## 4. 数据库结构与存储不变量

### 4.1 精确对齐 `00001_init.sql` 的实体关系图

```mermaid
erDiagram
    paired_devices {
        TEXT id PK "dev_* 前缀 ULID"
        TEXT name "设备显示名"
        TEXT role "CHECK: ui_client | execution_node"
        TEXT scopes_json "授权 Scope JSON 数组"
        TEXT token_hash "HMAC(ServerPepper, secret)"
        TEXT token_prefix "脱敏展示前缀"
        TEXT platform "CHECK: macos | windows | linux | android | web"
        TEXT public_key "可选设备公钥"
        TEXT host_id "关联执行节点 host_id"
        TEXT created_at "UTC ISO8601"
        TEXT last_seen_at "60s 节流刷新"
        TEXT revoked_at "非空表示已吊销"
        TEXT last_ip "最近连接 IP"
    }

    pairing_sessions {
        TEXT id PK "pair_* 前缀 ULID"
        TEXT code_hash UK "SHA-256(code) 十六进制唯一约束"
        TEXT role "CHECK: ui_client | execution_node"
        TEXT label "可选配对备注"
        TEXT scopes_json "预设 Scope JSON 数组"
        TEXT transport_hint "CHECK: direct | relay"
        TEXT expires_at "过期时刻"
        TEXT consumed_at "消费时刻"
        TEXT consumed_by_device_id FK "ON DELETE SET NULL"
        TEXT created_at "创建时刻"
    }

    projects {
        TEXT id PK "proj_* 前缀 ULID"
        TEXT name "项目名"
        TEXT root_path "项目根路径"
        TEXT host_id "默认 local 或远端 host_id"
        TEXT archived_at "归档时刻"
        INTEGER revision "乐观锁版本号"
    }

    change_events {
        INTEGER seq PK "AUTOINCREMENT 全局单调序号"
        TEXT entity "device 等实体名"
        TEXT action "CHECK: created | updated | deleted | state_changed"
        TEXT entity_id "变更实体主键"
        TEXT scope_json "作用域键值"
        INTEGER revision "实体修订号"
        TEXT patch_json "增量摘要"
        TEXT created_at "提交时刻"
    }

    paired_devices ||--o{ pairing_sessions : "consumed_by_device_id"
```

### 4.2 关键索引与磁盘存储不变量

| 存储位置 / 索引 | 精确路径或定义 | 领域不变量与 `safefs` 边界 |
| :--- | :--- | :--- |
| **本机管理员凭据** | `$ELLO_HOME/api.token` | 唯一本机 `local_admin` 凭据（32 字节随机无填充 base64url）；经 `pkg/safefs` 拒绝符号链接与 Windows NTFS Directory Junction，强制 Unix `0600` / Windows 当前用户受保护 SID DACL，校验时采用恒定时间比对。 |
| **服务端身份密钥** | `$ELLO_HOME/server_identity.json` | 首次启动通过 `safefs` 独占原子创建 Ed25519 密钥对与 `ServerPepper`，权限同 `api.token`；严禁通过任何 HTTP 接口或文件树 API 读取。 |
| **服务发现文件** | `$ELLO_HOME/run/server.json` | `ello-server` 监听就绪后原子写入 `{pid, addr, url, started_at, version}`，正常停机时自动清理；桌面端读取时强制校验 `<= 64 KiB` 且非符号链接。 |
| **远端加密凭据** | `<userData>/profile-tokens/<profileId>.enc` | `profileId` 必须匹配 `/^[A-Za-z0-9_-]{1,96}$/` 且非 Windows 保留设备名（`CON`/`PRN`/`AUX`/`NUL`/`COM1-9`/`LPT1-9`）；仅存 `safeStorage` 密文并以 `0600` 原子替换落盘，`safeStorage` 不可用时立即拒绝保存。 |
| **配对与设备索引** | `uq_pairing_sessions_code_hash`、`idx_paired_devices_role_revoked`、`idx_paired_devices_host_id` | 数据库永不落盘明文配对码与明文 `ello_dev_*` 密钥，仅存 `SHA-256(code)` 与带服务端 Pepper 的 HMAC 摘要，并同步注册进 `SecretRedactor` 防止落入日志或 OTel Span。 |

---

## 5. 接口、实时流与 CLI 契约

### 5.1 核心 HTTP 路由（`/v1/` 与运行时探针）

| 方法与路径 | 允许角色 | 所需 Scope / 特性 | 说明 |
| :--- | :--- | :--- | :--- |
| `GET /healthz` | 公开免鉴权 | 非 OpenAPI 运行时探针 | 返回 `{ok, version, desktop_online}`，供 `ManagedElloServerSupervisor` 与 `ello skills get` 300ms 能力探测使用。 |
| `GET /v1/health` | `local_admin`, `ui_client`, `execution_node`, `agent_run` | 无额外 Scope | 返回控制面健康度、`db_ok`、`draining`、`active_runs`、`desktop_host_online` 与可观测导出统计。 |
| `GET /v1/auth/whoami`（别名 `GET /v1/whoami`） | `local_admin`, `ui_client`, `agent_run` | `auth:whoami` | 返回当前调用方角色、授权 Scope，以及 `agent_run` 绑定的 `bot`/`session`/`run_id`/`dispatch_id`。 |
| `GET /v1/bootstrap` | `local_admin`, `ui_client` | `api:read` | 首屏快照：聚合 `latest_change_seq`、`bots`、`bot_folders`、`projects`（含 `worktrees`）、`inbox_pending_count`、`settings` 与 `harnesses`。 |
| `POST /v1/auth/stream-ticket` | `local_admin`, `ui_client`, `execution_node` | 按 `channel` 强隔离 | 签发 30s 单次流票据（`events`/`session`/`terminal`/`host_bridge`）；`execution_node` 仅可申请 `host_bridge`，`ui_client` 禁申 `host_bridge`，`agent_run` 禁调（返 `403 auth.host_token_required`）。 |
| `POST /v1/pairing/codes` | `local_admin`, `ui_client` | `api:write`（幂等） | 创建 `ui_client` 或 `execution_node` 一次性配对码与 `ello://pair?v=1` URI。 |
| `DELETE /v1/pairing/codes/{pair_id}` | `local_admin`, `ui_client` | `api:write`（幂等） | 作废尚未消费的配对会话。 |
| `POST /v1/pairing/exchange` | 公开免鉴权 | `drain_guard: true` | 校验一次性配对码与 IP 限流，返回 `ello_dev_*` 设备令牌与 Ed25519 挑战签名（非法/过期均返 `401 auth.pairing_invalid`）。 |
| `GET /v1/devices` | `local_admin`, `ui_client` | `api:read` | 列举已配对设备与实时在线宿主能力（支持 `?include_revoked=true`）。 |
| `PATCH /v1/devices/{device_id}` | `local_admin`, `ui_client` | `api:write`（幂等） | 修改配对设备显示名称。 |
| `DELETE /v1/devices/{device_id}` | `local_admin`, `ui_client` | `api:write`（幂等） | 吊销配对设备并同步触发 `WS 4401` 毫秒级断连。 |
| `GET /v1/hosts` | `local_admin`, `ui_client` | `api:read` | 查询当前在线的所有桌面与 `ello-node` 执行宿主、8 项能力列表与心跳时间。 |
| `POST /v1/hosts/{host_id}/artifacts` | `local_admin`, `execution_node` | `host:artifact_upload` | 执行节点流式直传超过 `256 KiB` 内联阈值的大产物（单请求体上限 `50 MiB`）。 |

### 5.2 实时流与 HostBridge JSON-RPC 2.0 帧

- **Global Delta SSE（`GET /v1/events/stream`）**：广播 `device.created`、`device.updated`、`device.revoked`（均源自 SQLite `change_events`）及纯内存拓扑变更 `host_bridge.changed`；Windows 客户端主动切主机时可调用 `POST /v1/events/cancel` 立即释放底层长连接。
- **设备保活与踢线 WebSocket（`GET /v1/ws`）**：客户端持 `events` 短票据建连；一旦设备被吊销，服务端立即下发关闭码 `4401`，前端 `ConnectionProvider` 捕获后当场切至 `unauthorized` 并清除该 `profileId` 本地密文。
- **HostBridge WebSocket（`GET /v1/hosts/bridge`）**：
  - 节点 → 控制面（6 个方法）：`host.register`、`host.heartbeat`、`host.unregister`、`host.exec.chunk`、`host.exec.finish`、`browser.event`。
  - 控制面 → 节点（2 个方法）：`host.exec.start`、`host.exec.cancel`。

### 5.3 `ello` CLI、`ello-server` 与 `ello-node` 命令契约

```bash
# 诊断本机数据目录、run/server.json、凭据权限并探测 /healthz
ello doctor --ping

# 查看当前凭据映射的规范角色、Scope 与运行上下文
ello whoami

# 宿主机管理端查看与吊销已配对设备（Agent 运行态误调返退出码 3）
ello devices list
ello devices revoke dev_01JXYZ...

# 远程机器将无状态 ello-node 配对并接入控制面
ello-node join 'ello://pair?v=1&ep=https%3A%2F%2Fello.example.com&code=...'
ello-node start
ello-node status
```

- **语义退出码**：`0` 成功；`2` 配对参数或设备名校验失败（`common.validation_error`）；`3` 凭据无效、配对码失效或 `agent_run` 越权调用宿主机专属命令（`auth.unauthenticated` / `auth.pairing_invalid` / `auth.host_token_required`）；`4` 目标 `device_id` 或 `pair_id` 不存在；`6` 远端宿主离线（`503 host.unavailable`）或连接超时可重试。详细流协议帧格式见 [`../backend/realtime-streaming-protocols.md`](../backend/realtime-streaming-protocols.md)。

---

## 6. 关键工程取舍

### 6.1 `run/server.json` 动态发现 + 6.5s 托管排空 vs 固定端口抢占或系统级常驻服务
- **备选路线**：一种做法是桌面端写死 `18421` 端口，启动时遇到端口占用就直接强杀已有进程或弹窗报错；另一种是安装时注册操作系统级 Root Daemon（`launchd`/`systemd`/Windows Service）。
- **当前取舍**：通过 `$ELLO_HOME/run/server.json` 记录存活 PID 与真实监听 URL，结合 `/healthz` 探针区分 `external` 与 `managed` 模式。这样既免除了普通用户安装系统级后台服务的权限弹窗与升级残留负担，又让开发者在本地自定义端口联调时享受零冲突直连；同时用 `before-quit` 先行注册加 `6.5s > 5s` 排空预算保住 SQLite WAL 数据完整性。代价是主进程需要额外维护跨平台 PID 探活与 POSIX 登录 Shell 环境变量捕获逻辑。

### 6.2 主进程 `DesktopTokenStore` + `Uint8Array` 二进制代理 vs 渲染进程直接持 Token 跨域直连
- **备选路线**：把 `api.token` 与远端 `ello_dev_*` Token 直接交给渲染进程，由前端 `fetch` 走 CORS 直连目标主机。
- **当前取舍**：渲染进程完全接触不到明文凭据，所有 HTTP 与 SSE 流量在桌面态统一经主进程 `DesktopApiProxy` 注入 `Authorization` 头，且采用 `Uint8Array` Structured Clone 零 Base64 直传。这彻底消除了远端私有部署配置 CORS 头的运维摩擦，也把凭据暴露面锁死在开启了 `sandbox: true` 与 `senderFrame === mainFrame` 校验的主进程侧；代价是每次请求多一次进程间内存拷贝（在 `32 MiB` 上限与零 Base64 优化下延迟在亚毫秒级）。

### 6.3 切换主机时销毁重建独立 `QueryClient` vs 全局单一 `QueryClient` 复合键隔离
- **备选路线**：全局共用一个 `QueryClient`，要求全仓所有 React Query Key 都手动拼上 `[hostProfileId, ...]` 前缀。
- **当前取舍**：`ConnectionProvider` 在每次切换主机时递增 `epoch`，直接丢弃旧 `ConnectionSession` 与整棵 `QueryClient` 并实例化新对象。这样业务 Feature 代码编写查询时完全无需关心多主机前缀，从根源上杜绝了漏拼 `hostProfileId` 导致的跨主机缓存污染与在途旧响应写串；代价是切回刚访问过的另一台主机时需要重新走一次轻量 `/v1/bootstrap` 首屏水合。

### 6.4 无状态 `ello-node` JSON-RPC 反向桥接 vs 多节点对等同步 SQLite
- **备选路线**：在每台机器上都跑完整 `ello-server` 并通过分布式共识或 CRDT 同步多份 SQLite 数据库。
- **当前取舍**：坚持单一控制面持有全部状态，跨机算力与宿主机动作统一抽象为无状态 `ello-node`（编译期禁止引入任何数据库与路由包），通过 `GET /v1/hosts/bridge` WebSocket 反向注册能力并按租约执行任务。这完全规避了多主冲突解决与离线脑裂复杂度，NAT 内网机器也无需暴露公网入站端口；代价是当控制面网络完全中断时，远端执行节点无法脱离控制面独立编排新会话。
