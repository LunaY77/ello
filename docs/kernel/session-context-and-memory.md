# 会话存储、上下文压缩与持久化记忆

> **Agent 速查卡**
> - **源码入口**：`server/biz/dal/journal/`（`journal.go`、`records.go`）、`server/pkg/agent/compaction/`（`compactor.go`、`pruning.go`、`checkpoint.go`、`ledger.go`、`tokens.go`）、`server/biz/service/session/`（`rewind*.go`、`fork_branch.go`、`handover*.go`、`side_chat.go`）、`server/biz/service/bot/`（`memory_*.go`、`root_sandbox.go`）
> - **核心职责**：以 Append-Only JSONL v4 持久化会话正文并支持非破坏性 Fork / Rewind / Restore；在不改写原始历史的前提下完成 Token 计数、工具输出裁剪与摘要压缩；以磁盘 Topic Markdown 文件管理长期记忆与可撤回自动整理
> - **不可违反的边界**：已落盘的 JSONL v4 历史字节永不原地篡改；原始会话记录与模型请求视图严格分离；记忆目录中 Topic 文件为权威内容源（`MEMORY.md` 为派生索引），自动整理必须跳过人工精修条目
> - **相关文档**：[Agent 执行循环与模型层](./agent-loop.md) · [17 个内置工具参考](./builtin-tools.md) · [数据库 Schema 与 `goose` 管理](../backend/database-schema-and-migrations.md)
> - **验证命令**：`cd server && CGO_ENABLED=0 go test -count=1 ./biz/dal/journal/... ./pkg/agent/compaction/... ./biz/service/session/... ./biz/service/bot/...`

---

## 1. JSONL v4 DAG 会话存储（`server/biz/dal/journal/`）

每个会话的正文统一追加写入 `$ELLO_HOME/sessions/<session_id>.v4.jsonl`，同时在 SQLite `session_nodes` 表记录节点拓扑与精确字节偏移 `(byte_offset, byte_length)`，使尾部与随机节点读取经 `(*os.File).ReadAt` 实现 **O(k)** 精准定位，绝不整文件反序列化。

### 1.1 10 种规范记录类型（`journal/records.go`）

每条记录均为单行 JSON（`v: 4`，单条记录硬上限 `DefaultMaxRecordBytes = 32 MiB` 防异常元数据触发无限内存分配），包含公共信封字段（`node_id`、`parent_node_id`、`seq`、`kind`、`created_at` 及可选 `run_id`、`reply_to_node_id`、`git_checkpoint_ref`、`has_file_changes`、`input_id`、`source_kind`、`source_connector_id`）：

| `kind` | 分类 | 作用 |
| :--- | :--- | :--- |
| `session.created` | 头记录（`seq = 0`） | 不可变会话创建记录（会话 ID、工作目录、模型与可选父会话分叉点） |
| `item` | 内容节点 | 单条对话消息或工具调用/结果载荷 |
| `run.started` / `run.ended` | 运行边界 | 标记单次 Run 起止、终态（`completed`/`failed`/`cancelled`/`interrupted`）与用量 |
| `compaction` | 压缩水位 | 记录摘要正文、保留起点 `first_kept_node_id` 与读写文件清单 |
| `prune` | 裁剪水位 | 锚定已裁剪工具输出的节点水位 `before_node_id` |
| `session.updated` | 参数变更 | 记录会话标题、模型或推理参数更新 |
| `rewind.applied` | 非破坏性回退 | 记录回退目标节点、原头节点、新头节点、回填草稿与可选 Git 检查点 |
| `rewind.restored` | 原子恢复 | 将活跃头节点无损切回回退前状态 |
| `system.notice` | 系统通知 | 时间线轻量通知（如记忆热重载、引擎切换提示） |

### 1.2 非破坏性 Fork、`btw` 旁路与 Rewind / Restore

