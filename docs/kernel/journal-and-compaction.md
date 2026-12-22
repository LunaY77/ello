# JSONL v4 DAG 会话日志与两阶段上下文压缩算法

本篇阐述 Ello 会话正文的底层持久化格式 `<session_id>.v4.jsonl`、SQLite `session_nodes` 字节偏移 **O(k)** 随机读取机制、崩溃尾部状态对齐规则，以及 `server/pkg/agent/compaction/` 的双水位 KV-Cache 友好裁剪与结构化摘要算法。源码位于 `server/biz/dal/journal/`、`server/biz/service/session/{journal,scheduler}/` 与 `server/pkg/agent/compaction/`。注：业务层 Bot/项目两层持久化记忆及整理机制详见 [两层记忆体系、`SOUL.md` 与记忆整理](../product/11-layered-memory-and-tidying.md)；用户侧多模态输入、`/compact` 与时光倒流交互详见 [四类会话、多模态输入、压缩与时光倒流](../product/05-sessions-composer-and-context.md)。

---

## 1. 追加式 JSONL v4 DAG 存储与 O(k) 偏移索引

长程 Agent 会话常包含数千条大体积工具输出，同时还要支持非破坏性的时光倒流（`Rewind`）、撤销倒流（`Restore`）与任意节点分叉（`Fork` / `btw`）。若把完整正文塞进 SQLite，高频大字段写入会放大 WAL 写锁争用；若每次翻页都从头扫描整个 `.jsonl` 文件，读取延迟又会随会话增长线性退化。

Ello 采用 **「`os.OpenRoot` 追加式 `.v4.jsonl` 正文文件 + SQLite `session_nodes` 字节偏移索引」** 协同架构：

```mermaid
flowchart LR
    subgraph AppendPath["串行化追加路径 (Coordinator.appendMu + 64 分片锁)"]
        Req["新增对话 / 工具 / 生命周期节点"] --> Encode["EncodeLine 紧凑单行校验\n(禁内嵌 CR/LF · <= 32 MiB)"]
        Encode --> DiskWrite["os.OpenRoot('sessions/')\nO_APPEND 写入 + fsync"]
        DiskWrite -->|"返回精确 (ByteOffset, ByteLength)"| SQLiteIdx["WriteTx 写入 session_nodes\n并推进 sessions.{active_head_node_id, latest_seq}"]
    end

    subgraph ReadPath["免锁并发读取路径 (O(k) 随机定位)"]
        Query["分页或沿活跃分支查询"] --> ReaderDB["ReaderDB 查询 session_nodes\n过滤 is_on_active_branch = 1"]
        ReaderDB -->|"拿到 k 个 Location"| Pread["(*os.File).ReadAt\n(POSIX pread / Windows Overlapped ReadFile)"]
        Pread --> Decode["DecodeLine 校验 v=4 信封并返回"]
    end
```

### 1.1 JSONL v4 规范信封结构与边界校验

`$ELLO_HOME/sessions/<session_id>.v4.jsonl` 中每一行都是一条独立的紧凑 JSON 对象（以单一 `\n` 结尾，文件权限 `0600`）：

```json
{
  "v": 4,
  "node_id": "nd_01JEXAMPLE0000000000000000",
  "parent_node_id": "nd_01JEXAMPLE0000000000000001",
  "seq": 12,
  "kind": "item",
  "created_at": "2026-12-20T09:30:00Z",
  "run_id": "run_01JEXAMPLE0000000000000002",
  "reply_to_node_id": null,
  "git_checkpoint_ref": "refs/ello/checkpoints/nd_01J...",
  "has_file_changes": true,
  "input_id": "inp_01J...",
  "source_kind": "user",
  "source_connector_id": null,
  "data": {"item":{"type":"function_call_output","call_id":"call_1","output":"Updated main.go (42 lines)"},"meta":{"at":"2026-12-20T09:30:00Z","outcome":"success"}}
}
```

