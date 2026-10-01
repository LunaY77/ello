# 定时任务

状态：设计。依赖 [Engine](engine.md) 的输入队列和[存储](storage.md)的 SQLite 数据库；协议方法并入[协议设计](../protocol/README.md)。

定时任务是一个持久化计划：在指定时间，或按 cron 规则，向目标会话投递一条普通输入。到期时，`ScheduleService` 经 Engine 把输入放进目标会话的输入队列，之后由已有的 Session、ReAct Loop 和 ToolScheduler 完成执行。它不创建 Agent，也没有自己的执行循环。

## 职责与边界

`ello_server/schedule/` 拥有：

- 定时任务的领域模型：触发规则、时区、启用状态、下次触发时间、最近一次结果；
- `ScheduleService`：创建、列出、修改、删除；到期扫描与投递；领域事件；
- `ScheduleStore` 端口。本机实现 `SqliteScheduleStore` 放在 `storage/`，与会话投影共用同一个 SQLite 文件；
- [schedule 工具](../tools/schedule.md)；
- cron 表达式的校验与求值：封装 `cronsim`，只有 `schedule/cron.py` 导入它。

不负责：

- 输入的排队、交付给模型的时机、会话的打开与运行：属于 Engine；
- 把运行结果送到 IM：Channel 订阅本模块的事件和会话事件（见[与 Channel 的结果投递](#与-channel-的结果投递)）；
- 协议编解码和连接管理：属于协议层和 Transport；
- 分布式调度与多进程互斥：同一 `ELLO_HOME` 只有一个进程运行扫描（[宏观架构 §3.6](../design/architecture.md#36-进程所有权)）。

依赖方向：

```text
daemon / claw server 入口 ──> ScheduleService.start(engine)
assembly ──> schedule（ScheduleService、ScheduleTool）、storage（SqliteScheduleStore）
schedule ──> engine（Engine）、agent.tools（Tool 基类）、errors、cronsim
storage  ──> schedule（Schedule 模型、ScheduleStore 端口）
engine、session、agent 不导入 schedule；schedule 不导入 storage、protocol、assembly。
```

`ScheduleService` 直接依赖 `Engine` 类型。Engine 是投递的唯一实现，测试使用真实的 Engine 加 `FunctionModel`，所以这里不另建投递端口。

## 数据模型

`schedule/model.py`。全部模型继承 `_Model`（`frozen=True, extra="forbid"`），可以直接用作协议 payload。

```python
class CronTrigger(_Model):
    """按 cron 规则重复触发。"""

    kind: Literal["cron"] = "cron"
    expr: str        # 5 字段：minute hour day-of-month month day-of-week；校验见“时间与时区”


class OnceTrigger(_Model):
    """在一个时刻触发一次。"""

    kind: Literal["once"] = "once"
    at: AwareDatetime  # 存储与返回都是 UTC


type Trigger = Annotated[CronTrigger | OnceTrigger, Field(discriminator="kind")]
type FireOutcome = Literal["delivered", "skipped", "failed"]


class ScheduleFire(_Model):
    """一次到期的处理结果。"""

    scheduled_at: AwareDatetime        # 本次对应的计划时刻（UTC）
    fired_at: AwareDatetime            # 实际处理时刻（UTC）
    outcome: FireOutcome
    error_code: ErrorCode | None = None  # 仅 failed


class Schedule(_Model):
    """一个定时任务。"""

    id: str                            # 12 位小写十六进制，secrets.token_hex(6)
    session_id: str                    # 目标会话
    prompt: str                        # 1..8000 字符，到期时投递的正文
    trigger: Trigger
    timezone: str                      # IANA 时区名；cron 求值与展示使用
    enabled: bool
    next_fire_at: AwareDatetime | None # enabled 时非空；暂停或失效时为 None
    created_at: AwareDatetime
    updated_at: AwareDatetime
    last_fire: ScheduleFire | None = None


class ScheduleSpec(_Model):
    """创建定时任务的输入；工具与协议共用。"""

    session_id: str
    prompt: str = Field(min_length=1, max_length=8000)
    trigger: Trigger
    timezone: str | None = None        # None 时取服务的默认时区


class ScheduleUpdate(_Model):
    """修改定时任务；None 表示不改。"""

    prompt: str | None = Field(default=None, min_length=1, max_length=8000)
    trigger: Trigger | None = None
    timezone: str | None = None
    enabled: bool | None = None
```

`CronTrigger.expr` 和各处的 `timezone` 用 `field_validator` 校验（见[时间与时区](#时间与时区)），失败时 Pydantic 抛 `ValidationError`：协议层映射为 `A0002`，工具得到 `RetryPromptPart`。

| 字段 | 消费方 |
| --- | --- |
| `Schedule.id` | 工具的 delete、pause、resume；`schedule.update`、`schedule.delete`；投递输入的幂等 ID |
| `session_id` | 投递目标；工具按当前会话过滤；App 跳转到目标会话 |
| `prompt` | 投递正文；工具与 App 列表展示 |
| `trigger` | 计算下次触发；App 编辑表单；工具输出中的规则描述 |
| `timezone` | cron 求值；工具与 App 以该时区显示时间 |
| `enabled` | 扫描过滤；工具的 pause、resume；App 的暂停开关 |
| `next_fire_at` | 扫描条件（有索引）；工具与 App 显示“下次触发” |
| `created_at`、`updated_at` | App 列表排序；工具 list 的排序 |
| `last_fire` | App 和工具显示“最近一次结果”；Channel 识别来自定时任务的运行 |
| `ScheduleFire.scheduled_at` | 投递输入的幂等 ID；投递正文中的计划时间 |
| `fired_at` | 展示补跑的延迟（与 `scheduled_at` 比较） |
| `outcome`、`error_code` | App 显示跳过或失败原因；失败日志 |

### 不变量

- `enabled == (next_fire_at is not None)`：暂停、一次性任务失败后，两者同时改变。
- 时刻一律以 UTC 存储和返回。`timezone` 只参与 cron 求值和展示（ya-claw 的约定）：服务器换了时区，已存的计划时刻不会变。
- 一次性任务投递成功后删除，不保留“已完成”状态，触发过的内容已经在目标会话的记录里。投递失败时保留并置为暂停，`last_fire` 记录失败原因，用户可以 resume 重试或删除。
- 每个会话最多 50 个定时任务（`MAX_SCHEDULES_PER_SESSION`），用来防止模型在循环中不断创建任务，与 Claude Code 的上限相同。

## 时间与时区

### cron 表达式

`schedule/cron.py` 是唯一导入 `cronsim`（固定为 `cronsim==2.7`）的模块：

```python
def validate_cron(expr: str) -> str:
    """校验 5 字段 cron 表达式，返回去掉首尾空白的表达式。

    Raises:
        ValueError: 字段数不是 5，或 cronsim 拒绝（越界、不可能的日期如 `0 0 30 2 *`）。
    """

def next_after(expr: str, tz: ZoneInfo, after: datetime) -> datetime:
    """`after` 之后（严格大于）第一个匹配时刻，返回 UTC。"""

def last_at_or_before(expr: str, tz: ZoneInfo, at: datetime) -> datetime:
    """`at` 及之前最近一个匹配时刻，返回 UTC；补跑时用来确定计划时刻。"""
```

- 只接受标准 5 字段。`cronsim` 也接受 6 字段（含秒），这里按字段数拒绝；`@daily` 这类别名由 `cronsim` 拒绝。
- 日与星期同时受限时取“或”，与 Vixie cron 一致（`0 0 13 * 5` 是每月 13 日和每个周五）；支持 `L`、`W`、`#` 等扩展，由 `cronsim` 解析。
- 选 `cronsim` 而不选 `croniter`：它没有依赖，直接用 `zoneinfo` 做时区计算；构造时就拒绝不可能的日期；夏令时的处理与 Debian cron 一致。`croniter` 依赖 `python-dateutil`，而且在秋季重叠时段会触发两次。

### 时区

- `Schedule.timezone` 是 IANA 时区名，用 `zoneinfo.ZoneInfo` 校验，失败时报 `ValueError`。缺省值是 `ScheduleService` 构造时传入的 `default_timezone`。
- 默认时区由装配根在启动时确定：依次取 `TZ` 环境变量（去掉开头的 `:`）、`/etc/localtime` 符号链接指向的 `zoneinfo/` 之后的路径，都无法得到有效的 IANA 名时用 `UTC`，并记一条 warning 日志。claw 部署通过 compose 的 `TZ` 设定用户所在时区。`TZ` 已经在 claw 的环境变量白名单中，模型的 `bash date` 看到的时区因此与调度一致。
- cron 在任务自己的时区求值（下面的时刻已经用 `cronsim 2.7` 验证）：
  - 春季跳过的时段：`30 2 * * *`（America/New_York）在 3 月 8 日 03:00 触发一次，之后每天恢复 02:30。
  - 秋季重复的时段：`30 1 * * *` 只在第一次出现的 01:30 触发；`*/15 1 * * *` 在两个 01 点内都按 15 分钟触发。
- 一次性任务的 `at` 是绝对时刻，与时区无关。工具接受不带偏移的本地时间，按任务时区解释；处在春季跳过的时段或秋季重复的时段时，按 `fold=0` 取较早的偏移（标准库的默认行为）。

### 时钟

`ScheduleService(clock=...)` 注入 `Callable[[], datetime]`，返回带时区的当前时刻，缺省为 `lambda: datetime.now(UTC)`。所有“现在”都从这里取：创建时校验 `at`、计算 `next_fire_at`、扫描、`fired_at`。离线测试用可以前进的假时钟，再直接调用 `tick()`。

挂钟跳变（NTP 校正、休眠唤醒）不需要专门处理。向前跳时，到期的任务按[补跑规则](#启动与补跑)只触发一次；向后跳时，`next_fire_at` 只是来得更晚。

## 触发

### 扫描

调度用轮询扫描，不在内存里维护定时器（参考 ya-claw 的 `ScheduleDispatcher`）。重启后的状态全部来自数据库，不需要恢复挂起的 timer。

```text
start(engine) -> 后台任务 _loop：
  while True:
      await tick()
      await asyncio.sleep(TICK_SECONDS)      # 1 秒

tick():
  now = clock()
  for schedule in await store.due(now):      # enabled 且 next_fire_at <= now，按 next_fire_at、id 升序
      await _fire(schedule.id, now)
```

- 精度是秒级。`next_fire_at` 有索引，每次扫描只是一条带索引的查询，所以不按“下一个到期时刻”计算睡眠时间，也不在创建任务时唤醒循环。
- 一次扫描处理全部到期任务，不设每轮上限。每个会话最多 50 个任务，扫描量有上界。
- `tick` 中单个任务抛出的未知异常记 `logger.exception`，记为 `failed`（`A0001`），然后继续处理下一个任务；循环本身不因此退出。

### 一次到期

`_fire(schedule_id, now)` 在服务锁内执行：

1. 重新 `store.get(schedule_id)`。任务已删除、已暂停，或 `next_fire_at > now`（扫描之后被修改过）时直接返回。
2. 计划时刻 `scheduled_at`：cron 任务取 `last_at_or_before(expr, tz, now)`，也就是错过的多个时刻中最晚的那个；一次性任务取 `trigger.at`。
3. 判断目标会话是否忙（cron 任务才判断，见下）。忙时结果为 `skipped`，不投递。
4. 否则投递：`input_id = schedule_input_id(schedule.id, scheduled_at)`，以 follow_up 的方式把[投递正文](#投递正文)交给 Engine。
   - 成功：`delivered`。
   - `SessionNotFoundError`、`SessionInvalidError`：`failed`，并把任务置为暂停。目标会话已经不存在或无法打开，下一次也不会成功。
   - `SessionLockedError`（会话被 exec 占用）：`failed`，任务保持启用。
   - 其他 `ElloError`：`failed`，记录它的错误码。未知异常：`failed`（`A0001`），记 `logger.exception`。
5. 写回：`last_fire = ScheduleFire(scheduled_at, fired_at=now, outcome, error_code)`。cron 任务的 `next_fire_at = next_after(expr, tz, now)`。一次性任务 `delivered` 时删除，`failed` 时 `enabled=False, next_fire_at=None`。
6. 记一条 info 日志（`schedule_id`、`session_id`、`scheduled_at`、`outcome`），然后发布 `ScheduleFired`。一次性任务被删除时再发布 `ScheduleDeleted`。

每次到期都只处理一次，不论结果如何都不重试：`skipped` 和 `failed` 只记录，下一次按规则计算。这和 ya-claw 不同，它会把 pending 的触发一直重试到成功为止。

```python
def schedule_input_id(schedule_id: str, scheduled_at: datetime) -> str:
    """投递输入的幂等 ID：`schedule:<id>:<scheduled_at 的 UTC 毫秒>`，不超过 40 个字符。"""
```

### 会话忙时跳过

“忙”指目标会话已经在 Engine 中打开，并且正在运行，或者还有已接收但尚未交付的输入。没有打开的会话不算忙：投递时由 Engine 打开它。

- cron 任务：忙时 `skipped`，即上一次还在运行时跳过并记录。按会话判断，而不是只看本任务上一次投递的那一轮。目标会话正在处理用户的任务时，定时输入不插进去，也不排在后面堆积。
- 一次性任务：不跳过。忙时也投递，作为 follow_up 排在当前运行之后。它只有一次机会，跳过就等于丢失。
- 投递一律使用 follow_up，不用 steer：判断“空闲”和投递之间如果有用户输入抢先开始了一轮运行，定时输入只会排在这一轮之后，不会改变用户任务的方向。

### 投递正文

交给 Engine 的文本：

```text
[Scheduled task <id>, scheduled for 2026-10-02 09:00 Asia/Shanghai]
<prompt>
```

首行由服务生成，时间以任务时区显示，补跑时可以看出延迟了多久。模型因此知道这条输入来自定时任务，而不是用户此刻在场输入的。用户在 App 的 transcript 中看到的也是这段文本。

### 启动与补跑

补跑不是单独的代码路径。进程停止期间到期的任务，在 `start` 之后的第一次 `tick` 中满足 `next_fire_at <= now`，按[一次到期](#一次到期)处理：

- cron 任务错过多个时刻时只触发一次，计划时刻取最晚的那个，`next_fire_at` 从 `now` 之后重新计算。错过的触发因此只补跑一次，不会连续触发一串。
- 一次性任务不论过期多久都补跑一次，投递正文给出原定时间。
- 补跑同样受忙时规则约束：cron 任务的目标会话在启动时忙（Engine 正在交付重启前遗留的输入），这次补跑记为 `skipped`，不再重试。

`start(engine)` 必须在 `engine.start()` 返回之后调用。这时有遗留输入的会话已经重新打开，忙闲判断才准确。

### 并发、取消与崩溃

- **服务锁**：一个 `asyncio.Lock` 覆盖 `_fire` 的每个任务，以及 create、update、delete、delete_session。同一任务的触发与修改因此不会交错。锁内对 Engine 的调用只做“打开会话、持久化输入”，不等待运行，不会与运行中的 schedule 工具调用形成循环等待。锁内的 Engine 调用可能要恢复一个会话，这期间修改操作需要等待，可以接受。
- **取消**：`stop()` 取消循环任务并等待它结束。取消发生在投递之后、写回之前时，按崩溃处理。
- **崩溃**：顺序是先投递再写回，所以是至少一次。崩溃发生在两者之间时，重启后同一任务会再次到期：
  - 计划时刻相同时，`input_id` 相同，Engine 按幂等 ID 去重，输入不会重复进入历史。目标会话此时可能正在运行这条输入，于是 cron 任务被记为 `skipped`。这只影响记录的结果，不影响交付。
  - 重启时已经越过下一个计划时刻时，按补跑规则多投递一次。这是唯一可能出现重复投递的窗口，它不超过一次补跑。
- **多进程**：只有 daemon 或 claw server 调用 `start`；exec 不扫描。exec 中的 schedule 工具写入同一个数据库，任务由正在运行的 daemon 在下一次扫描中执行；没有 daemon 时，等它下次启动再补跑。

## 对 Engine 的需求

本模块只消费 Engine，以下是对它的需求，具体签名以 [Engine](engine.md) 为准：

1. **按会话查询是否忙**：同步返回“已打开，并且正在运行或有未交付的输入”。未打开的会话返回否，并且不触发打开。
2. **按会话投递一条 follow_up 文本输入，带调用方给出的幂等 ID**：未打开时先打开会话；持久化之后即返回，不等待运行。同一 ID 再次投递时不重复入队，也不报错。
3. **失败按 Session 的异常抛出**：会话不存在抛 `SessionNotFoundError`，会话损坏抛 `SessionInvalidError`，会话被占用抛 `SessionLockedError`，Engine 已停止抛它自己的错误。本模块按错误码记录。
4. **启动顺序**：`engine.start()` 返回时，有遗留输入的会话已经打开；`stop`/`drain` 之前，入口先调用 `schedules.stop()`。

幂等 ID 的格式由本模块的 `schedule_input_id` 决定，不超过队列允许的 128 个字符。

## 对存储的需求

按[存储](storage.md)的迁移约定，在同一个 SQLite 文件中新增一张表，迁移脚本放在 `storage/` 的迁移目录中，接在当时的 head 之后：

| 列 | 类型 | 说明 |
| --- | --- | --- |
| `id` | TEXT PRIMARY KEY | `Schedule.id` |
| `session_id` | TEXT NOT NULL | 目标会话；有索引，用于按会话列出、计数和删除 |
| `prompt` | TEXT NOT NULL | |
| `trigger_json` | TEXT NOT NULL | `Trigger` 的 JSON |
| `timezone` | TEXT NOT NULL | |
| `enabled` | INTEGER NOT NULL | 0/1 |
| `next_fire_at_ms` | INTEGER | UTC 毫秒；`(enabled, next_fire_at_ms)` 联合索引，用于扫描 |
| `created_at_ms`、`updated_at_ms` | INTEGER NOT NULL | |
| `last_fire_json` | TEXT | `ScheduleFire` 的 JSON |

- 不对 `sessions` 建外键。`sessions` 是可以重建的投影，定时任务却是只存在于数据库中的权威状态，重建投影不能连带删除它们。会话删除时，由删除流程显式调用 `delete_session`。
- 不建 `schedule_fires` 历史表。“最近一次结果”已经满足 App 和工具的需要，每次触发另外留一条日志。

## 公共契约

`ello_server.schedule` 导出：`ScheduleService`、`ScheduleStore`、`ScheduleTool`、`Schedule`、`ScheduleSpec`、`ScheduleUpdate`、`CronTrigger`、`OnceTrigger`、`Trigger`、`ScheduleFire`、`FireOutcome`、`ScheduleEvent`、`ScheduleChanged`、`ScheduleDeleted`、`ScheduleFired`、`ScheduleNotFoundError`、`ScheduleLimitError`、`schedule_input_id`、`MAX_SCHEDULES_PER_SESSION`。

### ScheduleStore（`schedule/store.py`）

```python
class ScheduleStore(Protocol):
    """定时任务的持久化端口；本机实现为 storage.SqliteScheduleStore。"""

    async def insert(self, schedule: Schedule) -> None: ...
    async def get(self, schedule_id: str) -> Schedule | None: ...
    async def list(self, session_id: str | None = None) -> list[Schedule]:
        """按 created_at、id 升序；session_id 为 None 时列出全部。"""
    async def count(self, session_id: str) -> int: ...
    async def due(self, now: datetime) -> list[Schedule]:
        """enabled 且 next_fire_at <= now，按 next_fire_at、id 升序。"""
    async def replace(self, schedule: Schedule) -> None:
        """整行覆盖；不存在时什么也不做。"""
    async def delete(self, schedule_id: str) -> bool:
        """返回是否删除了一行。"""
    async def delete_session(self, session_id: str) -> list[str]:
        """删除该会话的全部任务，返回被删除的 id。"""
```

| 方法 | 调用方 |
| --- | --- |
| `insert`、`count` | `ScheduleService.create` |
| `get` | `update`、`delete`、`_fire`（锁内重读） |
| `list` | `ScheduleService.list`（工具按会话，App 列全部） |
| `due` | `tick` |
| `replace` | `update`、`_fire` 写回 |
| `delete`、`delete_session` | `delete`、`delete_session`、一次性任务投递成功 |

离线测试使用 `SqliteScheduleStore` 加临时数据库，不另写内存实现。

### ScheduleService（`schedule/service.py`）

```python
class ScheduleService:
    """定时任务的增删改查、到期扫描和投递；投递经 Engine 进入目标会话的输入队列。"""

    def __init__(self, store: ScheduleStore, *, default_timezone: str = "UTC",
                 clock: Callable[[], datetime] = _utc_now) -> None: ...

    @property
    def default_timezone(self) -> str: ...
    def now(self) -> datetime:
        """注入时钟的当前时刻（UTC）；工具用它计算 delay_seconds 和显示当前时间。"""

    async def create(self, spec: ScheduleSpec) -> Schedule:
        """创建并启用。

        Raises:
            InvalidParameterError: 一次性任务的 at 不晚于 now（A0004）。
            ScheduleLimitError: 该会话已有 MAX_SCHEDULES_PER_SESSION 个任务（B2402）。
        """

    async def list(self, session_id: str | None = None) -> list[Schedule]: ...

    async def update(self, schedule_id: str, change: ScheduleUpdate, *, session_id: str | None = None) -> Schedule:
        """修改；session_id 非空时要求任务属于该会话。

        Raises:
            ScheduleNotFoundError: 不存在，或不属于 session_id（B2401）。
            InvalidParameterError: 新的一次性 at 不晚于 now（A0004）。
        """

    async def delete(self, schedule_id: str, *, session_id: str | None = None) -> None:
        """Raises: ScheduleNotFoundError（同上）。"""

    async def delete_session(self, session_id: str) -> None:
        """删除目标为该会话的全部任务；会话删除流程调用。"""

    def subscribe(self, listener: Callable[[ScheduleEvent], None]) -> Callable[[], None]:
        """注册事件监听器，返回取消函数。监听器同步调用，不得阻塞或抛出。"""

    async def start(self, engine: Engine) -> None:
        """绑定 Engine 并启动扫描循环；第一次 tick 立即执行（启动补跑）。重复调用抛 RuntimeError。"""

    async def stop(self) -> None:
        """取消扫描循环并等待结束；未启动时什么也不做。"""

    async def tick(self) -> None:
        """处理一轮到期任务；扫描循环与离线测试调用。未 start 时抛 RuntimeError。"""
```

| 方法 | 调用方 |
| --- | --- |
| `create` | schedule 工具 `create`；`schedule.create` |
| `list` | 工具 `list`（`session_id=ctx.session_id`）；`schedule.list` |
| `update` | 工具 `pause`、`resume`（带 `session_id`）；`schedule.update` |
| `delete` | 工具 `delete`（带 `session_id`）；`schedule.delete` |
| `delete_session` | 会话删除流程（先关闭会话，再删除任务和会话记录） |
| `subscribe` | 协议层（每个连接一个监听器，推送 `schedule.*` 通知）；Channel |
| `start`、`stop` | daemon 与 claw server 入口 |
| `tick` | `_loop`；离线测试 |
| `now`、`default_timezone` | schedule 工具 |

CRUD 不需要 Engine，所以 `ScheduleService` 由装配根构造（工具在 build 时就要持有它），Engine 在入口处 `start` 时才绑定。

修改的规则：

- 只改 `prompt` 时不重新计算 `next_fire_at`。
- 改 `trigger` 或 `timezone`：任务启用时，按新规则从 `now` 重新计算。
- `enabled: True -> False`：`next_fire_at = None`。
- `enabled: False -> True`：cron 任务取 `next_after(now)`，暂停期间错过的时刻不补；一次性任务取 `trigger.at`，已经过去时会在下一次扫描立即触发（失败后 resume 等于重试一次）。
- `enabled` 不变的修改不影响 `last_fire`。

`create` 和 `update` 不检查 `session_id` 对应的会话是否存在。协议层在 `schedule.create` 中先确认会话存在；工具的会话就是当前会话。

### 事件

```python
class ScheduleChanged(_Model):
    type: Literal["schedule.changed"] = "schedule.changed"
    schedule: Schedule                       # create、update 之后的状态

class ScheduleDeleted(_Model):
    type: Literal["schedule.deleted"] = "schedule.deleted"
    schedule_id: str
    session_id: str

class ScheduleFired(_Model):
    type: Literal["schedule.fired"] = "schedule.fired"
    schedule: Schedule                       # 写回后的状态；一次性任务已被删除时是删除前的最后状态
    fire: ScheduleFire
    input_id: str | None                     # 仅 delivered：投递输入的幂等 ID

type ScheduleEvent = Annotated[ScheduleChanged | ScheduleDeleted | ScheduleFired, Field(discriminator="type")]
```

| 事件 | 消费方 |
| --- | --- |
| `ScheduleChanged` | App 同步任务列表（多个 Client 同时打开时） |
| `ScheduleDeleted` | App 移除列表项（含一次性任务投递后自动删除） |
| `ScheduleFired` | App 更新“最近一次结果”和“下次触发”；Channel 识别由定时任务开始的运行（`input_id`） |

触发只发布 `ScheduleFired`，不另外发布 `ScheduleChanged`：`ScheduleFired.schedule` 已经是写回后的完整状态。

### 错误码

新增 `B24xx` 定时任务号段（[错误码规范](error-codes.md)）：

| 错误码 | 枚举名 | 异常 | 含义 |
| --- | --- | --- | --- |
| `B2401` | `SCHEDULE_NOT_FOUND` | `ScheduleNotFoundError` | 定时任务不存在，或不属于调用方所在的会话 |
| `B2402` | `SCHEDULE_LIMIT` | `ScheduleLimitError` | 该会话的定时任务数已达上限 |

其他失败沿用已有错误码：cron 表达式、时区非法，或字段组合不对，是参数校验失败（`A0002`，Pydantic `ValidationError`）；一次性任务的时间已经过去，是 `InvalidParameterError`（`A0004`，与 Engine 共用 `errors/` 中的同一个类）；目标会话不存在是 `SESSION_NOT_FOUND`（`B2001`）。`ScheduleFire.error_code` 记录的是投递失败时 Engine 抛出的错误码（`B2001`、`B2007`、`B2009` 等）。

### 协议方法与通知

并入[协议设计](../protocol/README.md)，`params` 和 `result` 直接使用上面的模型：

| 方法 | params | result | 错误 | 消费方 |
| --- | --- | --- | --- | --- |
| `schedule.list` | `{session_id?: str}` | `{schedules: Schedule[], default_timezone: str}` | — | App 定时任务列表；会话详情中的任务 |
| `schedule.create` | `ScheduleSpec` | `{schedule: Schedule}` | `A0002`、`A0004`、`B2001`、`B2402` | App 新建 |
| `schedule.update` | `{schedule_id, change: ScheduleUpdate}` | `{schedule: Schedule}` | `A0002`、`A0004`、`B2401` | App 编辑、暂停、恢复 |
| `schedule.delete` | `{schedule_id}` | `{}` | `B2401` | App 删除 |

- `default_timezone` 是 App 新建表单的默认时区。App 也可以提交浏览器的 IANA 时区。
- cron 的人类可读说明由 App 生成，Server 不返回，因为它的语言和措辞属于界面。
- 通知 `schedule.changed`、`schedule.deleted`、`schedule.fired` 的 payload 是对应的事件模型。协议层在握手完成后为每个连接 `subscribe` 一个监听器，把事件放进该连接的发送队列，不需要单独订阅。事件量很小（每次增删改或触发一条），TUI 忽略它们。
- 方法都是本机与远端共用。远端连接已经通过 bearer token 认证（完全信任执行），不按会话限制访问。

### 装配

`Assembly` 增加一个字段 `schedules: ScheduleService`：

```python
store = SqliteScheduleStore(database)                 # database 是存储模块构造的同一个 Database
schedules = ScheduleService(store, default_timezone=_system_timezone())
# runtime_for 构造 AgentRuntime 时：tools=(ScheduleTool(schedules), ...)
```

- `_system_timezone()` 是装配根中读取 `TZ` 和 `/etc/localtime` 的函数（见[时区](#时区)）。读取环境变量只发生在装配根。
- `ScheduleTool` 放进每个 runtime 的 `tools` 工具目录，不进入 `BUILTIN_TOOLS`。它是否对模型可见，仍由定义的 `tools` 列表决定：内置 `claw` 定义选用它，`ello` 定义不选（见[不做](#不做)）。
- daemon 和 claw server 入口：`await engine.start()`，然后 `await assembly.schedules.start(engine)`；停止时先 `await assembly.schedules.stop()`，再 drain 或停止 Engine。exec 不调用 `start`。
- 新增依赖 `cronsim==2.7`（BSD 许可，没有传递依赖），写进 `server/pyproject.toml` 的 `dependencies`。
- 不新增配置字段：扫描间隔和数量上限是常量，时区来自系统。

## 与 Channel 的结果投递

定时任务触发的运行就是目标会话中的普通运行，它的输出走会话事件。本模块只提供 `ScheduleFired` 领域事件，不直接调用 Channel：

1. Channel 把外部会话（例如一个飞书私聊）映射到 Ello 会话。由这个会话中的模型创建的定时任务，目标就是这个会话。
2. 到期时，Channel 从 `subscribe` 收到 `ScheduleFired(outcome="delivered", input_id=...)`，就知道目标会话即将开始一轮不是由它发起的运行，于是：
   - 按 `schedule.session_id` 找到映射的外部会话；没有映射时不处理（例如 App 中创建的会话），结果只在 App 中可见；
   - 向该会话发送进度卡片和最终回答，与入站消息触发的运行一致；卡片标题可以注明来自定时任务 `<id>`。
3. `skipped` 和 `failed` 不向外部会话发消息，只记录在 `last_fire` 中，App 可以看到。这避免了每分钟的任务在会话忙时每分钟发一条“已跳过”。

因此 Channel 需要支持一种能力：为映射会话中“不是由入站消息发起的运行”主动发送输出。后台任务完成后开始的新一轮运行，同样需要这个能力。

## 文件布局

```text
ello_server/
├── schedule/
│   ├── __init__.py        # 公共导出（见上）
│   ├── model.py           # 触发规则、Schedule、ScheduleSpec、ScheduleUpdate、ScheduleFire、事件
│   ├── cron.py            # validate_cron、next_after、last_at_or_before；唯一导入 cronsim 的模块
│   ├── store.py           # ScheduleStore 端口
│   ├── service.py         # ScheduleService、schedule_input_id、投递正文
│   └── tool.py            # ScheduleTool（schedule 工具）
├── storage/
│   ├── schedule_store.py  # SqliteScheduleStore
│   └── migrations/        # 新增一个 revision：schedules 表
├── errors/__init__.py     # SCHEDULE_NOT_FOUND、SCHEDULE_LIMIT 与对应异常
└── assembly/build.py      # Assembly.schedules、_system_timezone、runtime 的 tools
```

`schedule/tool.py` 不放在 `agent/tools/builtin/`。它需要构造时注入的服务，不是 `BUILTIN_TOOLS` 中的无状态工具；放在 `schedule/` 中，依赖方向就是 `schedule → agent.tools`，Agent 核心不知道定时任务（[Agent 架构 §3.5](../design/agent.md#35-agentruntime)）。

不删除代码：当前没有任何定时任务的实现。

## 测试要点

离线测试（`tests/unit/schedule/`、`tests/integration/test_schedule.py`）：真实 `SqliteScheduleStore` 加临时数据库、真实 Engine 加 `FunctionModel`、可前进的假时钟，直接调用 `tick()`。

- 正常：
  - cron 任务在到期的那次 `tick` 投递，目标会话收到带首行的输入并完成一轮运行，`next_fire_at` 前进到下一个匹配时刻；
  - 一次性任务（`at` 和 `delay_seconds` 两种方式）到期投递后被删除，并依次发布 `ScheduleFired` 和 `ScheduleDeleted`；
  - 目标会话未打开时，投递会打开它；
  - `list` 按会话过滤；`schedule_input_id` 的格式与长度。
- 边界：
  - 时钟前进 3 天后再 `tick`：每日任务只投递一次，计划时刻是最近一次匹配，`next_fire_at` 晚于 `now`；
  - 重启补跑：关闭服务和 Engine，时钟越过两个计划时刻，重建后 `start`，只投递一次；
  - 时区：`Asia/Shanghai` 的 `0 9 * * *` 对应 UTC 01:00；America/New_York 的春季跳过与秋季重复按[时区](#时区)一节的时刻触发；服务器默认时区与任务时区不同时，以任务时区为准；带偏移和不带偏移的 `at`；
  - 暂停后到期不触发；恢复后 cron 任务不补暂停期间的时刻；失败的一次性任务 resume 后在下一次 `tick` 投递；
  - 删除后到期不触发；`tick` 读出任务后、`_fire` 之前任务被删除或暂停，不投递；
  - 每个会话第 51 个任务被拒绝（`B2402`），其他会话不受影响。
- 忙时：
  - 目标会话正在运行（用一个等待 `asyncio.Event` 的 `FunctionModel` 卡住运行）时，cron 任务记为 `skipped`，不进入队列，`next_fire_at` 照常前进；
  - 同样情况下，一次性任务作为 follow_up 投递，当前运行结束后开始新一轮。
- 非法输入：6 字段 cron、`@daily`、`61 * * * *`、`0 0 30 2 *`、未知时区、过去的 `at`、`prompt` 为空或超过 8000 字符；工具中 `create` 缺少触发规则或同时给出两种触发规则时得到 `RetryPromptPart`；别的会话的 `schedule_id` 得到 `B2401`。
- 下游失败：
  - 目标会话已删除：`failed`（`B2001`），任务被暂停；
  - 会话被另一个写入者占用：`failed`（`B2009`），任务保持启用；
  - Engine 抛未知异常：`failed`（`A0001`），同一轮中其他任务照常处理，循环继续；
  - 数据库写入失败：异常记日志，循环继续。
- 取消：`stop()` 在投递过程中取消循环，循环任务结束；重建后同一计划时刻再次到期，Engine 按 `input_id` 去重，历史中只有一条该输入。
- 事件：create、update、delete 各发布一个对应事件；监听器取消后不再收到；监听器抛出异常时记日志，不影响服务。

`make test-live`（`tests/live/test_live_schedule.py`）：用 `claw` 定义（或选用 `schedule` 的测试定义）打开会话，让真实模型“一分钟后提醒我喝水，内容是 DRINK-WATER”。断言模型调用了 `schedule` 的 `create`，`next_fire_at` 落在 `now + 50..70 秒`。然后把假时钟前进 61 秒再 `tick`：目标会话收到投递的输入，模型完成这一轮，回答中包含 `DRINK-WATER`，任务已删除。

## 不做

- 内置 `ello` 定义不选用 `schedule`：本机 coding 会话大多经 exec 运行，没有扫描循环。需要定时任务的本机用户可以在自己的定义中选用它，由 daemon 执行。
- 每次运行新建会话或 fork 会话（ya-claw 的 `isolate_session`、`fork_session`）：定时任务投递到目标会话；需要隔离时可以对一个专用会话建任务。
- 手动“立即触发”：没有调用方。需要时由 App 增加，并为它设计 Client 提供的幂等 ID。
- 触发历史表：只保留最近一次结果，历史在日志中。
- 过期太久的一次性任务不再补跑：错过的触发一律补跑一次，投递正文写明原定时间，由模型决定怎么处理。
- 任务的自动过期（Claude Code 的 7 天上限）：claw 的每日任务需要长期存在，靠每个会话 50 个的上限防止失控。
- 触发时间加随机抖动：Claude Code 加抖动是为了分散整个用户群对 API 的请求，单用户部署没有这个问题。
- `[schedule]` 配置段：扫描间隔、上限和时区都没有需要按部署调整的调用方。
- 多进程或多节点互斥：同一 `ELLO_HOME` 只有一个进程扫描（宏观架构 §3.6）。