```mermaid
flowchart LR
    H["seq 0: session.created"] --> N1["N1: user 提问"]
    N1 --> N2["N2: assistant + tool 链"]
    N2 --> N3["N3: user 追加需求"]
    N3 --> N4["N4: assistant 回复 (prev_head)"]

    N2 -. "Rewind: 追加 rewind.applied" .-> RW["active_head 指向 N2"]
    RW --> N5["N5: 编辑重发新分支"]
    N4 -. "Restore: 追加 rewind.restored" .-> RS["active_head 原子恢复至 N4"]

    N2 ==>|"Fork (btw 旁路)"| BTW["旁路会话 (N1' -> N2' -> 探索)"]
    BTW -->|"转正"| PROM["独立主列表会话"]
    BTW -->|"结论回并"| MERGE["结构化摘要追加至主会话尾部"]
```

- **Rewind / Restore（`session/rewind.go`）**：回退时绝不删除磁盘旧行，仅追加 `rewind.applied` 并移动活跃头指针（可选配合 Git 检查点还原工作区文件）；Restore 追加 `rewind.restored` 即可原子恢复。
- **Fork 与交接（`session/fork_branch.go`、`handover.go`、`side_chat.go`）**：支持旁路探索（`btw`）、分叉编辑与跨引擎交接，交接时自动剥离上游厂商私有加密推理块。

---

## 2. 上下文预算、两阶段裁剪与摘要压缩（`server/pkg/agent/compaction/`）

`pkg/agent/compaction/` 基于离线 `tiktoken-go`（`tokens.go`）估算上下文消耗，维护原始历史、裁剪水位（`pruning.go`）、摘要检查点（`checkpoint.go`）与文件账目（`ledger.go`）四部分状态：

1. **阶段一：确定性工具输出裁剪（`pruning.go`）**：
   - 当上下文占用逼近窗口阈值时，优先前移裁剪水位，对更早成功的超长工具结果执行确定性截断、折叠旧的浏览器/桌面快照并替换已过期的图片块；
   - 裁剪函数完全确定性，一旦消息越过水位，后续轮次字节完全稳定，最大程度保留上游 Prompt Cache 命中率。
2. **阶段二：结构化摘要压缩（`compactor.go`）**：
   - 若裁剪后仍超过预算，或上游返回上下文溢出错误（被动压缩），寻找安全切点（绝不从一组 `ToolCall` / `ToolResult` 中间切断）；
   - 将切点之前的历史压缩为结构化摘要，并把被摘要区间内读取和修改过的文件清单（`ledger.go`）与上一次 Checkpoint 合并继承，防止压缩后模型忘记改过哪些文件。

```mermaid
flowchart TD
    Start["每轮请求前: Compactor 评估 Token 占用"] --> Check{"是否超过自动压缩阈值?"}
    Check -- "否" --> Build["直接构建请求视图"]
    Check -- "是" --> Prune["阶段一: 确定性裁剪旧工具输出与快照"]
    Prune --> StillOver{"裁剪后是否仍超阈值?"}
    StillOver -- "否" --> Build
    StillOver -- "是" --> Cut["寻找安全切点 (保留最近轮次、不切开工具配对)"]
    Cut --> Summarize["生成结构化摘要 + 合并读写文件清单"]
    Summarize --> Save["写入 compaction 检查点并继续执行"]
```

---

## 3. 分层持久化记忆与可撤回整理（`server/biz/service/bot/memory_*.go`）

Bot 记忆存储在受路径沙箱（`root_sandbox.go`）保护的磁盘目录 `$ELLO_HOME/bots/<bot_id>/` 与 `$ELLO_HOME/projects/<project_id>/memory/` 中：

- **`SOUL.md`（`memory_soul.go`）**：独立保存 Bot 角色设定与长期行为规范，采用强 ETag 原子写入与变更监听。
- **Topic 记忆存储（`memory_store.go`、`memory_service.go`）**：
  - 每个主题为独立 `<topic>.md` 文件（带 YAML Frontmatter），文件本身为权威内容，`MEMORY.md` 为自动同步生成的轻量索引；
  - 支持 `expected_revision` 乐观锁写入与原子替换，避免并发写入覆盖；
  - 区分维护模式，人工精修条目受保护，自动整理不会覆写。
- **可撤回自动整理（`memory_tidy.go`、`memory_tidy_exec.go`、`memory_tidy_undo.go`）**：
  - 整理任务先在 SQLite `memory_tidy_runs` 登记运行记录并落盘前置快照，再执行去重/归并；
  - 任意已完成的整理均可基于前置快照一键撤回（Undo），并向活跃会话发出热重载通知。
