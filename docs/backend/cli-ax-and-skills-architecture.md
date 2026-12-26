# AX-First CLI 与自包含技能分发架构

本篇沉淀独立 `ello` 命令行工具（`cli/`）的 AX-First 架构设计、7 项硬契约、单一 `/v1/` 控制面双身份通道、离线 OpenAPI 自省与实时 SSE 流引擎、桌面后台导航安全模型，以及从唯一真源 `skills-src/**` 经 `cli/tools/skillgen` 到 `ello skills` 能力门控与 6 条机械防漂移门禁的完整闭环。核心源码位于 `cli/`、`skills-src/`、`skills/`、`resources/skills/`、`server/biz/service/session/prompt/` 与 `server/cmd/archcheck/`。关联阅读：[独立 Go CLI 规范](../../cli/AGENTS.md) · [控制面与服务架构](control-plane.md) · [工程规范与门禁](../architecture/engineering.md) · [研发与测试 SOP](../sop/development-and-qa.md)。

---

## 1. AX-First CLI 总体架构

Ello 采用 **「无头状态内核（`ello-server`） + 不对称双面投影（AX-First CLI + 薄 GUI 投影）」** 架构。人类看界面、做分屏审阅和交互式拍板统一在 Electron / Web 桌面端完成；独立二进制 `ello` 专注面向 Agent 与无 GUI 自动化，追求极薄、确定、零阻塞、可自愈与零漂移：

```mermaid
flowchart TB
    subgraph Source["唯一手写真源（零重复维护）"]
        IDL["idl/public/*.proto\n(公开控制面契约)"]
        SkillSrc["skills-src/\n├── stubs/_shared/cli-resolution.md\n├── stubs/{ello,ello-help}.md\n└── guides/{ello.md, ello-help.md, ello/references/*.md}"]
    end

    subgraph Codegen["确定性离线生成器（二次运行 0 diff）"]
        IDLGen["server/cmd/idlgen\n(gen_idl.sh)"]
        SkillGen["cli/tools/skillgen\n(--write / --check)"]
    end

    subgraph Embedded["内嵌进 ello 二进制的纯离线资产（CGO_ENABLED=0）"]
        OpenAPIGz["cli/internal/schemadata/openapi.json.gz\n(ModTime=0, OS=255, 0 条 /internal/)"]
        SkillBundle["cli/internal/skillsdata/bundle.json.gz\n(指南 + 7 篇参考册 + 存根 + 历史指纹)"]
        APIGen["cli/internal/api/client_gen.go"]
    end

    subgraph Distribution["最小存根分发面（~5.4 KB 总计）"]
        RepoStubs["skills/{ello,ello-help}/SKILL.md"]
        SrvStubs["server/.../prompt/bundled/{ello,ello-help}/SKILL.md\n(启动时由 EnsureBundledSkills 释放至 $ELLO_HOME/skills/)"]
        Digests["resources/skills/released-digests.json\n(只增不减官方 SHA-256 指纹清单)"]
    end

    subgraph Runtime["独立 ello CLI（24 命令组 / 108 条子命令）"]
        Offline["纯离线自省\nello schema [query] · ello skills list|get|install|update"]
        Hybrid["通用调用与实时流\nello api <METHOD> <PATH> [--jq] · StreamSSE (events watch / session stream)"]
        Domain["领域命令族\nbot / session / items / ask / approvals / mail / delegate / terminal / browser / memory / worktree / automation / wait / github / open"]
        Gate["300ms 非阻塞能力门控\ndesktop-ui (/healthz) · bot-session · host-admin"]
    end

    subgraph Daemon["ello-server 单一控制面守护进程"]
        PubAPI["统一 /v1/* 控制面监听器\n(/healthz, /v1/* 269 操作 · local_admin / ui_client / 回环 ert_* agent_run)"]
    end

    IDL --> IDLGen --> OpenAPIGz
    IDLGen --> APIGen
    SkillSrc --> SkillGen --> SkillBundle
    SkillGen --> RepoStubs
    SkillGen --> SrvStubs
    SkillGen --> Digests

    OpenAPIGz --> Offline
    SkillBundle --> Offline
    Offline --> Gate
    Gate -. "仅含 desktop-ui 标记时最多 1 次 ≤300ms 探测" .-> PubAPI
    APIGen --> Hybrid
    APIGen --> Domain
    Hybrid --> PubAPI
    Domain --> PubAPI
```

