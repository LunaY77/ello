# 存储设计

状态：存储边界和提交顺序已确认；本文件描述结构化投影的本机实现（SQLite），会话事实端口 `SessionStore` 见 [Session](session.md)。具体 schema 由 T2 定稿。

## 存储分工

Ello 的存储分成三类：

1. **结构化投影**（`StateRepository`，本机实现为 SQLite）：保存需要查询、排序、并发更新和恢复控制的数据。
2. **会话事实**（`SessionStore`，本机实现为 JSONL 文件）：保存完整逻辑对话和运行事件正文，是会话历史的权威来源。
3. **大值文件**：只在正文超过内联阈值或需要独立生命周期时使用，由领域接口管理；首版不预设固定的全局 `artifacts/` 目录。

SQLite 不保存完整模型消息正文的第二份可变副本。Agent 内部会话历史使用 Pydantic AI `ModelMessage`，消息数组通过 `ModelMessagesTypeAdapter` 校验和序列化；不另定义 Ello 的消息 union。

JSONL 每行是最小 envelope `{seq, kind, data}`，`data` 保存 Pydantic AI 消息、运行记录或 compaction checkpoint；会话级元数据只在首行出现。记录种类、体积规则和恢复流程的权威设计见 [Session 与会话持久化](session.md)。`seq` 是会话内记录的稳定 ID，投影以 `(session_id, seq)` 引用记录。

## 本机目录

```text
~/.ello/
├── state/ello.sqlite
├── sessions/
│   ├── 2026/
│   │   └── 09/
│   │       └── 28/
│   │           └── session-2026-09-28T14-30-05-<session-id>.jsonl
├── run/
│   ├── daemon.sock
│   └── daemon.lock
└── config.toml
```

时间使用 UTC，文件名只使用稳定的创建时间和随机 `session-id`。用户可见标题、项目名和执行目录不进入路径，避免重命名或特殊字符改变文件定位。SQLite 的 `session.message_path` 保存相对 `~/.ello/` 的路径；恢复时校验路径仍位于 `sessions/` 内。第一版不提供会话归档状态或归档目录。

## SQLite 候选表结构

下面是第一版需要讨论的最小结构，不是把 Codex 的全部表照搬过来。字段名和类型属于 Agent 架构阶段的实现设计，但表的职责边界已确认。

### `sessions`

保存会话列表和恢复会话所需的稳定元数据。

| 字段 | 说明 |
| --- | --- |
| `id` TEXT PRIMARY KEY | 会话稳定 ID |
| `message_path` TEXT NOT NULL UNIQUE | JSONL 相对路径 |
| `created_at_ms` INTEGER NOT NULL | 创建时间 |
| `updated_at_ms` INTEGER NOT NULL | 最近状态更新时间 |
| `title` TEXT NOT NULL | 用户界面标题，可更新 |
| `cwd` TEXT NOT NULL | 执行目录 |
| `status` TEXT NOT NULL | `idle`、`running`、`interrupted`、`failed` 等 |
| `execution_mode` TEXT NOT NULL | 创建时固定的 `native` 或 `code` |
| `model_ref` TEXT NOT NULL | 当前模型引用 |
| `config_snapshot_json` TEXT NOT NULL | 需要稳定解释的非秘密会话参数快照 |

索引：`updated_at_ms`、`status`、`cwd`。

### `session_runs`

保存每次 Agent 运行的生命周期和恢复边界。

| 字段 | 说明 |
| --- | --- |
| `id` TEXT PRIMARY KEY | 运行 ID |
| `session_id` TEXT NOT NULL REFERENCES sessions(id) | 所属会话 |
| `status` TEXT NOT NULL | `accepted`、`running`、`completed`、`interrupted`、`failed`、`uncertain` |
| `started_at_ms` INTEGER NOT NULL | 开始时间 |
| `ended_at_ms` INTEGER | 结束时间 |
| `interrupt_reason` TEXT | 中断原因 |
| `model_ref` TEXT NOT NULL | 本次运行实际模型 |
| `usage_json` TEXT | token 和 provider 用量摘要 |
| `error_json` TEXT | 结构化失败信息 |

工具调用正文、模型事件和完整错误上下文仍写入 JSONL；该表只保存运行控制和查询摘要。

### `session_queue`

保存尚未交付给模型的用户输入，保证 Client 断开或 daemon 重启后仍可处理。

| 字段 | 说明 |
| --- | --- |
| `id` TEXT PRIMARY KEY | 输入来源 ID，保证幂等 |
| `session_id` TEXT NOT NULL REFERENCES sessions(id) | 所属会话 |
| `queue_order` INTEGER NOT NULL | 会话内顺序 |
| `payload_json` TEXT NOT NULL | 尚未交付的用户输入 |
| `status` TEXT NOT NULL | `pending`、`delivering`、`delivered`、`rejected` |
| `accepted_at_ms` INTEGER NOT NULL | 接收时间 |
| `delivered_run_id` TEXT REFERENCES session_runs(id) | 已交付到的运行 |
| `delivered_seq` INTEGER | 会话记录中对应消息的 `seq` |

