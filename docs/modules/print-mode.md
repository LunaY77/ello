# 非交互模式 `ello -p`

状态：已实现，以下各项除外，它们随各自的模块实现：`--tool-mode` 与 `session.create(tool_mode=)`（Code Mode）；交互界面（TUI）。`ello -p` 是 TS Client 的非交互入口，供脚本、CI、benchmark 与 live 验收使用：经 Launcher 连接（必要时拉起）本机 daemon，创建或恢复一个会话，提交一条输入，等这一次运行结束后按结果退出。它与 TUI、App 一样只是 daemon 的一个 Client，不在进程内运行 Agent。stdout 的 `stream-json` 行格式、运行绑定与 SIGINT 规则的权威位置是 [stream-json](../protocol/stream-json.md)；本文件定义命令行、三种输出格式、退出码、与 daemon 的交互，以及 Server 端 exec 入口删除后的 live 测试与清理。

## 职责与边界

`ello -p` 拥有：

- 命令行参数的解析与本地校验（连接 daemon 之前完成）；
- 一次运行的编排：Launcher 连接 → 创建或恢复会话 → 提交输入 → 绑定运行 → 等到终态；
- 三种输出格式 `text`、`json`、`stream-json` 的写出，以及 stdout 与 stderr 的分工；
- 退出码、SIGINT/SIGTERM/SIGHUP 的处理、stdout 关闭（EPIPE）的处理；
- 非交互下需要用户应答的能力的处理（`request_user_input`、`!` 命令、斜杠命令）。

不负责：

