# 07 · 三层权限继承、Shell 词法防线与统一审批中心

## 1. 设计背景与边界

赋予智能体执行本地 Shell、读写代码仓库、操控内置网页预览板与驱动宿主机桌面应用的能力后，权限系统最容易犯两类极端错误：一种是提供几十个细碎的布尔工具开关（“允许 `grep`”、“禁止 `sed`”、“允许 `curl`”），用户根本配不明白，且一条 `bash -c "cat ~/.ssh/id_rsa"` 就能轻易绕过表面开关；另一种是在受控模式下对每一次无害的单元测试或工作区内改文件都弹框求批，造成严重的审批疲劳，导致用户看都不看一路狂点“允许”。

Ello 构建了纵深防御的运行时权限引擎（`server/biz/service/permission/`）与统一审批收件箱（`server/biz/service/bot/inbox/`），核心边界涵盖：

- **三层权限继承与四档清晰执行语义**：`会话覆盖 > Bot 默认 > 全局默认`，统一收敛为 `ask / accept_edits / smart_auto / full_access` 四档模式，**零琐碎布尔工具开关**；
- **11 类动作分级与 `permission/shell` 递归 AST 分析**：基于 `mvdan.cc/sh/v3/syntax` 深度拆解嵌套 Shell（`bash -c`、`powershell -EncodedCommand`、管道、重定向、命令替换与包装器命令），在受控模式下硬拦截 L3 凭据库与系统隐私越权；
- **4 类显式 File-Scope Root 与 `safefs` 物理沙箱**：`worktree`（读写）+ `bot_workspace` / `item_artifacts` / `session_scratch`（只读虚拟根），依托 Go 1.25 `os.OpenRoot` 阻断路径穿越、符号链接、Windows NTFS Directory Junction 与敏感凭据目录访问；
- **统一审批中心 `inbox_items`（9 种 `kind` × 8 种 `state`）**：规范化 JSON 的 SHA-256 `args_hash` 防篡改校验、对话流内联审批卡交互，以及进程重启或跨端批复后的 `approval_resume` 精确续跑。

> **明确不做什么**：HTTP 控制面路由级的 4 角色 RBAC（`local_admin`/`ui_client`/`execution_node`/`agent_run`）与 29 个具名 Token Scope（含全权 `"*"` 共 30 个）校验属于 API 网关鉴权层，详见 [`../backend/control-plane.md`](../backend/control-plane.md)；业务拍板提问（`kind="choice"`）的一叠速批体验详见 [`06-work-items-decisions-and-deck.md`](./06-work-items-decisions-and-deck.md)。

---

## 2. 端到端业务与技术主链路

### 2.1 三层权限模式继承与四档执行矩阵

每次工具调用前，`permission.Engine.ResolveMode` 按严格优先级解析当前生效档位：

```text
sessions.permission_mode_override (非 NULL 时最高优先)
  ──▶ bots.default_permission_mode (非 "inherit" 时次之)
        ──▶ app_settings.default_permission_mode (全局默认，缺省回落至 "accept_edits")
```

当底层引擎不具备 `smart_auto` 细粒度回调能力（`HarnessSupportsSmartAuto == false`）或宿主策略显式关闭 `AllowFullAccess` 时，`ResolveEffectiveMode` 自动安全降级并置 `fallback_applied = true`。

Engine 将所有工具调用划分为 **11 种规范动作类别（`Category`）** 与 **4 级风险（`L0`–`L3`）**，在四档模式下的裁决结果（`allow` / `ask` / `deny` / `HARD_BLOCKED_L3`）如下：

