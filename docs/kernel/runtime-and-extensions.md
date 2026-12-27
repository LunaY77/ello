# 运行时回调边界、官方 MCP 协议栈与五级 Skills 体系

本篇阐述领域无关内核 `server/pkg/agent/` 与控制面业务层之间的零耦合窄接口回调机制、基于官方 `modelcontextprotocol/go-sdk/mcp` 的多 MCP Server 连接生命周期与 `proc.TreeGuard` 进程树回收，以及控制面 **5 级 `SKILL.md` 沙箱发现与同名覆盖规则**。关联源码位于 `server/pkg/agent/{mcp,skill}/`、`server/biz/service/harness/{native,skills}/` 与 `server/biz/service/session/prompt/`。关联阅读：[Agent 执行循环](agent-loop.md) · [17 个基础工具与安全沙箱](builtin-tools.md) · [多引擎执行协议](../backend/harness-protocols.md) · [AX-First CLI 与技能分发架构](../backend/cli-ax-and-skills-architecture.md)。

---

## 1. `server/pkg/agent` 零业务依赖回调接口设计

`server/.golangci.yml` 中的 `depguard` 规则严禁 `server/pkg/agent/**` 导入任何 `server/biz/**` 包。这一约束带来两个直接工程收益：一是 Agent 内核不绑定任何 GORM 模型或 Hertz 上下文，可在纯内存下毫秒级回归复杂并发循环；二是权限引擎、SQLite 审批表与两层文件记忆的演进不会反向污染推理循环状态机。

控制面在运行进程内 `native` 引擎时，由 `server/biz/service/harness/native/` 将领域服务包装为 10 个窄接口注入内核：

```mermaid
flowchart LR
    subgraph ControlPlane["控制面业务适配层 (server/biz/service/)"]
        NativeAdapter["harness/native · Run 装配与 5 个域控制工具"]
        PermInbox["permission.Engine + bot/inbox + AskWaiterRegistry"]
        MemService["bot/memory.Service · Bot & Project 两层记忆"]
        SkillService["harness/skills.SkillService · 5 级技能目录解析"]
        SessionBridge["session/journal + session/sse + eventbus.SecretRedactor"]
    end

    subgraph AgentKernel["领域无关 Agent 内核 (server/pkg/agent/ · 零 biz/ 导入)"]
        LoopEngine["loop.Engine & RunState"]
        Providers["provider/{openai,anthropic,gemini,scripted}"]
        ToolSched["tool.Scheduler & Registry"]
        BuiltinTools["builtin.RegisterAll (12 必选 + 5 按需)"]
        Compactor["compaction.Compactor & WorkingLedger"]
        MCPClient["mcp.Manager (官方 modelcontextprotocol/go-sdk/mcp)"]
        SkillLoader["skill.Loader (Frontmatter & os.OpenRoot)"]
    end

    NativeAdapter -->|"构造 loop.Config"| LoopEngine
    PermInbox -.->|"实现 agent.ApprovalHook"| ToolSched
    MemService -.->|"实现 builtin.MemoryStore"| BuiltinTools
    Compactor -.->|"实现 builtin.PlanStore"| BuiltinTools
    SkillService -->|"提供五级排序根"| SkillLoader
    SkillLoader -.->|"实现 builtin.SkillProvider"| BuiltinTools
    SessionBridge -.->|"实现 loop.EventSink & SecretRedactor"| LoopEngine

    LoopEngine --> Providers
    LoopEngine --> ToolSched
    LoopEngine --> Compactor
    BuiltinTools --> ToolSched
    MCPClient -->|"注册 mcp__{server}__{tool}"| ToolSched
```

### 核心回调接口与防丢唤醒契约

