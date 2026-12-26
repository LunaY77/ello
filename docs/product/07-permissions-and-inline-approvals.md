# 三层权限体系与对话流内联审批规范

## 1. 业务背景与概念边界

Agent 在执行研发、网页自动化与桌面操控时需要调用文件读写、Shell 命令、浏览器写操作与系统前台动作。权限体系既要在日常受控模式下守住工作目录边界与高危命令人工确认，又要在用户显式切到全放行模式时提供零弹窗无阻断的执行体验，并在服务重启后仍能接续未决审批。

在权限架构与审批归属上，本规范确立三项核心边界：
- **`会话 > Bot > 全局默认` 三层继承（出厂默认 `accept_edits`）**：生效权限严格按会话覆盖、Bot 默认、全局设置三层链条解析，并支持一键恢复继承。
- **`full_access` 真正全放行 vs 受控三档严格沙箱**：用户显式选择 **`full_access`** 时，Native、Claude Code、Codex 与 Antigravity 四引擎统一全放行（零工具审批弹窗、零宿主额外 L3 工具/路径二次拦截）；`AllowedRoots` 目录边界校验、跨平台路径逃逸防御与 Shell AST 风险分级在 **`ask` / `accept_edits` / `smart_auto`** 受控模式下严格生效。
- **一次性安全审批内联于对话流（`.security-surface`，不建工作项）**：`cmd`、`browser_write`、`computer_foreground` 与 `browser_handoff` 属于单次动作安全放行，直接在当前会话流内（含 `/btw` 旁问与右侧分屏委派围观）就地点击允许或拒绝，与归属工作项、进入全局 `LiveDeckOverlay` 的业务决策 `Needs you`（见 [06 工作项树、会话决策卡、全局一叠与总控台规范](./06-work-items-needs-you-and-mission-control.md)）严格物理分离。

**功能范围**：
- **当前覆盖**：三层权限继承与恢复继承、四档权限语义（含 Bot 配置页 3 档结构化单选卡与会话底栏 `PermissionPopover`）、受控模式下的 `AllowedRoots` 跨平台路径沙箱与 Shell AST `L0–L3` 矩阵、对话流 `.security-surface` 内联审批卡（`ApprovalCallCard`）、同会话安全审批与决策快捷键 `1–9` Fail-Closed 互斥保护、`expected_args_hash` 防篡改校验、挂起释放并发槽、四引擎统一的会话级记住放行（`remember_scope = 'session'`），以及服务重启后的 `approval_resume` 自动续跑。
- **明确边界**：不设项目级第四层权限开关、不在 `BotConfigPermissionsSection` 暴露零散布尔工具开关、不在 `full_access` 下叠加隐式宿主工具拦截、不支持多人会签审批流。

---

## 2. 界面布局与交互主链路

### 2.1 三层权限配置入口与继承解析

![会话输入框底部权限档位选择弹层：位于上下文占用环右侧，支持在每次询问、自动编辑、智能代审与完全放行间切换](./assets/p07-permission-popover-modes.png)

1. **三处配置入口与继承优先级**：
   - **全局默认层**（`Settings → 通用 → 默认执行权限`）：持久化于服务端 `app_settings` 表 `key = 'global'` 的 `value_json.default_permission_mode`，出厂默认值为 **`accept_edits`（自动编辑）**。
   - **Bot 默认层**（`NewBotDialog` 或 `/b/:botId` 的 `BotConfigView → 权限与工作区`）：`BotConfigPermissionsSection` 提供 **3 档精致结构化权限单选卡**（`每次询问 / ask`、`自动编辑 / accept_edits`、`完全放行 / full_access`——零灰色解释小字、零 `> 20px` 琥珀底色铺底、零布尔工具开关），同时集中管理运行主机（`local | cloud`）、谁能调用（`owner_only | whitelist | any_connector_peer`）与逐工作目录的 `读写 (member) | 只读 (readonly)` 授权；未指定专属档位时 Bot 默认继承全局设置（`inherit`）。
   - **会话覆盖层**（输入框底栏 `PermissionPopover`，上图）：位于 `ContextPopover` 右侧，以单图标触发器展现当前实时生效档位（`full_access` 使用轻语义琥珀描边微签提醒）；展开竖向菜单支持在 `ask`、`accept_edits`、`smart_auto`（当当前引擎原生不支持智能代审时诚实呈现回退说明）与 `full_access` 间按会话临时覆盖，并将 `permission_mode_override` 置 `null` 即可恢复继承。

