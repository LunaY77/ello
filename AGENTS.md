# Ello 全仓开发约束

本文件定义 Ello 全仓（`idl/`、`server/`、`cli/`、`client/`、`skills/ello/`、`integrations/` 与 `docs/`）的架构边界、编码准则与提交验证门禁。
- **专项规范**：[Go 后端工程规范](server/AGENTS.md) · [独立 Go CLI 规范](cli/AGENTS.md) · [Client 开发规范](client/AGENTS.md) · [桌面端设计规范 `DESIGN.md`](DESIGN.md)
- **文档与流程**：[全仓 33 篇文档总导航](docs/README.md) · [研发流程与三层真机验证 SOP](docs/sop/development-and-qa.md)

---

## 1. 工作流与契约先行纪律

- 开工前先查阅 [全仓文档总导航](docs/README.md) 中对应的 `docs/product/01..13` 纵向业务规范与横向基础设施文档；涉及 `idl/`、`server/`、`cli/` 改动须遵守 [server/AGENTS.md](server/AGENTS.md)，涉及 `client/` 改动须遵守 [client/AGENTS.md](client/AGENTS.md) 与 [DESIGN.md](DESIGN.md)。
- 发现设计冲突时直接修正源头契约与实现，不在调用方堆叠兼容分支；修改 Protobuf IDL、包结构或 CLI 命令时，必须在同一 PR 内同步更新 `docs/openapi.json`、`client/packages/app/src/lib/api/schema.d.ts`、`cli/internal/api/`、双份 `skills/ello`（仓库 `skills/ello/` 与内置 `server/biz/service/session/prompt/bundled/ello/`）及对应 `docs/` 文档。Playwright E2E 统一对接真实编译版 Go `ello-server` + 本地 `MockOpenAIServer`；`client/packages/app/src/testing/fake-backend.ts` 仅用于 Vitest 单测与静态 Storybook 夹具。
- 本地草稿目录 `docs/research/`、`docs/.scratch/`、`docs/implementation/` 与 `design/mockups/` 均已列入 `.gitignore`，严禁提交入库，也严禁通过自动化脚本触碰或删除未入库的本地调研文件；仓库不使用 `adr/` 目录。

---

## 2. 架构北极星与模块物理边界

- **长期架构北极星（无头内核 + 不对称双面投影：AX-First CLI + 薄 GUI 投影）**：
  - `ello-server` 是唯一有状态控制面内核（全端统一默认数据目录 `~/.ello`、默认端口 `18421` 与 `~/.ello/run/server.json` 服务发现），对外提供**不对称双面投影**：
    - **独立 `ello` CLI（100% AX-First，面向 Agent 与无 GUI 自动化）**：零服务端依赖、默认紧凑单行确定性 JSON、16 KiB 硬截断与 `--fields` 投影、6 档语义退出码、RFC 7807 `stderr` 错误信封、不可信输入防线 + `--dry-run` + `--idempotency-key`、统一 `/v1/` Fail-Closed 凭据边界（绝不回退读宿主机 `api.token`），**不提供人类向 `--text` 美化表格或交互式 TTY 附着**；
    - **Electron / Android GUI（薄投影，面向人类观察、审阅与拍板）**：复用 `idl/` 契约与 Global SSE，承接可视化分屏、Diff 批注、内联审批与交互式终端/浏览器，React / Zustand 严禁内置业务状态机、后台重试循环或跨步编排。
  - 所有新能力严格按 **`IDL -> ello-server -> ello CLI -> GUI`** 顺序交付，不制造 GUI 专属孤岛；能力权限统一通过 Token Scope（`local_admin` / `ui_client` / `agent_run`）在 `/v1/` 管控，具体 CLI 约束见 [cli/AGENTS.md](cli/AGENTS.md)。
