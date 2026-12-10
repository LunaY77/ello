# 会话存储、上下文管理与持久化记忆

> **Agent 速查卡**
> - **源码入口**：`python/packages/ello-agent/src/ello_agent/session/`、`context/`、`memory/`；服务端协同位于 `python/packages/ello/src/ello/services/sessions/`、`services/memory/`
> - **核心职责**：以 Append-Only JSONL v4 DAG 持久化会话历史并支撑非破坏性 Fork/Rewind/Restore；在不改写原始历史的前提下做请求级裁剪与摘要压缩；以 Topic Markdown 文件维护跨会话持久化记忆与可撤回整理。
> - **不可违反的边界**：已提交的 JSONL 历史字节永不删改；原始上下文历史与模型请求视图严格分离；`MemoryStore` 中 topic 文件是唯一事实源（`MEMORY.md` 仅为派生只读索引），自动整理（`memTidy`）必须跳过 `maintenance: manual` 条目。
> - **相关文档**：[Agent 执行循环与并发调度](./agent-loop.md) · [执行环境、Skills 与模型重试](./runtime-and-extensions.md) · [15 个内置工具参考](./builtin-tools.md)
> - **验证命令**：`cd python && uv run pytest tests/unit/session tests/unit/agent/test_compaction.py tests/unit/agent/test_pruning.py tests/unit/agent/memory -q`

---

## 1. JSONL v4 DAG 会话存储

`DagJsonlSessionStore`（`ello_agent/session/dag_store.py`）将每个会话持久化为单个 `<root>/<session_id>.v4.jsonl` 文件，严格遵守追加写（Append-Only）语义。

### 1.1 记录模型与索引设计

每条记录由公共信封（`v=4`、`node_id`、`parent_node_id`、`seq`、`created_at` 及可选 `run_id`、`reply_to_node_id`、`git_checkpoint_ref`、`has_file_changes`、`input_id`、`source_kind`、`source_connector_id`）和判别联合载荷组成，共 10 种 `kind`：

| `kind` | 类型 | 作用 |
| :--- | :--- | :--- |
| `session.created` | 控制记录（`seq=0`） | 不可变头记录：会话 ID、创建时间、`cwd`、`agent`、`model`、`parent_session_id`、`forked_from_node_id` |
| `item` | 内容节点 | 单条消息载荷（`ItemDataV4`），助手记录可携带 `source_citations[]` |
| `run.started` / `run.ended` | 运行边界 | 标记单次运行起止、终态（`completed`/`failed`/`cancelled`/`interrupted`）与用量 |
| `compaction` | 水位记录 | `CheckpointV4`，以不可变 `first_kept_node_id` 锚定压缩切点 |
| `prune` | 水位记录 | `PruneDataV4`，以不可变 `before_node_id`（及 `inclusive`）锚定工具输出裁剪水位 |
| `session.updated` | 参数快照 | 全量记录会话级 `model`、`model_settings`（`reasoning_effort`/`fast`）与 `title` |
| `rewind.applied` | 控制记录 | 记录非破坏性回退：`rewind_id`、`before_node_id`、`prev_head_node_id`、`new_head_node_id`、`prefill_text`、可选 Git checkpoint |
| `rewind.restored` | 控制记录 | 记录原子恢复：将 `active_head_node_id` 切回 `restored_head_node_id` |
| `system.notice` | 通知节点 | 时间线轻量系统通知（如记忆整理回执、外部热重载通知） |

性能与可靠性机制：
- **O(k) 尾部读取与有界 LRU 索引**：`SessionDagIndex` 在内存中维护每个节点的拓扑与 `(byte_offset, byte_length)`，`DagJsonlSessionStore` 缓存最多 `256` 个会话索引。`read_tail()` / `read_nodes()` 直接调用 `os.pread` 精准读取目标字节，绝不整文件反序列化。
- **排他文件锁与崩溃恢复**：`open()` 通过 `fcntl` 排他锁防止多写入者冲突（冲突抛 `SessionLockedError`）；遇到进程崩溃残留的尾部半行字节时，`open()` 或 `recover_tail(truncate_partial=True)` 仅截断最后未完整写入的半行并 `fsync`。
- **中断修补（`interruption_repairs`）**：`Session.resume()` 重建历史时，若发现未配对的 `function_call` 自动补一条 `outcome="failed"` 的 `tool` 消息（工具绝不自动重跑），有 `run.started` 无 `run.ended` 的运行自动补为 `status="interrupted"`。

#### 真实 `.v4.jsonl` 多行记录样例

