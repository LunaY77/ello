# 研发治理、目录规范与从设计到上线全链路 SOP

本文档规定 Ello 的本地工作空间布局、GitHub 协作流、OpenDesign 前置设计门禁，以及基于 Browser Use 与 macOS Computer Use 的五层自动化与真机验收规范。

---

## 一、目录与 Git 追踪规范

### 1.1 外层工作空间（本地非 Git 容器）

```text
ello/                               # 外层本地工作空间根目录
├── ello/                           # 唯一主仓库（远端 git@github.com:LunaY77/ello.git，默认分支 master）
├── ello-bench/                     # 独立基准评测仓库
├── worktrees/                      # 并行开发 Git Worktree 池（由 scripts/wt.sh 统一创建与回收）
├── references/                     # 精简保留的核心外部开源参考仓及 CATALOG.md（只读，不入库）
├── archive/                        # 历史归档与分支备份包（只读留存，不干扰日常上下文）
└── .secrets/                       # 权限 700 本地私有测试凭据，严禁入库
```

### 1.2 主仓库（`ello/`）目录与忽略规则

- **受 Git 追踪的权威内容**：
  - `.github/`：Actions CI（`ci.yml`）、Issue 模板、PR 模板；
  - `design/`：全局 `DESIGN.md` 与 `tokens.css`（定稿后入库）；
  - `docs/`：当前生效的系统架构（`design/`）、模块契约（`modules/`）、工具说明（`tools/`）、流程规范（`sop/`）与自动导出的 `openapi.json`；
  - `python/`、`client/`、`integrations/`、`deploy/`、`scripts/`。
- **严禁进入 Git 索引的本地草稿（已写入 `.gitignore`）**：
  - `docs/research/`：前期调研报告与对比草稿；
  - `docs/.scratch/` 与 `docs/implementation/`：本地临时实施记录；
  - `design/mockups/`：OpenDesign MCP 产出的本地 HTML 原型与迭代草稿；
  - 不使用 `adr/` 目录。

---

## 二、从设计到上线的 5 阶段标准流程

```mermaid
flowchart LR
    S1["Stage 1: Issue 立项\n(明确场景/边界/验收标准)"] --> Gate{"是否涉及界面交互?"}
    Gate -->|"是 (status:needs-design)"| S2["Stage 2: OpenDesign 设计定稿\n(本地 design/mockups/ 四象限验证)"]
    Gate -->|"否 (后端 / 连接器 / CLI)"| S3["Stage 3: 契约先行与隔离开发\n(scripts/wt.sh + OpenAPI + 双语)"]
    S2 -->|"人工确认 -> status:design-approved"| S3
    S3 --> S4["Stage 4: 五层测试 + AI 真机验收\n(单测/Storybook/E2E + Browser/Computer Use)"]
    S4 --> S5["Stage 5: PR + CI 全绿 + 合并清理\n(贴对比截图 -> 合入 master -> 回收 Worktree)"]
```

### Stage 1：需求对齐与 GitHub Issue 立项
1. 复杂特性开工前先对齐：**真实使用场景、明确不做的范围（Non-goals）、接口与配置变更、中英文文案规范、验收判据**。
2. 通过 `gh issue create` 建立对应 Issue，挂载 `type:*`、`area:*` 与阶段标签（如 `track:mvp-dogfood`、`track:v2-orca`）。
3. **前端硬门禁**：凡涉及 UI 变更的 Issue 必须挂载 `status:needs-design`；未完成设计拍板前，严禁编写 React 业务组件代码。

### Stage 2：设计先行（OpenDesign MCP 本地原型门禁）
1. 基于 `design/DESIGN.md` 与 `design/tokens.css`，使用 OpenDesign MCP 在本地 `design/mockups/<feature>/` 生成可交互 HTML 原型。
2. 原型必须同时支持 **`Dark / Light` 主题切换**、**`中文 / English` 双语切换**，并覆盖空态、加载态、正常态、错误态与紧凑视口。
3. 先经浏览器自动截图排除文字溢出、低对比度与廉价渐变样式，再交由人工体验拍板；确认后将 Issue 更新为 `status:design-approved`。

