# 三层权限体系与对话流内联审批规范

## 1. 业务背景与概念边界

Agent 在执行研发、网页自动化与桌面操控时需要调用文件读写、Shell 命令、浏览器写操作与系统前台动作。权限体系既要在日常受控模式下守住工作区目录边界与高危命令人工确认，又要在用户显式切到全放行模式时提供零弹窗无阻断的极速执行体验，并在进程重启后仍能接续未决审批。

在权限架构与审批归属上，本规范确立三项核心边界：
- **`会话 > Bot > 全局默认` 三层继承（默认 `accept_edits`）**：移除无实际表结构的「项目层」伪第四层，统一按会话覆盖、Bot 默认、全局设置三层解析，并提供一键「恢复继承」。
- **`full_access` 真正全放行 vs 受控三档严格沙箱**：用户显式选择 **`full_access`** 时，Native、Claude Code、Codex 与 Antigravity 四引擎统一全放行（零工具审批弹窗、零宿主额外 L3 工具/路径二次拦截）；`AllowedRoots` 目录越界校验、跨平台路径逃逸防御与 Shell AST 风险分级仅在 **`ask` / `accept_edits` / `smart_auto`** 三档受控模式下生效。
- **一次性安全审批内联于对话流（不建工作项）**：`cmd`、`browser_write`、`computer_foreground` 属于单次动作安全放行，直接在当前会话流内就地点击允许或拒绝（仅在已关联工作项时向 `ItemDetailView` 同步投影），与归属工作项的业务决策 `Needs you`（见 `06` 规范）严格区分；同时将 `memory_candidate` 迁入右栏「记忆」页顶部、`fail` 提醒放回对应会话流，彻底删除旧 `MissionControlView`。

**功能范围**：
- **本次覆盖**：三层权限继承与「恢复继承」、四档模式语义（含 `full_access` 四引擎真正全放行）、受控三档下的 `AllowedRoots` 跨平台路径沙箱与 Shell AST `L0–L3` 矩阵、对话流 `.security-surface` 内联审批卡、`expected_args_hash` 防篡改校验、挂起释放并发槽、四引擎统一的会话级记住放行（`remember_scope = 'session'`）、以及服务重启后的 `approval_resume` 自动续跑。
- **明确不做**：项目级第四层权限开关、`full_access` 下嵌套二次拦截红线、多人会签审批流。

---

## 2. 界面布局与交互主链路

### 2.1 三层权限继承选择器与「恢复继承」

![会话输入框底部权限档位选择弹层：支持在逐项询问、自动改文件、智能代审与完全放行四档间切换](./assets/p07-permission-popover-modes.png)

1. **三处配置入口与继承优先级**：
   - **全局默认层**（`Settings → 通用 → 默认执行权限`）：持久化于服务端 `app_settings` 表 `key = 'global'` 单行记录的 `value_json.default_permission_mode`，出厂默认值为 **`accept_edits`（自动改文件）**，前后端兜底完全一致。
   - **Bot 默认层**（`NewBotDialog` 或右栏 `设置 → 权限`）：默认值为 `inherit`（跟随全局默认），可指定该专职 Bot 的专属档位（例如给只读审查 Bot 设 `ask`）。
   - **会话覆盖层**（输入框底栏 `PermissionPopover`，上图）：展示当前会话实时生效档位与继承来源副标题（`继承自 Bot 默认` / `继承自全局默认` / `当前会话已覆盖`）；点选任意档位即写入 `sessions.permission_mode_override` 仅对本会话生效，存在覆盖时底部显示**「恢复继承」**按钮一键清回 `NULL`。

### 2.2 对话流内联审批卡（`ApprovalCallCard`）与就地裁决

![受控模式下触发 L2 远端推送命令时的对话流内联审批卡：7px 暖琥珀圆点、中性底色、精确命令预览与 args_hash 校验](./assets/p07-inline-approval-card.png)

