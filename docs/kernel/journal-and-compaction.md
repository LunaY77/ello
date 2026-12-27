# 轨迹日志（`.v4.jsonl`）与两阶段上下文压缩

本篇说明会话正文的追加式 DAG 记录格式 `<session_id>.v4.jsonl`、SQLite `session_nodes` 字节偏移 `ReadAt` O(k) 随机读取、启动期崩溃半行自动截断与孤儿状态对齐，以及 `server/pkg/agent/compaction/` 的前缀缓存友好型两阶段上下文预算管理（工具输出裁剪 + 9 段式结构化 Checkpoint 摘要）。核心代码位于 `server/biz/dal/journal/`、`server/biz/service/session/{journal,scheduler}/` 与 `server/pkg/agent/compaction/`。关联阅读：[Agent 执行循环](agent-loop.md) · [数据库结构与双池机制](../backend/database-schema-and-migrations.md) · [会话、输入器与上下文透视](../features/05-sessions-composer-and-context.md) · [两层记忆、`SOUL.md` 与整理](../features/11-layered-memory-soul-and-tidying.md)。

---

## 1. 追加式 `.v4.jsonl` DAG 信封与 `ReadAt` O(k) 随机读取

长程 Agent 会话往往积累上千条工具输入输出，同时用户随时可能发起非破坏性的时光倒流（`Rewind`）、撤销倒流（`Restore`）或从任意历史节点分叉出旁问（`/btw`）与新会话（`Fork`）。纯文本整文件扫描会让分页读取退化为 O(N)，而把大体积正文写入 SQLite 又会阻塞单连接写池。

Ello 将每个会话的正文独立追加写入 `$ELLO_HOME/sessions/<session_id>.v4.jsonl`（权限 `0600`），并在 SQLite `session_nodes` 表中索引每个节点的 `(byte_offset, byte_length)` 与 DAG 父子指针：

```mermaid
flowchart LR
    subgraph WritePipeline["串行化追加路径 ([64]sync.Mutex 分片锁 + Coordinator)"]
        In["新对话 / 工具输出 / 生命周期记录"] --> Compact["EncodeLine 紧凑单行编码 · 禁内嵌 CR/LF · <= 32 MiB"]
        Compact --> Append["os.OpenRoot('sessions/') · O_APPEND 写入 + f.Sync()"]
        Append -->|"产出精确 (byte_offset, byte_length)"| IdxTx["SQLite WriteTx 插入 session_nodes · 推进 active_head_node_id & latest_seq"]
    end

    subgraph ReadPipeline["免锁并发分页路径 (O(k) 随机读取)"]
        PageReq["按活跃分支或 around_seq 查询 k 条节点"] --> Reader["ReaderDB 查 session_nodes (is_on_active_branch = 1)"]
        Reader -->|"返回 k 组偏移坐标"| Pread["(*os.File).ReadAt (POSIX pread / Windows Overlapped ReadFile)"]
        Pread --> Verify["DecodeLine 校验 v=4 信封并返回"]
    end
```

### 1.1 信封格式与存储安全不变量

`.v4.jsonl` 每行固定为单条紧凑 JSON 对象，以单个 `\n` 结尾，单条上限 **`32 MiB`**（`DefaultMaxRecordBytes`）：

```json
{
  "v": 4,
  "node_id": "nd_01JEXAMPLE0000000000000000",
  "parent_node_id": "nd_01JEXAMPLE0000000000000001",
  "seq": 12,
  "kind": "item",
  "created_at": "2026-12-20T09:30:00.000Z",
  "run_id": "run_01JEXAMPLE0000000000000002",
  "reply_to_node_id": null,
  "git_checkpoint_ref": "refs/ello/checkpoints/nd_01JEXAMPLE0000000000000000",
  "has_file_changes": true,
  "input_id": "inp_01JEXAMPLE0000000000000003",
  "source_kind": "user",
  "source_connector_id": null,
  "data": {"item":{"type":"function_call_output","call_id":"call_1","output":"ok"},"meta":{"at":"2026-12-20T09:30:00.000Z","outcome":"success"}}
}
```

