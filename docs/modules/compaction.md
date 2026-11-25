# Compaction

Compaction 在本地将较早的对话历史压缩为一份结构化摘要，之后的模型请求发送"摘要 + 近期原始消息"。原始消息从不删除或改写：内存历史与会话 JSONL 保留完整记录，compaction 仅追加一个 `Checkpoint`，改变 `ContextManager.build()` 生成的请求视图。Ello 始终执行本地摘要压缩，不依赖服务端 compaction 接口。

## 代码位置

| 位置 | 职责 |
| --- | --- |
| `ello_agent/context/manager.py` | 保存 `Checkpoint` 与裁剪水位 `pruned_before`，按视图规则组装模型请求 |
| `ello_agent/context/checkpoint.py` | `Checkpoint` 领域模型及视图渲染（前言 + 摘要 + `## Files` 清单） |
| `ello_agent/context/compaction.py` | `Compactor`、`CompactionPolicy`：阈值计算、切点选择、文件清单汇总、本地摘要请求与超限重试、写入 checkpoint |
| `ello_agent/context/pruning.py` | 请求级工具输出裁剪纯函数（见[请求级工具输出裁剪](context-pruning.md)） |
| `ello_agent/context/tokens.py` | 消息 token 估算（`estimate_tokens`、`IMAGE_TOKENS`） |
| `ello_agent/loop/react.py` | 每轮请求前调用 `compactor.maybe_compact()`；上下文超限时触发一次 `"reactive"` 压缩后重发 |
| `ello_agent/models/retry.py` | 上下文超限错误识别（`is_context_overflow`） |

## 配置

`config.toml` 的 `[context]` 段映射为 `CompactionPolicy`，经 `AgentRuntime.compaction` 注入：

```toml
[context]
compact_buffer_tokens = 20000    # 触发前保留的缓冲余量（>= 0）
keep_recent_tokens = 20000       # 压缩后保留的近期原文预算（>= 0）
max_context_tokens = -1          # 有效窗口上限；-1（UNLIMITED）表示使用模型的 context_window
prune_tool_output = true         # 是否启用第一级请求级工具输出裁剪
prune_keep_recent_tokens = 40000 # 裁剪保留的近期原文预算（>= 0）
prune_min_tokens = 20000         # 单次裁剪最小节省量（>= 0）
```

## 与请求级工具输出裁剪的关系

[请求级工具输出裁剪](context-pruning.md)是第一级缩减，compaction 是第二级。两者共用同一阈值，均在 `Compactor.maybe_compact()` 中判断：

1. 超过阈值且 `prune_tool_output = true` 时，先尝试前移裁剪水位；
2. 裁剪后 `used - saved <= threshold` 时直接返回，不发起摘要请求；
3. 仍超过阈值（或裁剪未触发）时，在同一轮继续执行 `compact("auto")`；
4. `"reactive"`（超限被动压缩）与 `"manual"`（手动压缩）不先裁剪，直接执行本地摘要；摘要请求基于当前视图（含已生效的裁剪水位），与上一次主请求前缀保持一致。

## 触发与计量

### 阈值公式

```text
effective_window = context_window                                    (max_context_tokens == -1)
                 = min(context_window, max_context_tokens)           (否则)
output_reserve   = min(max_output_tokens or 32_000, 32_000)          (MAX_OUTPUT_RESERVE = 32_000)
threshold        = effective_window - output_reserve - compact_buffer_tokens
```

- `context_window` 与 `max_output_tokens` 来自当前解析后的模型档案（`ResolvedModel`）；
- 模型档案未声明 `context_window` 时，`threshold` 为 `None`，不触发自动裁剪或自动压缩，但被动压缩（`reactive`）与手动压缩（`manual`）仍可使用。

### token 计量

`Compactor.used_tokens()` 计算当前视图的 token 占用：

- 在 `history[view_changed_at:]` 中查找最近一条带 `usage` 的 assistant 消息（`view_changed_at` 为最近一次 `checkpoint` 或 `prune` 时的历史长度）；
- 若存在，取 `usage.input_tokens + usage.output_tokens + estimate_tokens(history[last + 1:])`；
- 若尚未产生新响应，对 `await context.build()` 整体执行 `estimate_tokens`。

