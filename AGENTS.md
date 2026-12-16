# Ello 开发约束

> **Agent 速查卡**
> - **适用范围**：全仓 `idl/`、`server/`、`cli/`、`client/`、`integrations/` 与 `docs/` 的所有代码、文档、契约与测试改动。
> - **核心原则**：依赖单向、IDL 驱动零漂移、三二进制物理隔离、术语统一（`ello-server` 控制面 / `ello` 独立 CLI / `ello-node` 执行节点 / `fake-backend` 本地假后端 / 桌面端壳 Desktop）。
> - **必跑门禁**：`make check`、`bash server/script/check_arch.sh`、`make openapi` + 前端 `gen:api` 零漂移；UI 改动补跑 `make storybook-check` 与 `./scripts/run-smoke.sh`。
> - **分支与提交**：在隔离 worktree 开发，Conventional Commits，绝不加 `Co-Authored-By`。
> - **关联文档**：[Go 后端与 CLI 工程规范](server/AGENTS.md)、[研发与测试 SOP](docs/sop/development-and-qa.md)、[文档导航](docs/README.md)、[DESIGN.md](DESIGN.md)。

## 工作流与设计门禁

- 开工前先阅读 [研发与测试 SOP](docs/sop/development-and-qa.md) 与 [文档总览](docs/README.md)；涉及 `idl/`、`server/`、`cli/` 改动时必须同时遵循 [server/AGENTS.md](server/AGENTS.md)。改动公共契约（Protobuf IDL、OpenAPI、事件流、错误码、配置项）或做结构重构前，先与负责人对齐确认并建立 GitHub Issue。
- **前端工程与视觉质量门禁**：涉及 UI 新增或改版的任务，严格遵守 [DESIGN.md](DESIGN.md) 中的语义 Token、交互约束与无障碍标准，为新增或改动组件补齐五态 Storybook 用例（Default / Empty / Loading / Error / Overflow），并经独立只读前端视觉验收完成双主题、中英双语与双视口实测；**核心 UI 或重大新交互必须以 Draft PR 暂停合并，等待人工审阅确认后再合入 `dev`**。
- 发现设计冲突时直接修改源头契约和实现，不在调用方堆兼容分支；代码改变 IDL、包结构或命令时，在同一 PR 内同步更新 `docs/openapi.json`、`client/packages/app/src/lib/api/schema.d.ts`、`cli/internal/api/` 及对应文档。
- 本地草稿目录 `docs/research/`、`docs/.scratch/`、`docs/implementation/` 与 `design/mockups/` 均已写入 `.gitignore`，绝不提交；不使用 `adr/` 目录。

## 架构与模块边界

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
  - Handler 必须经 `server/biz/pack/` 的 `StrictBinder`（`pack.Bind` / `pack.BindPatch`）完成强类型绑定，严禁手写私有 body 结构体或 `map[string]any`；生产 `.go` 文件不超过 500 行，导出符号与关键并发/安全不变量必须具备清晰注释。
  - 模型调用经 `server/pkg/agent/provider` 接入官方一等 Go SDK（`openai-go/v3`、`anthropic-sdk-go/v2`、`google.golang.org/genai`），内置重试与分类；异步任务使用 `gopool.CtxGo`，`ctx context.Context` 永远作为第一参数。
- **前端与桌面端**：
  - 严禁硬编码颜色字面量（统一使用 `src/index.css` 语义 CSS 变量与 `color-mix()`）；禁止 `as any` / `@ts-ignore`；所有新增或修改的界面文案必须支持 `中文 / English` 双语切换。
  - 纯逻辑 TypeScript 单测放在 `.test.ts`（Node 环境），仅 React 组件渲染单测放在 `.test.tsx`（`jsdom`）；Storybook 禁止手动编写重复的 Light/Dark 变体 Story（由 `verify-storybook` 自动覆盖双主题）。
- 注释和文档使用简洁自然的当前态中文，描述真实行为与不变量，不保留无关的临时施工编号。

## 完成条件（分层验证门禁）

- **离线基础门禁**：`make check` 全部通过（`go-check` + `client-check` + `magpie-check`），`bash server/script/check_arch.sh` 零违规，且 `make openapi` 与前端 `gen:api` 零未提交差异。
- **跨端与契约改动**：运行 `make app-go-e2e`（`playwright.go-server.config.ts`）或 `./scripts/run-fullstack-smoke.sh` 验证编译版 Go `ello-server` 与前端的真实联调；涉及模型推理、压缩或长链工具时，经 `./scripts/run-live.sh app-live` 运行真模型验收。
- **UI 与桌面端壳（Desktop）改动**：
  1. 新增或改动组件具备完整五态 Story，`make storybook-check`、`./scripts/run-smoke.sh` 与 `make app-go-e2e`（涉及真实契约时）全部通过；
  2. 完成设计走查以及 `Dark/Light × 中文/English` 四象限与双视口实测截图。

## 安全、分支与 PR 规矩

- 主分支为 `master`（受 GitHub Rulesets 保护）。日常迭代通过集成分支 `dev` 推进：使用 `./scripts/wt.sh create <type>/<issue-id>-<slug> dev` 在独立 worktree 开发，经独立审查与 GitHub Actions CI 全绿后以 `squash merge` 合入 `dev`；阶段完成后由 `dev` 向 `master` 提总 PR，经人工审阅后合入 `master`。不用裸 `git stash`，合入后用 `./scripts/wt.sh clean` 清理。
- commit message 使用 Conventional Commits 前缀（如 `feat: ...`、`fix: ...`、`refactor: ...`、`docs: ...`、`test: ...`、`chore: ...`），不写内部编号或临时路径；**绝不加 `Co-Authored-By` 或任何署名行**。
- 清理临时测试进程必须按记录的 PID 精准终止，严禁使用 `pkill` / `killall`。
