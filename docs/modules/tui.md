# TUI

状态：基础版已实现（§1–§10、§16、§17：屏幕模型、条目、工具卡片与 diff、Markdown、状态行与 footer、composer、运行控制、`ello` 入口与本地文件）；扩展点及其上的功能（§11–§15：斜杠命令、补全、面板、`!` 命令、会话切换、问题面板、resume picker）与 PTY 验收（§20.2）随后实现。依赖的 Client reducer、协议 v1 与 `request_user_input` 以 [TS Client](client.md)、[协议 v1](../protocol/README.md) 与 [request_user_input](../tools/request_user_input.md) 为准；本文以"对 Client reducer 的需求"（§2）和"对其他模块的需求"（§18）表达依赖，不定义它们的类型。

`@ello/tui`（`client/packages/tui`）是本机 Coding Agent 的终端界面：执行 `ello` 后经 Launcher 连接本机 daemon、创建或恢复会话，展示流式 Markdown 回答、工具卡片与 diff，提供多行输入、运行中追加消息和中断；在此之上提供斜杠命令、`@file` 与 `$skill` 补全、`!` shell 命令、会话切换（resume、fork、rewind、new）、导出、切换模型与 effort、用量 footer 和 `request_user_input` 面板。技术栈是 React + Ink 6，状态来自 `@ello/client` 的会话 reducer。

屏幕采用三层模型：已提交的历史写进终端自己的 scrollback，Ink 的动态帧只承载实时输出和底部操作区。这样长会话不需要重新渲染历史，也不需要自己实现滚动视口；代价是已写入 scrollback 的内容不能再修改，§3 的所有规则都围绕这一点展开。

## 1. 职责与边界

`@ello/tui` 拥有：

- `ello` 命令入口：参数解析、调用 Launcher、创建或恢复会话、挂载 Ink、退出码，以及 `ello daemon` 的分派；
- 屏幕模型：scrollback 写入、live 区、dock，以及动态帧行数预算；
- Transcript 渲染：用户消息、assistant 回答、思考、工具卡片与 diff、compaction、运行终态、错误、连接提示；
- 终端 Markdown 渲染（marked lexer + 移植自 pi 的渲染层 + remend 预处理）；
- Composer：多行编辑、grapheme 宽度、输入历史、粘贴折叠；
- 运行控制：提交 steer / follow-up、排队展示、中断与退出的按键状态机；
- 主题 token、spinner、footer 折叠与用量条目（§7.3）；
- 扩展点（§11）与挂在其上的功能：斜杠命令（§12）、前缀输入与补全（§13）、面板（§14）、会话切换（§15）；
- Client 本地文件：显示偏好与输入历史（§16.2）；`/export` 的导出文件。

不负责：

