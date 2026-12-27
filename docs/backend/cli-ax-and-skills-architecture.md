# AX-First CLI（`ello`）与技能单源派生架构

本篇说明为什么将 `cli/` 设计为独立零 `server/` 依赖的轻量 Go 模块、**4 域 25 个一级入口 110 条可执行叶命令**的分层命令树、面向 Agent 调用体验（AX-First）的 7 项硬机制、离线 OpenAPI 自省与 300ms 能力门控，以及从 `skills-src/**` 经 `cli/tools/skillgen` 生成四路资产并由 `released-digests.json` 防漂移的完整流水线。核心源码位于 `cli/`、`skills-src/`、`skills/`、`resources/skills/`、`server/biz/service/session/prompt/` 与 `server/cmd/archcheck/`。关联阅读：[独立 Go CLI 开发规范](../../cli/AGENTS.md) · [控制面架构](control-plane.md) · [工程规范与门禁](../architecture/engineering.md) · [运行时回调、MCP 与五级 Skills](../kernel/runtime-and-extensions.md)。

---

## 1. 为什么保持独立零 `server/` 依赖的 `cli/` 模块

在支持 Claude Code、Codex、Antigravity 与 Native 四大引擎并发协作的架构中，运行中的 Agent 会在单次任务内高频执行十余次 `ello items`、`ello mail`、`ello delegate`、`ello worktree` 或 `ello schema` 子进程调用。如果让 `ello` CLI 与 `ello-server` 共用同一个 `go.mod` 或通过子命令与守护进程合体成一个巨型二进制：
1. **冷启动与包体积劣化**：链接 Hertz、GORM、WASM SQLite、OpenTelemetry 与三大厂商 LLM SDK 会使二进制膨胀至数十 MB，每次包初始化（`init()`）拖慢子进程冷启动；
2. **分层破窗风险**：一旦 CLI 能导入 `server/biz/dal`，很容易混入绕过 `/v1/` RBAC 与 Outbox 事件广播的直连 SQLite 后门。

因此 `cli/go.mod`（模块 `github.com/LunaY77/ello/cli`，`CGO_ENABLED=0`）由 `archcheck` 的 `cli-module-isolation` 规则硬性锁死**仅保留 2 个第三方直接依赖**——`github.com/spf13/cobra v1.10.2` 与纯 Go `github.com/itchyny/gojq v0.12.19`，其余全部使用 Go 标准库（含 HTTP/UDS 传输、WHATWG SSE 流消费器与 `.gz` 轮转日志解压），编译产物仅 `~6–10 MB`、**冷启动稳定在 `10–25ms`**，且严格遵循不对称双面投影定位：视觉分屏审阅与交互式审批归 Electron GUI，CLI 保持 100% 确定性 JSON、无阻塞与错误可自愈。

---

## 2. 4 域 25 个一级入口 110 条叶命令分层全表

`cli/internal/commands/` 经极简 `root.go`（挂载 `--base-url`、`--token` 隐蔽懒加载、`--data-dir`、`--fields`、`--dry-run` 全局标志）装配 4 个业务域子包，精确暴露 **25 个一级入口（17 个命令组 + 8 个直接可执行命令）** 与 **110 条可执行叶命令**（不含 `serve`、`db migrate` 或交互式 `terminal attach`）：