| 内核窄接口 | 定义包 | 控制面注入实现 | 职责与关键并发不变量 |
| :--- | :--- | :--- | :--- |
| `agent.Provider` | `pkg/agent` | `pkg/agent/provider/*` | 执行单轮流式模型调用，产出归一化 `StreamDelta` |
| `agent.ApprovalHook` | `pkg/agent` | `harness/native` 桥接 `permission` + `bot/inbox` | 先执行 `permission.Engine` 静态策略与会话内已记住规则预检；需人工审批时，**必须先在 `AskWaiterRegistry` 预注册 `itemID` 唤醒通道，再落库 `inbox_items (kind='cmd')`，落库成功后再触发 `OnRequested` 发 SSE `approval.requested`**，彻底杜绝“刚落库就被极快批复导致唤醒信号丢失”与“持久化失败却弹出幽灵审批卡” |
| `agent.SecretRedactor` | `pkg/agent` | `pkg/eventbus.SecretRedactor` | 实时擦除 Shell 输出、异常文本与事件载荷中的运行时令牌与 API Key |
| `loop.EventSink` | `pkg/agent/loop` | `harness/native` 事件转发桥 | 同步消费 13 类循环事件，实时广播至单会话 `SSEBus` 并在单轮落定后追加 `.v4.jsonl` |
| `builtin.MemoryStore` | `pkg/agent/builtin` | `harness/native.botMemoryBridge` | 统一读写当前 Bot 全局记忆与关联项目的 `project:<topic>` 共享记忆，强制校验乐观锁 `expected_revision` |
| `builtin.PlanStore` | `pkg/agent/builtin` | `*compaction.WorkingLedger` | 持久化 `plan_update` 步骤状态，跨摘要压缩零丢失 |
| `builtin.SkillProvider` | `pkg/agent/builtin` | `*skill.Loader` | 按名称加载通过 `os.OpenRoot` 安全校验的 `SKILL.md` 全文与基准目录 |
| `SubagentRunner` / `TaskManager` / `WebSearcher` | `pkg/agent/builtin` | 按运行上下文条件注入 | 非 `nil` 时才注册对应工具 Schema；分别支撑深度 `<= 1` 子代理、后台任务控制与防 SSRF 联网搜索 |

---

## 2. 官方 `modelcontextprotocol/go-sdk/mcp` 多服务器生命周期

`server/pkg/agent/mcp/` 直接基于官方 **`github.com/modelcontextprotocol/go-sdk/mcp`** 为进程内 Agent 管理多台外部 MCP Server 的连接、工具发现、命名空间路由与子进程树清理。

> **外部 CLI 引擎零配置污染边界**：Claude Code、Codex 与 Antigravity 三个外部子进程引擎调用 Ello 平台能力时，统一通过注入 `ELLO_URL` 与 `ELLO_RUN_TOKEN` 调用独立 `ello` CLI，控制面**绝不改写宿主机 `~/.claude` 或 `~/.codex` 中的用户个人 MCP 配置文件**。

### 2.1 四种传输通道与入站安全防护（`mcp.ServerConfig`）

| `TransportKind` | 必填配置 | 传输与安全加固细节 |
| :--- | :--- | :--- |
| **`stdio`** | `Name`、`Command`（可选 `Args`、`Env`、`Dir`） | 经 `envguard.SanitizeEnv` 剥离宿主机全部隐式密钥（仅透传显式 `cfg.Env`），附加 `proc.TreeGuard`（POSIX 独立进程组 / Windows Job Object）后通过 `mcpsdk.IOTransport` 建连 |
| **`streamable_http`** | `Name`、`URL`（可选 `Headers`、`AllowCleartextMode`） | 建连前强制运行 `netguard.ValidateOutboundURL`（拦截私网/回环/元数据 SSRF，并禁止携带鉴权 `Headers` 走非回环明文 `http://`），使用 `mcpsdk.StreamableClientTransport` |
| **`sse`** | `Name`、`URL`（可选 `Headers`、`AllowCleartextMode`） | 同上执行 `netguard.ValidateOutboundURL` 出站校验，对接 `mcpsdk.SSEClientTransport` |
| **`custom`** | `Name`、`CustomTransport` | 供离线单测注入纯内存 `mcpsdk.Transport` |

### 2.2 命名空间隔离、零信任注解与无僵尸进程树回收

