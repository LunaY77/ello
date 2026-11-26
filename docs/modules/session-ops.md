# 会话操作

本文件描述内核 `SessionStore` 上作用于整个会话的操作：列表查询与删除。已打开会话的 create / resume、v3 记录格式、`SessionWriter` 与中断修补见 [Session](session.md)。

> **与服务控制面的分工**：常驻服务与 HTTP API 的控制面会话列表（含多 Harness 会话、分派会话、未读与审批状态）由 Ello 服务的 SQLite 控制库 `ello.db` 维护（见[服务与控制面](shell.md)）。内核 `SessionStore` 仍保留独立的列表、摘要与删除能力，供 SDK 嵌入、独立脚本及直接操作会话存储时使用。

## 职责与边界

| 操作 | 实现位置 | 契约范围 |
| --- | --- | --- |
| 列表与摘要 | `SessionStore.list_sessions`、`get_session`、`subscribe` | 过滤语义、排序分页、字段时效 |
| 删除 | `SessionStore.delete` | 前置条件、排他锁、目录清理与一致性 |

不负责：摘要折叠与游标编码细节（见 [Session 的会话列表](session.md#会话列表)）；服务控制面 `ello.db` 视图与渠道展示；执行目录中工作文件的回退。

## 列表

列表直接使用 `SessionStore.list_sessions(cwd=, agent=, cursor=, limit=50)` 与 `SessionPage` / `SessionSummary`：

| 方面 | 规则 |
| --- | --- |
| 排序 | 按 `(updated_at 毫秒, id)` 降序；游标 `<updated_at 毫秒>:<id>`（urlsafe base64）分页不重不漏 |
| 页大小 | `limit` 默认 `50`，有效范围 `1..200`；超范围或游标非法抛 `ValueError` |
| 全部会话 | `cwd` 与 `agent` 均为可选，不传时返回全部有效会话；记录损坏的会话静默跳过不列出 |
| 按执行目录过滤 | `cwd` 与头记录的 `cwd` 精确相等，不含子目录。头记录中的 `cwd` 是 `Environment.cwd`（`Path.resolve(strict=True)` 后的绝对路径），调用方应对外部输入做同样的 `resolve` 后查询；目录已删除时按原字符串匹配 |
| 按定义过滤 | `agent` 与头记录的定义 ref 精确相等；与 `cwd` 可独立组合 |
| 返回字段 | `id`、`cwd`、`agent`、`title`、`run_status`、`usage`（`UsageTotals`）、`updated_at` |

**状态时效与中断推导**：

- 本进程已打开的会话，摘要随 writer 写入逐条折叠；`subscribe` 监听器在 `writer.sync()`、`writer.close()` 与 `store.delete()` 之后以 `session_id` 同步通知；
- `Session.stream` 写入 `run.started` 并在首个事件产出后立即调用 `writer.sync()`，使列表在模型首次响应前即反映 `running` 状态；
- 崩溃留下的未结束运行（有 `run.started` 而无对应 `run.ended`），在没有打开 writer 时于读取阶段推导为 `interrupted`；列表查询不探测文件锁，也不写入修补记录，实际修补由下一次 `Session.resume` 完成。

## delete

`SessionStore.delete(session_id)` 永久删除指定会话记录，不可逆；二次确认由上层调用方负责。

| 对象 | 规则 |
| --- | --- |
| 调用方前置条件 | 须先关闭该会话已打开的 `Session`（释放 writer）；若有活动运行，由调用方先行取消，不自动中断正在产生外部副作用的工具 |
| `SessionStore.delete(id)` | ID 非法或会话不存在抛 `SessionNotFoundError`（B2001）；会话正被其他 writer 占用抛 `SessionLockedError`（B2009），不删除 |
| `JsonlSessionStore` 行为 | 以 `open("rb")` 打开文件并加非阻塞排他锁 `fcntl.flock(LOCK_EX | LOCK_NB)`，锁成功后 `unlink` 文件并自下而上删除变空的日期目录（保留 `root`），清除进程内缓存并通知监听器 |

### 一致性

| 场景 | 结果 |
| --- | --- |
| 删除成功 | `list_sessions` 与 `ids()` 不再包含该会话；监听器收到通知 |
| 工作目录文件 | 执行目录中的用户文件不受影响 |
| 并发打开与删除 | `JsonlSessionStore.open` 在加锁后检查 `os.fstat(fd).st_nlink == 0`，若在打开与加锁之间被删除，关闭句柄并抛 `SessionNotFoundError` |
| 进程异常退出 | `flock` 随进程退出由操作系统自动释放，不遗留锁文件，后续可直接删除或恢复 |

## 不做

- **按项目根或子目录前缀过滤 `cwd`**：需要跨目录浏览时省略 `cwd` 参数列出全部会话；
- **内核层全文搜索、批量删除与归档**：内核 `SessionStore` 保持最小原语，复杂检索由上层控制面按需实现。