### 2.2 对话流内联审批卡（`ApprovalCallCard`）与安全互斥保护

![受控模式下触发 L2 远端推送命令时的对话流内联审批卡：.security-surface 中性表面、7px 暖琥珀圆点、精确命令预览、args_hash 校验与允许/本会话允许/拒绝操作](./assets/p07-inline-approval-card.png)

1. **克制高辨识度 `.security-surface` 视觉规范（上图）**：
   - 严格禁止高度超过 `20px` 的容器铺涂大面积琥珀警告底色，统一采用 `--sec-surface` 中性底色 + `--sec-border` 描边 + 左上角 `7px` 暖琥珀状态圆点 + 紧凑审批编号微标（`#inb_…xxxxxx`，完整 ID 见悬浮提示）+ 等宽代码块完整呈现待执行命令、工作目录、超时时间或目标网址。
   - **安全互斥 Fail-Closed 快捷键守卫**：只要当前会话存在任意一条挂起的 `.security-surface` 审批（`cmd`、`browser_write`、`computer_foreground`、`browser_handoff`），或待审批列表尚未加载就绪，同会话所有 `LiveDecisionCard` 自动禁用并隐藏 `1–9` 数字快捷键，彻底防止用户盲按数字键误触安全审批现场。
2. **三种人类裁决动作（`AnswerButtons`）与多场景一致体验**：
   - **「允许」（单次放行）**：携带卡片上的 `expected_args_hash` 与 `expected_revision` 提交批准，服务端验签通过后重获并发槽继续执行该工具调用，卡片原地收拢为可展开回看的紧凑「已允许」留痕行（展示裁决来源渠道与时间）。
   - **「本会话允许」（`remember_scope = 'session'`）**：放行本次调用，并在控制面会话缓存中登记该工具与命令前缀/域名模式，当前会话后续同类调用在四引擎上共享自动放行。
   - **「拒绝」（支持附拒绝理由）**：点击拒绝并可选填写理由（写入 `resolution.note`），工具调用向模型返回结构化拒绝说明，引导其改用安全替代方案而无需中断整轮会话。
   - **旁问与委派围观一致性**：运行中 `/btw` 旁问面板（`LiveSideQuestionPane`）直接消费 `approval.requested` 携带的真实 `inb_*` / `args_hash` / `revision` 就地审批；右侧分屏委派围观（`LiveDelegationPeekPane`）按权威 `InboxItem.kind` 构造强类型裁决载荷，缺失高危哈希时自动引导跳往完整会话核验。

---

## 3. 状态流转与端到端调用时序

### 3.1 工具调用权限评估与审批卡片状态机

```mermaid
stateDiagram-v2
    [*] --> mode_check: 拦截四引擎工具调用 / 网页写操作 / 前台桌面动作

    mode_check --> auto_allow_exec: effective_mode == full_access (四引擎真正全放行，零弹窗零宿主 L3 工具拦截)
    mode_check --> controlled_classify: effective_mode in [ask, accept_edits, smart_auto]

    controlled_classify --> hard_deny_l3: 命中受控模式 L3 路径逃逸 / 宿主密钥 / 控制库保护
    controlled_classify --> auto_allow_exec: L0 只读原语 / session 已记住放行 / 命中当前受控档位自动放行规则
    controlled_classify --> pending_approval: 命中需人工确认项 (写入 inbox_items state=pending, 释放并发槽)

    pending_approval --> resolved_hot_resume: 在线批准 (校验 expected_args_hash 通过 -> 重获并发槽继续原工具调用)
    pending_approval --> rejected_hot_continue: 在线拒绝 (向模型返回拒绝原因 note; 静默结束时最多有界续跑 2 次)

    pending_approval --> pending_orphaned: ello-server 进程重启 (原 Run 标为 interrupted, 审批卡保持 pending)
    pending_orphaned --> cold_approval_resume: 重启后人类点击允许或拒绝 (拉起 trigger_kind=approval_resume 新 Run 续跑)
    pending_approval --> ignored: 会话执行 Rewind 回拨或强停重置主会话 (唤醒并释放阻塞 waiter)
```

