# 研发与测试 SOP

> **Agent 速查卡**
> - **适用范围**：Ello 全仓从立项、隔离开发、五层测试验收、PR 审查到合入 `dev` / `master` 的全流程。
> - **隔离开发**：使用 `./scripts/wt.sh create <type>/<issue-id>-<slug> dev` 在 `../worktrees/` 开发，不在 `master` 或 `dev` 直接提交。
> - **契约同步**：改动后端接口后立即跑 `make openapi` + 前端 `gen:api`，并同步更新本地假后端（`fake-backend`）。
> - **五层门禁**：L1 静态与契约 → L2 单元与桥接 → L3 Storybook 双主题与 a11y → L4 Playwright 冒烟/全栈 → L5 独立只读视觉与桌面实测。
> - **合入规则**：普通任务 `squash merge` 入 `dev`，核心 UI 以 Draft PR 等待人工审阅后再入 `dev`，里程碑总 PR 以 `rebase` 合入 `master`。

本文档规定 Ello 的目录追踪边界、GitHub 分支与 PR 协作流、前端工程质量红线，以及五层自动化与人工验收标准。

---

## 一、目录与 Git 追踪边界

### 1.1 本地工作空间布局（非 Git 外层容器）

```text
ello-workspace/                     # 外层本地工作空间根目录
├── ello/                           # 主仓库（主分支 master，集成分支 dev）
├── ello-bench/                     # 独立基准评测仓库（按需）
├── worktrees/                      # 并行开发 Git Worktree 池（由 scripts/wt.sh 创建与回收）
├── references/                     # 外部开源参考仓（只读，不入库）
├── archive/                        # 历史归档（只读，不干扰日常上下文）
└── .secrets/                       # 权限 700 本地测试凭据，严禁入库
```

### 1.2 主仓库目录与忽略规则

- **受 Git 追踪的权威内容**：
  - `.github/`：Actions CI（`ci.yml`，`push` 监听 `master`，`pull_request` 监听 `master` 与 `dev`，经 `changes` 路径分流触发 `python` / `client` / `storybook` / `e2e-smoke` 4 个核心 Job）、Issue 模板、PR 模板；
  - `DESIGN.md`：桌面端视觉、设计 Token、组件交互与验收规范；
  - `docs/`：上手指南（`guides/`）、系统架构（`architecture/`）、内核文档（`kernel/`）、服务端文档（`backend/`）、前端文档（`frontend/`）、配置与运维（`operations/`）、研发流程（`sop/`）与自动导出的 `openapi.json`；
  - `python/`、`client/`、`integrations/`、`deploy/`、`scripts/`。
- **严禁进入 Git 索引的本地草稿（已写入 `.gitignore`）**：
  - `docs/research/`：调研报告、竞品截图与 RFC 草稿；
  - `docs/.scratch/` 与 `docs/implementation/`：本地临时实施记录；
  - `design/mockups/`：本地临时视觉草稿；
  - 不使用 `adr/` 目录。

---

## 二、从立项到合入的 5 阶段流程

```mermaid
flowchart LR
    S1["阶段 1：细粒度 Issue 立项\n(场景 / 非目标 / 契约 / 验收标准)"] --> S2["阶段 2：契约冻结与隔离开发\n(scripts/wt.sh 基于 dev)"]
    S2 --> S3["阶段 3：自动化门禁\n(L1 静态 -> L2 单测 -> L3 Storybook -> L4 E2E)"]
    S3 --> S4["阶段 4：独立只读审查验收\n(独立只读后端审查 / 独立只读前端视觉验收)"]
    S4 --> Gate{"是否核心 UI 或重大新交互？"}
    Gate -->|"否（后端 / 契约 / 常规改动）"| S5A["提 PR -> dev + CI 全绿\n-> squash merge 入 dev -> 清理 Worktree"]
    Gate -->|"是（核心 UI）"| S5B["提 Draft PR -> dev + CI 全绿\n-> 暂停等人工审阅确认 -> 合入 dev"]
    S5A --> Final["里程碑收口：dev -> master 总 PR\n(人工审阅通过 -> rebase 合入 master)"]
    S5B --> Final
```

