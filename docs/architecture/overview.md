# 系统总览与宏观架构

本篇定义 Ello 的全系统进程拓扑、服务发现机制、44 表控制库与 JSONL v4 双存储分工、组合根生命周期及跨进程容灾边界。核心源码位于 `server/cmd/{ello-server,ello-node}/`、`server/biz/{app,dal,service}/`、`server/pkg/agent/`、`cli/` 与 `client/packages/{app,desktop-contract,desktop-electron}/`。关联阅读：[工程规范与门禁](engineering.md) · [控制面架构](../backend/control-plane.md) · [Agent 执行循环](../kernel/agent-loop.md) · [启动连接与多机节点](../product/01-startup-connection-and-multihost.md)。

---

## 1. 核心架构原则与进程物理隔离

Ello 采用 **「无头状态内核（`ello-server`） + 零依赖对等命令行（`ello`） + 薄图形客户端投影（Electron / Web / Android）」** 架构，通过进程与模块级物理隔离解决单机多 Agent 并发时的状态竞争、凭据泄漏与崩溃副作用重放问题：

1. **状态内核与领域无关运行时彻底分层**：
   - `server/pkg/agent/` 仅负责单次 Agent 运行的 ReAct 状态机、官方多模型 SDK 适配（OpenAI / Anthropic / Gemini）、17 个基础工具调度、上下文预算压缩、MCP 客户端与 `SKILL.md` 加载，**零依赖 `server/biz/**`**；
   - 多 Bot 编排、会话排队、工作项树、三层权限审批、Git Worktree、PTY 终端与外部连接器统一由 `server/biz/` 11 个领域服务管理。
2. **三二进制职责正交、依赖零耦合**：
   - `ello-server`（`server/cmd/ello-server/`）：常驻控制面守护进程与离线直连 SQLite 运维工具，默认监听 `127.0.0.1:18421`，统一管理 `~/.ello` 数据目录；
   - `ello`（`cli/`）：独立 `go.mod` 构建的 AX-First 轻量命令行（24 个顶层命令组、108 条可执行子命令），仅依赖 `cobra`、纯 Go `gojq` 与 Go 标准库，**零 `server/` / SQLite / Hertz 依赖**，内嵌离线 `openapi.json.gz` 与自包含技能手册（`ello skills`），同时服务宿主机终端自动化与运行中 Agent 子进程（详见 [AX-First CLI 与自包含技能分发架构](../backend/cli-ax-and-skills-architecture.md)）；
   - `ello-node`（`server/cmd/ello-node/`）：无状态跨主机执行节点，零数据库与 Web 框架依赖，通过反向 WebSocket 隧道接入主控端执行远端宿主指令。
