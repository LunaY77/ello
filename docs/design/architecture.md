# 宏观架构

本文描述 Ello 常驻个人 Agent 的整体架构：三层形态、模块职责与依赖方向、存储与事实归属、可靠性与故障恢复机制，以及核心端口与扩展点。

## 1. 设计目标

- **纯内核与常驻服务分离**：`ello_agent` 只负责单会话单 Agent 的运行逻辑，只依赖窄端口，不感知物理路径、配置来源或网络接入，可作为纯 Python SDK 独立嵌入；常驻调度、存储索引、多渠道接入与权限治理全部收归 Ello 服务 `ello`。
- **单进程常驻、零外部中间件**：整个常驻服务运行在单个 `ello serve` 事件循环内，控制面使用本地 SQLite（WAL），会话正文使用追加式 JSONL，不依赖 Redis、Kafka 或独立消息队列。
- **事实唯一且可对账**：控制面 `ello.db` 与会话正文 `SessionStore` 职责正交；崩溃恢复以已落盘的会话记录和数据库事务为事实依据，不凭内存队列推断交付状态。
- **不自动重放副作用**：崩溃留下的未配对工具调用、执行中断的审批操作和送达状态不明的渠道分片，均以显式失败或 `uncertain` 收口，避免重复产生外部副作用。
- **控制台与内核解耦**：桌面与 Web App 既是对话渠道也是控制台，只经服务的 HTTP API、长轮询与 SSE 流式输出交互，不直读本地文件或控制库。

## 2. 系统三层形态与外围

```text
+-------------------------------------------------------------------+
| 桌面与 Web 控制台：client/packages/app（Tauri v2 + React）         |
| 仅经 HTTP API + 长轮询 /v1/changes + SSE /v1/sessions/{sid}/stream |
+---------------------------------+---------------------------------+
                                  | HTTP / SSE（Bearer Token）
+---------------------------------v---------------------------------+
| 单进程常驻服务：ello serve（python/packages/ello）                 |
|  - HTTP/SSE API（Starlette + uvicorn）与飞书长连接渠道             |
|  - 控制面 Database（ello.db, SQLite WAL v4）与收件箱 Inbox         |
|  - 双通道 Worker（主助手通道 / 分派通道）、外发队列 Outbox、定时器 Timers |
|  - 分派 Delegate、双 Harness（Native / Claude Code）与执行边界      |
|  - 原生工具权限门禁 Approvals、记忆服务 MemoryService、自动标题    |
|  - 装配根 Assembly、配置 Config、日志 Logging、Tracing             |
+---------------------------------+---------------------------------+
                                  | 端口注入（SessionDeps / AgentRuntime）
+---------------------------------v---------------------------------+
| 纯 Python 内核：ello-agent（python/packages/ello-agent）           |
|  Session -> Agent / ReActLoop -> Models（OpenAI Responses SDK）    |
|                               -> Tools / ToolScheduler -> Env      |
|                               -> ContextManager / Sources          |
|                               -> SteerQueue / TaskRegistry         |
|      |                                                             |
|      +-> SessionStore（JSONL v3 会话正文）                          |
+-------------------------------------------------------------------+

外围组件：
- integrations/magpie：通过写入 $ELLO_HOME/models.json 为服务切换配置来源
- deploy/：Docker、macOS launchd 与 Linux systemd 部署模板与冒烟脚本
```

### 2.1 模块职责

