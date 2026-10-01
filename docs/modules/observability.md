# 可观测性

状态：设计。日志（Loguru）已实现；Trace 在本文件定义，Trajectory 见 [Trajectory](trajectory.md)。

Server 产生三类旁路事实，内容、消费方和生命周期各不相同，只共享关联 ID：

| 类别 | 事实源 | 消费方 | 内容 | 保留 |
| --- | --- | --- | --- | --- |
| 日志 | Loguru，`observability/logging.py` | 本机用户排障 | 诊断事件、错误根因 | 20 MB 轮转、7 天 |
| Trace | OpenTelemetry span，`tracing/` | Langfuse、本地 JSONL 文件 | run、模型请求、工具、compaction、Environment 操作的父子关系、耗时、状态、token；原文受 content policy 控制 | 由 exporter 的后端决定 |
| Trajectory | 会话记录的一段，`trajectory/` | Benchmark、训练与评测数据管线 | 一次运行的完整 observation/action/result 与结果 | 用户自行管理 |

关联：root run 的 trace ID 就是 `run_id`（32 位十六进制），Trajectory 以 `(session_id, run_id)` 定位，日志字段带 `session_id`、`run_id`。三者都不进入 Agent Loop：Agent 核心只发布已有的 `AgentEvent`，不知道有人在观测。

## 日志

Server 使用 Loguru。日志配置只由 `observability/logging.py` 负责，业务模块不自行添加 sink：

```python
def configure_logging(target: Path | TextIO) -> int:
    """替换全部 handler 并返回新 handler 的标识；可重复调用。

    target 为文件路径时创建父目录，以 JSON 写入，按 20 MB 轮转、保留 7 天的压缩历史、enqueue=True；
    为文本流时以 JSON 写入该流（claw 的 stdout、测试）。
    """
```

- 只由[装配根](assembly.md)调用，目标由部署 profile 决定：本机为 `<ELLO_HOME>/logs/ello.log`，claw profile 为 stdout。`observability/` 不导入 `config/`、`agent/`，不读取 `ELLO_HOME`。
- `ello_server/__init__.py` 调用 `logger.disable("ello_server")`，装配根在 `build` 开头 `logger.enable("ello_server")`：作为 SDK 被导入时，库内日志不输出到宿主进程的 handler。
- 开发前台可增加 stderr sink。

日志和会话记录分离。日志保存运行诊断和关联字段；本机 profile 的日志只供本机用户排障，不建立统一脱敏层。统一字段包括 `request_id`、`session_id`、`run_id`、`task_id`、`trace_id`、事件名、状态、耗时和错误摘要。

错误根因保留在 Server 本机诊断日志中；JSON-RPC 对 Client 返回稳定的字符串错误码和可读消息，不返回 traceback。错误码清单见[错误码规范](error-codes.md)。

OpenTelemetry SDK 自己的导出失败经标准库 `logging` 输出到 stderr（daemon 为 `logs/daemon.stderr.log`），不桥接进 Loguru：只有 tracing 开启时才会出现，桥接需要一个额外的 handler 而没有新的消费方。

## Trace

### 职责与边界

`ello_server/tracing/` 拥有：

- 一个进程内的 trace 管线：`TracerProvider`、span processor、exporter（本地 JSONL 文件或 Langfuse）与它们的关闭；
- run、工具调用、compaction、Environment 操作四类 span 的构造，以及 content policy；
- 模型请求 span 的接入设置（交给 Pydantic AI 原生的 `InstrumentedModel` 产生）；
- Langfuse 字段映射：trace ID、`session.id`、tags、observation 类型。

不负责：

- 产生 Agent 事件（`agent/`）、会话记录（`session/`）、钩子的注册与转发（`engine/`）；
- 模型请求 span 的内容与 token 属性：由 Pydantic AI 的 `InstrumentedModel` 按 OpenTelemetry GenAI 语义写入，Ello 不复制；
- 指标（metrics）、日志导出到 OTLP、采样策略；
- Trajectory（[Trajectory](trajectory.md)）。