| 动作类别 (`Category`) | 典型操作举例 | 风险级 | `ask` | `accept_edits`（默认） | `smart_auto` | `full_access` |
| :--- | :--- | :-: | :-: | :-: | :-: | :-: |
| `read_only` | 工作区内读文件、`glob`/`grep`、安全只读 `ello` 原语 | L0 | `allow` | `allow` | `allow` | `allow` |
| `workspace_file_edit` | 受控 `worktree` 根内新建或编辑源码文件 | L1 | `ask` | **`allow`** | `allow` | `allow` |
| `shell_command`（安全白名单） | 无管道/重定向/变量展开的只读验证命令（如 `git status`、单测） | L1 | `ask` | `ask` | **`allow`** | `allow` |
| `shell_command`（复杂/变更） | 含管道、输出重定向、包安装、写操作或未知可执行文件 | L2 | `ask` | `ask` | `ask` | `allow` |
| `browser_localhost_write` | 对 `127.0.0.1` / `localhost` 本地开发页点击与填表 | L1 | `ask` | `ask` | **`allow`** | `allow` |
| `browser_external_write` | 对公网外部站点执行提交、点击等有副作用操作 | L2 | `ask` | `ask` | `ask` | `allow` |
| `browser_handoff` | 命中登录、验证码（CAPTCHA）、Passkey、支付或系统授权页 | L2 | **`ask`** | **`ask`** | **`ask`** | **`ask`**（人工接力） |
| `computer_background_write` | 白名单应用内的后台非抢焦自动化操作 | L1 | `ask` | `ask` | **`allow`** | `allow` |
| `computer_foreground` | 需要抢占宿主机前台焦点或非白名单桌面 GUI 操作 | L2 | `ask` | `ask` | `ask` | `allow` |
| `sensitive_path` / `out_of_root_access` | 修改工作树内 `.env*`、`.git/hooks`、证书或跨出 `AllowedRoots` | L2 | `ask` | `ask` | `ask` | `allow` |
| `hard_blocked` | 触碰 `~/.ssh`、系统钥匙串/DPAPI、`$ELLO_HOME/ello.db`、符号链接/NTFS Junction 逃逸、凭据库 CLI | L3 | **`HARD_BLOCKED_L3`** | **`HARD_BLOCKED_L3`** | **`HARD_BLOCKED_L3`** | `allow`（受 `DenyTools` 约束） |

### 2.2 工具拦截、高危 `args_hash` 审批与恢复续跑时序

```mermaid
sequenceDiagram
    autonumber
    participant Harness as "执行引擎 (native / claude / codex / agy)"
    participant Perm as "permission.Engine & shell.Analyzer"
    participant Inbox as "inbox.Service (SQLite WriteTx)"
    participant UI as "会话流 ApprovalCallCard (.security-surface)"
    participant User as "工程师"

    Harness->>Perm: Enforce(policy, sessionMode, tool="bash", ToolInput, riskMeta, botMode)
    Perm->>Perm: 解析有效档位 -> 检查 L3 元数据 -> InspectPath 校验 AllowedRoots 与 Junction
    Perm->>Perm: shell.Analyzer 递归解析 Bash/PowerShell AST (最深 5 层嵌套) 与全量参数路径
    alt 裁决为 HARD_BLOCKED_L3 (受控模式下触碰私钥/钥匙串/控制库)
        Perm-->>Harness: 立即拒绝 (403 common.policy_blocked)，零弹窗直接阻断
    else 裁决为 ActionAsk (L2 写命令 / 跨界路径 / 外部网页写)
        Harness->>Inbox: CreateItem(kind="cmd", call_id, payload)
        Inbox->>Inbox: 严格校验字段 (禁未知键/大小写遮蔽/null) -> 键排序规范化 JSON -> 计算 SHA-256 args_hash
        Inbox-->>UI: WriteTx 落库 inbox_items(state="pending") -> Global SSE + Session SSE approval.requested
        Note over Harness: 当前 Run 转入 waiting_for_user (或引擎侧阻塞等待控制响应)

        User->>UI: 在 .security-surface 隔离面审阅完整命令与风险原因，点击「允许执行」
        UI->>Inbox: POST /v1/inbox/{item_id}/resolve (decision="allow", expected_args_hash, expected_revision)
        Inbox->>Inbox: WriteTx 恒定时间核验 stored args_hash == expected_args_hash，CAS 更新 state="resolved" (outcome="approved")
        Inbox-->>UI: Global SSE + Session SSE approval.resolved (原位更新卡片终态)
        Inbox-->>Harness: 在线流直接回调放行 (resumed_via="inline")，或重启后触发 trigger_kind="approval_resume" 新 Run
    end
```

### 2.3 四道纵深安全防线详解

1. **反大小写键名遮蔽的强类型 `ToolInput`**：
   - `permission/models.go` 不信任松散的 `map[string]any`，而是通过 `StringFieldsFold` 大小写不敏感地提取全部候选命令与路径字段（精确大小写优先，同时跳过 JSON `null` 防止被静默解码为空串掩盖危险同名键），对每一个候选值取最高风险等级短路判定。
