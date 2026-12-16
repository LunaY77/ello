# 权限引擎、Shell AST 分析与统一收件箱审批

> **Agent 速查卡**
> - **源码入口**：`server/biz/service/permission/`（`engine.go`、`classifier.go`、`models.go`、`paths*.go`、`shell_lexer.go`、`shell_parser.go`、`shell_ast*.go`、`shell_nested*.go`、`shell_rules.go`、`shell_host_rules.go`、`shell_paths.go`、`reparse_{unix,windows}.go`）与 `server/biz/service/bot/`（`inbox_service.go`、`inbox_lifecycle.go`、`inbox_payload_validation.go`、`inbox_resolution_validation.go`、`inbox_types.go`）
> - **关键数据表 / API**：`inbox_items`（主键 `inb_<ULID>`）；公开审批接口见 `docs/openapi.json`（`/v1/inbox/*`）
> - **不可违反的边界**：L3 绝对硬红线在任何权限模式（含 `full_access`）下均不可绕过，且绝不穿透到 Inbox；审批状态唯一保存在 `inbox_items`，绝不在 `work_items` 双轨复制；审批挂起必须释放引擎并发槽，决议时强校验 `args_hash` 防参数篡改
> - **核心验证命令**：`cd server && CGO_ENABLED=0 go test -count=1 ./biz/service/permission/... ./biz/service/bot/...`

---

## 1. 四档权限模式与 L0–L3 风险矩阵

权限判定若只按工具名做静态开关，遇到同一个 `bash` 工具既可能运行只读的 `git status`，也可能运行窃取系统密钥链的命令，必然陷入“到处弹窗”或“全部放行”的两难。`server/biz/service/permission/engine.go` 通过“四层模式继承 + 四级风险矩阵（L0–L3）”统一裁决文件、Shell、浏览器与桌面 GUI 调用。

### 1.1 四层权限模式优先级

1. **继承顺序**：**会话覆写（`session.permission_mode`） > Bot 默认（非 `inherit` 时） > 项目默认（`project_default_mode`） > 全局默认（`default_mode`）**。
2. **安全回退**：请求 `smart_auto` 但当前引擎不支持，或请求 `full_access` 但策略关闭了 `allow_full_access`，自动降级为 `ask`。
3. **显式清单叠加**：策略支持 `deny_tools`（直接拒绝）、`ask_tools`（强制审批）以及 `ask_bash`（强制审批的对外发声或高影响 Shell 通配规则，如 `git push*`、`gh pr create*`、`gh pr merge*`、`gh issue comment*`、`gh pr comment*`、`gh release create*`）。

### 1.2 四档模式 × L0–L3 风险矩阵（`classifier.go`）

| 风险等级 / 典型操作 | `ask` | `accept_edits` | `smart_auto` | `full_access` |
| :--- | :---: | :---: | :---: | :---: |
| **L0 只读与安全宿主原语**（读文件、代码搜索、只读浏览器检查、受控 `ello` 原语） | ALLOW | ALLOW | ALLOW | ALLOW |
| **L1 工作区文件编辑**（允许根目录内的 `edit` / `write`） | ASK | ALLOW | ALLOW | ALLOW |
| **L1 其余低风险写**（AST 验证安全的只读/测试 Shell、本机 `localhost` 浏览器写、白名单后台 GUI 操作） | ASK | ASK | ALLOW | ALLOW |
| **L2 高风险 / 越界操作**（复杂或未白名单 Shell、工作区外路径、敏感路径、外站浏览器写、前台 GUI 接管、未分类工具） | ASK | ASK | ASK | ALLOW |
| **人工接力（`browser_handoff`）**（Passkey / 2FA / CAPTCHA / 登录 / 支付） | ASK | ASK | ASK | **ASK（强制人工）** |
| **L3 绝对硬红线**（空字节注入、系统密钥链/密码管理器 CLI、敏感凭据红线路径、策略硬禁规则） | **HARD_BLOCKED_L3** | **HARD_BLOCKED_L3** | **HARD_BLOCKED_L3** | **HARD_BLOCKED_L3** |

---

## 2. 跨平台 Shell 词法/AST 与路径安全分析

`server/biz/service/permission/shell_*.go` 与 `paths_*.go` 对所有命令执行做结构化语法拆解与路径边界核验，而非脆弱的前缀匹配：

- **POSIX + Windows 统一词法与嵌套拆解（`shell_lexer.go`、`shell_parser.go`、`shell_nested.go`、`shell_nested_win.go`）**：
  - 逐条拆解管道 `|`、复合连接符 `&&` / `||` / `;`，以全部子命令中的最高风险 `max_risk` 作为整条命令风险；
  - 递归展开包装器（`sh`、`bash`、`zsh`、`env`、`eval`、`xargs`、`sudo`、`timeout`）及 Windows 嵌套调用（`cmd /c`、`powershell -Command`、`pwsh -c`），统一规范化 `.exe` 后缀、大小写以及 PowerShell 反斜杠非转义语义；
  - 语法无法解析、存在未白名单命令、输出重定向、变量展开或命令替换时默认按安全原则升级风险（fail-closed）。
