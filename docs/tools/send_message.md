# `send_message`

主助手（`ello`）专用工具，用于经外发队列（`Outbox`）向用户发送消息。在无人值守任务（如定时器到期、后台分派回执唤醒）中，这是主助手主动通知用户的唯一途径；当有用户在等待时，主助手的最终回答会自动回复，无需重复调用本工具。由 Ello 服务进程内注入（`ello/facade_tools.py`），投递、免打扰时段与渠道路由详见[定时与主动触达](../modules/schedule.md)与[服务与控制面](../modules/shell.md)。

## 性质

| 属性 | 值 |
| --- | --- |
| 工具名 | `send_message` |
| 所属层 | 服务主助手工具（`ello/facade_tools.py`） |
| `read_only` / `concurrent_safe` | `False` / `False` |
| 适用 Agent | 仅主助手 `ello` |

## 参数（`MessageArgs`）

模型校验采用 `extra="forbid"`：

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `text` | `str` | 是 | 消息正文，长度 `1..8000`（`min_length=1, max_length=8000`），且去掉首尾空白后必须非空 |

## 路由与免打扰时段（`Outbox.send_message`）

1. **幂等键**：按 `idem_key = f"run:{run_id}:send:{ctx.call_id}"` 去重；相同调用重复执行（含崩溃恢复）直接返回已入箱记录的 `outbox_id`、`channel` 与 `deferred_until`，不重复投递；
2. **调用资格**：仅允许主助手（`agent = 'ello'`）正在运行的 run，或其经用户批准正在执行的 `send_message` 审批调用；
3. **单次任务配额**：同一 `run_id` 在 `outbox` 中 `kind IN ('message', 'proactive')` 的条目数达到 `[outbox].max_sends_per_run`（默认 **`5`** 条）时拒绝；
4. **`attended` 与 `proactive` 路由**：
   - **有人在等（`runs.attended = true`）**：查找本次任务最近一条 `owner.message` 事件的来源渠道与 `reply_to`，写入 `kind = "message"`，立即投递，**不受免打扰时段限制**（`deferred_until` 为 `null`）；
   - **无人值守（`runs.attended = false`）**：路由到外部触达渠道（已注册 `feishu` 时为 `"feishu"`，否则为 `"app"`），写入 `kind = "proactive"`；检查免打扰时段 `[quiet_hours]`（默认开启 `23:00`–`08:00`，按用户时区判定）：
     - 若当前处于免打扰时段，将 `not_before` 顺延至免打扰时段结束时刻，并在返回中提供 `deferred_until`（用户时区的 ISO 8601 字符串）；
     - 否则立即投递（`deferred_until` 为 `null`）。

## 返回结构

```json
{
  "outbox_id": 42,
  "channel": "feishu",
  "deferred_until": "2026-11-26T08:00:00+08:00"
}
```

- `outbox_id`：外发队列记录主键；
- `channel`：目标渠道（`"feishu"` 或 `"app"`）；
- `deferred_until`：被免打扰时段顺延时的预计投递本地时间（ISO 8601）；未顺延时为 `null`。

## 错误行为

校验失败或超出约束时捕获 `ValueError` 并转为 `ToolError`（`B2101`）：

- `text` 全空白或超过 `8000` 字符（`"消息须为 1 到 8000 字符"`）；
- 非主助手任务或任务已结束且非合法执行中审批（`"只有主助手任务或它已批准的调用能发消息"`）；
- 单次任务发送次数已达 `[outbox].max_sends_per_run`（默认 5 条）上限（`"本次任务发消息数已达上限"`）。