- **依赖严格单向流动**：前端（`@ello/app` + `@ello/desktop-electron`）→ HTTP/SSE/WS → 控制面（`server/biz/app` → `biz/router` → `biz/handler` → `biz/service` → `biz/dal`）→ `server/pkg/`（含领域无关工具箱 `server/pkg/agent/`）。
- **三二进制物理隔离**：
  - `cli/`（独立二进制 `ello`）独立维护 `cli/go.mod`，严禁依赖 `github.com/LunaY77/ello/server`、Hertz、GORM、SQLite 或任何模型 SDK；
  - `server/cmd/ello-node/`（二进制 `ello-node`）无状态运行，严禁 import `server/biz/dal/**`、GORM、SQLite 或 Hertz；
  - `server/pkg/agent/` 保持领域无关，严禁 import `server/biz/**`。
- **IDL 驱动零漂移**：顶层 `idl/public/*.proto`（11 份公开业务域契约）是公开控制面的唯一契约定义，经 `make openapi`（`bash server/script/gen_idl.sh`）统一生成 Go DI 路由与 DTO、`docs/openapi.json`（164 条路径 / 214 个操作 / 0 条 `/internal/` 路径）和 `cli/internal/api/`；`idl/internal/*.proto`（4 份内部契约）仅生成本机 Internal Agent Bridge（68 条内部路由）与 CLI 内部客户端。

---

## 3. 编码与测试卫生规范

- **Go 后端与 CLI**：
  - 全平台统一使用 CloudWeGo Hertz + `standard.NewTransporter`（严禁在 Windows 引入 `netpoll`）；SSE 统一使用 `pkg/protocol/sse` 并启用 15 秒 `: ping\n\n` 心跳与 `/cancel` 路由；WebSocket 统一使用 `adaptor.HertzHandler` + `gorilla/websocket`。
  - 数据库使用 GORM + `gorm/gen` + `ncruces/go-sqlite3/gormlite`（`CGO_ENABLED=0`）显式分离 `WriterDB(1, _txlock=immediate)` 与 `ReaderDB(4, query_only=1)`，通过 `goose` 管理 44 张控制表迁移，并在 `WriteTx` 内原子落盘 `change_events` 配合 `DBPair.SetOnCommittedChange` 有序广播；禁止使用 `gorm.io/plugin/dbresolver`。
  - `biz/handler/**` 必须经 `server/biz/pack/` 的 `StrictBinder`（`pack.Bind` / `pack.BindPatch`）完成强类型绑定，严禁手写私有请求结构体或 `map[string]any`；`biz/service/**` 允许在动态 JSON 载荷场景下合法使用 `map[string]any`，核心领域配置保持强类型 struct。
  - **四项 Go 工程品质要求**：
    1. **优先成熟开源库**：TOML、Cron、POSIX Shell AST、`.gitignore`、Unified Diff 等通用能力优先选用成熟 Go 开源库，不重复造轮子；
    2. **共享基础库不复制**：跨包通用工具集中放入 `server/pkg/`，严禁跨包复制粘贴；
    3. **子包内聚与充实注释**：无单文件 500 行硬上限，无 `funlen`/`gocognit` 机械拦截，**800–1,000 行仅作为软参考**（仅保留 `cmd/ello-server/main.go` ≤ 120 行硬上限），按业务子域自然组织 3–5 个高内聚文件；每个业务包须具备清晰包头注释（大型多入口包用 `doc.go`），导出符号、核心内部函数与并发/安全/协议不变量必须注释准确，严禁机械拆出零注释 `*_helpers.go`；
    4. **测试卫生**：表驱动 + `go test -race` + Go 1.25 `testing/synctest`（零固定 `time.Sleep`）+ 动态端口 `127.0.0.1:0`。
