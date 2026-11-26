# `delegate`

主助手（`ello`）专用工具，用于向其他可分派 Agent 异步派发后台子任务、续接已有子会话或取消子会话。工具立即返回受理结果，子会话完成后通过收件箱回执事件唤醒主助手。由 Ello 服务进程内注入（`ello/delegation.py`），完整分派与并发调度设计见[分派与 Harness](../modules/delegation.md)。

## 性质

| 属性 | 值 |
| --- | --- |
| 工具名 | `delegate` |
| 所属层 | 服务主助手工具（`ello/delegation.py`） |
| `read_only` / `concurrent_safe` | `False` / `False` |
| 适用 Agent | 仅主助手 `ello` |

工具定义（`definition()`）会自动在描述末尾动态拼接当前目录中所有 `delegable = true` 的可用角色列表（`<name>: <description>`）。

## 参数（`DelegateArgs`）

模型校验采用 `strict=True, extra="forbid"`，并由 `@model_validator(mode="after")` 按 `action` 强制检查字段约束：

| 参数 | 类型 | 说明 |
| --- | --- | --- |
| `action` | `"start" \| "cancel"` | 可选，默认 `"start"` |
| `agent` | `str \| None` | `start` 必填：目标可分派 Agent 名称（须在 `AgentCatalog` 中存在且 `delegable = true`） |
| `task` | `str \| None` | `start` 必填：任务说明，去首尾空白后非空，长度 `1..20000` |
| `cwd` | `str \| None` | `start` 可选：子会话执行目录；续接已有子会话时缺省沿用原子会话 `cwd` |
| `continue_session` | `str \| None` | `start` 可选：要续接的本会话已有子会话 ID |
| `session_id` | `str \| None` | `cancel` 必填：要取消的本会话已有子会话 ID |

### 跨字段约束（`@model_validator`）

- `action == "start"`：必填非空的 `agent` 与 `task`，禁止传入 `session_id`；
- `action == "cancel"`：必填非空的 `session_id`，禁止传入 `agent`、`task`、`cwd`、`continue_session`。

## 行为规则

### 启动与续接（`action = "start"`）

1. **归属与角色校验**：
   - 若指定 `continue_session`，必须在 `sessions` 表中存在且 `parent_id == 当前主助手会话 ID`，否则抛 `ToolError("不是本会话的子会话")`；
   - `agent` 必须是已登记且 `delegable = true` 的定义；续接时还要求 `d.name == child["agent"]` 且 `d.harness == child["harness"]`，否则抛 `ToolError("续接的 Agent 不符")`；
2. **执行目录边界校验**：
   - 调用 `resolve_boundary(home, config, definition, cwd_arg, known=credentials)` 解析并检查目标目录；目录不存在或不在该 Agent 定义与全局 `[execution].grants` 授权范围内时抛 `ToolError("执行目录不存在或不在授权目录内")`；
   - 续接已有子会话时，解析后的 `cwd` 必须与子会话原有 `cwd` 完全一致，否则抛 `ToolError("续接不能更改执行目录")`；
3. **幂等入队**：
   - 以 `external_id = f"task:{parent_session_id}:{ctx.call_id}"` 写入 `events` 表（`source="delegation"`, `kind="delegation.task"`）；同一调用重入时复用先前创建的子会话 ID；
   - 新建子会话时在 `sessions` 表登记 `parent_id`、`parent_call_id`、`title=task[:40]` 与 `cwd`；
4. **并行上限与排队计数**：
   - 全局非主助手任务并行上限由 `[delegation].max_parallel` 控制（默认 `3`）；
   - `queued_behind` 计算当前已在运行的非主助手任务数加上排在本子会话之前的待执行分派数超出 `max_parallel` 的部分：`max(0, running + queue.index(sid) + 1 - max_parallel)`；子会话已在运行不在队列中时为 `0`。

返回：

```json
{
  "child_session_id": "019363f2a1b0...",
  "status": "accepted",
  "queued_behind": 0
}
```

### 取消（`action = "cancel"`）

- 校验 `session_id` 属于当前主助手会话的子会话；
- 调用 `worker.cancel_session(child_id, clear_pending=True)`：
  - 清空该子会话尚未执行的 `pending` 分派事件（为其补写 `cancelled` 回执）；
  - 若该子会话有正在运行的 run，触发取消；
- 返回：

```json
{
  "session_id": "019363f2a1b0...",
  "cancelled": true,
  "was": "running"
}
```

`was` 取值说明：

| `was` | `cancelled` | 含义 |
| --- | --- | --- |
| `"running"` | `true` | 子会话当时正在运行，已发送取消信号（可能同时清除了后续排队事件） |
| `"queued"` | `true` | 子会话尚未开始运行，其排队中的待执行事件已清除并回执取消 |
| `"already_ended"` | `false` | 子会话既无正在运行的 run，也没有排队事件（早已结束） |

## 错误行为

所有业务失败统一抛出 `ToolError`（`B2101`）：

- 目标 `session_id` / `continue_session` 不是本主助手会话的子会话；
- `agent` 不存在、不可分派（`delegable = false`）或续接时角色/Harness 不一致；
- `cwd` 不存在、不在授权目录边界内或续接时试图变更目录。
