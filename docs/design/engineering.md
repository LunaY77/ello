# 工程基础

状态：第三阶段进行中；宏观架构、Agent 架构、字符串错误码、Loguru 选型和工程基础原则已确认，具体异常工程测试规则继续确认。

## 目标

确定 Python Server、Agent 内部包、Client、TUI、跨语言契约、测试、代码规范和第一段实现的工程组织。工程结构必须能承载持续增加的工具、Memory、Skill、后台任务和 Multi-Agent，而不把完整领域压缩进单个巨大文件。

## 已确认

- Python Server 使用 asyncio、Pydantic v2、LiteLLM（钉死版本，直接使用它的 Chat Completions 面）、SQLAlchemy 2.x async、aiosqlite、Alembic、Loguru、uv、setuptools、Ruff、Pyright、pytest 和 pytest-asyncio；Python 具体小版本在运行时打包验证时固定。
- Server、Client 和 TUI 分离；Client 使用纯 TypeScript，TUI 保留 React + Ink；所有前端工程位于根目录 `client/` 下，Client 不依赖 UI。
- TypeScript 使用严格类型检查和 Vitest；Python schema 是跨语言协议唯一来源，TypeScript 类型由 codegen 生成。
- Agent 第一段实现完成内存 TaskRegistry、ReAct Loop 闭环、命名模型档案、真实 Provider 与模型请求重试，离线测试使用 `ScriptedCompletion`；再接入持久化、真实 Environment、Code Mode、Multi-Agent 和跨进程边界。
- Agent 内部采用完整目录级分包；工具、Memory、Skill 和 orchestration 不压缩成单个文件。
- 生成 JSON Schema 与 Server、Client 平级，放在仓库根目录 `api/`；Client 位于根目录 `client/`，与 `python/`、`api/` 平级。
- Agent 能力包按真实职责拆分；不使用 MVC 作为 Agent 内部模板。能力包可以包含 `model.py`、`service.py`、`interfaces.py`、`source.py`，只有真实需要时才增加 `loader.py`、`index.py`、`repository.py` 或 `integrations/`。
- `ports.py` 统一命名为 `interfaces.py`；具体外部实现按职责命名，例如 `sqlite_store.py`、`local_loader.py`，不强制建立抽象的 `adapters/` 目录。
- codegen 使用 Python Pydantic schema 导出 JSON Schema；采用 `json-schema-to-typescript` 生成 TypeScript 类型，Ajv 直接加载同一 JSON Schema 做运行时校验。
- `api/`、`python/`、`client/` 平级；`pnpm-workspace.yaml` 位于 `client/`，所有前端包位于 `client/packages/`。`api/` 按 `api/schema/v1/` 和 `api/fixtures/v1/` 保存生成 schema 和跨语言样例；破坏性协议变更进入新版本目录。
- 每个 Python 能力包只从 `__init__.py` 或明确的 `api.py` 导出公共对象；调用方不直接导入内部实现文件。
- Server 测试按 `unit/`、`integration/`、`contract/` 分层；第一段工程先建立完整目录、配置和测试入口，再填充内存 Agent 闭环。
- Python 代码是 `python/` 下的 uv workspace（虚拟根 `python/pyproject.toml`，一个 `uv.lock`），两个包：`ello-agent`（导入名 `ello_agent`，Agent 框架）与 `ello`（导入名 `ello`，harness）。各包由 setuptools 构建，版本取自各自的 `__version__`；`ello_agent` 不导入 `ello`，由 `tests/unit/packaging/test_boundaries.py` 检查。Python 依赖不混入 `client/` 的 pnpm workspace。
- `ello` 包提供 `python -m ello` 和 `ello-server` 两个入口；`app.py` 只负责进程入口分派，依赖装配属于 `assembly/`（[装配根](../modules/assembly.md)），Agent 与 Session 不负责进程启动、socket 监听或配置读取。
- 协议 schema 由 `protocol.METHODS`、`NOTIFICATIONS` 一次生成为 `api/schema/v1/protocol.schema.json`（另有 `tools.schema.json`），fixtures 按 `methods/`、`errors/`、`notifications/`、`streams/` 分目录，TypeScript 类型生成到 `client/packages/protocol/src/generated/`（[协议 v1 的生成物](../protocol/README.md#生成物)）。
- 离线测试使用 `ello_agent.models.ScriptedCompletion`（脚本产出文本片段或增量 dict，组装成 LiteLLM 流式块），经 `StaticResolver` 注入；测试工具直接继承 `Tool[Args]`（输出默认为 `str`）；不创建 Ello 自己的模型或消息模拟类型。
- 第一段统一验证命令为 `make check`，依次执行 Python lint/type/test、schema 生成一致性检查、TypeScript typecheck 和 Vitest，全部离线；调用真实模型的冒烟测试位于 `python/tests/live/`，只由 `make test-live`（`ELLO_LIVE_TESTS=1`）运行。
- docstring 使用中文，只要求模块、公共类和公共函数；私有 helper 靠命名表达意图，注释只解释“为什么”。不设置 docstring 覆盖率合同测试。
- Python Transport 使用 `websockets` 承载远端 WebSocket/WSS 和本机 Unix socket WebSocket，底层并发使用 asyncio；不引入 FastAPI。
- JSON-RPC 使用 `protocol/` 自己实现的薄 codec，Pydantic 模型负责 envelope 校验，codec 只负责请求 ID、方法路由和错误映射。
- `pyproject.toml` 使用 `requires-python = ">=3.12,<3.14"`；直接依赖使用合理范围，uv.lock 锁定完整版本，CI 和发布使用 lockfile。
- `make schema` 负责导出 JSON Schema 和生成 TypeScript 类型；`make check` 在临时目录重生成并比较结果，生成物不一致直接失败。
- Server 工程命令以 `[project.scripts]` 暴露，实现在 `ello/devtools/`，在 `python/` 下执行：`uv run check`、`uv run lint`、`uv run codegen [--check]`、`uv run test-live`；根目录 Makefile 只编排这些命令和 `pnpm --dir client`。
- 根目录只做工程编排：Makefile、python/、client/、api/、docs/；pnpm workspace 和所有前端包位于 `client/` 内，Python 命令通过 uv run，TypeScript 命令通过 `pnpm --dir client`。

## Agent 内部包布局候选

Python 分两个包。`ello-agent` 是框架：一个 Agent 在一个会话里怎么跑，嵌入方只依赖它；`ello` 是 harness：多会话宿主、协议、传输、装配与进程入口。规划中的目录标注了所属模块文档。

```text
python/
├── pyproject.toml               # workspace 根：成员、ruff、pyright、pytest
├── uv.lock
├── packages/
│   ├── ello-agent/src/ello_agent/
│   │   ├── api/                 # create_agent、Agent.stream/run、公共导出
│   │   ├── definition/          # AgentDefinition、Markdown loader、BuiltinCatalog、内置定义
│   │   ├── context/             # ContextManager、MessageSource、MessageLog 端口、Compactor
│   │   ├── loop/                # 直接的 ReAct Loop、model request 边界、tool-call 组装
│   │   ├── tools/
│   │   │   ├── base.py          # Tool[Args, Output]、ToolContext、ToolDisplay
│   │   │   ├── registry.py      # ToolRegistry、冲突检查和按名称选择
│   │   │   ├── scheduler.py     # ToolScheduler、ToolRound、串行/并发、blocking/background
│   │   │   ├── builtin/         # 内置 coding 工具，一个工具一个模块；共享代码在 _*.py
│   │   │   ├── dispatch.py      # 规划：ToolDispatch（见 modules/code-mode.md）
│   │   │   └── code_mode/       # 规划：run_code 工具（见 modules/code-mode.md）
│   │   ├── queue/               # SteerQueue、队列项、steer/follow-up 交付
│   │   ├── tasks/               # TaskRegistry、状态、取消和 executor
│   │   ├── skills/              # Skill 发现与校验、catalog MessageSource（见 modules/skills.md）
│   │   ├── orchestration/       # 规划：委派、父子路由（Multi-Agent）
│   │   ├── memory/              # 规划：记忆存储与索引 MessageSource（见 modules/memory.md）
│   │   ├── environment/         # Environment 端口（base.py）、LocalEnvironment（local.py）
│   │   ├── session/             # Session、SessionDeps 与端口（SessionStore、EnvironmentFactory、DefinitionCatalog）、JsonlSessionStore
│   │   ├── models/              # ModelResolver、模型档案、RetryPolicy 和 provider 构造（唯一导入 provider SDK 处）
│   │   ├── errors/              # 错误码与对外安全异常
│   │   ├── runtime.py           # AgentRuntime、EventSink
│   │   └── events.py            # AgentEvent 判别联合（公开模块）
│   └── ello/src/ello/
│       ├── runtime/             # Engine：多会话宿主、运行、待应答请求、事件扇出（见 modules/engine.md）
│       ├── store/               # Stores、InputQueue 的文件与内存实现；sql/：SQL 会话存储与队列（ello[sql]）
│       ├── protocol/            # JSON-RPC Pydantic schema 唯一来源
│       ├── transport/           # Unix socket 与 TCP 上的 WebSocket 监听、Peer 实现与关闭（见 modules/transport.md）
│       ├── config/              # 用户层与项目层配置的解析、合并与校验（只被 assembly 导入，见 modules/config.md）
│       ├── assembly/            # 装配根：Paths、Profile（LOCAL）、build、Assembly（见 modules/assembly.md）
│       ├── daemon/              # 本机 daemon：实例锁、start/status/stop（见 modules/daemon.md）
│       ├── cli/                 # ello-server serve（组装 Engine、协议层与传输层）
│       ├── observability/       # Loguru 配置（不导入 config、agent）
│       ├── schedule/            # 规划：定时任务（见 modules/schedule.md）
│       ├── memory/              # 规划：记忆服务、后台抽取（见 modules/memory.md）
│       ├── tracing/             # 规划：OpenTelemetry 管线（见 modules/observability.md）
│       ├── trajectory/          # 规划：Trajectory（见 modules/trajectory.md）
│       ├── devtools/            # 工程脚本：check、lint、codegen、test-live
│       └── app.py               # 进程入口分派
└── tests/                       # 一棵测试树覆盖两个包
```

每个目录拥有自己的公共入口、内部实现和测试；调用方不穿透到实现文件。`agent/tools/builtin/` 可以继续按工具拆文件或子目录，不把所有工具放进一个模块。`agent/memory`、`agent/skills` 和 `agent/orchestration` 同样保持独立内部结构。

边界约束：`agent/tools` 不拥有文件系统实现；`agent/memory` 和 `agent/skills` 通过 Context 的 MessageSource contribution 接入，不反向依赖 ReAct Loop；`agent/orchestration` 只管理 AgentDefinition、AgentSpawner、TaskRegistry 和父子消息，不复制 Loop；`agent/tasks` 是后台任务基础，不依赖具体工具名称。

### 拆分粒度和依赖层次

Python 包按能力组织，文件按真实职责拆分。一个 `.py` 文件可以承载同一职责下的多个类和函数；只有出现独立状态、独立测试边界、多个实现或明显不同的外部依赖时才新增文件或子包。

每个 Agent 能力包遵循最多三层的依赖方向：

```text
public.py / __init__.py
  -> core.py / service.py
  -> interfaces.py
     -> integrations/（需要时才存在）
```

- `public`：对外稳定入口和导出类型；
- `core`：纯领域状态，不依赖网络、ORM、文件路径或具体 provider；
- `service`：协调核心状态和端口调用；
- `interfaces`：由消费方定义的窄协议；
- `integrations`：SQLite、JSONL、provider、Environment 或外部服务实现，只在确有外部技术边界时创建，具体文件按职责命名。

不采用 MVC 作为 Agent 内部模板。Transport/RPC 层承担 Controller 类似的入口职责；Agent 内部使用“能力包 + 端口/适配器 + 服务协调”：ReActLoop、ContextManager、ToolScheduler、TaskRegistry 和 AgentCoordinator 是不同核心服务，彼此通过窄端口协作。Memory、Skill 等能力包拥有自己的读取、索引和服务代码，通过 `MessageSource.contribute()` 接入 Context，不直接依赖 ReActLoop 或 Transport。

推荐的实际粒度如下：

```text
agent/
├── api/                           # agent.py：create_agent、Agent 公共 API
├── definition/                    # model.py、loader.py、catalog.py（BuiltinCatalog）
├── context/                       # manager.py、sources.py、compaction.py
├── loop/                          # react.py、request.py、state.py
├── tools/                         # base.py、registry.py、scheduler.py、builtin/
├── queue/                         # model.py、service.py
├── tasks/                         # model.py、registry.py、executors.py
├── orchestration/                 # spawner.py、delegation.py、routing.py
├── memory/                        # model.py、errors.py、store.py、source.py
├── skills/                        # model.py、loader.py、source.py（catalog 渲染与预算）
├── runtime.py                     # AgentRuntime、EventSink
└── events.py                      # AgentEvent 判别联合
```

这棵树表达能力边界，但不要求每个目录一开始拥有全部文件。`tools/builtin/` 可以按工具能力继续拆分；小型能力保持单文件，避免为形式上的分层制造空模块。

`interfaces.py`、`loader.py`、`index.py`、`repository.py` 和 `integrations/` 都是按真实职责增量添加的文件或目录，不是每个能力包的固定模板。

## 仓库根目录候选

```text
ello-refactor/
├── api/                    # 生成的 JSON Schema、fixtures 和版本记录
├── python/                 # Python uv workspace：ello-agent、ello 和 uv.lock
├── client/                 # 前端工程根、pnpm workspace 和所有前端包
│   ├── pnpm-workspace.yaml
│   ├── package.json
│   └── packages/
│       ├── protocol/       # 生成的 TypeScript 传输类型
│       ├── client/         # 纯 TypeScript Client
│       ├── tui/            # React + Ink 产品入口
│       └── app/            # React + Tauri 桌面与 Web App（见 modules/app.md）
├── benchmark/              # Agent/Server 公共接口驱动的评测实现
├── tests/                  # 跨进程、安装、PTY 和真实任务验收
└── docs/
```

Python schema 源码位于 `python/packages/ello/src/ello/protocol/`；生成 JSON Schema 写入 `api/schema/`，生成的 TypeScript 类型写入 `client/packages/protocol/src/generated/`。`api/` 不承载手写的第二套协议定义。

## 已确认的跨语言 codegen 方向

```text
Pydantic protocol models
  -> model_json_schema()
  -> api/schema/*.schema.json
  -> TypeScript type codegen
  -> Client Ajv runtime validation
```

生成组合采用 `json-schema-to-typescript` 生成 TypeScript 类型，Ajv 直接加载 `api/schema/` 做 Client 运行时校验；不额外生成一套手写 Zod schema。`datamodel-code-generator` 不作为并行生成器，只有真实验证证明当前组合不能表达协议时才重新评估。

JSON Schema 本身由 Pydantic 原生导出，不手写 schema。生成命令、版本锁定、schema 兼容检查和 Client 生成类型落点已固定为 `api/schema/v1/`、`api/fixtures/v1/` 和 `client/packages/protocol/src/generated/`。

## 异常与日志工程约束

- 共享异常分类放在 `ello_agent/errors/`；领域错误由产生它的模块定义，在 Transport、Agent 或 Task 等边界映射一次。
- Tool/Environment 业务失败映射为 `outcome = "failed"` 的 tool 消息；未知异常映射为安全的 `InternalError`，根因只保留在服务端诊断上下文。
- 取消、超时与 `uncertain` 状态分别建模；模型请求重试只在 ReActLoop 按 RetryPolicy 执行一层，provider SDK 自带重试关闭。
- Loguru 只在 `observability/logging.py` 配置，由装配根调用；业务包不自行创建 sink。两个库在各自的 `__init__.py` 中 `logger.disable("ello_agent")`、`logger.disable("ello")`，装配根启用。日志和会话记录分开管理，本机日志不建立统一脱敏层。

## 待决

- `agent/` 内部各子包第一段实现的具体公共入口和测试覆盖范围。
- 错误码枚举的代码组织、协议 fixtures 和异常映射的具体测试规则。
- 格式化、lint、类型检查、测试和 CI 的具体规则。
- 构建、打包、发布和迁移约束。

## 测试布局

```text
python/tests/
├── unit/                # 按模块分目录：agent、environment、session、models、engine（runtime）、storage、protocol、daemon、…
│   └── packaging/       # 包边界：ello_agent 不导入 ello
├── integration/         # 穿过公共 API 的端到端行为；daemon/、transport/ 是跨进程
├── contract/            # 协议 fixtures 与 schema 漂移
└── live/                # 真实模型，只由 make test-live 运行
```

能力包可以放紧邻实现的测试 fixture；跨模块、跨进程和真实 provider 测试放在 `python/tests/`。

## 当前实现基线

第一段实现 `agent/` 的 definition、context、tools、queue、tasks、loop 和 api，以及 `models/`、`config/` 的真实模型接入；目录边界先建立，真实功能按依赖图逐步填充。其余目录在有真实调用方前可以只保留明确的公共入口和测试装配，但不把未来领域压进一个临时巨型文件。