**模块物理隔离与目录分层**：
- `cli/go.mod` 独立于 `server/go.mod`，仅依赖 `github.com/spf13/cobra`、纯 Go `github.com/itchyny/gojq` 与 Go 标准库；`cli/tools/skillgen` 与 `ello skills` 100% 仅用 Go 标准库，零新增第三方依赖。
- 严禁依赖 `github.com/LunaY77/ello/server`、Hertz、GORM、SQLite 或任何 LLM SDK，全程支持 macOS / Linux / Windows `CGO_ENABLED=0` 交叉编译。
- **清晰分层结构**：`cli/cmd/ello/` 为唯一产品二进制入口，`cli/tools/skillgen/` 隔离开发期生成器；`cli/internal/api/` 以生成客户端 `client_gen.go` 为主、极少量零值敏感或传输扩展方法统一收敛在单文件 `endpoints.go`；`cli/internal/clictx/` 提供共享运行时、语义错误包装器、声明式校验链、写操作执行器与本地路径沙箱；`cli/internal/commands/` 通过极简 `root.go` 装配 `collab/`、`workbench/`、`automation/` 与 `system/` 四个业务域子包。

---

## 2. 7 项 AX-First 硬契约

为了让任意外部或内置 Agent 在零人类干预下可靠调用 `ello`，所有命令统一遵守以下 7 项契约（由 `cli/internal/output/`、`cli/internal/transport/`、`cli/internal/clictx/` 与 `cli/internal/commands/` 统一强制执行）：

