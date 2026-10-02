# 会话操作

状态：已实现（Code Mode 的 `run_code` 嵌套调用在 Markdown 导出中的展开随 Code Mode 实现）。本文件定义作用于整个会话记录的操作：列表、fork、rewind、export、delete。打开中会话的 create/resume、记录格式和 `SessionStore` 见 [Session](session.md)；投影与 `StateRepository` 见[存储设计](storage.md)；注册表与关闭见 [Engine](engine.md)。

单独成文而不并入 session.md：session.md 描述一个已打开会话的写入路径（create、resume、writer、修补），这里的操作都在会话之外、以整段记录为输入，调用方是协议层和 Client 命令。实现仍放在 `session/` 包内，因为 fork 和 export 依赖记录模型、`new_session_id` 与 `SessionStore.create`，这些都是 `session/` 的包内契约。

## 职责与边界

| 操作 | 实现位置 | 本文件拥有 |
| --- | --- | --- |
| 列表 | `StateRepository.list_sessions`（存储设计） | 过滤语义、字段的时效要求、协议需求 |
| fork | `session/fork.py`：`fork_session` | 边界规则、复制规则、checkpoint 与裁剪水位的处理、失败回滚 |
| rewind | Client：`fork_session` 加回填输入框 | rewind 的定义与表示方式 |
| export | `session/export.py`：`export_markdown`、`export_jsonl` | 两种格式的内容规则 |
| delete | `Engine.delete` → `SessionStore.delete` | 删除前置条件、锁、与投影和恢复扫描的一致性 |

