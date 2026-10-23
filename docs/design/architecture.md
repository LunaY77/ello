# 宏观架构

状态：主体设计已确认。宏观架构的系统边界、部署形态、存储原则、中间件边界、生命周期、字符串错误码和日志策略已经确认；§3 基座与部署 profile 由 T1 落地。

## 1. 设计目标

Ello Server 是基座：同一套 Engine、Session 和 Agent 核心，既可以被第三方作为 SDK 导入后自行组装，也可以按部署 profile 启动为服务。本机 Coding Agent 是基座内置的默认 profile：用户执行 `ello`，Client 连接本机共享 daemon；daemon 持有 Agent 运行、会话和执行环境，Client 退出不影响任务。个人助理 claw 是同一基座部署到云服务器上的另一个 profile。

宏观架构必须同时满足：

- Session 和 Agent 只依赖端口，不假设物理路径、本机文件系统或具体执行环境；部署形态之间的差异全部由装配根（composition root）按 profile 注入；
- Client 和 Agent 执行解耦，TUI 退出不结束任务；
- 本机 profile 中同一 `ELLO_HOME` 只有一个共享 daemon，避免多个 Server 各自维护一套会话状态；
- 会话结构化状态可查询、可恢复，完整消息正文有独立事实源；
- 首版不依赖 Redis、Kafka、独立消息队列或服务注册中心；
- 存储、执行环境、认证和模型能力通过端口倒置，替换实现不改变 Engine 和 Agent 的领域逻辑；
- daemon 崩溃、Client 断线和升级不会自动重复工具副作用。

## 2. 系统边界和模块

### 2.1 模块职责

| 模块 | 主要职责 | 拥有的状态 | 不负责的内容 |
| --- | --- | --- | --- |
| Assembly（装配根） | 按部署 profile 读取配置、选择存储和执行环境实现、构造共享资源 | 进程级共享依赖 | 会话运行、协议、参数解析 |
| Launcher | 解析本机启动目标，发现 socket，抢占启动锁，启动 daemon，等待健康握手 | 本次 Client 的连接目标和启动过程 | 会话运行、模型请求、持久化正文 |
| Client | 发送请求、维护请求关联、建立订阅、把快照和事件交给 UI | 本连接的请求和订阅投影 | Agent 调度、工具执行、存储写入 |
| Server Transport | Unix socket/WebSocket 连接、握手、JSON-RPC 路由、每连接输出队列 | 连接身份、协议状态、发送缓冲 | Agent loop、数据库业务事务 |
| Engine | 管理会话注册表和跨会话调度 | 活动会话句柄 | UI、传输类型、具体存储实现 |
| Session | 管理单会话的记录、运行、队列、快照和状态发布 | 会话运行时状态和顺序不变量 | Provider 协议细节、连接生命周期、物理路径 |
| Agent Runtime | 组装上下文，驱动模型请求与工具循环，处理继续/结束/中断 | 一次运行的临时上下文和控制状态 | Client 连接、存储实现 |
| Model | 将统一模型契约转换为 provider 请求，处理流式事件、用量、取消和重试 | Provider 连接资源和协议状态 | 会话队列和工具执行策略 |
| Tools / Code Runtime | 暴露工具定义，执行原生调用或 Code Mode 程序，返回统一结果 | 工具注册和 worker 生命周期 | 会话列表、网络路由、消息事实 |
| Environment | 文件、目录、环境变量、受管进程、信号和退出观察 | 执行资源句柄 | 模型历史、会话元数据 |
| Storage | 实现会话存储与输入队列端口 | 数据库连接、文件句柄 | Agent 决策、网络连接 |
| Config | 读取、合并、校验用户/项目配置 | 已解析配置 | 活动会话状态、运行队列 |
| Errors | Server 共享异常分类和跨层错误映射 | 错误根因和结构化诊断上下文 | 各领域错误的产生与恢复策略 |
| Observability | 结构化日志、Trace/Trajectory 装配 | Logger、sink 和关联上下文 | 业务状态、Agent 决策 |

模块可在工程阶段合并为包，但职责方向不改变。`Server` 是 Transport、Engine、Config、Storage 和运行时装配的进程边界；`Client` 是独立进程，不能因为共享协议而拥有 Server 状态。

