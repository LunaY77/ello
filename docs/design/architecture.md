# 宏观架构

> 以事件为中心的常驻 Agent 设计正在落地，本文只保留仍然成立的内核部分；当前架构见仓库外的设计文档。

状态：内核部分已实现。本文描述内核 `ello_agent` 与外壳 `ello` 的边界、依赖方向、会话事实的归属与故障恢复。外壳的常驻进程与会话宿主尚未建立。

## 1. 设计目标

- Session 和 Agent 只依赖端口，不假设物理路径、本机文件系统或具体执行环境；具体实现由外壳的装配根（composition root）注入；
- 内核可以被第三方作为 SDK 导入后自行组装；
- 会话结构化状态可查询、可恢复，完整消息正文有唯一事实源；
- 不依赖 Redis、Kafka、独立消息队列或服务注册中心；
- 存储、执行环境和模型能力通过端口倒置，替换实现不改变 Session 和 Agent 的领域逻辑；
- 进程崩溃不会自动重复工具副作用。

## 2. 系统边界和模块

### 2.1 模块职责

| 模块 | 所在包 | 主要职责 | 拥有的状态 | 不负责的内容 |
| --- | --- | --- | --- | --- |
| Assembly（装配根） | `ello` | 读取配置、选择存储和执行环境实现、构造共享资源与会话钩子 | 进程级共享依赖 | 会话运行、参数解析 |
| Session | `ello_agent.session` | 单会话的记录、运行、修补和状态发布；会话列表与摘要 | 会话运行时状态和顺序不变量 | Provider 协议细节、物理路径 |
| Agent Runtime | `ello_agent` | 组装上下文，驱动模型请求与工具循环，处理继续/结束/中断 | 一次运行的临时上下文和控制状态 | 存储实现 |
| Model | `ello_agent.models` | 将统一模型契约转换为 provider 请求，处理流式事件、用量、取消和重试 | Provider 连接资源 | 工具执行策略 |
| Tools | `ello_agent.tools` | 暴露工具定义，执行调用，返回统一结果 | 工具注册 | 会话列表、消息事实 |
| Environment | `ello_agent.environment` | 文件、目录、环境变量、受管进程、信号和退出观察 | 执行资源句柄 | 模型历史、会话元数据 |
| Config | `ello` | 读取、合并、校验用户/项目配置 | 已解析配置 | 活动会话状态 |
| Errors | `ello_agent.errors` | 共享异常分类和错误码 | 错误根因和结构化诊断上下文 | 各领域错误的恢复策略 |
| Memory、Tracing、Observability | `ello` | 后台记忆抽取、Trace 管线、日志 sink | 各自的文件与 provider | Agent 决策 |

### 2.2 依赖方向

```text
外壳 ello
  Assembly（装配根）、Config、Memory、Tracing、Observability
       |
       v
内核 ello_agent
  Session -> Agent Runtime -> Model
                          -> Tools -> Environment
     |
     +-> SessionStore（会话事实与列表）
```

装配根构造并注入内核所需的全部端口实现；`ello_agent` 不导入 `ello`。

约束：

- Session、Agent、Environment、Model 不读取环境变量、`Path.home()` 或全局路径；`ELLO_HOME` 只在装配根读取一次；
- Agent Runtime 不依赖网络连接，只接收领域请求并发布领域事件；
- JSONL 路径和文件格式只出现在 `SessionStore` 的实现中；
- Model 不向上调用 Session，取消和重试通过显式控制接口传入；
- Environment 不读取全局当前会话或全局当前工作目录。

## 3. 装配根与 SDK 接入

权威设计见[装配根](../modules/assembly.md)。

### 3.1 端口与装配根

Session 依赖五个注入项（`SessionDeps`）：`SessionStore`（会话事实）、`EnvironmentFactory`（按执行目录构造 Environment）、`DefinitionCatalog`（定义 ref 到 `AgentDefinition`）、`RuntimeFactory`（执行目录的 `AgentRuntime`，含项目层配置）、`SourceFactory`（按执行环境和补全后的定义给出会话级 MessageSource）。Agent 依赖 `AgentRuntime` 和 `create_agent` 的会话级参数。装配根 `ello/assembly/` 只有一种装配形态，是唯一读取 `ELLO_HOME`、用户配置和日志目标的位置。

### 3.2 SDK 嵌入

第三方直接 import `ello_agent`、`ello_agent.session`、`ello_agent.environment`、`ello_agent.models` 的公共入口，自己构造 `AgentRuntime` 和 `SessionDeps`，不经过装配根，不读取 `ELLO_HOME`、`~/.ello` 或进程环境变量，也不向宿主进程输出日志（两个库默认 `logger.disable("ello_agent")`、`logger.disable("ello")`）。只要内存对话时可以只用 `create_agent`。

### 3.3 进程所有权

