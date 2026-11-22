# 会话操作

状态：已实现。本文件定义作用于整个会话记录的操作：列表与删除。打开中会话的 create/resume、记录格式、`SessionStore` 与会话摘要见 [Session](session.md)。

单独成文而不并入 session.md：session.md 描述一个已打开会话的写入路径（create、resume、writer、修补），这里的操作都在会话之外、以整个会话为对象。实现在 `session/` 包内的 `SessionStore` 实现中。

## 职责与边界

| 操作 | 实现位置 | 本文件拥有 |
| --- | --- | --- |
| 列表 | `SessionStore.list_sessions`、`get_session` | 过滤语义、字段的时效要求 |
| delete | `SessionStore.delete` | 删除前置条件、锁、一致性 |

不负责：摘要的折叠与分页实现（[Session 的会话列表](session.md#会话列表)）；渠道与界面上的展示和二次确认；执行目录中文件的回退（见[不做](#不做)）。

## 列表

列表直接使用 `SessionStore.list_sessions(cwd=, agent=, cursor=, limit=)` 与 `SessionPage`/`SessionSummary`，本文件不另建模型。

| 需求 | 规则 |
| --- | --- |
| 排序 | `updated_at` 降序，相同时 `id` 降序；游标不重不漏 |
| 全部会话 | `cwd` 与 `agent` 都可选；都不传时返回全部会话 |
| 按执行目录过滤 | `cwd` 与头记录的 `cwd` 精确相等，不含子目录。头记录中的 `cwd` 是 `Environment.cwd`（`Path.resolve(strict=True)` 后的绝对路径），调用方对外部传入的 `cwd` 做同样的 `resolve` 后再查询；路径不存在时按原字符串查询（目录已删除的会话仍能列出） |
| 按定义过滤 | `agent` 与头记录的定义 ref 精确相等 |
| 字段 | 标题 `title`、状态 `run_status`、用量摘要 `usage`、最近活动时间 `updated_at`、执行目录 `cwd`、定义 ref `agent` |

两个过滤独立组合。

**状态的时效**：本进程打开的会话，摘要随 writer 逐条更新；`subscribe` 的监听器在 `sync` 之后收到通知。`Session.stream` 写入 `run.started` 后立即 `sync`，再调用 `agent.stream`（[Session](session.md#会话级控制)），列表因此在模型第一次响应之前就显示 `running`。

崩溃留下的未结束运行：没有 writer 时在读取时显示为 `interrupted`（[Session 的会话列表](session.md#会话列表)），下一次 resume 写入修补记录；列表路径不探测锁。

## delete

删除会话的记录。不可逆；二次确认由调用方负责。

| 对象 | 规则 |
| --- | --- |
| 调用方 | 先关闭该会话已打开的 `Session`（释放 writer），再调用 `SessionStore.delete`；有活动运行时不删除，由调用方先中断 |
| `SessionStore.delete(id)` | 被另一个写入者占用时抛 `SessionLockedError`（B2009），不删除；没有该会话时抛 `SessionNotFoundError`（B2001）；`JsonlSessionStore.open` 加锁后发现文件已被删除时抛 `SessionNotFoundError` |

不自动中断运行中的会话：运行中的工具可能正在产生副作用，用户先中断、看到结果再决定删除。

### 一致性

| 删除后 | 结果 |
| --- | --- |
| 列表 | 不再包含该会话；`delete` 之后通知摘要变化的监听器 |
| 执行目录中的文件 | 不受影响 |
| 被另一个进程占用 | `SessionLockedError`，调用方提示会话正在被另一个进程使用 |
| 进程被 kill -9 后的残留锁 | `flock` 随进程退出释放，可以删除 |

## 测试要点

会话列表与删除的契约测试以内存与 JSONL 两种 `SessionStore` 参数化运行（`tests/unit/storage/test_session_stores.py`）；JSONL 特有的文件行为在 `tests/unit/session/test_jsonl_store.py`。

delete：

- 正常：删除后 `list_sessions` 与 `store.ids()` 都不含它；JSONL 的空日期目录被清除，`root` 本身保留。
- 非法输入：不存在的 id 抛 `SessionNotFoundError`。
- 并发：writer 打开时删除抛 `SessionLockedError` 且记录仍在。

列表：

- 未结束的运行在 writer 打开时为 `running`，writer 关闭后为 `interrupted`，读取不写修补记录；
- 按 `updated_at`、`id` 降序，游标分页不重不漏，非法 `limit` 与伪造游标抛 `ValueError`；
- `cwd` 与 `agent` 过滤独立组合，都不传时返回全部会话；
- 监听器在 `sync`、`close` 与 `delete` 之后收到通知。

## 不做

- **按项目根或子目录匹配执行目录**：需要跨目录查看时用全部会话模式。
- **全文搜索、批量删除、archive**：没有调用方。
