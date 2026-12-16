# 运行时装配、MCP 客户端与 Skills 扩展

> **Agent 速查卡**
> - **源码入口**：`server/pkg/agent/mcp/`（`config.go`、`manager.go`、`http_client.go`、`tool_adapter.go`）、`server/pkg/agent/skill/`（`loader.go`、`frontmatter.go`）、`server/biz/service/harness/`（`native_adapter.go`、`native_tools.go`、`native_approval.go`、`skills_service.go`、`skills_scan.go`）
> - **核心职责**：说明控制面如何以依赖注入装配领域无关的 `server/pkg/agent/`、如何经官方 `modelcontextprotocol/go-sdk` 接入外部 MCP 工具，以及如何跨多来源发现与加载 `SKILL.md`
> - **不可违反的边界**：`server/pkg/agent/` 严禁 import `server/biz/**`；MCP 远程 HTTP 传输必须经 `pkg/netguard` 校验防 SSRF 与明文泄露；Skill 扫描必须启用跨平台 Reparse Point / NTFS Junction 守卫防止目录逃逸
> - **相关文档**：[Agent 执行循环与模型层](./agent-loop.md) · [17 个内置工具参考](./builtin-tools.md) · [多引擎执行协议](../backend/harness-protocols.md)
> - **验证命令**：`cd server && CGO_ENABLED=0 go test -count=1 ./pkg/agent/mcp/... ./pkg/agent/skill/... ./biz/service/harness/...`

---

## 1. 控制面如何装配领域无关的 `server/pkg/agent/`

为了确保 `server/pkg/agent/` 可以独立编译、测试与复用，它绝不反向依赖任何控制面数据库、Hertz 路由或领域服务；所有业务能力均由 **`server/biz/service/harness/native_*.go`** 通过窄接口回调注入：

```mermaid
flowchart LR
    subgraph Biz["控制面适配层 (server/biz/service/harness)"]
        Adapter["NativeAdapter"]
        ToolsWire["native_tools.go\n(注入 Memory/Plan/Skill/Task 回调)"]
        ApprovalWire["native_approval.go\n(PermissionEngine + InboxService)"]
        JournalWire["native_journal.go\n(JSONL v4 + Session SSE)"]
    end

    subgraph Pkg["领域无关工具箱 (server/pkg/agent · 零 biz/ 依赖)"]
        Loop["loop.Engine"]
        Prov["provider (OpenAI / Anthropic / Gemini)"]
        Reg["tool.Registry + 17 Builtin Tools"]
        MCP["mcp.Manager (官方 go-sdk)"]
        Skill["skill.Loader"]
        Comp["compaction.Compactor"]
    end

    Adapter --> Loop
    ToolsWire -->|"builtin.Dependencies"| Reg
    ApprovalWire -->|"agent.ApprovalHook"| Loop
    JournalWire -->|"Event Callback"| Loop
    Loop --> Prov
    Loop --> Reg
    Loop --> Comp
    MCP -->|"ToolAdapter"| Reg
    Skill --> ToolsWire
```

这种装配方式带来三个直接好处：
1. **依赖边界可机械验证**：`.golangci.yml` 的 `depguard` 规则直接禁止 `server/pkg/agent/**` 导入 `github.com/LunaY77/ello/server/biz/**`，任何越界引用在 lint 阶段立即拦截；
2. **极速离线测试**：测试 `loop`、`compaction`、`builtin` 与 `mcp` 时完全不需要启动 SQLite 或 Hertz，配合 `provider.ScriptedProvider` 与 Go 1.25 `testing/synctest` 毫秒级完成全链路验证；
3. **统一安全护栏**：无论是 17 个内置工具还是动态接入的 MCP 工具，都会走同一条 `tool.Scheduler` + `agent.ApprovalHook` 审批链路。

---

## 2. 官方 MCP 客户端集成（`server/pkg/agent/mcp/`）

`server/pkg/agent/mcp/` 基于官方 **`github.com/modelcontextprotocol/go-sdk`** 实现，面向 Native 引擎按需接入外部工具服务：

| 文件 | 核心职责 |
| :--- | :--- |
| `config.go` | 解析与校验 MCP Server 配置（支持 `stdio` 本地子进程与远端 HTTP/Streamable HTTP 两种传输） |
| `manager.go` | 管理多台 MCP Server 的连接生命周期、工具列表发现与关闭回收 |
| `http_client.go` | 结合 `pkg/netguard` 对远端 MCP URL 执行协议与出站网络策略检查，防止 SSRF 与凭据泄露 |
| `tool_adapter.go` | 将远端 MCP 工具 Schema 动态包装为标准 `tool.Tool` 实例并注册进 `tool.Registry`，无缝享受统一的权限审批与脱敏管线 |

> 注：外部 CLI 引擎（Claude / Codex / Agy）调用 Ello 宿主能力时走独立的本机 Internal Agent Bridge + `ello` CLI，而不向外部 CLI 注入临时 MCP 配置（避免污染用户全局配置并确保单 Run 凭据可即时吊销）。

---

## 3. Skills 规范与多来源扫描体系

Skills 用于按需向模型注入特定任务的专家指令包（`<skill-name>/SKILL.md`），由工具箱解析层与控制面扫描层协同工作：

### 3.1 `SKILL.md` 格式与解析（`server/pkg/agent/skill/`）

- `frontmatter.go` 与 `loader.go` 解析 Markdown Frontmatter 中的必填字段 `name`（小写字母/数字/连字符，必须与目录名一致）、`description` 以及可选开关（如禁用模型主动调用标记）；
- 单文件实施体积上限保护，损坏或超限文件记录结构化告警而不阻塞其余技能加载；
- 系统提示中仅注入精简目录摘要，模型实际需要时再通过 `skill` 内置工具实时从磁盘读取正文。

### 3.2 控制面多来源优先级扫描（`server/biz/service/harness/skills_*.go`）

`skills_service.go` 与 `skills_scan.go` 并发扫描多级技能目录并按明确优先级合并（高优先级覆盖低优先级）：

```text
优先级（高 -> 低）：project > bot > personal > plugin > builtin
```

- **跨平台符号链接与 Junction 防护（`skills_reparse_{unix,windows}.go`）**：扫描目录时检查 `os.Lstat` 与 Windows Reparse Point，防止恶意软链或 NTFS Junction 把技能根目录外的文件暴露给模型；
- **前端与斜杠补全联动**：通过 `/v1/skills` 接口向前端提供技能元数据、多行说明与 `/skill:<name>` 斜杠补全列表，单个损坏文件通过 `problems[]` 透明呈现以便排查。
