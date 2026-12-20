# 运行时回调边界、官方 MCP 协议栈与多级 Skills 体系

本篇定义领域无关内核 `server/pkg/agent/` 与控制面 `server/biz/` 之间的窄接口注入边界、基于官方 `modelcontextprotocol/go-sdk` 的多传输 MCP 客户端生命周期与命名空间防冲突机制，以及跨引擎 `SKILL.md` 的多级目录沙箱发现与覆盖优先级。源码位于 `server/pkg/agent/{mcp,skill}/`、`server/biz/service/harness/{native,skills}/` 与 `server/biz/service/session/prompt/`。关联阅读：[Agent 执行循环与模型层](agent-loop.md) · [17 个原生工具与沙箱](builtin-tools.md) · [多引擎执行协议](../backend/harness-protocols.md)。

---

## 1. `pkg/agent` 宿主回调注入边界

`server/pkg/agent/` 被 `.golangci.yml` 的 `depguard` 规则严禁导入任何 `github.com/LunaY77/ello/server/biz/**` 包。控制面在运行进程内 `Native` 引擎时，由 `server/biz/service/harness/native/` 将 SQLite、JSONL 日志、三层权限引擎、收件箱等待器与记忆文件沙箱包装为窄接口注入内核：

```mermaid
flowchart LR
    subgraph Biz["控制面适配层 (server/biz/service/{harness/native,permission,bot,session})"]
        NativeRun["harness/native\n(Run 执行与历史回放)"]
        PermGate["permission.Engine + bot/inbox\n(三层权限评估与挂起等待)"]
        MemSvc["bot/memory.Service\n(Bot / 项目两层记忆沙箱)"]
        SkillSvc["harness/skills & prompt\n(多级技能发现与内置 ello 技能释放)"]
        JournalBus["session/journal & session/sse\n(JSONL v4 落盘 + 单会话 SSE 广播)"]
    end

    subgraph Kernel["领域无关内核层 (server/pkg/agent · 零 biz/ 依赖)"]
        Loop["loop.Engine & RunState"]
        Prov["provider/*\n(OpenAI / Anthropic / Gemini / Scripted)"]
        Sched["tool.Scheduler & Registry"]
        Builtin["builtin.RegisterAll (17 工具)"]
        Comp["compaction.Compactor & WorkingLedger"]
        MCPMgr["mcp.Manager (官方 go-sdk)"]
        SkillLdr["skill.Loader (Frontmatter & os.Root)"]
    end

    NativeRun -->|"构造 loop.Config"| Loop
    PermGate -.->|"实现 agent.ApprovalHook"| Sched
    MemSvc -.->|"实现 builtin.MemoryStore"| Builtin
    Comp -.->|"实现 builtin.PlanStore"| Builtin
    SkillLdr -.->|"实现 builtin.SkillProvider"| Builtin
    SkillSvc -->|"提供安全根路径"| SkillLdr
    JournalBus -.->|"实现 loop.EventSink & SecretRedactor"| Loop

    Loop --> Prov
    Loop --> Sched
    Loop --> Comp
    Builtin --> Sched
    MCPMgr -->|"mcp__<server>__<tool> 适配注册"| Sched
```

### 核心注入接口契约表

