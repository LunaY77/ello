# Session 与会话持久化

状态：已确认，Phase 2 实现 JSONL 持久化、create 和 resume；队列、快照、订阅和 SQLite 投影属于 Phase 3。

## 分层

```text
Session（ello_server/session/）           会话 = 持久化的对话记录
  ├─ 会话身份与元数据：id、执行目录、agent、模型
  ├─ SessionLog：JSONL 追加与读取，实现 MessageLog 端口
  ├─ create / resume
  ├─ 运行记录：run.started / run.ended
  └─ 持有一个 Agent
                │  create_agent(definition, runtime, environment=, log=, history=)
                ▼
Agent（ello_server/agent/）                只依赖 MessageLog 端口
  ContextManager.append(msg)  → 内存历史 + log.append(msg)
  ContextManager.checkpoint() → log.append_compaction(...)
  ReActLoop：工具轮次结束、运行结束 → await log.sync()
```

持久化与“追加进历史”严格同序，由 Agent 内部经端口完成；事件流只服务观察者（CLI、TUI、trace），不参与持久化。没有 Session 的调用方（测试、嵌入式使用）不传 `log`，历史只保存在内存。

## MessageLog 端口

定义在 `agent/context/log.py`，由 `ello_server.agent` 导出：

```python
class MessageLog(Protocol):
    def append(self, message: ModelMessage) -> None: ...
    def append_compaction(self, checkpoint: Checkpoint) -> None: ...
    async def sync(self) -> None: ...
```

- `append` 与 `append_compaction` 同步写入并 flush，写入失败直接抛出，运行以 `InternalError` 结束；
- `sync` 把已写入的数据 fsync 到磁盘；
- `Checkpoint` 是 compaction 的领域对象，见 [Compaction](compaction.md#checkpoint)。

**flush 与 fsync**：flush 把 Python 缓冲交给操作系统内核，进程崩溃后数据仍会由内核写盘；fsync 强制内核写到磁盘，能扛住断电或内核崩溃，代价是毫秒级等待。每条记录 flush；ReActLoop 在每个工具轮次的结果追加之后、运行结束时调用 `sync`，因为这些时刻之后可能已经产生真实副作用。

## 文件位置

```text
~/.ello/sessions/YYYY/MM/DD/session-YYYY-MM-DDThh-mm-ss-<session-id>.jsonl
```

时间为 UTC，`session-id` 为随机十六进制 ID。Phase 2 没有 SQLite 索引，resume 通过 glob `sessions/**/session-*-<id>.jsonl` 定位文件。

## JSONL 格式

每行一条记录：`{"seq": n, "kind": ..., "data": ...}`。`seq` 从 0 开始连续递增，是文件内唯一标识。记录模型是 Pydantic 判别联合（`kind` 判别），整行由 `TypeAdapter` 序列化和校验，不手拼 dict。

| kind | data |
| --- | --- |
| `session.created` | `v`（格式版本，当前 1）、`id`、`created_at`、`cwd`、`agent`（内置定义名或定义文件的绝对路径）、`model`（模型引用） |
| `message` | 一条 Pydantic AI `ModelMessage` |
| `run.started` | `run_id`、`at` |
| `run.ended` | `run_id`、`at`、`status`（`completed`、`failed`、`cancelled`、`interrupted`）、`usage`（仅 `completed`）、`error_code`（仅 `failed`） |
| `compaction` | [Checkpoint](compaction.md#checkpoint) 的全部字段：`summary`、`first_kept`、`read_files`、`modified_files`、`tokens_before` |

第 0 行总是 `session.created`；格式版本、会话 ID、执行目录和模型只出现在这一行。

### 体积规则

旧实现的会话文件中，流式增量约占一半，同一内容以 `item.completed` 与 `transcript.entry` 各存一遍又占约 40%。本格式：

1. 只存定稿消息：不存流式增量、工具事件或任何事件副本，每条 `ModelMessage` 只存一次；
2. envelope 最小：每行只有 `seq`、`kind`、`data`，不重复会话级元数据，也不单独带 ID 和时间戳（`ModelMessage` 自带 timestamp）；
3. `message` 使用 `exclude_none=True` 序列化，可完整还原，比默认输出小约 40%；不使用 `exclude_defaults`，它会丢掉 `kind`/`part_kind` 判别字段；
4. 体积上限由工具输出截断控制（[工具通用约定](../tools/README.md#输出)）；thinking 签名等 provider 元数据保留，继续对话需要它们。

验收：同一任务的会话文件体积不超过 claude-code 的同类会话文件。

## Session API

```python
class Session:
    id: str
    agent: Agent

    @classmethod
    async def create(cls, *, cwd: Path, definition: AgentDefinition, runtime: AgentRuntime,
                     agent: str = "ello") -> Session: ...

    @classmethod
    async def resume(cls, session_id: str, *, runtime: AgentRuntime,
                     definition: AgentDefinition | None = None, model: str | None = None) -> Session: ...

    async def stream(self, user_input: str) -> AsyncIterator[AgentEvent]: ...
    async def run(self, user_input: str) -> AgentResult: ...
    async def close(self) -> None: ...
```

- 会话目录是 `runtime.home`（`$ELLO_HOME`）下的 `sessions/`；`runtime.home` 为 None 时 `create`/`resume` 抛 `ValueError`；
- `create` 写入 `session.created`，以 `LocalEnvironment(cwd)` 和 `SessionLog` 创建 Agent。`agent` 是 `definition` 的来源：内置定义名，或定义文件的绝对路径，记录在头记录中供 resume 重新加载；
- `stream` 生成 `run_id`，先写 `run.started`，再以该 `run_id` 调用 `agent.stream`；终态事件后写 `run.ended` 并 sync。`run` 消费同一条流；
- resume 时 `definition` 缺省按 `session.created.agent` 重新加载（名称用 `load_builtin_definition`，路径用 `load_agent_definition`）；模型引用为 `model`，缺省取头记录的 `model`；
- 以 `async with` 使用，`close` 关闭文件句柄。

## Resume

1. 定位并逐行解析文件：找不到文件抛 `SessionNotFoundError`（B2001）；头记录缺失或 `v` 不受支持抛 `SessionInvalidError`（B2007）。
2. 最后一行解析失败（进程在写入中途退出）时截断该行后继续；中间行损坏抛 `SessionInvalidError`。
3. 按顺序收集 `message` 记录重建历史，并记录最后一条 `compaction` 作为 checkpoint。
4. 最后一条 `ModelResponse` 含工具调用而没有配对结果时，为每个未配对调用追加失败的 `ToolReturnPart`（与运行中被取消的调用格式一致：`RUN_CANCELLED`，文案 `Session interrupted; the tool call may or may not have run.`），并写入 JSONL。工具不会重新执行。
5. 有 `run.started` 而没有对应 `run.ended` 时，补写 `run.ended(status="interrupted")`。
6. 以重建的 `history` 与 checkpoint 调用 `create_agent`，之后追加的消息继续写入同一文件。

Phase 2 不持久化 steer/follow_up 队列和后台任务，进程退出即丢失；Phase 3 与 SQLite `session_queue`、`tasks` 一起设计。

## 测试

- 格式：每种记录往返、`exclude_none` 往返、seq 连续、头记录唯一。
- 追加：消息与工具结果顺序和内存历史一致；工具轮次和运行结束时调用 `sync`；写入失败使运行失败。
- Resume：正常恢复后继续对话、截断的最后一行、中间行损坏、未配对工具调用被补齐且只补一次、未结束运行标为 interrupted、compaction 后恢复视图一致。
- live：先 `exec`，再 `--resume` 询问上一轮改了什么。