依赖：`engine`（`SessionHook` 端口）、`agent`（事件类型、`AgentDefinition`）、`session`（记录模型）、`environment`（端口）、`models`（`CatalogResolver` 的 `instrument` 参数）、Pydantic AI 的 `pydantic_ai.models.instrumented`；`opentelemetry-api`（Pydantic AI 的传递依赖）在导入时使用，`opentelemetry-sdk` 与 OTLP exporter 属于 optional extra `tracing`，只在 `build_tracing` 构造管线时导入。`agent/`、`session/`、`engine/`、`environment/`、`models/` 不导入 `tracing/`；只有装配根导入它。

### 接入点

Agent 核心不增加任何 hook。每一层 span 都来自已有的扩展点：

| 层级 | 来源 | 接入方式 |
| --- | --- | --- |
| run（Agent 一次运行） | `RunStarted` 与终态事件 | Engine 的[会话钩子](engine.md#会话钩子)返回的观察者 |
| 模型请求（含 compaction 摘要、自动标题） | Pydantic AI `InstrumentedModel` | `CatalogResolver(instrument=...)` 包装解析出的模型 |
| 工具调用 | `ToolCalled`、`ToolFinished` | 同一个观察者 |
| compaction | `CompactionStarted`、`ContextCompacted`、`CompactionFailed` | 同一个观察者 |
| Environment 操作 | `files.*`、`commands.run/spawn` | 装配根用 `Tracing.environment` 包装 `EnvironmentFactory` |
| 子 Agent task | 子 Agent 的 `RunStarted` | 同一个钩子为子 Agent 返回的观察者；span 经上下文继承成为委派工具 span 的子节点 |

父子关系不靠 ID 拼接，靠 OpenTelemetry 的上下文（`contextvars`）：

- 观察者的回调在产生事件的 task 内同步执行（[Engine 发布入口](engine.md#发布入口)）。收到 `RunStarted` 时，观察者在 producer task 内把 run span 设为当前 span（`context.attach`）；之后该 task 内的模型请求 span 自动成为它的子节点。
- `ToolScheduler` 为每个调用创建子 task（`TaskGroup`），子 task 复制 producer task 的上下文。`ToolCalled` 与 `ToolFinished` 都在这个子 task 内发出，观察者在其中 attach 与 detach 工具 span；工具内的 Environment 操作因此落在工具 span 之下，并发调用互不干扰。
- 自动标题任务由 ActiveSession 在收到第一条用户输入记录时创建，此时 run span 已是当前 span，标题请求的模型 span 成为 run 的子节点。
- 子 Agent 的 producer task 在委派工具调用的上下文中创建时，子 run span 自动成为委派工具 span 的子节点，属于同一个 trace。

这一机制已用 `opentelemetry-sdk 1.45.0` 与 `pydantic-ai 1.107.6` 实测：`InstrumentedModel` 的 `chat` span、`TaskGroup` 子 task 中的工具 span 与其下的 Environment span、`create_task` 创建的旁路请求，父子关系都正确。

不采用 `AgentRuntime.event_sinks`：runtime 按生效配置缓存、被多个会话共享，sink 收到的事件只有 `run_id`，得不到会话 ID 与定义名，而 Langfuse 的会话视图需要 `session.id`。会话钩子按会话 attach，正好提供这份身份。

### 公共契约

`ello_server.tracing` 导出 `ContentPolicy`、`LangfuseExporter`、`TracingConfig`、`Tracing`、`JsonlSpanExporter`、`build_tracing`。

#### 配置模型

```python
type ContentPolicy = Literal["metadata", "full"]


class LangfuseExporter(BaseModel):
    """Langfuse 的 OTLP/HTTP 端点与凭据。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    base_url: HttpUrl                    # 例如 http://localhost:3000；不提供缺省，避免误发到云端
    public_key: str = Field(min_length=1)
    secret_key: SecretStr | None = None  # 与 secret_key_env 二选一
    secret_key_env: str | None = None    # 都缺省时读 LANGFUSE_SECRET_KEY


class TracingConfig(BaseModel):
    """`[tracing]`：是否导出 trace、导出到哪里、是否包含原文。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    exporter: Literal["none", "file", "langfuse"] = "none"
    content: ContentPolicy = "metadata"
    langfuse: LangfuseExporter | None = None
    # model_validator：exporter == "langfuse" 时 langfuse 必填；secret_key 与 secret_key_env 同时给出时报错
```

| 字段 | 消费方 |
| --- | --- |
| `exporter` | `build_tracing`：`none` 返回 None；`file` 写 `<home>/traces/`；`langfuse` 构造 OTLP exporter |
| `content` | 观察者与 `InstrumentationSettings(include_content=...)`；见 [content policy](#content-policy) |
| `langfuse.base_url` | OTLP 端点 `{base_url}/api/public/otel/v1/traces` |
| `langfuse.public_key`、`secret_key`、`secret_key_env` | `Authorization: Basic base64(public:secret)` |

`TracingConfig` 定义在 `tracing/config.py`，由 `ElloConfig.tracing` 组合（与 `[context]` 的 `CompactionPolicy` 同样的归属方式）。只在用户层设置：项目层出现 `[tracing]` 按[配置](config.md#项目层的限制)报错，不受信的仓库不能打开远端导出或改变 content policy。

#### 构造与装配

```python
def build_tracing(config: TracingConfig, *, traces_dir: Path, profile: str,
                  environ: Mapping[str, str] = os.environ) -> Tracing | None:
    """按配置构造进程的 trace 管线；exporter == "none" 时返回 None 且不导入 opentelemetry.sdk。

    Raises:
        ValueError: 未安装 `tracing` extra（消息提示 `pip install 'ello-server[tracing]'`）；
            Langfuse 的 secret 环境变量不存在或为空。
    """


class Tracing:
    """一个进程的 trace 管线；实现 Engine 的 SessionHook。只由 build_tracing 与测试构造。"""

    def __init__(self, exporter: SpanExporter, *, content: ContentPolicy, profile: str) -> None: ...

    @property
    def instrumentation(self) -> InstrumentationSettings:
        """交给 CatalogResolver(instrument=...)；tracer_provider 为本管线，version=5，
        include_content = (content == "full")，include_binary_content=False。"""

    def environment(self, factory: EnvironmentFactory) -> EnvironmentFactory:
        """返回包装后的工厂：每个 Environment 的文件与命令操作在有当前 span 时产生子 span。"""

    def attach(self, session_id: str, definition: AgentDefinition) -> SessionObserver: ...
    def closed(self, session_id: str, *, deleted: bool) -> None: ...

    async def aclose(self) -> None:
        """在线程中 force_flush（5 秒期限）后 shutdown provider；幂等。"""


class JsonlSpanExporter(SpanExporter):
    """每个 span 一行 JSON（ReadableSpan.to_json(indent=None)），写入 `<dir>/traces-YYYY-MM-DD.jsonl`（UTC 导出日期）。"""

    def __init__(self, directory: Path) -> None: ...
```

| 成员 | 调用方 |
| --- | --- |
| `build_tracing` | 装配根 `build`（[装配根](assembly.md#build)） |
| `Tracing(exporter, ...)` | `build_tracing`；测试传 `InMemorySpanExporter` |
| `instrumentation` | 装配根构造 `CatalogResolver` |
| `environment` | 装配根包装 `profile.environment(config, paths)` |
| `attach`、`closed` | Engine（`hooks=assembly.hooks`）；子 Agent 由多 Agent 编排层经同一个钩子取得观察者 |
| `aclose` | `Assembly.close` |
| `JsonlSpanExporter` | `build_tracing`（`exporter = "file"`）；测试 |

`CatalogResolver` 增加一个参数（[配置](config.md#模型解析器)）：

```python
class CatalogResolver:
    def __init__(self, profiles, roles, *, instrument: InstrumentationSettings | None = None) -> None: ...
```

`_build` 构造出 `Model` 后调用 `pydantic_ai.models.instrumented.instrument_model(model, instrument or False)`；`with_roles` 派生的解析器共享同一个 `instrument` 与同一个缓存。`StaticResolver` 不变：SDK 调用方需要模型 span 时自己用 `InstrumentedModel` 包装模型。

### Span 模型

属性名优先使用 OpenTelemetry GenAI 语义约定（Langfuse 按 `gen_ai.operation.name` 映射 observation 类型：`invoke_agent` → AGENT、`chat` → GENERATION、`execute_tool` → TOOL），Ello 自有属性以 `ello.` 为前缀。下表中"full"一栏只在 `content = "full"` 时写入。

**run span**

| 项 | 值 |
| --- | --- |
| 名称 | `invoke_agent {definition.name}` |
| trace ID | 没有当前 span（root）且 `run_id` 是 32 位小写十六进制时等于 `int(run_id, 16)`；否则随机（子 Agent 继承父 trace） |
| 总是写入 | `gen_ai.operation.name = "invoke_agent"`、`gen_ai.agent.name`、`gen_ai.conversation.id = session_id`、`ello.run_id`、`ello.session_id`、结束时 `ello.run.status`（`completed`/`failed`/`cancelled`） |
| 只在 root | `session.id = session_id`、`langfuse.trace.tags = [profile, definition.name]` |
| 失败 | status `ERROR`，`error.type = error.code`；full 时 status description 为 `ElloError.message` |
| 取消 | status `UNSET`，`langfuse.observation.level = "WARNING"` |
| full | `gen_ai.input.messages`：本次运行第一条 `ModelRequest` 记录经 `InstrumentationSettings.messages_to_otel_messages` 转换；`gen_ai.output.messages`：`RunCompleted.result.output` 的 assistant 文本 |
| span 事件 | `ModelRetrying` → `model.retry`（`ello.attempt`、`ello.delay`、`error.type`）；`ContextPruned` → `context.pruned`（`ello.tokens_before`、`ello.tokens_after`、`ello.pruned`） |

run span 不写 `gen_ai.usage.*`：Langfuse 从子 GENERATION 汇总 token 与成本，在 AGENT observation 上再写一份会重复计数。

**模型请求 span**：由 `InstrumentedModel` 产生，名称 `chat {model}`，属性包括 `gen_ai.request.model`、`gen_ai.response.model`、`gen_ai.usage.input_tokens/output_tokens/cache_read.input_tokens/cache_creation.input_tokens`、`gen_ai.response.finish_reasons`，失败时记录异常类型；full 时另有 `gen_ai.input.messages`、`gen_ai.output.messages`、`gen_ai.system_instructions`。重试的每次尝试各是一个 span。成本由 Langfuse 按模型名匹配价目表计算；它不读取 Pydantic AI 写的 `operation.cost`，内部端点的模型需要在 Langfuse 中自行配置价格。

**工具 span**

| 项 | 值 |
| --- | --- |
| 名称 | `execute_tool {tool_name}`，父节点为当前 run span |
| 总是写入 | `gen_ai.operation.name = "execute_tool"`、`gen_ai.tool.name`、`gen_ai.tool.call.id`、结束时 `ello.tool.outcome`（`success`/`failed`/`retry`/`cancelled`） |
| `failed` | status `ERROR`，`error.type` 取失败结果中的 `code` |
| `retry`（参数校验失败、未知工具） | status `UNSET` |
| full | `gen_ai.tool.call.arguments = part.args_as_json_str()`；`gen_ai.tool.call.result`：`ToolReturnPart.model_response_str()`（图片不进入），或 `RetryPromptPart.model_response()` |

后台工具的 span 在提交后即结束（`ToolFinished` 携带 accepted 结果）；任务体在复制来的上下文中继续运行，它产生的 Environment span 挂在这个已结束的 span 之下，OpenTelemetry 与 Langfuse 都接受这种结构。

**compaction span**

| 项 | 值 |
| --- | --- |
| 名称 | `compaction {trigger}` |
| 父节点 | `auto`、`reactive`：当前 run span；`manual`：无，root span，带 `session.id` 与 tags `[profile, definition.name, "compaction"]`，trace ID 随机 |
| 属性 | `ello.compaction.trigger`；成功时 `ello.tokens_before`、`ello.tokens_after`；失败时 status `ERROR`、`error.type`、`ello.compaction.disabled` |
| 子节点 | 摘要请求的 `chat` span |

**Environment span**

| 项 | 值 |
| --- | --- |
| 名称 | `environment.files.{read,write,get_info,exists,list,remove,rename,make_dir}`、`environment.commands.{run,spawn}` |
| 何时产生 | 只在 `trace.get_current_span().is_recording()` 时；没有当前 span（运行之外，例如装配根读取项目配置、记忆抽取）时直接调用内层，不产生 span |
| 总是写入 | `ello.environment.op`；`run` 结束时 `process.exit.code`；异常时 status `ERROR` 与 `error.type`（异常类名） |
| full | 文件操作 `ello.path`（`rename` 另有 `ello.new_path`）；命令 `process.command_line = cmd` |

`spawn` 的 span 只覆盖启动；返回的 `Process` 不包装，后台进程的读写不产生 span。

### Content policy

`content` 只有两档，对所有 exporter 生效：

| 档位 | 写入 | 不写入 |
| --- | --- | --- |
| `metadata`（缺省） | span 名称、父子关系、耗时、状态、`error.type`、token 用量、模型名、工具名与调用 ID、退出码、工具定义（名称、描述、参数 schema，属于代码而非用户数据） | 用户输入、模型输出、system 指令、工具参数与结果、文件路径、命令行、异常消息与 status description |
| `full` | 以上全部，加上表中\"full\"一栏 | 图片字节（`include_binary_content=False`，只保留类型） |

缺省为 `metadata`：Langfuse 可能是远端服务，原文包含执行目录内容；与 codex 的 `log_user_prompt` 缺省为 false 一致。`metadata` 档下 `InstrumentedModel` 以 `include_content=False` 运行，它自己保证异常只记录类型、不记录消息。`full` 档下每个 `chat` span 携带整段请求历史，长会话的 span 会很大；Langfuse 自托管的默认请求体上限是 512 MB，不额外截断。

### 行为规则

**管线**

- `TracerProvider(resource=Resource({"service.name": "ello-server", "service.version": __version__, "deployment.environment.name": profile}), id_generator=_RunTraceIds(), shutdown_on_exit=False)`。不设置全局 provider：`trace.get_tracer_provider()` 不变，宿主进程的其他 OpenTelemetry 用法不受影响。上下文（`opentelemetry.context`）是进程全局的 contextvar，与 provider 无关。
- span processor 依次为 `_InheritSessionId`（`on_start` 时从父 span 的属性复制 `session.id`：Langfuse v4 按 observation 的 `session.id` 聚合会话成本，模型请求 span 由 Pydantic AI 创建、不会自带它）与 `BatchSpanProcessor(exporter)`（缺省参数：5 秒或 512 个 span 一批，在后台线程导出）。
- `_RunTraceIds` 继承 `RandomIdGenerator`，`generate_trace_id` 先读私有 contextvar `_PENDING_TRACE_ID`；观察者只在启动 root run span 的那一行之前设置、之后立即 reset。
- Langfuse exporter：`OTLPSpanExporter(endpoint=f"{base_url}/api/public/otel/v1/traces", headers={"Authorization": "Basic ..."}, timeout=5)`，protobuf over HTTP。secret 在 `build_tracing` 时解析一次，进程内不再读环境变量。
- 文件 exporter 在 BatchSpanProcessor 的工作线程中同步追加写入，不阻塞事件循环；写入失败时返回 `SpanExportResult.FAILURE`，这一批 span 丢弃。文件不轮转、不清理：`file` 只用于本机开发。

**观察者**（`attach` 每次返回一个新的 `_TraceObserver`；`Tracing` 以 `session_id -> list[_TraceObserver]` 记录它们，供 `closed` 收尾）

| 输入 | 处理 |
| --- | --- |
| `RunStarted` | 当前上下文没有有效 span 时为 root：设置 `_PENDING_TRACE_ID`；开始 run span；`token = context.attach(set_span_in_context(span))` |
| `record`：本次运行的第一条 `ModelRequest` | full 时写 `gen_ai.input.messages` |
| `ToolCalled` | 在当前上下文（工具子 task，当前 span 为 run span）开始工具 span 并 attach；以 `tool_call_id` 登记 |
| `ToolFinished` | 写结果属性与 outcome，detach，结束 |
| `CompactionStarted` | 开始 compaction span 并 attach（`manual` 时为 root） |
| `ContextCompacted`、`CompactionFailed` | 写属性，detach，结束 |
| `ModelRetrying`、`ContextPruned` | run span 上的 span 事件 |
| `RunCompleted`、`RunFailed`、`RunCancelled` | 依次：未结束的工具 span 以 `cancelled` 结束（不 detach：它们的 token 属于已结束的子 task）；未结束的 compaction span detach 后以 `cancelled` 结束；写 run 的状态属性，detach，结束 |
| `ModelStream` 与其他记录 | 忽略 |

- **顺序**：同一个 producer task 内 attach 与 detach 严格后进先出：run → compaction → run 结束；工具 span 的 attach/detach 都在各自的子 task 内，不影响 producer task 的上下文。
- **取消**：取消在工具子 task 中抛出时，`ToolFinished` 不发出，终态事件收尾；手动 compaction 被取消时没有结束事件，该 span 在下一个 `CompactionStarted`、`RunStarted` 或 `closed` 时以 `cancelled` 结束（不 detach：它的 task 已结束）。
- **closed**：结束该会话全部观察者中未结束的 span（`cancelled`），移除登记。
- **异常**：观察者不主动捕获异常；Engine 已捕获钩子观察者的异常并记日志（[会话钩子](engine.md#会话钩子)），span 不完整不影响运行。
- **resume 修补**：在钩子 attach 之前写入，不产生 span；崩溃时尚未导出的 span 丢失，这一轮在 Langfuse 中缺失或只有部分 span。

**下游失败**：exporter 不可达时 BatchSpanProcessor 记录 warning 后丢弃该批；队列满（2048）时丢弃新 span。运行、会话记录与 Client 都不受影响。

**关闭**：`Assembly.close` 调用 `Tracing.aclose`：`await asyncio.to_thread(provider.force_flush, 5000)`，再 `to_thread(provider.shutdown)`。daemon 停止与 exec 收尾都经过这里；`docker rm -f`、SIGKILL 这类非正常退出丢失最后一批（最多 5 秒）span，trace 是尽力而为的观测数据。

**Trace 关闭时**：`exporter = "none"` 时 `build_tracing` 返回 None，装配根不传 `instrument`、不包装 `EnvironmentFactory`、`Assembly.hooks` 不含它：模型不被包装、Environment 不被包装、没有观察者，`opentelemetry.sdk` 不被导入。

**入口差异**：只有经过 Engine 的入口（daemon、claw server）有 run、工具与 compaction span。过渡期的 `ello-server exec` 不经过 Engine、没有钩子，开启 tracing 时只产生各自为 root 的模型请求 span；它会被经 daemon 的 `ello -p` 取代，不为它另建接入。记忆抽取与整理的 Agent 不是 Engine 会话，它们的模型请求同样是独立的 root trace，Environment 操作不产生 span。

### 子 Agent 的接入要求

多 Agent 编排层（[Agent 架构 §8](../design/agent.md#8-multi-agent-编排层)）实现子 Agent 时需要满足，trace 才能形成一棵树：

1. 子 Agent 的事件经 `SessionHook.attach(parent_session_id, child_definition)` 返回的观察者接收，以 `create_agent(sinks=...)` 传入；编排层持有 Engine 的钩子列表，不导入 `tracing/`。
2. 子 Agent 的运行（producer task）在委派工具调用的上下文中启动，即在该工具的 `call`/`start` 内或由它提交的任务中 `create_task`，不在无关的 task 中创建：上下文继承使子 run span 成为委派工具 span 的子节点。
3. 子 Agent 的 `run_id` 与父不同。观察者见到 `RunStarted` 时已有当前 span，因此不设置 trace ID、`session.id` 与 tags；`session.id` 由 `_InheritSessionId` 从父 span 复制。

### 依赖与打包

```toml
[project.optional-dependencies]
tracing = [
    "opentelemetry-sdk==1.45.0",
    "opentelemetry-exporter-otlp-proto-http==1.45.0",
]
```

- 版本与 Pydantic AI 已解析的 `opentelemetry-api 1.45.0` 一致，固定版本由 `uv.lock` 锁定。不引入 `langfuse` Python SDK：Langfuse 的 OTLP 端点接受标准 OTLP/HTTP，直接用 OTel exporter 少四个传递依赖，也不需要 SDK 的 span 过滤规则（它默认丢弃未知 instrumentation scope 的 span）。
- `make check` 与 `make test-live` 以 `uv run --extra tracing` 运行，tracing 的测试总是执行；不装 extra 的路径由"Trace 关闭"测试覆盖。

### 文件布局

```text
tracing/
├── __init__.py        # 公共导出（见上）；不导入 opentelemetry.sdk
├── config.py          # ContentPolicy、LangfuseExporter、TracingConfig
├── pipeline.py        # build_tracing、Tracing、_RunTraceIds、_InheritSessionId（导入 SDK）
├── observer.py        # _TraceObserver：run、工具、compaction span
├── environment.py     # _TracedEnvironment、_TracedFiles、_TracedCommands
└── exporters.py       # JsonlSpanExporter、_langfuse_exporter
```

修改：`models/resolver.py`（`instrument` 参数）、`config/settings.py`（`ElloConfig.tracing`）、`assembly/build.py`（见[装配根](assembly.md)）、`engine/`（`SessionHook.attach` 增加 `definition`，见[会话钩子](engine.md#会话钩子)）、`agent/runtime.py`（删除 `AgentRuntime.event_sinks`）、`pyproject.toml`、`Makefile`。

### 测试要点

`tests/unit/tracing/`，以 `Tracing(InMemorySpanExporter(), ...)` 装配，`Engine` + `FunctionModel` 运行；断言经导出的 span（`aclose` 之后读取）。

- 正常：
  - 一次运行先 `read` 再 `bash`、最后回答：span 树为 `invoke_agent ello` → {`chat`×3、`execute_tool read` → `environment.files.read`、`execute_tool bash` → `environment.commands.run`}；root 的 trace ID 等于 `run_id`，全部 span 带 `session.id`，`chat` span 有 `gen_ai.usage.input_tokens`；
  - 子 Agent：一个测试工具在 `call` 内以 `attach(session_id, child_definition)` 的观察者创建并运行子 Agent，子 `invoke_agent` 是 `execute_tool` 的子节点、trace ID 相同、不带 tags；
  - 文件 exporter：同一场景写出的 JSONL 按 `parent_id` 重建出同一棵树；
  - 自动 compaction 的 span 是 run 的子节点，其下有摘要 `chat`；手动 compaction 是带 `session.id` 的 root；
  - 自动标题的 `chat` span 是 run 的子节点。
- 边界：
  - `run_id` 不是 32 位十六进制时 root 的 trace ID 随机且合法；
  - 两个并发的只读工具的 Environment span 各自落在自己的工具 span 下；
  - 运行之外的 `environment.files.read`（项目配置读取）不产生 span；
  - 模型请求重试一次：run span 上有 `model.retry` 事件，两个 `chat` span 一个失败一个成功；
  - 后台 `bash`：工具 span 以 `success` 结束，任务中的 `environment.commands.spawn` 挂在它之下。
- content policy：输入、工具参数、工具结果、文件路径、命令中各放一个唯一标记串，`metadata` 时导出的全部 span（含属性、事件、status description）中找不到任何标记；`full` 时每个标记都出现在预期属性中；图片输入在两档下都不出现 base64。
- Trace 关闭：子进程中 `build(LOCAL, paths)`（无 `[tracing]`）后创建并运行一个会话，`"opentelemetry.sdk" not in sys.modules`；解析出的模型不是 `InstrumentedModel`；`deps.environment` 返回的不是 `_TracedEnvironment`；`assembly.hooks` 不含 tracing。
- 非法输入：`exporter = "langfuse"` 无 `[tracing.langfuse]`、`secret_key` 与 `secret_key_env` 同时给出、未知 exporter、项目层出现 `[tracing]` 都抛 `ValueError` 并指出路径；secret 环境变量缺失时 `build` 抛 `ValueError`；monkeypatch `sys.modules["opentelemetry.sdk"] = None` 时 `build_tracing` 的消息提示安装 extra。
- 下游失败：exporter 的 `export` 总是返回 FAILURE 或抛异常时运行正常完成，会话记录完整；观察者在 `ToolCalled` 中抛异常时订阅者事件不变。
- 取消：运行中 `interrupt`，正在执行的工具 span 为 `cancelled`、run span 为 `cancelled`，全部 span 已结束，运行结束后 producer 之外的当前上下文没有残留 span；手动 compaction 被取消后，下一次运行开始时它的 span 以 `cancelled` 结束；`aclose` 第二次调用不报错。

`make test-live`：

- `tests/live/test_tracing_langfuse.py`：Docker 可用时以 `references/langfuse` 的 `docker-compose.yml` 启动 Langfuse（`LANGFUSE_INIT_ORG_ID`、`LANGFUSE_INIT_PROJECT_ID`、`LANGFUSE_INIT_PROJECT_PUBLIC_KEY`、`LANGFUSE_INIT_PROJECT_SECRET_KEY`、`LANGFUSE_INIT_USER_*` 预置项目与密钥），临时 `ELLO_HOME` 配置 `exporter = "langfuse"`、`content = "full"`，经 Engine 跑一个调用 `read` 的真实模型任务，`assembly.close()` 后轮询 `GET /api/public/v2/observations?traceId=<run_id>`（最多 60 秒）：有且只有一个 root AGENT，至少一个带 `model` 与 `usageDetails` 的 GENERATION，一个名为 `execute_tool read` 的 TOOL，trace 的 `sessionId` 等于会话 ID；结束后 `docker compose down -v`。Docker 不可用时 skip 并说明原因。
- 离线替代（总是运行，属于单元测试）：一个本地 HTTP fake 接收 OTLP 请求，断言路径 `/api/public/otel/v1/traces`、`Authorization` 头、protobuf 中的 span 名称与 trace ID。

### 不做

- 指标与日志的 OTLP 导出：没有消费方；`InstrumentationSettings` 使用全局 no-op meter provider，不产生指标。
- 同时启用多个 exporter：只有本地开发与 Langfuse 两种用法，二者不会同时需要。
- 采样：会话量小，全部导出；需要时在 `TracerProvider(sampler=...)` 加入，不改观察者。
- `user.id`：本机与 claw 都是单用户部署，没有可写的用户身份。
- 恢复崩溃前未导出的 span：trace 不是事实源，事实在会话记录中。
- 在 run span 上写汇总用量：会与子 GENERATION 重复计数。