- **跨平台路径敏感度与防逃逸（`paths_normalize.go`、`paths_sensitivity.go`、`reparse_{unix,windows}.go`）**：
  - 先剥离并规范化 Windows 扩展前缀（`\\?\`、`\\.\`、`\\?\UNC\`），再执行根目录和敏感路径比对；
  - 拒绝 Windows 驱动器相对路径（`C:foo`）、根相对路径（`/sub`）、NTFS 备用数据流（`:stream` / `::$DATA`）、尾部点/空格（`key.pem.`）与保留设备名；
  - 通过 `os.Lstat` 与 Reparse Point 检查识别符号链接和 NTFS Directory Junction，防止借链接指向 `.ssh`、系统密钥库或控制面凭据文件。

### 典型 Shell 命令风险判定示例

| 风险等级 | 示例命令 | 判定依据 |
| :---: | :--- | :--- |
| **L0** | `ello memory search --query 'auth' --json` | 单条无复合操作符，命中受控宿主原语规则（`shell_host_rules.go`） |
| **L1** | `go test ./...`、`git status`、`rg TODO server/` | 命中安全只读/测试白名单，无重定向、无越界路径 |
| **L2** | `ls && rm -rf dist/`、`bash -c 'git push origin main'`、`cat ../../.env` | 含高风险写命令、嵌套拆解命中 `ask_bash` 或路径越出工作区根目录 |
| **L3** | `security dump-keychain`、`op item get prod`、`pwsh -c 'security ...'`、含 `\x00` 空字节 | 命中系统密钥库/密码管理器硬红线或空字节注入，返回 `HARD_BLOCKED_L3`（HTTP 403） |

---

## 3. 统一收件箱（`inbox_items`）：7 类人工待办与 `args_hash` 防篡改

所有需要人类拍板的阻塞点统一落在单表 `inbox_items`（`server/biz/service/bot/inbox_*.go`），建单时严格校验载荷结构（拒绝未知字段，浏览器类强制要求 `browser_tab_id`）并计算确定性 **`args_hash`** 落库；决议时校验摘要一致，防止“界面审批参数 A、实际执行参数 B”的篡改风险。

| `InboxKind` | 核心载荷字段 | 核心决议字段 | 典型来源 |
| :--- | :--- | :--- | :--- |
| **`cmd`** | `tool`、`command_or_args`、`cwd`、`risk_level`、`target_paths` | `decision: allow \| deny`、`remember_scope: once \| session \| project`、`note` | 工具与 Shell 审批 |
| **`choice`** | `question`、`multi_select`、`options`、`allow_note` | `decision: selected \| dismissed`、`selected_option_ids`、`note` | Agent 调用 `ello ask` 发起多选决策 |
| **`fail`** | `failure_source`、`ref_id`、`error_code`、`priority` | `action: retry \| mark_handled \| ignore`、`note` | Outbox 投递失败、工作流异常、ToS 熔断 |
| **`memory_candidate`** | `bot_id`、`topic_name`、`proposed_diff`、`source_session_id` | `action: accept \| edit_accept \| reject`、`edited_body` | 记忆整理候选晋升审核 |
| **`browser_handoff`** | `reason`、`browser_tab_id`、`origin`、`instruction` | `action: completed \| cancel`、`note` | 浏览器命中登录/2FA/CAPTCHA/支付人工接力 |
| **`browser_write`** | `browser_tab_id`、`origin`、`action_summary`、`action_args` | `decision: allow \| deny`、`note` | 外站浏览器高影响写操作审批 |
| **`computer_foreground`** | `app_name`、`bundle_id`、`action_summary`、`requires_foreground` | `decision: allow \| deny`、`note` | 桌面 GUI 切前台或非白名单窗口操作 |

---

## 4. 在线挂起（热路径）与重启续跑（冷路径）

```mermaid
flowchart TD
    Start["引擎发起工具调用"] --> Eval["permission.Engine.Decide()"]
    Eval --> L3{"路径/AST 命中 L3 硬红线?"}
    L3 -->|"是"| Block["HARD_BLOCKED_L3 立即拒绝 (不建 Inbox)"]
    L3 -->|"否"| Matrix{"四档模式 × L0-L2 矩阵"}
    Matrix -->|"ALLOW"| Exec["放行执行"]
    Matrix -->|"DENY"| Deny["策略拒绝"]
    Matrix -->|"ASK"| Create["InboxService 写 inbox_items + 计算 args_hash + SSE 广播"]

    Create --> Suspend["Run 切 waiting_for_user 并释放引擎并发槽"]
    Suspend --> WaitHuman["等待人类决议 (Web / Desktop / 飞书等)"]
    WaitHuman --> CheckWaiter{"内存 waiter 是否在线?"}
    CheckWaiter -->|"是 (热路径)"| Hot["校验 args_hash -> 唤醒原 Run 重新获槽"]
    CheckWaiter -->|"否 (重启后冷路径)"| Cold["校验 args_hash -> 触发 approval_resume 续跑会话"]
    Hot --> Final{"决议"}
    Cold --> Final
    Final -->|"allow"| Exec
    Final -->|"deny / reject"| Deny
```
