# request_user_input

状态：设计。工具在 `agent/tools/builtin/request_user_input.py`，问题与回答模型、挂起登记在 `agent/tools/user_input.py`；会话侧的快照、事件与应答见 [Engine 的待应答请求](../modules/engine.md#待应答请求)，协议方法见[协议的待应答请求](../protocol/README.md#待应答请求)。

模型在运行中向用户提出一到三个问题，运行在原地等待回答，拿到回答后继续。回答可以来自 TUI、App 或 Channel（飞书卡片按钮、直接回复文字），第一个有效回答生效。

## 职责与边界

本工具拥有：

- 工具本身：参数、模型可见的描述、给模型的结果文本、通用展示；
- 问题与回答的 Pydantic 模型 `UserInputRequest`、`UserInputResponse`，以及回答的校验规则；
- `UserInputBroker`：一个 Agent 内挂起请求的登记、等待、应答和取消；
- 两个 Agent 事件 `UserInputRequested`、`UserInputResolved`。

不负责：

- 快照中的 `requests`、`request.opened`/`request.resolved` 会话事件、`ActiveSession.respond`（[Engine](../modules/engine.md#待应答请求)）；`session.respond` 与 `B2013` 的协议映射（[协议](../protocol/README.md#待应答请求)）；
- 非交互会话去掉本工具：`Tool.requires_user` 与 `create_agent(interactive=False)`（[协议的交互会话](../protocol/README.md#交互会话)）；
- daemon 重启后的修补：未配对的工具调用由 Session 的通用修补补齐（[Session 的 resume](../modules/session.md#resume)）；
- 问题面板与卡片的界面：TUI、App、[Channel](../modules/channel.md#request_user_input-的投递与回收)。

依赖：`ToolContext` 的 `call_id`、`emit`、`user_input`（见[ToolContext 的增补](#toolcontext-的增补)）。不访问 Environment、TaskRegistry 或会话存储。

## 参数

参数模型就是 `UserInputRequest`，`PendingRequest.params`、`QuestionView.questions` 直接复用它和它的成员，不另建 DTO。

```python
# agent/tools/user_input.py
class _Model(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")


class UserInputOption(_Model):
    label: str = Field(min_length=1, description="Choice text shown to the user, 1-5 words")
    description: str = Field(default="", description="What choosing this means or its trade-off, one sentence")


class UserInputQuestion(_Model):
    header: str = Field(min_length=1, description='Very short topic label shown above the question, e.g. "Database" (at most 12 characters)')
    question: str = Field(min_length=1, description="The full question, ending with a question mark")
    options: list[UserInputOption] = Field(default=[], max_length=4, description="2-4 choices; empty for a free-text question")
    multi_select: bool = Field(default=False, description="Allow choosing more than one option")
    # model_validator：同一问题内 label 不重复（回答按 label 引用选项）


class UserInputRequest(_Model):
    questions: list[UserInputQuestion] = Field(min_length=1, max_length=3, description="Questions to ask, answered in order")

    def validate_response(self, response: "UserInputResponse") -> None:
        """检查回答与问题对齐；不合法时抛 InvalidParameterError（A0004）。"""


class UserInputResponse(_Model):
    answers: list[list[str]]              # 与 questions 按下标对齐；每题一个或多个字符串
```

| 字段 | 消费方 |
| --- | --- |
| `header` | TUI 面板标题 `Question 1 of 2 · Database`；App 面板的分组标签；飞书问题卡片的问题标题 |
| `question` | 全部问题界面的正文；给模型的结果文本 |
| `options[].label` | 选项按钮与列表项；回答引用选项的值 |
| `options[].description` | TUI 列表的第二列、App 选项的说明行；飞书卡片不显示（按钮只放 label） |
| `options == []` | 全部界面显示为文字输入题 |
| `multi_select` | TUI/App 的勾选交互；Channel 按编号列表解析文字回答 |
| `answers` | 工具输出的 metadata；给模型的结果文本；Client 的工具卡片渲染 |

约束的理由：

- **一次最多 3 题**：每道题都打断用户；超过 3 题时应当拆成真正需要先决定的那几题。飞书里逐题文字回答，题数越多越容易答错位置。
- **每题最多 4 个选项，不设下限**：4 个以内能一眼看完、按数字键直接选；0 个选项就是文字题。只有 1 个选项的问题没有意义，但不值得为它多一次模型重试，界面照常显示（加上“自己输入”）。
- **自由文本总是允许**：每个选项题都附带“自己输入”（TUI 的 `Other…`，飞书的“也可以回复文字”），模型不要自己加 `Other` 选项。用户最常见的回答是“都不对，我要的是……”，把用户困在错误的选项里只会让模型基于错误的前提继续。因此没有 `allow_free_text` 开关。
- **回答按下标对齐，没有问题 ID**：问题只在这一次调用里存在，下标就是稳定标识；少一个模型必须编造并保持唯一的字段，也少一条校验。
- **只限制个数和非空，不限制文本长度**：长度上限会让模型因为多写几个字而重试一轮；过长的 header 由界面截断。
- **header 必填**：多题时它是用户区分题目的唯一短标签；Claude Code 与 codex 的同名字段都必填，主流模型在这套接口上很少漏掉。
- **description 可选（缺省为空）**：不是所有选项都需要解释，强制填写会诱导模型写废话；缺省为空串而不是 None，界面不需要判空分支。

参数校验失败（题数、选项数、空字符串、label 重复）由 ToolScheduler 生成 `RetryPromptPart`。

模型可见的描述：

```text
Ask the user one to three questions and wait for the answers. Use it when a decision materially changes the result and you cannot settle it by reading the code, running commands or following the instructions you were given: an ambiguous requirement, a choice between approaches with different trade-offs, or a preference only the user can state. Do not use it to ask for permission, to confirm that you should continue, or for anything you can find out yourself.

- Ask everything you need in one call; the run pauses until the user answers.
- For a choice, give 2-4 distinct options. Put the option you recommend first and add " (Recommended)" to its label. Do not add an "Other" option: the user can always type their own answer instead.
- Leave options empty for an open question that needs a typed answer.
- Set multi_select when several options can apply together.
- The result lists each question with the user's answer: an option label, or text the user typed.
```

使用说明只在这里：内置定义的提示词不点名本工具，非交互会话去掉工具后不留下悬空的指引（[协议的交互会话](../protocol/README.md#交互会话)）。

### 选用

内置 `ello` 定义（`agent/definition/builtin/ello.md`）默认选用本工具：`tools` 中列出 `request_user_input`，提示词不变。没有它时模型只能在最终回答里提问、结束本轮，丢掉运行中的上下文。自定义定义与 claw 定义按需选用；非交互会话（`ello -p`、exec 新会话）中它被去掉，见[非交互会话](#非交互会话)。

## 回答

`UserInputRequest.validate_response(response)` 的规则，按顺序检查，第一条不满足时抛 `InvalidParameterError`（A0004），文案中题号从 1 开始：

| 规则 | 文案 |
| --- | --- |
| `len(answers) == len(questions)` | `Expected <n> answers, got <m>` |
| 每题的回答非空，每个字符串 `strip()` 后非空，同一题内不重复 | `Question <i>: answers must be non-empty and distinct` |
| `multi_select` 为 False 或没有选项：恰好一个字符串 | `Question <i> takes exactly one answer` |
| 多选题：不等于任何 label 的字符串（用户输入的文字）至多一个 | `Question <i> takes at most one typed answer besides the options` |

- 一个字符串等于某个 `label`（逐字符相等）就是选中该选项，否则是用户输入的文字。不做大小写或空白归一化：Client 发送的是选项的原文；Channel 的文字匹配在它自己那一侧完成（[Channel](../modules/channel.md#request_user_input-的投递与回收)）。
- 不检查多选答案的顺序：顺序只影响展示，Client 按选项顺序发送。
- 回答的 JSON 形态错误（`answers` 不是数组的数组）在协议层 params 校验时得到 `A0002`，不到达这里。

没有“拒绝回答”：用户不想回答时中断运行（TUI 的 Esc 与 Ctrl+C、App 的中断按钮），或者在“自己输入”里写下想法。前者以取消配对，后者模型能读懂；多一种结果状态只会让模型多一条需要处理的分支。

## 挂起与应答

### UserInputBroker

```python
# agent/tools/user_input.py
class UserInputBroker:
    """一个 Agent 中挂起的 request_user_input 请求；登记、等待、应答和取消都经过它。"""

    async def ask(self, request_id: str, request: UserInputRequest, emit: Emit) -> UserInputResponse:
        """登记请求、发出 UserInputRequested，等待第一个有效回答。

        Raises:
            CancelledError: 等待中被取消；请求已注销并发出 UserInputResolved(outcome="cancelled")。
        """

    def respond(self, request_id: str, response: UserInputResponse) -> None:
        """校验并交付回答；同步完成，返回时请求已解决。

        Raises:
            RequestNotPendingError: 没有该挂起请求（B2013）：从未存在、已被回答或已取消。
            InvalidParameterError: 回答与问题不对齐（A0004）；请求仍挂起。
        """
```

| 成员 | 调用方 |
| --- | --- |
| `ask` | `RequestUserInputTool.call` |
| `respond` | `Agent.respond`（经 `Session.respond`、`ActiveSession.respond`，见 [Engine](../modules/engine.md#待应答请求)） |

内部是 `dict[str, _Pending]`，`_Pending` 持有 `request`、一个 `asyncio.Future[UserInputResponse]` 和登记时的 `emit`。每个 Agent 一个实例，由 `Agent.__init__` 构造，放进 `ToolContext.user_input`。

`ask(request_id, request, emit)`：

1. 登记 `_Pending`，`emit(UserInputRequested(request_id=, request=))`。
2. `await future`。
3. 被取消：`_pending.pop(request_id, None)` 取到条目时 `emit(UserInputResolved(request_id=, outcome="cancelled"))`；然后重新抛出。条目已被 `respond` 取走（回答与取消在同一轮事件循环中先后到达）时不再发事件：`answered` 已经发布，取消照常传播。
4. 返回 `future.result()`。

`respond(request_id, response)`，全程同步、没有 `await`：

1. 取 `_pending[request_id]`，不存在时抛 `RequestNotPendingError`。
2. `entry.request.validate_response(response)`，失败时抛出，条目不动。
3. 移除条目，`future.set_result(response)`，用条目登记时的 `emit` 发出 `UserInputResolved(request_id=, outcome="answered", response=)`。

“第一个有效回答生效”由第 1 步与第 3 步之间没有 `await` 保证：两个 Client 的 `session.respond` 和 Channel 的回答在单线程事件循环中依次执行，第二个在第 1 步就得到 `RequestNotPendingError`。不需要锁。

`emit` 在 `respond` 调用方的 task（协议请求的 task 或 Channel 的 task）中同步执行。`RunState.emit` 只做编号和同步分发，不依赖所在 task；`UserInputResolved` 因此在 `session.respond` 的响应写出之前已经发布，应答的 Client 先看到 `request.resolved` 再看到 `{}`。

### Agent 事件

```python
# agent/events.py
@dataclass(frozen=True, kw_only=True)
class UserInputRequested(_Event):
    """工具开始等待用户回答。"""

    request_id: str                       # = 该工具调用的 tool_call_id
    request: UserInputRequest


@dataclass(frozen=True, kw_only=True)
class UserInputResolved(_Event):
    """挂起的请求结束：被回答，或随运行取消。"""

    request_id: str
    outcome: Literal["answered", "cancelled"]
    response: UserInputResponse | None = None   # 仅 answered
```

二者加入 `AgentEvent` 联合，由 `ello_server.agent` 导出。

| 事件与字段 | 消费方 |
| --- | --- |
| `UserInputRequested` | `ActiveSession` 登记 `PendingRequest` 并发布 `request.opened`（[Engine](../modules/engine.md#待应答请求)）；Channel 的观察者发送问题卡片；SDK 调用方经 `session.stream()` 看到它后调用 `session.respond` |
| `UserInputResolved.request_id`、`outcome` | `ActiveSession` 移除请求并发布 `request.resolved`；Channel 去掉问题卡片的按钮，`answered` 显示“已回答”，`cancelled` 显示“已结束” |
| `UserInputResolved.response` | Channel 的问题卡片显示别处给出的回答（`答：…`）。`tool.finished` 中也有它，但取消竞争时不会有 `tool.finished`，而卡片只需要这一个事件就能收尾 |

Trace 与记忆的观察者忽略这两个事件：等待时间已经包含在工具 span 的时长里。

请求 ID 就是 `tool_call_id`：Client 用它把问题面板和 transcript 中的工具卡片对应起来，Channel 用它作为按钮回调的 payload，不需要第二套 ID。

### ToolContext 的增补

```python
@dataclass(frozen=True)
class ToolContext:
    ...                                   # 现有字段
    call_id: str | None = None            # 本次调用的 tool_call_id；ToolScheduler 为每个调用设置
    emit: Emit | None = None              # 本次运行的事件出口；同上
    user_input: UserInputBroker | None = None   # Agent 的挂起登记；Agent 构造时设置
```

| 字段 | 设置方 | 读取方 |
| --- | --- | --- |
| `call_id`、`emit` | `ToolScheduler._settle`（顶层调用）与 `ToolDispatch.call`（Code Mode 的嵌套调用，`call_id` 为嵌套调用自己的 ID）以 `dataclasses.replace` 设置 | `RequestUserInputTool.call` |
| `user_input` | `Agent.__init__` 构造 `ToolContext` 时 | `RequestUserInputTool.call` |

`call_id` 与 `emit` 放在 `ToolContext` 上而不是只给本工具一个绑定好的句柄：它们是“这一次调用”的通用事实，ToolScheduler 已经为每个顶层调用 `replace` 一次上下文（Code Mode 的 `dispatch`），多两个引用没有额外成本。三个字段为 None 只发生在绕过 ToolScheduler 或 Agent 直接调用 `call` 时，属于调用方错误，工具抛 `RuntimeError`。

## 工具

```python
# agent/tools/builtin/request_user_input.py
class UserInputResult(UserInputResponse):
    """工具输出：回答，加上只用于生成模型文本的问题。"""

    questions: list[UserInputQuestion] = Field(default=[], exclude=True)


class RequestUserInputTool(Tool[UserInputRequest, UserInputResult]):
    name = "request_user_input"
    args_type = UserInputRequest
    output_type = UserInputResult
    read_only = True
    concurrent_safe = False
    requires_user = True
    # execution_mode = "blocking"；timeout = None
```

`call(args, ctx)`：`response = await ctx.user_input.ask(ctx.call_id, args, ctx.emit)`，返回 `UserInputResult(answers=response.answers, questions=args.questions)`。

- **在 `BUILTIN_TOOLS` 中**：工具没有构造参数，依赖全部来自 `ToolContext`；定义的 `tools` 列出它才可见。
- **`requires_user = True`**：`create_agent(interactive=False)` 在装配前去掉它，`ello -p` 的新会话看不到它。
- **`concurrent_safe = False`**：同一个响应中的多次调用串行，前一个回答之后才出现下一个问题；Code Mode 中 `asyncio.gather` 的多次调用同样被独占闸串行（[Code Mode](../modules/code-mode.md#tooldispatchcall-的步骤)）。因此一个 Agent 同时至多一个挂起请求，TUI 与 Channel 不需要处理并列的问题。`read_only = True` 如实描述它不修改任何东西，但不影响调度（`parallel` 还要求 `concurrent_safe`）。
- **没有 `timeout`**：无人应答时请求一直挂起（见[行为规则](#行为规则)）。
- 不检查 `ctx.session_id`：SDK 直接使用 `Session` 时同样可以经 `session.respond` 回答。

### 输出

`UserInputResult` 写入 `ToolReturnPart.metadata` 的只有 `{"answers": [[...], ...]}`；问题在同一调用的 `ToolCallPart.args` 中，Client 按工具名把两者合起来渲染，不重复保存。`describe_result` 从 metadata 解析出 `questions = []` 的实例，`result_summary` 只用 `answers`。

模型文本（`to_content`）：

```text
The user answered your questions:
1. [Database] Which database should the migration target?
   Answer: PostgreSQL (Recommended)
2. [Scope] Which tables should be migrated?
   Answer: users, orders, the audit log too
Continue the task with these answers.
```

- 每题两行：`<i>. [<header>] <question>`、`   Answer: <答案用 ", " 连接>`。问题文本原样写出（含换行时原样保留），让模型在 compaction 之后仍能把回答和问题对应起来。
- 不标注哪个答案是用户输入的文字：模型能把它与自己给出的选项对照；多一个标记只会被当成内容的一部分。
- 不截断：题数与选项数有上限，用户输入的文字就是要交给模型的内容。

展示：

| 方法 | 结果 |
| --- | --- |
| `display(args)` | `title = "Question"`；`summary` 为第一题的 `question` 首行，截到 80 个字符（超出以 `…` 结尾），多题时追加 ` (+<n-1> more)` |
| `result_summary(output)` | 每题的答案以 `, ` 连接、题与题之间以 `; ` 连接，截到 80 个字符 |

通用渲染据此显示 `Question  Which database should the migration target? (+1 more)` 与 `⎿ PostgreSQL (Recommended); users, orders, the audit log too`。TUI 与 App 按工具名做富渲染（问题加回答的列表），未知版本或校验失败时退回通用渲染（[协议的工具渲染](../protocol/README.md#工具渲染)）。`UserInputRequest` 与 `UserInputResult` 生成进 `tools.schema.json`。

## 行为规则

### 正常

`FunctionModel` 风格的一次往返，事件按 revision 顺序：

```text
record(message: ModelResponse 含 request_user_input 调用)    # 问题的事实，先于执行写入
tool.called(part)                                              # 工具卡片
request.opened(PendingRequest(id=tool_call_id, ...))           # 问题面板、问题卡片
  …等待；不占用模型请求，运行保持 running…
request.resolved(answered)                                     # 某个 Client 的 session.respond 在返回 {} 之前发布
tool.finished(ToolReturnPart(metadata={"answers": ...}))
record(message: ModelRequest 含该 ToolReturnPart)              # 回答的事实
…下一次模型请求…
```

- 等待期间到达的 steer 照常入队，在本工具返回之后、下一次模型请求之前交付（ADR-0011 的边界）：模型先看到回答，再看到 steer。follow_up 在本轮结束后交付。
- 等待期间 `session.update(model=)` 照常生效于下一次请求。

### 无人应答

不设超时，请求一直挂起，直到被回答、运行被中断或进程停止。

- 理由：Agent 问的是只有用户能决定的事；替用户选一个缺省值，或在若干分钟后让运行失败，都比让它等着更糟。claw 的用户可能几小时后才在飞书里回复，本机用户可能离开了终端。等待中的运行只占一个挂起的 future，不占模型请求和执行环境。
- 没有任何 Client 或 Channel 在线时同样等待：之后连上的 Client 从快照看到请求。
- 运行的 `max_runtime`（定义中的运行期限，缺省不限）照常计时：设置了期限的定义，等待时间计入期限，到期时运行以 `RUN_TIMEOUT` 失败，请求以 `cancelled` 结束。期限是定义作者对整轮运行的约束，本工具不例外处理。

### 非法输入

- 参数非法：`RetryPromptPart`，计入同一工具连续无效调用的上限（B2103）。
- 回答非法：`respond` 抛 `InvalidParameterError`（A0004），请求仍挂起，同一 Client 或其他 Client 可以再次回答。
- 回答未知或已结束的请求：`RequestNotPendingError`（B2013）。

### 取消

运行被取消（`session.interrupt`、`max_runtime` 到期、drain 超时、`stop`、会话 `close`）时取消经 `Task.cancel()` 传到 `ask`：

1. `ask` 注销请求，发出 `UserInputResolved(cancelled)`，`ActiveSession` 发布 `request.resolved(cancelled)`，全部 Client 关闭面板，Channel 去掉卡片按钮；
2. 工具调用由 `ToolRound` 补齐为 `RUN_CANCELLED` 失败结果（`{"code": "B2003", "message": "Agent run cancelled"}`），不发 `tool.finished`；
3. 运行写 `run.ended(status="cancelled")`（`max_runtime` 为 `failed`/`B2004`）。

回答与中断在同一轮事件循环中先后到达时，先到者生效：回答先到则 `request.resolved(answered)` 已发布、`session.respond` 返回成功，但工具结果仍是取消（运行已被取消，回答没有交给模型）；中断先到则回答得到 `B2013`。两种情况下历史都只有一个配对结果。

### 并发

- 多个 Client 与 Channel 同时回答：第一个有效回答生效，其余得到 `B2013`；全部订阅者收到同一个 `request.resolved`（见 [UserInputBroker](#userinputbroker)）。
- 同一 Agent 同时至多一个挂起请求（`concurrent_safe = False`）。快照的 `requests` 仍是列表：多 Agent 编排出现子 Agent 的请求时不改变形态。
- 无效回答不消耗请求：另一个 Client 的有效回答仍可以在它之后生效。

### 断开与重连

请求属于 `ActiveSession`，与连接无关。Client 断开不影响它；重连后 `session.subscribe` 的快照 `requests` 含仍在等待的请求，Client 据此重新打开面板（本地已选未提交的答案丢失）。等待的起点是 `PendingRequest.created_at`，重连后的“等待了多久”与断开前一致。

### 进程停止与恢复

挂起状态只在内存中，不持久化；问题与回答的事实是工具调用与工具结果，随会话记录持久化。

| 情况 | 会话记录中的形态 |
| --- | --- |
| 已回答 | `ModelResponse` 中的 `ToolCallPart(tool_name="request_user_input", args=<UserInputRequest>)`，之后 `ModelRequest` 中配对的 `ToolReturnPart(content=<模型文本>, metadata={"answers": ...})` |
| 运行被取消（含 drain 超时、`stop`） | 配对的失败结果 `content={"code": "B2003", "message": "Agent run cancelled"}`，`outcome="failed"`；`run.ended(status="cancelled")` |
| 进程未经 stop 退出（崩溃、kill -9、断电） | 文件中只有 `ToolCallPart`，没有配对结果，也没有 `run.ended` |

最后一种由下次打开会话时的通用修补处理（[Session 的 resume](../modules/session.md#resume) 第 4 步），本工具没有特例：

1. 未配对的 `request_user_input` 调用补上失败结果：`RUN_CANCELLED`，文案 `Session interrupted; the tool call may or may not have run.`；
2. 未结束的运行补上 `run.ended(status="interrupted")`；
3. 新的 `ActiveSession` 的 `requests` 为空：请求随中断的运行失效，Client 不再显示面板，旧的飞书问题卡片点击后得到 `这个问题已经结束。`。

不为本工具改写修补文案（例如“用户没有回答”）：崩溃前一刻回答可能已经交付而结果尚未落盘，“可能已执行”对它同样成立；修补函数保持对工具一无所知。模型在下一轮看到失败结果，会在需要时重新提问；用户也可以直接在下一条消息里给出答案。

不在恢复时重新挂起请求：原来的运行已经结束（`interrupted`），重新挂起需要“没有运行的挂起请求”或自动开始一轮新运行，二者都会让一个用户没有发起的运行出现。

drain：`ello daemon stop --drain` 不设期限，等待中的运行与其他运行一样等它自然结束，即等到有人回答；Client 在 drain 期间仍可连接并回答。信号触发的 drain 在 5 秒后中断它（[daemon](../modules/daemon.md)）。

### Code Mode

会话的工具模式为 `code` 时，`request_user_input` 是程序中的一个函数，调用是一次嵌套调用：

- 请求 ID 是嵌套调用的 ID（`<run_code 的 tool_call_id>.<n>`），`tool.called` 带 `parent`，Client 把问题面板对应到 `run_code` 卡片下的那一行；
- 程序得到的返回值是上面的模型文本；运行被取消时程序随 worker 一起终止，不会看到返回值；
- 等待时间计入程序的 `timeout`（缺省 300 秒）：到期时 worker 被终止，请求以 `cancelled` 结束，`run_code` 以 `status="timeout"` 返回，模型可以在下一段程序或原生回答中重新提问。程序期限覆盖程序中的一切调用，本工具不例外。

### 非交互会话

`interactive = False` 的会话中工具不存在（[协议的交互会话](../protocol/README.md#交互会话)）。`ello -p --resume` 一个交互会话、模型提问时由 `ello -p` 中断并以 1 退出（[stream-json](../protocol/stream-json.md#一次运行)）；过渡入口 `ello-server exec` 的同样处理见 [Headless 执行](../modules/exec.md#退出码与中断)。

## 错误

| 情况 | 结果 |
| --- | --- |
| 参数非法（题数、选项数、空字符串、label 重复） | ToolScheduler 生成 `RetryPromptPart` |
| `ctx.user_input`、`ctx.call_id` 或 `ctx.emit` 为 None | `RuntimeError`（调用方错误），ToolScheduler 按未知异常处理 |
| 运行被取消 | `RUN_CANCELLED` 配对（`ToolRound` 补齐） |
| 回答非法 | `respond` 抛 `InvalidParameterError`（A0004），不影响工具调用 |
| 回答的请求不在挂起中 | `respond` 抛 `RequestNotPendingError`（B2013） |

`RequestNotPendingError` 是新增异常（`ElloError` 子类，`code = REQUEST_NOT_PENDING = "B2013"`，`default_message = "This question is no longer waiting for an answer"`），与 `InvalidParameterError`（A0004，`default_message = "Invalid parameter"`，若尚未存在）一起加入 `ello_server.errors`。编号见[错误码规范](../modules/error-codes.md)。

## 对问题界面的约定

TUI、App 的问题面板与 Channel 的问题卡片按以下契约实现；界面细节属于各自的设计。

- **数据来源**：快照的 `requests`、`request.opened` 的 `PendingRequest.params`（即 `UserInputRequest`）；问题按 `questions` 的顺序逐题显示。
- **三种形态**：`options` 为空是文字题，回答 `[text]`；`multi_select = False` 是单选，回答 `[label]` 或 `[text]`；`multi_select = True` 是多选，回答为选中的 label（按选项顺序），加上至多一条输入的文字。每个选项题都提供“自己输入”的入口，不需要请求中的开关。
- **提交**：全部题目答完后一次 `session.respond(session_id, request_id, response)`（Channel 为 `ActiveSession.respond`）。
- **结果**：`{}` 表示已生效，等待 `request.resolved` 关闭面板；`B2013` 表示已被别处回答或运行已结束，按“他人先回答”处理；`A0004` 显示 `message` 并保持面板，用户修改后重试。
- **关闭**：面板不能被单独关闭而让请求继续等待；用户不想回答时中断运行。`request.resolved` 到达时（任何一方回答、运行被中断）关闭面板。
- **回放**：transcript 中的问答由工具卡片渲染：问题取 `ToolCallPart.args`，回答取 `ToolReturnPart.metadata.answers`；失败结果（取消、修补）显示为未回答。

[TUI 的问题面板](../modules/tui.md#146-问题面板request_user_input)按本约定实现：问题没有 `id`，回答以列表按下标对齐；选项题总是追加 `Other…`；`header` 必填；`description` 为空串而不是 null；`request.resolved` 只带 `request_id` 与 `outcome`。

## 文件布局

新增：

```text
server/src/ello_server/agent/tools/user_input.py              # UserInputOption、UserInputQuestion、UserInputRequest、UserInputResponse、UserInputBroker
server/src/ello_server/agent/tools/builtin/request_user_input.py  # RequestUserInputTool、UserInputResult
server/tests/unit/agent/tools/test_request_user_input.py
server/tests/unit/engine/test_requests.py
server/tests/live/test_request_user_input.py
```

修改：

| 文件 | 改动 |
| --- | --- |
| `agent/tools/base.py` | `ToolContext.call_id`、`emit`、`user_input`；`Tool.requires_user`（若交互会话的裁剪尚未实现，随本工具一起实现） |
| `agent/tools/scheduler.py` | `_settle` 以 `replace(self._context, call_id=call.tool_call_id, emit=emit, ...)` 构造本次调用的上下文 |
| `agent/tools/dispatch.py` | 嵌套调用的上下文同样设置 `call_id`（嵌套调用的 ID）与 `emit`（Code Mode 尚未实现时，由它实现时一起加入） |
| `agent/tools/builtin/__init__.py` | `BUILTIN_TOOLS` 加入 `RequestUserInputTool()` |
| `agent/events.py` | `UserInputRequested`、`UserInputResolved` 加入 `AgentEvent` |
| `agent/api/agent.py` | 构造 `UserInputBroker` 放进 `ToolContext`；`Agent.respond(request_id, response)` |
| `agent/__init__.py`、`agent/tools/__init__.py` | 导出问题与回答模型、`UserInputBroker`、两个事件、`RequestUserInputTool` |
| `agent/definition/builtin/ello.md` | `tools` 加入 `request_user_input`，提示词不变 |
| `session/session.py` | `Session.respond`（[Session](../modules/session.md#会话级控制)） |
| `engine/models.py`、`engine/events.py`、`engine/active.py` | `PendingRequest`、快照 `requests`、`RequestOpened`、`RequestResolved`、`ActiveSession.respond`（[Engine](../modules/engine.md#待应答请求)） |
| `errors/__init__.py` | `REQUEST_NOT_PENDING`、`RequestNotPendingError`；`InvalidParameterError`（若尚未存在） |
| `protocol/methods.py`、`protocol/handlers/session.py` | `session.respond`（[协议](../protocol/README.md#sessionrespond)） |
| `cli/main.py` | 过渡入口 exec：新会话 `interactive=False`；`--resume` 的交互会话收到 `UserInputRequested` 时取消运行并以 1 退出（[Headless 执行](../modules/exec.md#退出码与中断)） |
| `devtools/scenarios.py` | 新增 `question` 与 `question-interrupt` 两个录制场景 |

没有删除的代码。

## 测试要点

`tests/unit/agent/tools/test_request_user_input.py` 以 `create_agent` 加 `FunctionModel`、记录型 sink 装配；`tests/unit/engine/test_requests.py` 以 Engine 的测试装配（`FunctionModel`、`JsonlSessionStore(tmp_path)`、内存 `InputQueue`）。断言经公共接口：事件序列、`snapshot().requests`、`respond` 的返回与异常、`Engine.records` 中的配对结果与 `run.ended`。

- 正常：
  - `FunctionModel` 第一次响应调用 `request_user_input`（一道单选、一道文字题）；sink 收到 `UserInputRequested` 后 `respond(id, UserInputResponse(answers=[["PostgreSQL"], ["users only"]]))`；工具结果的 `content` 等于固定文本，`metadata == {"answers": [["PostgreSQL"], ["users only"]]}`；第二次模型请求含该结果；事件顺序为 `ToolCalled` → `UserInputRequested` → `UserInputResolved(answered)` → `ToolFinished`；
  - Engine：`request.opened` 之后 `snapshot().requests` 恰好一项，`id` 为 `tool_call_id`、`run_id` 为当前运行；`respond` 后先 `request.resolved(answered)`、再 `tool.finished`，`requests` 为空，运行以 `completed` 结束；
  - 多选题回答两个 label 加一条文字被接受；选项题回答不在选项中的文字被接受；
  - `display` 与 `result_summary` 的文本；工具描述与参数 schema 是固定文本（对照本文件）。
- 边界：
  - 同一响应中两个 `request_user_input` 调用：第二个的 `request.opened` 在第一个 `request.resolved` 之后，任何时刻 `requests` 至多一项；
  - 订阅后断开再订阅：新快照的 `requests` 含该请求，`created_at` 不变，用新订阅回答后运行继续；
  - 两个订阅者都收到同一个 `request.resolved`；
  - 回答与 `interrupt` 在同一轮事件循环中（先 `respond` 再 `interrupt`，中间不 `await`）：`respond` 成功，工具结果是 `B2003`，`run.ended(cancelled)`，历史中只有一个配对结果。
- 非法输入：
  - 参数：0 题、4 题、5 个选项、空 `label`、同一题 label 重复都得到 `RetryPromptPart`；
  - 回答：数量不对、单选两项、文字题两项、空字符串、同一题重复、多选两条文字，各得到 `InvalidParameterError`，文案含题号；之后 `requests` 仍有该请求，再给一个有效回答运行继续；
  - 未知 `request_id`、已回答的请求、未打开的会话（协议层）得到 `RequestNotPendingError`（B2013）。
- 下游失败：会话钩子的观察者在 `UserInputRequested` 上抛异常时，`request.opened` 仍发布，回答后运行照常完成；绕过 ToolScheduler 直接 `call` 且 `ctx.user_input` 为 None 时抛 `RuntimeError`。
- 取消：
  - 等待中 `interrupt(run_id=当前)`：`request.resolved(cancelled)`，工具结果 `outcome == "failed"`、`content["code"] == "B2003"`，没有 `tool.finished`，`run.ended(cancelled)`，`requests` 为空；之后 `respond` 得到 `B2013`；
  - 等待中 `drain(timeout=0.1)`：同上，`run.ended(cancelled)`，会话关闭；
  - Code Mode：程序 `await request_user_input(questions=[...])` 打开的请求 ID 以 `run_code` 的 ID 加 `.1` 结尾，回答后程序得到模型文本；`timeout=1` 的程序在等待中到期时 `request.resolved(cancelled)`，`run_code` 的 `status == "timeout"`，运行继续。
- 恢复：会话记录以 `run.started` 加一条含未配对 `request_user_input` 调用的 `ModelResponse` 结尾（模拟崩溃）；`Engine.open` 后记录末尾是 `RUN_CANCELLED` 的修补结果与 `run.ended(interrupted)`，快照 `requests` 为空，`respond` 得到 `B2013`。
- 非交互：`create(interactive=False)` 的会话中模型请求的工具列表没有 `request_user_input`（已列在[协议的测试要点](../protocol/README.md#测试要点)）；exec `--resume` 一个交互会话、模型提问时退出码为 1，stderr 含提示文案，记录以 `run.ended(cancelled)` 结束。
- 协议（`tests/unit/protocol/`）：两个连接各订阅同一会话，先后 `session.respond`：第一个 `{}`，第二个 `B2013`；`response` 不是数组的数组得到 `A0002`；`request.opened`、`request.resolved`、`session.respond` 与 `B2013` 各有 fixture；`streams/question.jsonl`（提问、回答、完成）与 `streams/question-interrupt.jsonl`（提问、中断）由真实 Engine 录制。

`make test-live`（`tests/live/test_request_user_input.py`，经 Engine 与真实模型）：

1. 用内置 `ello` 定义新建交互会话，在临时目录中提交 `Create greeting.txt containing a one-line greeting. Before writing it, ask me which language the greeting should be in.`；等到 `request.opened`，断言 `params.questions` 非空，对每题回答 `["French"]`（文字回答总是有效）；断言运行 `completed`、`greeting.txt` 存在且内容不是英文问候语（含 `bonjour` 或 `salut`，忽略大小写），工具结果的 metadata 等于所给回答。
2. 同一场景在 `request.opened` 之后关闭订阅、重新 `subscribe`，从新快照的 `requests` 取请求回答；运行同样完成。

## 不做

- 超时与缺省答案：理由见[无人应答](#无人应答)。
- “拒绝回答”结果：中断或输入文字已经覆盖，见[回答](#回答)。
- 问题 ID 与按 ID 的回答映射：下标对齐足够，见[参数](#参数)。
- 每个选项的预览（Claude Code 的 `preview`）：需要等宽或 HTML 渲染约定，当前三个界面都没有对应设计。
- 恢复时重新挂起请求：见[进程停止与恢复](#进程停止与恢复)。
- 挂起状态的持久化：唯一的读取方是重启后的 Client，而运行已被修补为 `interrupted`，持久化的请求没有可以交付回答的对象。
- 子 Agent 提问：子 Agent 的事件不经过会话的 `ActiveSession`，多 Agent 编排设计时再决定是否把子 Agent 的请求转发给父会话。
- 会话列表中的“等待回答”状态：会话摘要来自投影，挂起状态不在会话记录中；需要时由打开会话的 Client 从快照判断。
