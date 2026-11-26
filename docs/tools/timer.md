# `timer`

主助手（`ello`）专用工具，用于创建、列出与取消持久化的定时器（一次性提醒与周期重复日程）。由 Ello 服务进程内注入（`ello/facade_tools.py`），底层状态持久化在 `ello.db` 的 `timers` 表中，完整调度语义见[定时与主动触达](../modules/schedule.md)。非主助手 Agent 不可使用。

## 性质

| 属性 | 值 |
| --- | --- |
| 工具名 | `timer` |
| 所属层 | 服务主助手工具（`ello/facade_tools.py`） |
| `read_only` / `concurrent_safe` | `False` / `False` |
| 适用 Agent | 仅主助手 `ello` |

## 参数（`TimerArgs`）

模型校验采用 `strict=True, extra="forbid"`，并由 `@model_validator(mode="after")` 按 `action` 强制检查字段互斥与非空约束：

| 参数 | 类型 | 说明 |
| --- | --- | --- |
| `action` | `"once" \| "recurring" \| "list" \| "cancel"` | **必填**，定时器操作类型 |
| `at` | `str \| None` | 仅 `once` 使用：一次性提醒的触发时刻（ISO 8601 字符串，无时区偏移时按用户时区解释；必须晚于当前时间 **超过 60 秒** 且 **不超过 365 天**） |
| `cron` | `str \| None` | 仅 `recurring` 使用：五段标准 Cron 表达式（`分 时 日 月 周`），要求每次触发间隔不小于一小时（`CronSim` 的 `minutes` 集合长度必须为 1） |
| `name` | `str \| None` | 仅 `recurring` 使用：周期日程名称，去首尾空白后非空，总长 `1..40` 字符 |
| `timezone` | `str \| None` | 仅 `recurring` 可选：求值 Cron 的 IANA 时区名（如 `"Asia/Shanghai"`），缺省使用用户时区 |
| `prompt` | `str \| None` | `once` 与 `recurring` 必填：到期时交给模型执行的提醒或任务说明，去首尾空白后非空，总长 `1..4000` 字符 |
| `timer_id` | `int \| None` | 仅 `cancel` 使用：要取消的定时器编号（`1 <= timer_id <= 2**63 - 1`） |

### 跨字段约束（`@model_validator`）

| `action` | 必填非空字段 | 可选字段 | 禁止传入字段 |
| --- | --- | --- | --- |
| `once` | `at`、`prompt` | 无 | `cron`、`name`、`timezone`、`timer_id` |
| `recurring` | `name`、`cron`、`prompt` | `timezone`（传入时须非空） | `at`、`timer_id` |
| `list` | 无 | 无 | 除 `action` 外的任何字段 |
| `cancel` | `timer_id` | 无 | `at`、`cron`、`name`、`timezone`、`prompt` |

违反上述约束会在 `ToolScheduler` 参数校验阶段返回 `outcome="retry"`。

## 返回结构

返回 JSON 序列化后的字典或列表：

- **`once` / `recurring`**：
  ```json
  {
    "timer_id": 12,
    "kind": "followup",
    "next_fire_at": "2026-11-26T01:00:00.000Z",
    "next_fire_local": "2026-11-26T09:00:00+08:00"
  }
  ```
  - `once` 对应 `kind: "followup"`，到期后在原会话中触发一次运行；
  - `recurring` 对应 `kind: "schedule"`，每次到期创建一条以 `<name> · <本地日期>` 命名的新会话。
- **`list`**：返回所有 `status IN ('active', 'paused')` 的定时器列表（按 `id` 升序）：
  ```json
  [
    {
      "timer_id": 1,
      "kind": "schedule",
      "name": "dream",
      "prompt": "整理持久记忆……",
      "cron": "0 4 * * *",
      "status": "active",
      "next_fire_local": "2026-11-26T04:00:00+08:00"
    }
  ]
  ```
  其中 `prompt` 截取前 200 个字符。
- **`cancel`**：
  ```json
  {
    "timer_id": 12,
    "status": "cancelled"
  }
  ```

## 配额与错误行为

业务校验失败捕获 `(ValueError, KeyError, OverflowError)` 后统一转为 `ToolError`（`B2101`）：

- **时间与格式错误**：`at` 非合法 ISO 8601、延迟不在 `(60 秒, 365 天]` 内；`cron` 非五段、间隔小于一小时或无有效触发时刻；`timezone` 非有效 IANA 时区；`name` 超出 `1..40` 字符或 `prompt` 超出 `1..4000` 字符；
- **数量上限**：由 Agent 创建且处于 `active` / `paused` 状态的定时器总数达到 `[timers].max_active`（默认 `50`）时，抛 `ToolError("定时器数量已达上限")`（系统日程如 `dream` 不计入该上限）；
- **取消限制**：`timer_id` 不存在、状态不是 `active`/`paused`、或尝试取消 `created_by == "system"` 的系统日程（如 `dream`）时，均返回 `ToolError`。