四项底层安全与并发不变量（`server/biz/dal/journal/`）：
1. **严格文件名白名单与 `os.OpenRoot` 隔离**：`validateSessionID` 仅放行 `1..128` 位 `[a-zA-Z0-9_-]`，拒绝路径分隔符、`..`、尾点/尾空格及 Windows 保留设备名（`CON`/`NUL`/`COM1..9` 等）；全部文件打开与删除均通过 `os.OpenRoot(sessionsDir)` 执行，删除前额外调用 `safefs.IsSymlinkOrReparsePoint` 拒绝软链与 NTFS Junction。
2. **单行紧凑与防越界读取**：`EncodeLine` 先对 `data` 执行 `json.Compact`，确认整行无内嵌 `\r` 或 `\n` 且总长 `<= 32 MiB`；`ReadSingleLocation` 严格核对 `byte_offset >= 0`、`0 < byte_length <= 32 MiB` 且 `byte_offset + byte_length <= fileSize`（防 `int64` 溢出与恶意大缓冲区分配）。
3. **定长 64 分片互斥锁**：`journal.Store` 以零分配 FNV-1a 32 位哈希将 `session_id` 映射到固定数组 `[64]sync.Mutex`，串行化同一会话的磁盘追加，同时避免常驻进程中按会话无限增长的锁表泄漏。
4. **已落盘字节永不原地覆写**：`Rewind` 与 `Restore` 仅追加旁路控制审计行并在 SQLite 事务中批量更新分支节点的 `is_on_active_branch` 与 `sessions.active_head_node_id`；`ForkJournal` 则通过 `ReadChainToNode` 按偏移 O(k) 读取祖先链写入新会话 `.v4.jsonl`。

### 1.2 全部 10 种记录 `kind` 真值表

| # | `kind` 常量 | `is_on_active_branch` | 推进 `active_head_node_id` | `data` 核心载荷与职责边界 |
| :-: | :--- | :---: | :---: | :--- |
| 1 | `session.created` | `1`（根锚点 `seq=0`） | 是 | `{cwd, agent, model, parent_session_id?, forked_from_node_id?}`，会话创世锚点 |
| 2 | `item` | `1` | 是 | `{item, meta}`，包含 4 类模型消息实体：`message`（`user`/`assistant` 多模态 `content[]`）、`reasoning`（含摘要与可选厂商 `encrypted_content`）、`function_call`、`function_call_output` |
| 3 | `run.started` | `1` | 是 | 记录 `run_id`、执行引擎、模型与触发来源；串入活跃链使时间线随 `Rewind` 同步回退，模型历史加载器仅过滤 `item` 与 `compaction` 互不干扰 |
| 4 | `run.ended` | `1` | 是 | 记录单次 Run 终态（`completed\|failed\|cancelled\|interrupted`）、Token 消耗与变更文件摘要 |
| 5 | `compaction` | `1` | 是 | `{summary, first_kept_node_id, tokens_before}`，持久化结构化摘要检查点与保留起点锚点 |
| 6 | `prune` | `1` | 是 | 记录旧工具输出批量裁剪水位锚点 |
| 7 | `session.updated` | `1` | 是 | 记录会话标题、引擎、模型覆盖或推理强度调整 |
| 8 | `system.notice` | `1` | 是 | `{code, text, metadata?}`，记录时间线结构化通知（建 Bot 提案、工作项活动锚点、引擎切换、旁问结论并入等） |
| 9 | `rewind.applied` | **`0`（旁路审计）** | 否（事务重指目标祖先） | 记录原头节点、回退目标节点、输入框预填草稿与可选 Git 检查点还原结果 |
| 10 | `rewind.restored` | **`0`（旁路审计）** | 否（事务切回原分支头） | 记录撤销回退并将活跃分支无损切回原头节点 |

---

## 2. 崩溃半行自动截断与启动期状态对齐

进程在追加 `.v4.jsonl` 途中若遭遇断电或 `SIGKILL`，可能留下“文件末尾只写出半行未换行的残缺 JSON”或“完整写出了最后一行但 SQLite `WriteTx` 尚未提交索引”两种不一致现场：

1. **半行残尾自动截断对齐**：
   - `journal.Store` 在打开已有 `.v4.jsonl` 追加新记录前检查文件尾部：若文件非空且末尾字节不是 `\n`（断电导致的半行撕裂），自动反向定位到最后一个完整 `\n` 边界执行 `Truncate` 截齐，确保新追加记录的起始 `byte_offset` 永远落在干净的行首，绝不与残缺半行拼接成非法行。
2. **先 `fsync` 正文、后提交 SQLite 索引的写入序**：
   - 若崩溃发生在 `.v4.jsonl` 整行 `fsync` 之后、SQLite `WriteTx` 提交之前，该未索引整行对所有按 `session_nodes.(byte_offset, byte_length)` 寻址的 `ReadAt` 读取完全透明；后续新记录从截齐后的文件末尾继续分配新偏移，不会发生跨行错位。