`estimate_tokens(messages)` 规则（`ello_agent/context/tokens.py`）：

- 统计消息 `content`（字符串或内容块中的 `text`）以及 `item` 中 `arguments`、`name`、`encrypted_content`、`summary` 的字符总长，按 `chars // 4` 估算；
- 每张 `input_image` 块固定计 `IMAGE_TOKENS = 2_000` token，不按 base64 字符数估算。

### 触发时机

| `trigger` | 时机 |
| --- | --- |
| `"auto"` | 每轮模型请求前 `used > threshold`（且裁剪后仍超阈值） |
| `"reactive"` | 模型请求抛出 `ContextOverflowError` 时，每次请求最多触发一次压缩后重发 |
| `"manual"` | 空闲时调用 `agent.compact(instructions)` / `session.compact(instructions)` |

## 切点选择

切点 `cut` 是历史索引：`history[:cut]` 由摘要代替，`history[cut:]` 保留原文。由 `choose_cut(history, first_kept, keep_recent_tokens)` 与 `is_cut_point(history, index)` 决定：

1. 从历史末尾向前逐条累加 `estimate_tokens`，直至达到 `keep_recent_tokens`（或到达 `first_kept`），得到候选索引 `candidate`；
2. **合法切点 `is_cut_point(history, index)`**：
   - `index >= len(history)` 为非法（不清空整个历史，保留最后一条消息或响应组）；
   - `history[index].role == "user"` 为合法；
   - 否则，仅当 `history[index].role == "assistant"`、具有非空 `meta.response_id`、是该 `response_id` 响应组的首条项（`index == 0 or history[index - 1].meta.response_id != rid`），且 `history[:index]` 中没有任何未配对的 `function_call` 时为合法；
   - `function_call_output`（tool 消息）与同响应组中间项永不作为切点，确保工具调用、结果与加密推理项不被拆开。
3. 在 `(first_kept, len(history))` 范围内的全部合法切点中，优先选 `<= candidate` 的最后一个；没有则选 `> candidate` 的第一个；完全没有合法切点时返回 `None`，本次压缩抛出 `CompactionError("Nothing to compact")`。

## 本地摘要请求

### 缓存友好设计

摘要请求通过 `ReActLoop._send_hidden` 复用主模型与当前请求参数（`visible=False`，不向用户流出增量文本）：

- 与上一次主请求使用相同的模型、系统指令（`instructions`）、工具定义（`tools`）、推理参数和当前视图，仅在末尾追加一条携带 `SUMMARY_INSTRUCTION` 的 user 消息，最大限度命中上游 prompt cache；
- 请求中保留 `tools` 定义以维持前缀一致，指令明确要求不调用工具；若模型仍返回工具调用，仅提取文本内容（文本为空则抛 `CompactionError("Model returned an empty summary")`）；
- 摘要请求遵循内核 `RetryPolicy`；若用户传入 `instructions`，在 `SUMMARY_INSTRUCTION` 末尾追加 `\n\nAdditional focus from the user: {instructions}`；
- 若视图开头已包含上一次摘要，指令要求在旧摘要基础上增量保留、补充与更正，避免多轮压缩后丢失原始目标与用户约束；
- 摘要请求直接发送当前视图（不额外剥离视图中的图片），其用量记录在 `Checkpoint.usage` 中，不计入 `max_turns`。

### 摘要模板（`SUMMARY_INSTRUCTION`）

要求模型按用户所用语言输出，不包含工具调用，固定使用以下章节（目标不超过 2,000 词）：

- `## Goal`
- `## User Requirements`
- `## Progress`（`### Done` / `### In Progress` / `### Blocked`）
- `## Key Decisions`
- `## Errors and Fixes`
- `## Next Steps`
- `## Critical Context`

### 文件清单（`## Files`）

由 `Compactor._files()` 从被压缩区间 `history[first_kept:cut]` 的工具调用自动汇总，并继承上一个 `Checkpoint` 的清单：

