# Compaction

状态：已确认，Phase 2 实现。

Compaction 把较早的历史压缩为摘要，之后的模型请求使用“摘要 + 近期原始消息”。原始消息从不删除或改写：内存历史和 JSONL 仍保存全部消息，compaction 只追加一个 checkpoint，改变之后 `build` 生成的请求视图。

设计参考了 claude-code、codex、pi、ya-mono 和旧 Ello：checkpoint 记录形式取自旧 Ello，阈值公式取自 claude-code/pi，切点规则和迭代摘要取自 pi，缓存友好的摘要请求取自 claude-code/ya-mono，失败处理取自 claude-code。

## 代码位置

| 位置 | 职责 |
| --- | --- |
| `agent/context/manager.py` | 保存 checkpoint 和裁剪水位，按视图规则组装请求；只管数据，不调用模型 |
| `agent/context/compaction.py` | `Compactor`、`CompactionPolicy`：判断是否裁剪或压缩、选切点、生成文件清单、发起摘要请求与失败重试、写 checkpoint |
| `agent/context/pruning.py` | 请求级工具输出裁剪的纯函数，见[请求级工具输出裁剪](context-pruning.md) |
| `agent/loop/react.py` | 每次模型请求前调用 `compactor.maybe_compact()`；上下文超限时调用 `compactor.compact("reactive")` 后重试 |
| `models/retry.py` | 识别上下文超限错误 |

## 配置

`config.toml` 的 `[context]` 段映射为 `CompactionPolicy`，经 `AgentRuntime.compaction` 注入：

```toml
[context]
compact_buffer_tokens = 20000   # 触发前保留的缓冲
keep_recent_tokens = 20000      # 压缩后保留的近期原文预算
max_context_tokens = -1         # 有效窗口上限；-1 表示使用模型的 context_window
prune_tool_output = true        # 以下三项见请求级工具输出裁剪
prune_keep_recent_tokens = 40000
prune_min_tokens = 20000
```

## 与请求级工具输出裁剪的关系

[请求级工具输出裁剪](context-pruning.md)是第一级缩减，compaction 是第二级。两者共用下面的阈值，都在 `maybe_compact` 中判断：超过阈值时先裁剪；裁剪后回到阈值以下就不压缩，否则在同一次调用中接着压缩。reactive 与 manual 触发不先裁剪。摘要请求使用含裁剪的当前视图，与上一次主请求前缀一致。

`context_window` 来自模型档案，经 `ResolvedModel.context_window` 提供给 Agent。

## 触发

### 阈值

```text
effective_window = min(context_window, max_context_tokens)      # max_context_tokens = -1 时即 context_window
output_reserve   = min(max_tokens, 32_000)                      # max_tokens 未设置时取 32_000
threshold        = effective_window − output_reserve − compact_buffer_tokens
```

采用绝对余量而不是比例：比例阈值在 1M 窗口上白白留出 200k，在 128k 窗口上又可能不够一轮输出加一次大文件读取。余量需要覆盖三件事：模型下一轮的输出、下一轮追加的工具结果，以及摘要请求本身（它必须在当前上下文之上再追加一条指令并得到输出）。`output_reserve` 封顶 32k，因为模型实际输出远小于档案允许的最大输出。`max_context_tokens` 让用户把 1M 窗口限制在更小的范围内使用，兼顾成本和长上下文下的质量衰减。

模型档案没有 `context_window` 时不自动压缩，被动压缩和手动压缩仍然可用。

### 计量

```text
used = 最近一次 ModelResponse 的 usage.input_tokens + usage.output_tokens
     + 该响应之后追加消息的字符数 ÷ 4
```

provider 报告的 usage 覆盖了系统指令、工具定义和整个请求视图，是最准确的基线；之后追加的内容（主要是工具结果）用字符数估算。视图最近一次改变（checkpoint 或裁剪，即 `ContextManager.view_changed_at`）之后还没有新响应时，整个视图按字符数 ÷ 4 估算。

