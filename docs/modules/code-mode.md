# Code Mode

状态：设计。工具模式在会话创建时固定；`run_code` 工具、嵌套调用和 worker 在 `agent/tools/code_mode/` 与 `agent/tools/dispatch.py` 实现。

Code Mode 让模型提交一段 Python 程序，由一个新的 worker 进程执行；程序把工具当作 async 函数调用，可以根据结果分支、循环、组合，最后把结果交回模型。它与原生工具模式共用同一组 Tool、ToolRegistry、ToolScheduler 和 Environment：同一个工具在两种模式下执行同一段代码，得到同一份模型文本。

## 职责与边界

本模块拥有：

- `ToolMode`（`"native" | "code"`）及其对 Agent 装配的影响：Code Mode 下模型只看到 `run_code` 一个工具；
- `run_code` 工具：参数、模型可见描述（含从工具 schema 生成的函数签名）、输出与展示；
- 嵌套调用：程序中的工具调用经 `ToolDispatch` 进入 ToolScheduler，配对结果记在 `run_code` 结果的 metadata 中；
- worker：启动命令、import 限制、控制通道协议、超时与取消时的清理。

不负责：

- 各工具自身的行为、输出和截断（[内置工具](../tools/README.md)）；
- 后台任务的生命周期（[Agent 架构 §8.3](../design/agent.md#83-统一任务运行时)）、进程组终止的实现（[Environment](environment.md#commands)）；
- 会话头记录的持久化格式（[Session](session.md#记录格式)）、协议方法的形态（协议层）。

完全信任执行：worker 与 `bash` 一样以执行环境的系统身份运行，不做沙箱、审批或路径限制。import 限制只为让程序不依赖 Server 自己的 Python 包，不是安全边界（见 [import 限制](#import-限制)）。

依赖：`Environment.commands.spawn` 与 `Process`（启动和回收 worker）、标准库 `asyncio` 的 Unix socket server（控制通道）、Pydantic AI 的 `FunctionSignature`（渲染函数签名）。不依赖 Session、Engine、Storage 或 Client：worker 只能经控制通道进入 ToolScheduler。

## 工具模式

工具模式是会话的固定属性：创建时选定，写进头记录，resume 与 fork 沿用，会话内不能切换（ello-dev ADR-0005）。改变模式就新建会话。工具声明、描述和调用历史因此在整个会话中有稳定的解释，prompt cache 前缀也不变。

命名为"工具模式"（`tool_mode`）而不是"执行模式"：`Tool.execution_mode` 已经表示单个工具的 blocking/background。

```python
# agent/tools/code_mode/__init__.py
type ToolMode = Literal["native", "code"]
```

| 位置 | 字段或参数 | 消费方 |
| --- | --- | --- |
| `create_agent(..., tool_mode: ToolMode = "native")` | 选择 Agent 的工具装配（见下） | `Session.create/resume` 传入头记录的值；SDK 与测试 |
| `SessionHeader.tool_mode: ToolMode = "native"` | 头记录的不可变字段；旧会话缺省为 `native`，属于兼容扩展，格式版本仍为 1 | `Session.resume`；`fork_session` 复制；投影不使用 |
| `Session.create(..., tool_mode: ToolMode = "native")` | 写入头记录 | `Engine.create`；SDK；live 测试 |
| `Engine.create(..., tool_mode: ToolMode = "native")` | 原样传给 `Session.create` | 协议层 `session.create` |
| `SessionSnapshot.tool_mode: ToolMode` | 取自头记录 | `ello -p` 的 `stream-json` 版本头（ello-bench 据此核对）；TUI 会话头部 |

入口：

- 协议 `session.create` 增加 `tool_mode: ToolMode = "native"`；远端入口同样接受，Code Mode 不扩大 claw 的信任边界（worker 能做的事 `bash` 都能做）。
- Client 命令行 `ello --tool-mode native|code` 与 `ello -p --tool-mode native|code`：只作用于新建的会话；与 `--resume` 同时出现时退出码 2，stderr 为 `error: --tool-mode applies only to new sessions; the tool mode of an existing session cannot change`。
- 缺省为 `native`。不增加 `config.toml` 键：缺省值等评测结论出来再定，到时只改这一个常量。

`create_agent` 的装配：

```python
tools = ToolRegistry((*runtime.tools, *BUILTIN_TOOLS)).select(definition.tools)   # 与现在相同
if tool_mode == "code":
    tools = ToolRegistry([RunCodeTool(tools)])   # 模型只看到 run_code；tools 成为程序中的函数
```

- `AgentDefinition.tools` 的含义不变：它选出的工具在原生模式下直接给模型，在 Code Mode 下成为程序中的函数。定义的提示词不因模式改变；Code Mode 的用法全部写在 `run_code` 的描述里，系统指令两种模式逐字节相同。
- `Agent.tools` 是装配后的 registry：Code Mode 下只含 `run_code`。ReActLoop 用它的 `definitions` 组装请求；ToolScheduler 用它执行顶层调用，因此模型直接调用 `read` 会得到 `Unknown tool 'read'. Available tools: run_code` 的 `RetryPromptPart`。
- 运行时工具与内置工具中已有名为 `run_code` 的工具时，`ToolRegistry` 抛 `ValueError`（名称冲突），`create_agent` 失败。

## run_code

```python
class RunCodeArgs(BaseModel):
    code: str = Field(min_length=1, description="Python source; runs as the body of an async function")
    timeout: int = Field(default=300, ge=1, le=1800, description="Seconds before the program is stopped, including tool calls")


class RunCodeTool(Tool[RunCodeArgs, RunCodeOutput]):
    name = "run_code"
    args_type = RunCodeArgs
    output_type = RunCodeOutput
    # read_only = concurrent_safe = False；execution_mode = "blocking"；timeout = None（期限由 args.timeout 执行）

    def __init__(self, functions: ToolRegistry = ToolRegistry()) -> None: ...
```

| 成员 | 消费方 |
| --- | --- |
| `RunCodeTool(functions)` | `create_agent`（Code Mode 装配）；导出与回放用的 registry 传空 registry，只用它的展示与 `output_type` |
| `functions` | 程序中可调用的函数；嵌套调用在它里面查找工具 |
| `description` | 类属性为固定前言；构造时拼上 `functions` 的签名，`definition()` 被覆盖为使用拼接结果（见下） |
| `code`、`timeout` | worker 的程序与期限；`display` 取 `code` 首行 |

`timeout` 默认 300 秒、上限 1800 秒：程序里的一次前台 `bash` 最长 600 秒，期限覆盖整个程序。期限到达不是工具错误（见[结束状态](#结束状态)）。

### 模型可见描述

```text
Run a Python program that calls the tools below as async functions, and return its output.
The code is the body of an async function: use `await` for every tool call, `asyncio.gather` to run
read-only calls concurrently, and `return` to hand back a value. Each call runs in a fresh process:
variables do not persist between calls. Only the Python standard library can be imported; run project
code and project dependencies through `bash`.
Every tool function takes keyword arguments only and returns the same text the tool would return when
called directly. A failed call raises `ToolError` (attributes `tool`, `code`, message in `str(error)`).
Images read with `read` are attached to the run_code result.
The result contains what the program printed (stdout and stderr, last 30000 characters), the returned
value (first 30000 characters) and the traceback of an uncaught exception.

Available functions:

<类型定义与函数签名>
```

### 函数签名

签名从 ToolRegistry 中工具的参数模型自动生成，不手写第二份。渲染直接使用 Pydantic AI 的 `FunctionSignature`（模块注释写明"Used by code mode"），Ello 只做两处预处理和一处描述拼接：

```python
schema = inline_scalar_defs(tool.args_type.model_json_schema(by_alias=False))
signature = FunctionSignature.from_schema(name=tool.name, parameters_schema=schema, return_schema={"type": "string"})
```

- **字段名而不是别名**（`by_alias=False`）：grep 的 `-A`、`-B`、`-C`、`-i` 不是合法的 Python 标识符，程序里写 `after`、`before`、`context`、`ignore_case`。worker 发来的参数在 Server 端按 `args_type.model_fields[name].alias` 换回别名后再构造 `ToolCallPart`，记录、校验和回放与原生调用完全相同（见[控制通道](#控制通道)）。
- **内联非对象的 `$defs`**：`FunctionSignature` 只为对象类型的 `$defs` 生成 TypedDict，`Literal` 类型别名（grep 的 `OutputMode`）会渲染成未定义的名字。`inline_scalar_defs` 把指向非对象定义的 `$ref` 替换为定义本身，并保留引用处的 `default`、`description`。不用 Pydantic AI 的 `InlineDefsJsonSchemaTransformer`：它丢弃引用处的 `default`，`output_mode` 会变成 `| None = None`。
- **返回类型固定为 `str`**：`return_schema={"type": "string"}` 只用于渲染，不改变原生模式的 `ToolDefinition`。
- **参数说明**：`FunctionSignature` 不渲染参数的 `description`。docstring 为工具的 `description`，有参数说明时后接 `Args:` 一节，每个参数一行 `name: description`，原生模式下模型在 JSON schema 中看到的说明因此不丢失。

整段签名按 `functions` 的顺序生成：`FunctionSignature.get_conflicting_type_names` 处理跨工具的同名类型，`render_type_definitions` 先输出共享的 TypedDict，再逐个 `render("...", name=, description=<docstring>, is_async=True, conflicting_type_names=)`，之间空一行。描述在 `RunCodeTool` 构造时生成一次，Agent 生命周期内不变，prompt cache 前缀稳定。

工具名必须是合法的 Python 标识符且不是关键字；`RunCodeTool` 构造时检查，不满足时抛 `ValueError`。现有工具都满足。

渲染结果示例（grep，节选）：

```python
async def grep(*, pattern: str, path: str | None = None, ..., output_mode: Literal['files_with_matches', 'content', 'count'] = 'files_with_matches', after: int | None = None, ..., ignore_case: bool = False, ...) -> str:
    """Search file contents with ripgrep. ...

    Args:
        pattern: Regular expression (Rust regex syntax, as used by ripgrep)
        ...
    """
    ...
```

### 展示

- `display(args)`：`Run code` / 程序第一个非空行，去掉首尾空白，截到 80 个字符。
- `result_summary(output)`，只用写入 metadata 的字段：

| `status` | 摘要 |
| --- | --- |
| `completed` | `N tool calls`；没有调用时为 `no tool calls` |
| `error` | `raised <异常类名>`（`error` 首个 `:` 之前的末段，例如 `raised KeyError`） |
| `timeout` | `timed out after <timeout>s` |
| `worker_failed` | `worker failed` |

## 程序语义

worker 用 `ast.parse(code, "<program>")` 解析，把全部语句作为一个 `async def` 的函数体编译（`dont_inherit=True`）并 await 它，与 deepseek-harness 的 CPython bootstrap 相同。顶层 `await` 和 `return` 因此都可用；程序中定义的函数和类照常闭包引用顶层名字。不采用 `PyCF_ALLOW_TOP_LEVEL_AWAIT`：它不支持顶层 `return`。

全局名字：

- 每个函数一个 `async def <name>(**kwargs) -> str`：只接受关键字参数，传位置参数时抛 `TypeError`；
- `ToolError(Exception)`：`tool: str`、`code: str | None`，`str(error)` 为文案；
- `asyncio` 已导入。其余模块由程序自己 import。

不注入其他名字。程序可以用局部赋值或 import 遮蔽某个函数名（例如 `import glob`），这是程序自己的选择，描述不额外说明。

### 工具函数的返回值

函数返回模型在原生模式下看到的同一份文本，按嵌套调用的结果 part 转换：

| 结果 | 程序得到 |
| --- | --- |
| `ToolReturnPart`、`outcome == "success"`、`content` 为 `str` | 原样返回 |
| 同上，`content` 为列表（`read` 读取图片） | 文本按序拼接，每个图片换成一行 `[image attached to the run_code result]`；图片本身追加到 `run_code` 结果的内容中（见[输出](#输出)） |
| 同上，`content` 为 dict（后台工具的 `TaskAccepted`） | 紧凑 JSON 文本，例如 `{"status":"accepted","task_id":"…"}` |
| `outcome == "failed"`（`ToolError`、超时、内部错误、取消） | 抛 `ToolError(tool, code=content["code"], message=content["message"])` |
| `RetryPromptPart`（参数校验失败、未知函数） | 抛 `ToolError(tool, code=None, message=part.model_response())` |

返回模型文本而不是结构化输出：截断标记、分页提示、"先 read 再 edit"的前置条件在两种模式下完全一致；`read` 正文、`edit` 片段这类只给模型的字段在类型化输出中被排除（`exclude=True`），结构化值里本来就没有它们。程序需要结构化数据时自己解析文本，或让 `bash` 输出 JSON。

### 结束状态

```python
type RunCodeStatus = Literal["completed", "error", "timeout", "worker_failed"]
```

| 状态 | 条件 |
| --- | --- |
| `completed` | 程序正常结束，或 `raise SystemExit(0)` / `SystemExit(None)` |
| `error` | 程序抛出未捕获的异常（含 `SyntaxError` 与非零 `SystemExit`）。`error` 为 traceback，只保留 `<program>` 的栈帧，源码行由 `linecache` 提供；`SyntaxError` 只有异常行与位置 |
| `timeout` | 到达 `args.timeout`；worker 进程组被终止 |
| `worker_failed` | worker 在发出 `done` 之前退出、10 秒内没有连接控制通道、或发来无法解析的帧。`error` 为一句原因，例如 `worker exited with code 1 before finishing`、`invalid control frame` |

四种状态都是成功的工具结果（`outcome == "success"`），与 `bash` 的"非零退出码不是错误"一致：模型需要看到输出、已完成的嵌套调用和原因，才能决定下一步。只有运行被取消时 `run_code` 的结果是 `outcome == "failed"`（见[取消](#取消与恢复)）。

返回值：`None` 时没有 `result`；`str` 原样；其他值为 `json.dumps(value, ensure_ascii=False, default=repr)`，失败（例如键不是字符串）时为 `repr(value)`。

### 输出

```python
class RunCodeOutput(NestedCalls):
    status: RunCodeStatus
    output: str                        # 合并的 stdout/stderr，已截断，含截断标记
    result: str | None = None          # 返回值文本，已截断
    error: str | None = None           # traceback 或 worker 失败原因
    images: list[BinaryContent] = Field(default=[], exclude=True)   # 只进入模型内容
    # calls: list[NestedCall] 继承自 NestedCalls（见“嵌套调用”）
```

`to_content(output)` 生成模型内容，没有图片时是一个字符串，有图片时是 `[文本, *images]`：

```text
<output；为空时 (no output)>
[result]
<result>
[error]
<error>
[completed · 3 tool calls]
```

- `[result]`、`[error]` 两段只在对应字段非空时出现。
- 状态行：`[completed · N tool calls]`、`[error · N tool calls]`、`[timed out after 300s · N tool calls]`、`[worker failed · N tool calls]`。
- `timeout`、`worker_failed` 时，状态行之后每个嵌套调用一行 `- <title> <summary> → <结果摘要>`（与[会话导出](session-ops.md#markdown)的写法相同；结果为成功摘要、`failed: <文案>`、`invalid call` 或 `cancelled`），让模型知道哪些副作用已经发生，不盲目重跑整段程序。

截断：

- `output` 只保留最后 `MAX_OUTPUT_CHARS = 30_000` 个字符，开头一行 `[... N characters omitted ...]`；`N` 为 `Process.read` 的 `dropped` 加上本次截掉的字符数。程序输出是日志，尾部比头部有用，与后台 bash 相同。
- `result` 只保留前 30 000 个字符，末尾一行 `[... N characters omitted ...]`。
- 截断只在这里发生一处；嵌套调用的结果由各工具自己截断。

嵌套调用行由 `self.functions.describe_call(call)` 与 `describe_result(result)` 生成；`to_content` 没有执行目录，`cwd` 为 None，路径按调用参数原样显示。

## 嵌套调用

程序中的每次函数调用都是一次嵌套调用：它是一个真实的 `ToolCallPart`，由**同一个 ToolScheduler** 以与顶层调用相同的规则执行（参数校验、`Tool.start` 与后台任务、超时、`ToolError` 与未知异常、事件），结果与调用配对。差别只有两处：结果交给程序而不是追加进历史；配对记录保存在 `run_code` 结果的 metadata 中。

### ToolDispatch

```python
# agent/tools/dispatch.py
class NestedCall(BaseModel):
    """一次嵌套调用及其配对结果。"""

    call: ToolCallPart
    result: Annotated[ToolReturnPart | RetryPromptPart, Field(discriminator="part_kind")]


class NestedCalls(BaseModel):
    """派发过嵌套调用的工具，其 ToolReturnPart.metadata 的公共部分。"""

    calls: list[NestedCall] = []


class ToolDispatch:
    """一个顶层调用派发嵌套调用的入口；由 ToolScheduler 为每个顶层调用构造。"""

    async def call(self, functions: ToolRegistry, tool_name: str, args: dict[str, JsonValue]) -> ToolReturnPart | RetryPromptPart:
        """在 functions 中执行一次嵌套调用并返回配对结果；结果同时记入 calls。

        Raises:
            CancelledError: 调用方被取消；该调用已以 RUN_CANCELLED 记入 calls。
        """

    @property
    def calls(self) -> list[NestedCall]:
        """已派发的嵌套调用，按派发顺序；未完成的调用不在其中。"""
```

`ToolContext` 增加 `dispatch: ToolDispatch | None = None`。

| 成员 | 消费方 |
| --- | --- |
| `ToolContext.dispatch` | `RunCodeTool.call`；其他工具不读取 |
| `ToolDispatch.call` | `RunCodeTool` 收到 worker 的 `call` 帧时 |
| `ToolDispatch.calls` | `RunCodeTool` 生成 `RunCodeOutput.calls`；ToolScheduler 在取消时生成失败结果的 metadata |
| `NestedCall`、`NestedCalls` | `RunCodeOutput` 的基类；`nested_calls()`；`tools.schema.json` |

`NestedCall` 直接使用 Pydantic AI 的原生 part，不定义平行的调用 DTO；`part_kind` 是它们自带的判别字段。已验证 `RunCodeOutput` 经 `TypeAdapter.dump_python(mode="json")` 写入 `ToolReturnPart.metadata`、经 `ModelMessagesTypeAdapter` 往返后，`RunCodeOutput.model_validate(metadata)` 还原出 `ToolCallPart`/`ToolReturnPart`。

### ToolScheduler 的改动

- `_settle(tool_round, call, emit)` 为每个顶层调用构造 `ToolDispatch(self, tool_round, call, emit)`，以 `dataclasses.replace(self._context, dispatch=dispatch)` 作为这次调用的 `ToolContext`。`ToolContext` 是 frozen dataclass，替换只复制几个引用。
- 同一次 `replace` 还设置 `call_id=call.tool_call_id` 与 `emit=emit`；`ToolDispatch.call` 为每个嵌套调用以 `replace(ctx, call_id=part.tool_call_id)` 构造它的上下文（`emit` 继承顶层调用的）。只有 [request_user_input](../tools/request_user_input.md#toolcontext-的增补) 读取这两个字段：程序中的提问以嵌套调用的 ID 作为请求 ID。
- `_execute` 增加 `tools: ToolRegistry` 参数：顶层传 `self._tools`，嵌套调用传 `functions`。未知工具的文案 `Unknown tool … Available tools: …` 因此列出对应层级的名字。后台工具的提交与完成通知不变。
- 取消：`_settle` 捕获 `CancelledError`，`dispatch.calls` 非空时以 `failed_result(call, RunCancelledError(), metadata=NestedCalls(calls=dispatch.calls))` 结算该调用，然后重新抛出。`failed_result` 增加仅限关键字的 `metadata: BaseModel | None = None` 参数，写入 `metadata` 时按 JSON 序列化。没有嵌套调用时行为不变（由 `ToolRound` 补齐、metadata 为 None）。
- `run` 的批次划分、`ToolRound` 与 `fault` 不变。

### ToolDispatch.call 的步骤

1. `part = ToolCallPart(tool_name, args, f"{parent.tool_call_id}.{n}")`，`n` 是本顶层调用内从 1 开始的序号。ID 在会话内唯一，可以从 ID 看出父调用，但消费方以事件的 `parent` 字段为准，不解析 ID。
2. `emit(ToolCalled(part=part, display=functions.describe_call(part, cwd), parent=parent.tool_call_id))`。
3. 取得并发闸：`functions.get(tool_name)` 存在且 `parallel` 为真时以共享方式进入，否则以独占方式进入；等待者按到达顺序（FIFO）获得闸。与顶层"相邻的只读并发安全调用并发、其余串行"的规则相同，也与 codex 对嵌套工具调用的读写锁一致：`asyncio.gather(read(...), grep(...))` 并发执行，`edit` 等待之前的调用全部结束，之后的调用等待 `edit` 结束。闸是 `dispatch.py` 中一个私有的小类（asyncio 没有读写锁）。
4. `result = await scheduler._execute(tool_round, part, functions)`：未知工具与参数错误为 `RetryPromptPart`；`ToolError` 为失败结果；未知异常为 `InternalError` 失败结果，同时设置 `tool_round.fault`，与原生调用一样在本轮结束后以 `InternalError` 结束运行。
5. 记录 `NestedCall(call=part, result=<记录用结果>)`，`emit(ToolFinished(part=result, summary=functions.describe_result(result), parent=parent.tool_call_id))`，返回 `result`。记录用结果把内容中的 `BinaryContent`/`ImageUrl` 换成文本 `[image attached to the run_code result]`：图片只在 `run_code` 的内容中存一次。
6. 第 3–4 步中被取消：记录 `NestedCall(call=part, result=failed_result(part, RunCancelledError()))`，发出对应的 `ToolFinished`，重新抛出。

规则：

- **重试计数**：嵌套的 `RetryPromptPart` 不计入 `MAX_TOOL_RETRIES`（B2103）：程序收到 `ToolError` 并自己处理，模型没有直接提交这个调用。顶层 `run_code` 自身的参数错误照常计数。
- **递归**：`functions` 中没有 `run_code`，程序调用它得到 `NameError`；伪造 `call` 帧调用它得到 `Unknown tool` 的 `ToolError`。
- **后台任务**：程序中的 `bash(command=…, run_in_background=True)` 返回 `TaskAccepted` 的 JSON；任务属于 Agent，不属于 worker，worker 结束后照常运行，完成通知经 SteerQueue 在下一次模型请求前进入历史。`task_wait`、`bash_output`、`task_cancel` 在程序中同样可用。
- **FileReadState**：嵌套调用与之后的顶层调用共用同一个 `ctx.file_state`：程序中 `read` 过的文件，下一段程序可以直接 `edit`。
- **steer**：程序运行期间到达的 steer 不进入程序，在 `run_code` 结束后的下一次模型请求前交付，与原生 blocking 工具相同。

### 事件

`ToolCalled` 与 `ToolFinished` 增加 `parent: str | None = None`：嵌套调用为父调用的 `tool_call_id`，顶层调用为 None。Engine 的 `ToolCallStarted`、`ToolCallFinished` 增加同名字段原样转发。

| 消费方 | 用途 |
| --- | --- |
| TUI、App | 把嵌套调用的卡片挂在 `run_code` 卡片下，实时显示程序进度 |
| ello-bench | 区分顶层调用与嵌套调用的计数 |

`run_code` 本身的 `ToolCalled` 在 worker 启动前发出，`ToolFinished` 在结果生成后发出；它的嵌套调用事件都在两者之间。

### 历史中的记录

历史只有模型真实产生的消息：`ModelResponse` 中的 `run_code` 调用，和下一条 `ModelRequest` 中与它配对的 `ToolReturnPart`。嵌套调用不合成为额外的 `ModelResponse`/`ModelRequest`：模型从未发出这些调用，伪造的响应会破坏 provider 回放（thinking 签名、响应 ID）和 prompt cache 前缀。

嵌套调用的配对记录在 `run_code` 结果的 `metadata` 中（`RunCodeOutput.calls`，取消时为 `NestedCalls.calls`）。`metadata` 不发给模型，不计入 token 估算，随 `message` 记录持久化，resume、fork、export 原样保留。请求级裁剪只改 `content`，metadata 不变。

```python
# agent/tools/code_mode/__init__.py
def nested_calls(part: ToolReturnPart) -> list[NestedCall]:
    """run_code 结果中的嵌套调用；其他工具、metadata 为 None 或无法解析时返回空列表。"""
```

| 调用方 | 用途 |
| --- | --- |
| Compactor 的文件清单 | 被压缩区间内 `run_code` 结果中的 `read`/`write`/`edit` 同样计入已读、已修改文件（[Compaction](compaction.md#文件清单)） |
| `export_markdown` | `run_code` 那一行之下逐个列出嵌套调用（[会话操作](session-ops.md#markdown)） |
| 协议层回放 | 为嵌套调用重算 `display`、`summary`，与实时事件一致 |

### 取消与恢复

- **运行被取消**（中断、`max_runtime`、会话关闭）：`run_code` 的 `finally` 终止 worker 进程组、取消仍在进行的嵌套调用（它们以 `RUN_CANCELLED` 记入 `calls`），`CancelledError` 传播；ToolScheduler 以 `failed_result(..., metadata=NestedCalls(...))` 结算 `run_code`。历史中 `run_code` 与它的每个嵌套调用都有配对结果。
- **程序超时**：不是取消。worker 被终止，仍在进行的嵌套调用以 `RUN_CANCELLED` 记录，`run_code` 以 `status="timeout"` 正常返回，运行继续。
- **Server 崩溃**：worker 以 `start_new_session` 运行，不随 Server 退出；它在控制通道读到 EOF 时 `os._exit(1)`。resume 时 `run_code` 调用按现有规则补齐为 `Session interrupted; the tool call may or may not have run.`；程序中已经发生的嵌套调用没有记录（它们只在 `run_code` 结果中），文案已经说明副作用不确定。不重放程序。

## worker

### 启动

```text
exec <sys.executable> -I -S -u <WORKER_PATH> <socket 路径>
```

- 经 `ctx.env.commands.spawn(cmd, envs={"PAGER": "cat", "GIT_PAGER": "cat"})` 启动，参数用 `shlex.quote`。走 Environment 而不是直接 `create_subprocess_exec`：执行目录、基础环境变量（claw 的白名单）与 `bash` 相同，worker 由 `Environment.aclose` 追踪回收。`PAGER` 与 bash 工具相同，程序里 `subprocess.run(["git", "log"])` 不会卡在分页器上。
- `exec` 让 Python 替换 bash，worker 的 pid 就是进程组 ID。worker 退出后 Environment 立即对进程组发 SIGKILL（[Environment](environment.md#commands) 的 `spawn` 规则），程序留下的子进程不会比 worker 活得更久；需要长期运行的进程用 `bash` 的后台执行。
- `spawn` 返回后立即 `close_stdin()`：程序的 stdin 是 EOF。
- `-u`：stdout/stderr 不缓冲，超时被终止时已打印的内容不丢失。
- `WORKER_PATH = Path(__file__).with_name("_worker.py")`。`_worker.py` 只依赖标准库，Server 从不 import 它。

### import 限制

`-I`（隔离模式：忽略 `PYTHON*` 环境变量和用户 site，`sys.path` 不含脚本目录与执行目录）加 `-S`（不导入 `site`，Server venv 的 site-packages 不在 `sys.path` 上）：程序只能 import 解释器自带的标准库。Server 依赖（pydantic、provider SDK、`ello_server`）、项目代码和项目依赖都不可 import，与 ello-dev ADR-0009"Code Mode 不保证直接导入项目依赖，项目命令通过项目自己的环境运行"一致；Ello 不随 Code Mode 分发额外的运行依赖。

已在本仓库 venv（CPython 3.13.12）上核实：`-I -S` 下 `sys.path` 只有标准库的三个目录，`import pydantic`、`import ello_server` 都是 `ModuleNotFoundError`，`asyncio`、`json`、`subprocess`、`socket`、`ast` 正常；五次启动合计约 0.2 秒。

这不是安全边界：程序可以修改 `sys.path` 或启动任意进程。`-S` 同时去掉了 `site` 注入的 `exit()`、`quit()`、`help()`；描述不依赖它们，`sys.exit()` 照常可用。

### 运行前提

- `sys.executable` 是能以 `-I -S` 运行脚本的 CPython 3.12+，`_worker.py` 是安装目录中的普通文件。npm 打包和 ello-bench 的运行时目录都携带完整解释器，满足这一点；打包时不能把 Server 冻结成单个可执行文件（冻结后 `sys.executable` 是启动器，ello-dev 部署设计中已列出）。
- Environment 与 Server 在同一台机器上，共享文件系统与 Unix socket 命名空间。现有唯一实现 `LocalEnvironment` 满足；远端 Environment 出现时需要另行设计 worker 的位置（见[不做](#不做)）。

### 控制通道

每段程序一个 Unix socket：

- `tempfile.mkdtemp(prefix="ello-code-")`（权限 0700）下的 `s`；`asyncio.start_unix_server(..., limit=MAX_FRAME_BYTES)` 只接受第一个连接，随即关闭监听。目录在程序结束时删除。路径远短于 Linux 108 字节、macOS 104 字节的上限。
- 不用 stdout 承载控制帧：程序的 `print`、子进程输出和控制帧会交错，且 Environment 的输出缓冲超过 100 万字符后丢弃最早的内容。stdout/stderr 只承载程序输出，由 `Process.read` 读取。

帧是一行 UTF-8 JSON，以 `\n` 结尾，单帧不超过 `MAX_FRAME_BYTES = 64 MiB`（`StreamReader` 的 `limit`；超出即 `worker_failed`）。

| 方向 | `type` | 字段 |
| --- | --- | --- |
| Server → worker | `run` | `version`、`code`、`functions: list[str]` |
| Server → worker | `result` | `id`、`text` |
| Server → worker | `error` | `id`、`tool`、`code: str \| None`、`message` |
| worker → Server | `call` | `id: int`、`tool`、`args: dict` |
| worker → Server | `done` | `status: "completed" \| "error"`、`result: str \| None`、`error: str \| None` |

- `version` 是 `_worker.py` 与 `protocol.py` 中同一个常量 `PROTOCOL_VERSION = 1`。worker 收到不同的版本时向 stderr 写一行原因并以退出码 3 结束，Server 记为 `worker_failed`：升级安装目录后，旧 Server 进程不会把新 worker 当作同一协议使用。
- Server 端每个帧类型一个 Pydantic 模型（`frozen=True, extra="forbid"`），以 `type` 判别的 `TypeAdapter` 校验；worker 端只用 `json` 和 dict（它不能 import pydantic）。两侧的一致性由真实启动 worker 的集成测试保证，不另写镜像测试。
- `call` 帧：Server 按 `functions.get(tool).args_type.model_fields` 把字段名换成别名（没有别名或不认识的键原样保留，留给参数校验），然后 `dispatch.call(functions, tool, args)`，把结果按[返回值](#工具函数的返回值)规则转换为 `result` 或 `error` 帧写回。每个 `call` 在独立的 task 中处理，同一程序的多个调用可以同时在途。
- 无法解析的帧、未知 `type`、重复的 `done`：`worker_failed`，`error` 为 `invalid control frame`。

worker 端（`_worker.py`）：

1. 连接 `argv[1]`，读取 `run` 帧并检查 `version`。
2. 构造全局名字（[程序语义](#程序语义)），每个函数在调用时分配 `id`、写 `call` 帧、await 自己的 future。一个读取 task 把 `result`/`error` 帧交给对应的 future；读到 EOF 时 `os._exit(1)`。
3. 执行程序，生成 `done` 帧；`sys.stdout.flush()`、`sys.stderr.flush()` 后写入 `done`，然后 `os._exit(0)`：不运行 atexit，不等待程序遗留的线程。

### 生命周期

`RunCodeTool.call(args, ctx)`：

1. `async with asyncio.timeout(args.timeout)`：
   1. 建立监听，`process = await ctx.env.commands.spawn(...)`，`close_stdin()`。
   2. 等待连接，与 `process.wait()` 竞争，最多 10 秒：进程先退出或 10 秒内没有连接时为 `worker_failed`。
   3. 写 `run` 帧；循环读帧，`call` 派发为 task，直到 `done`。
2. 收到 `done` 后最多等 2 秒 `process.wait()`，到期则 `process.kill()`。
3. 超时：在 `call` 内捕获 `TimeoutError`（以 `deadline.expired()` 区分），`status="timeout"`；`TimeoutError` 不传到 ToolScheduler。
4. `finally`（任何路径，包括取消）：取消仍在进行的嵌套调用 task 并等待它们收口；`await process.kill()`（幂等；SIGTERM，2 秒后 SIGKILL，作用于整个进程组）；关闭连接与监听，删除临时目录。
5. 以 `process.read(0)` 取输出（kill 返回时管道已读完），生成 `RunCodeOutput`；`calls = list(ctx.dispatch.calls)`。

`ctx.dispatch` 为 None（不经 ToolScheduler 直接调用 `call`）属于调用方错误，抛 `RuntimeError`。

## 行为规则

| 场景 | 行为 |
| --- | --- |
| 程序正常结束 | `completed`；内容为输出、`[result]`、状态行 |
| 只有空白或注释的程序 | 通过 `min_length=1`，`completed`，内容 `(no output)` 与状态行 |
| 定义选择的工具为空 | `run_code` 照常可用，描述的函数列表为空；程序只能使用标准库 |
| `code` 为空、`timeout` 越界 | 参数校验生成 `RetryPromptPart`，计入 B2103 |
| 模型在 Code Mode 下直接调用 `read` | `Unknown tool 'read'. Available tools: run_code` 的 `RetryPromptPart`，计入 B2103 |
| 程序调用不存在的函数 | `NameError`，`status="error"` |
| 程序传错参数 | 该次调用抛 `ToolError`（`code=None`，文案为参数校验信息），不计入 B2103 |
| 嵌套工具业务失败 | `ToolError`，`code` 为 `B2101`/`B2102` 等；程序可以捕获 |
| 嵌套工具未知异常 | 程序收到 `ToolError(code="A0001")`；本轮结束后运行以 `InternalError` 结束，与原生工具相同 |
| `spawn` 抛 `OSError` | `ToolError`：`Cannot start the code worker: <原因>` |
| Environment 已关闭（`spawn` 抛 `RuntimeError`） | 同上；会话正在关闭，运行随即被取消 |
| Agent 没有 Environment | 现有 `ToolError`：`This agent has no execution environment` |
| worker 崩溃、连接超时、非法帧 | `worker_failed`；输出中保留 Python 自己打印的错误 |
| 程序超时 | `timeout`；进程组被终止；在途嵌套调用记为已取消 |
| 运行被取消 | 进程组被终止；`run_code` 为失败结果，metadata 带已派发的嵌套调用 |
| 程序并发调用 | 只读并发安全的调用并发执行，其余独占，FIFO |
| 同一响应中两个 `run_code` | 串行执行（`run_code` 不是只读），各自一个 worker |
| 程序启动后台 bash | 返回 `TaskAccepted`；worker 结束后任务继续，完成通知照常交付 |
| 程序 fork 出的子进程在程序结束后仍在运行 | worker 退出时随进程组被 SIGKILL；`setsid` 脱离进程组的除外（与后台 bash 相同） |
| Server 崩溃后 resume | `run_code` 补齐为中断结果；worker 在 EOF 时自行退出 |

## 对其他模块的要求

| 模块 | 契约 |
| --- | --- |
| [Agent 架构](../design/agent.md) | `create_agent(tool_mode=)`；`ToolContext.dispatch`；`ToolCalled`/`ToolFinished.parent`；`failed_result(metadata=)`；`ello_server.agent` 导出 `ToolMode`、`RunCodeTool`、`RunCodeOutput`、`NestedCall`、`NestedCalls`、`nested_calls` |
| [Session](session.md) | `SessionHeader.tool_mode`；`Session.create(tool_mode=)`；resume 把头记录的值传给 `create_agent` |
| [Engine](engine.md) | `Engine.create(tool_mode=)`；`SessionSnapshot.tool_mode`；`ToolCallStarted`/`ToolCallFinished.parent` |
| [会话操作](session-ops.md) | fork 复制 `tool_mode`；`export_markdown` 列出嵌套调用；导出用的 registry 加入 `RunCodeTool()` |
| [Compaction](compaction.md) | 文件清单包含 `run_code` 中的嵌套调用 |
| 协议层 | `session.create` 增加 `tool_mode`；快照与 `tool.called`/`tool.finished` 带出新字段；`tools.schema.json` 增加 `run_code` 的 input（`RunCodeArgs`）与 output（`RunCodeOutput`）；回放为嵌套调用提供 `display`、`summary` |
| Client 命令行 | `--tool-mode`（见[工具模式](#工具模式)）；`ello -p --output-format stream-json` 的版本头经 `snapshot.tool_mode` 带出（头不另设字段）：新建会话为参数值，`--resume` 为快照中的值 |
| [TUI](tui.md) | `run_code` 卡片：subject 为程序首行，summary 为结果摘要，body 为嵌套调用的 headline 列表；实时阶段按 `parent` 把嵌套卡片挂到父卡片下 |

## 评测

ello-bench 增加"工具模式"维度，用两个同版本、同模型的 Ello 档案表达，不增加调度矩阵的轴。以下是对 ello-bench 的需求，由 ello-bench 在自己的仓库中设计和实现：

- `ElloProfile` 增加 `tool_mode: Literal["native", "code"] = "native"`。`entry = "print"` 时 launch 的 argv 追加 `--tool-mode <tool_mode>`；`entry = "exec"` 时 `tool_mode` 只允许 `native`（`model_validator` 校验），因为过渡入口不支持这个参数。
- `bench.toml` 中以两个档案对比，例如 `ello`（`tool_mode = "native"`）与 `ello-code`（`tool_mode = "code"`），`ref`、`model`、`config_file` 相同；档案名就是报告的分组键。
- `parse`：`tool.called` 中 `parent` 为 null 的计入 `tool_calls`，非 null 的计入新增的 `Parsed.nested_tool_calls`；版本头的 `snapshot.tool_mode` 与档案不一致时记一条 drift，报告在注意事项中列出。
- 报告的 Agent 表增加 `tool_mode` 一列，以及每个 attempt 的模型请求数（`usage.requests`）中位数、`nested_tool_calls` 总和；通过率、token、耗时沿用现有列。
- 验收：在 20 题子集上分别运行两个档案，`ello-bench report <run_id>` 生成对比报告，放在 ello-bench 的结果目录中，作为是否把 Code Mode 设为缺省的依据。

工具模式的对比依赖 `ello -p`（`entry = "print"`）：过渡入口 `exec` 不增加 `--tool-mode`。

## 文件布局

```text
agent/tools/
├── base.py              # ToolContext 增加 dispatch
├── dispatch.py          # 新增：ToolDispatch、NestedCall、NestedCalls、私有的并发闸
├── scheduler.py         # _settle 构造 ToolDispatch；_execute 接收 tools；取消时的 metadata；failed_result(metadata=)
└── code_mode/
    ├── __init__.py      # ToolMode、RunCodeTool、RunCodeArgs、RunCodeOutput、RunCodeStatus、nested_calls
    ├── tool.py          # RunCodeTool：描述、call、to_content、展示
    ├── signatures.py    # inline_scalar_defs、函数签名渲染
    ├── protocol.py      # 帧模型、PROTOCOL_VERSION、MAX_FRAME_BYTES
    ├── worker.py        # Server 端：控制通道、spawn、帧循环、清理
    └── _worker.py       # worker 端脚本，只依赖标准库，不被 import
agent/events.py          # ToolCalled、ToolFinished 增加 parent
agent/api/agent.py       # create_agent(tool_mode=)
agent/context/compaction.py   # 文件清单经 nested_calls 包含嵌套调用
session/records.py、session.py、fork.py、export.py   # tool_mode 与嵌套调用的导出
engine/                  # create(tool_mode=)、快照、事件的 parent
```

没有删除的代码。

## 测试要点

离线测试以 `FunctionModel` 驱动 `create_agent(tool_mode="code")`，在 `tmp_path` 上用 `LocalEnvironment` 真实启动 worker；不写假的 worker。

正常：

- 模型提交的程序依次 `read`、`edit`、`bash("python -m pytest -q")` 完成一次修改：文件被修改；事件中三个嵌套 `ToolCalled` 的 `parent` 是 `run_code` 的 ID、`tool_call_id` 为 `<id>.1`–`<id>.3`；历史中只有一对 `run_code` 调用与结果，结果 metadata 的 `calls` 有三对且每个 `result.tool_call_id` 与 `call` 相同；模型的第二次请求只看到 `run_code` 的结果，内容含 `[result]` 和 `[completed · 3 tool calls]`。
- `asyncio.gather` 两个 `read`：两个调用在时间上重叠（用记录进入与退出时刻的测试工具观察）；`gather(edit, read)` 时 `read` 在 `edit` 结束后才开始。
- 签名：内置工具的完整描述与快照一致；grep 的签名含 `after`、`ignore_case` 与 `Literal[...] = 'files_with_matches'`，docstring 含 `Args:`；程序以 `grep(pattern="x", ignore_case=True)` 调用时记录的 `ToolCallPart.args` 为 `{"pattern": "x", "-i": true}`。
- 后台：程序中 `bash(command="sleep 0.2; echo hi", run_in_background=True)` 返回 `TaskAccepted`；`run_code` 结束后完成通知进入下一次请求。
- 模式固定：`Session.create(tool_mode="code")` 后 resume 仍是 Code Mode；fork 出的会话头记录 `tool_mode == "code"`；旧会话（头记录没有该字段）resume 为 `native`；快照的 `tool_mode` 与头记录相同。

边界：

- 打印 100 000 字符：`output` 以 `[... 70000 characters omitted ...]` 开头；返回 50 000 字符的字符串：`result` 以 `[... 20000 characters omitted ...]` 结尾。
- `read` 一张 PNG：程序得到含 `[image attached to the run_code result]` 的文本；`run_code` 的内容是 `[文本, BinaryContent]`；metadata 中没有图片字节。
- 定义选择的工具为空：描述的函数列表为空，`return 1 + 1` 得到 `[result]\n2`。
- 返回 `{"a": object()}`：`result` 为 JSON，值为 `repr`。

非法输入：

- `SyntaxError` 的 `error` 指出行号且不含 worker 自身的栈帧；调用不存在的函数为 `NameError`；`read(path="x")`（参数名错误）抛 `ToolError` 且 `tool == "read"`、`code is None`，程序捕获后继续，运行没有因 B2103 结束。
- 模型在 Code Mode 下直接调用 `read` 四次：运行以 `ToolRetryExhaustedError` 结束。
- 工具名不是标识符的运行时工具：`create_agent(tool_mode="code")` 抛 `ValueError`。

下游失败：

- worker 在 `done` 之前 `os._exit(5)`：`worker_failed`，`error` 含退出码 5。
- `WORKER_PATH` 指向不存在的文件（monkeypatch）：`worker_failed`，输出含 Python 的 `can't open file`。
- 改写过的 worker 脚本（monkeypatch `WORKER_PATH`）向控制通道写入一行非 JSON：`worker_failed`，`error` 为 `invalid control frame`。
- 嵌套工具抛 `RuntimeError`：程序得到 `ToolError(code="A0001")`；运行以 `InternalError` 结束，历史中 `run_code` 与嵌套调用都已配对。
- 协议版本不一致（monkeypatch Server 端常量）：`worker_failed`，输出含 worker 写出的原因。

取消：

- 程序 `subprocess.Popen(["sleep", "100"])` 后 `await asyncio.sleep(100)`，`timeout=1`：约 1 秒后 `status == "timeout"`，worker 与 `sleep` 的 pid 都不存在，临时目录已删除。
- 同一程序在嵌套 `bash("sleep 100")` 中被 `Agent.cancel()`：运行以 `RunCancelled` 结束；`run_code` 结果 `outcome == "failed"`、`content["code"] == "B2003"`、metadata 的 `calls` 含该 bash 调用且结果为 `RUN_CANCELLED`；进程组不存在。
- `Session.close` 时正在运行的程序：worker 被回收（经 `Environment.aclose` 或取消路径）。

`make test-live`：live 测试以进程内 SDK 组装 `Session.create(tool_mode="code")`，在 fixture 仓库中完成"修好失败测试"：断言至少一次 `run_code` 的嵌套调用中含 `edit` 或 `write`，任务结束后 fixture 的测试通过。

## 不做

- 沙箱、资源限制（`RLIMIT_CPU`/`RLIMIT_AS`）、import 白名单：完全信任执行（ello-dev ADR-0004）；期限和取消已经能收回失控的程序。
- 跨调用保留状态（REPL 内核、codex 的 `store`/`load`）：每段程序一个新 worker（ello-dev ADR-0009），状态经结果和会话上下文传递。
- 程序运行中把输出流式交给模型或中途让出（codex 的 `yield_control`/`wait`）：长时间的工作用后台 `bash`，程序本身受期限约束。
- 结构化的工具返回值：两种模式的业务语义以模型文本为准（见[返回值](#工具函数的返回值)）。
- 程序调用 `run_code`：没有嵌套 worker 的调用方。
- 远端 Environment 中的 worker：还没有远端 Environment；出现时与它一起设计 worker 的位置和控制通道。
- `config.toml` 中的缺省工具模式：等评测结论；只有 `--tool-mode` 与协议参数两个入口。
- Pydantic AI 的 `CodeModeToolset`：它属于 Pydantic AI Agent 的 toolset 链（经 `RunContext.tool_manager` 派发），本仓库依赖的 `pydantic-ai-slim` 1.107.6 中没有它；Ello 有自己的 ReActLoop 和 ToolScheduler，只复用 `FunctionSignature`。
