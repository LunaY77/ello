# 主动性与定时器

主动性与定时器模块让主助手 Agent 能够在未来某个时刻回访原会话（单次提醒 `followup`）或按固定周期在新会话中独立运行（周期日程 `schedule`），并通过默认沉默、免打扰时段顺延与显式 `send_message` 工具避免在无人等待时打扰用户。

## 职责与边界

- **定时器管理与调度**（`timers.py`）：持久化 `followup` 与 `schedule` 两类定时器、5 段 Cron 校验与夏令时求值、补跑与跳过策略、系统日程 `dream` 同步、以及后台轮询循环 `Timers.run()`；
- **时区解析**（`timezone.py`）：统一解析用户本地时区 `owner_zone`，供 Cron 求值、免打扰时段判定与接口展示共用；
- **免打扰时段与发送配额**（`outbox.py`）：`Outbox.quiet_until()` 计算顺延时刻，`Outbox.send_message()` 校验主助手身份、幂等键与单次任务发送次数上限；
- **主助手工具**（`facade_tools.py`）：仅向主助手 Agent（`name == "ello"`）装配 `timer` 与 `send_message` 两个进程内工具；
- **控制面 HTTP 接口**（`proactive_api.py`）：提供 `/v1/timers`、`/v1/timers/{tid}`、`/v1/runs`、`/v1/runs/{rid}/cancel`、`/v1/outbox`。

不负责：

- 定时事件入库后的会话任务与对账（由 `Worker` 负责，见[服务与控制面](shell.md)）；
- `outbox` 分片重试与渠道协议投递（见 [Connector](connector.md) 与[飞书连接器](connectors/feishu.md)）；
- 记忆抽取与 `dream` 提示词内容维护（见 [Memory](memory.md)）。

## 定时器模型与规则（`timers.py`）

定时器持久化在 `ello.db` 的 `timers` 表中，所有时间戳以 UTC 毫秒 ISO 8601 存储，通过 `Timers.local(row)` 转换为本地时区时间 `next_fire_local`。

### 两类定时器

| 属性 | 单次提醒（`followup`） | 周期日程（`schedule`） |
| --- | --- | --- |
| 触发定义 | `at`（ISO 8601，无时区偏移时按用户时区解释）；须满足 `60 秒 < 延迟 <= 365 天` | 5 段标准 `cron` + 显式 IANA `timezone`（默认用户时区） |
| 名称 `name` | 可为空 | 必填，去除首尾空白后 1–40 字符 |
| 提示 `prompt` | 必填，1–4000 字符 | 必填，1–4000 字符 |
| 触发目标会话 | 创建它时所在的原 `session_id` | 每次触发新建独立主助手会话，标题 `<name> · <本地日期>`，关联 `timer_id` |
| 触发后状态 | `active -> done`（`next_fire_at` 置 `NULL`） | 保持 `active`，`next_fire_at` 推进至下一次计划时刻 |
| 暂停后恢复 | `next_fire_at` 保持不变；若已过期则在下一轮立即触发 | 从当前时刻重新计算 `next_fire_at`，不补暂停期间错过的次数 |
| 触发上下文 | `prompt` 与 `scheduled_for` | 除 `prompt` 与 `scheduled_for` 外，附带该日程最近 3 条已发送的 `proactive` 消息（每条截前 2000 字）作为 `previous` |

### 5 段 Cron 最小间隔与夏令时规则（`next_fire`）

`next_fire(cron, zone, after)` 使用 `cronsim` 在指定 IANA 时区的本地墙钟日历上求值：

1. **严格 5 段**：按空白切分必须恰好为 5 段（分 时 日 月 周），拒绝 6 段或别名表达式；
2. **最小间隔 1 小时**：强制校验 `len(times.minutes) == 1`（即分钟段只能匹配单个固定分钟值），防止高频轮询轰炸；
3. **夏令时处理**：
   - **春季不存在的分钟**（拨快跳过）：校验回转后的本地墙钟 `instant.astimezone(zone).replace(tzinfo=None) == wall`，不存在的时刻自动跳过；
   - **秋季重复的分钟**（拨慢回拨）：固定取 `fold=0`，只触发第一次出现；