3. **单进程零外部中间件**：控制面在单进程内通过 `ncruces/go-sqlite3/gormlite`（`CGO_ENABLED=0`）显式分离 `WriterDB(1)` 与 `ReaderDB(4)` 驱动 SQLite WAL 控制库，配合追加式 `.v4.jsonl` 存储会话正文，不依赖 Redis、Kafka 或外部数据库。
4. **崩溃恢复绝不重放外部副作用**：进程异常中断时，未走完的工具调用、挂起的审批单与结果未知的外发消息在重启后统一转入 `interrupted`、`failed` 或 `uncertain`，交由人类或上层显式续跑，杜绝重复改文件、重复发外部消息或重复扣费。
5. **薄图形客户端与桌面壳层架构**：
   - **三层变焦路由与根外壳**：前端 `@ello/app` 保持零业务状态机，全部权威实体由 Go 控制面与双通道 SSE 驱动。根路由 `Root.tsx` 在 `--floor`（支持 `[data-bot-floor]` Bot 环境底色微光）与圆角 `--paper` 主纸面之上挂载推开式 `LiveAppSidebar`（`72px` ↔ `272px`）、`44px` 无框面包屑 `LiveTopBar`、左下角多供应商额度 `LiveProviderQuota` 及全局唯一「一叠（`LiveDeckOverlay`）」；`AppRouter`（`HashRouter`）挂载 `/`（`LiveAllBotsCanvas` 所有 Bot 画布）、`/b/:botId?tab=chats|items|about`（`LiveBotOverviewPage` 单 Bot 三页签概览，内嵌 `SessionThumbnailCard` 与 `LiveBotConfigView`）、`/s/:sessionId`（`SessionWorkbench` 搭配每会话二叉树分屏画布 `SplitWorkbenchCanvas` 与纯函数布局引擎 `store/workbench-layout.ts`，上限 `4` 叶节点、单格最小 `320 × 200 px`，集成会话内决策卡 `LiveDecisionCard`、实时 `/btw` 旁问 `LiveSideQuestionPane`、底部活态委派胶囊 `LiveDelegationPill` 及按需单流围观 `LiveDelegationPeekPane`），以及 `/new`、`/mission-control`（`MissionControlPage`）、`/automations`、`/connectors`、`/settings/:tab?`（`SettingsPage` 单轨 `12+1` 目录，含 `/settings/usage` 直嵌宽屏 `LiveUsageSection`）；
   - **Electron 40 托管与冻结帧生产接线**：`@ello/desktop-electron` 通过双 Preload 契约 `@ello/desktop-contract` 提供 `ello-server` 自动发现与拉起、macOS `44px` 无框红绿灯校准（`{ x: 12, y: 14 }`）、`safeStorage` 凭据加密、`WebContentsView` 6-LRU 原生浏览器视口池，并在主进程、预加载桥与 `BrowserTab` 渲染层完整接通冻结帧捕获链路（`ello:desktop:browser:capture-freeze-frame` / `captureTabFreezeFrame` / `BrowserViewportStage.freezeFrameDataUrl`，`250ms` 预算、优先 JPEG 85 编码并支持 PNG 回退与安全 `null` 降级），在侧栏推开动画、一叠、弹窗与菜单遮挡期间平滑铺帧并隐藏原生视图，遮挡解除后自动恢复。

---

## 2. 系统全景拓扑与本机服务发现

### 2.1 整体进程与通信拓扑

```mermaid
flowchart TB
    subgraph Client["表现层：桌面端与 Web（client/）"]
        App["@ello/app\n(React 19 + Compiler 1.0 + 三层变焦桌面壳层 / 全局一叠 / 每会话二叉树分屏)"]
        Contract["@ello/desktop-contract\n(双 Preload 强类型 IPC 契约)"]
        Desktop["@ello/desktop-electron\n(Electron 40 主进程 / 托管拉起 ello-server / 44px 红绿灯校准 / 6-LRU + 冻结帧 / safeStorage)"]
        Desktop --- Contract
        App --- Contract
    end

    subgraph Discovery["本机服务发现（~/.ello/）"]
        ServerJSON["~/.ello/run/server.json\n({url, pid, started_at} · 0600 原子发布)"]
        APIToken["~/.ello/api.token\n(本机管理员凭据 · 0600)"]
    end

    subgraph CLI["独立命令行：ello（cli/ · 零 server/ 依赖）"]
        ElloCLI["ello CLI\n(24 命令组 / 108 条子命令 · 离线 schema/skills · Loopback HTTP / UDS)"]
    end

    subgraph Server["控制面守护进程：ello-server（server/）"]
        PublicHertz["公开控制面 Hertz\n(standard.NewTransporter · 默认 127.0.0.1:18421 · /v1/* 164 路径 / 214 操作 · SSE / WS)"]
        InternalHertz["本机 Internal Agent Bridge\n(独立 Hertz · 127.0.0.1:0 或 0600 UDS · /internal/v1/* 68 条路由)"]
        AppRoot["server/biz/app 组合根\n(构造器 DI · DrainState 停机 · RunTokenStore)"]
        Services["11 个领域服务（server/biz/service/）\n(auth / automation / bot / connector / harness / hostbridge / orchestrate / permission / session / workspace / workspacert)"]
        Harnesses["4 大执行引擎（biz/service/harness/）\n(native / claude / codex / agy)"]
        AgentPkg["领域无关 Agent 工具箱（server/pkg/agent/）\n(loop / provider / tool / builtin 17 工具 / compaction / mcp / skill)"]
        DAL[("SQLite WAL 显式双池（server/biz/dal/）\nWriterDB(1) + ReaderDB(4) · 44 张表 · goose · ChangeEvent Outbox")]
        JSONL[("会话 DAG 正文（server/biz/dal/journal/）\n~/.ello/sessions/{session_id}.v4.jsonl")]
        Obs["log/slog + SecretRedactor + OpenTelemetry / Langfuse v4"]

        PublicHertz --> AppRoot
        InternalHertz --> AppRoot
        AppRoot --> Services
        Services --> Harnesses
        Harnesses -->|"窄接口回调注入"| AgentPkg
        Services --> DAL
        Services --> JSONL
        AppRoot --> Obs
    end

    subgraph Node["无状态远端节点：ello-node（server/cmd/ello-node/）"]
        NodeAgent["ello-node\n(零 SQLite / 零 Hertz / 零 biz/dal · FS / Proc / PTY)"]
    end

    subgraph External["外部渠道与外围组件"]
        Channels["外部连接器\n(飞书长连接 / GitHub Webhook & ETag 轮询)"]
        Magpie["integrations/magpie\n(models.json 清单联动)"]
    end

    Server -->|"监听就绪原子写入"| ServerJSON
    Server -->|"初始化或读取"| APIToken
    Desktop -->|"1. 读 server.json 验 PID 探 /healthz\n2. 未运行则自动拉起内置 ello-server"| Server
    Desktop <-->|"WS /v1/hosts/bridge (本机同屏浏览器联动)"| PublicHertz
    Client -->|"HTTP / SSE / WS (Bearer 或 30s stream-ticket)"| PublicHertz
    ElloCLI -->|"读 server.json + api.token"| Discovery
    ElloCLI -->|"公开管理契约 (/v1/*)"| PublicHertz
    ElloCLI -.->|"单 Run 临时令牌 (/internal/v1/*)"| InternalHertz
    Harnesses -.->|"子进程最小环境注入调用"| ElloCLI
    NodeAgent <-->|"WS /v1/hosts/bridge (JSON-RPC 2.0)"| PublicHertz
    Channels <-->|"Connector Adapter / Outbox"| Services
    Magpie -.->|"热更新 models.json"| AppRoot
```

