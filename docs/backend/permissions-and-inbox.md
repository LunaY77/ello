# 权限引擎、Shell AST 分级与统一收件箱审批

> **Agent 速查卡**
> - **源码入口**：`python/packages/ello/src/ello/services/permissions/`（`engine.py`、`classifier.py`、`shell_ast.py`、`shell_lexer.py`、`shell_rules.py`、`shell_host_rules.py`、`paths.py`）、`services/inbox/`（`service.py`、`models.py`、`waiters.py`、`hashing.py`）、`assembly/bridges.py`（`_InboxApprovalBridge`）
> - **关键数据表 / API**：`inbox_items`（主键 `inb_<ULID>`）；公开接口见 `docs/openapi.json`（`/v1/inbox/*`）；`config.toml` 对应 `[permissions]` 段落
> - **不可违反的边界**：L3 硬红线在任何模式（含 `full_access`）下均不可绕过，绝不穿透到 Inbox；审批状态统一以 `inbox_items` 为准，绝不在 `work_items` 里双轨复制；审批挂起必须通过 `SchedulerSlotAdapter` 释放并发槽，且 `resolve` 强校验 `args_hash` 防篡改
> - **核心验证命令**：`cd python && uv run pytest tests/unit/services/permissions/ tests/unit/services/inbox/ -q`

---

## 1. 四档权限模式、配置衔接与解析优先级

**防什么事故**：如果权限只靠简单的工具名白名单，遇到 `bash` 跑 `ls` 和 `bash` 跑 `security dump-keychain` 就会一刀切——要么处处弹窗烦死人，要么一放全放把系统钥匙串直接泄光。

`PermissionEngine`（`services/permissions/engine.py`）用“四档模式 × 四级风险（L0–L3）”矩阵统一裁决文件、Shell、浏览器与桌面 GUI 调用。

### 生效模式解析与 `config.toml [permissions]` 衔接

1. **四层模式继承**：**会话覆写（`session.permission_mode`） > Bot 配置（非 `inherit` 时） > 项目默认（`project_default_mode`） > 全局默认（`default_mode`）**。
2. **能力与宿主安全回退**：请求 `smart_auto` 但当前 Harness 不支持，或请求 `full_access` 但宿主策略 `allow_full_access = false`，一律自动安全回退为 `ask`。
3. **`config.toml [permissions]` 衔接（`core/settings.py` `PermissionsConfig`）**：
   - `deny_tools`：显式禁止的工具名列表（直接判 `DENY`，不走矩阵）；
   - `ask_tools`：强制要求人工审批的工具名列表；
   - `ask_bash`：强制走审批的 Shell 命令通配符清单，默认内置 6 条对外发声/高影响写操作：`git push*`、`gh pr create*`、`gh pr merge*`、`gh issue comment*`、`gh pr comment*`、`gh release create*`。

### 四档模式 × L0–L3 风险矩阵（`classifier.py`）

| 风险等级 / 典型操作 | `ask` | `accept_edits` | `smart_auto` | `full_access` |
| :--- | :---: | :---: | :---: | :---: |
| **L0 只读与受控原语**（读文件、搜索、只读浏览器/桌面检查、安全 `ello` 宿主原语） | ALLOW | ALLOW | ALLOW | ALLOW |
| **L1 工作区文件编辑**（允许根目录内的 `edit`/`write`/`patch`/`delete_file`） | ASK | ALLOW | ALLOW | ALLOW |
| **L1 其余低风险写**（AST 验证安全的单条 Shell、本机 `localhost` 浏览器写、白名单应用后台 GUI 写） | ASK | ASK | ALLOW | ALLOW |
| **L2 高风险 / 越界操作**（复杂/未白名单 Shell、根目录外访问、敏感路径、外站浏览器写、前台 GUI 接管、未分类工具） | ASK | ASK | ASK | ALLOW |
| **人工接力（`browser_handoff`）**（Passkey / 2FA / CAPTCHA / 登录 / 支付） | ASK | ASK | ASK | **ASK（强制人工）** |
| **L3 绝对硬红线**（空字节注入、系统密钥链/密码管理器 CLI、敏感凭据红线路径、显式禁止元数据） | **HARD_BLOCKED_L3** | **HARD_BLOCKED_L3** | **HARD_BLOCKED_L3** | **HARD_BLOCKED_L3** |

---

## 2. `ShellCommandAnalyzer`：POSIX Shell AST 实战分级

**防什么事故**：如果只用字符串前缀匹配检查 `bash` 命令，攻击者写一句 `ls && security find-generic-password -w` 或 `bash -c 'op item get prod'` 就能轻松绕过前缀检查。