1. **克制高辨识度视觉规范（`.security-surface`，上图主区）**：
   - 严格遵守全局视觉禁令：高度超过 `20px` 的审批容器禁止铺涂大面积琥珀警告底色，统一采用轻中性卡片底色 + 左上角 `7px` 暖琥珀状态圆点 + 等宽代码块完整展示待执行的命令原文、工作目录或目标网址（若该运行关联了工作项，`ItemDetailView` 同步投影完全同构的审批卡）。
2. **三种人类裁决动作**：
   - **「允许」（单次放行）**：携带卡片上的 `expected_args_hash` 提交批准，服务端验签通过后立即重获并发槽继续执行当前工具调用，卡片原地转为紧凑的「已允许」留痕行。
   - **「本会话允许」（`remember_scope = 'session'`）**：放行本次调用，并在控制面会话缓存中登记该工具与命令前缀/域名模式，当前会话后续同类调用在四引擎上统一自动放行。
   - **「拒绝」（支持附拒绝说明）**：点击拒绝或展开填入拒绝理由（写入 `resolution.note`），工具调用立即返回结构化拒绝错误与用户说明，引导模型换用安全方案而无需强杀整轮对话。

---

## 3. 状态流转与端到端调用时序

### 3.1 工具调用权限评估与审批卡片状态机

```mermaid
stateDiagram-v2
    [*] --> mode_check: 拦截四引擎工具调用 / 网页写操作 / 前台桌面动作

    mode_check --> auto_allow_exec: effective_mode == full_access (四引擎真正全放行，零弹窗零 L3 工具拦截)
    mode_check --> controlled_classify: effective_mode in [ask, accept_edits, smart_auto]

    controlled_classify --> hard_deny_l3: 命中受控模式 L3 路径逃逸 / 宿主密钥 / 控制库保护
    controlled_classify --> auto_allow_exec: L0 只读原语 / session 已记住放行 / 命中当前受控档位自动放行规则
    controlled_classify --> pending_approval: 命中需人工确认项 (写入 inbox_items state=pending, 释放并发槽)

    pending_approval --> resolved_hot_resume: 在线批准 (校验 expected_args_hash 通过 -> 重获并发槽继续原工具调用)
    pending_approval --> rejected_hot_continue: 在线拒绝 (向模型返回拒绝原因 note; AGY 静默时最多有界续跑 2 次)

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
    DB-->>UI: Global/Session SSE 实时渲染内联 ApprovalCallCard
    Perm->>Gate: SlotReleaser.Release() 归还当前引擎并发槽，挂起 AskWaiter 等待裁决

    UI->>Perm: POST /v1/inbox/:item_id/resolve (kind="cmd", decision="allow", expected_args_hash, remember_scope?)
    Perm->>DB: WriteTx 校验 state==pending 且 expected_args_hash == args_hash (已处理返 409 INBOX_ALREADY_RESOLVED，哈希不符返 409 INBOX_HASH_MISMATCH，缺哈希返 400 INVALID_REQUEST) -> 更新 state=resolved
    opt remember_scope == "session"
        Perm->>Perm: 写入 SessionApprovalCache(session_id, tool, pattern) 供四引擎后续调用共享复用
    end
    DB-->>UI: SSE 推送审批卡片收拢为「已允许」

    alt 原运行 Waiter 在线 (常规热恢复)
        Perm->>Gate: 重新获取引擎并发槽并唤醒 Waiter
        Perm-->>Harness: 返回 Approved=true，原工具调用立即执行
    else 服务曾重启导致原 Run 已 interrupted (冷恢复)
        Perm->>Harness: 自动调度新 Run (trigger_kind="approval_resume")，将用户批准/拒绝结果注入上下文继续推进
    end
```

---

## 4. 核心领域模型与字段关系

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
        string kind "cmd | browser_write | computer_foreground"
        string state "pending | resolved | rejected | ignored | expired"
        string bot_id FK
        string session_id FK
        string run_id FK
        string call_id "关联工具调用 ID"
        string summary "可读命令或动作摘要"
        json payload_json "tool, command_or_args, cwd, risk_level, target_paths"
        string args_hash "规范化参数 SHA-256 防篡改摘要"
        json resolution_json "decision, remember_scope, note, decided_at"
        int revision
    }