### 2.2 统一默认端口、数据目录与桌面自动托管机制

全端（`ello-server`、`ello` CLI、Electron 桌面端）统一遵守同一套本机发现协议（完整交互规范见 [启动托管、连接配对与多机节点](../product/01-startup-connection-and-multihost.md)）：

| 配置项 | 全端统一默认值 | 覆盖优先级 | 工程约束 |
| :--- | :--- | :--- | :--- |
| **运行时数据目录** | **`~/.ello`** | `--data-dir` > `ELLO_DATA_DIR` > `ELLO_HOME` > `~/.ello` | 所有密钥文件经 `pkg/safefs` 校验祖先链无软链/NTFS Junction 后以 `0600` 写入 |
| **公开监听地址** | **`127.0.0.1:18421`** | `--addr` > `ELLO_SERVER_ADDR` > YAML `server.addr` > `127.0.0.1:18421` | 支持 `127.0.0.1:0` 动态端口（多 Worktree 并行测试零冲突） |
| **服务发现文件** | **`~/.ello/run/server.json`** | 随数据目录自动派生 | 守护进程就绪后由 `safefs.ReplaceFileAtomic` 原子发布 `{"url","pid","started_at"}`，正常停机且 PID 匹配时自动清理 |
| **内部桥接监听** | **`127.0.0.1:0`**（或 `unix://`） | `--internal-addr` > `ELLO_INTERNAL_ADDR` | 强制 `BindModeLoopback`，配置非回环地址启动直接报错拒绝 |

桌面端启动与 CLI 寻址流程：
1. **优先发现已有实例**：Electron 主进程与 `ello` CLI 启动时优先读取 `~/.ello/run/server.json`，校验记录的 `pid` 存活并请求 `/healthz`；
2. **桌面自动托管拉起**：若发现文件不存在、PID 已退出或探活失败，Electron 主进程继承用户登录 Shell 环境，自动拉起随包内置的 `ello-server serve --data-dir ~/.ello`（配合 `--ready-file` 等待监听就绪），直接进入工作台，无需手工双终端启动；
3. **本机 `HostBridge` 自动建连**：桌面端就绪后自动连接本机 `WS /v1/hosts/bridge`，使 Agent 调用 `ello browser *` 时优先同屏驱动桌面 `WebContentsView`（桌面离线时自动回退服务端无头池）。

