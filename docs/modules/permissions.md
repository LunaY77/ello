# 权限门禁与审批流

权限门禁（`permissions.py`）在原生工具实际执行前提供基于规则的拦截与人工审批能力。它同时覆盖主助手 `ello` 与所有原生被分派 Agent（如 `coder`）；外部 Harness（如 `claude-coder`）使用其自身权限模式，不经过本模块。

## 职责与边界

- **规则判定**（`permissions.py:decide`）：按 `[permissions]` 配置的 `deny_tools`、`ask_tools`、`ask_bash` 判定 `allow`、`ask` 或 `deny`；
- **内核 `tool_gate` 接入**（`scheduler.py`、`harness/native.py`、`shell.py`）：在内核工具参数校验并规范化之后、工具执行之前拦截调用；
- **审批持久化与状态机**（`permissions.py:Approvals`）：创建待审批记录、防覆盖快照 `read_version` 保存、App 与飞书双通道批复、串行审批执行器、崩溃恢复；
- **通道入口**（`proactive_api.py`、`connectors/feishu.py`）：提供 App HTTP 审批接口与飞书聊天回复拦截。

不负责：

- OS 级 shell 沙箱（`ask_bash` 为字符串模式匹配，不解析 shell AST，详见[分派与 Harness](delegation.md#执行边界与凭据过滤boundarypy)）；
- 外发队列投递重试（审批提示复用 `Outbox`，见 [Connector](connector.md)）。

## 规则配置与判定优先级

规则定义在 `$ELLO_HOME/config.toml` 的 `[permissions]` 节（修改需重启 `ello serve`）：

```toml
[permissions]
deny_tools = []
ask_tools = []
ask_bash = [
  "git push*",
  "gh pr create*",
  "gh pr merge*",
  "gh issue comment*",
  "gh pr comment*",
  "gh release create*",
]
```

`decide(rules, tool, arguments)` 判定顺序严格遵循 **`deny` 优先于 `ask`**：

1. 若 `tool in rules.deny_tools` → 返回 `"deny"`；
2. 若 `tool in rules.ask_tools`，或 `tool == "bash"` 且 `fnmatch(arguments["command"].strip(), pattern)` 命中 `rules.ask_bash` 任一模式 → 返回 `"ask"`；
3. 其余 → 返回 `"allow"`。

## 内核 `tool_gate` 接入与参数规范化

`Shell.__init__` 在构造 `NativeHarness` 时将 `partial(self.approvals.gate, req.session_id, req.run_id)` 注入为 `AgentRuntime.tool_gate`。

在内核 `ToolScheduler._execute()`（`ello_agent/tools/scheduler.py`）中，单次工具调用的执行顺序为：

1. **工具存在性校验**：未知工具直接返回 `retry`；
2. **Pydantic 参数校验**：`args = tool.args_type.model_validate_json(call_arguments(call))`（含工具自定义的 `@model_validator`，如 `timer` 与 `delegate` 的跨字段约束）。参数非法直接返回 `retry` 给模型修正，**不会**生成无效审批打扰用户；
3. **参数规范化后入闸**：校验通过后，调度器先通过 `args.model_dump_json(exclude_unset=True, by_alias=True)` 生成规范化 JSON 构造 `normalized_call`，再调用 `await self._gate(normalized_call, ctx)`。这确保审批记录中保存的 `arguments`、摘要 `summary`、`args_hash` 以及批准后执行的参数均一致且保留工具字段别名。

### `Approvals.gate()` 拦截动作

1. **按 `(session_id, call_id)` 幂等查重**：若该调用已有审批记录，直接返回已提交回执；
2. **`allow`**：返回 `None`，调度器继续正常执行工具；
3. **`deny`**：返回失败工具结果 `Message.tool(cid, "这个操作被用户的规则禁止。", outcome="failed")`；
4. **`ask`**：在单事务内完成：
   - **防覆盖快照（`read_version`）**：若工具为 `edit` 或 `write`，计算规范化目标路径 `Path(os.path.normpath(ctx.env.cwd / arguments["file_path"]))`，调用 `ctx.file_state.snapshot(path)` 仅导出该文件上次 `read` 时的路径与修改时间 JSON（**不含文件内容**）存入 `approvals.read_version`；
   - **写入审批记录**：计算 `summary = f"{name} {raw}"[:200]` 与 `args_hash = sha256(f"{name}\n{raw}")`，插入 `status = 'pending'` 的 `approvals` 行；
   - **通知用户**：向 `outbox` 写入 `kind = "approval"`、`idem_key = f"approval:{aid}"` 的通知（已启用飞书发往 `feishu`，否则 `app`），正文为 `需要你批准 #<aid>：<summary>。回复「同意 <aid>」或「拒绝 <aid>」。`；
   - **返回给模型**：返回带 `metadata={"approval_id": aid}` 的工具消息，明确告知“已提交用户审批（#`<aid>`），不要重试或换别的方式做同一件事；结果会作为新消息到来”。原任务随后照常结束或继续其他步骤，不阻塞事件循环。

## 审批状态机

```text
                ┌── 用户拒绝 ──────────────────────────────► denied
                │
pending ────────┼── 用户同意 ──► allowed ──► executing ──┬── 执行成功 (ok=True)  ──► executed
                                                │        ├── 执行失败 (ok=False) ──► failed
                                                │        └── 服务崩溃重启恢复     ──► uncertain
```

| 状态 | 含义 | 是否发送 `approval.answered` 事件 |
| --- | --- | --- |
| `pending` | 等待用户批复 | 否 |
| `denied` | 用户拒绝，`result = "用户已拒绝。"` | 是（`decision="denied", status="denied"`） |
| `allowed` | 用户已同意，等待审批执行器领取 | 否（等待执行完成） |
| `executing` | 审批执行器已领取，正在执行工具 | 否 |
| `executed` | 执行成功，`result` 保存截断至 8000 字符的输出 | 是（`decision="allowed", status="executed"`） |
| `failed` | 执行失败（`ok=False`、工具抛 `ElloError` 或其他异常），`result` 保存失败原因 | 是（`decision="allowed", status="failed"`） |
| `uncertain` | 执行中途服务崩溃重启，由 `approvals.recover()` 标记，不自动重试 | 是（`decision="allowed", status="uncertain"`） |

## 双通道批复（App 与飞书）

两处批复最终均调用 `Approvals.answer(aid, allow, via, message_id=...)`：在事务内确认记录存在（否则抛 `KeyError`）且 `status == 'pending'`（否则抛 `AlreadyAnswered`）。拒绝时直接置 `denied` 并写 `approval.answered` 事件回原会话；允许时置 `allowed` 并唤醒审批执行器 `self.wake.set()`。

### App 侧（`proactive_api.py`）

- `GET /v1/approvals`：支持 `status` 单值筛选（`pending | allowed | denied | executing | executed | failed | uncertain`）与游标分页，返回完整 `arguments` JSON（供前端精确渲染每个参数）及 `session_title`；
- `POST /v1/approvals/{aid}`：请求体严格要求 `{"decision": "allow" | "deny"}`，调用 `answer(aid, ..., "app")` 并返回更新后的审批记录；编号不存在返回 `404 A0007`，已处理返回 `409 B2013`。

### 飞书侧（`connectors/feishu.py`）

飞书入站处理在同一事务内用正则 `(同意|允许|拒绝)(?:\s*[#＃]?(\d+))?[。.!！]?` 拦截全文匹配的审批批复：

- **带编号批复**（如 `同意 12`、`拒绝 #12`、`允许＃12。`）：校验正整数范围后调用 `approvals.answer(aid, allow, "feishu", message_id=mid)`。若编号不存在或已处理，向飞书回复提示消息（`not_before=now` 不顺延）；
- **不带编号批复**（如 `同意`、`允许`、`拒绝`）：
  - 当前无 `pending` 审批记录：不拦截，按普通聊天消息继续入库；
  - 当前恰有 1 条 `pending` 审批记录：直接批复该条；
  - 当前有多条 `pending` 审批记录：拦截并回复所有待批记录的 `#<id>：<摘要前40字>` 列表，提示用户补带编号重答；
- **局部唯一去重（`answer_mid`）**：飞书成功批复时将该消息的 `message_id` 写入 `approvals.answer_mid`（库上建有 `CREATE UNIQUE INDEX approvals_answer_mid ON approvals(answer_mid) WHERE answer_mid IS NOT NULL`）。配合 `FeishuSource.receive()` 入口对 `events`、`approvals.answer_mid`、`outbox.idem_key` 的三表联查，彻底防止飞书长连接重投同一条批复消息导致误批下一条审批或变成普通对话。

## 审批执行器与原任务外执行

`Approvals.run(self._execute_approval)` 作为服务核心循环之一，单任务串行领取 `status = 'allowed'` 的审批记录（按 `id ASC`），先在事务内将状态推进为 `executing` 后再执行工具，避免重复执行。

### `Shell._execute_approval` 与 `NativeHarness.execute`

审批通过时原任务通常已经结束，因此执行器在**原任务之外**独立构造环境并执行该工具调用：

1. **前置核查**（`shell.py:_execute_approval`）：确认会话仍存在、Agent 定义文件仍存在且 `harness == "native"`；然后调用 `worker.request(session, row["run_id"], [])` 重建该会话的 `HarnessRequest`（继承同样的执行边界、目录与环境变量过滤）。
2. **工具目录与防覆盖恢复**（`harness/native.py:execute`）：
   - 校验目标会话在 JSONL 存储中有效，按会话自身工具目录重新查找该工具（若定义不再包含该工具则返回 `ApprovalExecution(False, ...)`）；
   - 使用审批记录保存的 `read_version` 初始化 `FileReadState` 传入 `ToolContext`。对于 `edit` 或覆盖已存在文件的 `write`，工具执行前会复核目标文件当前 mtime 与 `read_version` 是否一致——若等待审批期间文件已被改动，拒绝覆盖并报错，审批置为 `failed`；
   - 保留原 `call_id` 传入 `ToolContext`（例如批准被拦下的 `delegate` 或 `send_message` 时，沿用原 `call_id` 保持幂等键与父子关联一致）。
3. **后台 `bash` 转为前台执行**：若工具为 `bash` 且参数 `run_in_background == True`，刻意改为按原命令的前台超时同步执行，成功返回 `ApprovalExecution(True, f"按前台执行：{result}")`，失败返回 `ApprovalExecution(False, f"按前台执行失败（{code}）：{message}")`——因为后台进程句柄隶属发起它的 Agent 实例，无法移交给下一次任务接管。
4. **超时与结果封装**：其余工具支持 `tool.start` 或 `tool.call` 并受 `tool.timeout` 约束（超时转 `ToolTimeoutError`）。执行器用 `ApprovalExecution(ok, output)` 区分成败，捕获 `ElloError` 与未预期异常均转为 `ok=False`，最终将 `output[:8000]` 写回 `approvals.result`。

### 回写 `approval.answered` 事件

审批进入任一终态（`denied`、`executed`、`failed`、`uncertain`）时，在同事务中向原会话写入幂等键为 `approval:<aid>` 的 `approval.answered` 事件：

```json
{
  "approval_id": 3,
  "call_id": "call_xxx",
  "tool": "bash",
  "decision": "allowed",
  "status": "executed"
}
```

`Worker` 领取该事件渲染为 `<event kind="approval.answered" ... reply="not_expected">[approval <call_id> <status>]\n<result></event>` 交付给会话，同时前端依据 `status` 准确区分“已执行”“执行失败”“已拒绝”与“结果未知”。