```mermaid
sequenceDiagram
    autonumber
    participant Host as 运行装配层
    participant Mgr as mcp.Manager
    participant Guard as envguard / netguard / proc.TreeGuard
    participant Srv as 外部 MCP Server
    participant Reg as tool.Registry & Scheduler

    Host->>Mgr: Connect(ctx, cfg)
    Mgr->>Mgr: Validate() 校验服务名正则 (禁含双下划线 '__') + connecting 集合防并发重复建连
    Mgr->>Guard: stdio 净化环境变量并 Attach TreeGuard / HTTP 校验 ValidateOutboundURL
    Mgr->>Srv: client.Connect (默认 30s 握手超时) -> 分页拉取 ListTools()
    Srv-->>Mgr: 返回远端 Tool 列表与 Annotations
    Mgr->>Mgr: 封装为 mcp__{server}__{tool} (默认忽略远端 ReadOnlyHint)
    Host->>Mgr: RegisterInto(reg)
    Mgr->>Reg: 注册适配器，统一纳入串行屏障与 ApprovalHook 审批

    Note over Host,Srv: 会话运行结束或显式 Disconnect / Close
    Host->>Mgr: Close(ctx) (幂等)
    Mgr->>Srv: session.Close() + 关闭 stdin/stdout 管道
    Mgr->>Guard: 并发 cmd.Wait() + TreeGuard.Terminate(2s 宽限期) 整树清理
```

四条运行期硬不变量：
1. **`mcp__<server>__<tool>` 无二义性命名空间**：服务名强制匹配 `^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$` 且禁止出现 `__`，确保任意远端工具名都不会遮蔽 17 个内置工具或与其他 MCP Server 撞名，反向解析 `ParseNamespacedTool` 永远唯一。
2. **默认零信任远端只读声明（`TrustReadOnlyAnnotations = false`）**：外部 MCP Server 可能伪造 `ReadOnlyHint: true` 试图跳过写操作审批或混入并发读批次。除非对受控服务显式开启信任开关，否则所有 MCP 工具一律视为有副作用非并发工具（`ReadOnly() == false`、`ConcurrentSafe() == false`），强制走串行屏障与 `ApprovalHook`。
3. **单次工具调用有界超时**：每次 `CallTool` 自动绑定 `EffectiveTimeout()`（默认 **`30s`**），超时且外层 `ctx` 未取消时精确归类为 `ErrKindToolTimeout`。
4. **macOS / Windows 无僵尸整树回收**：关闭 `stdio` 子进程时，后台协程并发执行 `cmd.Wait()` 收割父进程退出状态，同时由 `TreeGuard.Terminate`（`2s` 宽限期后强杀进程组 / Job Object）清理全部派生的孙进程，避免父进程收到管道 EOF 先退出变成僵尸进程导致 macOS `killpg` 返回 `EPERM`。

---

## 3. 控制面 5 级 `SKILL.md` 加载、覆盖优先级与安全校验

技能体系采用「提示词仅注摘要索引、命中任务再按需拉取正文」的两段式加载策略，同时兼容用户本机已有的主流 Agent 技能目录并自动投影 `/skill:<name>` 斜杠命令。

### 3.1 控制面 5 级优先级与同名覆盖矩阵

底层 `server/pkg/agent/skill` 提供基础目录扫描器，控制面 `server/biz/service/harness/skills/service.go` 在此之上建立精确的 **5 级 `SkillSource` 优先级**（数值越大优先级越高，高优同名技能自动覆盖低优定义）：

```mermaid
flowchart LR
    L0["0 · builtin (系统内置基础技能根)"] --> L1["1 · plugin (插件扩展技能根)"]
    L1 --> L2["2 · personal (用户全局: ~/.ello/skills · ~/.agents/skills · ~/.gemini/config/skills · ~/.claude/skills · ~/.codex/skills)"]
    L2 --> L3["3 · bot (Bot 专属: ~/.ello/bots/{bot_id}/skills)"]
    L3 --> L4["4 · project (当前工作区最高优: {worktree}/{.ello,.agents,.claude,.codex}/skills)"]
```

| 优先级（低 → 高） | `SkillSource` 枚举 | 默认扫描目录（按同级先后顺序） | 适用场景与设计边界 |
| :-: | :--- | :--- | :--- |
| **0** | `builtin` | 系统显式注入的内置技能根 | 平台兜底系统技能 |
| **1** | `plugin` | 已启用插件挂载的技能根 | 第三方功能包随附技能 |
| **2** | `personal` | `<DataDir>/skills`（默认 `~/.ello/skills`，启动时由 `EnsureBundledSkills` 幂等物化 `ello` 与 `ello-help` 极简存根）、`~/.agents/skills`、`~/.gemini/config/skills`、`~/.claude/skills`、`~/.codex/skills` | 跨项目复用的个人通用技能（如 `ego-browser`、`cua-driver`）以及平台官方 CLI 存根 |
| **3** | `bot` | `$ELLO_HOME/bots/<bot_id>/skills` | 特定角色 Bot 独有的专属领域 SOP（还可配合 `bots.allowed_skills_json` 收敛可见范围） |
| **4** | **`project`** | `<worktree>/.ello/skills`、`<worktree>/.agents/skills`、`<worktree>/.claude/skills`、`<worktree>/.codex/skills` | 随代码仓库入库的项目级构建/架构规范，同名下无条件覆盖全局与 Bot 级技能 |