`ShellCommandAnalyzer`（`services/permissions/shell_ast.py`、`shell_lexer.py`、`shell_rules.py`）在线程池（`asyncio.to_thread`）中对 `bash`/`shell`/`run_command`/`exec_command`/`terminal_exec` 做真正的 POSIX 词法与语法拆解：
- 遇到管道 `|`、复合连接符 `&&`/`||`/`;` 会逐条拆解子命令取最高风险 `max_risk`；
- 遇到包装器（`WRAPPER_EXECUTABLES`：`sh`/`bash`/`zsh`/`eval`/`env`/`xargs`/`sudo`/`timeout` 等）递归提取嵌套脚本做深度 AST 分析；
- 遇到路径参数调用 `inspect_path_sync()` 做真实 `realpath` 边界检查，防止通过 `..` 或符号链接逃逸工作区根目录或触碰凭据红线。

### L0–L3 典型 Shell 命令实战分级表

| 风险等级 | 典型命令示例 | 判定依据（`shell_ast.py` / `shell_rules.py`） |
| :---: | :--- | :--- |
| **L0** | `ello memory search --query 'auth' --json` | 单条无复合操作符、无子 Shell，命中 `is_safe_ello_host_primitive()` 受控宿主原语 |
| **L1** | `pytest tests/unit/ -q`、`git status`、`ls -la`、`rg TODO src/` | 命中 `_SAFE_READONLY_EXECUTABLES` 或 `is_safe_git_command()`，无重定向/变量展开/越界路径 |
| **L1** | `cat a.txt \| grep foo \| wc -l` | 管道中**每一段**子命令均在安全白名单内且无输出重定向/子 Shell/越界路径 |
| **L2** | `ls && rm -rf build/`、`echo hi > out.txt`、`curl https://...` | 含未白名单命令、重定向、变量展开 `$VAR`、命令替换 `$(...)`、后台 `&` 或语法解析失败（fail-closed） |
| **L2** | `cat ../../.env`、`bash -c 'git push origin main'` | `realpath` 越出允许根目录，或 `bash -c` 递归拆解后命中非安全子命令 / `ask_bash` |
| **L3** | `security dump-keychain`、`security find-generic-password ...` | 命中 `_L3_SECURITY_SUBCOMMANDS`（macOS Keychain 窃密硬红线） |
| **L3** | `op item get ...`、`bw get password ...`、`secret-tool ...`、`tccutil ...` | 命中 `_L3_VAULT_CLIS` / `_L3_CLI_EXECUTABLES`（密码管理器与系统隐私授权硬红线） |
| **L3** | `bash -c 'security dump-keychain'`、含 `\x00` 空字节命令 | 包装器递归拆解命中 L3，或含空字节直接硬阻断（`HARD_BLOCKED_L3`） |

---

## 3. 统一收件箱（`InboxService`）：7 类待办载荷与 `args_hash` 防篡改

**防什么事故**：如果把命令审批、多选提问、记忆审核和失败告警分散在 5 张表和 5 个弹窗里，用户既会漏看重要阻塞，也容易在审批等待期间遭遇“展示给用户的是 A 参数、实际执行的是 B 参数”的篡改漏洞。

所有人工介入统一落在单表 **`inbox_items`**（唯一审批真源），绝不在 `work_items` 复制审批态。每类条目创建时均经 `validate_inbox_payload()` 严格校验（`extra="forbid"`，且 `browser_*` 拒绝 `browser_page_id` 强制 `browser_tab_id`），并由 `compute_args_hash(kind, normalized_payload)` 计算确定性 **`args_hash`** 落盘；决议时如参数摘要不匹配立即拒绝执行。

### 7 类 `InboxKind` 载荷与决议对照表（`services/inbox/models.py`）

