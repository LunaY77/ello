# 可观测性

Ello 的可观测性分为两层，各自与会话事实记录（JSONL）分离：

| 层 | 实现 | 面向对象 | 记录内容 | 保留策略 |
| --- | --- | --- | --- | --- |
| 诊断日志 | Loguru + stdlib `InterceptHandler`（`ello/core/logging.py`） | 本机排障 | 运行日志、第三方库日志、警告与错误异常链 | 双 sink（stdout 支持 `ELLO_LOG_FORMAT=dev\|json` + `<home>/logs/ello.log` JSON），10 MB 轮转，保留 5 份 `.gz` |
| 分布式追踪 | OpenTelemetry（`ello/tracing/`） | 性能分析与成本归因 | Run、模型请求、工具调用与压缩的 span | `none`（默认）、本地 JSONL（`<home>/traces/`）或 Langfuse OTLP/HTTP |

## 日志（`ello/core/logging.py`）

业务代码仅使用 `loguru.logger`，不各自添加 sink。由装配根 `ello.assembly.build()` 统一启用库日志并配置输出：

```python
def configure_logging(target: Path | TextIO, *, level: str = "INFO") -> int:
    """替换全部 handler 并返回新 handler 的标识；可重复调用。"""
```

- **启用命名空间与上下文绑定**：`build()` 先调用 `logger.enable("ello_agent")` 与 `logger.enable("ello")`（库模块默认不强制开启，SDK 嵌入方按需配置）；内核在 `Agent._drive`、`ReActLoop._turns` 与 `Compactor` 中通过 `logger.contextualize(session_id, run_id, turn)` 绑定链路标识与耗时日志；
- **文件模式（`target: Path`）**：装配根传入 `<ELLO_HOME>/logs/ello.log` 与 `[logging].level`（默认 `"INFO"`），配置**双 sink**：
  1. **`sys.stdout`**：结构化 JSON 行（`serialize=True`）、`diagnose=False`、`level=level`；
  2. **`<home>/logs/ello.log`**：自动创建父目录，结构化 JSON 行（`serialize=True`）、`diagnose=False`、`enqueue=True`（后台线程异步写入）、`level=level`、`rotation="10 MB"`、`retention=5`、`compression="gz"`；
- **流模式（`target: TextIO`）**：单 sink 以 JSON 行输出到给定流（`serialize=True, diagnose=False, level=level`），用于测试或自定义宿主；
- **凭据防护**：所有 sink 固定 `diagnose=False`，异常堆栈不打印局部变量的值，防止 API Key、Token 等敏感变量写入日志。

对应配置（`<ELLO_HOME>/config.toml`）：

```toml
[logging]
level = "INFO"   # TRACE | DEBUG | INFO | SUCCESS | WARNING | ERROR | CRITICAL
```

## Trace（`ello/tracing/`）

### 职责与边界

- **拥有**：按 `[tracing]` 构造独立 `TracerProvider` 与导出器（`none` / `file` / `langfuse`）；将 `SessionRecord` 与 `AgentEvent` 映射为 OpenTelemetry span 树；在关闭时刷新并释放导出管线；
- **不侵入内核**：`ello_agent` 不导入 `ello.tracing`，内核仅暴露 `SessionObserver` 接口；`Tracing` 实现 `SessionHook` 端口（`attach` / `closed`）；
- **零开销关闭**：`exporter = "none"` 时 `build_tracing` 直接返回 `None`，不导入 `opentelemetry.sdk`，也不创建 `TracerProvider`。

### 生命周期接入

1. **装配**（`ello/assembly/build.py`）：`Assembly.__init__` 调用 `build_tracing(config.tracing, traces_dir=paths.traces)` 生成 `self.tracing: Tracing | None`；
2. **会话挂接**（`ello/shell.py`、`ello/harness/native.py`）：`Shell` 将 `assembly.tracing` 注入 `NativeHarness`：
   - `NativeHarness.start()` 在打开或创建 `Session` 后，若 `self.tracing` 非 `None`，调用 `observer.trace = self.tracing.attach(request.session_id, session.definition)`，将 `_TraceObserver` 接入会话的 `_Observer`，同步接收每一条 `SessionRecord` 与每一个 `AgentEvent`；
   - `NativeRun._drive()` 在 `finally` 块关闭 `Session` 后，调用 `self.tracing.closed(req.session_id, deleted=False)`，以 `ello.cancelled = True` 结束该会话任何未关闭的 span；
3. **进程退出**（`ello/shell.py`）：`Shell.close()` 调用 `await self.assembly.close()` → `await self.tracing.aclose()`，在线程中调用 `provider.force_flush(5000)`（最多等 5 秒）并 `provider.shutdown()`。

### 配置（`[tracing]`）

对应 `TracingConfig` 与 `LangfuseExporter`（`ello/config/settings.py`），仅在用户层 `config.toml` 配置：

```toml
[tracing]
exporter = "none"      # "none" | "file" | "langfuse"
content = "metadata"   # "metadata"（默认，不含原文）| "full"（含输入/输出与工具参数/结果）

[tracing.langfuse]     # exporter = "langfuse" 时必填
base_url = "http://localhost:3000"
public_key = "pk-lf-..."
secret_key_env = "LANGFUSE_SECRET_KEY"   # 默认环境变量名；密钥不写入配置文件
```