核心存储与安全不变量（`server/biz/dal/journal/`）：
- **会话 ID 文件名白名单**：`validateSessionID` 强制仅允许 `[a-zA-Z0-9_-]`（长度 `1..128`），拒绝路径分隔符、`..`、尾部点/空格以及 Windows 保留设备名（`CON / PRN / AUX / NUL / COM1-9 / LPT1-9`），所有读写均通过 Go 1.25 `os.OpenRoot(baseDir)` 限制在 `sessions/` 目录内；删除会话日志前额外检查 `safefs.IsSymlinkOrReparsePoint`，拒绝删除软链或 NTFS Junction。
- **单行有界与防注入编码**：`EncodeLine` 先对 `Data` 执行 `json.Compact` 消除调用方缩进换行，再校验整行不含任何内嵌 `\r` 或 `\n`，且单条记录字节数严格 `<= DefaultMaxRecordBytes`（**`32 MiB`**），防止损坏的偏移元数据触发无界内存分配；`ReadSingleLocation` 严格校验 `ByteOffset + ByteLength <= fileSize` 且无 `int64` 溢出。
- **定长 64 分片互斥锁**：`journal.Store` 内部使用零分配 FNV-1a 32 位哈希将 `sessionID` 映射到固定数组 `[64]sync.Mutex`，既串行化单会话文件追加，又杜绝常驻守护进程中按会话无限膨胀的锁表内存泄漏。

### 1.2 全部 10 种记录 `kind` 与 DAG 分支语义

| `kind` | 是否挂载活跃分支（`is_on_active_branch`） | 是否推进 `active_head_node_id` | `data` 核心结构与职责 |
| :--- | :---: | :---: | :--- |
| `session.created` | `1`（根锚点 `seq=0`） | 是（初始化头指针） | `{cwd, agent, model, parent_session_id?, forked_from_node_id?}`，不可变会话创世记录 |
| `item` | `1` | 是 | `{item, meta}`，包含 4 类模型交互实体：`message`（`user`/`assistant` 结构化 `content[]`）、`reasoning`（含 `summary_text` 与可选厂商 `encrypted_content`）、`function_call`（`call_id/name/arguments`）、`function_call_output`（`call_id/output` + `meta.outcome`） |
| `run.started` | `1` | 是 | 记录 `run_id`、引擎、模型与触发信息；串入 `parent_node_id` 链使时间线天然完整且随 `Rewind` 原子回退，而 LLM 历史加载器只筛选 `kind == "item"` 互不污染 |
| `run.ended` | `1` | 是 | 记录单次 Run 终态（`completed / failed / cancelled / interrupted`）、Token 用量与变更文件摘要 |
| `compaction` | `1` | 是 | `{summary, first_kept_node_id, tokens_before}`，标记持久化上下文摘要检查点与保留起点 |
| `prune` | `1` | 是 | 记录工具输出裁剪水位锚点 |
| `session.updated` | `1` | 是 | 记录会话标题、默认引擎/模型或推理强度变更 |
| `system.notice` | `1` | 是 | `{code, text, metadata?}`，记录时间线系统事件（如旁路结论合并、引擎切换、跨 Bot 交接摘要） |
| `rewind.applied` | **`0`（旁路控制审计）** | 否（由回退事务显式重指目标祖先） | 记录原头节点、回退目标节点、回填草稿与可选 Git 检查点还原结果，**永不物理截断或擦除已落盘旧行** |
| `rewind.restored` | **`0`（旁路控制审计）** | 否（由恢复事务原子切回原头节点） | 将活跃分支标记与 `active_head_node_id` 无损恢复到回退前的分支链 |

```mermaid
flowchart LR
    N0["seq 0: session.created"] --> N1["seq 1: item (user)"]
    N1 --> N2["seq 2: run.started"]
    N2 --> N3["seq 3: item (assistant)"]
    N3 --> N4["seq 4: run.ended"]
    N4 --> N5["seq 5: item (user · 被倒流分支)"]
    N5 --> N6["seq 6: item (assistant · 旧 head)"]

    N4 ==>|"Rewind 至 N4 (追加 seq 7: rewind.applied, 旧链置 is_on_active_branch=0)"| N8["seq 8: item (user · 新分支)"]
    N8 ==> N9["seq 9: item (assistant · 当前 active_head)"]

    N4 -.->|"ForkJournal (ReadChainToNode O(k) 批量复制 0..4)"| F0["新会话 seq 0..4 独立 .v4.jsonl"]
```

---

## 2. 写入序保证与崩溃尾部状态对齐