同一 `ELLO_HOME` 的会话存储同时只有一个写入进程，由 `ello.lock` 的实例锁 `<ELLO_HOME>/run/serve.lock` 保证；单个会话的写入另由 JSONL 文件上的 `flock` 保证。开发诊断工具可以只读打开存储。

## 4. 日志

应用日志由 Loguru 写入 `<ELLO_HOME>/logs/ello.log`，不进入会话记录，也不作为 Agent 状态或消息历史。配置集中在 `observability/logging.py`：结构化 JSON、`enqueue=True`、单文件 20 MB 轮转、保留 7 天并压缩、不输出异常处的局部变量值。具体规则见[可观测性设计](../modules/observability.md)。

## 5. 存储和事实归属

### 5.1 端口与事实归属

| 端口 | 保存 | 地位 | 定义位置 | 默认实现 |
| --- | --- | --- | --- | --- |
| `SessionStore` | 会话记录：头记录、`Message`、运行边界、compaction checkpoint、会话参数更新；以及由记录派生的会话列表 | 事实源 | `ello_agent.session` | `JsonlSessionStore`：按日期分层的 JSONL 文件（另有 `MemorySessionStore`） |

- 会话记录内的稳定 ID 是 `seq`：会话内从 0 开始连续递增。
- 会话摘要由记录派生，崩溃留下的未结束运行在读取时显示为 `interrupted`（[Session 的会话列表](../modules/session.md#会话列表)）。
- 替换存储（例如 PostgreSQL、对象存储）只需要新的端口实现；Session、Agent 不变。

### 5.2 提交顺序与恢复

```text
SessionStore 接收记录（flush）
  -> 观察者收到该记录
  -> 运行边界与终态 sync：返回后事实已持久，通知会话列表的变化
```

运行终态未知时，resume 为它追加 `interrupted` 终态；未配对的工具调用以"可能已执行"的失败结果配对，不会自动重放工具。

### 5.3 目录布局

```text
$ELLO_HOME/                      # 缺省 ~/.ello
├── config.toml
├── sessions/YYYY/MM/DD/
│   └── session-YYYY-MM-DDThh-mm-ss-<session-id>.jsonl
├── memory/                      # 记忆 topic 文件
├── traces/                      # [tracing] exporter = "file"
├── logs/ello.log
└── run/
    ├── bin/rg
    └── serve.lock               # 常驻进程的实例锁
```

- 会话记录是追加式 JSONL，每条记录写入后 flush，`sync` 执行 fsync；格式、读取规则和锁见 [Session](../modules/session.md)。流式增量不落盘，每条消息只存一次。
- 时间使用 UTC。`session-id` 编码创建时间，文件位置由 ID 直接算出，不扫描目录；标题、项目名和执行目录不进入物理路径。不支持 archive/unarchive。
- 后台任务是进程内运行时，不持久化。

### 5.4 错误边界

`ello_agent/errors/` 定义公共异常分类，错误码遵循 `A`、`B`、`C` 开头的五位字符串规范。Tool/Environment 业务失败作为 tool 消息交回模型；运行失败以 `run.ended(status="failed")` 记录的 `error_code` 结束，未知异常记为 `InternalError`，不暴露 traceback。

取消是控制结果，不作为普通失败重试；超时由发生超时的模块分类；运行级的未知终态统一记为 `interrupted`。模型适配层独自负责模型请求重试，其他层不重复重试。错误码和日志规则分别见[错误码规范](../modules/error-codes.md)、[异常与错误处理](../modules/error-handling.md)与[可观测性设计](../modules/observability.md)。

## 6. 扩展点

端口由消费方定义，适配器实现端口；领域模块不暴露 provider SDK 或文件路径。

| 端口 | 消费方 | 默认实现 |
| --- | --- | --- |
| `SessionStore` / `SessionWriter` | Session | `JsonlSessionStore`、`MemorySessionStore` |
| `MessageLog` | Agent 的 ContextManager、ReActLoop | `SessionWriter` |
| `EnvironmentFactory` / `Environment` | Session / 工具与 source | `LocalEnvironment` |
| `DefinitionCatalog` | Session | `BuiltinCatalog` |
| `ModelResolver` | Agent | `CatalogResolver` |
| `MessageSource` | ContextManager | 内置 source；Memory、Skill |
| `SessionObserver` | Session | 外壳的会话钩子扇出 |
| `SessionHook`（`ello.hooks`） | 外壳的会话宿主 | `MemoryService`、`Tracing` |
| `EventSink` | Agent 运行 | Trace |
| `UserLibrary` | Agent（用户级指令、skill）、`BuiltinCatalog` | `DirectoryLibrary(ELLO_HOME)` |

不建：`LargeValueStore`（没有调用方，工具输出由截断控制）、与 `SessionStore` 重复的 `MessageStore`、与 `ModelResolver`/`ToolScheduler` 平行的 `ModelProvider`/`ToolExecutor`。