`estimate_tokens` 对 `UserPromptPart` 和 `ToolReturnPart` 中的每个 `BinaryContent`、`ImageUrl` 固定计 `IMAGE_TOKENS = 2_000`，与 Claude Code microcompact 的 `IMAGE_MAX_TOKEN_SIZE` 一致；按 base64 字符数估算会把一张截图算成数十万 token，而实际计费约为宽 × 高 ÷ 750，Anthropic 与 OpenAI 缩放后的上限都在这个量级。`ToolReturnPart` 的文本部分按 `model_response_str()` 计算，不包含图片数据。

### 时机

| trigger | 时机 |
| --- | --- |
| `auto` | 每次模型请求前，`used > threshold` |
| `reactive` | 模型请求因上下文超限失败；每次请求最多一次 |
| `manual` | `agent.compact(instructions)`，只能在空闲时调用 |

## 切点

切点 `cut` 是历史索引：`history[:cut]` 由摘要代替，`history[cut:]` 原样保留。

1. 从历史末尾向前累计消息的估算 token，直到累计值达到 `keep_recent_tokens`，得到候选位置。
2. 从候选位置向前找最近的合法切点；找不到时向后找；都没有时取 `len(history)`（全部压缩）。
3. 合法切点：`history[i]` 是 `ModelResponse`，或是只含用户输入（`UserPromptPart`）的 `ModelRequest`；`len(history)` 也合法。含 `ToolReturnPart` 或 `RetryPromptPart` 的请求之前永远不是切点，因此工具调用与结果不会被拆开。
4. `cut` 必须大于当前 checkpoint 的 `first_kept`；否则没有可压缩的内容，本次 compaction 视为失败。

coding 任务常见“一条用户消息后跟数百次工具调用”，所以按 token 预算而不是按用户轮次保留原文。

## 摘要请求

### 缓存友好