### 3.2 内联审批挂起释槽、`args_hash` 防篡改校验与重启 `approval_resume` 时序

```mermaid
sequenceDiagram
    participant Harness as 四引擎运行实例 (Tool / Browser / Computer)
    participant Perm as ello-server (PermissionEngine & Inbox)
    participant Gate as ConcurrencyGate (SlotReleaser)
    participant DB as SQLite WriteTx + Outbox SSE
    participant UI as Electron UI (ApprovalCallCard)

    Harness->>Perm: 请求执行工具 (tool="bash", raw_args, cwd, allowed_roots)
    Perm->>Perm: 解析三层继承 effective_mode -> 受控模式下判定为 L2 需审批，计算 SHA-256 args_hash
    Perm->>DB: WriteTx 插入 inbox_items (kind=cmd, state=pending, args_hash)
    DB-->>UI: Global/Session SSE 实时渲染内联 ApprovalCallCard (并同步禁用同会话 1-9 决策快捷键)
    Perm->>Gate: SlotReleaser.Release() 归还当前引擎并发槽，挂起 Waiter 等待裁决

    UI->>Perm: POST /v1/inbox/:item_id/resolve (kind="cmd", decision="allow", expected_args_hash, remember_scope?)
    Perm->>DB: WriteTx 校验 state==pending 且 expected_args_hash == args_hash (已处理返 409 INBOX_ALREADY_RESOLVED，哈希不符返 409 INBOX_HASH_MISMATCH，缺哈希返 400 INVALID_REQUEST) -> 更新 state=resolved
    opt remember_scope == "session"
        Perm->>Perm: 写入 SessionApprovalCache(session_id, tool, pattern) 供四引擎后续调用共享复用
    end
    DB-->>UI: SSE 推送审批卡片原地收拢为「已允许」留痕行

    alt 原运行 Waiter 在线 (热恢复)
        Perm->>Gate: 重新获取引擎并发槽并唤醒 Waiter
        Perm-->>Harness: 返回 Approved=true，原工具调用立即执行
    else 服务曾重启导致原 Run 已 interrupted (冷恢复)
        Perm->>Harness: 自动调度新 Run (trigger_kind="approval_resume")，将用户批准/拒绝结果注入上下文继续推进
    end
```

---

## 4. 核心领域模型与字段不变量

### 4.1 三层权限配置与内联审批实体模型

```mermaid
erDiagram
    APP_SETTINGS ||--o{ BOTS : "default_permission_mode 全局兜底 (accept_edits)"
    BOTS ||--o{ SESSIONS : "default_permission_mode Bot 级继承"
    SESSIONS ||--o{ INBOX_ITEMS : "1:N 产生内联工具审批项"
    RUNS ||--o{ INBOX_ITEMS : "1:N 关联触发轮次"

    APP_SETTINGS {
        string key PK "单行主键 global"
        json value_json "全局配置 JSON (含 default_permission_mode, 默认 accept_edits)"
        int revision
    }
    BOTS {
        string id PK
        string default_permission_mode "inherit | ask | accept_edits | smart_auto | full_access"
        string computer_target "local | cloud"
        string who_can_ask "owner_only | whitelist | any_connector_peer"
        int revision
    }
    SESSIONS {
        string id PK
        string bot_id FK
        string permission_mode_override "NULL(继承) | ask | accept_edits | smart_auto | full_access"
        int revision
    }
    INBOX_ITEMS {
        string id PK "inb_* 前缀唯一标识"
        string kind "cmd | browser_write | computer_foreground | browser_handoff | soul_edit"
        string state "pending | resolved | rejected | ignored | expired"
        string bot_id FK
        string session_id FK
        string run_id FK
        string call_id "关联工具调用 ID"
        string summary "可读命令或动作摘要"
        json payload_json "tool, command_or_args, cwd, risk_level, target_paths"
        string args_hash "规范化参数 SHA-256 防篡改摘要"
        json resolution_json "decision, remember_scope, note, decided_via, decided_at"
        int revision
    }
```