### 2.2 依赖方向

```text
进程入口（daemon / claw server）
  -> Assembly（profile）
       |
Launcher -> Client -> Transport --+
                   Channel -------+-> Engine -> Session -> Agent Runtime
                 Scheduler（A6）--+              |             |
                                                 |             +-> Model
                                                 |             +-> Tools / Code Runtime -> Environment
                                                 |
                                                 +-> SessionStore（事实与列表）/ InputQueue（未交付输入）
```

Assembly 构造并注入箭头右侧所有端口的实现；箭头右侧的包不导入 Assembly 或 Config。

约束：

- Engine 不导入 React、TUI、WebSocket 类型或具体数据库实现；
- Agent Runtime 不依赖网络连接，只接收领域请求并发布领域事件；
- Storage 的 ORM、SQLAlchemy、SQLite 驱动、JSONL 路径和文件格式只出现在适配实现；
- Session、Agent、Environment、Model 不读取环境变量、`Path.home()` 或全局路径；`ELLO_HOME` 只在装配根读取一次；
- Model 不向上调用 Session，取消和重试通过显式控制接口传入；
- Environment 不读取全局当前会话或全局当前工作目录；
- Client 不直接访问 Server 存储。

## 3. 基座、部署 profile 与 SDK 接入

权威设计见[装配根与部署 profile](../modules/assembly.md)。

### 3.1 端口与装配根

Session 依赖五个注入项（`SessionDeps`）：`SessionStore`（会话事实）、`EnvironmentFactory`（按执行目录构造 Environment）、`DefinitionCatalog`（定义 ref 到 `AgentDefinition`）、`RuntimeFactory`（执行目录的 `AgentRuntime`，含项目层配置）、`SourceFactory`（按执行环境和补全后的定义给出会话级 MessageSource）。Agent 依赖 `AgentRuntime` 和 `create_agent` 的会话级参数。装配根 `ello/assembly/` 按 profile 构造这些实现，是唯一读取 `ELLO_HOME`、用户配置和日志目标的位置。

### 3.2 部署 profile

profile 是装配根中的一个常量，只列部署形态之间真正不同的维度：

| 维度 | local（本机） | claw（C2） |
| --- | --- | --- |
| 入口 | daemon + Unix socket；`ello -p`（[daemon](../modules/daemon.md)） | WSS + bearer token（C1）、[Channel](../modules/channel.md)、Scheduler（A6） |
| 默认定义 | `ello` | `claw` |
| Environment | `LocalEnvironment`，继承进程环境变量 | `LocalEnvironment`，cwd 限定在挂载的 workspace，环境变量白名单 |
| 日志 | `<ELLO_HOME>/logs/ello.log` | stdout（交给 Docker） |
| 存储 | `JsonlSessionStore(<ELLO_HOME>/sessions)` + `FileInputQueue(<ELLO_HOME>/state/queue)` | 文件或 SQL（`ello[sql]`），由 profile 选一种 |
| 用户目录 | `ELLO_HOME` | `ELLO_HOME` |

新增 profile 只改 `assembly/`、新的进程入口和内置定义，不改 Session 和 Agent。

### 3.3 SDK 嵌入

第三方直接 import `ello_agent`、`ello_agent.session`、`ello_agent.environment`、`ello_agent.models` 的公共入口，自己构造 `AgentRuntime` 和 `SessionDeps`，不经过装配根，不读取 `ELLO_HOME`、`~/.ello` 或进程环境变量，也不向宿主进程输出日志（两个库默认 `logger.disable("ello_agent")`、`logger.disable("ello")`）。只要内存对话时可以只用 `create_agent`。顶层 `ello` 门面等第二个外部产品出现时再定形态。

### 3.4 本机 profile

一个 `ELLO_HOME` 对应一个共享 daemon。普通 `ello` 命令启动 Client/Launcher；如果健康握手失败，Launcher 调用启动器 `ello-server daemon` 拉起独立 daemon 进程并等待 `<ELLO_HOME>/run/daemon.sock` 可连接，然后 Client 连接它。唯一性由 daemon 在整个生命周期内持有的实例锁 `<ELLO_HOME>/run/daemon.lock`（`flock`）保证：并发启动时只有一个进程取得锁并监听。权威设计见 [daemon 与 Launcher](../modules/daemon.md)。