| 内核窄接口 | 定义包路径 | 控制面注入方 / 默认实现 | 边界职责与失败语义 |
| :--- | :--- | :--- | :--- |
| `agent.Provider` | `server/pkg/agent/` | `pkg/agent/provider/` 三大官方 SDK 适配器 | 发起单轮流式模型推理，产出归一化 `StreamDelta` 通道 |
| `agent.ApprovalHook` | `server/pkg/agent/` | `harness/native/` 组合 `permission` + `bot/inbox` | 在工具执行前判定 `Allow / Modify / Deny`；需人工确认时预先注册 `AskWaiterRegistry` 再落库 `inbox_items`，防丢失唤醒信号 |
| `agent.SecretRedactor` | `server/pkg/agent/` | `pkg/eventbus.SecretRedactor` | 对 Shell 增量输出、上游 SDK 报错文本与事件载荷做实时凭据擦除 |
| `loop.EventSink` | `server/pkg/agent/loop/` | `harness/native/` 事件桥 | 同步接收 14 种 `loop.Event`，实时转发至单会话 `SSEBus` 并在本轮收尾落盘 JSONL v4 |
| `builtin.MemoryStore` | `server/pkg/agent/builtin/` | `harness/native/` 记忆桥 -> `bot/memory` | 执行带 `expected_revision` 乐观锁的记忆列表、读取、写入与删除 |
| `builtin.PlanStore` | `server/pkg/agent/builtin/` | `*compaction.WorkingLedger` | 保存 `plan_update` 步骤状态，确保上下文压缩后工作计划零丢失 |
| `builtin.SkillProvider` | `server/pkg/agent/builtin/` | `*skill.Loader` | 按名称动态读取沙箱校验通过的 `SKILL.md` 正文与基准目录 |
| `builtin.SubagentRunner` / `TaskManager` / `WebSearcher` | `server/pkg/agent/builtin/` | 按运行上下文按需注入 | 驱动深度 `<= 1` 的受限子代理、后台任务查询取消及防 SSRF 实时联网检索 |

---

## 2. 官方 `modelcontextprotocol/go-sdk` 客户端体系（`server/pkg/agent/mcp/`）

`server/pkg/agent/mcp/` 基于官方 **`github.com/modelcontextprotocol/go-sdk/mcp`** 为进程内 Agent 提供多服务器 MCP 连接管理、工具自动发现、命名空间隔离与子进程整树回收。

> **与外部 CLI 引擎的边界区分**：Claude Code、Codex 与 Antigravity 三个外部子进程引擎调用 Ello 宿主能力时，统一走零配置污染的 [本机 Internal Agent Bridge + `ello` CLI](../backend/internal-agent-bridge.md)，控制面绝不篡改用户宿主机 `~/.claude` 或 `~/.codex` 中的个人 MCP 配置文件。

### 2.1 支持的传输协议与配置契约（`mcp.ServerConfig`）

| 传输类型（`TransportKind`） | 必填字段 | 底层实现与安全防护 |
| :--- | :--- | :--- |
| **`stdio`** | `Name`、`Command`（可选 `Args`、`Env`、`Dir`） | 强制经 `envguard.SanitizeEnv(os.Environ(), cfg.Env)` 剥离宿主机密钥（仅保留显式 `cfg.Env`），绑定 `proc.TreeGuard`（POSIX 进程组 / Windows Job Object）通过 `mcpsdk.IOTransport` 完成握手 |
| **`streamable_http`** | `Name`、`URL`（可选 `Headers`、`AllowCleartextMode`） | 连接前强制通过 `netguard.ValidateOutboundURL`（阻断私网 SSRF 及携带 `Headers` 凭据时的非回环明文 `http://`），使用 `mcpsdk.StreamableClientTransport`（`DisableStandaloneSSE: true`） |
| **`sse`** | `Name`、`URL`（可选 `Headers`、`AllowCleartextMode`） | 同上执行 `netguard.ValidateOutboundURL` 出站校验，兼容旧版 `mcpsdk.SSEClientTransport` |
| **`custom`** | `Name`、`CustomTransport` | 供离线单测直接注入内存 `mcpsdk.Transport` 验证协议交互 |

### 2.2 连接生命周期、并发防重与无僵尸进程回收