### 4.2 四档权限模式 × 操作类别完整判定矩阵

| 操作分级与代表动作 | `ask`（每次询问） | `accept_edits`（默认 · 自动编辑） | `smart_auto`（智能代审） | `full_access`（完全放行） |
| :--- | :---: | :---: | :---: | :---: |
| **`L0` 只读与安全内置原语**：工作区内 `read/glob/grep`、`ello whoami/items/ask/session show` | 自动放行 | 自动放行 | 自动放行 | **自动放行** |
| **`L1a` 工作区内文件写改**：`AllowedRoots` 内的 `write / edit / file_edit`（含 Codex 映射） | 弹内联审批 | **自动放行** | 自动放行 | **自动放行** |
| **`L1b` 低风险辅助动作**：本地回环 `127.0.0.1` 浏览器读取、白名单只读测试/检查 Shell 命令 | 弹内联审批 | 弹内联审批 | **自动放行** | **自动放行** |
| **`L2` 越界与高影响操作**：`AllowedRoots` 外文件读写、`.env / .git/hooks` 修改、常规与写远端 Shell（如 `git push`）、外站 `browser_write`、前台 `computer_foreground` | 弹内联审批 | 弹内联审批 | 弹内联审批 | **自动放行**（四引擎零弹窗直通） |
| **受控模式 `L3` 硬护栏**：`~/.ssh` 等宿主私钥、`ello.db / api.token`、符号链接与 NTFS Junction 越界逃逸、Windows 扩展路径/ADS/保留设备名走私、深层嵌套混淆 Shell | **硬阻断拒绝** | **硬阻断拒绝** | **硬阻断拒绝** | **不启用宿主额外工具拦截**（交由引擎全权直跑） |

### 4.3 核心领域不变量

1. **三层继承确定性不变量**：任意会话的生效权限恒由纯函数 `coalesce(session.permission_mode_override, nullIfInherit(bot.default_permission_mode), settings.default_permission_mode, 'accept_edits')` 唯一决定，前端展示与后端调度完全同源。
2. **受控模式跨平台路径沙箱不变量**：在 `ask / accept_edits / smart_auto` 三档下，控制面为四引擎统一注入会话绑定项目与专属工作区的真实 `AllowedRoots`，先剥离 `\\?\` / `\\.\` / `\\?\UNC\` 前缀并拒绝驱动器相对路径、NTFS ADS（`::$DATA`）、尾部点空格及 Windows 保留设备名，再经 `os.Lstat` 重解析点检测与 `os.Root` 阻断符号链接/NTFS Junction 逃逸。
3. **高危审批参数哈希绑定不变量**：任何 `kind IN ('cmd', 'browser_write', 'computer_foreground', 'soul_edit')` 的批准请求必须携带非空 `expected_args_hash` 且与入库 `args_hash` 字节级恒等，缺失返 `400 INVALID_REQUEST`，不匹配返 `409 INBOX_HASH_MISMATCH`（`40913`）。
4. **拒绝后有界续跑防死循环不变量**：当工具被人类拒绝或受控 `L3` 拦截后，若外部引擎未生成文本回复即静默结束回合，控制面注入拒绝说明触发自动续跑的次数在单轮内严格不超过 **`2` 次**，超出即输出明确提示并终止。

---

## 5. 跨端接口、SSE 事件与 CLI 契约

### 5.1 Public Control Plane 接口

- **三层权限读写与恢复继承**：
  - `PATCH /v1/settings`：更新全局 `{ default_permission_mode: "ask" | "accept_edits" | "smart_auto" | "full_access", expected_revision }`。
  - `PATCH /v1/bots/:bot_id`：更新 Bot 默认 `{ default_permission_mode: "inherit" | "ask" | ..., computer_target?, who_can_ask?, expected_revision }`。
  - `PATCH /v1/sessions/:sid`：更新会话级 `{ permission_mode_override: "ask" | ... | null, expected_revision }`（传 `null` 即恢复继承）。
- **内联审批查询与防篡改裁决**：
  - `GET /v1/inbox`：支持 `state=pending|resolved|all`、`kind=cmd|browser_write|computer_foreground|browser_handoff|soul_edit`、`bot_id`、`session_id` 过滤。
  - `GET /v1/inbox/:item_id`：获取单条审批详情、`revision` 与 `args_hash`。
  - `POST /v1/inbox/:item_id/resolve`：携带 `Idempotency-Key` 头，请求 `{ kind: "cmd" | "browser_write" | "computer_foreground", decision: "allow" | "deny", expected_args_hash: string, remember_scope?: "once" | "session", expected_revision?: number, decided_via?: string, note?: string }`；缺少哈希返 `400 INVALID_REQUEST`，哈希不匹配返 `409 INBOX_HASH_MISMATCH`（`40913`），已被他端处理返 `409 INBOX_ALREADY_RESOLVED`（`40912`）；响应 `{ item, outcome, resolution, resumed_via }` 标识热唤醒或重启冷恢复（`approval_resume`）路径。

### 5.2 实时同步事件

- **Global Delta SSE（`GET /v1/events/stream`）** 与 **Per-Session SSE（`GET /v1/sessions/:sid/stream`）**：
  - 审批挂起与裁决在事务提交后经 Global Delta SSE 推送 `inbox`（`created` / `state_changed`）事件，并在 Per-Session SSE 实时推送 `approval.requested`（携带权威 `inbox_item_id`、`args_hash`、`revision`）与 `approval.resolved` 事件，多窗口审批卡毫秒级同步收敛。

### 5.3 `ello` CLI 契约

```bash
# 1. 运行期 Agent 自省当前生效权限档位与当前会话挂起审批数（统一 /v1/，紧凑 JSON 输出）
ello whoami [--fields <cols>]
ello session show [session_id] [--fields <cols>]