| 领域子包 | 一级入口（共 25 个） | 可执行叶命令完整清单（共 110 条） | 叶命令数 |
| :--- | :--- | :--- | :-: |
| **`collab` (8)** | `approvals` | `list`, `show <approval_id>`, `cancel <approval_id>` | 3 |
| | `ask` *(直接命令)* | `ask`（发起结构化决策提问，支持 `--wait` 释槽等待与 `--cancel-on-timeout`） | 1 |
| | `bot` | `list`, `create`, `delete <id_or_name>`, `soul show`, `soul propose-edit`, `soul cancel <inbox_item_id>` | 6 |
| | `delegate` | `start`, `followup <delegation_id>`, `status [delegation_id]`, `wait <delegation_id>`, `done <delegation_id>`, `cancel <delegation_id>` | 6 |
| | `items` | `list`, `show <item_id>`, `create`, `update <item_id>`, `done <item_id>`, `comment <item_id>`, `progress <item_id>`, `attachment get <item_id_or_url> [attachment_id]`, `artifacts list <item_id>`, `artifacts register <item_id>`, `artifacts info <item_id>`, `share <item_id>`, `unshare <item_id>`, `delete <item_id>` | 14 |
| | `mail` | `send`, `ask`, `inbox`, `reply [msg_id]` | 4 |
| | `session` | `show [session_id]`, `list`, `new`, `send <session_id>`, `stream <session_id>`, `stop <session_id>`, `delegations [session_id]` | 7 |
| | `wait` | `create`, `list`, `cancel <wait_id>` | 3 |
| **`workbench` (5)** | `browser` | `profiles`, `tabs`, `open [url]`, `snapshot`, `screenshot`, `action`, `batch`, `close`, `handoff-resume` | 9 |
| | `memory` | `list`, `search [query]`, `read [topic]`, `write [topic]`, `delete [topic]` | 5 |
| | `open` | `file <path>[:line]`, `url <url\|local.html>`, `session <session_id>`, `item <item_id>`, `diff [path]`, `bot <name\|id>`, `terminal <terminal_id>` | 7 |
| | `terminal` | `run`, `read <terminal_id>`, `wait <terminal_id>`, `kill <terminal_id>`, `list`, `cleanup`, `stage` | 7 |
| | `worktree` | `ps`, `show <worktree_id>`, `list`, `create`, `release <worktree_id>`, `handover <worktree_id>` | 6 |
| **`automation` (3)** | `automation` | `list`, `show <automation_id>`, `create`, `update <automation_id>`, `enable <automation_id>`, `disable <automation_id>`, `run <automation_id>`, `runs <automation_id>`, `run-show <automation_id> <run_id>`, `constraints`, `delete <automation_id>`, `watch-pr <subject>`, `unwatch <wait_id>` | 13 |
| | `events` | `watch` *(宿主专属，NDJSON 实时消费 Global SSE)* | 1 |
| | `github` | `status`, `pr-view <ref>`, `audit`, `policy show`, `policy set` | 5 |
| **`system` (9)** | `api` *(直接命令)* | `api <METHOD> <PATH>`（受控通用 `/v1/` 调用，内置 `--jq` 过滤） | 1 |
| | `devices` | `list`, `revoke <device_id>` *(宿主专属)* | 2 |
| | `doctor` *(直接命令)* | `doctor [--ping]`（检查数据目录、`run/server.json`、凭据边界、`log_health` 与连通性） | 1 |
| | `logs` *(直接命令)* | `logs` *(宿主专属，离线直读本地 `ello-server.jsonl` / `ello-error.jsonl` 及 `.gz` 归档)* | 1 |
| | `schema` *(直接命令)* | `schema [query]`（纯离线检索内嵌 `openapi.json.gz` 路由与组件 Schema） | 1 |
| | `skills` | `list`, `get <topic>`, `install`, `update` | 4 |
| | `token` *(直接命令)* | `token` *(宿主专属，输出本机 `api.token` 摘要状态)* | 1 |
| | `version` *(直接命令)* | `version` | 1 |
| | `whoami` *(直接命令)* | `whoami` | 1 |
| **合计** | **25 个一级入口** | **`collab` 44 + `workbench` 34 + `automation` 19 + `system` 13** | **110** |

---

## 3. 7 项 AX-First 硬机制

1. **紧凑确定性 JSON `stdout` + 14 字段扁平 RFC 9457 `stderr`**：
   - 除 `ello skills get` 默认直出 Markdown（传 `--json` 才包 JSON）外，全部命令向 `stdout` 输出单行紧凑 JSON（带 `"ok":true`，完整保留空切片 `[]` 与 `false`/`0` 零值键，无 ANSI 颜色与交互式 `stdin` 提问）；
   - 错误统一向 `stderr` 输出扁平 RFC 9457 `ProblemDetail`（附加按当前角色定制的 `guidance` 与 `next_actions` 自愈命令建议）；拼错的未知子命令由 `enforceStrictSubcommandGroups` 硬拦截返回退出码 `2`。
2. **7 档语义退出码（`0..6`，定义于 `cli/internal/output/output.go`）**：
   - `0` (`ExitOK`)：执行成功或 `--dry-run` 预演通过；
   - `1` (`ExitRuntime`)：不可重试内部错误（`500`）、`session.run_cancelled`、`ello doctor` 检出故障、或 `terminal run|wait --wait-exit` 托管命令非零退出（忠实透传失败而不吞码）；
   - `2` (`ExitValidation`)：参数/标志校验错误、HTTP `400/405/413/415/422`、`--fields`/`--jq` 语法错误、不可信路径语法拦截、`harness.context_overflow`；
   - `3` (`ExitAuth`)：鉴权缺失或失效（`401`）、角色/Scope/策略拦截（`403`）、Agent Run 误调宿主专属命令（本地预检直返 `auth.host_token_required`）；
   - `4` (`ExitNotFound`)：远端资源、路由、本地文件或离线 Schema/Skill 参考册不存在（`404`）；
   - `5` (`ExitConflict`)：乐观锁 `revision` 冲突、资源忙、状态冲突、幂等键载荷冲突（`409`），或缺少危险操作显式确认参数（`--yes` / `--force` / `--offer`）；
   - `6` (`ExitRetryable`)：非 409 可重试瞬态故障——`429` 限流、`502/503/504` 上游或宿主不可用、守护进程未就绪、超时及 `session.stop_unknown`。