在进程断电、`SIGKILL` 或宿主机重启场景下，磁盘 `.v4.jsonl` 与 SQLite `ello.db` 之间通过严格写入顺序与启动恢复协议保持一致：

1. **先落盘 `fsync` 正文、再提交 SQLite 偏移索引**：
   - `Coordinator.appendRecord` 在 `appendMu` 保护下按 `max(max_node_seq, session.latest_seq) + 1` 计算严格单调 `nextSeq`，先完成 `.v4.jsonl` 追加与 `f.Sync()` 拿到确切 `(ByteOffset, ByteLength)`，最后才在 `DBPair.WriteTx` 内原子插入 `session_nodes` 并更新 `sessions.latest_seq` 与 `active_head_node_id`。
   - 若崩溃发生在 `WriteTx` 提交之前，`.v4.jsonl` 尾部多出的未索引行对所有基于 `session_nodes` 偏移的 `ReadAt` 查询完全不可见，下次写入会从新的 `info.Size()` 起始偏移继续追加，**绝不会出现 SQLite 索引指向 EOF 之外或跨行错位读取**。
2. **启动期未完结 Run 与孤儿调用对齐（`RecoverOnStartup`）**：
   - 控制面监听端口对外放行流量前，`RunScheduler.RecoverOnStartup` 扫描所有停留在 `queued / running / waiting_for_user / waiting_for_peer` 的遗留 Run，在单次 `WriteTx` 内统一流转为终态 `interrupted` 并广播状态变更；
   - 历史回放构建模型消息序列时（`recordsToAgentMessages`），按 `knownCalls` 映射表严格追踪已登记的 `function_call`，自动过滤无主输出并由单轮 `tool.Round` 保障 1:1 闭合，**绝不在重启后自动重新执行崩溃前未跑完的 Shell 或写文件调用**；
   - 若开启 `continue_threads_after_restart`，仅对非等待人工/同伴状态的被中断会话发起安全续跑，并对未超过重试上限（`maxInfraRecoveryRetries = 3`）的 Swarm 派发及空闲会话积压队列有序恢复调度。

---

## 3. 两阶段上下文预算裁剪与 `pkg/agent/compaction` 算法

长对话一旦逐轮改写早期消息文本，就会破坏 OpenAI / Anthropic / Gemini 的前缀 Prompt KV-Cache，导致延迟与计费飙升；而单纯依赖模型自由总结又容易丢失改过的文件路径、当前计划步骤和报错命令细节。`server/pkg/agent/compaction/` 采用 **「前缀稳定批量裁剪 + 工具配对安全切点 + 确定性 `WorkingLedger` 注入」** 两阶段算法。

### 3.1 离线 Token 估算与动态触发阈值

- 基于离线 `tiktoken-go`（`cl100k_base` 编码，辅以确定性 ASCII/CJK 字符兜底估算）计算完整提示词视图（`System` + 活跃 `Checkpoint` + 存活 `History` + `Tools` Schema 定义）的 Token 占用；
- **自动触发阈值计算公式（`Policy.Threshold`）**：
  $$\text{Threshold} = \min(\text{ContextWindow}, \text{MaxContextTokens}) - \min(\text{MaxOutputTokens}, 32000) - 20000$$
  （若窗口较小导致差值 `<= 0`，回退为 `ContextWindow / 2`）。

| 策略常量 | 默认值 | 设计目的 |
| :--- | :---: | :--- |
| `MaxOutputReserve` | **`32,000` Tokens** | 为当前轮模型输出与推理思考预留充足顶部空间 |
| `DefaultCompactBufferTokens` | **`20,000` Tokens** | 在触碰物理窗口硬上限前留出安全缓冲带 |
| `DefaultPruneKeepRecentTokens` | **`40,000` Tokens** | 阶段一裁剪时保持尾部最近 `40k` Tokens 的工具输出原封不动 |
| `DefaultPruneMinTokens` | **`20,000` Tokens** | 只有单次推进水位能节省至少 `20k` Tokens 时才批量执行裁剪，避免频繁微调打碎 KV-Cache |
| `DefaultKeepRecentTokens` | **`20,000` Tokens** | 阶段二摘要压缩后仍在尾部保留最近约 `20k` Tokens 的逐字原始对话 |
| `MaxAutoFailures` | **`3` 次** | 自动压缩连续失败 3 次后自动熔断停用本轮自动压缩，防止反复无效调用模型 |