2. **`permission/shell` 词法与嵌套 Shell 递归 AST 分析**：
   - 采用 `mvdan.cc/sh/v3/syntax`（在 Windows 策略下开启反斜杠保留，确保 `C:\workspace\.ssh\id_rsa` 不会被当作转义符吞掉）遍历完整语法树：
   - **解包嵌套与包装器**：自动穿透 `env`、`sudo`、`xargs`、`timeout`、`nohup` 等包装可执行文件，并对 `sh -c`、`bash -lc`、`zsh -c`、`cmd /c`、`powershell -EncodedCommand`、Heredoc 脚本及 ANSI-C 引号（`$'\x2f...'`）做最深 **`maxNestedShellDepth = 5`** 层递归 AST 分析；超出嵌套深度或可执行位出现动态命令替换（如 `$(... )`）在受控模式下直接定为 **L3 硬阻断**；
   - **解析失败 Fail-Closed**：语法畸形无法构建 AST 时，先执行原始字节流 L3 特征扫描（拦截 NUL 字节与 `op`/`bw`/`security`/`tccutil`/`secret-tool`/`keepassxc-cli`/`kwallet-query` 等凭据库 CLI），再无条件升级为 L2 强制人工审批，绝不因解析报错而漏放；
   - **全参数路径回检**：从命令参数与重定向目标中提取所有疑似路径，回调 `InspectPath` 区分读/写方向核查目录边界。
3. **4 类显式 File-Scope Root 与 `safefs` 沙箱边界**：

| Root Kind | 规范前缀 `<kind>:<id>` | `/v1/worktrees/:id/*` 虚拟路由 ID | 物理磁盘根目录 | 公开文件 API 权限 |
| :--- | :--- | :--- | :--- | :--- |
| **`worktree`** | `worktree:<wid>` | `<wid>` | 对应项目或 Git Worktree 根目录 | **读写** |
| **`bot_workspace`** | `bot_workspace:<bot_id>` | `botws_<bot_id>` | `$ELLO_HOME/bots/<bot_id>/workspace` | **只读虚拟根** |
| **`item_artifacts`** | `item_artifacts:<item_id>` | `item_<item_id>` | `$ELLO_HOME/items/<item_id>/artifacts` | **只读虚拟根** |
| **`session_scratch`** | `session_scratch:<sid>` | `scratch_<sid>` | `$ELLO_HOME/sessions/<sid>/scratch` | **只读虚拟根** |

   - 所有根路径访问前统一剥离 Windows `\\?\`、`\\.\`、`\\?\UNC\` 扩展前缀，拒绝盘符相对路径（`C:foo`）、NTFS 备用数据流（`::$DATA`）、尾随点或空格（`key.pem.`）及保留设备名；使用 `os.Lstat` 加重解析点检测同时封堵符号链接与 Windows NTFS Directory Junction 越界，并硬性排除 `~/.ssh`、`~/.gnupg`、`~/.aws`、`~/.kube`、`~/.docker`、系统钥匙串及 `$ELLO_HOME` 控制面核心文件（`ello.db*`、`api.token`、`server_identity.json`、`connector.key`）。
4. **前端 `.security-surface` 视觉防欺骗隔离**：
   - 会话流内的审批卡片（`ApprovalCallCard`、`SoulEditProposalCard`）包裹在独立的 `.security-surface` CSS 作用域中，显式重映射背景与描边变量，不受外层自定义色相穿透影响，清晰展示完整命令参数、Unified Diff 或目标路径。

---

## 3. 核心状态机与并发控制

### 3.1 统一审批中心 `inbox_items`（9 种 `kind` × 8 种 `state`）

| `kind` 枚举 | 触发场景 | 高危 `args_hash` 强校验 | 允许的核心决策动作 → 归约 `ResolutionOutcome` |
| :--- | :--- | :-: | :--- |
| **`cmd`** | L2 Shell 命令或受保护路径读写请求 | **是** | `allow`（可选 `remember_scope`）→ `approved`；`deny` → `denied` |
| **`browser_write`** | 内置网页预览板对外部站点执行写操作 | **是** | `allow` → `approved`；`deny` → `denied` |
| **`computer_foreground`** | 抢占宿主机前台焦点的桌面 GUI 操作 | **是** | `allow` → `approved`；`deny` → `denied` |
| **`choice`** | `POST /v1/ask` 结构化单选/多选业务提问 | 存摘要防篡改 | 提交 `selected_option_ids` / `note` → `selected`；`dismiss` → `dismissed` |
| **`browser_handoff`** | 网页遇到登录/CAPTCHA/Passkey/支付需人工接手 | 存摘要防篡改 | 人类接管完成后点 `completed` → `approved`；`cancel` → `denied` |
| **`soul_edit`** | Bot 调用 `POST /v1/bots/soul/propose` 提议修改 `SOUL.md` | 存摘要 + `base_sha256` | `allow` / `approve`（可选 `force: true` 跳过并发基线拦截并原子写盘）→ `approved`；`deny` / `reject` → `denied` |
| **`bot_offer`** | Bot 调用 `POST /v1/bots/offer` 提议新建协作 Bot | 存摘要防篡改 | `accept` / `approve` / `allow`（支持 `override_proposal` 单事务建 Bot）→ `approved`；`reject` / `deny` → `denied`；`dismiss` → `dismissed` |
| **`memory_candidate`** | 记忆提取候选条目待人工确认入库 | 存摘要防篡改 | `accept` / `edit_accept`（配 `edited_body`）→ `approved`；`reject` → `denied` |
| **`fail`** | 关键后台自动化或外部投递异常需人工处置 | 存摘要防篡改 | `retry` / `mark_handled` → `approved`；`ignore` → `dismissed` |

```mermaid
stateDiagram-v2
    [*] --> pending: "CreateItem (校验 Payload + 计算规范化 SHA-256 args_hash)"

    pending --> resolved: "人类批准或提交决议 (cmd / browser_write / computer_foreground / choice / browser_handoff / soul_edit / memory_candidate / fail)"
    pending --> approved: "人类批准建 Bot 提案 (bot_offer 专属已批态，同事务原子建 Bot)"
    pending --> rejected: "人类拒绝 (deny / reject / browser_handoff cancel)"

    pending --> superseded: "同工作项新提问覆盖旧提问"
    pending --> cancelled: "发起方 Agent 主动撤回 (ask cancel / soul cancel / offer cancel)"
    pending --> ignored: "忽略或作废 (choice dismissed / fail ignore / 会话 Rewind / 强制重置主对话)"
    pending --> expired: "当前时间超过 expires_at 截止时刻"