| 模块 | 所在包 | 主要职责 | 拥有的状态 | 不负责的内容 |
| --- | --- | --- | --- | --- |
| Serve / Shell | `ello` | 进程生命周期、实例锁、API Token、宽限期停机、启动恢复与后台循环编排 | 运行中任务、渠道与健康视图 | Agent 内部推理循环 |
| Assembly / Config | `ello` | 唯一读取 `ELLO_HOME` 与 `config.toml`、构造共享依赖、凭证过滤与执行环境工厂 | 进程级共享依赖与只读配置 | 会话级运行决策 |
| Database / Inbox | `ello` | 单写者 SQLite WAL 控制库（v4）、同事务 `changes` 触发器、多来源事件入箱去重 | `ello.db` 控制面状态 | 完整消息正文 |
| Worker / Delegation | `ello` | 主助手通道与分派通道领取与合并窗口、分派创建/续接/取消、按落盘记录对账与回执 | 活动 `HarnessRun` 句柄 | 单轮 ReAct 执行 |
| Harness / Boundary | `ello` | 统一封装 `NativeHarness` 与 `ClaudeCodeHarness`、工作区读写根限制、原始流落盘与进程组回收 | 外部子进程句柄、`.raw.jsonl` | 控制面排队策略 |
| Outbox / Timers | `ello` | 按渠道拆片投递、去重窗口 `uncertain` 保护、免打扰时段顺延；单次提醒与周期日程（含系统 `dream`） | `outbox` / `outbox_parts` / `timers` | 具体渠道协议细节 |
| Approvals | `ello` | 原生工具 `ToolGate` 规则判定（allow / ask / deny）、审批记录入箱与已批准调用串行执行 | `approvals` 表与唤醒信号 | 工具内部业务逻辑 |
| Connectors / API | `ello` | 飞书长连接收发与重试、HTTP/SSE API 鉴权、附件入箱、长轮询 `/v1/changes`、实时响应 SSE | 长连接会话、内存 `Drafts` 订阅 | 会话正文持久化 |
| Memory / Tracing / Logging | `ello` | 后台记忆抽取与 `FacadeMemory` 包装、OpenTelemetry Trace 管线、Loguru 集中日志 | 记忆文件、trace span、日志文件 | Agent 主循环决策 |
| Session | `ello_agent.session` | 单会话创建/恢复、崩溃修补、记录追加与摘要派生 | 会话运行时与顺序不变量 | 多会话调度与渠道路由 |
| Agent Runtime | `ello_agent` | `create_agent`、ReAct Loop、ContextManager、ToolScheduler、SteerQueue、TaskRegistry | 单次执行临时上下文与控制状态 | 存储与网络接入 |
| Models / Tools / Environment | `ello_agent` | 无状态 Responses SDK 封装与重试、类型化工具契约与内置工具、本地执行环境抽象 | Provider 连接、文件读取态、受管进程 | 全局路径与配置读取 |
| App（控制台） | `client/packages/app` | 连接门禁、会话树、实时响应与步骤视图、分派与原始记录查看、活动/记忆/审批/设置视图 | 本地偏好与界面视图状态 | 任何本地磁盘或控制库写入 |

### 2.2 依赖方向与边界约束

依赖严格单向流动：`client/packages/app` →（HTTP/SSE）→ `ello` →（Python 导入与端口注入）→ `ello_agent`。`ello_agent` 绝不导入 `ello`（由单元测试 `python/tests/unit/packaging/test_boundaries.py` 强制守护）。

核心约束：

- `ello_agent` 内任何模块不读取环境变量、`Path.home()` 或全局路径；`ELLO_HOME` 只在 `ello.assembly.Paths.from_env` 读取一次。
- JSONL 物理路径和文件格式只出现在 `SessionStore` 的实现中，其余模块只消费 `SessionRecord` 与 `Message`。
- 模型请求与重试由内核 `models/` 与 `ReActLoop` 统一负责，底层 SDK 内置重试关闭（`max_retries=0`），服务不重复重试模型调用。
- 服务的权限门禁（`ToolGate`）、主助手工具（`timer`、`send_message`、`delegate`）与执行边界（`roots`、`env`）全部通过端口和构造函数注入内核，不反向污染内核接口。

## 3. 装配根、SDK 嵌入与进程所有权

### 3.1 装配根与端口注入

`Session` 通过 `SessionDeps` 接收五个端口：`SessionStore`（会话事实）、`EnvironmentFactory`（按目录构造执行环境）、`DefinitionCatalog`（解析 `AgentDefinition`）、`RuntimeFactory`（返回 `AgentRuntime`）和 `SourceFactory`（按环境和补全后的定义构造会话级 `MessageSource`，包括 `SkillCatalogSource` 与 `MemoryIndexSource`）。

服务装配根 `ello/assembly/build.py`（见[装配根](../modules/assembly.md)）读取 `<ELLO_HOME>/config.toml`，启用库日志、准备 bundled `rg` 路径、构造凭证过滤器与共享 `Assembly`；随后由 `Shell`（见[常驻服务](../modules/shell.md)）在单个事件循环中组装控制库、收件箱、外发队列、定时器、权限门禁、双 Harness、Worker、飞书渠道和 HTTP/SSE API。

### 3.2 SDK 嵌入