- `read` 工具的 `file_path` 计入 `read_files`；
- `write`、`edit` 工具的 `file_path` 计入 `modified_files`；
- 已出现在 `modified_files` 的路径从 `read_files` 中去重；
- 路径位于 `cwd` 下时格式化为相对路径，否则保留规范化绝对路径；
- 渲染视图时由 `Checkpoint.render()` 自动拼接在摘要之后的 `## Files` 节中，不依赖模型自行罗列。

## Checkpoint

```python
@dataclass(frozen=True)
class Checkpoint:
    summary: str                                          # 模型摘要（不含 ## Files）
    first_kept: int                                       # 保留原文的起始历史索引
    read_files: tuple[str, ...]
    modified_files: tuple[str, ...]
    tokens_before: int
    usage: UsageTotals = field(default_factory=UsageTotals)  # 生成该 checkpoint 的摘要请求用量
```

- `ContextManager.checkpoint(cp)` 先写入 `MessageLog.append_compaction(cp)`（对应会话 JSONL 的 `compaction` 记录），再更新内存中的最新 checkpoint 与 `view_changed_at = len(history)`；
- `Session.resume` 读取最后一条 `compaction` 记录重建 `ContextManager`；只有最新的 `Checkpoint` 影响视图；
- 失败的压缩不写 `Checkpoint`。

## 压缩后的请求视图

有 `Checkpoint` 时，`ContextManager.build()` 组装的视图顺序为：

```text
[system 消息]                              # MessageSource 每次重新生成（定义提示、项目指令、环境信息、Skill、记忆等）
user 消息：SUMMARY_PREAMBLE + summary + ## Files
history[first_kept:]                       # 索引 < pruned_before 的工具结果应用 prune_message
[其他 MessageSource 非 system 贡献]
```

当当前模型 `image_input = False` 时，视图经过 `omit_images` 将 `user` 与 `tool` 消息中的 `input_image` 替换为占位文本。

## 失败处理与上下文超限识别

| 场景 | 行为 |
| --- | --- |
| 摘要请求触发 `ContextOverflowError` | 调用 `_omit_more` 按合法切点从 `first_kept` 之后丢弃约 `max(excess, total // 4)` token 的较旧消息，最多重试 `MAX_SUMMARY_OVERFLOW_RETRIES = 3` 次（共最多 4 次请求）；仍超限则抛 `ContextOverflowError` |
| 摘要请求其他瞬时错误 | 走内核 `RetryPolicy` 重试；预算耗尽后压缩失败 |
| 无可压缩内容或模型返回空摘要 | 抛出 `CompactionError`（`B2008`） |
| `"auto"` 失败 | 发出 `CompactionFailed(trigger="auto", error=..., disabled=...)`，主模型请求继续尝试；连续失败 `MAX_AUTO_FAILURES = 3` 次后熔断自动裁剪与自动压缩（`disabled = True`），任一次压缩成功即重置计数 |
| `"reactive"` 失败或重发后仍超限 | 运行以 `ContextOverflowError`（`B2006`）结束 |
| `"manual"` 失败 | `compact()` 抛出对应 `ElloError`；运行中调用抛 `RunBusyError`（`B2002`） |
| 取消 | `CancelledError` 原样传播，不写 `Checkpoint` |

**上下文超限识别**（`ello_agent/models/retry.py` 的 `is_context_overflow`）：遍历异常链，当异常状态码为 `400` 或 `413` 且 `body` 或异常文本（忽略大小写）包含以下任一模式时判定为超限：

```text
prompt is too long
context_length_exceeded
maximum context length
context window
too many tokens
input is too long
```

超限错误不可重试（`is_retryable` 返回 `False`），由 `ReActLoop._request_model` 捕获并转为一次 `"reactive"` 压缩。

## 事件

```text
CompactionStarted(trigger: Literal["auto", "reactive", "manual"])
ContextCompacted(trigger, tokens_before: int, tokens_after: int)
CompactionFailed(trigger, error: ElloError, disabled: bool)
```

`tokens_after` 是新视图的 `estimate_tokens` 估算值。手动压缩的事件经 `EventSink`（如 `SessionObserver`）发出，`run_id` 为空字符串。
