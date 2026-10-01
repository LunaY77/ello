# TUI

状态：设计中。依赖的 Client reducer 与协议 v1 尚未定稿，本文以"对 Client reducer 的需求"（§2）表达依赖，不定义它们的类型。

`@ello/tui`（`client/packages/tui`）是本机 Coding Agent 的终端界面：执行 `ello` 后经 Launcher 连接本机 daemon、创建会话，展示流式 Markdown 回答、工具卡片与 diff，提供多行输入、运行中追加消息和中断。技术栈是 React + Ink 6，状态来自 `@ello/client` 的会话 reducer。

屏幕采用三层模型：已提交的历史写进终端自己的 scrollback，Ink 的动态帧只承载实时输出和底部操作区。这样长会话不需要重新渲染历史，也不需要自己实现滚动视口；代价是已写入 scrollback 的内容不能再修改，§3 的所有规则都围绕这一点展开。

## 1. 职责与边界

`@ello/tui` 拥有：

- `ello` 命令入口：参数解析、调用 Launcher、创建会话、挂载 Ink、退出码；
- 屏幕模型：scrollback 写入、live 区、dock，以及动态帧行数预算；
- Transcript 渲染：用户消息、assistant 回答、思考、工具卡片与 diff、compaction、运行终态、错误、连接提示；
- 终端 Markdown 渲染（marked lexer + 移植自 pi 的渲染层 + remend 预处理）；
- Composer：多行编辑、grapheme 宽度、输入历史、粘贴折叠；
- 运行控制：提交 steer / follow-up、排队展示、中断与退出的按键状态机；
- 主题 token、spinner、footer 折叠；
- 供斜杠命令、补全等后续功能挂接的扩展点（§11）；
- Client 本地文件：显示偏好与输入历史（§12.2）。

不负责：

