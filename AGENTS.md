# Ello 开发约束

> **Agent 速查卡**
> - **适用范围**：全仓 `idl/`、`server/`、`cli/`、`client/`、`integrations/` 与 `docs/` 的所有代码、文档、契约与测试改动。
> - **核心原则**：无头内核 + CLI 能力对等 + 薄 GUI 投影、依赖单向、IDL 驱动零漂移、三二进制物理隔离、术语统一（`ello-server` 控制面 / `ello` 独立 CLI / `ello-node` 执行节点 / `fake-backend` 本地假后端 / 桌面端壳 Desktop）。
> - **必跑门禁**：`make check`、`bash server/script/check_arch.sh`、`make openapi` + 前端 `gen:api` 零漂移；UI 改动补跑 `make storybook-check` 与 `./scripts/run-smoke.sh`。
> - **分支与提交**：在隔离 worktree 开发，Conventional Commits，绝不加 `Co-Authored-By`。
> - **关联文档**：[Go 后端与 CLI 工程规范](server/AGENTS.md)、[研发与测试 SOP](docs/sop/development-and-qa.md)、[文档导航](docs/README.md)、[DESIGN.md](DESIGN.md)。

## 工作流与设计门禁

- 开工前先阅读 [研发与测试 SOP](docs/sop/development-and-qa.md) 与 [文档总览](docs/README.md)；涉及 `idl/`、`server/`、`cli/` 改动时必须同时遵循 [server/AGENTS.md](server/AGENTS.md)。改动公共契约（Protobuf IDL、OpenAPI、事件流、错误码、配置项）或做结构重构前，先与负责人对齐确认并建立 GitHub Issue。
- **前端工程与视觉质量门禁**：涉及 UI 新增或改版的任务，严格遵守 [DESIGN.md](DESIGN.md) 中的语义 Token、交互约束与无障碍标准，为新增或改动组件补齐五态 Storybook 用例（Default / Empty / Loading / Error / Overflow），并经独立只读前端视觉验收完成双主题、中英双语与双视口实测；**核心 UI 或重大新交互必须以 Draft PR 暂停合并，等待人工审阅确认后再合入 `dev`**。
- 发现设计冲突时直接修改源头契约和实现，不在调用方堆兼容分支；代码改变 IDL、包结构或命令时，在同一 PR 内同步更新 `docs/openapi.json`、`client/packages/app/src/lib/api/schema.d.ts`、`cli/internal/api/` 及对应文档。
- 本地草稿目录 `docs/research/`、`docs/.scratch/`、`docs/implementation/` 与 `design/mockups/` 均已写入 `.gitignore`，绝不提交；不使用 `adr/` 目录。

## 架构与模块边界

- **长期架构北极星（无头内核 + CLI 能力对等 + 薄 GUI 投影）**：
  - `ello-server` 是唯一有状态内核，`ello` CLI（零重依赖、默认 `--json`、非 TTY 洁净输出，供人类与外部 Agent 直接调用）与 Electron / Android GUI 作为平等的一等投影共享 `idl/` 与全局 SSE。
  - 所有新能力严格按 `IDL -> ello-server -> ello CLI (--json) -> GUI` 顺序交付，不制造 GUI 专属孤岛；能力权限统一收口在 Token Scope 之下；前端（React / Zustand）保持薄投影，严禁承载业务状态机、重试与多步编排。
- **依赖严格单向流动**：前端（`@ello/app` + `@ello/desktop-electron`）→ HTTP/SSE/WS → 控制面（`server/biz/app` → `biz/router` → `biz/handler` → `biz/service` → `biz/dal`）→ `server/pkg/`（含领域无关工具箱 `server/pkg/agent/`）。
- **三二进制物理隔离**：
  - `cli/`（二进制 `ello`）独立维护 `cli/go.mod`，严禁依赖 `github.com/LunaY77/ello/server`、Hertz、GORM、SQLite 或任何模型 SDK；
  - `server/cmd/ello-node/`（二进制 `ello-node`）无状态运行，严禁 import `server/biz/dal/**`、GORM、SQLite 或 Hertz；
  - `server/pkg/agent/` 保持领域无关，严禁 import `server/biz/**`。
- **IDL 驱动零漂移**：顶层 `idl/public/*.proto` 是公开控制面的唯一契约定义，通过 `bash server/script/gen_idl.sh` 统一生成 Go 路由与 DTO、规范 `docs/openapi.json`（零 `/internal/` 路径）和 `cli/internal/api/`；`idl/internal/*.proto` 仅生成本机 Internal Agent Bridge 路由与内部 CLI 客户端。

## 编码与双语规范