---

## 3. 控制库 44 张表全景模型与双存储分工

### 3.1 控制库核心实体关系图（44 张表主干）

```mermaid
erDiagram
    bot_folders ||--o{ bots : "单层分组(SET NULL)"
    bots ||--o{ bot_projects : "多项目授权"
    projects ||--o{ bot_projects : "关联 Bot"
    projects ||--o{ worktrees : "Git 工作树"
    worktrees ||--o{ code_comments : "行级代码批注"

    bots ||--o{ sessions : "拥有会话(单活 Home)"
    projects ||--o{ sessions : "关联项目"
    worktrees ||--o{ sessions : "绑定工作树"
    sessions ||--o{ session_nodes : "DAG 偏移索引"
    sessions ||--o{ session_rewinds : "回退审计"
    sessions ||--o{ session_harness_threads : "跨引擎线程位点"
    sessions ||--o{ runs : "单活部分唯一索引"
    sessions ||--o{ run_queue_items : "排队与转向"
    sessions ||--o{ inbox_items : "内联审批与提问"

    bots ||--o{ work_items : "负责工作项"
    work_items ||--o{ work_items : "3 层树(RESTRICT)"
    work_items ||--o{ work_item_comments : "评论与结构化提问"
    work_items ||--o{ work_item_links : "资源链接"
    work_items ||--o{ work_item_shares : "跨 Bot 共享协办"
    work_items ||--o{ item_dependencies : "DAG 前置依赖"

    swarm_tasks ||--o{ swarm_dispatches : "active_dispatch_id Fencing"
    swarm_tasks ||--o{ worktree_leases : "独占工作树租约"
    swarm_tasks ||--o{ verification_receipts : "校验回执"
    bot_messages ||--o{ mailbox_deliveries : "邮箱投递状态"

    bots ||--o{ automations : "定时与事件自动化"
    automations ||--o{ automation_runs : "真实完赛记录"
    bots ||--o{ once_waits : "一次性事件等待"
    connectors ||--o{ connector_whitelist : "入站白名单"
    connectors ||--o{ connector_bot_acl : "Bot 授权"
    connectors ||--o{ connector_routes : "会话路由映射"
    connectors ||--o{ connector_audit_logs : "按 Bot 调用审计日志"
    connectors ||--o{ outbox_items : "可靠外发重试队列"
    browser_profiles ||--o{ browser_tabs : "受管浏览器标签"
    paired_devices ||--o{ pairing_sessions : "Ed25519 配对会话"
```

### 3.2 双存储职责边界与不变量

| 存储层 | 物理载体与连接模型 | 记录范围 | 核心不变量 |
| :--- | :--- | :--- | :--- |
| **控制面数据库** | `~/.ello/ello.db`（`ncruces/go-sqlite3/gormlite` WAL 显式双池：`WriterDB(1)` + `ReaderDB(4)`，共 **44 张表**，`goose` 嵌入式迁移） | Bot 与文件夹、项目/Worktree、会话头指针与 `session_nodes` 偏移索引、单活 Run 与队列、3 层工作项树与 `work_item_shares`、审批与 `SOUL.md` 提案 `inbox_items`、Swarm/邮箱、自动化/`once_waits`、连接器/`connector_audit_logs`/Outbox、浏览器配置档/标签、配对设备、`change_events`、`idempotency_keys`、`app_settings` | 所有写操作必须经不可重入的 `DBPair.WriteTx`（`BEGIN IMMEDIATE`）同事务写入 `change_events`，提交后在 `writePublishMu` 锁内按 `seq` 严格单调有序推送给 `realtime.Hub`（详见 [数据库 Schema 与双池机制](../backend/database-schema-and-migrations.md)） |
| **会话正文存储** | `~/.ello/sessions/<session_id>.v4.jsonl`（追加式 JSONL v4；外部引擎调试流另存 `.raw.jsonl`） | `session.created`、对话/推理/工具调用 `item`、`run.started` / `run.ended`、`compaction`、`prune`、`session.updated`、`rewind.applied` / `rewind.restored`、`system.notice` | 已落盘字节永不原地改写；通过 `session_nodes.(byte_offset, byte_length)` + `(*os.File).ReadAt` 实现 **O(k)** 免锁随机读取；流式增量走内存 `SSEBus` 不落盘（详见 [JSONL v4 日志与上下文压缩](../kernel/journal-and-compaction.md)） |

