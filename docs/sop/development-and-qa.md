# 研发与测试 SOP

> **Agent 速查卡**
> - **适用范围**：Ello 全仓从立项、隔离开发、分层门禁验收、代码审查到合入 `dev` / `master` 的全流程。
> - **隔离开发**：使用 `./scripts/wt.sh create <type>/<issue-id>-<slug> dev` 在独立 Worktree 开发，不在 `master` 或 `dev` 直接提交。
> - **契约同步**：改动 `idl/public/*.proto` 后立即运行 `make openapi`（`bash server/script/gen_idl.sh`）与 `pnpm --dir client --filter @ello/app gen:api`，并同步更新两份 `fake-backend`。
> - **分层门禁**：按改动影响面执行 Go `check_arch.sh` + 双模块 lint/race 测试、前端 `client-check`、Storybook 10 双主题 a11y、Playwright 冒烟与编译版 Go 全栈 E2E（`playwright.go-server.config.ts`）。
> - **合入规则**：普通任务经独立审查与 CI 全绿后 `squash merge` 合入 `dev`；核心 UI 以 Draft PR 等待人工审阅后再入 `dev`；阶段完成后由 `dev` 向 `master` 提总 PR 经人工审阅合入。

本文档规范 Ello 的目录追踪边界、Git 分支与 PR 流程、前端工程红线、CI 路径分流与分层验证体系。

---

## 一、目录与 Git 追踪边界

- **受 Git 追踪的工程资产**：
  - `.github/workflows/`：两条 GitHub Actions 流水线——`ci.yml`（按变更路径精准分流触发 OpenAPI 零漂移、`client_app`、`client_desktop`、`magpie`、`storybook`、离线 `e2e` 与编译版 Go `go_e2e`）与 `go-server.yml`（跨 OS 运行 `cli/` & `server/` `golangci-lint` v2、`golangci-lint fmt --diff`、`go test -race` 及 `bash server/script/check_arch.sh`）；
  - `go.work`、`idl/`、`server/`、`cli/`、`client/`、`integrations/`、`deploy/`、`scripts/`、`Makefile`、`DESIGN.md`、`AGENTS.md`、`server/AGENTS.md` 与 `docs/`。
- **严禁提交的本地草稿（已写入 `.gitignore`）**：
  - `docs/research/`、`docs/.scratch/`、`docs/implementation/` 与 `design/mockups/`；不使用 `adr/` 目录。

---

## 二、从立项到合入的 5 阶段流程

```mermaid
flowchart LR
    S1["阶段 1：细粒度 Issue 立项\n(场景 / 边界 / 契约 / 验收标准)"] --> S2["阶段 2：隔离 Worktree 开发\n(scripts/wt.sh 基于 dev)"]
    S2 --> S3["阶段 3：本地分层门禁\n(check_arch.sh / make check / Storybook / Go E2E)"]
    S3 --> S4["阶段 4：独立审查与 CI 全绿\n(ci.yml + go-server.yml)"]
    S4 --> Gate{"是否核心 UI 或重大新交互？"}
    Gate -->|"否（常规改动）"| S5A["PR -> dev + 审查通过 + CI 全绿\n-> squash merge -> 清理 Worktree"]
    Gate -->|"是（核心 UI）"| S5B["Draft PR -> dev + CI 全绿\n-> 暂停等人工体验确认 -> 合入 dev"]
    S5A --> Final["阶段汇总：dev -> master 总 PR\n(人工审阅通过后合入 master)"]
    S5B --> Final
```

### 阶段 1：细粒度 Issue 与独占边界

1. 动工前明确使用场景、非目标范围、IDL/OpenAPI 契约、独占文件边界与验收标准，避免并行任务修改重叠文件。
2. 涉及核心 UI 或重大交互改版的任务，在 Issue 中明确标注需要人工体验审阅后合入。

### 阶段 2：隔离 Worktree 与契约零漂移

1. 通过 `./scripts/wt.sh create <type>/<issue-id>-<slug> dev` 在独立 Worktree 开发，不直接改动主仓 `dev` 或 `master`。
2. 改动 `idl/` 后立刻执行 `make openapi`（`bash server/script/gen_idl.sh`，连跑两次零差异）与 `pnpm --dir client --filter @ello/app gen:api`，并同步维护两份 `fake-backend.ts`。
3. 改动 Go 代码时遵守 [server/AGENTS.md](../../server/AGENTS.md)：单文件 ≤ 500 行、零 `map[string]any`、零 `TODO`/桩代码、优先使用 Go 1.25 `testing/synctest` 与动态端口 `127.0.0.1:0`。
4. 提交信息遵循 Conventional Commits（`feat:` / `fix:` / `refactor:` / `docs:` / `test:` / `chore:`），不写临时内部编号，**绝不加 `Co-Authored-By` 或任何署名行**。