| `InboxKind` | 核心 `payload` 字段 | 核心 `resolution` 字段 | 典型来源 |
| :--- | :--- | :--- | :--- |
| **`cmd`** | `tool`、`command_or_args`、`cwd`、`risk_level`、`read_version`、`target_paths` | `decision: allow \| deny`、`remember_scope: once \| session \| project`、`note` | `_InboxApprovalBridge` 工具/Shell 审批 |
| **`choice`** | `question`、`multi_select`、`options[{id, label, description, recommended}]`、`allow_note` | `decision: selected \| dismissed`、`selected_option_ids`、`note` | Agent 调用 `ello ask` 发起多选决策 |
| **`fail`** | `failure_source`（`outbox`/`workflow`/`run`/`harness`/`tos_violation`）、`ref_id`、`error_code`、`priority`、`alert_type` | `action: retry \| mark_handled \| ignore`、`note` | Outbox `uncertain`/`dead`、Workflow 失败、ToS 熔断 |
| **`memory_candidate`** | `bot_id`、`topic_name`、`proposed_diff`、`source_session_id`、`confidence` | `action: accept \| edit_accept \| reject`、`edited_body`（`edit_accept` 必填） | 自我建模 `self/inferred/` 候选记忆晋升审核 |
| **`browser_handoff`** | `reason`、`browser_tab_id`、`origin`、`instruction` | `action: completed \| cancel`、`note` | 命中 18 类登录/2FA/CAPTCHA/支付人工接力 |
| **`browser_write`** | `browser_tab_id`、`origin`、`action_summary`、`target_selector`、`action_args` | `decision: allow \| deny`、`note` | 浏览器外站高影响写操作审批 |
| **`computer_foreground`** | `app_name`、`bundle_id`、`action_summary`、`requires_foreground`、`action_args` | `decision: allow \| deny`、`note` | 桌面 GUI 切前台窗口或非白名单应用操作 |

---

## 4. `_InboxApprovalBridge` 内联挂起与热/冷路径续跑

- **热路径（在线内联挂起）**：`_InboxApprovalBridge`（`assembly/bridges.py`）先调 `PermissionEngine.decide(..., raise_on_l3=False)`；`ALLOW` 直接放行、`DENY`/`HARD_BLOCKED_L3` 立即拒绝不建 Inbox；只有 `ASK` 调用 `InboxService.suspend_and_wait()`——落盘条目、注册内存 `Future`、并通过 `SchedulerSlotAdapter` 把 Run 切到 `waiting_for_user` **主动释放并发槽**。用户决议后唤醒 `Future` 重获并发槽并原路返回 `ApprovalDecision`。
- **冷路径（进程重启后持久续跑）**：若审批等待期间服务重启，内存 `Future` 已消失；重启后用户再决议时，`InboxService` 检测到无活跃 waiter，自动调用 `DurableResumePort` 以 `trigger_kind = "approval_resume"` 重新拉起该会话继续执行（`cmd` 载荷中的 `read_version` 可用于冷路径文件编辑乐观校验）。

```mermaid
flowchart TD
    Start["Harness 发起工具调用"] --> Bridge["_InboxApprovalBridge.request_approval()"]
    Bridge --> Mode["解析生效权限模式 (Session > Bot > Project > Global + 安全回退)"]
    Mode --> MetaL3{"元数据 / realpath 命中 L3 红线?"}
    MetaL3 -->|"是"| HardBlock["HARD_BLOCKED_L3 立即拒绝 (绝不穿透 Inbox)"]
    MetaL3 -->|"否"| IsShell{"是否为 Shell 类工具?"}

    IsShell -->|"是"| AST["ShellCommandAnalyzer.analyze_async() POSIX AST 递归分析"]
    AST --> ShellL3{"含空字节或命中 L3 凭据 CLI/路径?"}
    ShellL3 -->|"是"| HardBlock
    ShellL3 -->|"否"| Classify["classify_action() 综合归类 (L0 / L1 / L2)"]
    IsShell -->|"否"| Classify

    Classify --> Matrix{"apply_permission_matrix() 四档矩阵裁决"}
    Matrix -->|"ALLOW"| RunTool["放行执行工具"]
    Matrix -->|"DENY"| DenyTool["拒绝执行 (policy deny)"]
    Matrix -->|"ASK"| CreateInbox["InboxService 落盘 inbox_items + 计算 args_hash + SSE 广播"]

    CreateInbox --> Suspend["热路径挂起 Future + 切 waiting_for_user + 释放并发槽"]
    Suspend --> WaitHuman["等待人类决议 (Web / Desktop / IM 审批回执)"]
    WaitHuman --> CheckWaiter{"内存 waiter 是否活跃?"}
    CheckWaiter -->|"是 (热路径)"| WakeHot["校验 args_hash -> 唤醒 Future -> 重获槽位 -> 返回 ApprovalDecision"]
    CheckWaiter -->|"否 (重启后冷路径)"| WakeCold["校验 args_hash -> DurableResumePort 触发 approval_resume 续跑"]
    WakeHot --> Final{"决议结果"}
    WakeCold --> Final
    Final -->|"allow"| RunTool
    Final -->|"deny / reject / expire"| DenyTool
```