### 3.3 `~/.ello`（`$ELLO_HOME`）标准运行时目录树

```text
~/.ello/                                       # 默认运行时根目录（可通过 --data-dir / ELLO_DATA_DIR / ELLO_HOME 覆盖）
├── ello.db                                    # 控制面 SQLite 主库（WAL 模式，运行期伴生 ello.db-wal / ello.db-shm）
├── api.token                                  # 本机管理员 Bearer Token（0600 原子写入）
├── connector.key                              # 连接器凭据本地 AES-256-GCM 主密钥（0600 原子写入）
├── server_identity.json                       # 控制面实例 Ed25519 密钥对与配对身份（0600）
├── models.json                                # 动态模型清单（可供 Magpie 插件联动更新）
├── run/
│   └── server.json                            # 活跃守护进程发现文件（{url, pid, started_at}，0600）
├── skills/
│   ├── ello/SKILL.md                          # 启动时由 EnsureBundledSkills 幂等释放的极简官方 CLI 存根（指向 ello skills get ello）
│   ├── ello-help/SKILL.md                     # 启动时幂等释放的排障存根（指向 ello skills get ello-help）
│   └── <user-skill>/SKILL.md                  # 用户全局自定义技能
├── skill-backups/                             # ello skills install/update --force 覆盖前原子留存的历史技能备份目录
├── bots/
│   └── <bot_id>/
│       ├── SOUL.md                            # Bot 角色人设与行为准则（强 ETag 乐观锁）
│       ├── MEMORY.md                          # 系统自动维护的只读记忆索引
│       ├── memory/                            # Bot 独立主题记忆 (<topic>.md) 与整理快照
│       ├── skills/                            # Bot 专属技能目录
│       └── workspace/                         # 未绑定外部仓库时的 Bot 默认私有工作目录
├── projects/
│   └── <project_id>/
│       └── memory/                            # 跨 Bot 共享的项目级主题记忆 (<topic>.md)
├── worktrees/
│   └── <project_slug>/<worktree_name>/        # Ello 受管创建的隔离 Git Worktree（支持内置浏览器本地 HTML 安全预览）
├── sessions/
│   ├── <session_id>.v4.jsonl                  # 追加式 DAG 会话正文日志（os.OpenRoot 隔离，0600）
│   └── <session_id>.raw.jsonl                 # 外部 CLI 引擎原始协议帧审计流（按需生成）
└── traces/                                    # 本地 JSONL 追踪导出目录（telemetry 设为 file 模式时启用）
```

---

## 4. 模块分层与单向依赖边界

