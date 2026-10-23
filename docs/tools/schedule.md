# schedule

在当前会话中创建、列出、暂停、恢复和删除[定时任务](../modules/schedule.md)。到期时，任务的 `prompt` 作为一条新输入投递回当前会话，模型在那一轮中完成任务。

工具类 `ScheduleTool(service: ScheduleService)` 位于 `schedule/tool.py`，由装配根构造后放进 `AgentRuntime.tools`，不在 `BUILTIN_TOOLS` 中。模型能否看到它，由定义的 `tools` 是否列出 `schedule` 决定。

## 参数

一个工具加 `action` 参数，而不是五个工具：模型面对的是一个 `schedule` 工具，五个动作共享任务 id 和输出格式。参数是一个扁平模型，不使用判别联合，因为部分模型对 `oneOf` schema 的调用错误更多。

| 参数 | 类型 | 默认 | 说明 |
| --- | --- | --- | --- |
| `action` | `Literal["create", "list", "pause", "resume", "delete"]` | 必填 | |
| `prompt` | `str`，1..8000 字符 | None | `create` 必填：到期时投递的指令 |
| `cron` | `str` | None | `create` 三选一：5 字段 cron，按 `timezone` 求值 |
| `at` | `datetime` | None | `create` 三选一：一次性时刻，ISO 8601；不带偏移时按 `timezone` 解释 |
| `delay_seconds` | `int`，60..31_536_000 | None | `create` 三选一：一次性，从现在起若干秒后 |
| `timezone` | `str` | None | `create` 可选：IANA 时区名，缺省为服务的默认时区 |
| `schedule_id` | `str` | None | `pause`、`resume`、`delete` 必填 |

`model_validator` 检查组合：`create` 必须有 `prompt`，并且 `cron`、`at`、`delay_seconds` 恰好给出一个；`pause`、`resume`、`delete` 必须有 `schedule_id`。与当前动作无关的参数被忽略。校验失败由 ToolScheduler 生成 `outcome = "retry"` 的 tool 消息。`cron` 和 `timezone` 的格式也在参数模型中校验（复用 `validate_cron` 和时区校验），所以同样得到 `outcome = "retry"` 的 tool 消息。

`delay_seconds` 存在的原因：系统指令中只有日期（`Today's date`），没有当前时刻。“十分钟后提醒我”这类请求用相对时间最不容易出错。下限 60 秒和扫描精度一致，上限是一年。

模型可见的描述：

```text
Manage scheduled tasks for this conversation. When a task fires, its prompt is delivered back into this conversation as a new message, and you carry it out then.

- create: requires prompt and exactly one of cron, at, delay_seconds.
  - cron: standard 5-field expression "minute hour day-of-month month day-of-week", evaluated in timezone. "0 9 * * 1-5" is 09:00 on weekdays. No seconds field, no @daily aliases.
  - at: one-time ISO 8601 time, e.g. "2026-10-02T15:30". Without an offset it is read in timezone.
  - delay_seconds: one-time, this many seconds from now (at least 60). Prefer it for relative requests like "in 10 minutes".
  - timezone: IANA name such as "Asia/Shanghai"; defaults to the server timezone shown in results.
  Write the prompt as a self-contained instruction to yourself: it will arrive later without the surrounding context.
- list: show this conversation's tasks with their ids and next run times.
- pause / resume / delete: require schedule_id from create or list.

One-time tasks are removed after they fire. A recurring run is skipped if this conversation is still busy at that moment. Runs missed while the server was down fire once after it restarts. After creating a task, tell the user when it will next run.
```

参数描述：`prompt`：`Instruction delivered when the task fires`；`cron`：`5-field cron expression, e.g. "30 8 * * *"`；`at`：`One-time ISO 8601 time`；`delay_seconds`：`One-time delay from now, in seconds (>= 60)`；`timezone`：`IANA timezone name`；`schedule_id`：`Task id from create or list`。

## 行为

`ctx.session_id` 为 None（没有会话的 Agent）时，任何动作都返回 `ToolError`：`Scheduled tasks need a session`。

| 动作 | 调用 |
| --- | --- |
| `create` | 构造 `ScheduleSpec(session_id=ctx.session_id, prompt, trigger, timezone)`，其中 `cron` 对应 `CronTrigger`；`at` 不带偏移时用 `ZoneInfo(timezone or service.default_timezone)` 补上，再对应 `OnceTrigger`；`delay_seconds` 对应 `OnceTrigger(at=service.now() + delay)`。然后 `service.create(spec)` |
| `list` | `service.list(session_id=ctx.session_id)` |
| `pause` / `resume` | `service.update(schedule_id, ScheduleUpdate(enabled=False/True), session_id=ctx.session_id)` |
| `delete` | `service.delete(schedule_id, session_id=ctx.session_id)` |