第三方可直接导入 `ello_agent`、`ello_agent.session`、`ello_agent.environment`、`ello_agent.models`、`ello_agent.events`、`ello_agent.tools`，自行构造 `AgentRuntime` 与 `SessionDeps`，不经过服务装配根，不触碰 `ELLO_HOME` 或用户配置。两个 Python 包在导入时默认执行 `logger.disable("ello_agent")` 与 `logger.disable("ello")`，不会向宿主进程输出非预期日志；仅需内存对话时可直接调用 `create_agent`。

### 3.3 进程所有权

同一 `ELLO_HOME` 同时只允许一个 `ello serve` 写入进程，由 `ello.lock.InstanceLock` 持有 `<ELLO_HOME>/run/serve.lock` 保证（锁生命周期覆盖启动恢复、监听与停机全过程）。单个会话的 JSONL 写入另由文件 `flock` 保护。

## 4. 日志与可观测性

应用诊断日志集中在 `ello/observability/logging.py` 由 Loguru 统一配置，不进入会话记录或模型历史：

- 传入日志文件路径 `<ELLO_HOME>/logs/ello.log` 时，同时向 `sys.stdout` 和该文件输出结构化 JSON（`serialize=True`）；
- 文件 sink 开启 `enqueue=True`，按 `10 MB` 轮转，保留 `5` 份 `.gz` 压缩历史；
- 全部 sink 固定设置 `diagnose=False`：异常只记录调用栈，不输出局部变量值，防止将 API key 或凭据写入日志。

结构化 Trace 由可选的 `ello.tracing`（OpenTelemetry 管线，导出到本地 `traces/` JSONL 或 Langfuse）通过 `SessionHook` 旁路接入，默认 `[tracing] exporter = "none"`。具体规则见[可观测性设计](../modules/observability.md)。

## 5. 存储与事实归属

### 5.1 双存储职责边界

Ello 采用**控制面索引与会话正文分离**的双存储模型，职责清晰正交：

| 存储 | 物理位置与格式 | 保存内容 | 地位与职责 |
| --- | --- | --- | --- |
| 控制面 `Database` | `$ELLO_HOME/ello.db`（SQLite WAL，`user_version = 4`，`foreign_keys = ON`，`busy_timeout = 5000`） | `sessions`（会话索引、父子与日程关联、外部 `harness_ref`）、`routes`（渠道当前会话）、`events`（收件箱队列与去重键）、`runs`（任务生命周期、续跑链、`harness_pid`、`attended`）、`timers`（提醒与日程）、`outbox` 与 `outbox_parts`（逐片投递账本）、`approvals`（审批记录与执行结果）、`changes`（增量变更序号） | 调度、路由、排队、投递、审批与增量通知的事实源 |
| 会话正文 `SessionStore` | `$ELLO_HOME/sessions/YYYY/MM/DD/session-<ts>-<id>.jsonl`（追加式 JSONL 第 3 版）；外部 Harness 另附同前缀 `.raw.jsonl` | 会话头 `session.created`、消息 `item`（Responses 原始 item + 会话元数据）、`run.started`、`run.ended`、`compaction`、`prune`、`session.updated`；外部 Harness 原始输出流（`claude-code/stream-json`、`antigravity/stream-json`） | 对话正文、任务结果与恢复对账的唯一事实源 |

关键不变量：

- 会话记录内的稳定主键是单调递增的 `seq`（从 0 开始）；每条记录写入后 `flush`，工具轮次和任务终态执行 `fsync`（`sync()`）。流式输出增量只走内存 `Drafts` 经 SSE 推送，绝不落盘。
- `ello.db` 的临时触发器在 `sessions`、`runs`、`outbox`、`outbox_parts`、`timers`、`approvals` 发生插入或更新时，于同一事务内向 `changes` 表写入自增 `seq`；`memory` 与 `models` 变更由 `db.notify(...)` 显式写入。App 通过 `GET /v1/changes` 长轮询该序号驱动视图同步。
- 物理时间一律使用 UTC；`session-id` 编码创建时间，可直接算出 JSONL 物理路径，不扫描目录。

### 5.2 `$ELLO_HOME` 目录布局