- 连接、握手、请求关联、会话状态 reducer：[TS Client](client.md)；本模块只用它的公共 API；
- daemon 的发现、启动、实例锁：[daemon 与 Launcher](daemon.md)；
- `stream-json` 每行的事件模型：协议 v1 的 `SessionEvent`（[协议 v1](../protocol/README.md)），不另建模型；
- 会话是否暴露 `request_user_input`：由 `session.create(interactive=False)` 决定，裁剪在 Agent 装配中完成（[协议的交互会话](../protocol/README.md#交互会话)）；
- 自包含客户端产物的构建与发布：打包发布设计（见[不做](#不做)）。

依赖：

```text
@ello/tui  src/cli.ts ── argv 含 -p/--print ──> src/print/run.ts  runPrint
                                                 │
                                                 ├─> @ello/client/node  connectLocalDaemon({reconnect: false})
                                                 └─> @ello/client       ElloClient：createSession / openSession / submit / request / onNotification
                                                                         @ello/protocol：StreamHeader、PrintResult、SessionEvent 等生成类型
```

`src/print/` 不导入 Ink、React 或 TUI 的任何渲染模块；`cli.ts` 只在进入 TUI 时动态 `import()` 界面模块，`ello -p` 的冷启动不加载它们。

## 命令行

```text
ello -p [<prompt>] [--output-format text|json|stream-json] [--cwd <dir>] [--model <ref>] [--tool-mode native|code]
ello -p [<prompt>] --resume <session id> [--output-format …] [--model <ref>]
```

`-p` 与 `--print` 等价，可以出现在任意位置（`--` 之后的参数不算）；argv 的第一个位置参数为 `daemon` 时仍分派给 `runDaemonCommand`，不进入本模式。识别到 `-p` 后，`cli.ts` 在 TTY 检查和读取 TUI 本地设置之前调用 `runPrint`，`process.exitCode` 取它的返回值。

| 参数 | 缺省 | 说明 | 消费方 |
| --- | --- | --- | --- |
| `<prompt>` | 无 | 本次输入的文本。省略时从 stdin 读取全部内容（见下） | `session.input.content` |
| `--output-format` | `text` | 输出格式，见[输出格式](#输出格式) | 本模块 |
| `--cwd <dir>` | 进程当前目录 | 新会话的执行目录；相对路径按进程当前目录解析，取 `realpath` | `session.create.cwd` |
| `--model <ref>` | 定义中的模型 | 新会话：`session.create(model=)`；`--resume`：先 `session.update(model=)`，之后的运行继续使用（会话参数，持久化） | `session.create`、`session.update` |
| `--tool-mode` | `native` | 只作用于新会话（[Code Mode](code-mode.md#工具模式)） | `session.create.tool_mode`；ello-bench 的 Code Mode 对比 |
| `--resume <id>` | 无 | 恢复该会话并追加本次输入 | `session.subscribe` |

本地校验（都在连接 daemon 之前，失败时 stderr 一行 `ello: <原因>`，退出码 2，不启动 daemon、不调用模型）：

| 情况 | 文案 |
| --- | --- |
| 未知参数、缺少参数值、重复给出同一参数 | `ello: <参数解析器的原因>`，下一行 `usage: ello -p [<prompt>] [--output-format text\|json\|stream-json] …` |
| `--output-format` 不是三者之一 | `ello: --output-format must be text, json or stream-json` |
| `--tool-mode` 不是 `native`、`code` | `ello: --tool-mode must be native or code` |
| `--resume` 与 `--cwd` 同时给出 | `ello: --cwd cannot be used with --resume; the session keeps its working directory` |
| `--resume` 与 `--tool-mode` 同时给出 | `ello: --tool-mode applies only to new sessions; the tool mode of an existing session cannot change`（与 [Code Mode](code-mode.md#工具模式) 相同） |
| `--cwd` 不存在或不是目录 | `ello: --cwd <dir>: not a directory`（与 TUI 相同） |
| 省略 `<prompt>` 且 stdin 是 TTY | `ello: -p needs a prompt argument or input on stdin` |
| prompt（参数或 stdin）去掉首尾空白后为空 | `ello: the prompt is empty` |

stdin：只有省略 `<prompt>` 时才读取，读到 EOF 为止，按 UTF-8 解码，原样作为输入文本（不去掉首尾空白）。给出 `<prompt>` 时不读 stdin：父进程继承了一个不写也不关闭的管道时，`ello -p` 不会因此挂起。

会话 ID 的格式不在本地校验：Server 对非法 ID 返回 `B2001`，按“请求在调用模型之前被拒绝”退出 2。

## 一次运行

步骤与 [stream-json 的一次运行](../protocol/stream-json.md#一次运行) 相同，三种输出格式共用：

1. 本地校验通过后记录 `startedAt`，`client = await connectLocalDaemon({reconnect: false})`。`LauncherError`：stderr 打印它的 `message`，退出码 3。
2. 在发出任何会话请求之前注册 `client.onNotification`，把该会话的 `session.event` 交给运行绑定器（下一节）；绑定器在头行写出之前只缓冲。
3. 打开会话：
   - 新会话：`snapshot = await client.createSession({cwd, model, tool_mode, interactive: false}, {history: 0})`；
   - `--resume`：给出 `--model` 时先 `await client.request("session.update", {session_id, model})`，再 `snapshot = await client.openSession(id, {history: 0})`。先 update 再订阅，头行的 `snapshot.params.model` 就是本次运行将使用的模型。
   - 任一请求返回 `RpcError`：stderr `ello: <message> (<code>)`，退出码 2。
4. `stream-json` 写出头行，然后写出缓冲的事件。
5. `inputId = crypto.randomUUID()`；`await client.submit(id, prompt, {kind: "follow_up", inputId})`。`RpcError`：退出码 2（同上）。
6. 等运行绑定器报告本次运行的 `record(run.ended)`，按[输出格式](#输出格式)写出结果，`await client.close()`，等 stdout 写空后返回退出码。

`ello -p` 不等待 daemon 退出，也不关闭会话：会话留在 daemon 的 Engine 中（Engine 不淘汰空闲会话），之后可以 `ello -p --resume`、`ello -r <id>` 或在 App 中继续。

### 运行绑定器

一个纯状态机（`src/print/binding.ts`），输入是该会话的 `SessionEvent` 序列，输出是“已绑定的 `run_id`”“终态记录”“需要中断的请求”三类信号：

- 记住最近一次 `status.changed(running)` 的 `status.run_id`。
- 第一条 `record` 中 `kind == "message"`、`data.kind == "request"` 且 `data.metadata.input_ids` 含 `inputId` 的记录：绑定到记住的 `run_id`。
- 绑定之后，`record` 中 `kind == "run.ended"` 且 `data.run_id` 等于绑定值：终态。
- 绑定之后，`request.opened` 且 `request.run_id` 等于绑定值：发出“需要中断”信号（见[需要用户应答的能力](#需要用户应答的能力)）。
- 其他事件（另一个 Client 的运行、本次之前排队的输入、后台任务完成通知引起的运行）只透传，不改变状态。

同时观察 Client 状态：`connection.status === "closed"` 且 `failure` 非空，或 `sessions[id].resync` 非 null（订阅被重建，事件流不再连续），都在终态之前结束本次运行，stderr 写明原因（`ello: lost connection to the daemon: <原因>` 或 `ello: the session subscription was reset (<resync>)`），退出码 3。

## 输出格式

三种格式的 stdout 只包含下面列出的内容；诊断、错误与提示全部写 stderr，以 `ello: ` 开头。

### text

供人在终端或脚本中读取最终回答（`answer=$(ello -p "…")`）。

- stdout：运行以 `completed` 结束时，写出本次运行**最后一条** `ModelResponse` 记录中全部 `TextPart` 的 `content` 按顺序直接拼接的文本；不以换行结尾时补一个 `\n`。运行中途的模型文本、thinking、工具调用都不写出。没有 `TextPart` 时（例如只调用了工具就结束）stdout 为空。
- 其他终态 stdout 为空。
- stderr：`failed` 时 `ello: <error_message> (<error_code>)`；`cancelled` 时 `ello: run cancelled`；最后总是一行 `session <session id>`（`--resume` 的输入就在这里）。
- 连接失败、参数错误等没有会话的情况只写错误行。

“本次运行最后一条 `ModelResponse`”由绑定器在 `run_id` 绑定之后、终态之前收到的 `record(message, response)` 中取最后一条，不经过 `session.read`。

### json

供脚本一次读取结果与用量。运行结束后 stdout 写出恰好一行 JSON，模型 `PrintResult` 定义在 `ello_server/protocol/stream_json.py`，与 `StreamHeader` 一起生成进 `protocol.schema.json`（`print_result`）与 TS 类型：

```python
class PrintResult(ProtocolModel):
    """`ello -p --output-format json` 的唯一一行输出。"""

    session_id: str
    run_id: str
    status: Literal["completed", "failed", "cancelled"]
    result: str | None                    # completed：与 text 格式的 stdout 相同的文本（不补换行）；否则 None
    error: ErrorInfo | None               # failed：取 run.ended 的 error_code 与 error_message；否则 None
    usage: RunUsage                       # 本次运行的用量：终态前最后一条 usage.changed 的 total 减去打开时快照的 usage.total
```

| 字段 | 消费方 |
| --- | --- |
| `session_id` | 脚本后续 `--resume` |
| `run_id` | 定位该运行的 Trajectory 文件（[Trajectory](trajectory.md)） |
| `status` | 脚本分支（与退出码一致） |
| `result` | 脚本取回答文本 |
| `error` | 失败原因 |
| `usage` | 记账；live 测试断言 `input_tokens > 0` |

示例：

```json
{"session_id":"0192f3c4a5b6c7d8e9f0a1b2c3d4e5f6","run_id":"run-7c1e","status":"completed","result":"Fixed `Cart.total` to multiply by quantity; 2 tests pass.","error":null,"usage":{"input_tokens":18342,"cache_write_tokens":0,"cache_read_tokens":15360,"output_tokens":612,"input_audio_tokens":0,"cache_audio_read_tokens":0,"output_audio_tokens":0,"details":{},"requests":4,"tool_calls":3}}
```

`usage` 的减法逐个数值字段相减，`details` 按键相减（只在一侧出现的键视为 0）；没有任何 `usage.changed` 时为全零。没有会话或没有绑定运行就结束的情况（退出码 2、3，以及绑定前 SIGINT 的 130）stdout 为空，错误写 stderr。

### stream-json

行格式、头行 `StreamHeader`、用量与 SIGINT 规则见 [stream-json](../protocol/stream-json.md)，这里只补充三种格式共有的约定：

- 头行在步骤 3 得到快照之后、提交输入之前写出；之后的每行是一个 `SessionEvent`，包括同一会话中其他 Client 的活动与 `ello -p` 自己发出的中断带来的事件。
- 写出本次运行的 `record(run.ended)` 之后不再写任何行，即使之后还有事件到达（例如 `status.changed(idle)`）。
- 示例（新会话，一次 `read` 后回答；省略了部分 `model.stream` 行与字段）：

```text
{"type":"stream_header","protocol_version":1,"server_version":"0.1.0","git_commit":null,"snapshot":{"session_id":"0192…","revision":0,"seq":0,"cwd":"/work/repo","agent":"ello","tool_mode":"native","interactive":false,"params":{"model":"primary","model_settings":{"thinking":null},"title":null},"status":{"state":"idle","run_id":null},"partial":null,"queue":[],"requests":[],"usage":{"total":{"input_tokens":0,"cache_read_tokens":0,"cache_write_tokens":0,"output_tokens":0,"requests":0,"tool_calls":0,"…":"…"},"context":{"tokens":0,"window":200000}}}}
{"session_id":"0192…","revision":1,"body":{"type":"queue.changed","queue":[{"id":"5b0e…","kind":"follow_up","content":"What does README say?"}]}}
{"session_id":"0192…","revision":2,"body":{"type":"record","record":{"seq":1,"kind":"run.started","data":{"run_id":"run-1","at":"2026-10-01T08:00:00Z"}}}}
{"session_id":"0192…","revision":3,"body":{"type":"status.changed","status":{"state":"running","run_id":"run-1"}}}
{"session_id":"0192…","revision":4,"body":{"type":"record","record":{"seq":2,"kind":"message","data":{"kind":"request","parts":[{"part_kind":"user-prompt","content":"What does README say?","…":"…"}],"metadata":{"input_ids":["5b0e…"]}}}}}
{"session_id":"0192…","revision":9,"body":{"type":"tool.called","run_id":"run-1","part":{"part_kind":"tool-call","tool_name":"read","args":{"path":"README.md"},"tool_call_id":"call_1"},"display":{"title":"Read","summary":"README.md"},"parent":null}}
{"session_id":"0192…","revision":14,"body":{"type":"usage.changed","usage":{"total":{"input_tokens":2210,"…":"…"},"context":{"tokens":2380,"window":200000}}}}
{"session_id":"0192…","revision":21,"body":{"type":"record","record":{"seq":6,"kind":"run.ended","data":{"run_id":"run-1","at":"2026-10-01T08:00:09Z","status":"completed","…":"…"}}}}
```

## 信号与 stdout

- SIGINT 与 SIGTERM 按 [stream-json 的 SIGINT](../protocol/stream-json.md#sigint-与退出码) 处理：第一次中断本次运行（未绑定时 `session.interrupt()` 撤回仍在队列中的本次输入，撤回成功即以 130 退出），最多等 25 秒让 `run.ended` 到达；第二次或超时立即 130。输入提交之前收到信号：不提交，直接 130。
- stdout 被读取方关闭（`EPIPE`）：不再写出任何行，按第一次 SIGINT 处理。

## 需要用户应答的能力

- `request_user_input`：新会话以 `interactive: false` 创建，工具不存在；`--resume` 一个交互会话时，本次运行的 `request.opened` 到达后以 `session.interrupt(run_id=)` 中断，stderr 每题一行 `ello: the model asked: <question>` 加 `ello: ello -p cannot answer questions; continue this session in the TUI or App`，输出 `run.ended` 后以 1 退出。
- `!` 命令与 `/` 命令：`ello -p` 不解析它们，prompt 原样作为用户输入提交。

## 入口与构建

- `client/packages/tui/src/cli.ts`：第一个位置参数为 `daemon` → `runDaemonCommand`；argv 含 `-p`/`--print` → `runPrint`；其余情况在 TUI 实现之前打印 `ello: the interactive TUI is not available yet; …`，退出码 2。
- `pnpm --dir client --filter @ello/tui build` 用 esbuild 把 `src/cli.ts` 及其 workspace 依赖打成单文件 `dist/cli.js`（ESM，`#!/usr/bin/env node`），它就是 `package.json` 的 `bin.ello`。开发检出中 Launcher 从该文件向上找到仓库根，以 `uv run --project <root>/server ello-server daemon` 拉起 daemon。
- `make test-live` 先构建 `dist/cli.js`，Python 的端到端验收经它运行。

## 文件布局

```text
server/src/ello_server/protocol/stream_json.py   # StreamHeader、PrintResult
client/packages/tui/
├── package.json             # @ello/tui；bin.ello = dist/cli.js；build（esbuild）、typecheck、test
├── src/cli.ts               # daemon 子命令、-p 与（之后的）TUI 的分派
└── src/print/
    ├── args.ts              # isPrint、parsePrintArgs、UsageError
    ├── binding.ts           # 运行绑定器、responseText、usageSince（纯函数）
    ├── run.ts               # runPrint：连接、打开会话、提交、三种输出、信号
    └── *.test.ts
```

## Server 端 exec 的删除

`ello-server exec`（`cli/main.py`、`cli/render.py`、`cli/json_lines.py` 与它们的单元测试）已删除：本机的全部运行都经过 daemon，ADR-0001 不再有例外。`server/tests/live/test_live_print.py` 以 `ello -p --output-format stream-json` 重写了原来的端到端验收（修复失败测试并恢复会话、强制 compaction、项目与用户 skill、后台 dev server、裁剪旧工具输出），断言改为读取事件行：工具调用来自 `tool.called`，compaction 与裁剪来自 `context.compacted`、`context.pruned`，回答取最后一条模型响应。项目配置非法时 create 与 resume 的行为改由 `Session` 的单元测试覆盖。

## 测试要点

- 单元（Vitest，`make check`）：`src/print/run.test.ts` 用 `@ello/client` 的 fake connector 回放 `streams/tools.jsonl`：三种输出格式；failed 退出 1 且 stderr 为 `ello: <message> (<code>)`；另一个 Client 的运行先结束时只在本次运行的 `run.ended` 后退出；绑定后 SIGINT 发出带 `run_id` 的中断并以 cancelled 的 `run.ended` 退出 130；绑定前 SIGINT 撤回输入后立即 130，第二次 SIGINT 立即 130；Launcher 失败退出 3；运行中断线退出 3；`session.create` 返回 `A0004` 退出 2 且 stdout 为空；`--resume --model` 先 update 再订阅。`args.test.ts`：`-p` 的位置、重复参数、多余位置参数、冲突参数；`usageSince` 的逐字段与 details 相减。
- contract：`api/fixtures/v1/stream-json/tools.jsonl` 的头行按 `StreamHeader`、其余行按 `SessionEvent` 校验（Python 与 Ajv），且与 `streams/tools.jsonl` 的事件相同。
- `make test-live`：`test_live_print.py` 的六个任务。

## 不做

- 自包含的发布产物（Node 运行时与 Server 一起打包）：打包发布设计。
- `--max-turns`、`--allowed-tools` 一类的运行限制：没有消费方。