```

### 3.2 防篡改校验与重启后 `approval_resume` 续跑

1. **双层 `args_hash` 恒定时间防篡改校验**：
   - 卡片创建时，`ValidatePayload` 先拒绝一切未知 JSON 键、大小写变体重复键、显式 `null` 与废弃字段，按字典序规范化序列化后计算 `SHA-256(kind + ":" + canonicalPayload)` 存入 `inbox_items.args_hash`。
   - 调用 `POST /v1/inbox/{item_id}/resolve` 时，事务内首先重新计算库内 `payload_json` 的哈希并与存储的 `args_hash` 做 `hmac.Equal` 恒定时间比对（防止库外篡改载荷）；对于 `cmd`、`browser_write`、`computer_foreground` 三类高危卡，还支持核对客户端传回的 `expected_args_hash`，确保用户在界面上看到的待执行命令与后端即将放行的命令逐字节一致，不匹配立即拒绝。
2. **单次终态 CAS 与在线/离线双模续跑（`resumed_via`）**：
   - `pending` 是唯一非终态，任何向 7 种终态的跃迁均在 `WriteTx` 内通过 `WHERE id = ? AND state = 'pending' AND revision = ?` 执行，重复提交返回 `409 collab.already_resolved` 或 `common.revision_conflict`。
   - 若发起审批的引擎进程仍在线挂起等待（如 `claude` stdio 控制请求、`codex`/`agy` JSON-RPC 回调或 `AskWaiterRegistry` 通道），批复结果通过内存通道毫秒级回传（`resumed_via = "inline"`）；若期间 `ello-server` 曾重启导致原进程已退出，批复提交后调度器自动以 `trigger_kind = "approval_resume"` 唤醒目标会话新建一轮 Run 携带批复结论继续推进（`resumed_via = "approval_resume"`）。

---

## 4. 数据库结构与存储不变量

### 4.1 精确对齐 `00001_init.sql` 的实体关系图

```mermaid
erDiagram
    inbox_items {
        TEXT id PK "inb_* / offer_* 前缀 ULID"
        TEXT kind "CHECK: 9 种规范卡片类型"
        TEXT state "CHECK: pending + 7 种终态"
        TEXT bot_id FK "REFERENCES bots(id) ON DELETE CASCADE"
        TEXT session_id FK "REFERENCES sessions(id) ON DELETE CASCADE"
        TEXT run_id FK "REFERENCES runs(id) ON DELETE SET NULL"
        TEXT call_id "关联工具调用标识"
        TEXT title "卡片标题"
        TEXT summary "风险或上下文摘要"
        TEXT payload_json "规范化强校验 JSON 载荷"
        TEXT args_hash "SHA-256 防篡改摘要"
        TEXT resolution_json "结构化批复结果 JSON"
        TEXT decided_via "app|desktop|cli|agent_cli|connector|api|system"
        TEXT expires_at "可选过期时刻"
        INTEGER revision "乐观锁版本号"
        TEXT created_at "创建时刻"
        TEXT resolved_at "进入终态时刻"
    }

    bots {
        TEXT id PK "bot_* 前缀 ULID"
        TEXT default_permission_mode "CHECK: inherit|ask|accept_edits|smart_auto|full_access"
    }

    sessions {
        TEXT id PK "sess_* 前缀 ULID"
        TEXT permission_mode_override "CHECK: NULL|ask|accept_edits|smart_auto|full_access"
    }

    app_settings {
        TEXT key PK "含 default_permission_mode"
        TEXT value_json "全局默认档位 JSON"
    }

    bots ||--o{ inbox_items : "bot_id (CASCADE)"
    sessions ||--o{ inbox_items : "session_id (CASCADE)"
```

### 4.2 关键索引与存储不变量

- **高频定向检索索引**：`00001_init.sql` 在 `inbox_items` 上建立了 5 个专用索引——`idx_inbox_state_created (state, created_at DESC)`、`idx_inbox_bot_state_created (bot_id, state, created_at DESC, id DESC)`、局部索引 `idx_inbox_session_state (session_id, state) WHERE session_id IS NOT NULL`、局部索引 `idx_inbox_session_call (session_id, call_id) WHERE call_id IS NOT NULL` 以及 `idx_inbox_session_kind_state (session_id, kind, state)`，保障会话流挂载内联审批卡与统计 `pending_inbox_count` 均为常数级索引命中。
- **审批来源全量留痕**：`decided_via` 严格限定为 `app`、`desktop`、`cli`、`agent_cli`、`connector`、`api`、`system` 七种枚举之一，任何自动过期、回退忽略或跨端人工拍板均有据可查。
- **`soul_edit` 基线哈希双重锁**：`kind="soul_edit"` 卡片在 `payload_json` 中固化提议时刻的 `base_sha256`；当人类点击批准落盘时，服务端再次核对磁盘当前 `SOUL.md` 的实时 SHA-256 仍等于 `base_sha256`，若期间人类已手动编辑过 `SOUL.md`，立即报 `409 common.revision_conflict` 拒绝盲目覆盖。

---

## 5. 接口、实时流与 CLI 契约

### 5.1 核心 HTTP 路由

| 方法与路径 | 允许角色 | Scope / 幂等 | 功能说明 |
| :--- | :--- | :--- | :--- |
| `GET /v1/inbox` | `local_admin`, `ui_client` | `api:read` | 按 `state`、`kind`、`bot_id`、`session_id` 游标分页查询统一审批收件箱。 |
| `GET /v1/inbox/{item_id}` | `local_admin`, `ui_client` | `api:read` | 获取单张审批/提问/提案卡片的完整载荷与 `args_hash`。 |
| `POST /v1/inbox/{item_id}/resolve` | `local_admin`, `ui_client` | `api:write`（幂等） | 提交带 `kind` 区分的批复结果（支持 `expected_args_hash`、`expected_revision`、`decided_via`），返回 `{ item, outcome, resolution, resumed_via }`。 |
| `PATCH /v1/sessions/{sid}` | `local_admin`, `ui_client` | `api:write`（幂等） | 更新 `permission_mode_override` 实时切换当前会话权限档位。 |
| `PATCH /v1/bots/{bot_id}` / `PATCH /v1/settings` | `local_admin`, `ui_client` | `api:write`（幂等） | 更新 Bot 默认权限档位 `default_permission_mode` 或全局默认权限档位。 |
| `POST /v1/bots/soul/propose`<br>`POST /v1/bots/soul/proposals/{inbox_item_id}/cancel` | `agent_run` | `approvals:write`（幂等） | 运行中 Agent 提交或撤回带 Unified Diff 的 `SOUL.md` 修改提案卡。 |

> 注：`agent_run` 角色严禁调用 `POST /v1/inbox/{item_id}/resolve` 自己批准自己的权限卡（路由层直接拦截返回 `403 auth.host_token_required`）。

### 5.2 实时流事件与 `ello approvals` CLI 契约

- **Per-Session SSE**：工具触发审批时即时下发 `approval.requested`（携带 `inbox_item_id`、`kind`、`call_id`、`title`、`payload`、`args_hash`），批复或取消时下发 `approval.resolved`；
- **Global Delta SSE**：同步广播 `entity.changed (entity="inbox", action="created|state_changed")`，驱动侧栏待办徽标、通知横幅与多端审批卡实时同步收敛。
- **`ello approvals` CLI 子命令（共 3 条）及管理端批复示例**：
  ```bash
  # 查看待决审批卡列表与单卡详情（含 args_hash 与完整待执行命令）
  ello approvals list --state pending
  ello approvals show inb_01JXYZ...

  # 发起方取消自己挂起的提问，或宿主机管理员通过 ello api 携带 expected_args_hash 批准执行
  ello approvals cancel inb_01JXYZ...
  ello api POST /v1/inbox/inb_01JXYZ.../resolve \
    -d '{"kind":"cmd","decision":"allow","expected_args_hash":"a3f9...","decided_via":"cli"}'
  ```
  退出码：`0` 成功；`2` 批复载荷字段与卡片 `kind` 不匹配；`3` 受控模式命中 L3 安全红线（`403 common.policy_blocked`）或 `agent_run` 越权自批（`403 auth.host_token_required`）；`4` 卡片不存在；`5` `args_hash` 校验不匹配、卡片已处终态（`409 collab.already_resolved`）或乐观锁冲突。

---

## 6. 关键工程取舍

### 6.1 四档行为语义模式（零布尔开关）vs 逐工具细粒度布尔权限矩阵
- **备选路线**：在 Bot 和会话配置里提供几十个“允许 `bash`”、“允许 `write`”、“允许 `curl`”的独立复选框或正则黑名单供用户勾选。
- **当前取舍**：不暴露任何单个工具布尔开关，统一抽象为按风险边界递进的 4 档模式（`ask` 全问 → `accept_edits` 放行工作区内改代码 → `smart_auto` 额外放行经 AST 验证的只读命令与本地开发调试 → `full_access` 沙箱/全信环境零弹窗）。工具级布尔开关无法防御等价绕过（禁了 `write` 工具却开了 `bash` 就能用 `cat <<EOF > file` 写文件），只会制造虚假的安全感；按真实操作影响面分级配合底层路径与 AST 统一拦截，既让用户一键选对心仪节奏，又保证了安全边界在所有工具入口上逻辑自洽。

### 6.2 `mvdan.cc/sh/v3/syntax` 递归 AST 解析 + 失败升 L2 vs 字符串前缀/正则黑名单匹配
- **备选路线**：用正则表达式匹配 `rm -rf`、`sudo`、`~/.ssh` 等危险子串来判断 Shell 命令是否安全。
- **当前取舍**：引入完整的 Bash/POSIX AST 语法解析器，递归拆解 `sh -c`、`powershell -EncodedCommand`、包装器命令、引号转义与重定向节点，且遇到任何语法解析异常一律执行原始 L3 扫描后按 L2 强制人工审批（Fail-Closed）。正则匹配面对变量拼接、引号穿插（如 `c""at ~/.s's'h/id_rsa`）或子 Shell 包装几乎形同虚设；真 AST 解析把“只自动放行结构干净、参数路径全在白名单根内的确定性命令”落到了实处。

### 6.3 统一 `inbox_items` 单表管理 9 类人机交互卡片 vs 按业务域拆散成多张独立审批表
- **备选路线**：命令审批建一张 `command_approvals` 表、业务提问建一张 `work_item_asks` 表、人设修改建一张 `soul_proposals` 表、建 Bot 提议再建一张 `bot_offers` 表。
- **当前取舍**：所有需要“挂起等待人类给一个明确决定”的事项统一收敛进 `inbox_items` 单表，在业务层通过 `ValidatePayload` 对 9 种 `kind` 实施强 Schema 校验与统一的 `args_hash` / CAS 状态机，并归约为 4 种标准 `ResolutionOutcome`。这让侧栏全局待办计数、P0 免打扰穿透通知、会话流内联卡片渲染、超时过期清理以及重启后的 `approval_resume` 续跑只需对接一套接口与一条 SSE 事件管道，避免了每加一种新交互提案就要在全栈重铺一套待办基础设施。