```text
$ELLO_HOME/                                      # 缺省 ~/.ello
├── config.toml                                  # 唯一用户配置文件
├── models.json                                  # [models] source = "file" 时的默认模型清单
├── ello.db                                      # 控制面 SQLite（WAL 模式，附 -wal/-shm）
├── AGENTS.md                                    # 用户级通用指令（可选）
├── ELLO.md                                      # 用户级 Ello 补充指令（可选）
├── agents/                                      # 用户自定义 Agent 定义（*.md，同名覆盖内置）
├── skills/                                      # 用户级 Skill 目录
├── memory/                                      # 持久记忆 topic 文件与状态
├── sessions/YYYY/MM/DD/
│   ├── session-YYYY-MM-DDThh-mm-ss-<id>.jsonl   # 会话正文（JSONL v3）
│   └── session-YYYY-MM-DDThh-mm-ss-<id>.raw.jsonl # 外部 Harness 原始流（按需生成）
├── workspace/
│   └── inbox/                                   # 收件附件存放目录
├── logs/
│   └── ello.log                                 # 结构化 JSON 日志（10 MB 轮转，保留 5 份 .gz）
├── traces/                                      # [tracing] exporter = "file" 的 span JSONL
└── run/
    ├── serve.lock                               # 常驻进程的实例锁
    ├── api.token                                # HTTP/SSE API Bearer Token（0600 原子写入）
    └── bin/rg                                   # 链接的 bundled ripgrep，追加至命令 PATH 末尾
```

## 6. 可靠性与故障恢复

### 6.1 单写者事务与对账

- `Database.transaction()` 统一使用 `BEGIN IMMEDIATE` 开启同步事务，事务体内严禁跨 `await`；提交且实际修改行数变化时，触发内存 `asyncio.Event` 唤醒长轮询等待方。
- 每条进入 `Inbox` 的事件带有 `(source, external_id)` 唯一键，重复送达幂等忽略；交付给内核运行后，用户消息的 `meta.input_id` 记为 `event:<id>` 并落盘。启动恢复与正常收口均以会话记录中已出现的 `input_id` 与 `run.ended` 对账，不依赖易失内存状态。

### 6.2 启动恢复与残余进程回收

`ello serve` 监听端口之前先执行 `recovery.recover()` 与 `approvals.recover()`：

1. **外部进程组核验回收**：对所有遗留 `status='running'` 的外部 Harness（`claude-code`、`antigravity`）任务，按登记的 `harness_pid` 核验该进程确为独立进程组和会话组长，并检查其启动环境中的 `ELLO_RUN_ID=<run_id>`（macOS 经 `KERN_PROCARGS2` / `proc_pidpath`，Linux 经 `/proc/<pid>/environ` 与 `exe`），确认身份匹配后才终止整个进程组，杜绝 PID 复用误杀。
2. **按落盘记录对账**：读取对应会话的只读 JSONL 记录：
   - 若记录中已存在该 `run_id` 的非 `interrupted` `run.ended`，直接按记录补完控制面终态与回执；
   - 否则将该任务标为 `interrupted`，逐条核对本轮领取的事件：已写入记录（`event:<id>` 已见）、安全可续且未超过 `recovery.max_resumes` 的，创建下一次 `attempt` 的续跑任务；未写入记录的事件退回 `pending` 等待重新领取；不可续跑或超限的事件标为 `failed`，向父会话写失败回执或向用户发出打断通知。
3. **未配对工具修补不重放**：原生会话在 `Session.resume` 时调用 `interruption_repairs()`，为未结束的 `run.started` 追加 `run.ended(status="interrupted")`，为未收到结果的 `function_call` 补齐 `outcome="failed"` 的 `function_call_output`（说明会话被打断、该调用可能已执行也可能未执行），**绝不自动重放工具**。
4. **审批执行态收敛与清理**：上次重启时处于 `executing` 的审批统一转为 `uncertain` 并写入 `approval.answered` 事件，提示用户自行确认；清理超过 7 天的旧 `changes` 记录。

### 6.3 宽限期停机

收到 `SIGTERM` 或 `SIGINT` 时：

1. 调用 `shell.drain()` 取消渠道接收器和定时器，将 Worker 置为 `stopping`（HTTP 写接口随即返回 `503 B2011`）；
2. 先确保所有外部 Harness 进程组结束（`worker.stop_external()`）；
3. 等待 Worker 在 `recovery.shutdown_grace_seconds` 内自然收口；若宽限期耗尽仍有原生任务未完，**不向内核注入取消**，直接 `os._exit(0)` 保留 `running` 行与未结束的会话记录，交由下次启动自动续跑；
4. 宽限期内完成收口时，正常关闭 HTTP 服务、等待后台记忆抽取排空（最多 5 秒）、刷新 Trace 导出器并关闭 SQLite 连接。

