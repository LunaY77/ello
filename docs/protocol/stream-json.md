# stream-json

状态：设计。本文件定义 `ello -p <prompt> --output-format stream-json` 的 stdout 行格式、一次运行的结束条件、SIGINT 与退出码。命令本身（参数解析、Launcher 调用）属于 TS Client；行中的事件就是[协议 v1](README.md) 的 `SessionEvent`，不另定义事件模型。

消费方：ello-bench 的适配器、脚本和 CI。

## 行格式

- stdout 每行一个 JSON 对象，以 LF 结尾。JSON 字符串内的 U+2028/U+2029 不是行边界，读取方只按 LF 切分。诊断信息只写 stderr。
- 第一行是 `StreamHeader`；之后每行是一个 `SessionEvent`（`session.event` 通知的 params 原样输出），按到达顺序，以 `body.type` 判别。

```python
# protocol/stream_json.py
class StreamHeader(ProtocolModel):
    type: Literal["stream_header"] = "stream_header"
    protocol_version: Literal[1] = 1
    server_version: str                   # 取自实际连上的 daemon 的握手
    git_commit: str | None                # 同上；源码检出中运行的 daemon 为 null
    snapshot: SessionSnapshot             # 订阅时的快照：会话 ID、执行目录、定义、模型、累计用量
```

| 字段 | 消费方 |
| --- | --- |
| `server_version`、`git_commit`、`protocol_version` | bench 的 `reported_version`，与构建 commit 交叉核对 |
| `snapshot.session_id` | 记录与 `--resume` |
| `snapshot.params.model` | 记录实际使用的模型 ref |
| `snapshot.tool_mode`、`snapshot.interactive` | 工具模式（Code Mode 对比的分组核对）；新会话为 `--tool-mode` 的值与 false。头不另设这两个字段 |
| `snapshot.usage.total` | resume 时的用量基线：本次运行的用量 = 最后一条 `usage.changed` 的 `total` 减去它 |

`StreamHeader` 在 `protocol.schema.json` 的 `stream_header` 中生成，fixtures 在 `api/fixtures/v1/stream-json/`。

## 一次运行