### 3.2 阶段一（批量确定性裁剪）与阶段二（结构化摘要 + Map-Reduce 降级）

```mermaid
flowchart TD
    Eval["每轮请求前: EstimateMessages(BuildView)"] --> Over{"当前 Token > Threshold?"}
    Over -- "否" --> View["直接输出缓存稳定视图:\nSystem + Checkpoint? + History[firstKept:]"]

    Over -- "是" --> Stage1["阶段一: ChoosePruneMark (保留尾部 40k 原文)\n计算推进 prunedBefore 水位可节省的 Token"]
    Stage1 --> Worth{"节省量 >= 20k Tokens?"}
    Worth -- "是" --> Advance["前移单调水位 prunedBefore\n对越过水位的旧工具输出执行纯函数裁剪"]
    Worth -- "否" --> Stage2
    Advance --> ReCheck{"裁剪后 Token <= Threshold?"}
    ReCheck -- "是 (免调 LLM)" --> View

    ReCheck -- "否" --> Stage2["阶段二: ChooseCut 寻找安全切点 (保留尾部 20k)\n约束: pending ToolCall 集合为空 且 不拆开同一 ResponseID"]
    Stage2 --> RefreshGit["WorkingLedger.RefreshGit (3s 超时拉取 git status / diff --stat / short HEAD)"]
    RefreshGit --> Summ["调用 Summarizer 生成 9 节结构化摘要 (ToolChoice='none')"]

    Summ --> Overflow{"摘要请求本身触发\nContextOverflow?"}
    Overflow -- "否" --> SaveCP["生成新 Checkpoint (摘要 + WorkingLedger 快照)\n推进 firstKept = cut 并清零 autoFailures"]
    Overflow -- "是" --> MapReduce["FindSplitBoundary 取工具安全中点 mid\n先摘要 [firstKept:mid] -> 再合并 [mid:cut] 二次规约"]
    MapReduce --> SaveCP
    SaveCP --> View
```

核心算法不变量：
1. **阶段一纯函数字节稳定（`PruneMessage`）**：
   - 仅对索引 `< prunedBefore` 的历史项生效：将 `PartTypeSnapshot` 折叠为单行摘要，将旧工具返回的图片块替换为固定占位符 `"[Earlier image pruned. Read the file again if you need to see it.]"`，并对超过 **`2,000` 字符**（`PruneResultChars`）的工具文本保留**头部 `300` 字符 + 尾部 `1,200` 字符**（附 `outcome / lines / chars / path / exit_code` 结构化头）；
   - `prunedBefore` 水位只进不退且转换结果完全确定，一旦某条旧消息被裁剪，在后续所有轮次中的字节序列恒定不变，最大化复用上游前缀缓存。
2. **阶段二绝不劈开工具调用配对（`ChooseCut` & `FindSplitBoundary`）**：
   - 扫描切点时实时维护未闭合 `pending[ToolCall.ID]` 集合：只有当 `len(pending) == 0` 且当前位置是 `user` 消息（或与前一条不共享同一 `ResponseID` 的新轮次 `assistant` 消息）时，才允许作为合法切点 `cut` 或 Map-Reduce 分割中点 `mid`。
3. **`Checkpoint` 9 节标准摘要与确定性 `WorkingLedger` 双保险**：
   - 模型生成的摘要严格固定为 `Goal / User Requirements / Progress (Done, In Progress, Blocked) / Key Decisions / Dead Ends / Last Verification State / Errors and Fixes / Next Steps / Critical Context` 九节（当已有前序 `Checkpoint` 时增量滚动更新，不丢原始目标）；
   - 同时由 Go 代码确定性维护的 `WorkingLedger` 直接拼入每个 `Checkpoint` 尾部，如实附上当前 **`Git HEAD` 短哈希、`plan_update` 步骤状态、已修改文件列表、`git diff --stat`（上限 1,500 字符）、最近 3 条失败 `bash` 命令及末尾 20 行报错、以及最近读取的 30 个只读文件路径**，彻底消除多轮摘要后的文件名与进度幻觉。