- 连接、握手、请求关联、重连退避、快照与增量合并：属于 `@ello/client`。TUI 只读 reducer 状态、调用 Client 动作，不解析协议帧；
- 斜杠命令的清单、参数与执行逻辑（命令注册表）、排序函数、rewind 目标、用量格式化与工具视图模型：属于 `@ello/client`，与 App 共用（§11.1、§5.1）；TUI 只实现 `CommandHost` 与终端界面；
- `!` 命令的执行、文件检索、skill 与模型列表：由 Server 经协议提供（§18），TUI 不自己起子进程、不遍历文件系统；
- daemon 的发现与启动：属于 Launcher（daemon 设计），TUI 入口只调用它；
- 工具展示的事实：`display`、`summary`、类型化 metadata 由后端拥有（[协议的工具渲染](../protocol/README.md#工具渲染)），TUI 不从模型文本反解析工具结果；
- Subagent 导航：Multi-Agent 设计在 dock 中增加 Agent 列表，本文只保留它在行数预算中的位置；
- 审批、权限模式、Plan、Goal、Workspace：产品范围内不做（完全信任执行）。

依赖：

```text
@ello/tui
  -> @ello/client     会话 reducer 状态、Client 动作、Launcher 的连接入口；命令目录、会话操作纯函数、工具视图模型
  -> @ello/protocol   协议方法的参数与结果类型
  -> ink、react、marked、remend、diff、cli-highlight、string-width、chalk
```

TUI 不导入 Server 代码，不读 Server 存储；与 Server 的全部交互经过 `@ello/client`。

## 2. 对 Client reducer 的需求

TUI 渲染所需的全部事实都来自 `@ello/client` 的会话 reducer。下表是 TUI 的需求，不是类型定义；字段名和形态由 Client 设计决定。TUI 内部只有一个适配模块（`state/view.ts`）读取 reducer 状态并转换为 §4 的条目，其余组件不接触 Client 类型，因此 Client 定稿前可以用适配器的 fake 开发。

| # | 需求 | TUI 的用途 |
| --- | --- | --- |
| N1 | **已提交 transcript**：有序、只追加的条目序列，每条有稳定 ID（会话记录的 `seq` 或由它派生）。快照替换时整体替换，并递增一个 epoch | scrollback 只写一次（§3.4）；epoch 变化触发重放（§3.5） |
| N2 | **用户输入条目**：文本、图片数量、交付它的 `input_ids`；能区分用户输入与系统投递（后台任务完成通知、定时任务），以及 `!` 命令记录（`metadata.shell`，§13.4） | `>` 用户行；系统投递显示为 muted 通知行；`!` 记录显示为 shell 条目 |
| N3 | **assistant 响应**：按模型请求分组的有序 part（text、thinking、tool-call），每个 part 有稳定标识和"已结束"标记；live 中的 part 提供累计文本 | 渐进提交（§3.4）：已结束的 part 立即可提交，未结束的 part 只提交稳定前缀 |
| N4 | **工具调用**：`tool_call_id`、工具名、`args`、`display {title, summary}`；结果的状态（running / ok / failed / retry / cancelled）、`summary`、`metadata`、失败时的 `{code, message}`。**回放的历史与实时事件提供同一组字段**（`display`、`summary` 由 Server 用同一入口重算） | 工具卡片在 live 与 scrollback 中使用同一视图模型（§5） |
| N5 | **模型重试**：哪个请求被丢弃、`attempt`、`delay`、错误码 | 丢弃 live 中该请求的增量，状态行显示重试（§4.6） |
| N6 | **运行状态**：idle / running、运行开始时间、终态（completed / failed / cancelled / interrupted）与失败的 `{code, message}`、本轮耗时 | 状态行、终态分隔线、Ctrl+C 状态机 |
| N7 | **待交付队列**：每项的 `input_id`、kind（steer / follow_up）、文本预览，按接收顺序；交付后移出 | live 区的排队展示（§9.2） |
| N8 | **compaction**：进行中（trigger）、完成（`tokens_before`、`tokens_after`）、失败（code、message、disabled） | live 单行提示与已提交提示 |
| N9 | **连接状态**：connected / reconnecting（第几次、下次重试时间）/ closed（原因） | 状态行与 footer 的连接提示；断线时禁止提交 |
| N10 | **会话元数据**：会话 ID、执行目录、当前模型名、Agent 定义名、标题 | 会话头、footer |
| N11 | **增量节流**：reducer 合并同一 part 的连续 delta，并以订阅回调通知变化；TUI 用 `useSyncExternalStore` 读取 | 帧率由 Ink 的 `maxFps` 控制，reducer 不需要为 TUI 定时 |
| N12 | **用量**：快照与 `usage.changed` 给出的 `SessionUsage`（`total: RunUsage`、`context {tokens, window}`），始终是最新值 | 用量 footer（§7.3） |
| N13 | **会话参数**：`SessionParams`（`model`、`model_settings.thinking`、`title`），随 `session.updated` 记录更新 | footer 的模型与 effort、模型与 effort 面板的当前项 |
| N14 | **会话记录**：已加载的 `message` 记录的 `seq`、`ModelRequest` 的 `UserPromptPart` 内容与 `metadata`；`session.updated` 记录 | rewind 目标（§12.4）、参数变更条目（§4）、空会话判断（§15.2） |
| N15 | **待应答请求**：快照的 `requests` 加 `request.opened` / `request.resolved` 事件得到的挂起列表，按创建顺序；`resolved` 带 `outcome` | 问题面板（§14.6） |

TUI 调用的 Client 动作：

| 动作 | 语义 | 调用点 |
| --- | --- | --- |
| 连接 | 经 Launcher 取得本机 daemon 连接并完成握手 | 入口 |
| 创建会话并订阅 | `cwd`（绝对路径）、缺省 Agent 与模型；返回后 reducer 开始产出状态 | 入口、`/new` |
| 切换会话 | 取消当前会话的订阅，订阅另一个会话；成功后 transcript epoch 递增（N1），失败时保持原会话 | resume picker、`/resume <id>`、`/fork`、`/rewind`、`/new`（§15） |
| 提交输入 | 文本、kind（steer / follow_up）、Client 生成的幂等 `input_id`；返回 accepted 或错误 `{code, message}` | Enter、Tab（§9.1） |
| 中断 | 中断当前运行或 `!` 命令；**返回被撤回的未交付输入**（按接收顺序） | Ctrl+C、Esc（§9.3） |
| 会话操作 | `session.list`、`session.fork`、`session.export`、`session.delete`、`session.compact`、`session.update` 的类型化调用 | §12、§14 |
| 运行 `!` 命令 | `shell.run` 返回 `ShellResult`；`delivery = "history"` 时记录已发布，`"queued"` 时 TUI 用 `text` 显示预览，直到同一 `id` 的记录到达 | §13.4 |
| 检索 | `fs.search`、`skill.list`、`model.list`、`memory.list`、`memory.read`；接受 `AbortSignal`，取消时丢弃响应 | 补全（§13）、面板（§14） |
| 应答问题 | `session.respond`（§18.3） | 问题面板 |
| 关闭 | 取消订阅并断开 | 退出 |

`server.info.default_agent` 与握手 `capabilities` 中是否含 `memory` 由 Client 在握手后读取一次并暴露给 TUI：前者是 `session.list(agent=)` 的缺省值，后者决定 `/memory` 是否可用。

"中断返回被撤回的输入"（Engine 已按此定稿）：按下 Ctrl+C 的用户想要的是"停下"，如果排队的话随即开始新一轮，等于他刚停下的事又被启动了；把它们放回输入框，用户可以改、删或原样重发。

## 3. 屏幕模型

```text
终端 scrollback（Ink <Static>，只写一次）
  会话头
  用户消息 / assistant 回答 / 思考摘要 / 工具卡片 / compaction / 终态分隔 / 错误 / 本地提示

Ink 动态帧（每帧重绘）
  live 区
    思考尾部预览（1 行）
    assistant 未提交的尾部
    运行中与未提交的工具卡片
    compaction 进行中（1 行）
    排队输入
  dock
    面板（单层，可选；§14）
    补全候选（可选；§13）
    状态行（spinner · 耗时 · 提示）
    composer（单边框）
    footer（1 行）
    [Agent 列表：Multi-Agent 设计增加]
```

层与层之间只按上表顺序排列：dock 中不插入 live 内容，Agent 列表只能出现在 footer 之后。

### 3.1 动态帧高度契约

**动态帧必须始终矮于终端高度。** Ink 6 在 `outputHeight >= stdout.rows` 时改为 `clearTerminal` + 重写全部 `Static` 历史 + 当前帧（`ink.js` 的 `onRender`）；流式输出下每帧都会整屏重绘并重写整个会话历史，表现为闪屏和 scrollback 被反复覆盖。

约束落在内容上，不落在布局上：

- 不给根 Box 或 live 区设固定 `height`：Ink 对超高的 column 不裁剪，而是把子节点压扁成非连续的行；
- 不开启 `incrementalRendering`：它的 previousLines 记账与 `Static` 输出互相打断；
- live 区按预算自行截断，文本按视觉行截断；
- dock 中所有列表有界：面板和补全候选都有 `visibleRows` 上限；footer 恒为 1 行，不换行。

`render()` 选项固定为 `{ exitOnCtrlC: false, patchConsole: false, kittyKeyboard: { mode: "auto", flags: ["disambiguateEscapeCodes"] } }`，`maxFps` 保持 Ink 缺省 30。`exitOnCtrlC: false` 让 Ctrl+C 进入 §9.4 的状态机；`patchConsole: false` 防止依赖库的 `console.*` 插进动态帧；kitty 键盘协议让支持它的终端区分 Shift+Enter 与 Enter。

### 3.2 行数账

行数账集中在一个纯函数里，所有组件从它取预算，不各自加总：

```ts
interface FrameInput {
  rows: number;            // stdout.rows
  panelRows: number;       // 面板实际行数；无面板为 0
  suggestionRows: number;  // 补全候选行数；无为 0
  composerRows: number;    // composer 可见文本行数（不含边框）
  agentListRows: number;   // 当前恒为 0；Multi-Agent 设计填写
}

interface FrameLayout {
  dockRows: number;        // panel + suggestion + 状态行 1 + composer 边框 2 + composerRows + footer 1 + agentList
  liveRows: number;        // max(0, rows - dockRows - 1)
  fits: boolean;           // dockRows <= rows - 1
}

function layoutFrame(input: FrameInput): FrameLayout;
```

- 多扣的 1 行用来满足 `frame <= rows - 1`。
- 每个 dock 组件同时导出 `xxxRowCount(props)`，测试断言它与组件实际渲染行数相等；新增 dock 元素必须同时扩展 `FrameInput` 与对应的行数函数。
- composer 可见文本行数上限为 `max(1, min(8, floor((rows - 6) / 3)))`，超出时窗口跟随光标滚动（§8.2），因此矮终端上 composer 不会吃掉 live 区。
- `fits === false`（很矮的终端加面板）是显式接受的降级：live 区为 0 行，接受整屏重绘。

live 区内部的分配（`allocateLive(liveRows, content)`，纯函数）：

1. 思考尾部预览、compaction 进行中：各 1 行；
2. assistant 尾部至少 `min(3, 剩余)` 行；
3. 排队输入：标题 1 行 + 每项 1 行，最多 3 项，超出显示 `… +N queued`；
4. 工具卡片：每张至多 4 行（headline、最多 2 行预览、间隔），从最新的开始，放不下的折叠为 `… +N running`；
5. 剩余全部给 assistant 尾部。

预算不足时按相反顺序让出：先丢旧的工具卡片，再丢排队项（只留计数行），最后才压缩 assistant 尾部到 1 行；状态行在 dock 中，不参与 live 分配。

### 3.3 Static 与提交游标

TUI 维护一个只追加的 `printed` 列表（§4 的条目），以 `<Static key={epoch} items={printed}>` 输出。条目进入 `printed` 即写入 scrollback，之后不再改变。

- 提交顺序等于 transcript 顺序：一个 live 条目只有在它之前的所有条目都已提交时才能提交。并行的工具调用中，先结束的卡片在 live 区以终态显示，等它前面的卡片结束后一起提交。
- 同一帧可以提交多个条目；条目按需在提交时渲染为字符串行（Markdown、diff 都在此时以当前宽度渲染一次）。
- `Static` 只渲染新增的条目，已提交条目不参与之后任何帧的渲染，因此每帧的工作量只与 live 内容成正比，与会话长度无关。

### 3.4 渐进提交

assistant 文本不等整个响应结束才进入 scrollback：

- 一个 text part 的累计文本按 marked lexer 的顶层 token 切分。**除最后一个非空白 token 之外的 token 都是稳定的**，在行边界处提交为一个 `assistant` 条目（首块带 `●`，后续块只缩进）；最后一个 token 留在 live 区作为尾部，随 delta 重新渲染。
- 表格因此自然保持在尾部，直到后面出现新的块；表格逐行增长引起的列宽变化只发生在 live 区。
- part 结束（N3）时尾部按完整文本渲染（不经 remend）并提交。
- 链接引用定义（`[x]: url`）只出现在文本末尾之前时会影响已提交块的解析结果；这种情况忽略，提交后的块不再重排。
- 思考 part 不渐进提交：live 区只显示 1 行尾部预览，part 结束后提交 1 行摘要（§4.4）。
- 工具卡片在结果到达后成为可提交条目（受上面的顺序约束）。

渐进提交保证 24 行终端上的长回答也能在 scrollback 中从头阅读，同时把每帧的 lex 与渲染限制在最后一个块。

### 3.5 重置与尺寸变化

**重置**：以下情况清屏并重放已提交历史：

- reducer 的 transcript epoch 变化（快照替换：首次订阅之外的重新订阅、重连后的快照）；
- 主题切换（`/theme`，§11.5）。

重置步骤固定：写 `\x1b[2J\x1b[3J\x1b[H` 清屏和 scrollback → 用新状态重建 `printed`（全部已提交条目一次性渲染）→ 递增 `Static` 的 key。每个递增 key 的位置都必须先清 scrollback，否则终端中会留下两份历史。重放耗时与会话长度成正比，只在重置时发生一次。

**尺寸变化**：订阅 stdout `resize`，`columns` 或 `rows` 为 0 时视为无效值不更新。

- 宽度变化：live 区与 dock 立即按新宽度重新布局；已写入 scrollback 的内容保持原宽度，不重放。终端自身对旧行的重排行为不在 TUI 控制范围内。
- 高度变化：重新计算 §3.2 的行数账。

### 3.6 性能保证

- 每帧渲染量 = live 内容 + dock，与已提交历史的长度无关（§3.3）。验收以"渲染计数"衡量：2000 个已提交条目的会话中，一帧流式更新不调用任何已提交条目的 Markdown 或 diff 渲染。
- live 区 Markdown 每帧只 lex 当前尾部块（§3.4）；不做缓存，需要时以 profiling 数据为依据再加。
- 帧率上限为 Ink 的 30 fps；spinner 每 80 ms 一帧，只改变一个字符，不改变帧的行数。
- 不闪烁：动态帧始终矮于终端高度（§3.1）；spinner、计时和流式更新都不改变 dock 的行数；只有 epoch 变化或主题切换会清屏。

## 4. Transcript 条目

`state/view.ts` 把 reducer 状态转换为以下条目（TUI 私有类型，判别字段 `kind`）。每个条目有稳定 `key`（由 N1 的 ID 派生，渐进提交的块追加块序号）。

| kind | 来源 | scrollback 渲染 |
| --- | --- | --- |
| `header` | N10，会话开始时 | 圆角边框：`Ello` + 版本；`cwd`、模型、Agent、会话 ID 短码各一行 |
| `user` | N2 | 首行 `> `，后续行缩进 2 列；图片附加 `[image ×N]`；超过 20 行时显示前 20 行和 `… +N lines` |
| `notice-input` | N2 中的系统投递 | muted `◦ <首行预览>`（如后台任务完成通知） |
| `assistant` | N3 text part 的稳定块或尾部 | 首块 `● ` 后接 Markdown，其余块和续行缩进 2 列 |
| `thinking` | N3 thinking part 结束 | muted 单行：`✻ Thought · N lines` |
| `tool` | N4 | 工具卡片（§5） |
| `compaction` | N8 | 完成：`◦ Context compacted · 48.2k → 9.1k tokens`；失败：warning 色 `! Compaction failed: <message> (<code>)`，`disabled` 时追加 `· auto compaction off` |
| `retry` | N5 | 被丢弃的请求已有内容提交到 scrollback 时：muted `↻ Request retried (attempt N); output above was discarded` |
| `run-end` | N6 | completed：muted 分隔线 `─ Worked for 1m 12s ─`；cancelled：`■ Interrupted`；failed：error 色 `✗ <message> (<code>)`；interrupted（daemon 恢复修补）：warning 色 `! Run was interrupted (server restarted)` |
| `shell` | 记录中 `input_ids` 为 `shell:<id>` 的 part（`metadata.shell[id]` 给出命令与退出码；空闲时一条记录只含这一个 part，运行中与 steer 同批交付，§13.4） | 与 `bash` 卡片同一渲染：headline `! <command>`，非零退出时加 ` · exit code N`；body 为 stdout 前 6 个非空行加 stderr（error 色），共用 6 行预算 |
| `param` | N14 中模型或 effort 与上一条生效值不同的 `session.updated` 记录 | muted `◦ Model: <model>`、`◦ Effort: <level>`（`default` 写作 `default (<档案值>)`，档案值未知时只写 `default`）；只改标题时不产生条目 |
| `output` | TUI 命令的结果（`/memory` 选中的条目，经 `host.showDocument`） | 标题行（accent 色）加 Markdown 正文；属于本地条目，重放时不保留 |
| `local` | TUI 自身 | 未发送的输入、退出提示、连接恢复、命令结果等本地提示，muted 或 error 色单行 |

规则：

- **思考**：默认折叠。live 区显示 1 行尾部预览（`✻ ` + 最后一个视觉行，前面截断时以 `…` 开头）；结束后只提交摘要行，scrollback 中不出现思考全文。
- **assistant 首块**：同一模型请求的第一个 text 块带 `●`；工具调用之后的新 text part 再次带 `●`。
- **重试**（N5）：被丢弃请求在 live 中的内容立即移除；已经渐进提交的部分不能撤回，提交一条 `retry` 条目说明。状态行显示 `↻ Retrying in 4s (attempt 2) · <code>`。
- **连接**（N9）：reconnecting 期间状态行显示 `⚠ Reconnecting… (attempt N)`，composer 保持可编辑；恢复后如果 epoch 变化按 §3.5 重放，然后提交 `local` 条目 `◦ Reconnected`。closed 时提交 error 条目并保持 TUI 可退出。
- **本地条目**（`local`、`output`）不属于 transcript，重放时不保留；它们只记录本次 TUI 进程中发生的事。会话切换（§15）时它们随整个 scrollback 一起被清除。
- **参数变更**来自记录而不是命令的本地回显：其他 Client 切换模型、重连后的重放都能看到同一行。会话第一条 `session.updated` 与头记录的模型比较；fork 出的会话第一条记录（复制原会话参数）不产生条目，因为会话头已显示当前模型。
- 所有文案为英文，与工具名、模型输出和终端习惯一致。

视觉层级只用三档：正常色是内容，muted 是元数据（时间、路径的目录部分、提示），accent 只给此刻的焦点（选中项、命中字符、标题）；成功、失败、警告色只染 glyph 和紧跟的一个短词，不染整行。transcript 中每个回合之间空一行，正文统一从第 3 列开始，glyph 落在第 1 列：扫一眼左边缘就能分清谁在说话、哪里出了错。状态变化只改字符和颜色，不改行数，因此不会抖动。

glyph 统一定义在 `theme/glyphs.ts`：

| 用途 | glyph | 说明 |
| --- | --- | --- |
| 用户 | `>` | |
| assistant | `●` | 所有平台一致；不用 `⏺`（部分字体按 emoji 宽度渲染，导致布局抖动） |
| 工具成功 / 失败 / 取消 | `✓` / `✗` / `■` | 状态同时以文字体现（§5.1），不只依赖颜色 |
| 工具参数重试 | `↻` | |
| 思考 | `✻` | |
| 系统提示 | `◦` | |
| 警告 | `!` / `⚠` | |

## 5. 工具卡片与 diff

### 5.1 视图模型

工具展示的语义由 `@ello/client` 的纯函数 `toolView(call)` 决定，TUI 与 App 共用；`ToolView` 的字段与状态规则见 [TS Client 的工具视图模型](client.md#工具视图模型)。

`builtin` 为 null 即走通用渲染；校验只在这里做一次，TUI 与 App 都不再调用 `BuiltinTools` 的类型守卫。`tools/card.ts` 的 `toolCard(view, width)` 在 `ToolView` 之上只做终端排版，live 与 scrollback 共用：

```ts
interface ToolCardModel {
  status: ToolView["status"];
  title: string;              // view.title，如 "Edit"；shell 条目为 "!"
  subject: string;            // view.subject，如 "src/app.py"
  summary: string | null;     // view.summary，如 "+3 -1"、"exit code 1"
  body: ToolBody | null;      // 由 view.builtin 或 view.error 按 §5.2 生成
}

type ToolBody =
  | { kind: "diff"; hunks: DiffHunk[] }
  | { kind: "preview"; lines: string[]; stream: "stdout" | "stderr" | "content"; omitted: number }
  | { kind: "error"; message: string; code: string };
```

headline 为一行：`<glyph> <Title> <subject> · <summary>`。`subject` 超出宽度时中间截断（`src/…/very_long.py`），`summary` 不截断；宽度仍不够时先丢 `summary`。状态文字：running 显示 spinner，ok 显示 `✓`，failed 显示 `✗` 加 summary 中的错误，retry 显示 `↻ invalid arguments, retrying`，cancelled 显示 `■ cancelled`。

富渲染只在 `view.builtin` 非 null 时进行；未知工具、校验失败、retry、failed 一律走通用渲染（`display`、`summary`、状态），永不报错。TUI 不手写结构判断。

### 5.2 按工具渲染

| 工具 | subject | summary | body（scrollback） |
| --- | --- | --- | --- |
| `read` | 路径（`· lines a-b`） | `N lines` / `image, N bytes` | 无 |
| `write` | 路径 | `created, N lines` / `+a -r` | 覆盖：diff；新建：`args.content` 前 8 行带行号，`omitted` 计余下行数 |
| `edit` | 路径 | `+a -r` | diff |
| `glob` | 模式（`in <path>`） | `N files` | 无 |
| `grep` | `"<pattern>"`（附路径与模式） | `N files` / `N matches in M files` | 无 |
| `bash` | 命令（多行合并为一行） | 前台：`exit code N`（非零时）；后台：`background · <task_id>` | stdout 前 6 个非空行，stderr 跟在后面以 error 色显示，共用 6 行预算；`omitted` 计余下行数 |
| `run_code`（[Code Mode](code-mode.md)） | 程序首行 | `N tool calls` / `raised <异常>` / `timed out after Ns` / `worker failed` | 嵌套调用各一行 headline（按各自工具名渲染，最多 8 行，`omitted` 计余下行数）；实时阶段按 `tool.called` 的 `parent` 把嵌套卡片挂在父卡片下 |
| `task_status`、`task_wait`、`task_cancel`、`skill` 及其他 | 通用 | 通用 | 无 |

- failed：body 为 `{kind: "error"}`，显示 error 色的 message 和 muted 的 code。
- live 中运行的卡片只显示 headline（spinner）；`bash` 运行中不显示输出（协议目前没有工具输出增量）。卡片在 live 中以终态显示时按 scrollback 的样式渲染，但 body 至多 2 行。
- 新增内置工具的富渲染只需在 `tools/` 下增加一个渲染函数并登记到 `toolCard` 的分派表；未登记的工具自动走通用渲染。
- `shell` 条目（§4）复用 `bash.ts` 的 body 渲染，headline 的 title 为 `!`。`metadata.shell[id]` 带 `stdout`、`stderr` 时按两个流渲染；只有 `command`、`exit_code` 时（协议 v1 当前形态）body 为该 part 文本去掉首行说明与 `$ <command>` 行后的前 6 个非空行，muted 原样显示（§18.1）。

### 5.3 Diff

edit 与 write 的 `patch` 是 `DiffHunk` 列表（`old_start`、`old_lines`、`new_start`、`new_lines`、带 ` `/`-`/`+` 前缀的 `lines`，见 [edit](../tools/edit.md#输出)）。`tools/diff.ts` 渲染为：

```text
  12 12   for item in items:
  13    -     total += item.price
     13 +     total += item.price * item.quantity
  14 14   return total
  ⋯
```

- 双行号 gutter：旧行号、新行号各占 `max(位数)` 列，删除行只有旧行号，新增行只有新行号；gutter 为 muted 色。
- 整行颜色：新增行 `diffAdded`，删除行 `diffRemoved`，上下文行 `diffContext`。
- **词级高亮**：一个 hunk 内，连续的删除行与紧随其后的新增行数量相等时，逐行配对，用 `diff` 包的 `diffWords` 计算行内差异，改动的词以反色（inverse）标出；首个改动片段的前导空白不反色，避免缩进被高亮。数量不等的块只做整行着色。
- hunk 之间显示 muted 的 `⋯`；不显示 `@@` 头和文件头（路径已在 headline 中）。
- 一张卡片的 diff 最多 40 行，超出显示 `… +N lines`。
- 制表符展开为 4 个空格；长行在 gutter 之后折行，续行的 gutter 留空。

## 6. Markdown

`markdown/` 移植 pi 的终端 Markdown 渲染层（`pi/packages/tui/src/components/markdown.ts`，MIT，文件头保留出处与许可声明），输入 Markdown 文本和宽度，输出带 ANSI 样式、已按宽度折行的字符串行；组件以 `<Text>` 逐行输出。

### 6.1 管线

```text
文本
  -> 流式尾部：remend(text)            补全未闭合的行内语法（粗体、斜体、行内代码、链接、删除线）
  -> marked.lexer(text)               严格删除线 tokenizer：只有 ~~x~~ 是删除线，单个 ~ 保持原样
  -> trimPartialClosingFences(tokens) 流式尾部的代码块围栏只到达一半时裁掉，避免代码块收缩闪烁
  -> renderTokens(tokens, width, theme)  ANSI 行
  -> wrapAnsi(line, width)            按 string-width 折行，样式跨行延续
```

- remend 和 `trimPartialClosingFences` 只作用于 live 尾部；已结束的 part 按原文渲染，模型确实写错的语法按原样显示。
- 宽度计算统一使用 `string-width`（与 Ink 一致）；pi 的 `visibleWidth`/`wrapTextWithAnsi` 移植时替换为基于 `string-width` 的实现，避免 TUI 折出的行被 Ink 再次折行。
- 内容宽度 = `columns - 2`（`●` 与缩进）。

### 6.2 元素

| 元素 | 渲染 |
| --- | --- |
| 标题 | h1 粗体下划线，h2 粗体 `markdownHeading` 色，h3+ 粗体；不显示 `#` |
| 粗体 / 斜体 / 删除线 | 对应 SGR 样式 |
| 行内代码 | `markdownCode` 色，不加反引号 |
| 代码块 | 首尾 muted 围栏行（含语言名），代码缩进 2 列，`cli-highlight` 按 `syntax*` token 着色；语言未知或高亮失败时用 `markdownCode` 单色 |
| 列表 | 无序按层级 `•` `◦` `▪`；有序保留原编号；任务列表 `☐` / `☑`；嵌套每级缩进 2 列 |
| 引用 | 每行前缀 muted `│ `，内容 `markdownQuote` 色 |
| 表格 | 边框字符 `┌─┬─┐`；列宽按自然宽度，超出时按比例收缩、单元格内折行；一列也放不下时退化为每行 `表头: 值` 的列表 |
| 链接 | 文字 `markdownLink` 色下划线；URL 与文字不同时追加 muted ` (url)` |
| 图片 | `[image: alt]` |
| 分隔线 | muted `─` × `min(width, 80)` |
| HTML | 原文显示 |

CJK：`**粗体**` 紧贴中文字符时按 CommonMark 规则仍能识别；紧贴中文标点（如 `**“引号”**中文`）的情况按 marked 的结果显示，不做额外修正。

## 7. 状态行、spinner 与 footer

### 7.1 状态行

状态行固定 1 行，位于 composer 上方，idle 时显示空行（保持 dock 行数不变）：

| 状态 | 内容 |
| --- | --- |
| running | `<spinner> Working · 12s · esc to interrupt` |
| 中断中 | `<spinner> Interrupting…` |
| 重试 | `<spinner> Retrying in 4s (attempt 2) · <code>` |
| compaction | `<spinner> Compacting context…` |
| 重连 | `⚠ Reconnecting… (attempt N)` |
| 停滞 | running 且 30 s 没有任何事件：在耗时后追加 warning 色 `· no output for 45s` |
| `!` 命令（本 TUI 发起、会话空闲） | `<spinner> ! <command>（中间截断）· 3s · esc to stop`；运行中发起的命令显示在队列里（§13.4） |
| 等待回答 | 运行中且问题面板打开：`<spinner> Waiting for your answer · 1m 3s`（计时从请求创建开始） |
| TUI 命令执行中 | `<spinner> Forking…`、`Exporting…`、`Opening <标题>…` 等，文案为命令标题（§12.2） |

优先级：重连 > TUI 命令执行中 > 中断中 > 重试 > compaction > 等待回答 > `!` 命令 > running。

### 7.2 Spinner

- 帧：`· ✢ ✱ ✶ ✻ ✽` 正序再倒序循环，80 ms 一帧。字形由小到大再收回，读起来像呼吸：告诉用户"还在工作"，又不像旋转的指针那样抢视线；全程只占一格，状态行的文字不会随帧左右挪动。不用 `✳`，它被 `string-width` 判为宽度 2，会造成抖动。帧序列中每个字符的 `string-width` 必须为 1，由测试保证。
- 时钟：一个全局 `useTicker(intervalMs | null)`，只有存在 running 状态时运行；idle 时不产生任何重绘。
- **reduced motion**：`reduced_motion = true`（§16.2）时不运行帧动画，spinner 位置显示静态 `●`，计时每秒更新一次。Ink 屏幕阅读器模式（`INK_SCREEN_READER=true`）下同样按 reduced motion 处理。

### 7.3 Footer

footer 恒为 1 行：每个条目有优先级和若干候选文本（从完整到最短），按宽度选择能完整放下的组合，**不截断出半个词**。窄终端里少显示一项，比显示四项都被截成 `deepse…` 更容易读：用户看到的每个字段都是完整的、可信的。

```ts
interface FooterItem {
  id: string;
  side: "left" | "right";
  priority: number;          // 越小越重要
  variants: string[];        // 从完整到最短；全部放不下时整项丢弃
  tone?: ThemeToken;
}
```

TUI 提供的条目（含用量条目，数据来自 N12、N13 与 `model.list` 的缓存）：

| id | side | priority | variants |
| --- | --- | --- | --- |
| `transient` | left | 0 | `ctrl+c again to exit` 等一次性提示（1.5 s 后消失） |
| `connection` | left | 1 | `reconnecting…` / `offline` |
| `hint` | left | 4 | idle：`? for shortcuts`；running：`tab to queue · esc to interrupt`、`tab to queue`；composer 以 `!` 开头：`enter to run in <cwd 目录名>`；补全候选打开：`tab to accept · esc to dismiss` |
| `model` | right | 2 | `<模型> · <effort>`、`<去掉 provider 前缀的模型> · <effort>`、`<去掉前缀的模型>` |
| `context` | right | 3 | `ctx 42% (84k/200k)`、`ctx 42%`；`window` 为 null 时 `ctx 84k`。≥ 80% 为 warning 色，≥ 95% 为 error 色 |
| `cache` | right | 5 | `cache 87%`；`total.input_tokens` 为 0 时不显示 |
| `tokens` | right | 6 | `↑1.2M ↓34k`、`↑1.2M` |
| `agent` | right | 7 | 非缺省 Agent 定义名时显示 |
| `cwd` | right | 8 | 执行目录（`~` 缩写）、目录名 |

- `<effort>`：`params.model_settings.thinking` 非 null 时为它的取值（`false` 写作 `off`）；为 null 时为当前模型档案的 `reasoning_effort`（`model.list` 中能找到时），否则省略 `· <effort>`。
- `cache` = `cache_read_tokens / input_tokens`（Pydantic AI 的 `input_tokens` 已含 cache 读写，见 [Engine 用量](engine.md#用量)），四舍五入为整数百分比。
- `context` = `context.tokens / context.window`，四舍五入为整数百分比，超过 100 时如实显示。
- token 数格式化：`< 1000` 原样；`< 1M` 为 `12.3k`（≥ 100k 时不带小数）；其余为 `1.2M`。格式化函数与比例计算来自 `@ello/client`（§12.1），App 显示同一组数字。
- 用量条目在快照到达前不显示；每次 `usage.changed` 后更新，不在 TUI 内插值或累加。

折叠算法（`footer/layout.ts`，纯函数）：从"全部条目取完整文本"开始；放不下时按 priority 从大到小，依次先换用该条目的下一个较短文本，用尽后丢弃该条目，直到左右两侧加最少 2 列间隔能放进 `columns`。左侧靠左，右侧靠右。结果确定，只依赖条目和宽度。

## 8. Composer

### 8.1 缓冲区与布局

`composer/buffer.ts` 管理多行文本和光标（UTF-16 offset），不使用 Ink `TextInput`。视觉布局由 `text/layout.ts` 生成：

```ts
interface VisualRow { logicalLine: number; startOffset: number; endOffset: number; displayWidth: number }
interface TextLayout { rows: VisualRow[]; cursorRow: number; cursorColumn: number }
function layoutText(text: string, cursor: number, width: number): TextLayout;
```

- 用 `Intl.Segmenter` 按 grapheme 遍历，宽度用 `string-width`；加入下一个 grapheme 会超出宽度时换到新视觉行，宽字符不跨行拆开。
- 文本恰好占满一行且光标在末尾时，为光标保留下一视觉行；其他情况不生成空行。
- 左右移动、Backspace、Delete 都以 grapheme 为单位；上下移动在视觉行之间进行并保持目标显示列。
- 渲染、上下移动、行数计算读同一个 `TextLayout`。
- 文本宽度 = `columns - 4`（边框 2 + 左右 padding 各 1）`- 2`（`› ` 提示符），作为显式参数同时传给布局和渲染。

### 8.2 渲染

- 单边框（圆角，`border` 色；面板打开时 `borderActive`），首行前缀 accent 色 `› `，续行缩进 2 列。
- **shell 模式**：缓冲区首字符为 `!` 时提示符 `›` 换成 warning 色 `!`，边框不变（§13.4）；缓冲区内容不变，删除 `!` 即退出 shell 模式。
- 空输入显示 muted 占位：idle `Ask anything · / for commands`；running `Steer the current run, or tab to queue`。
- 可见文本行数上限见 §3.2；超出时窗口跟随光标，窗口外的行不渲染。
- **IME**：用 Ink `useCursor` 把终端真实光标放到 composer 光标处，输入法候选窗随之定位。光标的 y 坐标由 `layoutFrame` 的结果和 live 区实际渲染行数算出（live 区返回实际行数，不用预算值）。
- mouse tracking 转义序列不写入缓冲区。

### 8.3 粘贴

Ink 把一次 stdin 读取作为一次 `useInput` 回调；回调中的 `input` 长度大于 1 时按粘贴处理：

- `\r\n`、`\r` 统一为 `\n` 后原样插入，**粘贴中的换行不触发提交**；
- 单次粘贴超过 800 个字符或 10 行时，插入占位符 `[Pasted #N · 42 lines]`（单行时 `· 1.2k chars`），原文保存在缓冲区的粘贴表中；占位符作为整体参与光标移动和删除（Backspace 一次删除整个占位符）；
- 同一次粘贴被终端拆成多个读取块时，相邻的块（间隔 < 30 ms 且无按键）合并为一次粘贴再判断阈值；
- 提交时按序号展开占位符；历史中保存展开后的文本。

### 8.4 输入历史

- 提交成功的文本（展开后，去掉首尾空白）追加到历史；与上一条相同时不重复追加。
- `↑`：光标在第一个视觉行（或输入为空）时取上一条历史；`↓`：浏览历史且光标在最后一个视觉行时取下一条，越过最新一条时恢复浏览前的草稿。
- Ctrl+C 清空的非空草稿同样追加到历史，便于 `↑` 找回。
- 历史持久化在 `ELLO_HOME/tui/history.jsonl`，每行 `{"text": "...", "cwd": "..."}`，最多保留 500 条；读取时只取当前执行目录的条目。文件损坏的行跳过。

## 9. 运行控制

### 9.1 提交路由

Enter 提交时按顺序判断：

1. 去掉首尾空白后为空：不做任何事；
2. 补全候选打开且 provider 的接受方式为"接受并执行"（§13.1）：先接受候选，再继续下面的判断；
3. 命中命令（§12）：交给命令执行；没有命中的 `/xxx` 按普通输入发送；
4. 首字符为 `!`：交给 `!` 命令（§13.4），不作为模型输入发送；
5. 连接不是 connected：不发送，保留文本，提交 `local` 条目 `✗ Not connected; message kept in the input`；
6. 发送 `submit(text, kind)`：idle 时 kind 为 `steer`（启动新一轮，Engine 对两种 kind 在空闲时处理相同）；running 时 Enter 为 `steer`，**Tab 为 `follow_up`**。`input_id` 由 TUI 生成（`uuid` v4），同一次提交的重试复用同一 ID。

命令与 `!` 命令同样写入输入历史（原文，含 `/`、`!`），`↑` 可以找回。

提交请求发出后立即清空 composer 并写历史；请求返回错误时，如果 composer 仍为空则把文本放回，否则只提交 `local` 条目 `✗ Not sent: <message> (<code>)`，并把原文追加到历史。

### 9.2 排队展示

running 时，N7 的待交付项显示在 live 区：

```text
  Queued
  › also check the refresh token path            steer
  › then update the docs                         next turn
  … +2 queued
```

steer 标注 `steer`（在下一次模型请求前交付），follow_up 标注 `next turn`。交付后该项移出队列，对应的用户消息出现在 transcript 中。idle 时队列不渲染（提交到开始运行之间的瞬时状态不闪现）。

### 9.3 中断

running，或本 TUI 有 `!` 命令在执行时，Ctrl+C 或 Esc（无面板时）调用 `session.interrupt`：本 TUI 有 `!` 命令在执行时不带 `run_id`（运行与命令一起停下），否则带当前 `run_id`，避免误停已经开始的下一轮（§13.4）。中断是最高频的"出错后回来"的操作，每一步都要让用户确定发生了什么：

- 按下的同一帧状态行切换为 `Interrupting…`，再次按下不重复发送；
- 中断返回的被撤回输入（§2）按接收顺序以空行连接，放到 composer 当前草稿之前，光标置于末尾，并提交 `◦ 2 queued messages returned to the input`：输入框突然多出文字时用户知道它从哪来；
- 运行终态到达后提交 `run-end` 条目 `■ Interrupted`；
- 已经交付给模型的输入不放回（它们已在 transcript 中）。

### 9.4 Ctrl+C 状态机

| 状态 | Ctrl+C |
| --- | --- |
| 问题面板打开（§14.6） | 中断运行（同 Esc）；面板随请求被取消而关闭 |
| 其他面板打开 | 关闭面板（同 Esc） |
| running，或有 `!` 命令在执行 | 中断（§9.3）；中断中再按无效果 |
| idle，composer 非空 | 清空 composer（草稿进历史） |
| idle，composer 为空 | footer 显示 `ctrl+c again to exit`；1.5 s 内再按一次退出，超时后恢复 |

退出：空会话先按 §15.2 删除；取消订阅并关闭连接，Ink unmount，然后在终端打印 muted 的 `Session <id> · resume with ello -r <id>` 一行（空会话不打印），退出码 0。运行中的任务由 daemon 继续执行，TUI 退出不中断它（只能从 idle 退出，因此正常路径下没有运行中的任务；连接断开时允许退出）。

## 10. 快捷键

| 按键 | 行为 |
| --- | --- |
| `Enter` | 提交；running 时作为 steer |
| `Tab` | running 时作为 follow-up 提交；有补全候选时接受候选 |
| `Shift+Enter`、`Ctrl+J`、行尾 `\` + `Enter` | 插入换行（`Shift+Enter` 依赖 kitty 键盘协议；`Ctrl+J` 在所有终端可用；`\` 续行时移除行尾 `\`） |
| `←` / `→` | 按 grapheme 移动 |
| `↑` / `↓` | 补全候选 > 多行视觉行 > 输入历史 |
| `Ctrl+A` / `Ctrl+E` | 当前逻辑行行首 / 行尾 |
| `Ctrl+K` / `Ctrl+U` | 删除到行尾 / 删除到行首 |
| `Ctrl+W` | 删除光标前一个词 |
| `Backspace` / `Delete` | 按 grapheme（粘贴占位符整体）删除 |
| `Ctrl+C` | §9.4 |
| `Esc` | 关闭补全候选；否则关闭面板（问题面板为中断）；无面板且 running 或有 `!` 命令在执行时中断；否则无效果 |
| `?` | composer 为空时打开帮助面板（§14.1） |
| `/`、`@`、`$`、`!` | 在相应位置输入时触发命令、文件、skill 补全或 shell 模式（§13） |

面板内的按键见 §14 的公共规则；帮助面板列出本表与命令表。Esc 的含义始终是"退一步"：先收起最近打开的东西，没有可收起的才停下运行，用户连按 Esc 不会越过他想停的那一层。

### 10.1 macOS 终端中的实际按键

TUI 的按键按终端惯例以 `Ctrl` 表述；macOS 上 `Ctrl` 就是键盘上的 control 键，不是 Command。Command（⌘）组合键被终端程序自己截获，不会到达 TUI。

| 功能 | Terminal.app | iTerm2 |
| --- | --- | --- |
| 提交 / steer | Return | Return |
| 插入换行 | `Ctrl+J`，或行尾 `\` 后 Return；Shift+Return 与 Return 相同（不支持 kitty 键盘协议），会直接提交 | `Ctrl+J`、行尾 `\`；Shift+Return 只在 Profiles → Keys 中启用 CSI u / kitty 键盘报告后可用，否则与 Return 相同 |
| follow-up、接受补全 | Tab | Tab |
| 中断、关闭面板 | Esc 或 `Ctrl+C` | 同左 |
| 行首 / 行尾 | `Ctrl+A` / `Ctrl+E` | `Ctrl+A` / `Ctrl+E` |
| 删除前一个词 | `Ctrl+W`；Option+Delete 只在"将 Option 键用作 Meta 键"开启时发送 `ESC DEL`，TUI 同样按删词处理 | `Ctrl+W`；Option+Delete 需要把 Option 设为 `Esc+` |
| 列表翻页 | 缺省键位中 Fn+↑ / Fn+↓ 滚动终端自己的回滚区，不发送给 TUI；Shift+Fn+↑ / Shift+Fn+↓ 发送 PageUp / PageDown | 以实际键位表为准；翻页不可用时用 ↑ / ↓ 或输入过滤词 |
| resume picker 切换范围 / 删除 | `Ctrl+A` / `Ctrl+D` | 同左 |

⌘← / ⌘→ 等 Command 组合键发送什么取决于终端的键位预设：发送 Home / End 或 `Ctrl+A` / `Ctrl+E` 时 TUI 都按行首 / 行尾处理，其他情况不到达 TUI。Home / End、Option+Delete 是对 `Ctrl+A` / `Ctrl+E`、`Ctrl+W` 的等价绑定；不提供其他依赖 Option 的绑定。⌘K 清除终端回滚区时 TUI 不感知，之后的输出照常写入。上表在两种终端中的表现需要人工核对（§20.3）。

## 11. 扩展点

斜杠命令、补全、面板和 footer 条目挂在以下扩展点上。它们是包内模块，不从 `@ello/tui` 导出。四个扩展点的调用方分别是 §12 的命令、§13 的三个补全 provider、§14 的面板和 §7.3 的 footer 条目。

### 11.1 命令宿主

斜杠命令的清单、参数与执行逻辑来自 `@ello/client` 的命令注册表（契约见 [TS Client 的命令注册表](client.md#命令注册表)：`CommandSpec`、`ParamSpec`、`Message`、`CommandHost`、`CommandRegistry`、`sharedCommands`）。TUI 不定义自己的命令接口，只做三件事：实现 `CommandHost`、把注册表接到 composer 的 `/` 输入上（§12）、为参数和确认提供终端界面（§14）。

```ts
// extensions/host.ts
interface TuiCommandHost extends CommandHost {
  readonly rawArgs: string;     // 当前这次斜杠调用中命令名之后的原文（/export 的路径从这里取，§12.3）
  openHelp(): void;             // /help
  setTheme(name: ThemeName): void;   // /theme（§11.5）
  exit(): void;                 // /quit
}
```

`CommandHost` 各成员在 TUI 中的实现：

| 成员 | TUI 实现 |
| --- | --- |
| `client`、`sessionId` | 当前连接与会话；`-r` 的 picker 阶段 `sessionId` 为 null |
| `newSession()` | §15.3：在当前执行目录新建并切换，沿用模型与 effort；当前会话是空会话时什么都不做 |
| `openSession(id)` | §15.1 的切换流程 |
| `pickSession()` | 打开 resume picker（§14.5） |
| `setComposer(content)` | 替换 composer 文本，原有非空草稿先写入输入历史；`content` 含图片时只放文本，并提交 `! Images from the original message are not restored`（TUI 没有图片输入） |
| `confirm(request)` | §14.4 的确认行；Enter 或 `y` 为 true，Esc 或其他键为 false；`Message` 经 `labels.ts` 渲染 |
| `saveExport(file)` | §12.3：写入本机文件，返回绝对路径 |
| `showDocument(doc)` | 提交一条 `output` 条目（标题行加 Markdown 正文） |
| `notify(message, level)` | `Message` 经 `labels.ts` 渲染后提交一条 `local` 条目（`◦` muted 或 `✗` error 色） |

- TUI 用一个 `CommandRegistry<TuiCommandHost>`：先注册 §12.1 列出的共享命令，再注册三条 TUI 自己的命令（`tui.help`、`tui.theme`、`tui.quit`）。TUI 自己的命令只负责终端外壳（帮助、配色、退出），不作用于会话，因此不进共享注册表。
- 斜杠解析与执行规则见 §12.2；命令抛出的错误提交为 error 色 `local` 条目，不退出 TUI。

### 11.2 面板宿主

```ts
interface Panel {
  id: string;
  rowCount(columns: number, rows: number): number;   // 必须与 render 的实际行数相等，且有上限
  render(props: { columns: number; theme: Theme }): React.ReactNode;
  onKey(input: string, key: Key): "handled" | "close" | "pass";
}
```

- 单层：同一时刻至多一个面板；打开新面板替换旧面板。
- 面板打开时独占键盘：按键先交给 `onKey`，返回 `"pass"` 时由宿主处理 `Esc`（关闭）和 Ctrl+C（§9.4），其他按键丢弃；composer 不接收输入但保留草稿。
- 面板的行数进入 `layoutFrame` 的 `panelRows`；不允许面板默认渲染全部候选，列表类面板使用共享的 `ui/List.tsx`（窗口化、`↑`/`↓`、`PageUp`/`PageDown`、`Home`/`End`、`n-m of N` 标签）。
- 面板可以自己处理 `Esc` 与 Ctrl+C（返回 `"handled"`），宿主只在 `"pass"` 时处理它们：问题面板借此把 `Esc` 与 Ctrl+C 定义为中断（§14.6）。
- 调用方：§14 的全部面板。

### 11.3 补全宿主

```ts
interface CompletionProvider {
  id: string;
  remote: boolean;              // true：suggest 发请求，宿主去抖；false：本地过滤，不去抖
  match(text: string, cursor: number): { from: number; to: number; query: string } | null;
  suggest(query: string, signal: AbortSignal): Promise<SuggestionList>;
}

interface SuggestionList {
  items: Suggestion[];
  empty?: string;               // items 为空时显示的 muted 行（如 "No files match \"x\""）；缺省时候选区关闭
  footnote?: string;            // 列表下方的 muted 行（如 "Showing first 50 · keep typing to narrow"）
}

interface Suggestion {
  label: string;
  dim?: [number, number];       // label 中以 muted 色显示的区间（文件路径的目录部分）
  detail?: string;              // 右侧 muted 说明
  insert: string;               // 替换 [from, to) 的文本
  matched?: number[];           // label 中命中字符的下标（UTF-16 偏移），渲染为 accent 色
  submit?: boolean;             // Enter 接受后立即按 §9.1 提交（命令 provider 用；缺省 false）
  reopen?: boolean;             // 接受后不关闭，以新的 token 重新匹配（进入目录时为 true）
}
```

宿主的规则（四个 provider 共用，用户因此只需要学一套补全手感）：

- 按注册顺序（命令参数、命令、文件、skill）找第一个 `match` 非空的 provider。
- **响应**：本地 provider 每次按键同步更新。remote provider 去抖 80 ms，文本或光标变化时以 `AbortSignal` 取消上一次查询；新结果到达前**保留上一批候选**，不清空、不闪 loading，用户看到的是列表平滑收窄。请求超过 300 ms 仍未返回时 `footnote` 位置显示 muted `Searching…`；返回后替换。
- **展示**：候选在 composer 上方，至多 6 行，超出时窗口跟随选中项并在右侧显示 `3/42`。选中项整行 `selection` 底色；命中字符 accent 色，不加粗（粗体在中文字体中常与常规体同宽同形，加粗等于没高亮）。
- **按键**：`↑`/`↓` 移动，`Tab` 接受，`Enter` 接受（`submit` 为 true 时接着提交），`Esc` 关闭候选。候选打开时 `Tab` 只接受、`↑`/`↓` 只移动候选，不触发 follow-up 或历史浏览。关闭后直到开始另一个 token 才重新打开。
- **没有候选**：有 `empty` 时显示那一行，Tab 与 Enter 落到正常行为（Enter 照常提交）；没有 `empty` 时候选区关闭。区分的原则：用户明显在找东西（`@`、`/model `）时告诉他没找到；可能只是在打字（`$HOME`、`/tmp`）时不打扰。
- **失败**：显示一行 error 色 `✗ <message>`，不抛出、不关闭 composer。
- `from`/`to` 必须落在 grapheme 边界，宿主在替换前校验。

### 11.4 Footer 注册表

`registerFooterItem(item: FooterItem)` / `updateFooterItem(id, patch)`；条目参与 §7.3 的折叠。调用方是 §7.3 表中的全部条目。

### 11.5 主题切换

`setTheme(name)` 写入 §16.2 的设置文件并按 §3.5 重置。调用方是 `/theme`（§12.1）。

## 12. 斜杠命令

### 12.1 注册的命令

composer 的斜杠命令作用于当前会话，TUI 与 App 是同一套：清单、参数、可用条件和执行逻辑都在 `@ello/client` 的 `sharedCommands` 中，TUI 只注册、展示并实现 `CommandHost`。用户在两端学到的是同一组命令，换端不需要重新学。

| slash | id | 参数 | TUI 侧的展示 |
| --- | --- | --- | --- |
| `/new`（`/clear`） | `session.new` | — | `host.newSession()`（§15.3） |
| `/resume` | `session.resume` | 可选会话 ID | 无参数打开 resume picker（§14.5） |
| `/fork` | `session.fork` | — | 切换到分叉出的会话 |
| `/rewind` | `session.rewind` | choice：rewind 目标 | 选择面板 → 确认行 → 切换并回填 |
| `/export` | `session.export` | choice：`markdown`、`jsonl` | 写本机文件（§12.3） |
| `/compact` | `session.compact` | — | 进度由 compaction 条目显示 |
| `/model` | `session.model` | choice：`model.list` 的档案 | 选择面板或参数补全 |
| `/effort` | `session.effort` | choice：`default`、`off`、`minimal`…`xhigh` | 同上 |
| `/rename` | `session.rename` | text：预填当前标题 | 单行输入面板（§14.3） |
| `/delete` | `session.delete` | — | 确认行；完成后进入新会话 |
| `/memory` | `memory.open` | choice：记忆条目 | 把选中的条目输出为 `output` 条目 |
| `/help` | `tui.help` | — | 帮助面板（§14.1） |
| `/theme` | `tui.theme` | choice：`dark`、`light` | `host.setTheme` |
| `/quit`（`/exit`） | `tui.quit` | — | §9.4 的退出流程 |

- 注册顺序就是 `/` 补全在空查询时的顺序，按日常频率排：`new`、`resume`、`model`、`effort`、`compact`、`rewind`、`fork`、`export`、`rename`、`memory`、`delete`、`help`、`theme`、`quit`。TUI 不记录使用频度：命令只有十几条，固定顺序让用户的肌肉记忆不随使用变化。
- 共享的 11 条命令、参数与可用条件以 [TS Client 的命令注册表](client.md#命令注册表)为准；上表只列 TUI 侧的展示。
- `/delete` 删除当前会话：确认文案说明不可撤销；运行中先中断再删除，与 App 相同。删除其他会话在 resume picker 中做（§14.5）。
- 不提供 `/fork <n>`：从较早的位置分叉就是 `/rewind`，同一件事只有一个入口。不提供 `/skills`：skill 的发现就在 `$` 补全里（§13.3），再开一个列表只是第二条路。
- 命令的英文标题与说明由 TUI 提供（`labels.ts`，按命令 id 索引）；共享命令产出的 `Message` 由同一文件的英文文案表渲染。测试断言 `commandIds` 与 `messageKeys` 全部有文案，缺一条即失败。

### 12.2 解析与执行

1. 行首 `/` 后到第一个空白为名称，其余去掉首尾空白为 `rawArgs`；`registry.bySlash(name)` 不命中时按普通输入发送（§9.1），因此 `/tmp/x` 这类路径不会被吞掉。
2. `spec.enabled(host)` 返回字符串时提交 `✗ <原因>`，composer 保留原文。
3. 参数：
   - 无参数：直接 `run`。
   - choice：`rawArgs` 为空时打开选择面板（§14.2）；不为空时按选项的 `value` 不区分大小写精确匹配，命中则直接 `run`，否则打开选择面板并把 `rawArgs` 预填为过滤词。打错一个字母落到"帮你筛好的列表"，而不是一行错误。
   - text：`rawArgs` 不为空时经 `validate` 后 `run`，校验失败提交 usage 行并保留原文；为空时打开单行输入面板（§14.3），预填 `initial`。
4. 进入 `run` 时清空 composer、写入输入历史；面板被 Esc 关闭时把原文放回 composer，用户回到按 Enter 之前的状态。
5. 同一时刻只执行一个命令：执行中状态行显示 `<spinner> <命令标题>…`（如 `Forking…`），再次提交命令时提示 `✗ Another command is running` 并保留文本。命令都是单次请求，不能被 Esc 取消；Esc 只关闭命令打开的面板。
6. 未连接时只有 `tui.*` 命令可以执行；其余提示 `✗ Not connected; command kept in the input` 并保留文本。
7. 运行中可以执行全部命令；Server 拒绝的（如 `/compact` 的 `B2002`）由 `enabled` 预先给出原因，没有预先判断到的 Server 错误提交 `✗ <message> (<code>)`。命令不进入 steer 队列。

### 12.3 `/export` 的文件

`/export [markdown|jsonl] [path]`。共享命令只认第一个参数（格式）；TUI 的 `saveExport` 从 `rawArgs` 取路径：

- 第一个 token 是 `markdown`、`md`、`jsonl` 之一时作为格式，其余拼回作为路径；第一个 token 不是格式时，整个 `rawArgs` 是路径，格式按扩展名（`.jsonl` 为 jsonl，其余为 markdown）。两者都没有时打开格式选择面板。
- 缺省路径为 `<会话 cwd>/<共享命令给出的文件名>`；该文件已存在时追加 `-2`、`-3`…，不覆盖：文件名来自标题，两个同名会话的导出不应互相覆盖。用户写出的路径照写不误、已存在时覆盖，因为那是明确的意图。
- 相对路径相对会话 `cwd`，`~` 展开为家目录；父目录不存在时 `✗ Directory does not exist: <dir>`。
- 写入为同目录临时文件加 `rename`，失败不留下半个文件。成功由共享命令 `notify`：`◦ Exported to <path> (12.3 kB)`，路径显示为相对 `cwd` 或 `~` 缩写，便于直接复制去打开。

### 12.4 rewind 目标

`rewindTargets` 与 `loadRewindTargets` 由 `@ello/client` 提供（[TS Client 的纯函数](client.md#纯函数)），满足以下规则：

1. 只含 `UserPromptPart` 的 `ModelRequest`；
2. 排除 `metadata.shell` 存在的记录：`!` 命令的输出不是用户写的话，回填它毫无意义；
3. 排除全部 `input_ids` 都是系统投递（`task:`、`schedule:`）的记录；混合批次只回填用户自己的那部分；
4. 目标覆盖整个会话：TUI 默认只加载最近一页记录（§15.1），`/rewind` 的选项在打开时按需向前补齐（`session.read` 分页，最多 5000 条），补齐期间面板显示 `Loading earlier messages…`。

选择面板中每行是该输入首行的预览加相对时间，最新的在最上；选中后确认行为 `Rewind to before this message? Files on disk are not restored.`：明确告诉用户回退的是对话不是文件，避免以为改动被撤销了。

## 13. 前缀输入与补全

四个 provider 与 `!` 命令共用一套"token 边界"：token 从行首或空白之后开始，到下一个空白或光标为止。

### 13.1 `/` 命令与命令参数

- **命令**：光标位于缓冲区第一个 token 内，token 以 `/` 开头，且 `/` 之后到光标的文本匹配 `^[a-z-]*$`（`/tmp/x` 因此不触发）。候选为注册表中有 `slash` 的命令，`rankItems` 按名称、别名与英文标题排序；空查询按注册顺序（§12.1）。label 为 `/<name>`，`dim` 区间是参数提示（如 ` [markdown|jsonl] [path]`），detail 为英文说明。`enabled` 返回原因的命令仍然列出，detail 换成 muted 的原因：用户看得到这条命令存在、知道为什么现在不能用。没有候选时关闭候选区。
- 接受：没有参数的命令 `submit = true`，`/co` + Enter 就是 `/compact`；有参数的命令插入 `/<name> `，候选区随即切换到参数。
- **命令参数**：光标位于第二个 token，第一个 token 命中一条 choice 参数的命令。候选来自 `param.options(host, signal)`（每次进入参数时请求一次，之后本地 `rankItems` 过滤），当前值带 `current` 标记并作为初始选中项；label 为选项的 `value`，detail 为 `title`、`detail`。接受即 `submit`：`/model ` + `↓` + Enter 完成切换，不需要打开面板。没有匹配时 `empty` 为 `No <参数名> matches "<query>"`。
- 两者在 Enter 时的差别只有一个：命令参数候选打开时 Enter 接受并执行；在命令名上 Enter 而该命令有参数时，打开选择面板（§14.2）。用户不必知道两种入口的存在，都能走到同一个结果。

### 13.2 `@` 文件引用

`@` 让用户把一个文件或目录指给模型看。用户有三种找法：记得文件名的一部分、记得它在哪个目录、它在执行目录之外（相邻的仓库、上一级的配置）。补全据此分两种模式，由查询里有没有 `/` 决定，不需要用户切换：

| 查询 | 模式 | 列出什么 |
| --- | --- | --- |
| 空（只输入了 `@`） | 浏览 | 执行目录的直接子项 |
| 含 `/`（`src/`、`../`、`../../shared/con`） | 浏览 | 最后一个 `/` 之前的目录的直接子项，按 `/` 之后的部分过滤 |
| 不含 `/`（`authmid`） | 搜索 | 执行目录下全部文件与目录的模糊匹配 |

两种模式都是同一个 `fs.search(cwd, query)`（[协议 v1](../protocol/README.md#fssearch)），`query` 就是 `@` 之后到光标的原文；模式、范围与排序由 Server 决定，TUI 原样展示、不重排，同一查询在 TUI 与 App 中的结果因此完全相同。

**浏览模式**

- `..` 可以出现在任意段，也可以写绝对路径；本机会话不限范围（相邻仓库、上级配置正是要 `../` 的场景），远端会话限定在 workspace 内。
- 顺序：前缀命中、包含、子序列三组，组内目录在前、再按字典序。用户在过滤时最想要的是"以我打的字开头的那个"，所以前缀命中永远在最上面。
- 以 `.` 开头的项只在过滤词以 `.` 开头时出现，`.git` 不出现；不应用 `.gitignore`：用户在主动浏览一个目录，被忽略的 `build/`、`.env.example` 也可能正是他要指给模型看的。
- 上级目录允许访问时，Server 在列表中给出 `../` 一行：只用键盘就能一级一级向上走，不需要先知道可以手打 `../`。
- 接受目录插入 `@<dir>/`，`reopen = true`，列表立即换成该目录的内容；接受 `../` 同理。接受文件插入 `@<path> ` 并关闭候选区。连按 Tab 即可逐级进入，这是浏览模式的核心手感。

**搜索模式**

- 候选来自 Server 对执行目录的递归检索（遵守 `.gitignore`），顺序依次是名称命中、路径命中、子序列命中，同档路径短的在前：越短的路径越可能是用户想到的那个文件。
- 结果包含目录（以 `/` 结尾）：`@src/auth/` 加一句"看看这个模块"是常见用法。接受目录的行为与浏览模式相同。

**展示**

- label 是将要插入的相对路径（浏览 `../` 时就是 `../shared/config.ts`）。目录部分 `dim`，最后一段正常色：眼睛先落在文件名上，目录只作区分同名文件的上下文。
- 目录与文件靠末尾的 `/` 和分组顺序区分，不加图标：图标字形依赖字体，`/` 在任何终端都一致。
- 路径过宽时中间截断目录部分，最后一段始终完整。

**响应**

- 去抖 80 ms；结果到达前保留上一批候选（§11.3），列表平滑收窄而不是闪空。浏览模式是一次目录读取，本机应在 50 ms 内返回；搜索模式每次重新列出文件，5 万个文件的仓库应在 300 ms 内返回（§18.1）。超过 300 ms 时显示 `Searching…`。
- `truncated` 为 true 时 `footnote` 为 `Large directory · results may be incomplete · type a path to narrow`：告诉用户结果可能不全，并给出继续的办法（浏览模式只在单个目录超过 5000 项时截断）。

**没有匹配**

| 情况 | 候选区 |
| --- | --- |
| 浏览模式没有项（目录不存在、为空或过滤后为空） | `No matches in ../shared/`，Server 给出 `../` 时它仍在下方 |
| 搜索没有结果 | `No files match "authmid"` |

候选区不消失，Enter 照常提交原文：用户知道"没找到"而不是"补全坏了"，也不会被卡住。

- 路径含空白时插入 `@"<path>" `。
- **提交时不做任何转换**：`@path` 作为文本发给模型，由模型用 `read` 读取（遵守它的截断与图片规则）；没有经过补全的 `@xxx` 同样原样发送。

### 13.3 `$` skill 引用

- `match`：token 以 `$` 开头，其后匹配 `^[a-z0-9-]*$`；`$HOME` 因含大写不触发，`$` 后直接是空白也不触发，避免写价格、shell 变量时被打扰。
- 进入时请求一次 `skill.list(cwd)`，本次补全期间本地 `rankItems` 过滤（名称优先于描述）。label 为 `$<name>`，detail 为描述首行；用户级 skill 在 detail 前加 muted `user · `，项目级不标：项目级是常态，只标例外。
- 有加载失败的 skill 时 `footnote` 为 warning 色 `! 2 skills failed to load: review/SKILL.md: missing description (+1 more)`：用户在找 skill 的这一刻最需要知道"为什么我的 skill 不在这里"。
- 接受插入 `skillReference(name)`，即 `$<name> `；提交时不转换，`skill` 工具会去掉名称前的 `$` 并按名称加载（[skill 工具](../tools/skill.md#行为)）。
- 没有匹配时关闭候选区（用户可能只是在写 `$` 开头的普通文本）。

### 13.4 `!` shell 命令

用户想在不离开对话的情况下看一眼仓库状态（`!git status`、`!ls`），并让模型也看到结果。命令在会话的执行目录中由 Server 执行，空闲和运行中都可以用。

- **进入 shell 模式**：缓冲区首字符为 `!`（前面没有空白）。提示符 `›` 换成 warning 色 `!`，边框不变，footer 提示 `enter to run in <cwd 目录名>`。只换一个字符的颜色：足够让用户意识到 Enter 会执行命令，又不让整个输入框闪成警告色。删掉 `!` 即退出。
- **Enter**：`command` 为去掉开头 `!` 并去掉首尾空白的文本，为空时不做任何事；多行原样交给 `bash -c`。清空 composer、写入历史（含 `!`），调用 `shell.run(session_id, command, timeout=600)`。期限取协议允许的最大值：用户随时可以 Esc 中断，期限只防忘在后台的命令。
- **同时只有一条**：Server 允许并发，但本 TUI 已有 `!` 命令在执行时，再次提交 `!` 提示 `✗ A shell command is already running; wait or press esc`，保留文本。看完一条的输出再发下一条是正常节奏；并行时两条结果的到达顺序与输入顺序可能不同，用户读到的上下文会错位。普通消息照常提交，不被 `!` 阻塞。

`shell.run` 返回 `ShellResult`（`id`、`exit_code`、`text`、`delivery`，[协议 v1](../protocol/README.md#shellrun)）。

**空闲时**（`delivery = "history"`）：执行中状态行为 `<spinner> ! <command>（中间截断）· 3s · esc to stop`。结束后 Server 追加一条带 `metadata.shell` 的记录，不开始运行；TUI 收到 `record` 事件后提交 `shell` 条目（§4）。模型在下一次请求时看到它，用户因此可以先 `!git diff` 再问"解释这些改动"。

**运行中**（`delivery = "queued"`）：命令与 Agent 的运行并行执行，结果在下一次模型请求前、与 steer 同一边界交付，不会插在工具调用与结果之间。

- 执行期间，live 区的队列中多一行 `! <command>  running 3s`，与排队的消息放在一起：它确实就是一条"等着交给模型"的东西。
- 响应到达、尚未交付时这一行变成 `! <command>  exit 0 · next request`，下方给出至多 2 行输出预览（取自响应的 `text`），用户不必等到交付才看到输出。
- 带同一 `id` 的记录到达后，它作为 `shell` 条目按 transcript 顺序进入 scrollback，队列中的那一行随之消失；输出只在 scrollback 中出现一次。
- 运行先结束（最终回答、失败、取消）：Server 在运行收尾时追加它，不开始新一轮。

**中断与失败**

- 本 TUI 有 `!` 命令在执行时，Esc / Ctrl+C 发送不带 `run_id` 的 `session.interrupt`：Agent 的运行与 `!` 命令一起停下。用户按 Esc 时想要的是安静下来，不应该留下一个还在跑的进程。没有 `!` 命令在执行时照常带 `run_id`，避免误停下一轮。
- 已经结束、尚未交付的 shell 结果**不撤回**：它描述的是工作区里已发生的变化，不是可以修改后重发的输入；Server 在被取消的运行收尾时把它写进历史。
- 被取消（`B2003`）或超时（`B2102`）的命令不交付；TUI 提交 `local` 条目 `■ ! <command> · stopped`（超时为 `· timed out after 10m`），让用户知道它确实停了。
- 请求失败（如 `B2011`）：composer 为空时放回原文，提交 `✗ <message> (<code>)`。

其他 Client 只在 shell 记录到达时看到它；执行过程只在发起的 TUI 中显示，因为只有它在等这条命令。

## 14. 面板

面板是命令需要用户再做一次选择时的界面，位于 composer 上方的 dock 中，不遮挡 transcript。所有面板共用一种外观：首行 accent 色标题加右侧 muted 的 `3/12`，中间是内容，末行 muted 按键提示；没有边框，与 composer 之间空一行。统一的外观让用户一眼认出"现在在选东西"，按键也只需要学一套。

公共规则：

- 列表可见行数 `visibleRows = clamp(rows - dockFixedRows - headerRows - 2, 3, 8)`；`dockFixedRows` 为状态行、composer（含边框）与 footer，`headerRows` 为标题、过滤行与提示行。终端矮到只剩 3 行时接受 §3.2 的 `fits === false` 降级。
- 有过滤行的面板：可打印字符进入过滤行（单行，复用 `composer/buffer.ts` 与 `useCursor`，IME 候选窗随之定位），`↑`/`↓`/`PageUp`/`PageDown`/`Home`/`End` 移动选中项，`Enter` 确认，`Esc` 关闭。过滤用 `rankItems`。
- 打开面板时 composer 保留草稿；关闭后焦点回到 composer。
- 加载中列表区显示 muted `Loading…`；失败显示 error 色 `✗ <message> (<code>)`，`Esc` 关闭。

### 14.1 帮助面板

`?`（composer 为空）或 `/help` 打开；两组：`Shortcuts`（§10 的表）与 `Commands`（注册表中有 `slash` 的命令，`/<name> <参数提示>` 与英文说明）。可滚动，`Esc` 或 `?` 关闭。

### 14.2 选择面板

choice 参数的通用界面（`/model`、`/effort`、`/rewind`、`/export`、`/memory`、`/theme`）。行为 `title` 加 muted 的 `detail`；`current` 的选项右侧标 `current` 并作为初始选中项，用户打开面板就看到自己现在在哪；`disabled` 的选项 muted 显示原因，不能确认。有过滤行，`rawArgs` 未命中时预填为过滤词（§12.2）。`Enter` 以选中项的 `value` 执行命令，执行完成后关闭；执行失败时显示错误行并保持打开，用户可以换一个再试。

### 14.3 单行输入面板

text 参数的界面（`/rename`）。标题行加一行输入框，预填 `initial` 并全选；`Enter` 经 `validate` 后执行，校验失败在输入框下方显示 error 色原因并保持打开；`Esc` 取消。

### 14.4 确认行

`host.confirm` 的界面：替换 dock 中的面板区，两行：粗体 `title`（`destructive` 时为 error 色）、muted 的 `body`，提示行 `enter to <confirmLabel> · esc to cancel`。`Enter` 或 `y` 确认，其他任意键取消。确认只在 dock 中出现、不弹框：用户的视线本来就在输入区。

### 14.5 Resume picker

`/resume` 无参数时打开，也是 `ello -r` 的启动界面。它回答"我之前在做的那件事在哪"，因此默认只看当前目录，按最近活动排序。

```text
Resume · this directory                                        1-5 of 23
› login
  ● Fix login redirect loop                     2m ago     current
    Login page copy tweaks                      yesterday
  ✗ Retry login on 401                          3d ago
  ↑↓ select · enter open · ctrl+a all directories · ctrl+d delete · esc close
```

- 数据：`session.list(cwd=<当前会话 cwd>, agent=<server.info.default_agent>, limit=50)`；`Ctrl+A` 在"当前目录"与"全部目录"之间切换并从第一页重新请求，全部目录时标题之后追加 muted 的执行目录（`~` 缩写，中间截断）。面板打开期间按 `session.changed` 通知就地更新条目（新建、标题生成、状态变化、删除），不重新排序当前可见的行，避免选中项在手下跳走。
- 行：状态 glyph（运行中 accent `●`，失败 error `✗`，被中断 warning `!`，其余空）、标题（没有时 muted `(untitled)`）、相对时间（`just now`、`5m ago`、`3h ago`、`yesterday`、`4d ago`，更早为 `Mar 3`）。不显示会话 ID：用户认的是标题和时间，ID 只在退出行里给 `ello -r` 用。当前会话标 `current`。
- 过滤：`rankItems` 对标题过滤，保持时间顺序（只过滤不重排：用户找的通常是"最近的那个"）。过滤后不足一屏且还有下一页时自动加载，每个范围最多 1000 条，达到上限后提示行显示 `showing the 1000 most recent`。
- `Enter`：当前会话只关闭面板；其他会话按 §15.1 切换。运行中的会话同样可以进入，快照的 `partial` 恢复正在生成的内容。
- `Ctrl+D`：当前会话提示 `✗ Use /delete to delete the current session`；其他会话进入确认行 `Delete "<标题>"? This cannot be undone.`，运行中的会话 body 追加 `It is running and will be stopped first.`。确认后与 `/delete` 相同的共享逻辑（先中断、最多等 10 s、再删除），成功后该行从列表移除。
- 本面板中 `Ctrl+A`、`Ctrl+D` 归面板所有；过滤行只有一行，行首用 `Home`。

### 14.6 问题面板（`request_user_input`）

运行在等用户回答时，这是用户此刻唯一需要做的事，因此面板自动打开并替换其他面板（被替换面板的状态丢弃），composer 草稿保留。

- **数据**：`SessionState.requests`（快照的 `requests` 加 `request.opened` / `request.resolved` 事件）；每个 `PendingRequest` 的 `params.questions` 即工具的 `UserInputRequest`（[request_user_input 的参数](../tools/request_user_input.md#参数)）。多个请求按创建顺序逐个处理，标题显示 `1 of 2`。重连后快照中仍挂起的请求重新打开面板，本地已选未提交的答案丢失。
- **形态**：逐题回答，按 `questions` 的顺序；每题为短标签 `header`（必填，accent 色，过长时截断）、问题文本（至多 3 行）、选项与提示行。每个选项题末尾都追加 `Other…`（请求中没有开关），模型不会自己加 `Other` 选项。

```text
Question 1 of 2 · Database
Which database should the migration target?
› 1  PostgreSQL     production default
  2  SQLite         local tests only
  3  Other…
  ↑↓ select · 1-9 pick · enter confirm · ←→ question · esc stop the run
```

| 问题 | 交互 | 答案 |
| --- | --- | --- |
| 单选（`multi_select = false`） | `↑`/`↓` 或数字键，`Enter` 确认 | `[label]`；选 `Other…` 时为 `[text]` |
| 多选（`multi_select = true`） | `Space` 切换 `☐`/`☑`，`Enter` 确认；至少选一项或填写 `Other…` | 选中的 label，按选项顺序，加上至多一条 `Other…` 的文本 |
| 文字题（`options` 为空） | 单行输入（同过滤行），空文本不能确认 | `[text]` |
| `Other…` | 每个选项题末尾都有，选中后在下方展开输入框；空白文本不能确认 | 输入的文本 |

- **导航**：确认一题自动进入下一题；焦点不在输入框时 `←`/`→` 回看已答的题。最后一题确认后汇总行 `Send answers? enter to send · ←→ review`，`Enter` 调用 `session.respond(session_id, request_id, {answers})`，`answers` 与 `questions` 按下标对齐。只有一题时跳过汇总行：一题一答不需要再确认一次。
- **Esc 与 Ctrl+C**：中断运行（面板自己处理这两个键，§11.2）。请求以 `request.resolved(cancelled)` 结束，面板关闭。面板不能被单独关闭：问题只有"回答"和"不答就停下"两种结局，留一个挂起的运行在背后只会让用户以为它卡住了。
- **他人先回答**：收到 `request.resolved(answered)` 而本 TUI 没有在途应答时，面板关闭并提交 `◦ Answered in another client`；本 TUI 的应答得到 `B2013` 时同样处理。应答得到 `A0004` 时显示错误行并保持打开。
- **结果**：问答由工具卡片（通用渲染）留在 transcript 中，TUI 不另写条目。
- 状态行：`<spinner> Waiting for your answer · 1m 3s`，计时从 `PendingRequest.created_at` 开始，重连后不归零。
- 行数：标题 1 + 问题 ≤ 3 + 选项 `visibleRows` + 输入框 1（展开时）+ 提示 1。

## 15. 会话切换

### 15.1 切换流程

`host.openSession(id)` 是 resume、fork、rewind、new、`-r` 的共同出口。用户切换会话时想要的是"立刻看到那边"，因此切换期间旧屏幕保持不动，新屏幕一次成形，中间不出现空白或半份历史：

1. 状态行 `<spinner> Opening <标题或 (untitled)>…`；composer 仍可编辑。
2. Client 订阅新会话、取得快照与最近一页记录（`session.read`，200 条）。在此之前不清屏。
3. 失败（`B2001` 已删除、`B2007` 记录损坏、`B2009` 被其他进程占用、`B2011` Server 正在停止等）：提交 `✗ <message> (<code>)`，留在原会话，屏幕与订阅不变。
4. 成功：取消原会话的订阅，epoch 递增，按 §3.5 清屏并一次性重放新会话：会话头、最近一页的条目；更早的记录存在时会话头下方有一行 muted `◦ Earlier messages not shown · /export to read the whole session`。live 区、队列、问题面板从新快照重建。
5. composer 草稿保留：用户可能是带着要说的话去另一个会话的。之后的 `@`、`$`、`!`、输入历史都以新会话的 `cwd` 为准。
6. 原会话是空会话（§15.2）时，在后台 `session.delete`，失败忽略。

只重放最近一页是性能保证：长会话的切换耗时与页大小成正比，不与会话长度成正比；需要回看更早内容时用终端之外的导出文件，比在 scrollback 里翻几千行更合适。切换不中断原会话，它在 daemon 中继续运行。

### 15.2 空会话

每次执行 `ello` 都会创建会话；用户什么都没说就 `/resume` 或退出时，列表里只会多一行 `(untitled)`。空会话：已加载的记录中没有任何 `ModelRequest`（`!` 命令记录也算），队列为空，没有活动运行；只有 `session.updated`（执行过 `/model`）仍算空会话。离开空会话时删除它：

- 切换到其他会话之后（§15.1 第 6 步）；
- 退出时：关闭连接前 `session.delete`，最多等待 1 s，失败忽略；退出行不打印会话 ID。
- `host.newSession()` 在空会话上不新建，提交 `◦ Already in a new session`。

### 15.3 `/new`

`session.create(cwd=<当前会话 cwd>, agent=<当前定义 ref>, model=<params.model>)`；`params.model_settings` 非默认时再 `session.update(model_settings=…)`。然后按 §15.1 切换。`/new` 表达"清空对话"，不是"重置设置"：用户刚选好的模型和 effort 应该留着。

## 16. 入口与本地文件

### 16.1 `ello` 命令

```text
ello [--cwd <dir>]
ello -r, --resume [<session id>] [--cwd <dir>]
ello -c, --continue [--cwd <dir>]
ello --version
ello --help
ello daemon <start|status|stop> ...   # 由 daemon 设计定义，入口只做分派
```

- 第一个位置参数为 `daemon` 时分派给 `runDaemonCommand`（[daemon 与 Launcher](daemon.md#ello-daemon-命令)），`process.exitCode` 取它的返回值；其余情况启动 TUI。
- `--cwd` 缺省为进程当前目录；解析为绝对路径（`realpath`）后作为会话执行目录。目录不存在或不是目录：stderr 打印 `ello: --cwd <dir>: not a directory`，退出码 2。
- stdin 或 stdout 不是 TTY：stderr 打印 `ello: interactive terminal required; use ello -p for headless runs`，退出码 2。
- 启动顺序：读取本地设置 → Launcher 连接（`LauncherError` 时打印它的 `message`，退出码 1；其他异常是缺陷，打印堆栈）→ 创建或恢复会话并订阅（失败时打印 `ello: <message> (<code>)`，退出码 1；daemon 正在 drain 时即 `B2011` 的文案）→ 挂载 Ink，第一条已提交条目为会话头。
- 不带 `-r`/`-c` 时创建新会话。
- `-r <id>`：订阅该会话（会话的执行目录来自它的头记录）；`B2001` 时打印 `ello: no session <id>`，退出码 1。与 `--cwd` 同时给出时 stderr 打印用法，退出码 2（会话的执行目录不由命令行决定）。
- `-r` 不带 ID：不创建会话，挂载 Ink 后直接打开 resume picker（§14.5），`cwd` 过滤取 `--cwd` 或进程当前目录；选中后进入该会话，`Esc` 或 Ctrl+C 退出（退出码 0，不打印会话行）。picker 打开期间没有会话，composer 与 footer 的会话条目不显示。
- `-c`：取 `session.list(cwd=<执行目录>, agent=<定义 ref>, limit=1)` 的第一项并订阅；没有会话时打印 `ello: no previous session in <cwd>`，退出码 1。
- `-r` 与 `-c` 同时给出：用法错误，退出码 2。
- 发布后 `ello` 是 `@ello/tui` 的 `bin`；开发时 `pnpm --dir client --filter @ello/tui start -- [args]`。

### 16.2 本地文件

TUI 的本地文件位于 `ELLO_HOME/tui/`（`ELLO_HOME` 的解析与 Launcher 一致：环境变量，缺省 `~/.ello`）。它们是 Client 的显示偏好和输入历史，不进入 Server 配置，连接远端 Server 时同样使用本机文件。

`settings.json`：

```json
{ "theme": "dark", "reduced_motion": false }
```

| 字段 | 类型 | 缺省 | 消费方 |
| --- | --- | --- | --- |
| `theme` | `"dark" \| "light"` | `"dark"` | 主题 Provider（§17）；`/theme` 写入 |
| `reduced_motion` | `bool` | `false` | spinner（§7.2） |

- 文件不存在时使用缺省值；启动时不创建文件，`/theme` 写入时创建（连同 `tui/` 目录），保留其他字段的现值。写入方式为同目录临时文件加 `rename`；写入失败提交 `✗ Could not save settings: <reason>`，本次进程内主题仍然切换。
- JSON 无法解析、出现未知字段或取值非法：stderr 打印 `ello: <path>: <field>: <reason>`，退出码 2（与 Server 配置的严格校验一致）。

`history.jsonl`：见 §8.4。写入失败只记 `local` 条目一次，不影响使用。

## 17. 主题 token

组件只通过 `useTheme()` 取色；Markdown 与 diff 渲染函数接收 `Theme` 参数；组件和渲染函数中不出现 hex 字面量。颜色输出经 chalk，遵循它的终端色彩级别探测（支持 `NO_COLOR`、`FORCE_COLOR`）；无色时所有状态仍由 glyph 和文字区分。

| token | 用途 | dark | light |
| --- | --- | --- | --- |
| `text` | 正文 | `#c0caf5` | `#1f2328` |
| `muted` | 次要文字、gutter、分隔线 | `#565f89` | `#656d76` |
| `border` | composer 与面板边框 | `#3b4261` | `#d0d7de` |
| `borderActive` | 面板打开时的边框、选中项 | `#7aa2f7` | `#0969da` |
| `accent` | 提示符、spinner、链接以外的强调 | `#7dcfff` | `#0550ae` |
| `success` | `✓` | `#9ece6a` | `#1a7f37` |
| `warning` | 重试、停滞、重连 | `#e0af68` | `#9a6700` |
| `error` | `✗`、错误行、stderr | `#f7768e` | `#cf222e` |
| `selection` | 列表选中背景 | `#283457` | `#ddf4ff` |
| `diffAdded` | 新增行 | `#9ece6a` | `#1a7f37` |
| `diffRemoved` | 删除行 | `#f7768e` | `#cf222e` |
| `diffContext` | 上下文行 | `#a9b1d6` | `#57606a` |
| `markdownHeading` | h2 | `#bb9af7` | `#8250df` |
| `markdownCode` | 行内代码、无高亮代码块 | `#7dcfff` | `#0550ae` |
| `markdownLink` | 链接文字 | `#7aa2f7` | `#0969da` |
| `markdownQuote` | 引用文字 | `#9aa5ce` | `#57606a` |
| `syntaxKeyword` | 关键字 | `#bb9af7` | `#cf222e` |
| `syntaxString` | 字符串 | `#9ece6a` | `#0a3069` |
| `syntaxNumber` | 数字、常量 | `#ff9e64` | `#0550ae` |
| `syntaxComment` | 注释 | `#565f89` | `#6e7781` |
| `syntaxFunction` | 函数名、标题 | `#7aa2f7` | `#8250df` |

dark 取 Tokyo Night Storm，light 取 GitHub Light。新增主题必须给出全部 token（`Theme` 类型强制）。词级 diff 高亮用反色，不另设 token。

## 18. 对其他模块的需求

TUI 使用的方法以[协议 v1](../protocol/README.md) 为准：`session.create`、`session.list`、`session.subscribe`、`session.read`、`session.input`、`session.interrupt`、`session.update`、`session.compact`、`session.fork`、`session.export`、`session.delete`、`session.respond`、`shell.run`、`fs.search`、`model.list`、`skill.list`、`server.info`、`memory.list`、`memory.read`，通知 `session.event`、`session.unsubscribed`、`session.changed`。本节只列 TUI 需要、而协议 v1 当前写法还没有覆盖的部分，写到足以按它写 fake。

### 18.1 协议

- **`fs.search` 的响应时间**：协议 v1 每次请求重新执行 `rg --files`，不缓存。TUI 的目标是 5 万个文件的仓库中连续按键的检索在 300 ms 内返回；实测达不到时，按 `cwd` 缓存文件列表数秒是首选的改法。
- **`metadata.shell`**：除 `command`、`exit_code` 外增加 `stdout`、`stderr`（与写入模型文本的截断后内容相同），使 `shell` 条目能把 stderr 单独着色。在此之前 TUI 把该 part 的文本去掉首行说明后按 muted 原样显示，不拆分两个流。
- **`skill.list`、`model.list` 的 `cwd`**：TUI 总是传当前会话的 `cwd`，使项目级 skill 与项目层的角色覆盖生效。
- **记忆是否可用**：TUI 读握手的 `capabilities` 中是否含 `memory`，决定 `/memory` 的 `enabled`。

### 18.2 Engine

`!` 命令的执行与交付以 [Engine 的 shell 命令](engine.md#shell-命令)为准（空闲写入历史、运行中在请求边界交付、中断不撤回、`interrupt(run_id=None)` 取消命令）。TUI 额外需要一条：

- **自动标题跳过 shell 记录**：标题触发条件是"第一条含 `UserPromptPart` 的 `message` 记录"，会话以 `!ls` 开始时标题会取自 `ls` 的输出。应跳过 `metadata.shell` 覆盖了全部 part 的记录，取第一条用户自己写的输入。

### 18.3 `request_user_input`

TUI 按[对问题界面的约定](../tools/request_user_input.md#对问题界面的约定)实现问题面板，需求已由 [request_user_input](../tools/request_user_input.md) 与 [Engine 的待应答请求](engine.md#待应答请求)满足：

- `PendingRequest` 字段为 `id`（等于 `tool_call_id`）、`run_id`、`created_at`、`params`（`UserInputRequest`）；`request.resolved` 为 `{request_id, outcome}`，回答本身经 `tool.finished` 到达。
- 问题没有 `id`，也没有 `allow_free_text`：字段为 `header`（必填）、`question`、`options[{label, description}]`（`description` 缺省为空串；`options` 为空表示文字题）、`multi_select`；每个选项题都可以输入文字。
- 回答为 `{answers: list[list[str]]}`，按题目顺序与 `questions` 按下标对齐；等于某个 `label` 的字符串是选中该选项，否则是输入的文字。结构不对时 `session.respond` 返回 `A0004`，已被别处回答或运行已结束时返回 `B2013`。
- Server 不对回答做格式转换：工具结果的 `metadata` 原样是回答，给模型的文本只是排版。

### 18.4 `@ello/client`

以下需求由 [TS Client](client.md) 满足，契约以它为准：

- **reducer**：§2 的 N1–N15 对应 [会话状态](client.md#会话状态) 的字段表；N15 为 `SessionState.requests`。
- **命令注册表**：[命令注册表](client.md#命令注册表)（含 `session.resume` 的 `host.pickSession()`、`memory.open` 的 `host.showDocument`、`Message` 与 `messageKeys`）；`rewindTargets`、`loadRewindTargets`、`skillReference`（返回 `$<name>`，TUI 插入时追加空格）见[纯函数](client.md#纯函数)。
- **切换会话**：`client.switchSession`（[打开会话](client.md#打开会话)），快照与最近 200 条记录都就绪后一次性安装，失败时原会话不变。
- **检索类调用**：`signal` 中止得到 `AbortError`，补全宿主视为没有结果（[通知顺序、并发与取消](client.md#通知顺序并发与取消)）。
- **工具视图模型**：[`toolView`](client.md#工具视图模型)。


## 19. 文件布局

```text
client/packages/tui/
  package.json              bin: { "ello": "./dist/cli.js" }；依赖全部固定版本
  tsconfig.json
  src/
    cli.ts                  参数解析、TTY 检查、daemon 子命令分派、Launcher、创建会话、render()
    App.tsx                 组合 TranscriptOutput、LiveViewport、Dock；全局按键分派
    state/
      view.ts               reducer 状态 -> 条目（§2、§4）；唯一读取 Client 类型的模块
      printed.ts            提交游标、渐进提交切分、epoch 重置（§3.3–3.5）
      run-control.ts        提交路由、中断、Ctrl+C 状态机（§9），纯 reducer
    screen/
      layout.ts             layoutFrame、allocateLive（§3.2）
      terminal.ts           清屏与 scrollback、resize 订阅
      TranscriptOutput.tsx  <Static key={epoch}>
      LiveViewport.tsx
      Dock.tsx
      StatusLine.tsx
    entries/                每种条目一个渲染函数：header、user、assistant、thinking、notice、compaction、run-end、shell、param、output、local
    session/
      switch.ts             switchSession、空会话判断与删除（§15）
      export.ts             /export 的参数解析、路径解析与原子写入
    tools/
      card.ts               toolCard：ToolView 之上的终端排版与按工具名的分派表（§5）
      read.ts write.ts edit.ts bash.ts glob.ts grep.ts
      diff.ts               hunk 渲染与词级高亮
      ToolCard.tsx
    markdown/
      render.ts             移植自 pi 的 token 渲染（保留出处与 MIT 声明）
      table.ts              表格列宽分配
      stream.ts             remend、trimPartialClosingFences、稳定块切分
      highlight.ts          cli-highlight 与 syntax token 的映射
    text/
      width.ts              string-width、grapheme 分段
      wrap.ts               ANSI 感知折行与截断（含中间截断）
      layout.ts             composer 视觉行布局（§8.1）
    composer/
      buffer.ts             文本、光标、编辑操作、粘贴占位符
      history.ts            输入历史与持久化
      keymap.ts             按键到编辑动作的映射
      Composer.tsx
    footer/
      layout.ts             单行折叠（§7.3）
      usage.ts              formatTokens、cacheHitRatio、contextRatio（§7.3）
      registry.ts
      Footer.tsx
    extensions/
      host.ts               TuiCommandHost（§11.1）
      registry.ts           注册共享命令与 tui.* 命令，顺序见 §12.1
      dispatch.ts           斜杠解析、参数解析与执行规则（§12.2）
      tui-commands.ts       tui.help、tui.theme、tui.quit
      labels.ts             命令 id → 英文标题、说明、参数提示
      export.ts             saveExport：rawArgs 路径解析、去重命名、原子写入（§12.3）
      panels.tsx            面板宿主（§11.2）
      completion.ts         补全宿主（§11.3）
      shell.ts              `!` 命令的路由与本 TUI 的在途状态（§13.4）
    completion/
      commands.ts params.ts files.ts skills.ts    四个 provider（§13.1–13.3）
    panels/
      HelpPanel.tsx ChoicePanel.tsx TextPanel.tsx ConfirmRow.tsx
      ResumePicker.tsx QuestionPanel.tsx   （§14）
    theme/
      themes.ts             dark、light
      Theme.tsx             Provider 与 useTheme
      glyphs.ts
    ui/
      Spinner.tsx           useTicker、reduced motion
      List.tsx              窗口化列表
      LineInput.tsx         单行输入（过滤行、问题面板的自由文本），复用 composer/buffer.ts
    settings.ts             ELLO_HOME/tui/settings.json 的读取与 setTheme 写入
  test/
    fixtures/               reducer 状态序列（流式 Markdown、工具、diff、重试、中断、重连、shell 记录、问题请求）
    support/screen.ts       @xterm/headless 还原终端屏幕与 scrollback

```

`@ello/client` 的文件布局见 [TS Client](client.md#文件布局)。`formatTokens`、`cacheHitRatio`、`contextRatio`（§7.3）只有 footer 使用，放在 `footer/usage.ts`。

`session/switch.ts`（§15）保留；`session/export.ts` 并入 `extensions/export.ts`。

删除：基础版的 `extensions/ShortcutsPanel.tsx`（由 `panels/HelpPanel.tsx` 取代）；`tools/card.ts` 中直接调用 `BuiltinTools` 类型守卫的代码（移入 `toolView`）。

同时修改：

- `client/package.json`：`typecheck`、`test` 改为 `pnpm -r` 覆盖全部包；
- `client/README.md`：`@ello/tui` 状态与命令；
- `Makefile`：`make check` 已执行 `pnpm --dir client test`，无需新目标；
- `server/tests/live/test_tui_pty.py`：§20.2 的 PTY 验收。

依赖（实现时固定为当时的最新稳定版本并写入 lockfile）：`ink` 6、`react` 19、`marked`、`remend`、`diff`、`cli-highlight`、`string-width`、`chalk`；开发依赖 `ink-testing-library`、`@xterm/headless`、`vitest`。Python 侧 PTY 验收使用 `pexpect`、`pyte`（`server` 的 dev 依赖组）。

## 20. 测试要点

### 20.1 Vitest（`make check`）

fixture 是 reducer 状态的序列，通过 §2 的适配器 fake 驱动 `App`；屏幕级测试把 ink-testing-library 的输出流写进 `@xterm/headless`，断言可见屏幕和 scrollback。

正常：

- 流式 Markdown 的中间态快照：未闭合的代码块（围栏只到一半）、未闭合的 `**` 与链接、只收到表头和一行的表格；中间态不出现裸露的 `**`；最终 scrollback 与一次性渲染完整文本的结果逐行一致；
- 渐进提交：长回答流式过程中，已稳定的块出现在 scrollback 中，live 区只有最后一个块；
- 每个内置工具的卡片（ok / failed / retry / cancelled / 未知工具 / 校验失败退化为通用渲染）；
- diff：双行号 gutter；单行重命名只有改动的词反色；删除与新增行数不等时只做整行着色；40 行上限；
- 排队展示：steer 与 next turn 的标注、`+N queued`；
- footer 在 120 / 80 / 60 / 40 列下按优先级折叠，不出现被截断的词。

边界：

- 屏幕矩阵 40 / 60 / 80 / 120 列 × 12 / 20 / 24 / 40 行：长思考、长回答、10 个运行中工具、5 条排队输入、面板同时存在时，composer 边框与 footer 不被撕碎；`fits` 为 true 的尺寸下流式更新不出现 `\x1b[2J`；
- `layoutFrame` 的 `frame <= rows - 1` 不变量（性质测试）；每个 `xxxRowCount` 等于实际渲染行数；
- composer：ASCII、中文、混合、emoji 与组合字符的视觉行；恰好占满宽度时的光标行；上下移动保持显示列；删除不拆 grapheme；
- 粘贴：超过阈值折叠为占位符，提交时展开；粘贴中的换行不提交；拆块粘贴合并；
- spinner 帧的 `string-width` 都为 1；reduced motion 下没有 80 ms 定时器；
- 渲染计数：2000 个已提交条目时一帧流式更新不调用已提交条目的渲染。

非法输入：

- 工具 `args` 或 `metadata` 不符合 schema：通用渲染，不抛错；
- `settings.json` 未知字段、非法取值、JSON 损坏：退出码 2 与错误文案；
- `--cwd` 不存在、非 TTY：退出码 2；
- `history.jsonl` 中的损坏行被跳过。

下游失败：

- 提交返回错误：composer 为空时文本放回，否则提交 `Not sent` 条目；
- 重连：状态行显示重连，composer 可编辑但 Enter 不发送；epoch 变化后清屏重放，scrollback 中只有一份历史；
- 模型重试：live 内容被丢弃，已提交部分之后出现 `retry` 条目；
- 运行失败：error 色终态行包含错误码；Launcher 失败：退出码 1。

取消：

- Ctrl+C 状态机的四个状态与 1.5 s 超时；
- 中断返回的被撤回输入放回 composer 当前草稿之前，顺序与接收顺序一致；
- Esc 有面板时只关闭面板，无面板时中断。

TUI 功能（命令、补全、面板、会话切换），以 Client 动作的 fake 驱动；`@ello/client` 的纯函数在 `client/packages/client` 中单独测试：

| 类别 | 可观察结果 |
| --- | --- |
| 正常 | 斜杠分派（fake `TuiCommandHost` 与 fake Client）：`/model x` 精确命中时直接执行，`/model gpt` 未命中时打开预填 `gpt` 的选择面板，`/fork` 传 `before=None` 并调用 `openSession`，`/export jsonl out.jsonl` 写出 `<cwd>/out.jsonl`，缺省路径已存在时写成 `-2`，别名 `/clear`、`/exit` 命中，面板 Esc 后原文回到 composer；`enabled` 返回原因时打印原因且不执行；补全：`/co` + Enter 执行 `/compact`，`/model ` 切换到参数候选、当前模型为初始选中项、Enter 执行；`@` 按 Server 给出的顺序列出执行目录子项（含 Server 给出的 `../`），`@../` 列出上一级，Tab 进入目录后列表随即更新，`@src/ap` 搜索并插入 `@src/app.py `，目录部分以 muted 渲染；`$rev` 接受后插入 `$review `，同一次补全只调用一次 `skill.list`，有失败 skill 时出现 warning footnote；`!ls` 空闲时调用 `shell.run`，记录到达后渲染为 shell 条目；运行中 `!ls` 在队列中先显示 `running` 再显示 `exit 0 · next request` 与预览，交付后只在 scrollback 出现一次；有 `!` 命令在执行时 Esc 发送不带 `run_id` 的中断，否则带 `run_id`；resume picker：输入 `login` 只留下命中的行且保持时间顺序，`Ctrl+A` 以不带 `cwd` 的参数重新请求并显示目录列，`session.changed` 到达时就地更新而不移动选中项；问题面板四种形态（单选数字键、多选、自由文本、`Other…`），只有一题时不显示汇总行；rewind：选项打开时向前补齐记录，确认后 `fork(before=seq)`、切换、composer 为原输入文本；切换会话：快照与第一页就绪前屏幕不变，成功后只重放最近一页并出现 `Earlier messages not shown`；中断：被撤回的输入回到 composer 并出现 `◦ N queued messages returned to the input`；footer：给定 `SessionUsage` 显示 `ctx 42% (84k/200k)`、`cache 87%`、`↑1.2M ↓34k`，`session.updated` 到达后模型更新并出现 `◦ Model:` 条目 |
| 边界 | `/tmp/x` 与 `$HOME` 不触发补全；`@` 的候选顺序与 fake `fs.search` 返回的顺序一致（TUI 不重排）；路径过宽时只截断目录部分、最后一段完整；`truncated` 时出现 footnote；候选区与面板在 12 行终端中满足行数账；rewind 目标排除 `task:`、`schedule:` 投递与 shell 记录，混合批次只回填用户的部分；picker 过滤结果不足一屏时自动翻页且最多 20 页；空会话在切换与退出后被删除，有一条 shell 记录的会话不删除；`/new` 在空会话上不新建；`-r` 不带 ID 时 Esc 退出且不创建会话；连续两个问题请求显示 `1 of 2` |
| 非法输入 | `/rename` 超过 80 字符：输入面板显示原因并保持打开；`/resume abc`：usage 行且 composer 保留原文；未知命令 `/foo bar` 作为普通输入发送；`-r <id>` 与 `--cwd` 同时给出、`-r` 与 `-c` 同时给出：退出码 2；多选题不选任何项不能确认；第二条 `!` 在第一条结束前提交时被本地拒绝 |
| 下游失败 | `fs.search` 失败在候选区显示错误行；浏览模式返回空列表时显示 `No matches in <dir>`，Enter 照常提交；`shell.run` 返回错误时 composer 为空则放回原文；切换会话失败留在原会话且 scrollback 未被清除；`/export` 父目录不存在给出错误且不留下临时文件；picker 中 `Ctrl+D` 删除运行中的会话先中断再删除；握手没有 `memory` 能力时 `/memory` 显示原因且不发请求；`session.respond` 得到 `B2013` 时面板关闭并提示 `Answered in another client` |
| 取消 | 只有 `!` 命令在执行时 Esc 调用不带 `run_id` 的中断，并提交 `■ ! <command> · stopped`；运行中有已结束未交付的 shell 结果时中断不把它放回 composer；问题面板中 Esc 与 Ctrl+C 中断运行而不是关闭面板；文本变化时上一次 `fs.search` 的 `AbortSignal` 被触发且其结果不显示；他人回答后面板关闭 |

### 20.2 PTY 验收（`make test-live`）

`server/tests/live/test_tui_pty.py` 用 pexpect 在 120×40 的 PTY 中启动 `ello`（独立 `ELLO_HOME`，真实模型），pyte 还原屏幕：

1. 发送一个需要读文件和改文件的任务，断言屏幕或 scrollback 中出现 `Read`、`Edit` 卡片、diff 和最终回答；
2. 运行中提交一条 steer，断言队列中出现该项，之后它作为用户消息出现在 transcript 中；
3. 再次运行中按 Ctrl+C，断言出现 `Interrupted`，composer 恢复为可输入且被撤回的输入回到 composer；
4. 空输入连按两次 Ctrl+C，进程以 0 退出，daemon 仍在运行（测试结束时停止它）。
5. `@` 补全：fixture 仓库中有 `notes/secret.txt`（内容为一个随机代号）；输入 `@secret`，断言候选中出现该文件，`Tab` 接受后输入 `what is the code word in this file?` 提交，断言出现 `Read` 卡片且回答含该代号；再输入 `@../`，断言候选中出现执行目录本身的名称（上一级目录的内容）；
6. `!ls`：空闲时断言出现 `! ls` 条目且其中有 fixture 仓库的文件名；随后提问 `which of those files is a markdown file?`，回答含 `!ls` 输出中的 `.md` 文件名（模型看到了 shell 记录）；再发送一个需要多次工具调用的任务，运行中输入 `!echo marker-<随机>`，断言该命令在队列中出现，之后 transcript 中出现它的 shell 条目，且最终回答前模型能复述这个 marker（结果在下一次请求前交付）；
7. `/model`：用户配置中有两个档案，`/model <另一个档案>` 后断言 footer 的模型名变化、出现 `◦ Model:` 条目，再提问一次得到回答；
8. `/resume`：退出后重新执行 `ello`，`/resume` 打开 picker，选中第 1 步的会话，断言 scrollback 重放了该会话的回答，再提问 `what file did you edit earlier?` 得到含该文件名的回答。

每一步把 pyte 屏幕的文本和原始 ANSI 流保存为截图文件，供人工审阅界面。

### 20.3 人工验收

- IME：在至少一个真实终端（iTerm2、GNOME Terminal、Windows Terminal 之一）开启中文输入法，组合过程中的中间字符不进入缓冲区，候选窗跟随光标；面板过滤行与问题面板的输入框同样验证；
- Shift+Enter 在支持 kitty 键盘协议的终端中插入换行，其他终端中 `Ctrl+J` 和行尾 `\` 可用；
- macOS：在 Terminal.app 与 iTerm2 的缺省设置下逐行核对 §10.1 的表，偏差改写进表中；
- 问题面板：模型真实调用 `request_user_input` 时的三种形态（需要 `request_user_input` 落地后验收）。

## 21. 不做

- 审批、权限模式与 Shift+Tab、Plan、Goal、Workspace 界面：产品范围内不做，执行模型是完全信任执行。
- 虚拟滚动与 alt-screen：终端 scrollback 已经提供滚动和搜索，自建视口需要 fork Ink 级别的投入。
- Ink `incrementalRendering`：与 `Static` 输出冲突（§3.1）。
- 宽度变化后重放 scrollback：长会话下重放成本高且会丢失终端里的选择和搜索位置；只重排动态帧。
- 思考全文展开、工具完整输出查看器：scrollback 只写一次，展开需要面板或独立视图，留给后续功能按需设计。
- 自定义主题文件和终端背景色自动探测：两套内置主题已覆盖暗色与亮色。
- Ctrl+R 历史搜索：`↑`/`↓` 浏览已满足当前需求。
- LaTeX、mermaid、OSC 8 超链接、终端内联图片：编码场景收益低，且会引入宽度计算的不确定性。
- Markdown 渲染缓存：已提交内容只渲染一次，live 区只渲染最后一个块，没有可缓存的重复工作。
- bash 与 `!` 命令运行中的实时输出：协议没有工具输出增量；`!` 与 `bash` 工具保持同一模型。
- 中断后放回已交付的输入：它们已在 transcript 中，再放回会造成重复提交。
- `/goal`、`/plan`、`/mode`、审批相关命令：对应能力不在产品范围内或尚未确定。
- `/agents`、`/tasks`：属于 Multi-Agent 与后台任务的界面设计，在那里一并决定。
- `/settings`、`/profiles`、`/dream`、记忆编辑：配置只读且属于 App；记忆的编辑、删除、整理是 App 的功能，TUI 的 `/memory` 只读。
- `/status`、`/cost`：footer 已常驻显示模型、effort、上下文、cache 与 token。
- 在 TUI 本机执行 `!` 命令：执行目录属于 Server 的执行环境，本机执行会让远端会话和其他 Client 看不到结果。
- 同时执行多条 `!` 命令：一条命令的输出读完再发下一条是正常节奏；并行会让结果交付顺序难以预期。
- `@file` 由 Client 读取并附加文件内容：绕过 `read` 的截断与图片规则，远端会话也读不到本机文件；与 App 一致只插入路径。
- `@` 的绝对路径与 `~/`：相对路径已能走到相邻目录；绝对路径会让远端会话的限制更难理解。
- resume picker 的服务端全文搜索：`session.list` 没有查询参数，标题过滤在已加载的最近 1000 个会话上已够用。
- `/resume` 的 ID 前缀匹配：需要列出全部会话；完整 ID 已在退出行中给出。
- 问题面板的"暂时关闭、稍后再答"：需要再打开入口和第二套待办提示；问题只能回答或中断。
- TUI 中的图片输入与 rewind 回填图片：终端没有通用的图片粘贴通道；rewind 遇到图片时提示不会恢复。
- 命令使用频度排序：命令只有十几条，固定顺序让肌肉记忆稳定（§12.1）。
- `/fork <n>`、`/skills`：分别由 `/rewind` 与 `$` 补全覆盖，同一件事只留一个入口。
- 在 scrollback 中回看切换前更早的历史：切换只重放最近一页（§15.1），完整内容用 `/export`。