### 阶段 1：细粒度拆分与 GitHub Issue 立项

1. 复杂特性或大型重构开工前先明确：**真实使用场景、明确不做的范围（Non-goals）、接口与数据结构契约、中英文文案约定、独占目录边界与验收标准**。
2. 尽量将任务拆细、确保同波次任务修改文件互不重叠以支持并行；通过 `gh issue create` 建单并挂载 `type:*`、`area:*` 标签。
3. 凡属**核心 UI 或重大新交互**（如富文本输入器、核心工作台面板、主导航与高频弹窗改版），在 Issue 正文中标注 **`[Core UI · 需人工审阅合并]`**，对应 PR 以 Draft PR 形式暂停合并，等待人工体验确认。

### 阶段 2：契约冻结与 Worktree 隔离开发

1. 使用 `./scripts/wt.sh create <type>/<issue-id>-<slug> dev` 从最新集成分支 `dev` 创建隔离 Worktree（零星独立小修可直接基于 `master`），不在 `master` 或 `dev` 直接提交业务代码。
2. **契约同步**：后端接口改动后立即执行 `make openapi` 与 `pnpm --dir client --filter @ello/app gen:api`，确保 `docs/openapi.json` 与前端强类型定义零漂移，并同步维护离线 E2E 使用的本地假后端（`client/packages/app/scripts/fake-backend.ts`）。
3. **中英双语与语义样式**：
   - 所有用户可见文案必须进入中英双语字典（`zh-CN` / `en`），禁止在组件内硬编码单语种文案；
   - 样式全部引用 `src/index.css` 语义 Token（配合 `color-mix()`），严禁硬编码 hex/rgb 颜色值。
4. 提交信息遵循 Conventional Commits（如 `feat: ...`、`fix: ...`、`refactor: ...`、`docs: ...`、`test: ...`、`chore: ...`），**绝不添加 `Co-Authored-By` 或任何署名行**。

---

## 三、前端开发质量红线

涉及 `@ello/app` 或 **桌面端壳（Desktop）** 的新增与改版，统一以 [DESIGN.md](../../DESIGN.md) 为视觉与交互权威，并遵守以下工程红线：

1. **视觉克制与无模板装饰**：
   - 保持 95% 中性灰阶底色，不使用高饱和紫蓝渐变或彩色左边框卡片，不用 emoji 充当功能图标（统一使用 `lucide-react` 线性图标）；
   - 不嵌套多层卡片（优先使用留白、`1px` 分割线与表面底色分层），不编造虚构统计数字或占位文案，不在标题上方堆叠无意义装饰徽章。
2. **完整状态覆盖与表单交互**：
   - 每个数据或交互视图的 Storybook 必须覆盖 5 类状态：**正常态（Default）、空态（Empty，含说明与主操作）、加载/流式态（Loading / Streaming）、错误态（Error，说明原因与恢复入口且不清空用户输入）、极端数据态（Overflow / Edge，含长中英文词、大量条目与窄视口）**；
   - 表单校验采用 `onBlur` 触发，用户刚输入首字符时不标红，修正合法后即时消除错误；
   - 加载反馈按时长分级：`0–300ms` 不闪烁、`300ms–2s` 轻指示、`2–10s` 结构骨架、`15s+` 展示耗时提示与取消/重试入口。
3. **动效克制与无障碍降级**：
   - 动效仅用于状态与空间过渡（状态确认 `150ms`、弹层进出 `200–300ms`、悬停 `<= 200ms`），不做装饰性循环闪烁；
   - 显式声明过渡属性（禁用 `transition-all`），优先使用 `transform` / `opacity`，严格响应 `@media (prefers-reduced-motion: reduce)`。

---

## 四、五层验证体系与独立审查规程