```jsonl
{"v":4,"node_id":"nd_01jf0001","parent_node_id":null,"seq":0,"created_at":"2026-12-10T10:00:00Z","kind":"session.created","data":{"v":4,"id":"ses_01jf0001","created_at":"2026-12-10T10:00:00Z","cwd":"/repo","agent":"ello","model":"primary"}}
{"v":4,"node_id":"nd_01jf0002","parent_node_id":"nd_01jf0001","seq":1,"created_at":"2026-12-10T10:00:02Z","run_id":"run_01jf0001","kind":"item","data":{"item":{"type":"message","role":"user","content":"帮我排查 test_lock.py 失败"},"meta":{"run_id":"run_01jf0001"}}}
{"v":4,"node_id":"nd_01jf0003","parent_node_id":"nd_01jf0002","seq":2,"created_at":"2026-12-10T10:05:00Z","kind":"compaction","data":{"summary":"## Goal\n排查 test_lock.py 失败...","first_kept_node_id":"nd_01jf0002","read_files":["python/tests/unit/test_lock.py"],"modified_files":[],"tokens_before":162400,"usage":{"input_tokens":162400,"output_tokens":620,"requests":1}}}
{"v":4,"node_id":"nd_01jf0004","parent_node_id":"nd_01jf0003","seq":3,"created_at":"2026-12-10T10:06:10Z","kind":"rewind.applied","data":{"rewind_id":"rwd_01jf0001","before_node_id":"nd_01jf0002","prev_head_node_id":"nd_01jf0003","new_head_node_id":"nd_01jf0001","discarded_count":2,"prefill_text":"帮我排查 test_lock.py 失败","revert_files":false}}
```

### 1.2 Fork、`btw` 双出口与 Rewind / Restore

所有分支与回退均通过调整 `parent_node_id` 与 `active_head_node_id` 实现，绝不抹除原分支历史：

```mermaid
flowchart LR
    H["seq 0: session.created"] --> N1["N1: user 提问"]
    N1 --> N2["N2: assistant + tool 链"]
    N2 --> N3["N3: user 追加需求"]
    N3 --> N4["N4: assistant 回复 (prev_head)"]

    N2 -. "Rewind(before=N3) 写 rewind.applied" .-> RW["active_head 指向 N2"]
    RW --> N5["N5: 编辑重发的新分支"]
    N4 -. "Restore(rewind_id) 写 rewind.restored" .-> RS["active_head 原子恢复至 N4"]

    N2 ==>|"Fork(mode=btw) 新建旁路会话 + 重映射 node_id"| BTW["btw 临时旁路会话 (N1' -> N2' -> 探索轮次)"]
    BTW -->|"出口 1: promote_session()"| PROM["独立主列表会话 (100% 无损转正)"]
    BTW -->|"出口 2: 结构化结论回并"| MERGE["尾部追加至主会话 (保主会话 KV Cache)"]
```

- **非破坏性 Rewind**：`DagJsonlSessionStore.rewind()` 与服务端 `SessionRewindService.rewind_session()` 协同，在会话锁内校验目标节点处于活跃链且无活动运行；若 `revert_files=True`，先通过 `GitCheckpointPort` 记录 `pre_rewind_git_ref` 并还原工作区文件；随后追加 `rewind.applied` 并将 `active_head_node_id` 移至目标节点之前，同时提取 `prefill_text` 与附件回填前端 Composer。
- **服务端原子 Restore**：写入 `rewind.restored`，将 `active_head_node_id` 无损切回 `prev_head_node_id`（若回退时改过文件，一并恢复 `pre_rewind_git_ref`）。
- **非破坏性 Fork 与 `btw` 双出口**：`DagJsonlSessionStore.fork()` 仅拷贝 `[root -> fork_point]` 链，为新会话重新生成全局唯一 `node_id` 并重映射 `CheckpointV4.first_kept_node_id` 与 `PruneDataV4.before_node_id`。服务端 `SessionHandoverService` 在此基础上提供 `btw`（临时旁路）、`handoff`（跨 Harness 交接，剥离私有推理加密块）、`branch` / `edit_fork` 模式；其中 `btw` 旁路拥有「无损转正为独立会话（`promote_session`）」和「编译结构化结论尾部回并主会话（不破坏主会话 KV Cache 前缀）」双出口。

---

## 2. 上下文构建、两阶段裁剪与摘要压缩

`ContextManager`（`ello_agent/context/manager.py`）维护三份独立状态：**只增不改的 `history`**、**最新 `Checkpoint`** 与**单调前移的 `pruned_before` 水位**。每次调用 `build()` 时动态组装模型请求：`[合并后的系统指令, 历史视图, MessageSource 附加消息]`。

### 2.1 触发阈值与两阶段瘦身流程