---

## 三、前端与桌面端质量红线

涉及 `@ello/app` 或 `@ello/desktop-electron` 的改动，统一以 [DESIGN.md](../../DESIGN.md) 为视觉与交互权威：

1. **视觉克制与语义样式**：统一使用 `src/index.css` 语义 CSS 变量与 `color-mix()`，严禁硬编码 hex/rgb 颜色值；不使用 emoji 充当功能图标（统一使用 `lucide-react`）；所有可见文案均支持 `中文 / English` 双语。
2. **完整状态与表单交互**：新增或改动组件须补齐五态 Storybook 用例（Default / Empty / Loading / Error / Overflow），禁止手工复制重复的 Light/Dark 变体 Story（由 `verify-storybook` 自动覆盖双主题）；表单校验在 `onBlur` 触发，修正后立即消除。
3. **测试卫生**：纯逻辑 TypeScript 单测放在 `.test.ts`（Node 环境，零 jsdom 开销），仅 React 组件渲染测试放在 `.test.tsx`；严禁在测试中写固定 `sleep` 或上千次笛卡尔积渲染循环。

---

## 四、五层验证体系与 CI 门禁

| 层级 | 执行入口与工具 | 覆盖范围 | 触发时机 |
| :--- | :--- | :--- | :--- |
| **L1 静态、契约与架构门禁** | `bash server/script/check_arch.sh`、`golangci-lint` v2（`server/` + `cli/`）、`tsc`、`eslint --max-warnings 0`、`prettier --check`、`gen_idl.sh` + `gen:api` 零漂移 | 11/11 Handler DI、单文件 ≤ 500 行、0 `map[string]any`、OpenAPI 0 `/internal/`、`cli/` 与 `ello-node` 物理隔离、前端类型与依赖边界 | 每次提交与 CI 必跑 |
| **L2 单元与集成测试** | `go test -race -count=1 ./...`（`cli/` + `server/`，含 `server/tests/integration/`）+ `pnpm --dir client test` + `make magpie-check` | 核心业务、SQLite 双池与 `goose`、安全沙箱、HostBridge、Store/组件与桌面主进程 | 每次提交与 CI 必跑 |
| **L3 Storybook 10 巡检** | `make storybook-check` | 93 份 Story 在 Light/Dark 双主题下零渲染报错、`axe-core` 无障碍零违规 | 改动 `client/` 必跑 |
| **L4 Playwright 离线与 Go 全栈 E2E** | `./scripts/run-smoke.sh`（`fake-backend`）+ `make app-go-e2e`（`playwright.go-server.config.ts`）/ `./scripts/run-fullstack-smoke.sh`（编译版 Go `ello-server`，零模型费）；按需 `./scripts/run-live.sh app-live` | 真实浏览器路由、快捷键、Go 控制面真实契约、Global/Session SSE、断线恢复与双语切换 | 改动 `client/`、`idl/` 或公开接口必跑 |
| **L5 独立视觉与桌面实测** | 浏览器四象限（`Dark/Light × 中文/English`）与双视口（`1440×900` / `1024×720`）实测 + Electron 40 窗口实测 | 布局对齐、英文长词溢出、暗色对比度、原生 `WebContentsView` 遮挡避让 | 所有 UI / 桌面端 PR 必过 |

> 清理临时测试进程一律按记录的 PID 精准终止，严禁使用 `pkill` / `killall`。前端与全栈测试排障细节见 [前端测试与调试手册](frontend-testing-and-debugging.md)。

---

## 五、PR 审查与合并流程

1. 推送特性分支并创建指向 `dev` 的 PR（正文写明 `Closes #<issue-id>`、改动清单与本地验证结果）；
2. 等待 GitHub Actions（`ci.yml` 与 `go-server.yml`）全绿与独立审查通过；
3. 普通任务 `squash merge` 合入 `dev` 后使用 `./scripts/wt.sh clean <branch>` 清理 Worktree；核心 UI Draft PR 经人工体验确认后合入 `dev`；阶段完成后由 `dev` 向 `master` 提总 PR 经人工审阅合入。
