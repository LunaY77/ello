# Ello 开发约束

## 工作流

- 先通过 [设计文档索引](docs/README.md) 找到变更所属模块，读取对应的设计与模块文档。
- 改变公共契约（Agent API、AgentDefinition、事件、协议、错误码、配置字段）前先与用户确认设计，再修改源头文档和实现；发现设计冲突时改源头，不在调用方堆兼容分支。
- 大的重构先逐项确认决定（grill），确认之前不改代码。
- 协议模型改动后运行 `make schema`，生成物与代码一并提交。

## 分包

| 位置 | 职责 |
|---|---|
| `server/src/ello_server/agent/` | Agent 本体：`api`、`definition`、`context`、`loop`、`tools`、`queue`、`tasks`、`events`、`runtime`；不导入 provider SDK、存储或传输实现 |
| `server/src/ello_server/models/` | 模型端口 `ModelResolver`、`ModelProfile`、`RetryPolicy`；provider SDK 只在 `providers.py`、`resolver.py` 导入 |
| `server/src/ello_server/config/` | 读取 `~/.ello/config.yaml` 中 Server 需要的配置段；其余键忽略 |
| `server/src/ello_server/protocol/` | 跨语言传输模型与事件编解码；JSON Schema 的唯一来源 |
| `server/src/ello_server/errors/` | 五位字符串错误码与对外安全异常 |
| `server/src/ello_server/observability/` | Loguru 集中配置 |
| `server/src/ello_server/devtools/` | 工程脚本，经 `[project.scripts]` 暴露 |
| `client/packages/protocol/` | 由 schema 生成的 TypeScript 类型与 fixtures |
| `api/` | 生成的 JSON Schema 与双向 fixtures；不手写 |

- 依赖方向为 Transport/App → Agent 公共 API → Agent 内部服务 → 端口（`ModelResolver`、`Environment`、`EventSink`、`MessageSource`）；具体实现由 `AgentRuntime` 显式注入，Agent 不读全局状态。
- 能力包只从 `__init__.py` 导出公共对象；调用方不穿透到实现文件。
- 只为有真实调用方的能力建模块、字段和抽象；不创建空目录、占位接口、伪实现，也不新增没有单一职责的 `utils.py`、`helpers.py`、`common.py`。

## 编码规范

- 优先使用 Pydantic AI 原生类型和机制：`ModelMessage`/parts、`ModelResponseStreamEvent`、`ModelSettings`、`RetryPromptPart`、`TypeAdapter`、`infer_model`；不定义平行的消息、工具结果或流事件 DTO。
- 工具继承 `Tool[Args]`，参数用 pydantic 模型声明，schema 与校验都由它派生；`call` 只返回内容，业务失败抛 `ToolError`，配对由 `ToolScheduler` 完成。
- 函数保持短小、单一职责；循环主体只表达流程，细节下沉到命名清楚的私有方法。运行局部状态放在状态对象里，不在函数间传一串可变参数。
- 限制类配置用 `-1` 表示不限制，只接受 `-1` 或正数；配置模型使用 `frozen=True, extra="forbid"`，与其他程序共享的配置文件除外。
- 取消只通过 `asyncio.Task.cancel()` 传播；工具调用无论成功、失败或取消都必须在历史中配对结果。
- 对外错误只暴露 `ElloError` 的错误码和安全文案；未知异常包装为 `InternalError`，根因只进服务端日志。
- 不做过度防御：不深拷贝、冻结或重复校验已由类型和所有权约定保证的数据。

## Docstring 与注释

- Docstring 使用中文，只要求模块、公共类和公共函数/方法；首句说明行为或业务效果，需要时补充 `Raises:` 和非显然的语义，不重复类型签名。
- 私有 helper 用名字表达意图，不强制 docstring；测试函数用名字描述场景。
- 行内注释只解释“为什么”：协议特例、顺序约束、并发与取消、不变量；不翻译代码。
- 注释和文档使用当前术语，不写 `legacy`、`兼容旧逻辑`、`fallback` 等迁移叙事。

## 文档规范

- 每个设计结论只有一个权威位置；`docs/README.md` 只做索引。设计文档记录当前目标、职责、理由和不变量，不记录聊天过程或被放弃的路径。
- 决定变化时直接修改相关设计文档，使其描述当前状态，不追加变更记录。
- 代码改变契约、包结构或命令时，同一改动内同步更新设计文档和 README。
- `docs/implementation/` 是本地实施记录，不提交，也不被其他文档链接。

## 日志

- 统一使用 `loguru.logger`；sink 只由 `observability/logging.py` 的 `configure_logging` 配置，业务模块不添加 sink。
- 可恢复的单次失败用 `warning`，运行终止或未知异常用 `error`/`exception`；同一异常只由真正处理它的层记录一次。日志与会话 JSONL 分开存放。

## 完成条件

- `make check` 全部通过（ruff、pyright、pytest、schema 漂移、TypeScript typecheck 与 Vitest），全程离线。
- 改动模型层、provider 配置或 Loop 的模型请求路径时，额外运行 `make test-live` 验证真实模型。
- 行为改动通过公共接口测试可观察结果；Loop、调度、取消、重试和配置改动覆盖正常、边界、非法输入、下游失败和取消场景。