3. **启动期遗留 Run 与孤儿工具调用对齐（`RecoverOnStartup`）**：
   - 监听器放行外部请求前，`RunScheduler.RecoverOnStartup` 将所有停留在 `queued / running / waiting_for_user / waiting_for_peer` 的遗留 Run 在单次 `WriteTx` 内统一置为终态 **`interrupted`**；
   - 历史重建器 `recordsToAgentMessages` 严格核对 `knownCalls` 闭合配对，过滤悬空输出，**绝不在重启后自动重新执行崩溃前未跑完的 Shell 命令或写文件工具**；对未超重试上限（默认 3 次）的基础设施中断委派与空闲排队项则按序安全恢复调度。

---

## 3. 两阶段上下文预算管理（`server/pkg/agent/compaction/`）

长会话如果在每一轮都逐条微调历史消息或频繁做自由文本总结，一方面会打碎上游模型的 Prompt KV-Cache 前缀导致首字延迟与成本成倍上升，另一方面自由总结极易遗忘已改过的文件路径、当前步骤清单和最近失败的报错栈。

`compaction.Compactor` 采用 **「阶段一：单调水位批量工具输出裁剪（Prune） + 阶段二：工具安全切点 9 段式结构化 Checkpoint 摘要 + 确定性 `WorkingLedger` 拼接」** 两阶段流水线。

### 3.1 预算公式与全部默认 Token 阈值真值表

基于离线 `tiktoken-go`（`cl100k_base` 编码，辅以 ASCII/CJK 字符兜底估算）计算当前完整请求视图（`System + 活跃 Checkpoint + 存活 History + Tools Schema`）的 Token 数，触发水位公式为：

$$\text{Threshold} = \min(\text{ContextWindow}, \text{MaxContextTokens}) - \min(\text{MaxOutputTokens}, 32000) - 20000$$

（当小窗口模型计算结果 `<= 0` 时，自动回退为 `ContextWindow / 2`。）

| 参数 / 常量名 | 精确默认值 | 工程作用 |
| :--- | :---: | :--- |
| **`MaxOutputReserve`** | **`32,000` Tokens** | 为当前轮模型推理思考与输出预留的窗口余量上限 |
| **`DefaultCompactBufferTokens`** | **`20,000` Tokens** | 距离物理上下文窗口上限的安全缓冲带 |
| **`DefaultPruneKeepRecentTokens`** | **`40,000` Tokens** | 阶段一裁剪时，尾部最近 `40,000` Tokens 的工具输出保持逐字原样不动 |
| **`DefaultPruneMinTokens`** | **`20,000` Tokens** | 阶段一批量门槛：仅当单次推进裁剪水位能释放至少 `20,000` Tokens 时才触发裁剪，防止每轮微移水位击穿前缀 KV-Cache |
| **`PruneResultChars`** | **`2,000` 字符** | 越过裁剪水位的旧工具文本超 `2,000` 字符时，保留**头 `300` 字符 + 尾 `1,200` 字符**并附结构化元数据头；旧内联图片替换为固定单行占位符 |
| **`DefaultKeepRecentTokens`** | **`20,000` Tokens** | 阶段二摘要压缩后，在 `Checkpoint` 之后仍保留尾部最近约 `20,000` Tokens 的逐字原始消息 |
| **`MaxAutoFailures`** | **`3` 次** | 自动摘要压缩连续失败满 `3` 次即熔断停用当前会话自动压缩，防止异常状态下每轮重复白调摘要模型（成功后自动清零） |

### 3.2 两阶段裁剪与 9 段式 Checkpoint 摘要流程