1. Launcher 连接本机 daemon 并握手（失败：退出码 3）。
2. 新会话：`session.create(cwd=, model=, tool_mode=, interactive=False)`，不暴露需要用户应答的工具（[交互会话](README.md#交互会话)）；`--resume <id>`：`session.subscribe(id)`，给出 `--model` 时再 `session.update(model=)`。得到快照后输出头行。
3. `session.input(kind="follow_up", input_id=<uuid4>, content=prompt)`。用 `follow_up`：会话空闲时与 `steer` 相同；另一个 Client 正在运行时不插入它的运行。
4. **绑定运行**：第一条 `record` 事件中 `kind == "message"`、`data` 是 `ModelRequest` 且 `data.metadata.input_ids` 含本次 `input_id` 的记录，所在运行就是本次运行；`run_id` 取它之前最近的 `status.changed(running).status.run_id`。
5. 等到该 `run_id` 的 `record(run.ended)`：输出它，关闭连接，按退出码表退出。

期间收到的全部 `session.event` 都输出，包括其他 Client 在同一会话中的活动。新会话中不会有 `request.opened`。`--resume` 一个交互会话时，本次运行的 `request.opened` 到达后 `ello -p` 以 `session.interrupt(run_id=)` 中断，把问题与 `ello -p cannot answer questions; continue this session in the TUI or App` 写到 stderr，输出 `run.ended` 后以 1 退出。订阅以 `session.unsubscribed` 结束（理论上只在 stdout 长时间阻塞时出现）：stderr 写明原因，退出码 3。

## 用量

- `usage.changed.usage.total` 是 Pydantic AI 的 `RunUsage`：含 `cache_read_tokens`、`cache_write_tokens`，`input_tokens` 已包含缓存读写（[Engine 的用量](../modules/engine.md#用量)）。
- 每条 `ModelResponse` 记录与每次 compaction 之后都有一条 `usage.changed`，失败与取消的运行中已完成的请求同样计入；运行被取消时正在流式生成的那次请求，其已由 provider 报告的用量也计入（[Engine 的用量](../modules/engine.md#用量)）。因此最后一条 `usage.changed` 一定在 `run.ended` 之前。
- 没有任何请求完成时不会有 `usage.changed`，累计用量就是头行 `snapshot.usage.total`（新会话为零）。

## SIGINT 与退出码

- 第一次 SIGINT：已绑定运行时 `session.interrupt(run_id=<本次运行>)`，未绑定时 `session.interrupt()`（撤回仍在队列中的本次输入）。然后最多等待 25 秒，直到本次运行的 `run.ended` 到达并输出；未绑定且输入已被撤回时立即退出。
- 第二次 SIGINT 或等待超时：立即退出 130。

| 退出码 | 含义 |
| --- | --- |
| 0 | 本次运行 `run.ended(status="completed")` |
| 1 | `run.ended(status="failed")`，stderr 写 `error_code` 与 `error_message`；`--resume` 的交互会话中模型提问而被 `ello -p` 中断 |
| 2 | 参数或配置错误，或请求在调用模型之前被拒绝（`session.create`、`session.subscribe`、`session.update`、`session.input` 的 JSON-RPC 错误），stderr 写 `<message> (<code>)` |
| 3 | 连接 daemon 或握手失败（Launcher 的根因）；运行结束前连接断开或订阅被结束 |
| 130 | `run.ended(status="cancelled")`（本进程的 SIGINT，或另一个 Client 的中断）；SIGINT 后未绑定运行即退出 |

退出码 2 与 3 在模型调用之前发生时没有任何 `usage.changed`，bench 据此把它们归为基础设施失败。运行结束前断线（3）时可能已有用量行。

`ello -p` 在输出终态后退出，不等待 daemon 退出。

## 对 benchmark 需求的覆盖

| 需求 | 位置 |
| --- | --- |
| 首行版本标识 | `StreamHeader`；`git_commit` 的来源见[握手](README.md#握手) |
| 用量带缓存 token；失败与取消时也有用量 | [用量](#用量) |
| SIGINT、退出码、stdout 只有 JSON 行 | [SIGINT 与退出码](#sigint-与退出码)、[行格式](#行格式) |
| daemon 继承环境、只写 `ELLO_HOME` | [daemon 与 Launcher](../modules/daemon.md#启动器流程) |
| server 定位、可重定位构建 | [daemon 的查找顺序](../modules/daemon.md#ello-server-的查找顺序)；打包发布设计 |

过渡入口 `ello-server exec --json` 不使用本格式，保持现有行格式直到被 `ello -p` 取代（[Headless 执行](../modules/exec.md)）。

## 测试要点

- contract：`api/fixtures/v1/stream-json/*.jsonl` 的第一行按 `StreamHeader`、其余行按 `SessionEvent` 校验（Python 与 Ajv）。
- TS Client（Vitest，fake Server 回放 `streams/` fixtures）：completed、failed、cancelled 三种终态的退出码与输出行数；另一个 Client 的运行先于本次运行时，只在本次运行的 `run.ended` 后退出；SIGINT 发出带 `run_id` 的 `session.interrupt`，第二次 SIGINT 立即 130；绑定前 SIGINT 撤回输入后立即退出；握手失败退出 3 且 stdout 为空；新会话的 `session.create` 带 `interactive=False`；resume 的会话出现 `request.opened` 时发出带 `run_id` 的中断并退出 1；`session.create` 得到 `A0004` 退出 2。
- `make test-live`：真实模型完成一个写文件任务，头行的 `server_version` 等于 `ello_server.__version__`，最后一条 `usage.changed` 在 `run.ended` 之前且 `total` 含 `cache_read_tokens` 字段；运行中 SIGINT 在 30 秒内以 130 退出，且之前有用量行。