```text
ello 命令
  |
  +-- Launcher --发现/启动--> ello-server daemon
  |                              |
  +------------ Unix socket -----+
                                 |
                          Engine / Session / Agent
                                 |
                         本机 Model / Tools / Environment
```

Client 全部退出不停止 daemon；daemon 第一版不因空闲自动退出。显式 `ello daemon stop`、系统关闭和升级 drain 流程可以停止它。开发和测试可以通过不同 `ELLO_HOME` 运行隔离实例，但这是环境隔离，不是用户会话模型。

本机 profile 的 headless 入口是 TS Client 的 `ello -p`（脚本、CI、benchmark），它与 TUI 一样经 Launcher 连接 daemon，非交互运行同样经过 Engine（[非交互模式](../modules/print-mode.md)）。

### 3.5 claw profile

claw 在 Docker 容器中运行，只挂载专用 workspace 和数据卷；入口是 App（WSS + token）、IM Channel 和定时任务。Client 不隐式上传本机文件、环境变量或进程能力；执行目录、模型凭据、工具进程和会话数据都在容器内。详细设计属于 C1、C2、C3。

### 3.6 进程所有权

同一 `ELLO_HOME` 的会话存储同时只有一个写入进程：本机是 daemon，claw 是容器内的 Server。开发诊断工具可以只读打开存储，但不参与产品调用链；多个 Client 通过协议复用 Server，而不是各自打开存储。

## 4. 通信和中间件

第一版不引入外部服务型中间件。通信和基础设施为：

| 场景 | 选择 | 作用 |
| --- | --- | --- |
| 本机 Client–Server | Unix socket | 不占用 TCP 端口，权限受本机用户目录控制 |
| 远端 Client–Server | WebSocket/WSS | 支持双向事件和长运行任务 |
| 业务消息 | JSON-RPC | 请求、响应、通知和错误的统一契约 |
| Server 并发 | Python `asyncio` | 连接、会话和模型流式事件并发 |
| 结构化状态 | SQLite（本机默认实现） | 会话查询、队列、运行状态和索引 |
| 会话事实 | JSONL（本机默认实现） | 追加式消息和运行事件正文 |
| Server 应用日志 | Loguru | 本机结构化诊断日志；与会话事实分开保存 |
| 进程发现 | socket、锁和健康握手 | 发现唯一 daemon 并处理启动竞态 |

Redis、Kafka、独立 broker、服务注册中心和外部任务队列不属于第一版部署依赖。需要扩展时，Engine 依赖队列、Storage、Authenticator 和 Model 端口；替换实现不改变 Session 和 Agent 的领域接口。

Server 应用日志由 Loguru 写入，不进入会话记录，也不作为 Agent 状态或消息历史。日志配置集中在 `observability/logging.py`，输出目标由 profile 决定：本机为 `<ELLO_HOME>/logs/ello.log`，claw 为 stdout。输出使用结构化 JSON 和 `enqueue=True`，单文件达到 20 MB 时轮转，历史日志保留 7 天并压缩。具体规则见[可观测性设计](../modules/observability.md)。

## 5. 连接、握手和安全边界

### 5.1 本机