- 连接、握手、请求关联、重连退避、快照与增量合并：属于 `@ello/client`。TUI 只读 reducer 状态、调用 Client 动作，不解析协议帧；
- daemon 的发现与启动：属于 Launcher（daemon 设计），TUI 入口只调用它；
- 工具展示的事实：`display`、`summary`、类型化 metadata 由后端拥有（[协议的工具渲染](../protocol/README.md#工具渲染)），TUI 不从模型文本反解析工具结果；
- 斜杠命令、`@file`、`!shell`、`$skill`、resume picker、切换模型与 effort、用量 footer、`request_user_input` 面板：后续 TUI 功能在 §11 的扩展点上实现；
- Subagent 导航：Multi-Agent 设计在 dock 中增加 Agent 列表，本文只保留它在行数预算中的位置；
- 审批、权限模式、Plan、Goal、Workspace：产品范围内不做（完全信任执行）。

依赖：

```text
@ello/tui
  -> @ello/client     会话 reducer 状态、Client 动作、Launcher 的连接入口
  -> @ello/protocol   内置工具 input/output 类型与校验（BuiltinTools）
  -> ink、react、marked、remend、diff、cli-highlight、string-width、chalk
```

TUI 不导入 Server 代码，不读 Server 存储；与 Server 的全部交互经过 `@ello/client`。

## 2. 对 Client reducer 的需求

TUI 渲染所需的全部事实都来自 `@ello/client` 的会话 reducer。下表是 TUI 的需求，不是类型定义；字段名和形态由 Client 设计决定。TUI 内部只有一个适配模块（`state/view.ts`）读取 reducer 状态并转换为 §4 的条目，其余组件不接触 Client 类型，因此 Client 定稿前可以用适配器的 fake 开发。

| # | 需求 | TUI 的用途 |
| --- | --- | --- |
| N1 | **已提交 transcript**：有序、只追加的条目序列，每条有稳定 ID（会话记录的 `seq` 或由它派生）。快照替换时整体替换，并递增一个 epoch | scrollback 只写一次（§3.4）；epoch 变化触发重放（§3.5） |
| N2 | **用户输入条目**：文本、图片数量、交付它的 `input_ids`；能区分用户输入与系统投递（后台任务完成通知、定时任务） | `>` 用户行；系统投递显示为 muted 通知行 |
| N3 | **assistant 响应**：按模型请求分组的有序 part（text、thinking、tool-call），每个 part 有稳定标识和"已结束"标记；live 中的 part 提供累计文本 | 渐进提交（§3.4）：已结束的 part 立即可提交，未结束的 part 只提交稳定前缀 |
| N4 | **工具调用**：`tool_call_id`、工具名、`args`、`display {title, summary}`；结果的状态（running / ok / failed / retry / cancelled）、`summary`、`metadata`、失败时的 `{code, message}`。**回放的历史与实时事件提供同一组字段**（`display`、`summary` 由 Server 用同一入口重算） | 工具卡片在 live 与 scrollback 中使用同一视图模型（§5） |
| N5 | **模型重试**：哪个请求被丢弃、`attempt`、`delay`、错误码 | 丢弃 live 中该请求的增量，状态行显示重试（§4.6） |
| N6 | **运行状态**：idle / running、运行开始时间、终态（completed / failed / cancelled / interrupted）与失败的 `{code, message}`、本轮耗时 | 状态行、终态分隔线、Ctrl+C 状态机 |
| N7 | **待交付队列**：每项的 `input_id`、kind（steer / follow_up）、文本预览，按接收顺序；交付后移出 | live 区的排队展示（§9.2） |
| N8 | **compaction**：进行中（trigger）、完成（`tokens_before`、`tokens_after`）、失败（code、message、disabled） | live 单行提示与已提交提示 |
| N9 | **连接状态**：connected / reconnecting（第几次、下次重试时间）/ closed（原因） | 状态行与 footer 的连接提示；断线时禁止提交 |
| N10 | **会话元数据**：会话 ID、执行目录、当前模型名、Agent 定义名、标题 | 会话头、footer |
| N11 | **增量节流**：reducer 合并同一 part 的连续 delta，并以订阅回调通知变化；TUI 用 `useSyncExternalStore` 读取 | 帧率由 Ink 的 `maxFps` 控制，reducer 不需要为 TUI 定时 |

TUI 调用的 Client 动作：

| 动作 | 语义 | 调用点 |
| --- | --- | --- |
| 连接 | 经 Launcher 取得本机 daemon 连接并完成握手 | 入口 |
| 创建会话并订阅 | `cwd`（绝对路径）、缺省 Agent 与模型；返回后 reducer 开始产出状态 | 入口 |
| 提交输入 | 文本、kind（steer / follow_up）、Client 生成的幂等 `input_id`；返回 accepted 或错误 `{code, message}` | Enter、Tab（§9.1） |
| 中断 | 中断当前运行；**返回被撤回的未交付输入**（按接收顺序） | Ctrl+C、Esc（§9.3） |
| 关闭 | 取消订阅并断开 | 退出 |

"中断返回被撤回的输入"是对 Engine 中断语义的需求：中断后未交付的输入不自动开始新一轮，而是从队列撤回、交给发起中断的 Client 放回输入框（Claude Code、Codex 都这样处理）。Ctrl+C 表达的是"停下"，自动开始下一轮会违背这个意图。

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
    面板（单层，可选）
    补全候选（扩展点，可选）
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
- 主题切换（经 §11.5 的扩展点；当前没有入口）。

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
| `local` | TUI 自身 | 未发送的输入、退出提示、连接恢复等本地提示，muted 或 error 色单行 |

规则：

- **思考**：默认折叠。live 区显示 1 行尾部预览（`✻ ` + 最后一个视觉行，前面截断时以 `…` 开头）；结束后只提交摘要行，scrollback 中不出现思考全文。
- **assistant 首块**：同一模型请求的第一个 text 块带 `●`；工具调用之后的新 text part 再次带 `●`。
- **重试**（N5）：被丢弃请求在 live 中的内容立即移除；已经渐进提交的部分不能撤回，提交一条 `retry` 条目说明。状态行显示 `↻ Retrying in 4s (attempt 2) · <code>`。
- **连接**（N9）：reconnecting 期间状态行显示 `⚠ Reconnecting… (attempt N)`，composer 保持可编辑；恢复后如果 epoch 变化按 §3.5 重放，然后提交 `local` 条目 `◦ Reconnected`。closed 时提交 error 条目并保持 TUI 可退出。
- **本地条目** 不属于 transcript，重放时不保留；它们只记录本次 TUI 进程中发生的事。
- 所有文案为英文，与工具名、模型输出和终端习惯一致。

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

`tools/card.ts` 的 `toolCard(call)` 是工具展示的唯一视图模型源，live 与 scrollback 共用：

```ts
interface ToolCardModel {
  status: "running" | "ok" | "failed" | "retry" | "cancelled";
  title: string;              // display.title，如 "Edit"
  subject: string;            // display.summary，如 "src/app.py"
  summary: string | null;     // 结果摘要（N4 的 summary 或失败文案），如 "+3 -1"、"exit code 1"
  body: ToolBody | null;
}

type ToolBody =
  | { kind: "diff"; hunks: DiffHunk[] }
  | { kind: "preview"; lines: string[]; stream: "stdout" | "stderr" | "content"; omitted: number }
  | { kind: "error"; message: string; code: string };
```

headline 为一行：`<glyph> <Title> <subject> · <summary>`。`subject` 超出宽度时中间截断（`src/…/very_long.py`），`summary` 不截断；宽度仍不够时先丢 `summary`。状态文字：running 显示 spinner，ok 显示 `✓`，failed 显示 `✗` 加 summary 中的错误，retry 显示 `↻ invalid arguments, retrying`，cancelled 显示 `■ cancelled`。

富渲染只在**工具名是内置工具且 input/output 通过 `@ello/protocol` 的 `BuiltinTools` 校验**时进行；未知工具、校验失败、retry、failed 一律走通用渲染（`display`、`summary`、状态），永不报错。校验函数由 `@ello/protocol` 提供（对 Client 的需求：导出按工具名校验 input 与 output 的类型守卫），TUI 不手写结构判断。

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

### 7.2 Spinner

- 帧：`· ✢ ✱ ✶ ✻ ✽` 正序再倒序循环，80 ms 一帧（参考 Claude Code；不用 `✳`，它被 `string-width` 判为 emoji 宽度 2，会造成抖动）。帧序列中每个字符的 `string-width` 必须为 1，由测试保证。
- 时钟：一个全局 `useTicker(intervalMs | null)`，只有存在 running 状态时运行；idle 时不产生任何重绘。
- **reduced motion**：`reduced_motion = true`（§12.2）时不运行帧动画，spinner 位置显示静态 `●`，计时每秒更新一次。Ink 屏幕阅读器模式（`INK_SCREEN_READER=true`）下同样按 reduced motion 处理。

### 7.3 Footer

footer 恒为 1 行，参考 Codex 的单行折叠：每个条目有优先级和若干候选文本（从完整到最短），按宽度选择能完整放下的组合，**不截断出半个词**。

```ts
interface FooterItem {
  id: string;
  side: "left" | "right";
  priority: number;          // 越小越重要
  variants: string[];        // 从完整到最短；全部放不下时整项丢弃
  tone?: ThemeToken;
}
```

TUI 自身提供的条目：

| id | side | priority | variants |
| --- | --- | --- | --- |
| `transient` | left | 0 | `ctrl+c again to exit` 等一次性提示（1.5 s 后消失） |
| `connection` | left | 1 | `reconnecting…` / `offline` |
| `hint` | left | 3 | idle：`? for shortcuts`；running：`tab to queue · esc to interrupt`、`tab to queue` |
| `model` | right | 2 | 完整模型名、去掉 provider 前缀的名称 |
| `agent` | right | 4 | 非缺省 Agent 定义名时显示 |
| `cwd` | right | 5 | 执行目录（`~` 缩写）、目录名 |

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
- 空输入显示 muted 占位：idle `Ask anything`；running `Steer the current run, or tab to queue`。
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
2. 命中命令注册表（§11.1）：交给命令执行；没有命中的 `/xxx` 按普通输入发送；
3. 连接不是 connected：不发送，保留文本，提交 `local` 条目 `✗ Not connected; message kept in the input`；
4. 发送 `submit(text, kind)`：idle 时 kind 为 `steer`（启动新一轮，Engine 对两种 kind 在空闲时处理相同）；running 时 Enter 为 `steer`，**Tab 为 `follow_up`**。`input_id` 由 TUI 生成（`uuid` v4），同一次提交的重试复用同一 ID。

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

running 时 Ctrl+C 或 Esc（无面板时）调用中断：

- 状态行切换为 `Interrupting…`，再次按下不重复发送；
- 中断返回的被撤回输入（§2）按接收顺序以空行连接，放到 composer 当前草稿之前，光标置于末尾；
- 运行终态到达后提交 `run-end` 条目 `■ Interrupted`；
- 已经交付给模型的输入不放回（它们已在 transcript 中）。

### 9.4 Ctrl+C 状态机

| 状态 | Ctrl+C |
| --- | --- |
| 面板打开 | 关闭面板（同 Esc） |
| running | 中断（§9.3）；中断中再按无效果 |
| idle，composer 非空 | 清空 composer（草稿进历史） |
| idle，composer 为空 | footer 显示 `ctrl+c again to exit`；1.5 s 内再按一次退出，超时后恢复 |

退出：取消订阅并关闭连接，Ink unmount，然后在终端打印 muted 的 `Session <id>` 一行，退出码 0。运行中的任务由 daemon 继续执行，TUI 退出不中断它（只能从 idle 退出，因此正常路径下没有运行中的任务；连接断开时允许退出）。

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
| `Esc` | 关闭面板；无面板且 running 时中断；否则无效果 |
| `?` | composer 为空时打开快捷键面板 |

快捷键面板（§11.2 的第一个面板）列出本表，`Esc` 或 `?` 关闭。

## 11. 扩展点

后续的斜杠命令、补全、选择器面板和用量 footer 挂在以下扩展点上。它们是包内模块，不从 `@ello/tui` 导出。面板宿主和 footer 注册表在当前已有真实调用方（快捷键面板、TUI 自身的 footer 条目），完整实现；命令注册表和补全宿主在当前没有命令或补全来源，只在提交路由和行数账中保留确定的接入位置，契约在此写定，由第一批命令和补全一并实现。

### 11.1 命令注册表

```ts
interface Command {
  name: string;                 // 不含 "/"，小写连字符
  aliases?: string[];
  summary: string;              // 帮助与补全中显示的一行说明
  argsHint?: string;            // 如 "[markdown|jsonl]"
  run(args: string, ctx: CommandContext): Promise<void> | void;
}

interface CommandContext {
  client: SessionActions;       // §2 的 Client 动作；具体类型由 @ello/client 决定
  print(entry: LocalEntry): void;      // 提交一条 local 条目
  setComposer(text: string): void;
  openPanel(panel: Panel): void;
  resetTranscript(): void;      // 按 §3.5 清屏重放（切换会话、主题后调用）
  exit(): void;
}
```

- 解析：行首 `/` 后到第一个空白为命令名，其余为 `args`；名称和别名都不命中时按普通输入发送（§9.1），因此以 `/` 开头的路径不会被吞掉。
- 命令执行抛出的错误提交为 error 色 `local` 条目，不退出 TUI。
- 当前不注册任何命令。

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
- 当前的调用方：快捷键面板（`?`）。
- 后续调用方 resume picker 的行为由[会话操作](session-ops.md#列表)写定：缺省按当前执行目录与 TUI 的定义 ref 调用 `session.list`，`Ctrl+A` 在"当前目录"与"全部会话"之间切换并从第一页重新请求；全部会话模式下每行显示会话的执行目录；选中其他目录的会话直接 resume，之后的会话头与路径显示以该会话的 `cwd` 为准。`/rewind`、`/fork`、`/export` 的参数与语义见同一文档。

### 11.3 补全宿主

```ts
interface CompletionProvider {
  id: string;
  match(text: string, cursor: number): { from: number; to: number; query: string } | null;
  suggest(query: string, signal: AbortSignal): Promise<Suggestion[]>;
}

interface Suggestion {
  label: string;
  detail?: string;
  insert: string;               // 替换 [from, to) 的文本
  matched?: number[];           // label 中命中字符的下标，渲染时高亮
}
```

- 宿主按注册顺序找第一个 `match` 非空的 provider；文本或光标变化时以 `AbortSignal` 取消上一次查询，100 ms 去抖。
- 候选显示在 composer 上方，至多 6 行（`suggestionRows` 进入 `layoutFrame`）；`↑`/`↓` 选择，`Tab` 接受，`Esc` 关闭候选而不关闭其他东西。
- `from`/`to` 必须落在 grapheme 边界，宿主在替换前校验。
- 当前不注册任何 provider；`suggestionRows` 恒为 0。

### 11.4 Footer 注册表

`registerFooterItem(item: FooterItem)` / `updateFooterItem(id, patch)`；条目参与 §7.3 的折叠。当前的调用方是 TUI 自身的条目（§7.3 表）；用量、context 占比等条目由用量 footer 注册。

### 11.5 主题切换

`setTheme(name)` 写入 §12.2 的设置文件并按 §3.5 重置。当前只在启动时读取主题，切换入口由后续的设置命令提供。

## 12. 入口与本地文件

### 12.1 `ello` 命令

```text
ello [--cwd <dir>]
ello --version
ello --help
ello daemon <status|stop> ...      # 由 daemon 设计定义，入口只做分派
```

- 第一个位置参数为 `daemon` 时分派给 daemon 子命令，其余情况启动 TUI。
- `--cwd` 缺省为进程当前目录；解析为绝对路径（`realpath`）后作为会话执行目录。目录不存在或不是目录：stderr 打印 `ello: --cwd <dir>: not a directory`，退出码 2。
- stdin 或 stdout 不是 TTY：stderr 打印 `ello: interactive terminal required; use ello-server exec for headless runs`，退出码 2。
- 启动顺序：读取本地设置 → Launcher 连接（失败时打印 Launcher 给出的根因，退出码 1）→ 创建会话并订阅（失败时打印 `<message> (<code>)`，退出码 1）→ 挂载 Ink，第一条已提交条目为会话头。
- 每次执行 `ello` 创建新会话；恢复旧会话由 resume picker 提供。
- 发布后 `ello` 是 `@ello/tui` 的 `bin`；开发时 `pnpm --dir client --filter @ello/tui start -- [args]`。

### 12.2 本地文件

TUI 的本地文件位于 `ELLO_HOME/tui/`（`ELLO_HOME` 的解析与 Launcher 一致：环境变量，缺省 `~/.ello`）。它们是 Client 的显示偏好和输入历史，不进入 Server 配置，连接远端 Server 时同样使用本机文件。

`settings.json`：

```json
{ "theme": "dark", "reduced_motion": false }
```

| 字段 | 类型 | 缺省 | 消费方 |
| --- | --- | --- | --- |
| `theme` | `"dark" \| "light"` | `"dark"` | 主题 Provider（§13） |
| `reduced_motion` | `bool` | `false` | spinner（§7.2） |

- 文件不存在时使用缺省值，不创建文件。
- JSON 无法解析、出现未知字段或取值非法：stderr 打印 `ello: <path>: <field>: <reason>`，退出码 2（与 Server 配置的严格校验一致）。

`history.jsonl`：见 §8.4。写入失败只记 `local` 条目一次，不影响使用。

## 13. 主题 token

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

## 14. 文件布局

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
    entries/                每种条目一个渲染函数：header、user、assistant、thinking、notice、compaction、run-end、local
    tools/
      card.ts               toolCard 视图模型与按工具名的分派表（§5）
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
      registry.ts
      Footer.tsx
    extensions/
      commands.ts           命令注册表契约与解析（§11.1）
      panels.tsx            面板宿主（§11.2）
      completion.ts         补全宿主契约（§11.3）
      ShortcutsPanel.tsx
    theme/
      themes.ts             dark、light
      Theme.tsx             Provider 与 useTheme
      glyphs.ts
    ui/
      Spinner.tsx           useTicker、reduced motion
      List.tsx              窗口化列表
    settings.ts             ELLO_HOME/tui/settings.json
  test/
    fixtures/               reducer 状态序列（流式 Markdown、工具、diff、重试、中断、重连）
    support/screen.ts       @xterm/headless 还原终端屏幕与 scrollback
```

同时修改：

- `client/package.json`：`typecheck`、`test` 改为 `pnpm -r` 覆盖全部包；
- `client/README.md`：`@ello/tui` 状态与命令；
- `Makefile`：`make check` 已执行 `pnpm --dir client test`，无需新目标；
- `server/tests/live/test_tui_pty.py`：§15.2 的 PTY 验收。

依赖（实现时固定为当时的最新稳定版本并写入 lockfile）：`ink` 6、`react` 19、`marked`、`remend`、`diff`、`cli-highlight`、`string-width`、`chalk`；开发依赖 `ink-testing-library`、`@xterm/headless`、`vitest`。Python 侧 PTY 验收使用 `pexpect`、`pyte`（`server` 的 dev 依赖组）。

## 15. 测试要点

### 15.1 Vitest（`make check`）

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

### 15.2 PTY 验收（`make test-live`）

`server/tests/live/test_tui_pty.py` 用 pexpect 在 120×40 的 PTY 中启动 `ello`（独立 `ELLO_HOME`，真实模型），pyte 还原屏幕：

1. 发送一个需要读文件和改文件的任务，断言屏幕或 scrollback 中出现 `Read`、`Edit` 卡片、diff 和最终回答；
2. 运行中提交一条 steer，断言队列中出现该项，之后它作为用户消息出现在 transcript 中；
3. 再次运行中按 Ctrl+C，断言出现 `Interrupted`，composer 恢复为可输入且被撤回的输入回到 composer；
4. 空输入连按两次 Ctrl+C，进程以 0 退出，daemon 仍在运行（测试结束时停止它）。

每一步把 pyte 屏幕的文本和原始 ANSI 流保存为截图文件，供人工审阅界面。

### 15.3 人工验收

- IME：在至少一个真实终端（iTerm2、GNOME Terminal、Windows Terminal 之一）开启中文输入法，组合过程中的中间字符不进入缓冲区，候选窗跟随光标；
- Shift+Enter 在支持 kitty 键盘协议的终端中插入换行，其他终端中 `Ctrl+J` 和行尾 `\` 可用。

## 16. 不做

- 审批、权限模式与 Shift+Tab、Plan、Goal、Workspace 界面：产品范围内不做，执行模型是完全信任执行。
- 虚拟滚动与 alt-screen：终端 scrollback 已经提供滚动和搜索，自建视口需要 fork Ink 级别的投入。
- Ink `incrementalRendering`：与 `Static` 输出冲突（§3.1）。
- 宽度变化后重放 scrollback：长会话下重放成本高且会丢失终端里的选择和搜索位置；只重排动态帧。
- 思考全文展开、工具完整输出查看器：scrollback 只写一次，展开需要面板或独立视图，留给后续功能按需设计。
- 自定义主题文件和终端背景色自动探测：两套内置主题已覆盖暗色与亮色。
- Ctrl+R 历史搜索：`↑`/`↓` 浏览已满足当前需求。
- LaTeX、mermaid、OSC 8 超链接、终端内联图片：编码场景收益低，且会引入宽度计算的不确定性。
- Markdown 渲染缓存：已提交内容只渲染一次，live 区只渲染最后一个块，没有可缓存的重复工作。
- bash 运行中的实时输出：协议没有工具输出增量。
- 中断后放回已交付的输入：它们已在 transcript 中，再放回会造成重复提交。