- 目标总是当前会话，模型不能指定别的会话。`list`、`pause`、`resume`、`delete` 也只作用于当前会话的任务：别的会话的 id 按不存在处理。管理全部任务由 App 完成。
- 工具属性：`read_only = False`、`concurrent_safe = False`、`blocking`，没有 `timeout`（只访问本地数据库）。

## 输出

结构化输出 `ScheduleOutput`：

| 字段 | 类型 | 写入 metadata | 消费方 |
| --- | --- | --- | --- |
| `action` | 同参数 | 是 | `result_summary` |
| `schedules` | `list[Schedule]` | 是 | 模型文本；App 可以按工具名渲染任务卡片 |
| `now` | `AwareDatetime` | 否（`exclude=True`） | 模型文本中的当前时间 |
| `default_timezone` | `str` | 否（`exclude=True`） | 模型文本 |

`create`、`pause`、`resume` 的 `schedules` 是被操作的那一个任务；`delete` 是删除前的任务；`list` 是全部任务。

模型文本，时间以各自任务的时区显示，格式为 `YYYY-MM-DD HH:MM <tz>`：

```text
Created schedule 3f9a0c1b2d4e: cron "0 9 * * *" (Asia/Shanghai). Next run: 2026-10-02 09:00 Asia/Shanghai.
Current time: 2026-10-01 14:03 Asia/Shanghai.
```

```text
Created schedule 7b21e0aa9c3f: once at 2026-10-01 14:13 Asia/Shanghai.
Current time: 2026-10-01 14:03 Asia/Shanghai.
```

```text
2 schedules in this conversation (current time: 2026-10-01 14:03 Asia/Shanghai):
- 3f9a0c1b2d4e: cron "0 9 * * *" (Asia/Shanghai), next 2026-10-02 09:00, last delivered 2026-10-01 09:00
  Prompt: Summarize yesterday's unread emails
- 7b21e0aa9c3f: once at 2026-10-01 14:13 (Asia/Shanghai), paused, last failed (B2009) 2026-10-01 14:13
  Prompt: Remind the user to drink water
```

- 没有任务时：`No schedules in this conversation (current time: ...).`
- `pause`、`resume`、`delete`：`Paused schedule <id>.`、`Resumed schedule <id>. Next run: <time>.`、`Deleted schedule <id>.`
- `Prompt:` 只显示第一行，最多 200 个字符，超出部分以 `…` 结尾。

展示：`display(args)` 为 `Schedule` / 摘要。`create` 的摘要是 `cron "<expr>"`、`at <at>` 或 `in <n>s`，加上 prompt 的前 60 个字符；`list` 为 `list`；其余动作为 `<action> <schedule_id>`。`result_summary(output)`：`create` 为 `Next run <next_fire_at 的展示时间>`；`list` 为 `<n> schedules`；其余为 `Paused`、`Resumed`、`Deleted`。

## 截断与上限

列表最多 50 项（每个会话的上限），prompt 只显示首行并截断到 200 个字符，因此输出有上界，不另外截断。

## 错误

| 情况 | 结果 |
| --- | --- |
| 参数组合不对、cron 或时区非法、`delay_seconds` 越界 | 参数校验失败，ToolScheduler 生成 `outcome = "retry"` 的 tool 消息 |
| 没有会话 | `ToolError`：`Scheduled tasks need a session` |
| `at` 不晚于当前时间（`InvalidParameterError`） | `ToolError`：`Time <at> is in the past (current time: <now>)` |
| 达到上限（`ScheduleLimitError`） | `ToolError`：`This conversation already has 50 schedules. Delete one first.` |
| id 不存在或属于别的会话（`ScheduleNotFoundError`） | `ToolError`：`Unknown schedule: <id>. Use action "list" to see this conversation's schedules.` |
| 其他异常 | ToolScheduler 按未知异常处理（`InternalError`） |

工具在 `call` 中捕获这三种服务异常，再以同一文案抛出 `ToolError`（B2101），交还模型。

## 测试要点

三种 `create` 方式各自得到的 `next_fire_at`（`delay_seconds` 基于注入时钟）、不带偏移的 `at` 按 `timezone` 解释、默认时区；`list` 只包含当前会话的任务，按创建时间排序，空列表文案；`pause`/`resume` 改变 `enabled` 和 `next_fire_at`；`delete` 后 `list` 不再出现；别的会话的 id 得到 Unknown 文案；参数组合错误（缺少 `prompt`、两种触发规则同时给出、`pause` 缺少 `schedule_id`）、6 字段 cron、未知时区、`delay_seconds=30` 都得到 `outcome = "retry"` 的 tool 消息；过去的 `at`、第 51 个任务的文案；没有会话时的文案；metadata 中有 `action` 和 `schedules`，没有 `now`；`display` 与 `result_summary`；工具描述与参数 schema 是固定文本。