| 层级 | 执行入口与工具 | 拦截问题类型 | 触发条件 |
| :--- | :--- | :--- | :--- |
| **L1 静态与契约门禁** | `ruff` / `pyright` / `tsc` / `eslint --max-warnings 0` / OpenAPI 同步校验 | 类型错误、格式违规、硬编码色值、前后端契约脱节 | 每次提交与 CI 必跑 |
| **L2 单元与桥接测试** | Python `pytest` + 前端 `vitest` + 桌面端壳单测 + `magpie-check` | 核心逻辑、SQLite 迁移、键盘与状态机、宿主桥接边界 | 每次提交与 CI 必跑 |
| **L3 Storybook 双主题巡检** | `make storybook-check` | 五态覆盖、Light/Dark 渲染报错、`axe-core` 无障碍与对比度违规 | 改动 `client/` 必跑 |
| **L4 Playwright 端到端** | `./scripts/run-smoke.sh`（离线假后端）+ `./scripts/run-fullstack-smoke.sh`（零模型费用真后端全栈）；改动模型/控制面时加跑 `./scripts/run-live.sh` | 路由跳转、快捷键、前后端真实契约、Global Delta SSE 与单会话流式同步、断线恢复、中英文切换 | 改动 `client/` 或 `api/` 必跑 |
| **L5 独立只读视觉与桌面实测** | 独立只读前端视觉验收（浏览器实测 + 桌面窗口检查） | 布局错位、留白失衡、英文长词溢出、暗色对比度不足、桌面端壳红绿灯与遮挡问题 | 所有 UI / 桌面端 PR 必过 |

> 前端测试排错、Storybook 巡检与全栈联调的详细操作手册见 [前端测试与调试手册](frontend-testing-and-debugging.md)。

### L5 前端与桌面端独立验收规程

1. **读写分离**：开发完成后必须由独立只读前端视觉验收角色在目标 Worktree 执行验收，不自写自批。
2. **五项核查维度**：
   - **需求与交互契合度**：交互路径、快捷键与边缘态是否完整兑现 Issue 规格；
   - **视觉与 Token 一致性**：Light/Dark 对比度、留白节奏、字阶是否符合 `DESIGN.md`；
   - **无障碍与键盘导航**：焦点环、Tab/Esc/方向键、ARIA 属性与 `axe-core` 零违规；
   - **中英双语质量**：无硬编码单语种、英文长词不撑破容器、报错提示清晰可操作；
   - **界面克制度**：无冗余装饰边框、无大面积橙黄铺底、无空壳按钮。
3. **浏览器四象限实测**：
   - 用 `scripts/free-port.py` 分配空闲端口拉起 Storybook / 本地假后端（或临时 `ELLO_HOME` 的 `ello serve`）与前端服务，记录子进程 PID；
   - 真实点击、输入并采集 **`Dark·中文`、`Dark·English`、`Light·中文`、`Light·English`** 四象限及标准（`1440×900`）/ 紧凑（`1024×720`）视口截图；
   - 确认控制台零报错、网络请求零异常后，按记录 PID 精准终止临时进程（严禁 `pkill` / `killall`）。
4. **桌面端壳 macOS 实测**：涉及原生窗口、标题栏红绿灯避让、全局快捷键或内置 `WebContentsView` 浏览器能力时，以隔离 `ELLO_HOME` 启动桌面端壳实测（在 Orca 环境下使用 `orca computer` 后台读取无障碍树与截图核验，通用本地环境直接启动桌面端实测），完成后按 PID 清理。

---

## 五、GitHub PR、CI、`dev` 集成与合入 `master`

1. 推送特性分支并通过 `gh pr create --base dev` 创建 PR，正文关联 `Closes #<issue-id>`；涉及 UI 的 PR 附上四象限实测截图与五项核查摘要。
2. GitHub Actions CI（Python、Client、Storybook、Playwright Smoke 及桌面端壳检查）必须全绿。
3. **分流合入 `dev`**：
   - **普通任务 PR（后端、契约、常规前端改动）**：独立审查放行 + CI 全绿后，执行 `squash merge` 合入 `dev`，删除远端特性分支并用 `./scripts/wt.sh clean <branch>` 回收 Worktree；
   - **核心 UI 或重大新交互 PR**：以 Draft PR 提交，L1–L5 验收与 CI 全绿后暂停合并，由人工体验确认后再合入 `dev`。
4. **最终合入 `master`**：里程碑在 `dev` 完成全栈联调后，发起 `dev -> master` 总 PR，经人工审阅且 CI 全绿后以 `rebase` 方式合入受 Rulesets 保护的 `master`。
