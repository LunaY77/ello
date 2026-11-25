# `send_message`

门面（`ello`）专用工具，用于经发件箱（`Outbox`）向主人发送消息。在无人值守运行（如定时器到期、后台委派回执唤醒）中，这是门面主动通知主人的唯一途径；当有主人在等待时，门面的最终回答会自动回复，无需重复调用本工具。由外壳进程内注入（`ello/facade_tools.py`），投递、安静时段与渠道路由详见[定时与主动触达](../modules/schedule.md)与[外壳与常驻服务](../modules/shell.md)。

## 性质

| 属性 | 值 |
| --- | --- |
| 工具名 | `send_message` |
| 所属层 | 外壳门面工具（`ello/facade_tools.py`） |
| `read_only` / `concurrent_safe` | `False` / `False` |
| 适用 Agent | 仅门面 `ello` |

## 参数（`MessageArgs`）

模型校验采用 `extra="forbid"`：

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `text` | `str` | 是 | 消息正文，长度 `1..8000`（`min_length=1, max_length=8000`），且去掉首尾空白后必须非空 |

## 路由与安静时段（`Outbox.send_message`）

1. **幂等键**：按 `idem_key = f"run:{run_id}:send:{ctx.call_id}"` 去重；相同调用重复执行（含崩溃恢复）直接返回已入箱记录的 `outbox_id`、`channel` 与 `deferred_until`，不重复投递；
2. **调用资格**：仅允许门面（`agent = 'ello'`）正在运行的 run，或其经主人批准正在执行的 `send_message` 审批单调用；
3. **单次运行配额**：同一 `run_id` 在 `outbox` 中 `kind IN ('message', 'proactive')` 的条目数达到 `[outbox].max_sends_per_run`（默认 **`5`** 条）时拒绝；
4. **`attended` 与 `proactive` 路由**：
   - **有人在等（`runs.attended = true`）**：查找本次运行最近一条 `owner.message` 事件的来源渠道与 `reply_to`，写入 `kind = "message"`，立即投递，**不受安静时段限制**（`deferred_until` 为 `null`）；
   - **无人值守（`runs.attended = false`）**：路由到外部触达渠道（已注册 `feishu` 时为 `"feishu"`，否则为 `"app"`），写入 `kind = "proactive"`；检查安静时段 `[quiet_hours]`（默认开启 `23:00`–`08:00`，按主人时区判定）：
     - 若当前处于安静时段，将 `not_before` 顺延至安静时段结束时刻，并在返回中提供 `deferred_until`（主人时区的 ISO 8601 字符串）；
     - 否则立即投递（`deferred_until` 为 `null`）。

## 返回结构

```json
{
  "outbox_id": 42,
  "channel": "feishu",
  "deferred_until": "2026-11-26T08:00:00+08:00"
}
```

- `outbox_id`：发件箱记录主键；
- `channel`：目标渠道（`"feishu"` 或 `"app"`）；
- `deferred_until`：被安静时段顺延时的预计投递本地时间（ISO 8601）；未顺延时为 `null`。

## 错误行为

校验失败或超出约束时捕获 `ValueError` 并转为 `ToolError`（`B2101`）：

- `text` 全空白或超过 `8000` 字符（`"消息须为 1 到 8000 字符"`）；
- 非门面运行或运行已结束且非合法执行中审批单（`"只有门面运行或它已批准的调用能发消息"`）；
- 单次运行发送次数已达 `[outbox].max_sends_per_run`（默认 5 条）上限（`"本次运行发消息数已达上限"`）。