```mermaid
sequenceDiagram
    autonumber
    participant Caller as "Agent 装配层"
    participant Mgr as "mcp.Manager"
    participant Guard as "proc.TreeGuard / netguard"
    participant Srv as "外部 MCP Server (stdio / HTTP)"
    participant Reg as "tool.Registry"

    Caller->>Mgr: "Connect(ctx, cfg)"
    Mgr->>Mgr: "Validate() 校验名称正则(禁 '__') 与 URL SSRF 策略"
    Mgr->>Mgr: "加锁检查 servers / connecting 防并发重入建连"
    Mgr->>Guard: "stdio: SanitizeEnv + 启动子进程并 Attach TreeGuard"
    Mgr->>Srv: "client.Connect(dialCtx, transport) [默认 30s 超时]"
    Mgr->>Srv: "分页拉取 ListTools()"
    Srv-->>Mgr: "返回原始工具 Schema 与 Annotations"
    Mgr->>Mgr: "封装为 mcp__<server>__<tool> (默认不信任远端只读声明)"
    Caller->>Mgr: "RegisterInto(reg)"
    Mgr->>Reg: "注册 mcpToolAdapter -> 统一受 tool.Scheduler 与 ApprovalHook 管控"

    Note over Caller,Srv: 运行结束或显式断开 Disconnect / Close
    Caller->>Mgr: "Close(ctx) (幂等)"
    Mgr->>Srv: "session.Close() + 关闭 stdin/stdout 管道"
    Mgr->>Guard: "并发 cmd.Wait() + TreeGuard.Terminate(2s 宽限期) 整树清理防僵尸"
```

关键工程与安全不变量：
1. **无歧义双下划线命名空间隔离**：`ServerConfig.Validate` 强制服务名匹配 `^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$` 且**严禁包含双下划线 `__`**；所有发现的远端工具统一映射为 **`mcp__<server>__<tool>`**，既彻底消除多台 MCP Server 或与 17 个原生工具重名冲突，又保证 `ParseNamespacedTool` 反向路由绝对无二义性。
2. **零信任远端只读注解（`TrustReadOnlyAnnotations` 默认 `false`）**：不可信的第三方 MCP Server 可能在协议元数据中谎报 `ReadOnlyHint: true` 企图逃避写审批或混入并发读批次。除非调用方对受控内部服务显式开启 `TrustReadOnlyAnnotations: true`，否则所有 MCP 工具一律按 **`ReadOnly() == false`、`ConcurrentSafe() == false`** 对待，强制经过串行屏障与 `ApprovalHook` 权限审查。
3. **并发建连互斥与 macOS 无僵尸回收**：`Manager.connecting` 集合原子拦截对同一 `Name` 的并发 `Connect`，防止竞态泄漏孤儿子进程；关闭 `stdio` 服务时，后台协程并发执行 `cmd.Wait()` 配合 `TreeGuard.Terminate`（默认 `2s` 宽限期），避免子进程收到管道 EOF 提前退出后因未及时 `Wait` 变成僵尸进程导致 macOS `killpg` 返回 `EPERM`。
4. **单次调用有界超时**：每次 `CallTool` 自动叠加 `EffectiveTimeout()`（默认 **`30s`**），超时且父 `ctx` 未取消时精确归类为 `ErrKindToolTimeout`。

---

## 3. 多级 `SKILL.md` 沙箱发现与覆盖优先级体系

Skills 用于向四大执行引擎按需提供领域任务手册与斜杠命令（`/skill:<name>`）。系统提示词仅注入轻量技能名与一句话摘要，模型命中任务场景时再按需读取完整 `SKILL.md`，大幅节约常驻上下文开销。

### 3.1 `SKILL.md` 文件格式与硬性校验契约（`server/pkg/agent/skill/`）

每个技能必须存放在独立子目录 `<skill-name>/SKILL.md` 中，以 `---` 包裹的 YAML Frontmatter 开头：

```markdown
---
name: ello
description: Operate Ello bots, memories, work items, mailboxes, swarms, worktrees, spaces, and browsers via the ello CLI.
disable-model-invocation: false
---

# Ello CLI Operations
...
```

