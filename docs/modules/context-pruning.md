# 请求级工具输出裁剪

请求级工具输出裁剪在模型请求视图中将较早的大工具输出替换为确定性的截断版本。裁剪只作用于 `ContextManager.build()` 生成的请求视图：内存历史与会话 JSONL 中的 `item` 记录原样保留，回放与审计看到的始终是完整工具输出。

裁剪是 [Compaction](compaction.md) 之前的第一级上下文缩减：上下文超过阈值时先尝试裁剪旧工具结果；若裁剪后已回到阈值以下，则不触发摘要压缩，保留全部对话原文。

## 职责与边界

| 负责 | 不负责 |
| --- | --- |
| 裁剪水位 `pruned_before` 的计算、单调推进与持久化 | 工具单次执行时的输出截断（见[工具通用约定](../tools/README.md#输出)） |
| 单个工具结果的纯函数裁剪规则（`prunable`、`prune_message`） | 用户消息、assistant 响应、推理项与系统指令 |
| `ContextPruned` 运行事件 | 摘要、切点与 checkpoint（属于 [Compaction](compaction.md)） |

依赖：`ContextManager`（维护 `pruned_before` 并构建视图）、`MessageLog`（写入 `prune` 记录）、`CompactionPolicy`（配置参数）、`Compactor`（触发调度）。

## 稳定前缀不变量

为保护上游模型的 prompt cache 前缀命中率，裁剪遵守三条不变量：

1. **单调水位**：视图仅对历史索引 `< pruned_before` 的工具结果执行裁剪；水位只前移不后退，两次前移之间已裁剪消息的字节序列完全不变；
2. **纯函数截断**：`prune_message(message)` 的结果仅取决于该消息原始内容，与请求时刻、当前模型和水位位置无关，resume 后重建视图逐字节一致；
3. **按最小节省量前移**：仅当一次前移预计能省下至少 `prune_min_tokens` 时才推进水位，避免每轮微小前移导致缓存频繁失效。

## 配置

属于 `<ELLO_HOME>/config.toml` 的 `[context]` 段（`CompactionPolicy`）：

```toml
[context]
prune_tool_output = true          # 是否启用请求级工具输出裁剪
prune_keep_recent_tokens = 40000  # 视图末尾至少保留这么多估算 token 不被裁剪（>= 0）
prune_min_tokens = 20000          # 单次前移至少省下这么多估算 token 才执行裁剪（>= 0）
```

| 字段 | 类型 | 默认值 | 消费方 |
| --- | --- | --- | --- |
| `prune_tool_output` | `bool` | `true` | `Compactor.maybe_compact` |
| `prune_keep_recent_tokens` | `int >= 0` | `40_000` | `choose_prune_mark` |
| `prune_min_tokens` | `int >= 0` | `20_000` | `Compactor._prune` |

`prune_keep_recent_tokens`（40k）大于 compaction 的 `keep_recent_tokens`（20k），保证近期正在使用的工具输出保持完整。

## 截断规则（`ello_agent/context/pruning.py`）

常量定义：

- `PRUNE_RESULT_CHARS = 2_000`
- `PRUNE_HEAD_CHARS = 1_000`
- `PRUNED_IMAGE = "[Earlier image pruned. Read the file again if you need to see it.]"`

规则：

- **`prunable(message)`**：仅当 `message.role == "tool"`、`message.outcome == "success"` 且包含 `input_image` 块或 `len(message.text) > PRUNE_RESULT_CHARS`（2,000）时返回 `True`。失败结果（`outcome="failed"`）、重试提示（`outcome="retry"`）及无图且文本不超过 2,000 字符的工具结果均不裁剪；
- **`prune_message(message)`**：
  - `prunable(message)` 为 `False` 时原样返回；
  - 文本超过 2,000 字符时保留前 1,000 字符，后接提示行：
    ```text
    [Earlier tool output pruned: showing the first 1,000 of {n:,} characters. Run the tool again if you need the rest.]
    ```
  - 当 `message.content` 为字符串时，通过 `message.with_content(pruned)` 返回替换后的 `Message`；
  - 当 `message.content` 为内容块列表时，返回截断后的文本块及对应数量的 `PRUNED_IMAGE` 文本块替代原 `input_image` 块；
  - `call_id`、`outcome`、`meta` 均保持不变，不破坏工具调用配对。

## 水位选择与节省量计算

- **`choose_prune_mark(history, *, start, keep_recent_tokens) -> int`**：从 `len(history)` 向前逐条累加 `estimate_tokens`，累计值达到 `keep_recent_tokens` 时的索引即为候选水位；若扫到 `start`（最新 checkpoint 的 `first_kept`，无 checkpoint 时为 `0`）仍未达到，则返回 `start`；
- **`prune_savings(history, *, start, old, new) -> int`**：计算 `history[max(start, old):new]` 裁剪前后的 `estimate_tokens` 差值；
- **`newly_pruned(history, *, start, old, new) -> int`**：统计同一区间内 `prunable` 为 `True` 的工具结果数量。

## 触发流程与与 Compaction 的协作

裁剪与 compaction 共用同一阈值（见 [Compaction 阈值](compaction.md#阈值公式)），在每轮模型请求前经 `Compactor.maybe_compact()` 执行：

```text
if disabled or threshold is None: return
used = await used_tokens()
if used <= threshold: return
if policy.prune_tool_output:
    mark  = choose_prune_mark(history, start=start, keep_recent_tokens=policy.prune_keep_recent_tokens)
    saved = prune_savings(history, start=start, old=pruned_before, new=mark) if mark > pruned_before else 0
    if saved > 0 and saved >= policy.prune_min_tokens:
        context.prune(mark)
        emit(ContextPruned(tokens_before=used, tokens_after=used - saved, pruned=newly_pruned(...)))
        if used - saved <= threshold:
            return
await compact("auto")
```

- **先裁剪后压缩**：裁剪足够把估算 token 降到阈值以下时，直接返回，不发摘要请求；
- **熔断联动**：当自动 compaction 连续失败达到 3 次（`disabled = True`）时，自动裁剪也同步停止；
- **reactive 与 manual**：不先裁剪，直接基于当前视图（含已生效的 `pruned_before`）执行摘要压缩；
- **Compaction 之后**：原有 `pruned_before` 保持不变，位于新 `first_kept` 之前的部分自然退出视图；
- **计量基线刷新**：`ContextManager.prune()` 将 `view_changed_at` 更新为当前 `len(history)`，在下一轮收到新的模型响应 usage 之前，`used_tokens()` 对新视图重新估算。

## 持久化与事件

- `ContextManager.prune(before)` 校验 `pruned_before < before <= len(history)`（否则抛 `ValueError`），先调用 `MessageLog.append_prune(before)`（写入会话 JSONL 的 `{"kind": "prune", "data": {"before": n}}` 记录），成功后再更新内存水位与 `view_changed_at`；写入失败时内存水位不变；
- `Session.resume` 读取最后一条 `PruneRecord` 的 `before` 传给 `create_agent(..., pruned_before=...)`（无记录时为 `0`）；
- 事件：`ContextPruned(tokens_before: int, tokens_after: int, pruned: int)`，其中 `tokens_after` 为估算值，`pruned` 为本次新裁剪的工具结果数。

## 文件布局

```text
ello_agent/context/
├── pruning.py      # prunable、prune_message、choose_prune_mark、prune_savings、newly_pruned 与常量
├── manager.py      # ContextManager.pruned_before、prune()、view_changed_at、_view()
├── compaction.py   # CompactionPolicy 裁剪配置项与 Compactor._prune()
├── log.py          # MessageLog.append_prune()
└── tokens.py       # estimate_tokens()
```