### Stage 3：契约冻结与 Worktree 隔离开发
1. 使用 `./scripts/wt.sh create <type>/<issue-id>-<slug>` 从最新 `master` 创建隔离 Worktree，严禁直接在 `master` 上开发。
2. **契约先行**：后端接口改动后立即执行 `make openapi` 与 `pnpm --dir client --filter @ello/app gen:api`，确保 OpenAPI Schema 与前端强类型定义零漂移，并同步更新 `fake-backend.ts`。
3. **原生双语（i18n）与语义样式**：
   - 新增或修改界面时，所有用户可见文案必须进入中英双语字典（`zh-CN` / `en`），严禁在组件内裸写单语种字面量；
   - 样式全部引用语义 CSS Token（配合 `color-mix()`），严禁硬编码 hex/rgb 颜色值。
4. 提交信息遵循 Conventional Commits（如 `feat: ...`、`fix: ...`、`refactor: ...`、`docs: ...`、`chore: ...`），严禁添加任何署名行。

---

## 三、五层验证体系与前端 AI 自动化自测细则

| 层级 | 执行入口与工具 | 拦截问题类型 | 触发条件 |
| :--- | :--- | :--- | :--- |
| **L1 静态与契约门禁** | `ruff` / `pyright` / `tsc` / `eslint` / OpenAPI 同步校验 | 类型错误、格式违规、硬编码色值、前后端契约脱节 | 每次提交 & CI 必跑 |
| **L2 单元与桥接测试** | Python `pytest` + 前端 `vitest` + Rust `cargo test` + `magpie-check` | 核心逻辑、SQLite 仓储迁移、状态归约、Tauri 桥接边界 | 每次提交 & CI 必跑 |
| **L3 Storybook 五态巡检** | `make storybook-check` | 新增/改动组件的五态覆盖、Light/Dark 渲染报错、axe 无障碍对比度违规 | 改动 `client/` 必跑 |
| **L4 Playwright 冒烟** | `./scripts/run-smoke.sh`（按需加跑 `scripts/run-live.sh`） | 路由跳转、表单提交、SSE 流式输出、断线恢复、中英文切换 | 改动 `client/` 或 `api/` 必跑 |
| **L5 AI 独立视觉与真机走查** | 独立只读验收 Agent 驱动 **Browser Use** + **macOS Computer Use** | 布局歪斜、留白失衡、英文长词撑破容器、与设计稿不符、Tauri 桌面窗口兼容缺陷 | 所有 UI / 桌面端 PR 必过 |

### L5 前端与桌面端 AI 自动化自测执行规程

1. **读写分离原则**：编码 Agent 完成自测后，必须由**独立只读验收子 Agent（`fe-verifier`）**在目标 Worktree 执行验收，严禁编码者自写自批。
2. **Browser Use 网页四象限实测（内置 `browser` 子 Agent）**：
   - 使用 `scripts/free-port.py` 分配独占端口启动 `fake-backend`（或临时 `ELLO_HOME` 的 `ello serve`）与前端服务，记录子进程 PID；
   - 对照本地 `design/mockups/` 已批准原型，真实点击走完核心用户路径，分别采集 **`Dark·中文`、`Dark·English`、`Light·中文`、`Light·English`** 四象限及标准（`1440×900`）/ 紧凑（`1024×720`）视口截图；
   - 核验 Console 零报错、Network 零未预期失败，并校验宿主 `BROWSER_HOST_FACTS` 记录后，按 PID 精准终止临时服务。
3. **macOS Computer Use 桌面真机实测（`orca computer` 后台无打扰驱动）**：
   - 凡涉及 Tauri 窗口壳层、透明标题栏、macOS 红绿灯避让、快捷键或 WKWebView 渲染特性的改动，执行 `make app-desktop` 构建 `Ello.app` 并以临时 `ELLO_HOME` 启动；
   - 通过 `orca computer get-app-state / click / hotkey` 在后台读取 `Ello.app` 的无障碍树与真机窗口截图完成桌面原生核验，随后按 PID 关闭测试进程。

---

## 四、GitHub PR、CI 与合并清理

1. 推送特性分支并通过 `gh pr create --base master` 创建 PR，正文必须关联 `Closes #<issue-id>`；涉及界面的 PR 必须附上四象限实测截图。
2. GitHub Actions CI（Python、Client、UI Gates、Tauri Rust 四大任务）必须全部绿灯。
3. 审阅通过后合入 `master`，远端自动清理特性分支，本地执行 `./scripts/wt.sh clean <branch>` 回收对应 Worktree，保持仓库长期整洁。