socket 位于 `<ELLO_HOME>/run/`，目录和 socket 只允许当前用户访问。Launcher 不能仅凭 socket 文件存在就认为 daemon 可用，必须完成健康探测和协议握手。握手包含协议版本、Server 版本与构建 commit、daemon ID 和 `ELLO_HOME` 身份（只对本机连接返回），字段见[协议 v1](../protocol/README.md#握手)。

多个 Client 同时启动时：只有一个 daemon 进程取得实例锁并监听，其余启动尝试在读取配置前退出并等待 socket 可连接，然后连接已启动的 daemon。启动失败必须报告根因，不启动第二个 daemon（[daemon 与 Launcher](../modules/daemon.md#启动器流程)）。

### 5.2 远端

远端只接受 WSS。Client 校验证书并携带显式 bearer token；Server 根据 token 建立连接身份和权限。握手完成协议版本和能力协商，版本或能力不兼容时返回明确错误，不静默降级到另一执行环境。

认证通过 `Authenticator` 端口装配，第一版实现 bearer token，后续可以替换 OAuth、mTLS 或其他身份系统。

协议错误对象使用五位字符串 `code`。请求未被接受时通过 JSON-RPC error 返回；运行已接受后以 `run.ended(status="failed")` 记录的 `error_code` 返回（[协议 v1](../protocol/README.md#错误映射)）。Client 根据错误码和结构化数据处理错误，不依赖文案。

## 6. 存储和事实归属

### 6.1 端口与事实归属

| 端口 | 保存 | 地位 | 定义位置 | 本机默认实现 |
| --- | --- | --- | --- | --- |
| `SessionStore` | 会话记录：头记录、`Message`、运行边界、compaction checkpoint、会话参数更新；以及由记录派生的会话列表 | 事实源 | `ello_agent.session` | `JsonlSessionStore`：按日期分层的 JSONL 文件（另有 `MemorySessionStore` 与 `ello[sql]` 的 `SqlSessionStore`） |
| `InputQueue` | 已接收、尚未交付的输入 | 只存在于这里，交付后删除 | `ello.runtime` | `FileInputQueue`：每会话一个 JSON 文件（另有内存与 SQL 实现） |

- 会话记录内的稳定 ID 是 `seq`：会话内从 0 开始连续递增。
- 每个 profile 只选一组实现，不双写、不在启动时重建投影；会话摘要由记录派生，崩溃留下的未结束运行在读取时显示为 `interrupted`（[存储设计](../modules/storage.md)）。
- 替换存储（例如 PostgreSQL、对象存储）只需要新的端口实现，由 profile 选择；Engine、Session、Agent 不变。

### 6.2 提交顺序

```text
SessionStore 接收记录（flush）
  -> 发布 Client 事件（已打开会话的订阅者；见 Engine）
  -> 交互边界/运行终态 sync：返回后事实已持久，通知会话列表的变化（session.changed）
  -> 已交付的输入从 InputQueue 移除
```

已打开会话的订阅者在记录 flush 之后即收到它，transcript 实时出现；断电丢失的尾部记录与已显示的临时输出同属可丢失内容，重连以快照为准（[Engine](../modules/engine.md#发布入口)）。

进程在输入写入记录之后、从队列移除之前退出时，下一次打开会话按记录对账，不把同一输入重复加入模型历史。运行终态未知时，resume 为它追加 `interrupted` 终态；未配对的工具调用以"可能已执行"的失败结果配对，不会自动重放工具。

### 6.3 本机默认实现

```text
$ELLO_HOME/                      # 缺省 ~/.ello
├── config.toml
├── sessions/YYYY/MM/DD/
│   └── session-YYYY-MM-DDThh-mm-ss-<session-id>.jsonl
├── state/queue/<session-id>.json   # 未交付的输入（有时才存在）
├── logs/
│   ├── ello.log
│   └── daemon.stderr.log        # daemon 装配前的错误
└── run/
    ├── bin/rg
    ├── daemon.sock              # daemon 监听期间存在
    └── daemon.lock              # 实例锁与 daemon 身份
```

- 会话记录是追加式 JSONL，每条记录写入后 flush，`sync` 执行 fsync；格式、读取规则和锁见 [Session](../modules/session.md)。流式增量不落盘，每条消息只存一次。
- 时间使用 UTC。`session-id` 编码创建时间，文件位置由 ID 直接算出，不扫描目录；标题、项目名和执行目录不进入物理路径。第一版不支持 archive/unarchive。
- 本机 profile 不使用数据库；选用 SQL 存储的 profile 的表结构与迁移约定见[存储设计](../modules/storage.md)。后台任务是进程内运行时，不持久化。TODO(A6)：定时任务的存储随定时任务恢复时按本节重新设计（[定时任务](../modules/schedule.md#对存储的需求)）。

### 6.5 错误和日志边界

共享 daemon 的 Server 使用 `ello_agent/errors/` 定义公共异常分类，并在 Transport、Agent 或 Task 等对外边界映射为稳定协议错误、工具结果或运行终态。错误码遵循 `A`、`B`、`C` 开头的五位字符串规范。Tool/Environment 业务失败作为 tool 消息 交回模型；未知异常终止当前运行并映射为不暴露 traceback 的 `InternalError`。异常保留根因供本机诊断，Client 不接收内部堆栈。

取消是控制结果，不作为普通失败重试；超时由发生超时的模块分类；`uncertain` 只用于结果无法确认的后台任务，是恢复状态，不是通用的异常类别；运行级的未知终态统一记为 `interrupted`。ModelAdapter 独自负责模型请求重试，其他层不重复重试。

Loguru 应用日志与会话记录分离。本机 profile 的日志只供本机用户排障，不设置统一脱敏层；claw profile 的日志写 stdout，并保证 `SecretStr`、bearer token 和 Channel 凭据不以明文出现（C2）。错误码和日志规则分别见[错误码规范](../modules/error-codes.md)与[可观测性设计](../modules/observability.md)。

## 7. daemon 生命周期和失败边界

进程层（锁、信号、退出码、停止命令）见 [daemon 与 Launcher](../modules/daemon.md)，停止与 drain 的领域语义见 Engine。

| 场景 | 行为 |
| --- | --- |
| daemon 不存在 | Launcher 抢锁、启动独立进程、等待握手 |
| 多个 Client 同时启动 | 一个启动者，其余等待并连接 |
| Client 断开 | daemon 和 Session 继续运行；Client 可从快照重连 |
| daemon 正常停止 | 默认拒绝有活动运行的停止请求，或先进入 drain |
| daemon 强制停止 | 中断活动运行（`cancelled`）；未能写出终态的运行在恢复时标为 `interrupted` |
| daemon 崩溃 | 会话事实保留；列表显示 interrupted，resume 修补运行状态，不重放副作用 |
| 协议不兼容 | 握手失败并报告版本，不静默降级 |
| 升级 | 停止接收新运行，等待活动运行收口，替换资源后重启 |
| 慢 Client | 每个连接独立的有界发送缓冲，发送等待形成背压；事件在订阅缓冲中合并，溢出时结束订阅，Client 重新订阅取新快照；停止读取的连接在写超时后断开，Client 重连（[传输层](../modules/transport.md#慢连接与死连接)） |

共享 daemon 是所有本机会话的进程故障边界；每个 Session 仍有独立队列和运行控制，单一会话不能占用全局锁阻塞其他会话。

## 8. 宏观调用链

### 8.1 新建会话并提交输入

```text
Client -> JSON-RPC session.create
       -> Transport 校验请求和连接身份
       -> Engine 解析配置并创建 Session
       -> SessionStore 写 session.created
       -> 返回 session snapshot

Client -> JSON-RPC session.input
       -> Session 将输入写入 InputQueue
       -> 返回 accepted（只表示已接收）
       -> Session 控制器在交付边界取出队列
       -> Agent Runtime 读取历史、组装上下文、调用 Model
       -> Tools / Code Runtime -> Environment
       -> SessionStore 写入并 sync
       -> Transport 向所有订阅 Client 发布事件
```

### 8.2 重连

```text
Client -> 连接并完成握手
       -> session.subscribe(session_id)
       -> Server 在同一 revision 取得 Engine 快照和增量入口
       -> 返回快照（会话状态、队列、进行中的响应、用量）
       -> 发送之后的 session.event
       -> Client 以 session.read 补齐 transcript，重建 UI 投影
```

快照和增量入口必须属于同一订阅边界，避免快照读取和订阅建立之间丢事件。没有 `last_revision` 续传，重连一律取新快照。实时 delta 可以合并；完整正文经 `session.read` 从会话记录读取（[协议 v1](../protocol/README.md#sessionread)）。

## 9. 扩展点

第一版不部署外部中间件，但核心使用端口倒置。端口由消费方定义，适配器实现端口；领域模块不暴露 SQLAlchemy、SQLite、WebSocket、provider SDK 或文件路径。

| 端口 | 消费方 | 默认实现 | 工作包 |
| --- | --- | --- | --- |
| `SessionStore` / `SessionWriter` | Session、Engine、export/fork | `JsonlSessionStore` | T1 |
| `MessageLog` | Agent 的 ContextManager、ReActLoop | `SessionWriter` | 已有 |
| `EnvironmentFactory` / `Environment` | Session / 工具与 source | `LocalEnvironment` | T1 |
| `DefinitionCatalog` | Session、Engine | `BuiltinCatalog` | T1（M1 扩展目录） |
| `ModelResolver` | Agent | `CatalogResolver` | 已有 |
| `MessageSource` | ContextManager | 内置 source；Memory、Skill | 已有（A4、A5） |
| `SessionHook` | Engine | `MemoryService`（空闲与关闭时抽取记忆） | Memory |
| `EventSink` | Agent 运行 | Trace（O1） | 已有 |
| `SessionStore` | Session、协议层的会话列表 | JSONL；内存；SQL | 已有 |
| `InputQueue` | Engine | 文件；内存；SQL | 已有 |
| `UserLibrary` | Agent（用户级指令、skill）、`BuiltinCatalog` | `DirectoryLibrary(ELLO_HOME)` | 已有 |
| `Authenticator` | WSS Transport | bearer token | C1 |
| `ChannelAdapter` / `ChannelBindings` | `ChannelService` | 飞书适配器 / `SqliteChannelBindings` | [Channel](../modules/channel.md) |

不建：`LargeValueStore`（没有调用方，工具输出由截断控制）、与 `SessionStore` 重复的 `MessageStore`、与 `ModelResolver`/`ToolScheduler` 平行的 `ModelProvider`/`ToolExecutor`。

## 10. 定时任务

权威设计见[定时任务](../modules/schedule.md)。

`ScheduleService`（`ello/schedule/`）把 cron 和一次性两种计划保存在 SQLite 的 `schedules` 表中，用 1 秒一次的轮询扫描到期任务，不维护内存定时器。到期时经 Engine 向目标会话投递一条 follow_up 输入，之后的执行复用已有的 Session、Context、ReActLoop、ToolScheduler 和 TaskRegistry，不创建另一套 Agent 执行循环。

- 重叠：cron 任务的目标会话正在运行或有未交付输入时，本次跳过并记录；一次性任务不跳过，排在当前运行之后。
- 错过：停机期间错过的触发在启动后只补跑一次，多个错过的时刻合并为一次。
- 幂等：投递输入的 ID 由任务 ID 和计划时刻组成，崩溃后重复处理同一时刻不会重复进入历史。
- 入口：模型通过 [schedule 工具](../tools/schedule.md)管理当前会话的任务，App 通过 `schedule.*` 方法管理全部任务；只有 daemon 和 claw server 运行扫描，exec 不运行。


## 11. 宏观验收场景

以下场景构成宏观架构完成后的系统验收边界：

1. 两个 Client 自动连接同一个本机 daemon，并看到同一会话；
2. Client 退出后 daemon 继续运行任务，Client 重连后取得一致快照和后续事件；
3. 同一会话的多个输入按顺序入队，并在模型边界批量交付；
4. 不同会话并行运行，慢 Client 不阻塞其他会话；
5. daemon 崩溃后，已发生工具副作用不被重放，未交付输入不丢失；
6. daemon 停止和升级能正确拒绝、drain 或标记不确定运行；
7. 远端任务的模型、工具、Code Runtime、文件和产物均发生在远端；
8. 本机实现重新打开 SQLite 和会话 JSONL 后能恢复会话列表、消息定位和运行边界；
9. 两个 Client 同时首次启动时只产生一个 daemon；
10. 协议版本、认证失败、socket 权限错误和慢连接都有明确错误行为。

## 12. 明确不属于宏观阶段的内容

以下内容不阻塞宏观架构完成，在后续阶段按依赖继续设计：

- Agent Runtime 的内部循环、上下文压缩、工具调度和 Code Mode worker 细节；
- SQLite 字段类型、迁移工具和 JSONL codec 的最终实现；
- Python 版本、Web 框架、LiteLLM 的使用面（Chat Completions）与 provider 覆盖；
- TypeScript Client/TUI 包布局和跨语言 schema 生成工具；
- 大值阈值、压缩策略和清理任务的具体参数；
- 发布、平台运行时打包、CI 和旧实现迁移。

这些细节若与本文件的状态所有权、事实归属或部署边界冲突，必须先修改本文件中的宏观决定。