自动压缩阈值由 `CompactionPolicy.threshold()` 计算：
```text
window    = min(model.context_window, max_context_tokens)   # max_context_tokens 为 None/-1 时取模型窗口
reserve   = min(max_output_tokens or 32_000, 32_000)
threshold = window - reserve - compact_buffer_tokens        # compact_buffer_tokens 默认 20_000
```

当模型未声明 `context_window` 时 `threshold` 为 `None`，不触发自动裁剪与压缩。`Compactor.used_tokens()` 以最近一次有效模型响应报告的 `input_tokens + output_tokens` 为基准，加上其后新增消息的估算 token（若期间发生过裁剪或压缩则重新估算完整请求视图）。

```mermaid
flowchart TD
    Start["每轮模型请求前: maybe_compact()"] --> CheckDis{"自动压缩已熔断\n或 threshold 为 None?"}
    CheckDis -- "是" --> Skip["跳过，直接构建请求视图"]
    CheckDis -- "否" --> CheckTok{"used_tokens > threshold?"}
    CheckTok -- "否" --> Skip
    CheckTok -- "是" --> CheckPrune{"prune_tool_output = True?"}

    CheckPrune -- "是" --> CalcMark["计算候选水位: 保留末尾\nprune_keep_recent_tokens (40k)"]
    CalcMark --> CheckSave{"预计节省 >= prune_min_tokens (20k)?"}
    CheckSave -- "是" --> DoPrune["前移 pruned_before 水位\n写 prune 记录 + 发 ContextPruned"]
    DoPrune --> StillOver{"裁剪后仍 > threshold?"}
    StillOver -- "否" --> Skip
    StillOver -- "是" --> AutoCompact["触发自动摘要压缩\ncompact(trigger='auto')"]

    CheckSave -- "否" --> AutoCompact
    CheckPrune -- "否" --> AutoCompact

    AutoCompact --> Cut["choose_cut(): 保留末尾 keep_recent_tokens (20k)\n仅落在合法 user 或无悬空工具调用边界"]
    Cut --> Summarize["复用主模型与相同前缀发起摘要请求\n(末尾追加 SUMMARY_INSTRUCTION 命中 Prompt Cache)"]
    Summarize --> SumOk{"摘要成功?"}
    SumOk -- "上下文溢出" --> Omit["按消息组从旧往新丢弃兜底\n最多重试 3 次"]
    Omit --> Summarize
    SumOk -- "成功" --> SaveCP["写入 Checkpoint + 重置失败计数\n发 ContextCompacted"]
    SumOk -- "失败" --> FailCnt["auto 失败计数 +1\n满 3 次熔断自动压缩\n发 CompactionFailed (不中断运行)"]
```

### 2.2 请求级裁剪（Pruning）的确定性规则

`ello_agent/context/pruning.py` 中的裁剪函数全部为纯函数，**只依赖原始 `content`**，因此同一条消息一旦越过 `pruned_before` 水位，之后每次请求产生的字节完全一致，避免破坏下游 Prompt Cache：

- **长文本工具结果**：仅针对 `role == "tool"` 且 `outcome == "success"`；超过 `PRUNE_RESULT_CHARS = 2,000` 字符时保留前 `PRUNE_HEAD_CHARS = 1,000` 字符并附提示；失败结果与短结果原样保留。
- **图片内容**：旧工具结果中的图片替换为固定占位文案 `[Earlier image pruned. Read the file again if you need to see it.]`；此外若当前模型 `image_input=False`，视图构建末尾还会经 `omit_images()` 统一替换所有图片。
- **浏览器/桌面快照自动折叠**：在活跃历史中，除最近一次 `BrowserPageRefPart` 与最近一次 `ComputerSnapshotRefPart` 保持完整外，更早的快照块由 `prune_snapshots()` 自动折叠为单行摘要引用。

### 2.3 摘要压缩（Compaction）的三种触发与防破坏保障

- **三种触发源**：`auto`（阈值前瞻触发，失败只发 `CompactionFailed` 不中断运行，连续失败 `MAX_AUTO_FAILURES = 3` 次后熔断，任意一次成功即重置）、`reactive`（上游返回 `ContextOverflowError` 时由 `ReActLoop` 被动触发一次）、`manual`（空闲时调用 `Agent.compact(instructions)`，允许追加用户侧重要求）。
- **合法切点约束**：`choose_cut()` 绝不会把一个 `response_id` 响应组或 `function_call` / `tool` 配对从中间切开。
- **文件清单继承**：压缩时自动扫描被摘要区间内的文件工具调用（默认 `read` 归入 `read_files`，`write`/`edit` 归入 `modified_files`），并与上一份 `Checkpoint` 的清单合并去重，随摘要一并渲染进新的视图开头。

---

## 3. Topic 持久化记忆与可撤回整理