```

### 4.2 四档权限模式 × 操作类别完整判定矩阵

| 操作分级与代表动作 | `ask`（逐项询问） | `accept_edits`（默认 · 自动改文件） | `smart_auto`（智能代审） | `full_access`（完全放行） |
| :--- | :---: | :---: | :---: | :---: |
| **`L0` 只读与安全内置原语**：工作区内 `read/glob/grep`、`ello whoami/items/ask/session show` | 自动放行 | 自动放行 | 自动放行 | **自动放行** |
| **`L1a` 工作区内文件写改**：`AllowedRoots` 内的 `write / edit / file_edit`（含 Codex 映射） | 弹内联审批 | **自动放行** | 自动放行 | **自动放行** |
| **`L1b` 低风险辅助动作**：本地回环 `127.0.0.1` 浏览器读取、白名单只读测试/检查 Shell 命令 | 弹内联审批 | 弹内联审批 | **自动放行** | **自动放行** |
| **`L2` 越界与高影响操作**：`AllowedRoots` 外文件读写、`.env / .git/hooks` 修改、常规与写远端 Shell（如 `git push`）、外站 `browser_write`、前台 `computer_foreground` | 弹内联审批 | 弹内联审批 | 弹内联审批 | **自动放行**（四引擎零弹窗直通） |
| **受控模式 `L3` 硬护栏**：`~/.ssh` 等宿主私钥、`ello.db / api.token`、符号链接与 NTFS Junction 越界逃逸、Windows 扩展路径/ADS/保留设备名走私、深层嵌套混淆 Shell | **硬阻断拒绝** | **硬阻断拒绝** | **硬阻断拒绝** | **不启用宿主额外工具拦截**（交由引擎全权直跑） |

### 4.3 核心领域不变量

1. **三层继承确定性不变量**：任意会话的生效权限恒由纯函数 ` coalesce(session.permission_mode_override, nullIfInherit(bot.default_permission_mode), settings.default_permission_mode, 'accept_edits') ` 唯一决定，前端展示标签与后端调度器读取完全同源。
2. **受控模式跨平台路径沙箱不变量**：在 `ask / accept_edits / smart_auto` 三档下，控制面必须为四大引擎统一注入会话绑定项目与专属工作区的真实 `AllowedRoots`，先剥离 `\\?\` / `\\.\` / `\\?\UNC\` 前缀并拦截驱动器相对路径、NTFS ADS（`::$DATA`）、尾部点空格及保留设备名，再通过 `os.Lstat` + 重解析点检测与 `os.Root` 阻断符号链接/NTFS Junction 逃逸（绝不允许因 `AllowedRoots` 漏传退化为默认放行）。
3. **高危审批参数哈希绑定不变量**：任何 `kind IN ('cmd', 'browser_write', 'computer_foreground')` 的批准请求必须携带非空 `expected_args_hash` 且与入库 `args_hash` 字节级恒等（无论从对话流卡片还是 `ItemDetailView` 投影提交），缺失或不匹配一律拒绝放行。
4. **拒绝后有界续跑防死循环不变量**：当工具被人类拒绝或受控 `L3` 拦截后，若外部引擎（如 Antigravity）未生成回复即静默结束回合，控制面自动注入拒绝说明触发续跑的次数在单轮内严格不超过 **`2` 次**，超出即输出明确提示并终止。

---

## 5. 跨端接口、SSE 事件与 CLI 契约

### 5.1 Public Control Plane 接口

- **三层权限读写与恢复继承**：
  - `PATCH /v1/settings`：更新全局 `{ default_permission_mode: "ask" | "accept_edits" | "smart_auto" | "full_access", expected_revision }`。
  - `PATCH /v1/bots/:bot_id`：更新 Bot 默认 `{ default_permission_mode: "inherit" | "ask" | ..., expected_revision }`。
  - `PATCH /v1/sessions/:sid`：更新会话级 `{ permission_mode_override: "ask" | ... | null, expected_revision }`（传 `null` 即恢复继承）。
- **内联审批查询与防篡改裁决**：
  - `GET /v1/inbox`：支持 `state=pending|resolved|all`、`kind=cmd|browser_write|computer_foreground`、`bot_id`、`session_id` 过滤。
  - `GET /v1/inbox/:item_id`：获取单条审批详情与 `args_hash`。
  - `POST /v1/inbox/:item_id/resolve`：携带 `Idempotency-Key` 头，请求 `{ kind: "cmd" | "browser_write" | "computer_foreground", decision: "allow" | "deny", expected_args_hash: string, remember_scope?: "once" | "session", expected_revision?: number, decided_via?: string, note?: string }`；缺少哈希返回 `400 INVALID_REQUEST`，哈希不匹配返回 `409 INBOX_HASH_MISMATCH`（`40913`），已被他端处理返回 `409 INBOX_ALREADY_RESOLVED`（`40912`）；响应 `{ item, outcome, resolution, resumed_via }`（在线热唤醒与重启后触发 `approval_resume` 新回合的恢复路径由 `resumed_via` 标识）。

### 5.2 实时同步事件

- **Global Delta SSE（`GET /v1/events/stream`）** 与 **Per-Session SSE（`GET /v1/sessions/:sid/stream`）**：
  - 审批挂起与裁决在 Global Delta SSE 推送 `inbox`（`created` / `state_changed`）事件，并在 Per-Session SSE 实时推送 `approval.requested` 与 `approval.resolved` 事件，多窗口审批卡毫秒级同步收拢，消除已批卡片二次误点。

### 5.3 `ello` CLI 契约

```bash
# 1. 查看与切换全局、Bot 及单会话权限档位（支持 --inherit 恢复继承）
ello settings perm [--set ask|accept_edits|smart_auto|full_access] [--json|--text]
ello bot update <bot_id_or_name> --perm <inherit|ask|accept_edits|smart_auto|full_access>
ello session perm <session_id> (--set <ask|accept_edits|smart_auto|full_access> | --inherit)