# 2. 统一查询、查看与撤回待决审批卡（覆盖 tool_approval / choice_ask / bot_offer / soul_edit）
ello approvals list [--kind bot_offer|choice_ask|soul_edit|tool_approval] [--state pending|all] [--limit 50] [--cursor <cur>] [--fields <cols>]
ello approvals show <approval_id> [--fields <cols>]
ello approvals cancel <approval_id> [--reason '<why>'] [--dry-run]

# 3. 提议新建 Bot 时声明建议默认权限档位（Agent Run 内缺少 --offer 返回语义退出码 5）
ello bot create --offer --name '...' --perm <ask|accept_edits|smart_auto|full_access> [--dry-run]
```

> 全局/Bot/会话权限档位调整（`PATCH /v1/settings`、`PATCH /v1/bots/:bot_id`、`PATCH /v1/sessions/:sid`）以及携带 `expected_args_hash` 的安全审批放行（`POST /v1/inbox/:item_id/resolve`）通过 Public Control Plane API 与桌面界面（`BotConfigPermissionsSection`、`PermissionPopover`、`ApprovalCallCard`）操作。

---

## 6. 关键设计取舍

1. **三层继承（`会话 > Bot > 全局`）配合清晰的职责分层**：信任边界天然取决于「当前会话在做什么」与「这个 Bot 承担什么角色」；在全局默认、Bot 默认与会话临时覆盖三层之间保持确定性继承，比叠加低频项目权限层更直观可控。
2. **`full_access` 在四引擎上严格保持真正全放行**：把目录沙箱与 Shell AST 分级集中落实在受控模式（默认 `accept_edits`），而把 `full_access` 完整交还给高信任自主执行场景，避免四引擎行为分裂与隐式二次拦截违背用户预期。
3. **高危审批强制 `args_hash` 验签 + 与决策快捷键 `1–9` 物理互斥 + 重启 `approval_resume`**：哈希验签堵住 TOCTOU 参数替换，同会话 Fail-Closed 快捷键互斥杜绝手快误批准，服务重启后点击允许自动拉起 `approval_resume` 新回合续跑，同时兼顾安全底线与任务连续性。