### 6.4 外发队列分片与 `uncertain` 保护

`Outbox` 在写入消息时即按目标渠道的 `split()` 拆成不可变分片落入 `outbox_parts`，逐片标记 `sending`（记录首次发送时刻 `sending_at`）后调用渠道发送：

- 发送失败且明确被渠道拒绝（`rejected`）并可重试时按 `backoff_seconds` 退避重试；超过 `max_attempts` 或不可重试时标记 `dead`。
- 渠道返回结果不明（`unknown`）或重试跨过渠道幂等去重窗口（`dedupe_window`）时，分片与外发队列行转入 `uncertain` 并停止自动重发，避免重复骚扰用户；用户核实后可通过 App 或接口显式裁定“确认已送达”或“重新发送”。
- 非用户主动触发的消息（如 `proactive` 与无人值守 `notice`）在配置了 `[quiet_hours]` 时自动顺延至免打扰时段结束后的最早时刻（`not_before`）再投递。

### 6.5 错误边界

`ello_agent.errors` 统一定义对外安全异常和 `A`/`B`/`C` 五位字符串错误码（见[错误码规范](../modules/error-codes.md)与[异常与错误处理](../modules/error-handling.md)）。工具与环境业务失败转为 `outcome="failed"` 的工具结果交回模型决策；未捕获的内部异常在运行边界收敛为 `InternalError`（`A0001`），仅在日志中保留根因调用栈，不向模型或外部渠道暴露内部堆栈。

## 7. 扩展点与默认实现

端口由消费方定义，适配器按职责实现端口；核心领域模块不暴露具体 provider SDK、SQLite 语句或渠道协议。

| 端口 | 定义 / 消费位置 | 默认实现 |
| --- | --- | --- |
| `SessionStore` / `SessionWriter` | `ello_agent.session` | `JsonlSessionStore`（生产）、`MemorySessionStore`（测试/嵌入） |
| `MessageLog` | `ello_agent.context` / `ReActLoop` | `SessionWriter` |
| `EnvironmentFactory` / `Environment` | `ello_agent.environment` / 工具与 Source | `LocalEnvironment`（支持 `roots` 边界与受控 `env`） |
| `DefinitionCatalog` | `ello_agent.session` | `ello.agents.AgentCatalog`（内置 + `$ELLO_HOME/agents/`） |
| `ModelResolver` / `RunModelResolver` | `ello_agent.models` / `Agent` | `CatalogResolver`（`config`）、`FileResolver`（`file`）、`StaticResolver`（测试/嵌入） |
| `MessageSource` | `ello_agent.context.ContextManager` | `SystemPromptSource`、`ProjectInstructionsSource`、`EnvironmentInfoSource`、`SkillCatalogSource`、`MemoryIndexSource` |
| `ToolGate` | `ello_agent.tools.ToolScheduler` | `ello.permissions.Approvals.gate`（见[权限与审批](../modules/permissions.md)） |
| `Harness` / `HarnessRun` | `ello.harness` / `Worker` | `NativeHarness`、`ClaudeCodeHarness`（外包 `FacadeMemory`；见[分派与 Harness](../modules/delegation.md)） |
| `ConnectorSender` / `ConnectorSource` | `ello.connectors` / `Outbox` & `Shell` | `AppSender`、飞书连接器（`ello.connectors.feishu`；见[连接器抽象](../modules/connector.md)） |
| `SessionObserver` / `SessionHook` | `ello_agent.session` / `ello.hooks` | `Tracing`（OpenTelemetry 导出）、`MemoryService` |
| `EventSink` | `ello_agent.runtime` / `Agent` | `SessionObserver` 扇出与外部轨迹订阅方 |
| `UserLibrary` | `ello_agent.library` / `AgentRuntime` | `DirectoryLibrary(ELLO_HOME)` |

各子系统详细设计见：[Agent 架构](./agent.md)、[常驻服务](../modules/shell.md)、[分派与 Harness](../modules/delegation.md)、[权限与审批](../modules/permissions.md)、[Session](../modules/session.md)、[部署与运维](../modules/deployment.md)。