摘要请求使用主模型，并与上一次主请求保持同一个前缀：相同的模型、系统指令、工具定义、`ModelSettings` 和当前视图，只在末尾追加一条摘要指令。会话内切换模型或 effort 之后，“主模型”指上一次主请求实际使用的模型与设置，而不是切换后的模型；还没有任何主请求时用当前模型（[Engine](engine.md#切换)）。这样整个历史命中 prompt cache，只按缓存读取计费；换用 auxiliary 模型既可能装不下，又会让缓存全部失效。

- 不修改 `tool_choice`、thinking 等请求设置：Anthropic 在这些参数变化时会使消息缓存失效。改由指令要求不调用工具；响应中如果有工具调用则丢弃，只取文本部分，没有文本时视为失败。
- 模型档案为 Anthropic 协议时默认开启 Pydantic AI 的 `anthropic_cache_instructions`、`anthropic_cache_tool_definitions` 和 `anthropic_cache_messages`（档案字段 `prompt_cache = true` 可关闭）；OpenAI 协议的前缀缓存由服务端自动处理。
- 摘要请求走现有 `RetryPolicy`；它的 usage 计入本次运行（手动压缩不属于运行），同时记入 `Checkpoint.usage`，不计入 `max_turns`。

### 迭代

视图中已有上一份摘要时，指令要求在它的基础上保留、补充和更新，而不是从头重写，保证多次压缩后最早的目标、要求和决定仍然存在。

### 指令

```text
Your task is to create a checkpoint summary of the conversation so far. It will replace the
earlier history, so another assistant can continue the work without losing anything important.
Do not call any tools. Respond with the summary only, in the language the user has been using.

If the conversation begins with a previous summary, update it: keep every point that still
holds, add what happened since, and correct anything that changed. Do not drop the original
goal or any user requirement.

Use exactly these sections:

## Goal
What the user ultimately wants, including the original request.

## User Requirements
Every explicit instruction, constraint and preference the user stated, quoted where precise
wording matters.

## Progress
### Done
### In Progress
### Blocked

## Key Decisions
Decisions made and why.

## Errors and Fixes
Failures encountered, their causes and how they were resolved.

## Next Steps
The concrete next actions, in order.

## Critical Context
Facts needed to continue: paths, identifiers, commands, test results, values, open questions.

Keep it dense and factual. Target at most 2,000 words.
```

`agent.compact(instructions)` 的额外侧重要求追加在指令末尾：`Additional focus from the user: ...`。

### 文件清单

### 图片

摘要请求把视图原样发给主模型，图片也在其中，模型可以把图中与任务相关的内容写进摘要；不像 Claude Code 那样在摘要前把图片换成 `[image]`，因为那会改变前缀、让缓存失效（ADR-0021）。被压缩掉的图片之后只以摘要文字的形式存在；需要再看时，模型根据文件清单重新 `read`（`read` 读取的图片路径同样计入已读文件）。

### 文件清单

`## Files` 一节由代码生成，拼接在模型摘要之后，不由模型撰写：

- 从被压缩区间的 `ToolCallPart` 收集：`read` 的 `file_path` 计入已读文件（文本和图片相同），`write`、`edit` 的 `file_path` 计入已修改文件；已修改的文件不再出现在已读列表中；
- Code Mode 会话中，被压缩区间内每个 `run_code` 结果的嵌套调用（`nested_calls(part)`，见 [Code Mode](code-mode.md#历史中的记录)）按同一规则计入，顺序为它们在程序中的派发顺序；
- 与上一个 checkpoint 的清单合并，因此逐次继承；
- 路径按[工具通用约定](../tools/README.md#路径)显示。

## Checkpoint

```python
@dataclass(frozen=True)
class Checkpoint:
    summary: str                     # 模型摘要，不含文件清单
    first_kept: int                  # 保留原文的起始历史索引
    read_files: tuple[str, ...]
    modified_files: tuple[str, ...]
    tokens_before: int
    usage: RunUsage = field(default_factory=RunUsage)   # 生成本 checkpoint 的摘要请求的用量
```

- `usage` 是本次 compaction 全部摘要请求（含上下文超限后的丢弃重试和 `RetryPolicy` 重试中已收到响应的那些）的 `RunUsage` 之和：Compactor 以一个局部 `RunUsage` 累计每个摘要响应的 `usage`（`requests += 1`），写入 checkpoint。消费方是会话累计用量的折叠（[Engine](engine.md#用量)、[存储设计](storage.md#投影规则)）；摘要请求不进入任何 `message` 记录，没有这个字段就无法计费；
- 失败的 compaction 不写 checkpoint，它已发生的摘要请求用量不计入会话累计（没有记录可以承载它）；
- `ContextManager.checkpoint(cp)` 保存 checkpoint，并经 `MessageLog.append_compaction` 写入 JSONL 的 `compaction` 记录；
- `first_kept` 是消息在历史中的索引。JSONL 中 `message` 记录按同一顺序追加，resume 时按同一顺序重建，索引稳定；
- resume 取最后一条 `compaction` 记录作为当前 checkpoint；
- 只有最新的 checkpoint 影响视图。

## 视图

有 checkpoint 时，`build()` 生成：

```text
[系统指令]                       # MessageSource 每次重新提供：定义提示词、项目指令、环境信息
ModelRequest(
  UserPromptPart(摘要前言 + 摘要 + 文件清单),
  [当前轮的原始用户请求]          # 仅当 history[first_kept:] 中没有用户输入时
)
history[first_kept:]             # 水位 pruned_before 之前的工具结果按裁剪规则截断
[其他 MessageSource 贡献]
```

模型档案 `image_input = false` 时，视图中的图片替换为占位文本（[Agent 架构 §5.4](../design/agent.md#54-用户输入与图片)），发生在裁剪之后。带回视图的"当前轮原始用户请求"如果含图片，图片原样保留（受同一条降级规则约束）。

摘要前言：`This session continues from an earlier conversation. The earlier history was compacted into the summary below; the messages after it are the recent history, verbatim.`

切点落在一轮中间时，本轮的用户请求被压缩掉了；把 `first_kept` 之前最近一条含 `UserPromptPart` 的请求原样放入视图，模型始终能看到用户原话。它只属于视图，不写入历史。

项目指令和环境信息属于 MessageSource，每次 build 都重新提供，压缩后自动恢复。压缩后不重新附加最近读过的文件；需要时模型根据文件清单重新读取。

## 失败处理

| 情况 | 行为 |
| --- | --- |
| 摘要请求上下文超限 | 从视图中摘要之后的部分按消息组（ModelResponse 及其工具结果为一组）丢弃最旧的一组或多组，约为超出量；最多重试 3 次，仍超限时以 `ContextOverflowError` 失败。此时缓存失效，这是兜底路径 |
| 摘要请求其他错误 | 按 `RetryPolicy` 重试，预算用尽后本次 compaction 失败 |
| 没有可压缩内容或摘要为空 | 本次 compaction 失败，错误为 `CompactionError`（B2008） |
| auto 失败 | 发出 `CompactionFailed`，本次模型请求照常发出。连续 3 次失败后该 Agent 停止自动压缩（`disabled=True`）；任何一次成功重置计数 |
| reactive 失败 | 运行以 `ContextOverflowError`（B2006）结束 |
| reactive 成功后重试仍超限 | 运行以 `ContextOverflowError` 结束 |
| manual 失败 | `agent.compact()` 抛出对应 `ElloError` |
| 取消 | `CancelledError` 原样传播，不写 checkpoint |

### 上下文超限识别

Pydantic AI 没有统一的超限异常。`models/retry.py` 增加 `is_context_overflow(error)`：`ModelHTTPError` 状态码为 400 或 413，且响应体匹配以下任一文案（不区分大小写）：

```text
prompt is too long
context_length_exceeded
maximum context length
context window
too many tokens
input is too long
```

超限错误不可重试（`is_retryable` 返回 False），由 ReActLoop 转为 reactive compaction。新增错误码 `B2006 CONTEXT_OVERFLOW`（`ContextOverflowError`）与 `B2008 COMPACTION_FAILED`（`CompactionError`）。

## 事件与 API

```text
CompactionStarted(trigger)
ContextCompacted(trigger, tokens_before, tokens_after)
CompactionFailed(trigger, error: ElloError, disabled: bool)
```

裁剪的事件 `ContextPruned` 见[请求级工具输出裁剪](context-pruning.md#事件)。

- 事件属于运行内事件流，协议 schema 同步更新；`tokens_after` 为新视图的估算值。
- `agent.compact(instructions: str | None = None) -> ContextCompacted`：空闲时手动压缩，运行中调用抛 `RunBusyError`；不经过事件流，直接返回结果。

## 测试

离线（`FunctionModel`）：

- 阈值：各窗口大小下的公式、`max_context_tokens`、无 `context_window` 不自动触发、usage 加估算的计量；
- 切点：token 预算、只落在合法边界、一条用户消息后跟大量工具调用、向后找、全部压缩、无可压缩内容；
- 视图：摘要消息、当前轮原始请求的携带、系统指令仍在、第二次压缩只用最新 checkpoint；
- 摘要请求：前缀与上一次主请求一致（消息、设置、工具定义）、迭代时包含上一份摘要、工具调用被丢弃、文件清单合并与继承；
- 失败：摘要超限的头部丢弃重试、连续 3 次失败熔断与成功重置、reactive 只一次、reactive 后仍超限、取消不写 checkpoint；
- 持久化：checkpoint 写入 JSONL，resume 后视图一致；`Checkpoint.usage` 等于摘要响应的 usage 之和（丢弃重试时为两次之和），往返后相等；没有 `usage` 的旧 `compaction` 记录读取为零用量；
- 超限识别：Anthropic 与 OpenAI 的真实错误体样例；
- 图片：用户输入和工具结果中的图片各计 2,000 token；含图片的会话压缩时，摘要请求的视图中图片原样保留。

裁剪的测试见[请求级工具输出裁剪](context-pruning.md#测试要点)。

live：把 `max_context_tokens` 设得很小以强制触发，确认压缩后任务仍能完成。