```mermaid
flowchart TD
    Start["每轮推理前: EstimateMessages(BuildView)"] --> Check{"估算 Token > Threshold?"}
    Check -- "否" --> EmitView["输出前缀稳定视图: System + Checkpoint? + History[firstKept:]"]

    Check -- "是" --> Step1["阶段一 Prune: ChoosePruneMark (保留尾部 40,000 Tokens)"]
    Step1 --> Gain{"预计释放量 >= 20,000 Tokens?"}
    Gain -- "是" --> DoPrune["单调推进 prunedBefore 水位 · 纯函数裁剪旧工具大输出与旧图片"]
    Gain -- "否" --> Step2
    DoPrune --> FitAfterPrune{"裁剪后 Token <= Threshold?"}
    FitAfterPrune -- "是 (零 LLM 调用开销)" --> EmitView

    FitAfterPrune -- "否" --> Fuse{"autoFailures >= 3?"}
    Fuse -- "是 (已触发失败熔断)" --> EmitView
    Fuse -- "否" --> Step2["阶段二 Compaction: ChooseCut 搜寻安全切点 (保留尾部 20,000 Tokens)"]
    Step2 --> Ledger["WorkingLedger.RefreshGit (3s 限时拉取 git status / diff --stat / HEAD)"]
    Ledger --> CallLLM["调用 Summarizer 生成 9 段式结构化摘要 (ToolChoice='none')"]

    CallLLM --> IsOverflow{"摘要请求自身报 ContextOverflow?"}
    IsOverflow -- "否 且 摘要成功" --> CommitCP["合成新 Checkpoint (9 段摘要 + WorkingLedger) · 推进 firstKept = cut · 清零 autoFailures"]
    IsOverflow -- "是" --> Split["FindSplitBoundary 取工具配对安全中点 mid · 分段摘要后二次合并规约"]
    Split --> CommitCP
    CallLLM -- "非溢出故障" --> IncFail["autoFailures++ · 发射 compaction.failed 不中断主请求"]
    IncFail --> EmitView
    CommitCP --> EmitView
```

三项核心算法不变量：
1. **阶段一纯函数字节恒定**：`prunedBefore` 水位只进不退，`PruneMessage` 对越过水位的同一条旧工具消息每次产出的裁剪字符串逐字节恒等，使后续几十轮请求持续命中厂商前缀缓存，直至下一次攒够 `20,000` Tokens 才批量前移一次水位。
2. **工具调用配对零劈裂切点（`ChooseCut` & `FindSplitBoundary`）**：寻找摘要切点 `cut` 与超长分段中点 `mid` 时实时追踪未闭合 `pending[ToolCall.ID]` 集合；仅当 `len(pending) == 0` 且候选位置是 `user` 消息（或不与上一条共享 `ResponseID` 的新轮次 `assistant` 消息）时才允许落刀，确保 `History[firstKept:]` 永远不会以孤立的 `tool` 结果消息开头。
3. **9 段式结构化摘要 + 代码确定性 `WorkingLedger` 双重锚定**：
   - 摘要提示词强制输出固定 9 个章节：**`Goal`**、**`User Requirements`**、**`Progress`**（含 Done / In Progress / Blocked）、**`Key Decisions`**、**`Dead Ends`**、**`Last Verification State`**、**`Errors and Fixes`**、**`Next Steps`**、**`Critical Context`**（存在旧 `Checkpoint` 时在其基础上增量滚动合并，避免多轮压缩后丢失最初目标）；
   - 同时由 Go 代码确定性采集的 `WorkingLedger` 直接附加在每个 `Checkpoint` 末尾，精确列出当前 **`Git HEAD` 短 SHA、`plan_update` 步骤清单、已修改文件列表、`git diff --stat`（上限 `1,500` 字符）、最近 3 条失败 `bash` 命令及末尾 20 行错误输出、以及最近读取的 30 个文件路径**，不依赖模型记忆即可保持代码上下文零失真。

---

## 4. 关键工程取舍

1. **先走 `20k` 批量门槛的确定性工具输出裁剪、不够再调模型做 9 段式摘要，对比每轮滑动窗口丢弃或一开始就做全文 LLM 总结**：
   - **备选路线**：超预算时直接丢掉最早的消息（滑动窗口），或直接调用大模型把前半段对话总结成一段自由文本。
   - **当前取舍**：编码会话中 70% 以上的上下文膨胀来自早期 `read` / `grep` / `bash` 的大块原始输出；先通过零模型开销、前缀字节稳定的批量裁剪释放数万 Token，往往无需触发慢速的 LLM 摘要即可继续跑数十轮，且完整保留了当时的对话推理链条。
2. **摘要模型生成 9 段语义 + Go 代码硬拼 `WorkingLedger`，对比完全信任模型摘要保存文件路径与进度**：
   - **备选路线**：让摘要模型自己在自然语言总结里列出改过哪些文件、哪些命令挂了。
   - **当前取舍**：经过 2–3 次滚动摘要后，大模型极易漏掉早期修改过的边缘文件名或记混报错退出码。把精确的文件路径、Git 状态与计划步骤交给零幻觉的确定性 Go 代码维护并硬拼进 `Checkpoint`，让模型摘要专注提炼意图、决策与死胡同，各取所长。