3. **`16 KiB` 边界安全分页与截断（`output.MaxOutputBytes = 16 * 1024`）**：
   - 单次 `stdout` 响应严格封顶 `16 KiB`；超出预算时在数组元素边界或完整 UTF-8 字符行边界安全裁剪，并自动注入 `"truncated":true`、`next_cursor` 与可直接复制续读的 `next_command`。
4. **`--fields` 全局字段投影**：
   - 支持逗号分隔嵌套点路径（如 `--fields id,status,owner.name`，自动剥离外层列表容器前缀）；在 `ello api` 上与 `--jq` 显式互斥，在 `ello skills get` 上需配合 `--json` 启用。
5. **`--dry-run` 零网络演练**：
   - 本地跑完路径沙箱、枚举与互斥参数校验后，零网络发送、零磁盘改动，直接输出将要发出的 `{method, path, query, headers, body}` 请求计划（或 `ello skills install|update` 的 `plan_digest`）。
6. **`--idempotency-key` 幂等写保护**：
   - 全量核心写命令（`api`、`session new|send`、`mail send|ask|reply`、`delegate`、`items`、`wait create`、`terminal run`、`worktree create`、`automation` 等）支持 `--idempotency-key` 映射为 HTTP `Idempotency-Key` 头（若与 `ello api -H Idempotency-Key:...` 同时传入则本地报退出码 `2` 防歧义）。
7. **离线 `openapi.json.gz` 自省 + `300ms` `/healthz` 能力门控 + Fail-Closed 凭据隔离**：
   - `ello schema [query] [--tag <tag>] [--limit 50] [--cursor <offset>]` 纯离线解析内嵌 `openapi.json.gz`（自动识别 `$ref` 环并标记 `"$cycle":true`）；`ello api <METHOD> <PATH> [-q k=v] [-H k:v] [-d '{...}'|--input-file <p>] [--jq '<expr>']` 封禁 `/internal/*`、外域 URL 与伪造 `Authorization`/`X-Ello-*` 头；
   - **Fail-Closed Agent Run 隔离**：只要进程环境存在任一运行态标记（`ELLO_RUN_TOKEN`、`ELLO_SESSION_ID`、`ELLO_BOT_ID`、`ELLO_RUN_ID`、`ELLO_RUN_AUTH_FILE`、`ELLO_ACP_SESSION_ENV_DIR`），客户端立即锁定 `RequireLocal: true`（仅允许访问本机回环或 UDS），**严禁回退读取宿主机 `~/.ello/api.token`**，并对 `logs`、`token`、`devices`、`events watch`、`bot delete`、`github policy`、`session list|new|send|stream|stop` 本地直接拦截返回退出码 `3`（`auth.host_token_required`）；
   - **`300ms` 能力门控（`ello skills get`）**：渲染手册前按当前环境动态裁剪 `<!-- capability: bot-session | host-admin | desktop-ui -->` 条件段落；其中 `bot-session` 与 `host-admin` 为 `0ms` 纯本地环境变量判定，仅当目标文档包含 `desktop-ui` 标记且未显式设置 `ELLO_DESKTOP_AVAILABLE` 时，才发起**至多 1 次、硬超时 `300ms`** 的免鉴权 `GET /healthz` 读取 `desktop_online`（探针超时或离线静默视为 `false`，绝不报错阻塞）。

---

## 4. `skills-src` → `skillgen` 四路派生流水线与单调防漂移门禁

为了避免在仓库根目录、服务端内嵌资源与 CLI 手册中多处手写重复文档导致命令签名失步，同时把每轮常驻系统提示词压到极致（服务端 `## Tools` 引导仅约 `330 tokens`），全仓所有官方技能文稿统一从唯一手写目录 **`skills-src/**`** 编译派生：

