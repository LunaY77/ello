# 请求级工具输出裁剪

状态：A2 设计，待实现。

请求级工具输出裁剪把较早的大工具结果在模型请求视图中替换为截断版本。它只改变 `ContextManager.build()` 生成的视图：内存历史和会话记录中的 `ToolReturnPart` 保持原样，回放、export、fork 看到的都是完整输出。

裁剪是 [Compaction](compaction.md) 之前的第一级缩减：上下文超过阈值时先尝试裁剪；裁剪足以回到阈值以下时不发起摘要请求，历史中的对话原文全部保留，只有旧的工具输出变短。

## 职责与边界

| 拥有 | 不负责 |
| --- | --- |
| 裁剪水位 `pruned_before` 的选择、推进和持久化 | 工具自身的输出截断（每个工具在 `to_content` 中完成，见[工具通用约定](../tools/README.md#输出)） |
| 单个工具结果的截断规则（纯函数） | 用户输入、模型响应、thinking、系统指令 |
| `ContextPruned` 事件 | 摘要、切点和 checkpoint（Compaction） |

依赖：`ContextManager`（保存水位、生成视图）、`MessageLog`（持久化水位）、`CompactionPolicy`（配置）、`Compactor`（触发时机）。

## 稳定边界

prompt cache 按请求前缀匹配：某条消息的字节一旦变化，它之后的缓存全部失效。裁剪因此遵守三条不变量：

1. **单调水位**。视图只裁剪历史索引小于 `pruned_before` 的消息中的工具结果。水位只前移，不后退；两次前移之间，视图中每条消息的字节完全相同。
2. **纯函数截断**。某个 `ToolReturnPart` 被裁剪后的内容只取决于它原始的 `content`，与请求时刻、当前模型、水位位置无关。因此同一条消息在之后的每次请求中字节都相同，resume 之后也相同。
3. **按量前移**。水位只在一次能省下至少 `prune_min_tokens` 时前移，每次缓存失效都换来足够的节省；不按轮次滑动，避免每轮都让缓存失效。

这里参考 Anthropic 服务端 context editing（Claude Code `apiMicrocompact.ts` 的 `clear_tool_uses`：`trigger` 输入阈值、`keep` 近期保留、`clear_at_least` 最小清理量），而不采用 Claude Code 客户端 microcompact 的"保留最近 N 个结果"：后者在每次新增工具结果时都会移动边界。

## 配置

`[context]` 段新增三个字段，映射到 `CompactionPolicy`（[配置](config.md)）：

```toml
[context]
prune_tool_output = true          # 是否启用请求级工具输出裁剪
prune_keep_recent_tokens = 40000  # 视图末尾这么多 token 内的工具结果不裁剪
prune_min_tokens = 20000          # 一次裁剪至少省下这么多 token 才前移水位
```

| 字段 | 类型 | 缺省 | 消费方 |
| --- | --- | --- | --- |
| `prune_tool_output` | `bool` | `true` | `Compactor.maybe_compact` |
| `prune_keep_recent_tokens` | `int ≥ 0` | `40_000` | `choose_prune_mark` |
| `prune_min_tokens` | `int ≥ 0` | `20_000` | `Compactor.maybe_compact` |

`prune_keep_recent_tokens` 大于 compaction 的 `keep_recent_tokens`（20k）：模型最近在用的工具输出始终完整，compaction 之后的近期原文也不会立即被裁剪。三个字段属于 `[context]`，因此项目级 `.ello/config.toml` 可以覆盖（T1 决策 Q1）。

## 截断规则

`prune_part(part: ToolReturnPart) -> ToolReturnPart`，纯函数：

- 不裁剪：`outcome != "success"`（失败结果本身很短，且含错误码）；`RetryPromptPart`；模型文本不超过 `PRUNE_RESULT_CHARS = 2_000` 个字符且不含图片的结果。
- 文本：模型文本（`ToolReturnPart.model_response_str()`）保留前 `PRUNE_HEAD_CHARS = 1_000` 个字符，后接一行：

  ```text
  [Earlier tool output pruned: showing the first 1,000 of {n} characters. Run the tool again if you need the rest.]
  ```

  `{n}` 是原始模型文本的字符数，千分位逗号分隔。
- 图片：结果中的每个 `BinaryContent`/`ImageUrl` 替换为 `[Earlier image pruned. Read the file again if you need to see it.]`。
- 产出 `dataclasses.replace(part, content=...)`：`tool_name`、`tool_call_id`、`timestamp`、`outcome` 不变，工具调用与结果的配对不受影响。含图片时 `content` 是文本列表，只含文本时是单个字符串。

保留开头而不是整段清空：`read` 结果的开头是带行号的文件头，`bash` 结果的开头通常是命令的第一段输出，模型据此知道当时做过什么，决定是否重新执行。

## 选择水位

`choose_prune_mark(history, *, start, keep_recent_tokens) -> int`：从历史末尾向前累计消息的估算 token（与 compaction 同一个 `estimate_tokens`），累计值达到 `keep_recent_tokens` 时的索引即候选水位；累计到 `start`（当前 checkpoint 的 `first_kept`）仍未达到时返回 `start`。水位不需要落在切点上，裁剪不改变消息结构。

`prune_savings(history, *, start, old, new) -> int`：`history[max(start, old):new]` 中每个会被 `prune_part` 改变的结果，原始估算 token 减去裁剪后估算 token 之和。水位之前、`first_kept` 之前的消息不在视图中，不计入。

## 触发与和 Compaction 的先后

裁剪与 compaction 共用一个阈值（[Compaction 阈值](compaction.md#阈值)），都在 `Compactor.maybe_compact` 中、每次模型请求之前判断：

```text
used = used_tokens()
if disabled or threshold is None or used <= threshold: return
if policy.prune_tool_output:
    start = checkpoint.first_kept if checkpoint else 0
    mark  = choose_prune_mark(history, start=start, keep_recent_tokens=policy.prune_keep_recent_tokens)
    saved = prune_savings(history, start=start, old=context.pruned_before, new=mark)
    if mark > context.pruned_before and saved > 0 and saved >= policy.prune_min_tokens:
        context.prune(mark)                       # 写会话记录，水位前移
        emit(ContextPruned(tokens_before=used, tokens_after=used - saved, pruned=n))
        if used - saved <= threshold: return      # 裁剪已足够，不压缩
compact("auto")                                   # 其余情况照旧
```

- **先裁剪后压缩**：裁剪只丢失可重新获取的工具输出，compaction 丢失对话原文。只有裁剪不够时才压缩。
- **共用阈值**：不另设触发线。缓存只在确实需要缩减时才失效一次；1M 窗口下会话在远低于窗口时保持前缀完全稳定。
- **滞回**：两次裁剪之间至少有 `prune_min_tokens` 的新工具输出老化到保留区之外，不会每轮都前移。
- **disabled**：compaction 连续失败被熔断后（`disabled=True`），裁剪同样停止，因为它们在同一个入口。
- **reactive 与 manual**：不先裁剪，直接压缩。reactive 发生时估算已经失准，手动压缩是用户的显式要求。摘要请求使用当前视图（含裁剪），与上一次主请求前缀一致，仍然命中缓存（ADR-0021）。
- **Compaction 之后**：水位保留。低于新 checkpoint `first_kept` 的部分不在视图中，自然失效；之后的裁剪从 `max(first_kept, pruned_before)` 继续。

### 计量

`ContextManager.view_changed_at` 替代 `compacted_at`：最近一次 `checkpoint` 或 `prune` 改变视图时的历史长度。`used_tokens` 只使用这个位置之后的 `ModelResponse.usage` 作为基线；之后还没有新响应时，整个视图按估算计算。裁剪后第一次请求的 usage 因此反映裁剪后的视图。

## 持久化

水位写入会话记录，resume 后视图逐字节一致，裁剪之后的请求仍可命中缓存：

- `MessageLog` 新增 `append_prune(before: int) -> None`，契约与 `append_compaction` 相同：按序接收一条记录，失败直接抛出；持久化时机由之后的 `sync` 保证（见 [Session](session.md#messagelog-端口)）；
- `ContextManager.prune(before)` 先写日志再更新内存，`before` 必须大于当前水位且不超过历史长度，否则抛 `ValueError`（调用方只有 `Compactor`，属于不变量）；
- `SessionWriter` 把它写成会话记录 `prune`，data 为 `{"before": n}`（见 [Session](session.md#记录格式)）；resume 取最后一条 `prune` 记录，以 `create_agent(..., pruned_before=n)` 传入；
- 没有 `log` 的 Agent 只在内存中保存水位。

## 事件

```text
ContextPruned(tokens_before: int, tokens_after: int, pruned: int)
```

`pruned` 是本次新裁剪的工具结果个数，`tokens_after` 为估算值。它是运行内事件，发给 stream 消费者和 event sink；CLI 人类可读输出打印一行 `pruned {pruned} old tool results ({before} → {after} tokens)`；`exec --json` 与协议 schema 增加 `context_pruned` payload（字段同上），协议全量定义属于 T4。

## 行为规则

| 情况 | 行为 |
| --- | --- |
| 正常 | 超过阈值、可省下 ≥ `prune_min_tokens`：裁剪一次，够用则不压缩 |
| 节省不足 | 不裁剪，不写记录，照常进入 compaction 判断 |
| 保留区覆盖全部视图 | `choose_prune_mark` 返回 `start`，节省为 0，不裁剪 |
| `prune_tool_output = false` | 行为与 A2 之前完全相同 |
| 模型档案没有 `context_window` | 没有阈值，不自动裁剪，也不自动压缩 |
| 结果已被工具截断过 | 仍按原文长度判断，规则相同 |
| 后台任务完成通知 | 是 `UserPromptPart`，不裁剪 |
| 日志写入失败 | 异常抛出，运行以 `InternalError` 结束，内存水位不变 |
| 取消 | `prune` 是同步调用，要么完成（记录已写入）要么没有开始，不存在中间状态 |
| 并发 | 只在活动运行的 producer task 内调用；同一 Agent 同一时刻最多一个活动运行 |
| resume | 恢复最后一条 `prune` 记录；没有时水位为 0 |

## 文件布局

| 位置 | 改动 |
| --- | --- |
| `agent/context/pruning.py`（新增） | `prune_part`、`choose_prune_mark`、`prune_savings`、截断常量与文案 |
| `agent/context/manager.py` | `pruned_before` 构造参数与属性、`prune(before)`、`view_changed_at`（替代 `compacted_at`）；`_view` 对水位之前的消息应用 `prune_part` |
| `agent/context/compaction.py` | `CompactionPolicy` 三个新字段；`maybe_compact` 先裁剪；`used_tokens` 使用 `view_changed_at` |
| `agent/context/log.py` | `MessageLog.append_prune` |
| `agent/events.py` | `ContextPruned` |
| `agent/api/agent.py` | `create_agent(..., pruned_before=0)` |
| `session/records.py`、`session/jsonl_store.py`、`session/session.py` | `PruneRecord`/`PruneData`、`JsonlSessionStore` 的 writer 实现 `append_prune`、resume 传入 `pruned_before` |
| `protocol/models.py`、`protocol/codec.py`、`cli/render.py` | `context_pruned` payload 与 CLI 输出；运行 `make schema` |

## 测试要点

离线（`FunctionModel`）：

- 正常：超过阈值时裁剪、未压缩；`ContextPruned` 字段正确；历史中的 `ToolReturnPart` 未改变；
- 稳定性：裁剪之后连续两次 `build()`，以及再追加若干轮之后的 `build()`，水位之前每条消息用 `ModelMessagesTypeAdapter.dump_json` 序列化后逐字节相同；
- resume：写入 `prune` 记录，恢复后 `build()` 与恢复前逐字节相同；
- 边界：节省不足不裁剪；保留区覆盖全部；`prune_tool_output=false`；失败结果和小结果不裁剪；含图片的结果只替换图片；已有 checkpoint 时从 `first_kept` 开始计算；
- 先后：裁剪够用时不发摘要请求；裁剪不够时同一次 `maybe_compact` 中接着压缩；compaction 熔断后不再裁剪；
- 下游失败：`append_prune` 抛出时运行以 `InternalError` 结束，内存水位不变；
- 取消：在裁剪后、模型请求前取消，会话记录中有 `prune` 记录，resume 后视图一致。

`make test-live`：

- 把 `max_context_tokens` 设小、`prune_min_tokens` 设小，让模型逐个读取多个大文件后回答最早文件中的一个事实（需要时模型会重读）。断言：出现 `ContextPruned`、没有 `ContextCompacted`、运行完成且答案正确、裁剪之后至少一次模型响应的 `usage.cache_read_tokens > 0`。

## 不做

- **按时间清理**（Claude Code time-based microcompact）：只在缓存已过期时有意义，要引入墙钟依赖，而 1M 窗口下共用阈值已足够。
- **服务端 context editing 或 `cache_edits`**：只有 Anthropic 官方 API 支持，当前端点和 OpenAI 协议都用不上。
- **按工具名白名单**：截断规则对所有工具结果一致，不依赖工具名，自定义工具不需要额外声明。
- **裁剪模型响应或 thinking**：删改 assistant 内容会破坏 thinking 签名和工具调用配对的前提。
- **把完整输出写到外部文件再引用**：历史中已有完整输出，模型需要时重新运行工具即可。