| 编号 | 契约维度 | 运行时行为与工程不变量 |
| :-: | :--- | :--- |
| **1** | **零吞键紧凑 JSON 默认输出** | 除 `ello skills get`（默认输出原始 Markdown 省去 JSON 转义开销，显式传 `--json` 才封装 JSON）外，全部命令默认向 `stdout` 输出单行紧凑确定性 JSON，顶层携带 `"ok":true`，强制保留空数组（`"items":[]`）与零值/假布尔键，绝不因 `omitempty` 吞键；不提供人类向表格美化输出或交互式 `stdin` 确认提示。 |
| **2** | **16 KiB 硬截断与 `--fields` 投影** | 所有输出经 `output.ProjectFields`（支持逗号分隔点路径如 `--fields id,title,owner.name`）与 `output.TruncateToBudget` 统一收敛在 **16 KiB** 以内；超出时按数组条目或 UTF-8 行边界安全截断，并附 `"truncated":true`、`next_cursor` 与 `next_command`，杜绝撑爆模型上下文。 |
| **3** | **全局 7 档语义退出码** | `0` 成功；`1` 非可重试内部/运行异常（`common.internal_error`、`session.run_cancelled`）或托管子命令（`terminal run/wait --wait-exit`、`browser action/batch`）非零失败；`2` 参数错误、`common.validation_error`、`common.method_not_allowed`、`harness.context_overflow`、未知子命令/标志、互斥标志冲突或不可信输入拦截；`3` 鉴权/策略/作用域拒绝（`auth.*`、`common.policy_blocked`、`workspace.path_forbidden`、`connector.auth_error`、`harness.auth_required`、`harness.policy_violation`）；`4` `common.not_found`（资源/路由/技能/参考册不存在）；`5` 冲突（`409` `common.conflict`/`common.revision_conflict`/`common.resource_busy`/`common.idempotency_conflict`/`collab.already_resolved`）或缺少显式安全确认标志（`--yes` / `--force` / `--offer`）；`6` 可重试瞬态/限流/不可用/超时（`429`/`502`/`503`/`504` 与连接拒绝）。 |
| **4** | **扁平 RFC 9457 自愈错误与 `guidance`** | 所有错误统一向 `stderr` 输出单行顶层扁平 RFC 9457 JSON：`{"type":"urn:ello:error:<domain.reason>","title":"...","status":403,"detail":"...","code":"<domain.reason>","origin":"client|system|upstream","retryable":false,"hint":"...","request_id":"...","trace_id":"..."}`（服务端返回 `Retry-After` 时透传 `retry_after_seconds`）；关键成功与失败响应均按调用方真实身份内联 `guidance` 与 `next_actions`。 |
| **5** | **纵深输入防幻觉与路径沙箱** | 请求发往网络或落盘前本地拦截路径穿越 `..`、ASCII 控制字符（`< 0x20` 或 `0x7f`）、资源 ID 夹带 `?`/`#`/`%` 双重编码、UNC / 设备前缀（`\\?\` / `\\.\`）、Windows 盘符相对路径（`C:foo`）、NTFS ADS（`:stream`）、尾点/尾空格、Windows 保留设备名（`CON`/`NUL`/`COM1` 等），并通过 `os.Lstat` + 重解析点检查阻断符号链接与 Windows NTFS Directory Junction。 |
| **6** | **`--dry-run` 预演与 `--idempotency-key`** | 任意写/删命令均支持全局 `--dry-run`（本地完整校验并打印计划请求的 `method`/`path`/`query`/`headers`/`body` 或技能同步计划 `plan_digest`，零网络/零写盘）；写/发消息命令支持 `--idempotency-key` 透传 HTTP `Idempotency-Key` 头，确保重试幂等。 |
| **7** | **同 OS UID 本地信任与 Fail-Closed `ert_*`** | 宿主机独立终端自动发现 `$ELLO_DATA_DIR/run/server.json` 并仅对本机回环/UDS 读取 `0600` 权限的 `api.token`（远端地址强制显式 `--token` / `ELLO_API_TOKEN`）；**只要环境出现任意 Agent Run 标记**（`ELLO_RUN_TOKEN`、`ELLO_SESSION_ID`、`ELLO_BOT_ID`、`ELLO_RUN_ID`、`ELLO_RUN_AUTH_FILE`、`ELLO_ACP_SESSION_ENV_DIR`），立即进入 Fail-Closed 隔离态，客户端强制 `RequireLocal: true` 仅向本机回环/UDS `/v1/*` 发送 `ert_*` 令牌（绝不回退读宿主机 `api.token`，绝不向远端外泄运行令牌），且本地拦截 `token`/`devices`/`events watch`/`bot delete`/`github policy`/`session list\|new\|send\|stream\|stop` 并返回退出码 `3` + `auth.host_token_required`。 |

---

## 3. 离线 OpenAPI 自省、`ello api --jq`、实时流与后台导航

### 3.1 内嵌 `openapi.json.gz`：`ello schema` 与 `ello api --jq`

- **离线生成与零漂移**：`bash server/script/gen_idl.sh` 生成 `docs/openapi.json` 的同时，将其压缩为确定性 gzip 资产 `cli/internal/schemadata/openapi.json.gz`（固定清空 `ModTime` 与设置 `OS = 255`，保证零 `/internal/` 路径且二次生成 0 diff）。
- **`ello schema [query]`**：完全离线运行（断网可用），支持按关键词/标签过滤公开 `/v1/` 路由、按组件名展开强类型 Schema 并自动检测 `$ref` 循环引用（输出 `"$cycle":true` 防止无限递归），未知查询返回退出码 `4`（`common.not_found`）与候选建议。
- **`ello api <METHOD> <PATH>`**：受控调用任意公开 `/v1/*` 接口；严格拒绝 `/internal/*`、外域 URL、路径内夹带 `?` 查询串（须用 `-q k=v`）以及伪造 `Authorization` / `X-Ello-*` 头；内置纯 Go `gojq` 支持 `--jq` 表达式筛选（与 `--fields` 互斥，非法表达式或 `NaN`/`Inf` 返回退出码 `2`）。

### 3.2 `StreamSSE` 实时流与 `ello open` 防抢焦导航

- **统一 `StreamSSE` 引擎（`cli/internal/transport/sse.go`）**：使用 `Timeout: 0` 配合读空闲看门狗消费服务端 SSE 帧，实时输出单行 NDJSON，消灭低效 `sleep` 轮询：
  - `ello events watch`（宿主专用）：订阅 `/v1/events/stream`（不带 `client=gui`，不影响桌面在线计数），支持 `--after`、`--filter`、`--once` 与 `--timeout`，妥善处理 `resync_required`。
  - `ello session stream <sid>` & `ello session send <sid> --stream`（宿主专用）：`send --stream` 严格遵循 **先建连并等待 `:connected` 帧再发 `POST /messages`** 的时序，并在内部缓冲早期帧，保证零丢首帧；断流或失败时在 `stderr` 返回带 `--after <seq>` 续读提示的错误信封。
- **桌面后台导航（`ello open`）**：支持 `file`（保留 Windows 盘符 `C:\path:line`）、`url`（拦截 `javascript:`/`data:` 与非 HTML 本地文件）、`session`、`item`、`diff`、`bot` 与 `terminal`。默认 `focus=false` 后台静默切换不抢窗口焦点；Agent Run 下服务端无条件强制 `focus=false`；无桌面连接时立即返回 `ack_status:"no_gui_connected"`，绝不阻塞或擅自拉起 Electron。

---

## 4. `skills-src` 真源、`skillgen` 与 `ello skills` 能力门控

### 4.1 单一真源与极简存根分发

传统在仓库和服务端双份维护几十 KB 静态参考手册的做法极易漂移，且每次会话提示词白白消耗大量固定上下文。Ello 将所有 CLI 手册收口到唯一手写真源 **`skills-src/**`**：

- `skills-src/stubs/_shared/cli-resolution.md`：共享存根安全块（可执行名解析梯 `ELLO_CLI_COMMAND` → `ELLO_DEV_REPO_ROOT` → `ello`、`ello skills get` 禁 `--json`、单引号与 `--*-file` 禁 heredoc、错误自愈与禁擅自抢焦点）。
- `skills-src/stubs/{ello,ello-help}.md`：通过唯一指令 `<!-- include: _shared/cli-resolution.md -->` 引入共享块，经 `cli/tools/skillgen --write` 生成两份极简存根（~5.4 KB 总计）同步写入 `skills/{ello,ello-help}/SKILL.md` 与 `server/biz/service/session/prompt/bundled/{ello,ello-help}/SKILL.md`。
- `skills-src/guides/{ello.md, ello-help.md, ello/references/*.md}`（主指南 + 排障指南 + 7 篇按需主题参考册）连同历史指纹表 `resources/skills/released-digests.json` 打包进 `cli/internal/skillsdata/bundle.json.gz`（~18 KB），随 `ello` 二进制原子交付。
- 服务端 Bot 宿主提示词 `## Tools` 同步瘦身至 **~330 tokens**，直接引导 Bot 按需执行 `ello skills get ello [--reference <topic>]` 与 `ello schema`，不再读取庞大静态参考册。

### 4.2 300ms 非阻塞能力门控（`ello skills get`）

`ello skills get <topic>` 在渲染 Markdown 前按当前运行态动态裁剪 `<!-- capability: <name> --> ... <!-- /capability -->` 条件块（并移除注释标记与多余空行；若某篇参考册裁剪后为空则自动 fail-closed 隐藏）：

| 能力标记 | 判定来源 | 延迟与回退策略 |
| :--- | :--- | :--- |
| `bot-session` | 本地 `isAgentRunEnv()` 检测 | `0 ms` 纯本地判定 |
| `host-admin` | 本地 `!isHostRestricted()` 检测 | `0 ms` 纯本地判定（Agent Run 下恒为 `false`） |
| `desktop-ui` | 优先读取 `ELLO_DESKTOP_AVAILABLE=1\|0`；否则仅当目标文稿含 `desktop-ui` 标记时，发起**最多 1 次、硬超时 `300 ms`** 的无鉴权 `GET /healthz` 探测读取 `desktop_online`（服务端实时取 `ActiveGUISubscriberCount() > 0`，同步暴露于 `/healthz`、`/v1/health` 与 `/v1/auth/whoami`） | 离线、不可达或超时绝不报错，安全回退为 `false` |

### 4.3 安全安装与只增不减指纹升级（`ello skills install` / `update`）

- 支持 `--agent universal|claude|codex|gemini|ello`、`--local`、`--dir <path>`、`--skill <name>`、`--all`、`--dry-run` 与 `--force`。
- 安装时写入 `.ello-managed-files.json` 记录各托管文件 SHA-256；拒绝含 `..`、控制字符、符号链接或 Windows NTFS Junction 的目标路径。
- `--dry-run` 零写盘并输出确定性 `plan_digest`。
- `update` 仅升级已安装且现有文件 SHA-256 命中 `.ello-managed-files.json` 或 `resources/skills/released-digests.json`（内嵌于 `bundle.json.gz`）的官方存根，**绝不静默安装未装项，亦绝不静默覆盖用户自定义编辑**；仅显式传入 `--force` 时才先将原技能目录原子备份至 `~/.ello/skill-backups/<timestamp>/` 后替换。

---

## 5. 6 条机械防漂移门禁

由 `.github/workflows/go-server.yml`、`bash server/script/check_arch.sh`（驱动 `server/cmd/archcheck` 与 `cli/tools/skillgen --check`）以及 `cli` 单测共同形成 6 道零豁免自动化防线：

| 门禁 | 规则与执行位置 | 拦截目标 |
| :-: | :--- | :--- |
| **1** | `ci-skills-paths`（`archcheck`） | 解析 `.github/workflows/go-server.yml`，断言 `skills/**`、`skills-src/**`、`resources/skills/**` 均存在于 `push` 与 `pull_request` 触发路径中 |
| **2** | `skills-generated-sync` + `skillgen --check`（`check_arch.sh`） | 校验 `skills/{ello,ello-help}/SKILL.md`、`cli/internal/skillsdata/bundle.json.gz`、`server/.../bundled/{ello,ello-help}/SKILL.md`、`resources/skills/released-digests.json` 与 `cli/internal/schemadata/openapi.json.gz`（对照 `docs/openapi.json`）字节级零漂移，且无残留静态 `references/` 目录 |
| **3** | `skills-shared-stub-include`（`archcheck`） | 断言 `skills-src/stubs/*.md` 恰好引用 `<!-- include: _shared/cli-resolution.md -->` 一次，禁止手抄内联共享安全块 |
| **4** | `skills-token-budget`（`archcheck` · `cl100k_base`） | 硬卡 `skills/ello/SKILL.md <= 1,000`、`skills/ello-help/SKILL.md <= 800`、`skills-src/guides/ello.md <= 2,800`、单篇 `references/*.md <= 3,200` tokens |
| **5** | `TestSkillsCommandTreeAndReferenceCrossIntegrity`（`cli` 单测） | 校验 `skills-src/guides/ello.md` 全部 `--reference` 均在 `skillsdata` 存在非空、所有 `ello <subcommand>` 均在 `NewRootCmd()` 真实注册，且全套源文稿零已移除命令/参数残留 |
| **6** | `skills-released-digests`（`archcheck`） | 校验 `resources/skills/released-digests.json` 合法、包含当前两份存根 SHA-256，且对照 `git HEAD` 严格只增不减 |
