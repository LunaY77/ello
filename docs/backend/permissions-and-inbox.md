# 权限引擎、Shell AST 分级与统一收件箱审批

- **源码入口**：`python/packages/ello/src/ello/services/permissions/`（`engine.py`、`classifier.py`、`shell_ast.py`、`paths.py`）、`services/inbox/`（`service.py`、`waiters.py`、`hashing.py`）、`assembly/bridges.py`（`_InboxApprovalBridge`）
- **权威契约**：公开接口以 `docs/openapi.json`（`/v1/inbox/*`）为准；权限模式与收件箱枚举以 `ello/models/enums.py` 为准
- **不可违反的边界**：L3 硬红线在任何模式（含 `full_access`）下均不可绕过，绝不穿透到 Inbox；审批状态统一以 `inbox_items` 为准，绝不在 `work_items` 或其他表里双轨复制；审批挂起必须释放并发槽，且 `resolve` 强校验 `args_hash` 防篡改
- **相关文档**：[服务端控制面](./control-plane.md)、[多 Bot 协作、Swarm 与工作流](./bots-swarm-and-workflows.md)、[外部渠道连接器](./connectors.md)、[配置、错误码与可观测性](../operations/config-errors-and-observability.md)
- **验证命令**：`cd python && uv run pytest tests/integration/test_control_plane_assembly.py -q`

---

## 1. 四档权限模式与解析优先级

`PermissionEngine`（`ello/services/permissions/engine.py`）统一裁决所有工具调用、路径访问、Shell 命令、浏览器操作与桌面 GUI 操作。

### 生效模式解析顺序

1. **四层配置继承**：**会话覆写（`session.permission_mode`） > Bot 配置（非 `inherit` 时） > 项目默认（`project_default_mode`） > 全局默认（`default_mode`）**。
2. **能力与宿主安全回退**（`resolve_effective_mode`）：
   - 请求 `smart_auto` 但当前 Harness 不支持时，自动安全回退为 `ask`；
   - 请求 `full_access` 但宿主策略 `allow_full_access = false` 时，自动安全回退为 `ask`。

### 四档模式 × L0–L3 风险矩阵（`classifier.py`）

| 风险等级 / 典型操作 | `ask` | `accept_edits` | `smart_auto` | `full_access` |
| :--- | :---: | :---: | :---: | :---: |
| **L0 只读与受控原语**（读文件、搜索、只读浏览器/桌面检查、安全 `ello` 宿主原语） | ALLOW | ALLOW | ALLOW | ALLOW |
| **L1 工作区文件编辑**（允许根目录内的 `edit`/`write`/`patch`/`delete_file`） | ASK | ALLOW | ALLOW | ALLOW |
| **L1 其余低风险写**（AST 验证安全的单条 Shell、本机 `localhost` 浏览器写、白名单应用后台 GUI 写） | ASK | ASK | ALLOW | ALLOW |
| **L2 高风险 / 越界操作**（复杂/未白名单 Shell、允许根目录外访问、敏感路径、外站浏览器写、前台 GUI 接管、未分类工具） | ASK | ASK | ASK | ALLOW |
| **人工接力（`browser_handoff`）**（Passkey / 2FA / CAPTCHA / 登录 / 支付） | ASK | ASK | ASK | **ASK（强制人工）** |
| **L3 绝对硬红线**（空字节注入、危险破坏性命令、敏感凭据红线路径、显式禁止元数据） | **HARD_BLOCKED_L3** | **HARD_BLOCKED_L3** | **HARD_BLOCKED_L3** | **HARD_BLOCKED_L3** |

> 即使在 `full_access` 模式下，**L3 依然不可绕过**（返回 `HARD_BLOCKED_L3` 并拒绝穿透到 Inbox），且 `browser_handoff`（验证码、2FA、支付等）永远要求人工接力，绝不自动放行。

---

## 2. `ShellCommandAnalyzer`：POSIX Shell AST 安全分析

对于 `bash`、`shell`、`run_command`、`exec_command`、`terminal_exec` 等 Shell 工具，控制面**真正执行完整的 POSIX 词法与语法结构分析**（`services/permissions/shell_ast.py`、`shell_lexer.py`、`shell_rules.py`），并在线程池中通过 `asyncio.to_thread` 异步运行，绝不阻塞事件循环。

### 分级判定逻辑

1. **前置硬检查**：
   - 命令包含空字节 `\x00` → 直接判 **L3 硬阻断**；
   - 空命令、词法/语法解析失败（`ShellParseError`）或无可执行子命令 → 保守升级为 **L2 需审批**（fail-closed）。
2. **受控 `ello` 宿主原语快速通道（L0）**：
   - 无复合操作符、无子 Shell 且命中受控 `ello` 宿主原语规则 → 判 **L0** 直接放行。
3. **结构风险升级（命中任一即至少升至 L2）**：
   - 子 Shell（`(...)`）、命令替换（`$(...)` / `` `...` ``）、变量展开（`$VAR`）、进程替换（`<(...)`）、任何重定向（`>`、`>>`、`<`）、后台运行（`&`）或环境变量前置覆写；
   - 复合命令（`&&`、`||`、`;`、管道 `|`）会逐条拆解每个子命令分别评估，并取全部子命令的最高风险（`max_risk`）。