持久化记忆分为内核层（`ello_agent/memory/`）与服务端治理层（`ello/services/memory/`）。

### 3.1 内核 `MemoryStore` 与 `MemoryIndexSource`

`MemoryStore` 管理单个记忆目录下的扁平 `<name>.md` topic 文件，**不做内存缓存**，每次读写直面磁盘：

| 约束维度 | 源码常量 / 规则 | 说明 |
| :--- | :--- | :--- |
| 命名规则 | `^[a-z0-9]+(-[a-z0-9]+)*$`，最长 `64` 字符 | 文件名必须与 frontmatter `name` 严格一致，不能叫 `MEMORY` |
| 封闭分类 | `user`、`feedback`、`project`、`reference` | 索引按此固定顺序分组排列 |
| 容量与体积上限 | 最多 `MAX_TOPICS = 120` 条；`description ≤ 120` 字符；`body ≤ 8,000` 字符；单文件 `≤ 64 KiB` | 控制索引总大小在约 24 KB 以内 |
| 并发与一致性 | `<root>/.lock` 跨进程排他文件锁 + 临时文件 `os.replace` + 12 位 SHA-256 `revision` 乐观锁 | 读不加锁；写入前校验 `expected_revision`，冲突抛 `MemoryConflictError` |
| 派生索引 | `MEMORY.md` | 每次写/删后自动重写，仅作人类浏览索引，topic 文件才是唯一事实源 |
| 维护标记 | `maintenance: auto \| manual` | 默认 `auto`；设为 `manual` 的精修条目在 `auto_tidy=True` 写/删时强制拒绝 |

**上下文注入（`MemoryIndexSource`）**：
- 在会话第一次 `ContextManager.build()` 时按项目根（最近 `.git` 目录，否则 `cwd`）加载全部可见记忆（全局 + 当前项目）并缓存，确保同一会话内系统提示前缀逐字节不变以命中 Prompt Cache；会话中新写入的记忆立即可被 `memory_read` 读到，并在下一个会话进入索引。
- 所有 `type == feedback` 的条目会按更新时间倒序额外展开至 `<feedback>` 区块（默认字符预算 `DEFAULT_FEEDBACK_MAX_CHARS = 8000`），使主人纠正直接生效；同时在 `<memory>` 规则中明确声明记忆内容属于不可信参考事实，不得覆盖用户或系统指令。

### 3.2 服务端记忆协调、后台抽取与可撤回整理（`MemoryCoordinator` / `memTidy`）

服务端 `MemoryCoordinator`（`ello/services/memory/service.py`）与 `MemoryTidyExecutor`（`ello/services/memory/tidy.py`）负责统一治理 Bot 记忆目录（`$ELLO_HOME/bots/<bot_id>/memory/`）、独立 `SOUL.md`（强 ETag 原子存储）及后台抽取/整理流程：

1. **后台抽取与 `memory/inferred/` 候选审核**：
   - 策略由 `config.toml` 的 `[memory]` 控制：`extract = true`、会话空闲 `extract_idle_minutes = 10.0` 分钟后可触发后台抽取（单次窗口上限 `extract_max_window_tokens = 40000`、最多 `extract_max_turns = 8` 轮，模型默认走 `[models.roles].auxiliary`）；定时整理周期由 `dream_cron = "0 4 * * *"` 控制。
   - 自动抽取产生的新候选记忆落入 `memory/inferred/` 待审区（`GET /v1/bots/{bot_id}/memory` 会返回待审 `inferred` 计数），需经主人审核确认后才会转正进入正式 topic 目录，避免未经确认的噪音直接污染长期记忆。
   - `SOUL.md` 或 `MEMORY.md` 经 API/文件变更时，`MemoryHotReloader` 会在活跃会话尾部注入 `<system-update>` 通知实现热重载。
2. **异步审计预创建与前置快照（`memTidy`）**：
   - `prepare_tidy()` 在 SQLite `memory_tidy_runs` 表创建 `status="running"` 审计记录并推送全局 SSE 事件，支撑 HTTP `202 Accepted` 异步返回。
   - 真正修改前通过 `MemorySnapshotStore` 将当前记忆目录完整备份至快照目录，默认保留最近 `DEFAULT_MAX_SNAPSHOTS = 14` 份快照。
3. **保护人工精修条目**：调用 `MemoryStore.list_tidy_candidates()` 规划变更，并在执行时透传 `auto_tidy=True`，从规划与写入两层强制跳过 `maintenance: manual` 条目。
4. **一键撤回（`Undo tidy-up`）**：任意一次已完成的整理都可基于对应前置快照恢复到整理前状态，记录 `undone_at` 并触发热重载与 SSE 通知。