```mermaid
flowchart LR
    subgraph HandWritten["唯一手写源 (skills-src/)"]
        Shared["stubs/_shared/cli-resolution.md (共享安全解析段落)"]
        StubSrc["stubs/{ello,ello-help}.md (include 共享块)"]
        Guides["guides/{ello,ello-help}.md + guides/ello/references/*.md (7 篇专题手册)"]
    end

    Gen["cli/tools/skillgen (--write / --check)"]

    subgraph Derived["4 类受控派生资产 (严禁手改)"]
        D1["1. 仓根极简存根 · skills/{ello,ello-help}/SKILL.md (~5.4 KB 总计)"]
        D2["2. 服务端内嵌存根 · server/biz/service/session/prompt/bundled/{ello,ello-help}/SKILL.md"]
        D3["3. CLI 离线压缩包 · cli/internal/skillsdata/bundle.json.gz (全量指南 + 7 参考册 + 指纹)"]
        D4["4. 单调发布指纹表 · resources/skills/released-digests.json (只增不减 SHA-256)"]
    end

    Shared --> StubSrc --> Gen
    Guides --> Gen
    Gen --> D1 & D2 & D3 & D4
```

### `released-digests.json` 单调防误覆盖升级与 6 道机械门禁

- **保护用户手工定制（`ello skills install | update`）**：`install` 在目标目录写入 `.ello-managed-files.json` 记录托管哈希；后续执行 `ello skills update` 时，仅当磁盘现有 `SKILL.md` 的 SHA-256 命中 `.ello-managed-files.json` 或内嵌的官方历史发布哈希表 `resources/skills/released-digests.json` 时才自动静默升级。若用户曾手工修改过本地存根，摘要不匹配会直接拒绝静默覆盖（仅显式传 `--force` 时才先原子备份至 `<data-dir>/skill-backups/<timestamp>/` 后更新）。
- **6 道零豁免防漂移门禁**：
  1. `ci-skills-paths`（`archcheck`）：锁定 `.github/workflows/go-server.yml` 监听 `skills/**`、`skills-src/**`、`resources/skills/**`；
  2. `skills-generated-sync` + `skillgen --check`：逐字节比对上述 4 类技能派生物及 `cli/internal/schemadata/openapi.json.gz`（对照 `docs/openapi.json`，固定 `ModTime=0`、`OS=255`）零差异；
  3. `skills-shared-stub-include`（`archcheck`）：强制两份存根源精确引用一次 `_shared/cli-resolution.md`；
  4. `skills-token-budget`（`archcheck`）：`cl100k_base` 硬卡 `ello` 存根 `<= 1,000`、`ello-help` 存根 `<= 800`、`ello` 主指南 `<= 2,800`、单篇专题参考册 `<= 3,200` tokens；
  5. `skills-released-digests`（`archcheck`）：校验 `released-digests.json` 包含当前存根 SHA-256，且相对 Git `HEAD` / 目标基线分支**单调只增不减**；
  6. `TestSkillsCommandTreeAndReferenceCrossIntegrity`（`cli` 单测）：交叉核验指南中出现的每一条 `ello <subcommand>` 与 `--reference <name>` 均在 `NewRootCmd()` 与 `bundle.json.gz` 中真实存在。

---

## 5. 关键工程取舍

1. **极简磁盘存根（`<= 1,000` tokens）+ 按需调用二进制内嵌 `ello skills get`（含 300ms 能力裁剪），对比在磁盘平铺几十 KB 静态 Markdown 参考目录**：
   - **备选路线**：把所有子命令详细用法直接写进 `~/.ello/skills/ello/SKILL.md` 或附带一堆静态 `.md` 文件让模型每次用文件读取工具去翻。
   - **当前取舍**：大体积 `SKILL.md` 一旦被加载就会吃掉上万上下文，且静态磁盘文件无法感知当前处于宿主机终端还是受限 Agent Run、也无法感知 Electron 桌面端是否在线（从而把当前根本不可用的宿主命令或 GUI 跳转动作一并喂给模型诱发 `403` 碰壁）。将完整手册内嵌进 `ello` 二进制并在 `ello skills get` 读取瞬间裁剪掉当前环境不可用的条件块，既把初始存根压到千 Token 以内，又让 Agent 看到的每一条命令在当前上下文都 100% 可执行。
2. **默认纯单行 JSON + 扁平 RFC 9457 `stderr` + 7 档语义退出码，对比默认人类美化表格加 `--json` 可选开关**：
   - **备选路线**：模仿传统运维 CLI 默认输出对齐表格和彩色文字，要求调用方显式加 `--json` 才切机器格式。
   - **当前取舍**：大模型在拼写 Shell 命令时极易漏传 `--json`，一旦收到带折行截断的 ASCII 表格或交互式 `[y/N]` 提问就会解析出错甚至挂死子进程管道。默认全量紧凑 JSON 配合 `16 KiB` 自动边界分页，使 `ello` 成为天然零解析歧义的 Agent 原生系统接口。