- **Go 后端与 CLI**：
  - 全平台统一使用 CloudWeGo Hertz + `standard.NewTransporter`，禁止在 Windows 引入 `netpoll`；SSE 统一使用 `pkg/protocol/sse` 并自带 15 秒 `: ping\n\n` 心跳与 `/cancel` 路由；WS 统一使用 `adaptor.HertzHandler` + `gorilla/websocket`。
  - 数据库使用 GORM + `gorm/gen` + `ncruces/go-sqlite3/gormlite`（`CGO_ENABLED=0`）显式分离 `WriterDB(1)` 与 `ReaderDB(4)`，通过 `goose` 管理 `server/biz/dal/migrations/`，并在 `WriteTx` 内原子落盘 `change_events` 配合 `DBPair.SetOnCommittedChange` 有序广播；禁止使用 `gorm.io/plugin/dbresolver`。
  - Handler 必须经 `server/biz/pack/` 的 `StrictBinder`（`pack.Bind` / `pack.BindPatch`）完成强类型绑定，严禁手写私有 body 结构体或 `map[string]any`；`biz/service/` 放开动态 JSON 载荷的合法 `map[string]any` 使用，由代码审查把关，避免将结构化领域配置退化为无类型 map。
  - **Go 品质要求**：
    1. **优先成熟开源库**：TOML、Cron、POSIX Shell AST、`.gitignore`、Unified Diff 等通用解析/匹配/调度能力优先采用成熟 Go 开源库，不重复造轮子；
    2. **共享底座不复制**：跨包通用工具统一收拢至 `server/pkg/`，严禁跨包复制粘贴；
    3. **子域组织与充实注释**：取消单文件 500 行硬上限与 `funlen`/`gocognit` 机械拦截，**800–1,000 行仅作为软建议**，按逻辑内聚与业务子域自然分文件（保留 `cmd/ello-server/main.go` ≤120 行硬上限）；每个业务包需具备清晰的包头注释（大型多入口包可用 `doc.go`），导出符号、核心内部函数与关键并发/安全/协议不变量必须注释准确，严禁机械拆分零注释 `*_helpers.go`；
    4. **三层 Live Test 标准**：见下方完成条件，涉及 HTTP/SSE/WS/Harness/Runtime 的改动严禁仅靠 Mock 单测放行。
  - 模型调用经 `server/pkg/agent/provider` 接入官方一等 Go SDK（`openai-go/v3`、`anthropic-sdk-go/v2`、`google.golang.org/genai`），内置重试与分类；异步任务使用 `gopool.CtxGo`，`ctx context.Context` 永远作为第一参数。
- **前端与桌面端**：
  - 严禁硬编码颜色字面量（统一使用 `src/index.css` 语义 CSS 变量与 `color-mix()`）；禁止 `as any` / `@ts-ignore`；所有新增或修改的界面文案必须支持 `中文 / English` 双语切换。
  - 纯逻辑 TypeScript 单测放在 `.test.ts`（Node 环境），仅 React 组件渲染单测放在 `.test.tsx`（`jsdom`）；Storybook 禁止手动编写重复的 Light/Dark 变体 Story（由 `verify-storybook` 自动覆盖双主题）。
- 注释和文档使用简洁自然的当前态中文，描述真实行为与不变量，不保留无关的临时施工编号。

## 完成条件（分层验证门禁与三层 Live Test 标准）

- **离线基础门禁**：`make check` 全部通过（`go-check` + `client-check` + `magpie-check`），`bash server/script/check_arch.sh` 零违规（双模块 `golangci-lint` 已关闭 `funlen`/`gocognit`，保留纠错、格式与依赖边界规则），且 `make openapi` 与前端 `gen:api` 零未提交差异。
- **三层 Live Test 标准**（所有真实进程测试均在隔离 `ELLO_HOME` 下执行，绝不写入宿主机 `~/.claude`/`~/.codex`，并在 PR 中记录真实响应证据与精准 PID 清场结果）：
  - **`L1` 无模型双二进制回归**：编译真实 `ello-server` 与 `ello` CLI，执行零 Mock 的真实 HTTP/SSE/CLI 回归（本地与双平台 CI 常规运行）。
  - **`L2` 真模型本地按需实测**：通过 `ELLO_LIVE_LLM=1`（或 `./scripts/run-live.sh app-live`）只读复用宿主机凭证运行真模型链路，Harness / Agent / Runtime / Prompt 改动必跑。
  - **`L3` 打包态 Electron 40 联调与终验**：编译版 `ello-server` 配合打包态 Electron 40 桌面端（`./scripts/run-electron-smoke.sh`、`make app-go-e2e` 或 `./scripts/run-fullstack-smoke.sh`）验证真实前后端联调，前端 / 桌面端 / 跨端改动必跑。
- **UI 与桌面端壳（Desktop）改动**：
  1. 新增或改动组件具备完整五态 Story，`make storybook-check`、`./scripts/run-smoke.sh` 与 `L3` 真实联调（涉及真实契约时）全部通过；
  2. 完成设计走查以及 `Dark/Light × 中文/English` 四象限与双视口实测截图。

## 安全、分支与 PR 规矩

- 主分支为 `master`（受 GitHub Rulesets 保护）。日常迭代通过集成分支 `dev` 推进：使用 `./scripts/wt.sh create <type>/<issue-id>-<slug> dev` 在独立 worktree 开发，经独立审查与 GitHub Actions CI 全绿后以 `squash merge` 合入 `dev`；阶段完成后由 `dev` 向 `master` 提总 PR，经人工审阅后合入 `master`。不用裸 `git stash`，合入后用 `./scripts/wt.sh clean` 清理。
- commit message 使用 Conventional Commits 前缀（如 `feat: ...`、`fix: ...`、`refactor: ...`、`docs: ...`、`test: ...`、`chore: ...`），不写内部编号或临时路径；**绝不加 `Co-Authored-By` 或任何署名行**。
- 清理临时测试进程必须按记录的 PID 精准终止，严禁使用 `pkill` / `killall`。