不负责：投影的折叠与分页实现（存储设计）；JSON-RPC 方法名与 envelope（协议层，本文件只列需求）；TUI 和 App 的界面与二次确认（Client）；执行目录中文件的回退（见[不做](#不做)）。

依赖：

```text
协议层 ──> storage.StateRepository（list_sessions、get_session）
       ──> session.fork_session(deps.store, …)
       ──> engine.Engine.records(id) ──> session.export_markdown / export_jsonl
       ──> engine.Engine.delete(id) ──> deps.store.delete(id)
session/fork.py、session/export.py ──> session.SessionStore、记录模型；agent.ToolRegistry（只用于 export 的工具摘要）
```

`session/` 不导入 `storage/`、`engine/`、`protocol/`。fork 经 `SessionStore` 端口写入：装配根给出的 `deps.store` 是 `ProjectedSessionStore`，新会话的投影随之建立，fork 不直接写投影。

## 列表

列表直接使用 `StateRepository.list_sessions(cwd=, agent=, cursor=, limit=)` 与 `SessionPage`/`SessionSummary`（[存储设计](storage.md#staterepositorystoragerepositorypy)），本文件不另建模型。

| 需求 | 规则 |
| --- | --- |
| 排序 | `updated_at` 降序，相同时 `id` 降序；游标不重不漏（存储设计已定） |
| 全部会话 | `cwd` 与 `agent` 都可选；都不传时返回全部会话 |
| 按执行目录过滤 | `cwd` 与头记录的 `cwd` 精确相等，不含子目录。头记录中的 `cwd` 是 `Environment.cwd`（`Path.resolve(strict=True)` 后的绝对路径），协议层对 Client 传入的 `cwd` 做同样的 `resolve` 后再查询；路径不存在时按原字符串查询（目录已删除的会话仍能列出） |
| 按定义过滤 | `agent` 与头记录的定义 ref 精确相等。本机 TUI 传自己所用的定义 ref（缺省为 profile 的 `default_agent`，由协议层在 `server.info` 中给出）；App 不传，列出全部定义的会话 |
| 字段 | 标题 `title`、状态 `run_status`、用量摘要 `usage`、最近活动时间 `updated_at`、执行目录 `cwd`、定义 ref `agent` |

两个过滤独立组合。Client 的典型用法：

| Client | 请求 |
| --- | --- |
| TUI resume picker，缺省 | `cwd=<TUI 的执行目录>`、`agent=<TUI 的定义 ref>` |
| TUI resume picker，切换到全部会话 | `agent=<TUI 的定义 ref>`，不传 `cwd` |
| App 会话列表 | 都不传；按执行目录分组在 Client 端完成（[App 设计规范](../design/app-ui.md#311-会话列表)） |

TUI 的 resume picker 参考 Claude Code 的 resume 列表：缺省只列当前执行目录的会话，`Ctrl+A` 在"当前目录"与"全部会话"之间切换，切换后从第一页重新请求；"全部会话"模式下每行额外显示会话的执行目录，提示行写明当前模式与切换键。选中其他目录的会话时直接 resume：执行目录在会话头记录中，Server 按它构造执行环境，与 TUI 进程的当前目录无关，不需要像 Claude Code 那样先 `cd`。之后 TUI 的会话头与路径显示以该会话的 `cwd` 为准。

**状态的时效**：投影只在 `sync` 之后提交。`run.started` 写入后如果要等到第一个工具轮次或运行结束才 sync，列表在模型第一次响应之前（可能数十秒）仍显示上一次的终态。因此 `Session.stream` 写入 `run.started` 后立即 `sync`，再调用 `agent.stream`（[Session](session.md#会话级控制)）：代价是每次运行多一次 fsync 和一次投影提交，换来 daemon 与 exec 的运行在列表中都及时显示为 `running`。列表不叠加 Engine 的内存状态：投影是唯一来源，跨进程（exec）也成立。

崩溃留下的 `running` 由恢复扫描或下一次 resume 修正（存储设计已定），列表路径不探测锁。

## fork

### 公共契约（`session/fork.py`，由 `ello_server.session` 导出）

```python
async def fork_session(store: SessionStore, session_id: str, *, before: int | None = None) -> SessionHeader:
    """以会话记录中 seq < before 的部分为前缀创建一个新会话，返回新会话的头记录；原会话不变。

    before 为 None 时复制全部记录。新会话不被打开：返回时 writer 已关闭，调用方按需 resume。

    Raises:
        SessionNotFoundError: 没有该会话（B2001）。
        SessionInvalidError: 原会话记录损坏（B2007）。
        InvalidParameterError: before 不是合法边界（A0004，见“边界”）。
        RunBusyError: before 为 None 而原会话最后一次运行没有结束（B2002）。
    """
```

| 参数 | 调用方 |
| --- | --- |
| `store` | 协议层传 `deps.store`（装配根的 `ProjectedSessionStore`）；SDK 与测试传任意 `SessionStore` |
| `session_id` | 协议 `session.fork` |
| `before=None` | TUI `/fork`、App 命令面板与会话菜单的“分叉当前会话” |
| `before=<seq>` | TUI `/rewind` 与 `/fork <轮次>`、App 的“回退到某条消息” |

返回值的消费方：协议层以 `header.id` 调 `StateRepository.get_session` 得到新会话的 `SessionSummary` 作为响应；SDK 调用方以 `header.id` 调 `Session.resume`。

`InvalidParameterError`（A0004）与 Engine 的 `submit`/`update` 共用；先实现的一方把它加进 `ello_server.errors`。

### 边界

`before` 是原会话中一条记录的 seq，新会话包含 seq 小于它的记录。合法的 `before`：

1. `None`：全部记录。原会话最后一条运行记录是 `run.started`（运行中，或崩溃后尚未修补）时抛 `RunBusyError`：此时最后一条 `ModelResponse` 可能有未配对的工具调用，复制出去会在新会话 resume 时被修补成"中断"，与用户"复制当前对话"的意图不符。用户等运行结束、中断，或让 daemon 恢复该会话后再 fork。
2. 一个整数：必须是一条 `message` 记录的 seq，且该记录的 `data` 是 `ModelRequest`、`parts` 非空且全部是 `UserPromptPart`。其他任何值（越界、指向头记录、运行记录、`ModelResponse`、含 `ToolReturnPart`/`RetryPromptPart` 的请求）抛 `InvalidParameterError`。

规则 2 保证复制出的前缀中工具调用与结果总是配对：只含用户输入的请求只会出现在一轮工具调用全部配对之后（ReActLoop 在工具轮次结束后才交付 steer；取消时未完成的调用以 `RUN_CANCELLED` 配对；崩溃后的修补消息在下一条用户输入之前写入）。因此整数边界不受原会话运行状态影响：运行中也可以在已落盘的某条用户输入之前分叉，`read` 不加锁、只返回完整行。

服务端不区分"用户打字的输入"与"后台任务完成通知"（两者在记录中都是只含 `UserPromptPart` 的请求）：哪些位置作为 rewind 目标展示给用户，由 Client 决定。

### 复制规则

| 原会话记录（seq < before） | 新会话中 |
| --- | --- |
| `session.created` | 新头记录：`id = new_session_id(at)`、`created_at = at`（`at` 为 fork 时刻）；`cwd`、`agent`、`tool_mode`、`interactive` 取原头记录；`model` 取原会话**当前**生效的模型（见下） |
| `message` | 按原顺序 `writer.append(message)`，内容原样：thinking 签名、provider 元数据、图片、`metadata["input_ids"]` 都保留，继续对话和 prompt cache 需要它们 |
| `compaction` | 按原位置 `writer.append_compaction(checkpoint)` |
| `prune` | 按原位置 `writer.append_prune(before)` |
| `run.started`、`run.ended` | 不复制：新会话还没有运行过 |
| `session.updated` | 不复制；全部复制完后，若原会话当前参数与新头记录不同（`model_settings` 非默认或有标题），写一条 `session.updated`：`model`、`model_settings` 取原会话当前值，`title` 按下面的规则加后缀 |

"当前参数"是原会话**全部**记录（不只是前缀）推导出的 `SessionParams`，与 resume 使用同一个推导函数 `session_params(records)`（[Session](session.md#会话参数)）：模型、effort、标题是会话设置，不是对话内容；用户 fork 时期望新会话沿用正在使用的模型。

**标题**：`fork_title(title: str) -> str`，`session/fork.py` 的包内纯函数。

1. 去掉末尾已有的后缀：匹配 `^(.*) \(fork(?: (\d+))?\)$` 时取第 1 组作为基名、第 2 组作为编号 n（没有编号的 `(fork)` 视为 n = 1）；不匹配时基名为整个标题、n = 0。
2. 新标题为 `<基名> (fork)`（n = 0）或 `<基名> (fork <n + 1>)`（n ≥ 1）。
3. 结果超过 `SessionParams.title` 的 80 字符上限时，截短基名：`基名[:80 - len(后缀)].rstrip()` 后接后缀。

因此 `修复登录` → `修复登录 (fork)` → `修复登录 (fork 2)` → `修复登录 (fork 3)`，后缀只出现一次，编号表示从原始会话起分叉了几代。编号只看被 fork 的那个标题，不查询其他会话：从同一个会话 fork 两次得到两个 `修复登录 (fork)`，以列表中的最近活动时间区分。这与 Claude Code `/branch` 的 `(Branch)`、`(Branch 2)` 格式一致，但不像它那样扫描全部会话找空号：那需要按标题全表查询，而同名不影响按 id 操作。原会话没有标题时新会话也没有标题，由 Engine 在第一次打开时按首条用户输入自动生成。

定义 ref 不变：会话内不切换定义（Engine 的"不做"），fork 出的会话同样使用原定义。原定义 ref 是绝对路径时照样复制；"远端入口只接受名称"约束的是入口传入的 ref，不是从记录复制的 ref。

**索引不变量**：`message` 记录按原顺序复制，新会话中第 k 条消息就是原会话中第 k 条消息。`Checkpoint.first_kept` 与 `prune.before` 是历史索引，复制后含义不变，不需要改写。

### checkpoint 与裁剪水位落在边界两侧

- 落在边界之前（seq < before）的 `compaction`、`prune`：复制。它们只引用更早的消息（`first_kept`、`before` 都不超过当时的历史长度，而当时的历史全部在前缀内）。
- 落在边界之后的：不复制。摘要可能包含边界之后的内容，带过去会让模型"知道"分支点之后的事。

结果：新会话 resume 后的请求视图，与原会话在边界时刻（下一条用户输入交付之前）的视图逐字节相同。即 `history = 前缀中的消息`、`checkpoint = 前缀中最后一条 compaction`、`pruned_before = 前缀中最后一条 prune 的 before`。边界落在一次 compaction 之前时，新会话看到的是未压缩的前缀；它如果超过阈值，下一次请求前照常自动裁剪或压缩。

### 行为

1. `records = await store.read(session_id)`；校验 `before`（上节）；取前缀与原会话当前参数。
2. `writer = await store.create(header)`。
3. 按复制规则逐条写入；每写 256 条 `await asyncio.sleep(0)` 让出事件循环（`append` 是同步的单次 write+flush，不能一次占住循环写完数千条）。
4. 需要时 `writer.write(SessionUpdatedData(...))`；`await writer.close()`（fsync，投影在其中提交）。
5. 第 3–4 步失败或被取消：`await writer.close()`（忽略它自身的异常）、`await store.delete(header.id)`，再抛出原异常。不留下半个会话。

| 情况 | 行为 |
| --- | --- |
| 原会话只有头记录，`before=None` | 新会话只有头记录（和可能的 `session.updated`） |
| 原会话正在被另一个进程写入 | `read` 不加锁，照常 fork；整数边界不受影响，`None` 边界按运行状态判断 |
| 同时对同一会话 fork 两次 | 得到两个独立的新会话 |
| fork 期间原会话被删除 | `read` 已完成则 fork 成功；未完成则 `SessionNotFoundError` |
| 投影在 `close` 中提交失败 | 只记日志（存储设计）；会话文件完整，下一次恢复扫描或 resume 补齐投影；协议层的 `get_session` 此时可能抛 `SessionNotFoundError`，作为内部错误返回 |
| 新会话的执行目录已不存在 | fork 不检查执行环境；之后 resume 失败的行为与原会话相同 |

fork 不经过 Engine：它不打开任何会话，也不与原会话的 writer 竞争锁；Engine draining 时仍可以 fork（新会话在下一次 `Engine.open` 时才运行，那里有 draining 检查）。

### 投影

新会话的 `sessions` 行由 `ProjectedSessionStore` 从写入的记录折叠得到：`cwd`、`agent` 来自新头记录，`title` 来自复制的 `session.updated`，`run_status` 为 None（没有运行记录），`updated_at` 为 fork 时刻，因此新会话排在列表最前。`usage` 按投影的累计规则折叠（全部 `ModelResponse.usage` 加上全部 `compaction` 记录的 `checkpoint.usage`，[Engine](engine.md#用量)），因此包含复制前缀中的模型请求和摘要请求：新会话的用量表示"这段对话共花了多少"，同一笔花费在原会话和新会话中各计一次。不为 fork 增加跳过前缀的标记。

## rewind

rewind 是"回到某条用户输入之前，改写后重新提交"：

```text
Client（TUI /rewind、App 命令面板的“回退到某条消息”，两者是同一条共享命令）：
  1. 从 session.read 的记录中选出 rewind 目标：只含 UserPromptPart 的 ModelRequest 记录，取它的 seq 与内容
  2. new = session.fork(session_id, before=seq)
  3. 切换到 new（session.subscribe），把该输入的内容（文本与图片）填回输入框
  4. 用户修改后经 session.input 提交
```

- **只回退对话，不回退文件**：执行目录中的文件保持 rewind 时的状态。确认界面需要写明这一点（Client 的文案）。理由见[不做](#不做)。
- **以 fork 表示，不追加 rewind 记录**：原会话的记录和投影都不变，仍出现在列表中，可以 resume；新会话自包含，resume、export、再次 fork 都只读它自己的记录。这满足只追加（ADR-0006）：没有任何会话的历史被删除、替换或"视图隐藏"。
- **正确性由 fork 的视图不变量保证**：rewind 之后模型看到的就是边界时刻的视图，被回退的那一轮及其之后的 compaction 摘要都不在新会话中。
- 服务端没有 `session.rewind` 方法：它与 `session.fork(before=seq)` 完全相同，回填输入框是 Client 行为。

## export

### 公共契约（`session/export.py`，由 `ello_server.session` 导出）

```python
type ExportFormat = Literal["markdown", "jsonl"]

EXPORT_MAX_BYTES = 64 * 1024 * 1024
"""导出内容的 UTF-8 字节数上限；协议层在返回前检查。"""


def export_markdown(records: Sequence[SessionRecord], *, tools: ToolRegistry) -> str:
    """把会话记录渲染为可读的 Markdown：对话文本、工具调用摘要和运行结果，不含 provider 元数据。"""


def export_jsonl(records: Sequence[SessionRecord]) -> str:
    """把会话记录序列化为 JSONL，每行一条记录；去掉 provider 内部元数据（见“jsonl”）。"""
```

| 对象 | 调用方 |
| --- | --- |
| `ExportFormat` | 协议 `session.export` 的 `format` 参数 |
| `EXPORT_MAX_BYTES` | 协议层 `session.export` 的大小检查；传输层据此设定单条消息上限 |
| `export_markdown` | 协议 `session.export(format="markdown")`；TUI `/export`、App 的“导出会话” |
| `export_jsonl` | 协议 `session.export(format="jsonl")` |
| `tools` | 协议层传装配根构造的 `ToolRegistry((*BUILTIN_TOOLS, RunCodeTool()))`（`RunCodeTool()` 只提供 Code Mode 会话中 `run_code` 的展示）；带服务依赖的工具（定时任务）由装配根加入同一个 registry；memory 工具已在 `BUILTIN_TOOLS` 中 |

两个函数都是纯函数：调用方先 `records = await engine.records(id)`（不加锁、不打开会话，运行中的会话也可以导出），再渲染。渲染结果作为字符串返回给 Client，由 Client 决定写到哪里：TUI 写到用户给出的路径（缺省为执行目录下的 `ello-<会话 id 前 8 位>.md` 或 `.jsonl`），App 桌面版弹出系统保存对话框，Web 版触发下载。服务端不写文件：claw 的 Server 文件系统不是用户的文件系统。

不做 html：TUI 写 Markdown 文件，App 直接渲染 Markdown，都没有 html 的调用方。

### markdown

```markdown
# <标题；没有标题时为会话 id>

- Session: <id>
- Directory: <cwd>
- Agent: <定义 ref>
- Model: <当前模型>
- Created: <created_at，ISO 8601 UTC>

## User

<用户文本>

[image: image/png]

## Assistant

<助手文本>

- `read src/app.py` → 120 lines
- `bash pytest -q` → failed: exit code 1

---
*Earlier messages were compacted.*

> Run failed (C1003): Model provider rate limited
```

规则：

| 记录 / part | 渲染 |
| --- | --- |
| 头记录与当前参数 | 文件头；`Model` 为全部记录推导出的当前模型 |
| `ModelRequest` 中的 `UserPromptPart` | 与上一段角色不同时先输出 `## User`；`str` 原样；列表中的文本原样、`BinaryContent` 为 `[image: <media_type>]`、`ImageUrl` 为 `[image: <url>]` |
| `ModelRequest` 中的 `ToolReturnPart`、`RetryPromptPart` | 不单独输出，按 `tool_call_id` 并入对应调用的那一行 |
| `ModelRequest` 中的 `SystemPromptPart` | 不输出（系统指令每次由 MessageSource 重建） |
| `ModelResponse` 中的 `TextPart` | 与上一段角色不同时先输出 `## Assistant`；文本原样（本身就是 Markdown） |
| `ModelResponse` 中的 `ThinkingPart` | 不输出：导出用于阅读和分享对话，与 Claude Code `/export` 一致；需要完整内容时用 jsonl |
| `ModelResponse` 中的 `ToolCallPart` | 一行 `` - `<调用>` → <结果> ``。调用为 `tools.describe_call(part, cwd)` 的 `title` 加 `summary`；结果：成功为 `tools.describe_result(result)`，为 None 时为 `done`；`outcome == "failed"` 为 `failed: <错误文案>`；`RetryPromptPart` 为 `invalid call`；没有配对结果为 `no result`。调用与结果各自去掉换行、截断到 100 个字符（超出部分以 `…` 结尾） |
| `run_code` 结果中的嵌套调用 | `nested_calls(result)` 的每一项在 `run_code` 那一行之下缩进两格、同样格式输出一行（[Code Mode](code-mode.md#历史中的记录)）；结果为 `RUN_CANCELLED` 时为 `cancelled` |
| `compaction` | 分隔线加 `*Earlier messages were compacted.*`；不输出摘要正文 |
| `prune` | 不输出 |
| `run.ended`：`failed` | `> Run failed (<error_code>): <error_message>`；`cancelled`、`interrupted` 为 `> Run cancelled.`、`> Run interrupted.`；`completed` 不输出 |
| `run.started` | 不输出 |
| `session.updated` | 模型与上一个生效模型不同时输出 `*Model switched to <model>.*`；只改 effort 或标题时不输出 |

`describe_call` 的 `cwd` 取头记录的 `cwd`，路径显示为相对路径。工具未知（不在 `tools` 中）时 `describe_call` 只给出工具名、`describe_result` 为 None，按上表输出 `done`/`failed`，不失败。导出内容只来自记录和 `tools`，不读取执行目录，因此执行目录已删除的会话也能导出。

### jsonl

每行一条记录，与会话文件的行形态相同（`{"seq", "kind", "data"}`，`RECORD` 序列化，`exclude_none=True`），`seq` 保持原值。`message` 记录在序列化前以 `dataclasses.replace` 把以下 provider 内部字段置为 None，它们随 `exclude_none` 消失：

| 对象 | 去掉的字段 |
| --- | --- |
| `ModelResponse` | `provider_details`、`provider_response_id`、`provider_url` |
| `TextPart`、`ThinkingPart`、`ToolCallPart` | `id`、`provider_details`；`ThinkingPart` 另去掉 `signature` |
| `BinaryContent` | `vendor_metadata` |

保留：`usage`、`model_name`、`provider_name`、`finish_reason`、`timestamp`、图片数据、`ToolReturnPart.metadata`（工具的类型化输出）、`ModelRequest.metadata`。每一行仍能被 `RECORD.validate_json` 校验通过，但导出文件不是可恢复的会话：去掉签名后不能继续对话，也没有导入入口（见[不做](#不做)）。

## delete

删除会话的记录、投影和队列行。不可逆；二次确认由 Client 负责。契约分在三处，各自的权威位置：

| 对象 | 规则 | 权威位置 |
| --- | --- | --- |
| `Engine.delete(id)` | 有活动运行或手动压缩时抛 `RunBusyError`（B2002），什么都不删；否则在 `_closing[id]` 的同一个 task 内先关闭已打开的会话，再 `deps.store.delete(id)`，期间同一 id 的 `open` 等待它 | [Engine](engine.md#删除) |
| `SessionStore.delete(id)` | 被另一个写入者占用时抛 `SessionLockedError`（B2009），不删除；`JsonlSessionStore.open` 加锁后发现文件已被删除时抛 `SessionNotFoundError` | [Session](session.md#sessionstore) |
| `ProjectedSessionStore.delete(id)` | 先删记录再删投影；内层抛 `SessionLockedError` 时不动投影，抛 `SessionNotFoundError` 时仍删除投影行再抛出 | [存储设计](storage.md#projectedsessionstorestorageprojectedpy) |

不自动中断运行中的会话：运行中的工具可能正在产生副作用，用户先中断、看到结果再决定删除；Client 可以把"中断并删除"做成两步。

### 一致性

| 删除后 | 结果 |
| --- | --- |
| 列表 | 不再包含该会话；队列行经外键级联删除；之后引用会话的表（定时任务等）按存储设计的迁移约定同样 `ON DELETE CASCADE` |
| 恢复扫描 | `store.ids()` 不含它，投影中也没有它，`recover` 不处理它；两步之间崩溃留下的孤立投影行由 `recover` 删除 |
| 由它 fork 出的会话 | 不受影响：fork 复制记录，不引用原会话 |
| 执行目录中的文件 | 不受影响 |
| 订阅者 | 关闭会话时收到 `session_closed`；之后 `session.subscribe` 得到 B2001 |
| 被 exec 占用 | `SessionLockedError`，Client 提示会话正在被另一个进程使用 |
| 进程被 kill -9 后的残留锁 | `flock` 随进程退出释放，可以删除 |

## 协议需求

方法名、envelope 与错误映射由协议层定义；以下是它们需要承载的内容。参数与结果直接用本文件和存储设计的 Pydantic 模型。

| 方法 | 参数 | 结果 | 错误 |
| --- | --- | --- | --- |
| `session.list` | `cwd: str \| None = None`、`agent: str \| None = None`、`cursor: str \| None = None`、`limit: int = 50`；不传 `cwd`、`agent` 时返回全部会话 | `SessionPage` | A0004（limit 或 cursor 不合法） |
| `session.fork` | `session_id`、`before: int \| None` | 新会话的 `SessionSummary` | B2001、B2007、A0004、B2002 |
| `session.export` | `session_id`、`format: ExportFormat` | `{format, content: str}` | B2001、B2007、A0004（超过 `EXPORT_MAX_BYTES`） |
| `session.delete` | `session_id` | 空 | B2001、B2002、B2009 |

- `server.info` 增加 `default_agent`（profile 的默认定义 ref）：本机 TUI 以它作为 `session.list(agent=)` 的缺省值。
- 列表变化经协议的 `session.changed` 广播（投影提交后的 `SessionSummary`，删除时为 null；[协议 v1](../protocol/README.md#通知)）：create、fork、标题、运行开始与结束、delete 都会使其他 Client 的列表实时更新。exec 进程的写入不产生通知，Client 获得焦点时仍可重新请求 `session.list`。
- `session.export` 的响应可能有数 MB（JSONL 含内联图片）。导出内容的 UTF-8 字节数上限 `EXPORT_MAX_BYTES = 64 MiB`：超过时协议层返回 A0004（`InvalidParameterError`，文案 `Export is larger than 64 MiB; copy the session file instead.`）；传输层的单条消息上限必须大于它加上 envelope 的开销。Markdown 导出中图片只是占位文本，实际只有 JSONL 可能接近上限。
- 远端入口（claw 的 WSS）同样提供四个方法：claw 是完全信任执行，持有 bearer token 的 Client 就是会话所有者。

## 对其他模块的需求

Engine、存储与 Session 的部分已直接写进各自的文档；这里只列尚未有设计文档的模块。

| 模块 | 需求 |
| --- | --- |
| 装配根 | 构造 export 用的 `ToolRegistry(BUILTIN_TOOLS)`（加上带服务依赖的工具）交给协议层 |
| 协议层 | 已由[协议 v1](../protocol/README.md#方法)收录：上一节的四个方法与 `server.info.default_agent`；`session.list` 的 `cwd`、`agent` 都可选；Client 传入的 `cwd` 先 `resolve`；`session.export` 检查 `EXPORT_MAX_BYTES` |
| 传输层 | 单条消息上限大于 `EXPORT_MAX_BYTES` 加 envelope 开销 |
| TUI | resume picker 缺省按当前执行目录与定义 ref 过滤，`Ctrl+A` 切换全部会话（见[列表](#列表)）；`/rewind` 的目标是只含 `UserPromptPart` 的 `ModelRequest` 记录，确认文案写明文件不会恢复；`/fork <轮次>` 传该轮之后第一条用户输入的 seq，没有时传 None；`/export [markdown\|jsonl] [path]` |

## 文件布局

```text
session/
├── fork.py         # 新增：fork_session、fork_title、边界校验、复制规则
├── export.py       # 新增：ExportFormat、EXPORT_MAX_BYTES、export_markdown、export_jsonl
├── __init__.py     # 导出 fork_session、ExportFormat、EXPORT_MAX_BYTES、export_markdown、export_jsonl
├── records.py      # session_params(records)：resume、fork、export 共用的参数推导（Session）
├── jsonl_store.py  # delete 加锁检查；open 检查 st_nlink（Session）
└── session.py      # run.started 后 sync（Session）
engine/engine.py       # Engine.delete（Engine）
storage/projected.py   # delete 在内层 NotFound 时清除投影行（存储设计）
```

括号中是该改动的权威文档。

删除：无。

## 测试要点

单元测试用 `JsonlSessionStore(tmp_path)` 与 `FunctionModel` 装配真实 `Session`，经公共接口断言；涉及投影的用临时 SQLite 文件上的 `ProjectedSessionStore`（存储设计的测试方式）。

fork（`tests/unit/session/test_fork.py`）：

- 正常：三轮对话后 `fork(before=第三条用户输入的 seq)`，新会话记录为头记录加前两轮的 `message`，没有运行记录；resume 新会话继续一轮，原会话的记录逐字节不变；原会话再继续一轮，新会话不变（两者各自独立）。
- 正常：`before=None` 复制全部消息；原会话有 `session.updated(model=, model_settings=, title=)` 时新头记录的 `model` 为当前模型，新会话有一条参数相同的 `session.updated`。
- 边界（checkpoint 之前与之后）：原会话在第二轮后 compaction（`first_kept = k`），第三轮后裁剪。`before` 取第二轮之后的用户输入时，新会话有该 `compaction`、没有 `prune`；取第二轮之前的用户输入时两者都没有。两种情况下，新会话 resume 后的 `build()` 与"以前缀历史、前缀中最后一条 checkpoint 和水位直接构造的 ContextManager"的 `build()` 用 `ModelMessagesTypeAdapter.dump_json` 比较逐字节相同。
- 边界：含图片与 thinking 签名的消息复制后与原消息相等；原会话只有头记录；运行中（`FunctionModel` 阻塞在 `asyncio.Event` 上）以整数边界 fork 成功。
- 非法输入：`before` 为头记录、`ModelResponse`、含 `ToolReturnPart` 的请求、越界值时抛 `InvalidParameterError` 且没有新会话文件；最后一条运行记录是 `run.started` 时 `before=None` 抛 `RunBusyError`；不存在的 id 抛 `SessionNotFoundError`。
- 下游失败：`store.create` 返回的 writer 在第 N 条 `append` 时抛错，新会话文件被删除、原会话不变。
- 取消：在复制途中（让出点）取消，新会话文件被删除、锁已释放。
- 标题：`fork_title` 对 `修复登录`、`修复登录 (fork)`、`修复登录 (fork 2)`、`a (fork) (fork)`、`(fork)`、79 个字符的标题分别得到 `修复登录 (fork)`、`修复登录 (fork 2)`、`修复登录 (fork 3)`、`a (fork) (fork 2)`、`(fork) (fork)`、不超过 80 字符且以 ` (fork)` 结尾的标题；原会话没有标题时新会话没有 `session.updated`（模型与 effort 也未变时）。
- 投影：经 `ProjectedSessionStore` fork 后 `get_session(new)` 的 `title` 为 `fork_title(原标题)`、`run_status is None`、`usage` 等于前缀中全部 `ModelResponse.usage` 与 `checkpoint.usage` 之和、排在 `list_sessions` 第一位。

rewind（同一文件，按 Client 的组合方式调用）：

- `fork(before=seq)` 后 resume 新会话提问，`FunctionModel` 收到的消息中没有被回退的那条输入及其之后的任何内容；被回退的输入恰是原会话中 `seq` 那条记录的内容（Client 回填用）。
- 回退到 compaction 之前与之后：同上面的 checkpoint 边界用例，另断言回退到 compaction 之前时摘要文本不在请求中。

export（`tests/unit/session/test_export.py`）：

- 快照：一个夹具会话（用户文本、图片输入、`read` 成功、`bash` 失败、无效参数重试、未配对调用、一次 compaction、一次失败运行、一次模型切换、带签名的 thinking）的 `export_markdown` 与 `tests/unit/session/snapshots/export.md` 完全相同；`export_jsonl` 每行能被 `RECORD.validate_json` 校验，行数与 seq 与原记录一致，全文不含 `signature`、`provider_details`、`provider_response_id`、`vendor_metadata`，但含 `usage` 与图片的 base64。
- 边界：只有头记录、没有标题（标题行为 id）；不在 `tools` 中的工具只显示名称；执行目录已删除仍能导出。

delete（`tests/unit/engine/test_delete.py`、`tests/unit/session/test_jsonl_store.py`）：

- 正常：经 `ProjectedSessionStore` 删除空闲会话后，`list_sessions` 不含它、`store.ids()` 不含它、`recover()` 不报错也不重建它，队列行被级联删除；已打开会话被删除时订阅以 `session_closed` 结束。
- 非法输入：不存在的 id 抛 `SessionNotFoundError`。
- 并发：运行中删除抛 `RunBusyError` 且文件与投影都在；另一个进程持有锁（子进程 `flock`）时抛 `SessionLockedError` 且文件仍在；删除与 `open` 并发时 `open` 得到 `SessionNotFoundError`，不会写入已删除的文件。
- 下游失败：只剩投影行（文件已手工删除）时 `delete` 清除投影行并抛 `SessionNotFoundError`。
- fork 出的会话在原会话删除后仍能 resume 与导出。

列表：`run.started` 写入后、第一次模型响应之前（`FunctionModel` 阻塞），`get_session(id).run_status == "running"`；两个执行目录各有会话时，传 `cwd` 只返回该目录的会话（子目录的会话不在其中），不传 `cwd` 返回两者；`cwd` 过滤对 Client 传入的未 resolve 路径（含 `..`、符号链接）生效。

`make test-live`（`tests/live/test_session_ops.py`，真实模型，经 `Session` 与 `fork_session`）：

- fork：第一轮告诉模型代号 A，第二轮告诉它代号 B；在第二轮之前 fork，在分支上问"我告诉过你哪些代号"，回答含 A、不含 B；原会话上同样提问，回答含 A 和 B。
- rewind：第一轮告诉模型代号 A，第二轮告诉它代号 C；rewind 到第二轮之前，提交"我刚才告诉你的第二个代号是什么"，回答不含 C。

## 不做

- **rewind 回退文件**：`bash` 可以任意改动文件，只为 `write`/`edit` 做快照会让用户以为回退是完整的；Claude Code 的文件 checkpoint 同样只覆盖自己的编辑工具，并因内存增长限制为 20 个快照、SDK 模式默认关闭。claw 的执行环境不一定是本机文件系统。需要回退文件时用户使用 git。
- **fork 后的标题查重编号**：需要按标题查询全部会话；同名不影响按 id 操作，列表以最近活动时间区分。
- **按项目根或子目录匹配执行目录**：精确匹配走现成的 `(cwd, updated_at)` 索引；需要跨目录查看时用全部会话模式。
- **同一会话内的 rewind 记录与视图**：需要给"历史索引"增加被隐藏区间的语义，`first_kept`、`prune.before`、交付标记和 transcript 渲染都要跟着改；fork 以已有机制得到相同的模型可见效果。
- **fork 引用父会话而不复制**：resume、export、恢复扫描都要跨会话读取父链，删除父会话会破坏子会话；复制的代价是体积，会话文件本身已由工具输出截断控制。
- **html 导出**：没有调用方。
- **导出为可恢复的会话或导入**：没有调用方；需要备份时直接复制会话文件。
- **`session.rewind` 协议方法**：与 `session.fork(before=)` 相同。
- **全文搜索、批量删除、archive**：没有调用方；archive 不在产品范围内。
- **exec 的 list/fork/export/delete 子命令**：本机 TUI 与 App 经 daemon 使用这些操作，exec 只负责一次运行。