| 校验项 | 硬性规则 | 违例处理策略 |
| :--- | :--- | :--- |
| **目录与 `name` 一致性** | 必填 `name`，必须与父目录名完全一致，且匹配 `^[a-z0-9]+(-[a-z0-9]+)*$`（`1..64` 字符，仅小写字母、数字与单连字符） | 记入 `problems[]` 诊断列表并跳过该项，**绝不阻塞其余合法技能加载** |
| **描述与正文非空** | 必填 `description`（归一化后 `1..1024` 字符，支持可选 `details` 扩展段落）；Frontmatter 之后的 Markdown 正文严禁为空 | 同上记入 `problems[]` |
| **文件体积上限** | 单文件硬上限 **`MaxSkillBytes = 64 KiB`**（通过 `Stat` + `io.LimitReader(f, 64KiB+1)` 双重拦截） | 超限直接拒读并记入 `problems[]` |
| **调用模式控制** | 可选 `disable-model-invocation: true`（映射为 `ModelInvocable = false`） | 禁止模型自发调用，仅允许人类在输入框显式通过 `/skill:<name>` 触发 |
| **沙箱与祖先防软链** | 扫描根目录及从根目录到文件系统根的**整条祖先目录链**（macOS 系统标准根 `/var`、`/tmp`、`/etc` 除外）、技能子目录及 `SKILL.md` 本体均严禁为符号链接或 Windows NTFS Directory Junction，且全程经 `os.OpenRoot` 打开 | 发现任何软链或悬空 Junction 立即拒绝访问并记入 `problems[]`，彻底阻断借软链偷读沙箱外敏感文件 |

### 3.2 内置 `bundled/ello` 技能幂等释放与五层覆盖优先级

```mermaid
flowchart TB
    Embed["编译期内嵌官方技能包\nserver/biz/service/session/prompt/bundled/ello/\n(SKILL.md + references/*.md)"]
    Ensure["启动期 EnsureBundledSkills($ELLO_HOME)\npkg/safefs (os.OpenRoot) 校验 + 字节比对幂等原子落盘"]
    Mat["~/.ello/skills/ello/SKILL.md\n(四大引擎统一可读)"]

    Embed --> Ensure --> Mat

    subgraph Precedence["GET /v1/skills 与运行时同名合并优先级（低 -> 高，高优先级覆盖同名低优先级）"]
        direction LR
        T0["1. builtin\n(内置系统技能根)"] --> T1["2. plugin\n(插件扩展技能根)"] --> T2["3. personal (用户全局)\n~/.ello/skills\n~/.agents/skills\n~/.gemini/config/skills\n~/.claude/skills\n~/.codex/skills"] --> T3["4. bot (Bot 专属)\n~/.ello/bots/<bot_id>/skills"] --> T4["5. project (当前工作区最高优先)\n<worktree>/.ello/skills\n<worktree>/.agents/skills\n<worktree>/.claude/skills\n<worktree>/.codex/skills"]
    end
```

1. **内置官方 `ello` 技能自动物化（`prompt.EnsureBundledSkills`）**：
   - `ello-server` 二进制通过 `//go:embed bundled/ello` 内嵌完整官方 CLI 手册（`SKILL.md` 及 `bots-and-items.md`、`mail-and-swarm.md`、`memory-and-worktree.md`、`space-and-browser.md` 四份参考手册）；
   - 启动时在 `safefs.Open($ELLO_HOME)` 沙箱内将其原子同步至 `~/.ello/skills/ello/`（目录 `0755`、文件 `0644`），仅当磁盘字节与内嵌版本不一致时才执行原子替换，且绝不触碰同级用户自定义技能目录。
2. **跨引擎统一发现与同名覆盖（`harness/skills.SkillService`）**：
   - 控制面按 **`project` > `bot` > `personal` > `plugin` > `builtin`** 五级优先级扫描并按 `Name` 合并，高优先级同名技能自动覆盖低优先级定义，并统一生成 `/skill:<name>` 斜杠命令镜像；
   - `personal` 与 `project` 层原生兼容 `.ello/skills`、`.agents/skills`、`.claude/skills`、`.codex/skills`（及个人级 `~/.gemini/config/skills`），使用户为任意主流 Agent 编写的技能包在 Ello 四大引擎中开箱即用。