4. 无有效触发时刻（如不可能的日期）直接抛 `ValueError`。

### 配额与系统日程 `dream`

- **数量上限**：Agent 创建的 `status IN ('active', 'paused')` 定时器总数不得超过 `timers.max_active`（默认 50），超出抛 `TimerConflict`。
- **系统日程 `dream`**：`created_by = 'system'`、`name = 'dream'`，不占用 Agent 配额，禁止通过工具或 `DELETE /v1/timers/{tid}` 删除（返回 `409 A0006`）。
- **配置同步（`ensure_dream`）**：Ello 服务启动时按 `[memory] enabled` 与 `dream_cron` 同步：
  - `enabled = true` 且不存在时自动创建；`cron` / 时区 / 提示词变化时更新；
  - `enabled = false` 时将 `active` 置为 `paused` 且 `next_fire_at = NULL`，以区分于用户手动暂停（手动暂停保留 `next_fire_at`）；
  - 重新启用 `enabled = true` 时仅自动恢复因配置停用的记录，不覆盖用户手动暂停；记忆关闭时禁止手动恢复 `dream`。

### 调度循环、补跑与跳过策略（`Timers.tick`）

`Timers.run()` 每 `timers.poll_seconds`（默认 30 秒）或被 `self.wake` 唤醒（新建、暂停、恢复、取消时立即唤醒）执行 `tick()`，扫描全部 `status = 'active' AND next_fire_at <= now` 的行，每条在独立数据库事务中处理：

- **单次提醒（`followup`）**：总是补跑。写入幂等键 `timer:<tid>:<due_utc>` 的 `timer.due` 事件到原会话，更新状态为 `done`、`next_fire_at = NULL`、`last_event_id` 与 `last_fired_at`。
- **周期日程（`schedule`）**：
  1. 从当前 `next_fire_at` 快进，求出不晚于 `now` 的最晚一次计划时刻 `due` 以及 `now` 之后的下一次时刻 `following`（停机期间错过多次也至多补最晚一次）；
  2. 若满足任一跳过条件，不写事件，仅递增 `skipped += 1` 并将 `next_fire_at` 推进到 `following`：
     - 上一次写出的事件（`last_event_id`）仍处于 `pending` 或 `claimed`（上次尚未处理完，防止堆积）；
     - `now - due > timers.schedule_catchup_hours * 3600`（默认 12 小时，错过太久不再补跑）；
  3. 否则新建日程会话，附带最近 3 条已发送主动消息 `previous`，写入 `timer.due` 事件并更新 `next_fire_at = following`、`last_event_id` 与 `last_fired_at`。

## 默认沉默与免打扰时段

### 默认沉默与 `attended` 机制

- **无人等待（`attended == 0`）**：由 `timer.due`、`delegation.done`、`approval.answered` 等非用户消息触发的任务，事件头渲染为 `reply="not_expected"`。`Worker.finish()` 仅向包含 `owner.message` 的渠道写入 `reply`，因此模型最终回答**默认不会发给用户**；只有确实需要通知用户时，模型才调用 `send_message`。
- **有人等待（`attended == 1`）**：任务领取的事件中含有 `owner.message`（含执行中经 `steer` 并入的用户消息），事件头为 `reply="expected"`，最终非空回答会作为 `reply` 自动投递回来源渠道。

### 免打扰时段顺延（`Outbox.quiet_until`）

`Outbox.quiet_until(now)` 基于 `[quiet_hours]`（默认 `enabled = true`、`start = "23:00"`、`end = "08:00"`）与用户本地时区计算：

- 支持同日区间与跨午夜区间（如 `23:00`–`08:00`）；夏令时回拨导致首个 `end` 不晚于 `now` 时自动切换 `fold=1`；
- **适用范围**：无人等待的 `proactive`（`send_message` 非 `attended` 路径）与无人等待的 `notice`（如重启中断提示）在免打扰时段内自动将 `not_before` 与 `next_attempt_at` 顺延至免打扰时段结束时刻；
- **豁免范围**：用户主动发消息等待的 `reply`、`message`（`attended == 1` 时调用 `send_message`）、`/new` 确认以及审批提示（显式设 `not_before` 或 `kind='approval'` 视 `run_id` 而定；飞书审批批复报错提示显式设 `not_before=now`）不受免打扰时段阻塞。