唯一约束：`(session_id, queue_order)` 和 `(session_id, id)`。

### `session_message_refs`

保存 JSONL 记录的可定位索引，不保存正文副本。

| 字段 | 说明 |
| --- | --- |
| `session_id` TEXT NOT NULL REFERENCES sessions(id) | 所属会话 |
| `seq` INTEGER NOT NULL | 会话记录的稳定 ID，会话内连续 |
| `kind` TEXT NOT NULL | `user`、`assistant`、`tool_call`、`tool_result`、`event` 等 |
| `byte_start` INTEGER NOT NULL | JSONL 字节起点 |
| `byte_end` INTEGER NOT NULL | JSONL 字节终点 |
| `codec_version` INTEGER NOT NULL | 消息编码版本 |
| `created_at_ms` INTEGER NOT NULL | 记录时间 |

主键：`(session_id, seq)`。`SessionStore` 端口不提供字节范围，`byte_start`/`byte_end` 是否保留由 T2 决定。

### `tasks`

保存需要脱离当前 Agent Loop 继续运行的后台 Tool 或 Sub-Agent 任务。模型请求和普通 blocking 工具不进入此表。

| 字段 | 说明 |
| --- | --- |
| `id` TEXT PRIMARY KEY | 统一任务 ID |
| `kind` TEXT NOT NULL | `tool` 或 `agent` |
| `session_id` TEXT NOT NULL REFERENCES sessions(id) | 所属会话 |
| `owner_agent_id` TEXT NOT NULL | 接收完成消息的 Agent |
| `parent_task_id` TEXT | 父任务 ID，用于子 Agent 或任务链 |
| `status` TEXT NOT NULL | `accepted`、`running`、`completed`、`failed`、`cancel_requested`、`cancelled`、`uncertain` |
| `execution_mode` TEXT NOT NULL | 后台执行类型和版本 |
| `accepted_at_ms` INTEGER NOT NULL | 接收时间 |
| `started_at_ms` INTEGER | 实际开始时间 |
| `ended_at_ms` INTEGER | 终止时间 |
| `result_ref` TEXT | JSONL 消息或大值引用 |
| `error_json` TEXT | 结构化失败信息 |
| `cancel_requested_at_ms` INTEGER | 取消请求时间 |

任务状态更新和完成结果正文仍追加到会话 JSONL；SQLite 只保存可查询的当前状态和恢复所需引用。`completion_target` 由运行时内存持有或编码在任务元数据中，恢复后根据 `owner_agent_id` 重建投递。

### `session_large_values`

这是可选表，只有启用 `LargeValueStore` 时才需要。它保存文件引用和完整性校验，不把大内容塞进 SQLite。

| 字段 | 说明 |
| --- | --- |
| `id` TEXT PRIMARY KEY | 大值 ID |
| `session_id` TEXT NOT NULL REFERENCES sessions(id) | 所属会话 |
| `path` TEXT NOT NULL UNIQUE | 相对存储路径 |
| `content_type` TEXT | MIME 类型 |
| `byte_size` INTEGER NOT NULL | 字节数 |
| `sha256` TEXT NOT NULL | 内容校验值 |
| `created_at_ms` INTEGER NOT NULL | 创建时间 |
| `last_referenced_at_ms` INTEGER | 最近引用时间 |

## 不进入 SQLite 的内容

- Client 连接、订阅和发送缓冲：属于进程内运行状态，断线后从快照重建。
- 模型 API key：来自用户配置文件（明文或环境变量名）或 Server 进程环境，不进入 SQLite 或会话记录。
- 完整模型消息和工具结果正文：属于 JSONL 事实文件。
- 执行目录中的业务文件：属于 `Environment`，不复制到 Ello 存储。

## 提交顺序和恢复

提交顺序：会话记录写入 `SessionStore`，交互边界和运行终态 `sync` 返回后事实已持久，再提交 SQLite 的消息索引、队列交付标记和运行状态，最后发布 Client 事件。投影通过包装 `SessionStore` 挂接（[Session](session.md#投影挂接点t2)）。记录以连续的 `seq` 作为稳定 ID。

如果 daemon 在事实持久化后、SQLite 提交前退出，恢复过程用 `SessionStore.read` 按 `seq` 补齐索引，不把同一消息再次加入模型历史。如果工具副作用已经发生但运行终态未提交，运行标记为 `uncertain` 或 `interrupted`，恢复逻辑不重新执行工具。

## 大值和 artifacts 的取舍

Codex 没有一个名为 `artifacts/` 的统一顶层目录，但它并非完全没有 artifact 概念：源码包含 `thread_artifacts` 元数据表，另有附件/产物相关记录。它将“产物元数据”和“会话 rollout 文件”分开处理。

Ello 首版不把所有工具结果都抽成独立 artifact，也不创建固定的全局 `artifacts/` 目录。默认结果写入会话 JSONL；当工具输出超过阈值、需要下载/引用或需要独立清理时，才通过 `LargeValueStore` 保存文件，并在 JSONL 和 SQLite 中保存引用及校验值。这样保留扩展点，同时不为尚未确定的生命周期引入第二套全局事实源。