| 配置项 | 说明 |
| --- | --- |
| `exporter = "none"` | 关闭追踪，不导入 `opentelemetry.sdk` |
| `exporter = "file"` | 使用 `JsonlSpanExporter`，每个 span 序列化为一行 `ReadableSpan.to_json(indent=None)`，写入 `<home>/traces/traces-<UTC 日期>.jsonl`（不轮转不清理，供本地开发排查） |
| `exporter = "langfuse"` | 使用 `OTLPSpanExporter`（protobuf over HTTP）发往 `<base_url>/api/public/otel/v1/traces`，`Authorization: Basic base64(public_key:secret)`，`timeout=5` 秒；未设置 secret 环境变量时启动报错 |
| `content = "metadata"` | 仅导出结构、耗时、状态、模型名与 token 用量，不导出用户输入、回复正文、工具参数与结果 |
| `content = "full"` | 额外记录 `langfuse.observation.input`、`langfuse.observation.output`、`gen_ai.tool.call.arguments`、`gen_ai.tool.call.result` 及失败消息 |

启用 `file` 或 `langfuse` 需要安装可选依赖 `ello[tracing]`；未安装时 `build_tracing` 抛出 `ValueError` 提示安装。

### Span 模型与上下文传播

`Tracing` 创建独立的 `TracerProvider`（`service.name = "ello"`、`service.version = __version__`、`shutdown_on_exit = False`，不修改进程全局 provider），配置 `RunTraceIds` ID 生成器及两个处理器：

- **`RunTraceIds`**（`ello/tracing/ids.py`）：当启动 root run span 时，若 `run_id` 为有效的非零 32 位小写十六进制字符串，通过 `ContextVar` 使 root trace ID 精确等于 `run_id`；
- **`_InheritSessionId`**（`ello/tracing/pipeline.py`）：在子 span 启动时从父 span 自动复制 `session.id`，便于按会话聚合成本；
- **`BatchSpanProcessor`**（测试模式 `batch=False` 时为 `SimpleSpanProcessor`）：在后台线程异步批量导出 span。

各 span 与事件映射（`ello/tracing/observer.py`）：

| 触发来源 | Span / Event 名称 | 关键属性 |
| --- | --- | --- |
| `RunStarted` → `RunCompleted` / `RunFailed` / `RunCancelled` | `invoke_agent <agent_name>` | `gen_ai.operation.name="invoke_agent"`、`gen_ai.agent.name`、`gen_ai.conversation.id`、`ello.run_id`、`ello.session_id`、`ello.run.status`；root 时附加 `session.id` 与 `langfuse.trace.tags=[agent_name]`；失败设 `StatusCode.ERROR` 与 `error.type`；取消设 `langfuse.observation.level="WARNING"`；`full` 模式记录首条 `user`/`tool` 消息为 `langfuse.observation.input`、最终输出为 `langfuse.observation.output` |
| `MessageRecord`（含 `usage` 且处于 run 中） | `responses_request` | `gen_ai.request.model`、`gen_ai.usage.input_tokens`、`gen_ai.usage.output_tokens` |
| `ToolCalled` → `ToolFinished` | `execute_tool <tool_name>` | `gen_ai.operation.name="execute_tool"`、`gen_ai.tool.name`、`gen_ai.tool.call.id`、`ello.tool.outcome`；失败设 `StatusCode.ERROR` 与 `error.type`；`full` 模式附加 `gen_ai.tool.call.arguments` 与 `gen_ai.tool.call.result` |
| `CompactionStarted` → `ContextCompacted` / `CompactionFailed` | `compaction <trigger>` | `ello.compaction.trigger`；`manual` 触发作为独立 root span 并带 tag `"compaction"`；成功记 `ello.tokens_before` / `ello.tokens_after`；失败设 `StatusCode.ERROR`、`error.type`、`ello.compaction.disabled` |
| `ModelRetrying` | Span Event `model.retry`（挂在当前 run span） | `ello.attempt`、`ello.delay`、`error.type` |
| `ContextPruned` | Span Event `context.pruned`（挂在当前 run span） | `ello.tokens_before`、`ello.tokens_after`、`ello.pruned` |

## 文件布局

```text
ello/observability/
├── __init__.py       # 导出 configure_logging
└── logging.py        # Loguru 双 sink 配置（stdout + 10 MB 轮转 JSON 日志）

ello/tracing/
├── __init__.py       # 导出 build_tracing（不导入 opentelemetry.sdk）
├── build.py          # build_tracing：按 [tracing] 延迟导入并组装 Tracing
├── exporters.py      # JsonlSpanExporter 与 langfuse_exporter（OTLP/HTTP）
├── ids.py            # RunTraceIds 与 pending_trace_id
├── observer.py       # _TraceObserver：SessionRecord / AgentEvent → OTel span
└── pipeline.py       # Tracing（SessionHook、_InheritSessionId、aclose）
```