## 主助手工具（`facade_tools.py`）

`facade_tools(timers, outbox, request)` 仅在 `request.definition.name == "ello"` 时装配以下两个工具（非主助手 Agent 声明它们会在启动校验阶段被拒绝）：

### `timer` 工具

参数模型 `TimerArgs`（`strict=True, extra="forbid"`）通过 `@model_validator` 在进入权限门禁与执行前即完成跨字段合法性校验：

| `action` | 必填字段 | 可选字段 | 行为与返回 |
| --- | --- | --- | --- |
| `once` | `at`、`prompt`（均非空） | 无 | 创建 `followup`，返回 `{timer_id, kind, next_fire_at, next_fire_local}` |
| `recurring` | `name`、`cron`、`prompt`（均非空） | `timezone` | 创建 `schedule`，返回 `{timer_id, kind, next_fire_at, next_fire_local}` |
| `list` | 无（禁止填其他字段） | 无 | 返回全部 `active`/`paused` 定时器列表（`prompt` 截前 200 字，含 `next_fire_local`） |
| `cancel` | `timer_id`（`1 <= id <= 2^63-1`） | 无 | 取消指定定时器（系统日程报错），返回 `{timer_id, status: "cancelled"}` |

### `send_message` 工具

参数模型 `MessageArgs`（`text: str`，1–8000 字符，禁止空白），经 `Outbox.send_message(run_id, call_id, text)` 执行：

- **调用身份校验**：仅允许运行中的主助手任务（`agent='ello' AND status='running'`），或正在执行的已批准 `send_message` 审批调用；
- **幂等性**：使用 `idem_key = run:<run_id>:send:<call_id>`，重复调用直接返回已有记录的 `{outbox_id, channel, deferred_until}`；
- **发送配额**：单次任务写入 `kind IN ('message', 'proactive')` 的总数不得超过 `outbox.max_sends_per_run`（默认 5）；
- **渠道路由**：
  - `attended == True`：发往本轮最新一条 `owner.message` 的来源渠道并带其 `reply_to`，`kind = "message"`，不顺延；
  - `attended == False`：已启用飞书则发往 `"feishu"` 否则 `"app"`，`kind = "proactive"`，处于免打扰时段时顺延并在返回中提供本地时间 `deferred_until`。

## HTTP 控制面接口（`proactive_api.py`）

以下接口均受 Bearer Token 鉴权、停写门禁与游标分页约束（`limit` 默认 50、上限 200）：

| 方法与路径 | 查询参数 / 请求体 | 响应与错误 |
| --- | --- | --- |
| `GET /v1/timers` | `status`（`active \| paused \| done \| cancelled`）、`kind`（`followup \| schedule`）、`cursor`、`limit` | 按 `id DESC` 分页返回定时器（含 `next_fire_local`、`created_by`、`last_fired_at`、`skipped`） |
| `PATCH /v1/timers/{tid}` | `{"status": "paused" \| "active"}` | 暂停或恢复定时器并返回更新后的定时器对象；不存在 `404 A0007`，状态冲突或记忆关闭时恢复 `dream` 返回 `409 A0006` |
| `DELETE /v1/timers/{tid}` | 无 | 将定时器置为 `cancelled`（不删行），返回 `{id, status: "cancelled"}`；系统日程返回 `409 A0006` |
| `GET /v1/runs` | `status`（`running \| completed \| failed \| cancelled \| interrupted`）、`session`、`cursor`、`limit` | 按 `(started_at DESC, id DESC)` 分页返回运行记录，附带 `session_title`、`attended`、`usage` 与 `trigger_kinds` |
| `POST /v1/runs/{rid}/cancel` | 无 | 取消运行中的任务返回 `{cancelled: true}`；不存在 `404 A0007`，已结束 `409 A0006` |
| `GET /v1/outbox` | `kind`（`reply \| message \| proactive \| notice \| approval`）、`status`（`pending \| sent \| dead \| uncertain \| cancelled`）、`cursor`、`limit` | 按 `id DESC` 分页返回跨会话外发队列记录及逐片状态 `parts` |