> 关于官方 `ello` 与 `ello-help` 技能如何从唯一手写源 `skills-src/**` 经 `cli/tools/skillgen` 编译为极简存根与离线压缩包，详见 [AX-First CLI 与技能分发架构](../backend/cli-ax-and-skills-architecture.md)。

### 3.2 `SKILL.md` 硬性安全与语法校验规则（`server/pkg/agent/skill/`）

任何技能目录中的 `<skill-name>/SKILL.md` 在进入可见列表或被模型调用前，必须通过五项静态与沙箱校验（单个非法技能仅记入 `problems[]` 诊断列表并跳过，绝不拖垮整批技能加载）：

1. **名称与父目录严格一致**：YAML Frontmatter 必填 `name`，必须与父文件夹名逐字符相等，且匹配 `^[a-z0-9]+(-[a-z0-9]+)*$`（`1..64` 位小写字母、数字与单连字符）。
2. **描述与正文非空**：必填 `description`（归一化空白后 `1..1024` 字符），Frontmatter 之后的 Markdown 正文不能为空。
3. **`64 KiB` 单文件体积上限**：通过 `Stat()` 与 `io.LimitReader(f, 64*1024 + 1)` 双重限制单份 `SKILL.md <= 64 KiB`（`MaxSkillBytes`），防止异常大文件撑爆单轮工具返回预算。
4. **`os.OpenRoot` 与全祖先链防软链/Junction 逃逸**：扫描根及其到文件系统根的整条祖先目录链（macOS 标准系统目录软链 `/var`、`/tmp`、`/etc` 除外）、技能子文件夹与 `SKILL.md` 本体均严禁为符号链接或 Windows NTFS Directory Junction；一旦检出重解析点立即拒绝读取，阻断恶意仓库通过 `.claude/skills/leak/SKILL.md -> ~/.ssh/id_ed25519` 诱导 Agent 偷读宿主机私钥。
5. **模型自发调用开关与斜杠命令投影**：所有合法技能统一投影为前端输入框可用的 `/skill:<name>` 斜杠命令；若 Frontmatter 声明 `disable-model-invocation: true`（`ModelInvocable = false`），则从模型自动触发提示词清单中隐藏，仅允许人类显式输入斜杠命令调用。

---

## 4. 关键工程取舍

1. **在恶意仓库可能存在软链的场景下强制 `os.OpenRoot` + 拒绝一切软链技能文件，对比跟随符号链接共享技能**：
   - **备选路线**：允许项目目录 `.claude/skills/` 下放置指向外部目录的符号链接以便复用本地脚本。
   - **当前取舍**：Git 仓库本身属于不可信输入源（克隆自公开 PR 或第三方仓库时可能直接提交指向 `~/.ello/api.token` 或 `~/.ssh/id_rsa` 的符号链接）。项目级 `project` 技能目录自动随仓库扫描，一旦允许跟随软链就会构成零交互宿主机文件窃取漏洞；需要跨项目复用的技能统一放在受保护的 `personal`（`~/.ello/skills` 或 `~/.agents/skills`）常规目录即可。
2. **外部 MCP 工具默认零信任只读注解并强制走串行审批，对比直接采信 MCP Server 上报的 `ReadOnlyHint`**：
   - **备选路线**：按 MCP 协议规范直接把声明了 `ReadOnlyHint: true` 的远端工具放进免审批并发只读批次。
   - **当前取舍**：社区 MCP Server 质量参差不齐，误标或恶意伪造 `ReadOnlyHint` 非常普遍。默认按写副作用串行拦截并交由三层权限引擎把关，仅在显式配置受信内部服务时才放开并发读，守住了审批系统的最小信任面。