- **前端与桌面端（`client/`）**：
  - 核心目录布局涵盖 `components/layouts/chrome/`（推开式侧栏、顶栏、设置目录）、`components/provider-quota/`（左下角多供应商额度）与 `features/` 下 **14 个业务领域包**（`approvals/`、`bots/`、`code-review/`、`connection/`、`connectors/`、`home/`、`mission-control/`、`notifications/`、`session/`、`sessions/`、`settings/`、`usage/`、`workflows/`、`workspace-panel/`；主要组件子目录包括 `approvals/components/{decision,deck}/`、`session/components/{transcript,composer,delegation}/`、`sessions/components/overview/` 与 `workspace-panel/components/workbench/`）。
  - 遵循 [DESIGN.md](DESIGN.md) 6 条硬性视觉约束并通过 4 项无目录豁免静态 UI 守卫（`no-color-literals`、`no-sluggish-motion`、`no-raw-radius-or-fontsize`、`no-hardcoded-chinese`）、`contrast.test.ts`（88 组明暗对比度 + 12 色相 OKLCH 底板）及 `BotAvatarConsistency.test.tsx`。
  - 服务端实体一律存每主机独立 `QueryClient`，纯客户端状态归 `src/store/` 下 **7 个扁平 Zustand Store**（`connection`、`stream-buffer`、`composer-drafts`、`prefs`、`overlays`、`workbench` + `workbench-layout`、`nav-history`）；所有用户可见文案支持 `中文 / English` 双语。
  - 纯逻辑 TypeScript 单测使用 `.test.ts`（Node 环境），仅 React 组件渲染测试使用 `.test.tsx`（`jsdom`）；组件维护覆盖典型状态的 `*.stories.tsx`（全仓 85 份套件，禁止手工复制重复 Light/Dark 变体，由 `make storybook-check` 自动巡检双主题与 `axe-core`）。

---

## 4. 完成条件（静态门禁与 L1 / L2 / L3 三层真机验证）

- **离线静态与单测门禁**：`make check` 全部通过（`go-check` + `client-check` + `magpie-check`），`bash server/script/check_arch.sh` 零违规，且 `make openapi` 与前端 `gen:api` 零未提交差异。
- **三层 Live Test 标准**（所有真实进程测试均在隔离 `ELLO_HOME` 下执行，绝不覆写宿主机 `~/.ello`、`~/.claude`、`~/.codex`，并在 PR 中记录真实输出与精确 PID 清场证明）：
  - **`L1` 无模型双二进制回归**：编译真实 `ello-server` 与 `ello` CLI，运行零 Mock 的真实 HTTP/SSE/CLI 回归（本地与双平台 CI 必跑；前端全栈 Playwright 通过 `./scripts/run-smoke.sh` / `make app-go-e2e` 对接编译版 `ello-server` + 本地 `MockOpenAIServer`）。
  - **`L2` 按需真模型本地实测**：通过 `ELLO_LIVE_LLM=1` 只读复用宿主机凭证运行真实模型链路，改动 Harness / Agent / Runtime / Prompt / 权限时必跑。
  - **`L3` 真实桌面端联调与发版终验**：编译版 `ello-server` 配合打包态 Electron 40 桌面端（`./scripts/run-electron-smoke.sh`、`make app-go-e2e` 及四象限真机走查），改动 UI / 桌面端 / 跨端契约及发版前必跑（同时跑通 `make storybook-check`）。

---

## 5. 分支、提交与进程清理规矩

- 主分支为 `master`（受 GitHub Rulesets 保护），日常迭代通过 `dev` 集成分支推进：在基于 `origin/dev` 的独立 Worktree 开发，推送分支并创建指向 `dev` 的 PR，经双平台 CI 全绿、独立审查通过及人类确认后 `squash merge` 合入 `dev`；发版时由 `dev` 向 `master` 提总 PR 经终验与人工确认后合入。
- Commit 信息使用 Conventional Commits 前缀（`feat:` / `fix:` / `refactor:` / `docs:` / `test:` / `chore:`），不写临时内部编号；**绝不加 `Co-Authored-By` 或任何署名行**。
- 清理本地联调与测试进程必须按记录的真实 PID 精准执行 `kill <pid>`，严禁使用 `pkill` / `killall`。