4. **子命令、包装器与路径实时校验**：
   - 对 `sh -c`、`bash -c`、`env`、`xargs` 等包装器提取嵌套脚本做递归 AST 分析；
   - 提取命令中出现的候选文件路径，经 `inspect_path_sync()` 做真实 `realpath` 边界检查，防止通过 `..` 或符号链接逃逸工作区根目录或触碰敏感凭据路径（越界升 L2，触碰红线升 L3）。

---

## 3. 统一收件箱（`InboxService`）与 `_InboxApprovalBridge` 内联挂起

所有需要人类介入的事项统一落在单表 **`inbox_items`**（主键 `inb_<ULID>`），涵盖 **7 类待办**（`InboxKind`）：

- `cmd`（工具/命令执行审批）
- `choice`（多选决策）
- `fail`（出站投递/工作流等不可自动恢复故障告警）
- `memory_candidate`（记忆写入审核）
- `browser_handoff`（登录/2FA/验证码/支付人工接力）
- `browser_write`（外站浏览器写操作审批）
- `computer_foreground`（桌面应用前台接管审批）

状态流转统一为 `pending -> resolved | rejected | ignored | expired`。

### 核心安全与并发机制

1. **零双轨状态铁律**：审批状态只存 `inbox_items` 一份真源。`WorkItemView` 等上层视图只做只读聚合投影（`pending_inbox_count`、`pending_inbox_ids`），任何审批决议一律经 `POST /v1/inbox/{item_id}/resolve`（或外部渠道审批回执）统一写入。
2. **`args_hash` 防篡改校验**：创建 `inbox_items` 时对规范化 `payload` 计算确定性哈希 `args_hash`；人工点击同意时，如请求携带校验摘要或比对参数与原待办不一致，直接拒绝执行，防止审批期间参数被替换。
3. **热路径内联挂起 + 主动释放并发槽（`_InboxApprovalBridge`）**：
   - 各 Harness 的审批回调统一由 `assembly/bridges.py` 中的 `_InboxApprovalBridge` 接管：先调用 `PermissionEngine.decide(..., raise_on_l3=False)`；
   - `ALLOW` 直接放行；`DENY` 或 `HARD_BLOCKED_L3` 立即拒绝，绝不建 Inbox 条目；
   - 只有 `ASK` 才会调用 `InboxService.suspend_and_wait(...)`：落盘 `inbox_items`、广播 `inbox.item_created`、注册内存等待器 `Future`，同时通过 `SchedulerSlotAdapter` 把当前 Run 状态切为 `waiting_for_user` 并**释放并发槽位**，让其他会话继续跑；
   - 用户决议后立即唤醒内存 `Future`，重新申请并发槽并把 `ApprovalDecision(approved=True/False)` 原路返回给挂起中的 Harness 继续执行。
4. **重启冷路径持久续跑**：如果挂起等待期间进程重启，内存中已无活跃 waiter；重启后用户再对这条持久化的 `inbox_items` 做决议时，`InboxService` 检测到无内存 waiter，自动走 `DurableResumePort`，通过 `trigger_kind = "approval_resume"` 重新拉起该会话继续执行。

### 权限评估、Shell AST 分级与 Inbox 挂起审批流程图

```mermaid
flowchart TD
    Start["Harness 发起工具调用"] --> Bridge["_InboxApprovalBridge.request_approval()"]
    Bridge --> Mode["解析生效权限模式 (Session > Bot > Project > Global + 安全回退)"]
    Mode --> MetaL3{"元数据 / realpath 命中 L3 红线?"}
    MetaL3 -->|"是"| HardBlock["HARD_BLOCKED_L3 立即拒绝 (绝不穿透 Inbox)"]
    MetaL3 -->|"否"| IsShell{"是否为 Shell 类工具?"}

    IsShell -->|"是"| AST["ShellCommandAnalyzer.analyze_async() POSIX AST 分析"]
    AST --> ShellL3{"含空字节或命中 L3 命令/路径?"}
    ShellL3 -->|"是"| HardBlock
    ShellL3 -->|"否"| Classify["classify_action() 综合归类 (L0 / L1 / L2)"]
    IsShell -->|"否"| Classify

    Classify --> Matrix{"apply_permission_matrix() 四档矩阵裁决"}
    Matrix -->|"ALLOW"| RunTool["放行执行工具"]
    Matrix -->|"DENY"| DenyTool["拒绝执行 (strategy deny)"]
    Matrix -->|"ASK"| CreateInbox["InboxService 落盘 inbox_items + 计算 args_hash + SSE 广播"]

    CreateInbox --> Suspend["热路径挂起 Future + 切 waiting_for_user + 释放并发槽"]
    Suspend --> WaitHuman["等待人类决议 (Web / Desktop / 外部 IM 审批回执)"]
    WaitHuman --> CheckWaiter{"内存 waiter 是否仍活跃?"}
    CheckWaiter -->|"是 (热路径)"| WakeHot["校验 args_hash -> 唤醒 Future -> 重获槽位 -> 返回 ApprovalDecision"]
    CheckWaiter -->|"否 (进程已重启: 冷路径)"| WakeCold["校验 args_hash -> DurableResumePort 触发 approval_resume 续跑"]
    WakeHot --> Final{"决议结果"}
    WakeCold --> Final
    Final -->|"allow"| RunTool
    Final -->|"deny / reject / expire"| DenyTool
```