| 模块 | 目录级路径 | 职责范围 | 硬性隔离红线 |
| :--- | :--- | :--- | :--- |
| **契约定义层** | `idl/{public,internal}/` | 11 份公开 Protobuf 与 4 份内部桥接 Protobuf | 唯一接口契约源；公开 `docs/openapi.json` 严格保持 **0 条 `/internal/` 路径** |
| **守护进程入口** | `server/cmd/ello-server/` | Cobra 命令行树（`serve` / `db migrate` / `devices` / `telemetry export` / `version`） | `main.go <= 120` 行薄入口；不含业务编排逻辑 |
| **组合根装配层** | `server/biz/app/` | 构造器 DI 装配、双 Hertz 实例、单 Run 令牌存储、窄接口桥接器与 `DrainState` 停机编排 | 零全局可变 Handler 单例；统一管理资源初始化与逆序释放 |
| **传输与协议层** | `server/biz/{router,handler,middleware,pack}/` | 11 域生成式 DI 路由、`StrictBinder` 反走私参数绑定、鉴权/网络边界/幂等中间件与 SSE/WS 网关 | `biz/handler/**` 严禁 import `biz/dal/**`，严禁使用裸 `map[string]any` 绕过 Proto DTO |
| **领域服务层** | `server/biz/service/` | 11 个顶层业务域及内聚子包（如 `bot/{inbox,memory,workitem}`、`harness/{core,native,claude,codex,agy,skills}`、`orchestrate/{swarm,mailbox,automation}`） | 跨领域调用通过 `ports` 窄接口解耦，禁止环形依赖 |
| **数据访问层** | `server/biz/dal/` | `DBPair`、`WriteTx` + Outbox、`goose` 迁移、`gorm/gen` 强类型模型与 `journal.Store` | 禁止 `biz/dal/adapters/` 二次包装；所有查询强制 `.WithContext(ctx)` |
| **Agent 内核层** | `server/pkg/agent/` | `loop`、`provider`、`tool`、`builtin`（17 工具）、`compaction`、`mcp`、`skill` | **严禁 import `server/biz/**`**；禁止引入黑盒 Agent 框架 |
| **通用基础库** | `server/pkg/{configs,constants,envguard,errno,eventbus,keylock,netguard,pairing,proc,pty,safefs,tracer,watcher}/` | 沙箱文件 `os.Root`、进程树/Job Object 回收、伪终端、防抖文件监听、SSRF 防护、97 项错误码与实时脱敏 | 跨包共享基础设施，零业务域依赖 |
| **独立 CLI** | `cli/` | `cmd/ello`、`tools/skillgen` 与 `internal/{api,clictx,commands/{collab,workbench,automation,system},output,schemadata,skillsdata,transport}`（24 命令组 / 108 条子命令） | `cli/go.mod` 严禁依赖 `server/`、GORM、SQLite、Hertz 或各大 LLM SDK |
| **无状态节点** | `server/cmd/ello-node/` | `join` / `start` / `status` / `doctor` / `probe` / `version` | 依赖图传递闭包严禁引入 `biz/dal`、`hostbridge/hub`、GORM、SQLite 或 Hertz |
| **薄图形客户端与桌面壳** | `client/packages/{app,desktop-contract,desktop-electron}/` | 根壳层（`LiveAppSidebar` / `LiveTopBar` / `LiveProviderQuota` / `LiveDeckOverlay`）、三层变焦路由（`/` `LiveAllBotsCanvas`、`/b/:botId` `LiveBotOverviewPage`、`/s/:sessionId` `SessionWorkbench` + `SplitWorkbenchCanvas`）、`/settings/usage` `LiveUsageSection` 与 Electron 40 冻结帧生产链路 | 仅消费 `docs/openapi.json` 生成的 `schema.d.ts` 与 SSE/WS 流；严禁在 React/Zustand 中复刻后端状态机或绕过控制面直写本地状态 |

---

## 5. 组合根启动、崩溃恢复与优雅停机生命周期

`server/cmd/ello-server/` 解析命令行参数后进入 `server/biz/app/` 组合根，按严格阶段管理进程生命周期（详细控制面机制见 [控制面架构](../backend/control-plane.md)）：

```mermaid
sequenceDiagram
    autonumber
    participant CLI as cmd/ello-server
    participant App as biz/app.New & Serve
    participant DB as dal.DBPair (SQLite WAL)
    participant Sched as session/scheduler
    participant Listeners as Public Hertz & Internal Bridge

    CLI->>App: 加载 YAML + Env + Flags 校验配置
    App->>App: 初始化 SecretRedactor / gopool PanicHandler / OTel Tracer
    App->>App: 原子加载或签发 api.token、connector.key、server_identity.json
    App->>DB: Open WriterDB(1) + ReaderDB(4) -> goose 迁移 -> PRAGMA foreign_key_check
    App->>App: 构造 11 域 Service/Handler + 注册 SetOnCommittedChange + 释放内置 skills/ello
    App->>Sched: RecoverOnStartup()：未完结 Run 标 interrupted、恢复可重试 Swarm 派发、排空空闲队列
    App->>Listeners: 并发启动 18421 公开监听与 127.0.0.1:0 内部桥接监听
    Listeners-->>App: 双监听 Dial 探活通过
    App->>App: 原子发布 ~/.ello/run/server.json 与 --ready-file
    Note over App,Listeners: 正常运行期（接收 HTTP / SSE / WS 与内部 Agent 回呼）
    CLI->>App: 收到 SIGINT / SIGTERM -> 触发 5s 有界 Shutdown
    App->>App: 1. 开启 DrainState（新写请求立即返回 503 SERVER_DRAINING）
    App->>Listeners: 2. CloseAllWS(1001) + 关闭公开/内部 Hertz 与活跃 SSE 流
    App->>Sched: 3. 停止自动化/连接器/Watcher + 按 PGID / Windows Job Object 回收子进程树
    App->>DB: 4. 清理自身 run/server.json -> 关闭 ReaderDB/WriterDB -> Flush OTel Spans
```