# 2. 终端查看待审批命令并在核对 args_hash 后放行或附理由拒绝
ello approvals list [--state pending] [--bot <bot>] [--session <sid>] [--json|--text]
ello approvals show <inbox_item_id> [--json|--text]
ello approvals approve <inbox_item_id> --args-hash <sha256> [--remember-session] [--json|--text]
ello approvals deny <inbox_item_id> [--reason '请改用独立测试分支，禁止直接推主干'] [--json|--text]
```

---

## 6. 关键设计取舍

1. **三层继承（`会话 > Bot > 全局`）取代四层，去掉低频项目级权限层**：实际使用中权限信任度取决于「当前正在跑什么任务（会话）」和「这个 Bot 担任什么角色（审查员 vs 主力开发）」，额外叠加一层项目默认权限只会让用户搞不清当前档位究竟来自哪一层；三层链条配合显式来源标注与一键「恢复继承」，既够用又一目了然。
2. **`full_access` 彻底回归真正的全放行，不搞四引擎表现分裂的隐式拦截**：此前 Claude Code 与 Codex 在 `full_access` 下走原生全放行、Native 与 AGY 却仍被宿主规则二次拦截，既违背用户切到「完全放行」的明确预期，也造成跨引擎行为不一致；把目录沙箱与命令分级集中做在受控三档（默认 `accept_edits`），把 `full_access` 交还给需要完全自主长跑的高信任场景，边界最诚实。
3. **重启后点审批卡自动拉起 `approval_resume` 新回合，而非标为过期逼用户重打一遍**：守护进程升级或宿主机休眠重启后，用户面对界面上留存的待批命令点击「允许」，直觉预期就是让 Bot 接着把活干完；通过注入已批准结论启动新回合续跑，既遵守「崩溃不盲目自动重放副作用」的安全原则，又在拿到人类明确授权后无缝恢复任务。