---

## 6. 核心架构取舍与扩展端口

### 6.1 关键架构取舍

1. **采用「独立 `ello` CLI + 本机 Internal Agent Bridge」，而非向外部 CLI 注入临时 MCP 配置**：
   - 在多会话并发下改写宿主机 `~/.claude` 或 `~/.codex` 的 MCP 配置文件会污染用户自身环境，且无法按单次 Run 粒度吊销权限。
   - Ello 改为在控制面内开启物理隔离的回环监听器（`/internal/v1/*` 与统一 `/v1/*` 受限路由），每轮 Run 签发一次性 `ert_*` `ELLO_RUN_TOKEN`（绑定不可变 `RunID / SessionID / BotID / ProjectID`，Run 结束即刻作废），并由 `ello` CLI 内嵌自包含离线手册（`ello skills get ello [--reference <topic>]` 与 `ello schema`），让四大引擎零污染调用宿主能力（详见 [AX-First CLI 与自包含技能分发架构](../backend/cli-ax-and-skills-architecture.md) 与 [本机 Internal Agent Bridge](../backend/internal-agent-bridge.md)）。
2. **Swarm 派发 `active_dispatch_id` 原子 Fencing**：
   - 跨 Bot 并行派发遇到超时改派时，迟到的旧 Worker 回写会覆盖新 Worker 成果。控制库在 `WriteTx` 内强制比对 `dispatch_id == swarm_tasks.active_dispatch_id`，过期回写直接拒为 `409 STALE_DISPATCH`（业务状态机见 [跨 Bot 邮箱与委派编排](../product/10-mailbox-and-delegation.md)）。
3. **同会话跨引擎 `session_harness_threads` 增量交接**：
   - 按 `(session_id, harness_id)` 记录各外部引擎原生引用 `native_ref` 与已同步节点锚点 `synced_up_to_node_id`。用户在同会话内来回切换引擎时，复用已有外部线程并仅同步 `synced_up_to_node_id` 之后的新增对话节点（自动剥离厂商私有加密推理块），兼顾上游缓存命中率与上下文连续性（详见 [多引擎执行协议](../backend/harness-protocols.md)）。

### 6.2 核心扩展接口清单

| 扩展端口 | 所在包目录 | 内置生产实现 |
| :--- | :--- | :--- |
| `agent.Provider` | `server/pkg/agent/provider/` | OpenAI（Chat Completions & Responses）、Anthropic Messages、Google Gemini、离线 `ScriptedProvider` |
| `tool.Tool` / `agent.ApprovalHook` | `server/pkg/agent/{tool,builtin}/` | 17 个原生工具 + MCP 动态适配工具；控制面注入三层权限与 `Inbox` 审批桥 |
| `harness.Adapter` | `server/biz/service/harness/{core,native,claude,codex,agy}/` | `native`（进程内）、`claude`（`stream-json`）、`codex`（`codex app-server`）、`agy`（`agy acp`） |
| `connector.Adapter` | `server/biz/service/connector/{core,feishu,github}/` | 飞书 WebSocket 长连接双向适配器、GitHub（`gh` / Webhook / 按需 ETag 304 轮询）适配器 |
| `hostbridge` 宿主通道 | `server/biz/service/hostbridge/{hub,protocol,node}/` | Electron 桌面端 `HostBridgeClient`、跨主机无状态节点 `ello-node` |
| `watcher.Backend` | `server/pkg/watcher/` | macOS 原生后端与跨平台 `fsnotify` 引用计数防抖监听器（含软链/Junction 守卫） |
| `tracer.Exporter` | `server/pkg/tracer/` | `none`（零开销）、本地 JSONL 文件导出器、OpenTelemetry OTLP（兼容 Langfuse v4） |
