# 研发治理、目录规范与从立项到合入全链路 SOP

本文档规定 Ello 的本地工作空间布局、GitHub 分支与 PR 协作流、前端专业 Skill 与工艺红线体系，以及基于 Browser Use 与 macOS Computer Use 的五层自动化与真机验收规范。

---

## 一、目录与 Git 追踪规范

### 1.1 外层工作空间（本地非 Git 容器）

```text
ello/                               # 外层本地工作空间根目录
├── ello/                           # 唯一主仓库（远端 git@github.com:LunaY77/ello.git，主分支 master，集成分支 dev）
├── ello-bench/                     # 独立基准评测仓库
├── worktrees/                      # 并行开发 Git Worktree 池（由 scripts/wt.sh 统一创建与回收）
├── references/                     # 精简保留的核心外部开源参考仓及 CATALOG.md（只读，不入库）
├── archive/                        # 历史归档与分支备份包（只读留存，不干扰日常上下文）
└── .secrets/                       # 权限 700 本地私有测试凭据，严禁入库
```

### 1.2 主仓库（`ello/`）目录与忽略规则

- **受 Git 追踪的权威内容**：
  - `.github/`：Actions CI（`ci.yml`，同时监听 `master` 与 `dev`）、Issue 模板、PR 模板；
  - `design/`：全局设计语言规范与语义设计 Token；
  - `docs/`：当前生效的系统架构（`design/`）、模块契约（`modules/`）、工具说明（`tools/`）、流程规范（`sop/`）与自动导出的 `openapi.json`；
  - `python/`、`client/`、`integrations/`、`deploy/`、`scripts/`。
- **严禁进入 Git 索引的本地草稿（已写入 `.gitignore`）**：
  - `docs/research/`：前期调研报告、竞品实测截图与 RFC 草稿；
  - `docs/.scratch/` 与 `docs/implementation/`：本地临时实施记录；
  - `design/mockups/`：本地临时视觉草稿；
  - 不使用 `adr/` 目录。

---

## 二、从立项到合入的 5 阶段标准流程

```mermaid
flowchart LR
    S1["Stage 1: 细粒度 Issue 立项\n(场景 / 非目标 / 契约 / 验收标准)"] --> S2["Stage 2: 契约冻结与 Worktree 隔离开发\n(scripts/wt.sh 基于 dev + 前端 Skill & Craft)"]
    S2 --> S3["Stage 3: 五层自动化验证\n(L1 静态 -> L2 单测 -> L3 Storybook -> L4 E2E)"]
    S3 --> S4["Stage 4: 独立只读 Verifier 终审\n(be-verifier / fe-verifier L5 五维四象限)"]
    S4 --> Gate{"是否核心 UI / 重大新交互?"}
    Gate -->|"否 (后端 / API 切真 / 基础设施)"| S5A["提 PR -> dev + CI 全绿\n-> squash merge 入 dev -> 清理 Worktree"]
    Gate -->|"是 (Core UI)"| S5B["提 Draft PR -> dev + CI 全绿\n-> 暂停等人工把玩审阅 -> 合入 dev"]
    S5A --> Final["里程碑收口: dev -> master 总 PR\n(人工审阅通过 -> rebase 合入 master)"]
    S5B --> Final
```

### Stage 1：细粒度拆分与 GitHub Issue 立项
1. 复杂特性或大型重构开工前先锁定：**真实使用场景、明确不做的范围（Non-goals）、接口与数据结构契约、中英文文案规范、独占目录边界与验收判据**。
2. 尽可能将任务拆细、确保同波次任务修改目录互不重叠以支持高度并行；通过 `gh issue create` 建立对应 Issue，挂载 `type:*`、`area:*` 与阶段标签（如 `track:mvp-dogfood`、`track:v2-orca`）。
3. 凡属**核心 UI / 重大新交互**（如富文本输入器、核心工作台面板、主导航与高频弹窗改版），在 Issue 正文中显式标注 **`[Core UI · 需人工审阅合并]`**，其 PR 必须以 Draft PR 形式暂停合并等待人工把玩确认。

### Stage 2：契约冻结与 Worktree 隔离开发
1. 使用 `./scripts/wt.sh create <type>/<issue-id>-<slug> dev` 从最新集成分支 `dev` 创建隔离 Worktree（零星独立小修可直接基于 `master`），严禁直接在 `master` 或 `dev` 上直接提交业务代码。
2. **契约先行**：后端接口改动后立即执行 `make openapi` 与 `pnpm --dir client --filter @ello/app gen:api`，确保 OpenAPI Schema 与前端强类型定义零漂移，并同步维护离线 E2E 所需的 `scripts/fake-backend.ts`。
3. **原生双语（i18n）与语义样式**：
   - 所有用户可见文案必须进入中英双语字典（`zh-CN` / `en`），严禁在组件内裸写单语种字面量；
   - 样式全部引用语义 CSS Token（配合 `color-mix()`），严禁硬编码 hex/rgb 颜色值。
4. 提交信息遵循 Conventional Commits（如 `feat: ...`、`fix: ...`、`refactor: ...`、`docs: ...`、`test: ...`、`chore: ...`），**绝不添加 `Co-Authored-By` 或任何署名行**。

---

## 三、前端开发专项流程：Skill 矩阵、Craft 红线与活体原型

本仓库**不再强制走外部 OpenDesign 静态 HTML 原型门禁**，改为以 **「专业前端 Skill 矩阵 + 通用 Craft 工艺红线 + Storybook 活体五态原型 + 独立五维视觉验收 + 核心 UI 人工审阅闸门」** 一体化保障前端质感与零二次翻译损耗。

### 3.1 前端专业 Skill 分工矩阵（开工前必按场景加载）

| Skill 名称 | 适用阶段与职责 | 必用场景 |
| :--- | :--- | :--- |
| **`interface-design`** | 工作台、工具面板、设置页与数据界面的布局层级、密度、状态与 Token 一致性主力 | 所有 `@ello/app` 工作台与组件开发（首选加载） |
| **`gemini-frontend-design`** | 视觉克制、反模板化、2 字体 / 3 正文字号纪律、零冗余徽章与工作台首屏即内容守门 | 新页面布局、信息层级重构、组件排版审查 |
| **`frontend-design`** | 新功能模块或重大改版时的整体美学方向与视觉辨识度确立 | 全新视图、复杂交互表面（如 Rich Composer、Usage 看板） |
| **`impeccable`** | 已实现界面的深度降噪、微交互手感精修、边缘态加固与视觉细节抛光 | 核心 UI 提 PR 前的自检打磨与 Verifier 反馈修复 |
| **`ui-ux-pro-max`** | 图表类型、色板对比度、字配与交互模式的本地知识检索库 | 数据可视化（FinOps / Token 趋势）、复杂交互组件查表 |
| **`web-design-guidelines`** | Web Interface Guidelines 无障碍、焦点管理、表单与交互合规审计 | **`fe-verifier` 独立验收必加载** |

### 3.2 通用 UI Craft 工程红线（借鉴 OpenDesign `craft/` 提炼）

1. **Anti-AI-Slop 零容忍清单**：
   - 严禁默认 Tailwind Indigo（`#6366f1`/`#4f46e5` 等）作主色、严禁紫蓝/蓝青双色“AI 渐变”、严禁将 emoji（`✨`/`🚀`/`⚡` 等）当作功能图标（统一使用 `lucide-react` 单线 SVG）；
   - 严禁“圆角卡片 + 彩色左边框”AI 仪表盘瓦片、严禁嵌套卡片套卡片（优先用留白、`1px` 分割线与表面底色分层）、严禁编造虚构指标或占位文案、控制单屏 `var(--accent)` 强调热点克制使用；
   - 严禁在标题上方堆砌无意义 `ALL CAPS` eyebrow 或非交互式装饰胶囊徽章，工作台界面首屏直入工作内容。
2. **State Coverage 五态 + 表单三态与加载阶梯**：
   - 每个数据/交互视图的 Storybook 活体矩阵必须覆盖 **`Default`、`Empty`（标题+解释+主 CTA，绝不留真空白）、`Loading / Streaming`、`Error`（说明发生了什么、原因与恢复动作，且绝不清空用户输入）、`Overflow / Edge`（超长中英文词、极端条数、窄视口）**；
   - 表单校验采用 **`onBlur` 触发**（首字符输入不标红），修正合法后即时消除错误；
   - 加载反馈遵循时延阶梯：`0–300ms` 无闪烁、`300ms–2s` 轻指示、`2–10s` 结构骨架、`15s+` 显示耗时提示与取消/重试入口，严禁无超时的死转圈。
3. **Animation Discipline 动效克制纪律**：
   - 动效仅服务于空间/状态过渡（状态确认 `150ms`、弹层进出 `200–300ms`、高频 hover `<= 200ms`），禁止装饰性循环闪烁；
   - 显式声明过渡属性（**禁用 `transition-all`**），优先动画 `transform`/`opacity`，严格遵循 `@media (prefers-reduced-motion: reduce)`。

---

## 四、五层验证体系与独立 `fe-verifier` 五维走查细则

| 层级 | 执行入口与工具 | 拦截问题类型 | 触发条件 |
| :--- | :--- | :--- | :--- |
| **L1 静态与契约门禁** | `ruff` / `pyright` / `tsc` / `eslint --max-warnings 0` / OpenAPI 同步校验 | 类型错误、格式违规、硬编码色值、前后端契约脱节 | 每次提交 & CI 必跑 |
| **L2 单元与桥接测试** | Python `pytest` + 前端 `vitest` + 桌面壳层单测 + `magpie-check` | 核心逻辑、SQLite 迁移、键盘与原子块状态机、宿主桥接边界 | 每次提交 & CI 必跑 |
| **L3 Storybook 五态巡检** | `make storybook-check` | 活体五态覆盖、Light/Dark 渲染报错、axe 无障碍对比度违规 | 改动 `client/` 必跑 |
| **L4 Playwright 冒烟** | `./scripts/run-smoke.sh`（改动模型/控制面时加跑 `scripts/run-live.sh`） | 路由跳转、表单与快捷键交互、SSE 流式输出、断线恢复、中英文切换 | 改动 `client/` 或 `api/` 必跑 |
| **L5 AI 独立视觉与真机走查** | 独立只读 `fe-verifier` 驱动 **Browser Use** + **macOS Computer Use** | 布局歪斜、留白失衡、英文长词溢出、暗色对比度不足、微交互手感与桌面壳层缺陷 | 所有 UI / 桌面端 PR 必过 |

### L5 前端与桌面端独立验收规程（轻量 Design Jury 五维评分卡）

1. **读写分离铁律**：编码 Agent（`fe-worker`）完成自测后，必须交由**独立只读验收子 Agent（`fe-verifier`，加载 `web-design-guidelines`）**在目标 Worktree 执行验收，严禁自写自批。
2. **五维评审维度**：验收必须逐维核查并给出明确通过/打回结论：
   - **Critic（需求与微交互契合度）**：交互路径、快捷键、边缘态是否完全兑现 Issue 规格；
   - **Brand（语义 Token 与视觉统一性）**：暗/亮双主题对比度、留白节奏、字阶与 Ello 极简呼吸两栏美学一致；
   - **A11y（无障碍与键盘导航）**：Focus ring、键盘 Tab/Esc/方向键、ARIA live region 与 `axe` 零违规；
   - **Copy（中英双语微文案）**：无硬编码单语种、英文长词不撑破按钮或容器、报错文案清晰可操作；
   - **Anti-AI-Slop（工艺克制）**：零死罪样式、无多余装饰边框与堆叠感。
3. **Browser Use 四象限实测（内置 `browser` 子 Agent）**：
   - 使用 `scripts/free-port.py` 分配独占端口启动 Storybook 预览 / `fake-backend`（或临时 `ELLO_HOME` 的 `ello serve`）与前端服务，记录子进程 PID；
   - 真实点击、键入并采集 **`Dark·中文`、`Dark·English`、`Light·中文`、`Light·English`** 四象限及标准（`1440×900`）/ 紧凑（`1024×720`）视口截图；
   - 核验 Console 零报错、Network 零异常，并核对宿主 `BROWSER_HOST_FACTS` 后，按 PID 精准终止临时服务（严禁 `pkill`/`killall`）。
4. **macOS Computer Use 桌面真机实测**：涉及桌面壳层原生窗口、标题栏、红绿灯避让、快捷键或内嵌浏览器宿主能力时，以隔离 `ELLO_HOME` 拉起桌面包，经 `orca computer` 后台读取无障碍树与截图核验，按 PID 清理。

---

## 五、GitHub PR、CI、`dev` 集成与合入 `master`

1. 推送特性分支并通过 `gh pr create --base dev` 创建 PR，正文必须关联 `Closes #<issue-id>`；涉及 UI 的 PR 附上四象限实测证据与五维验收摘要。
2. GitHub Actions CI（Python、Client、Storybook、Playwright Smoke 及桌面壳检查）必须全绿。
3. **分流合入 `dev`**：
   - **普通任务 PR（后端、契约、非核心前端切真/重构）**：独立 Verifier 放行 + CI 全绿后，执行 **`squash merge`** 合入 `dev`，随即删除远端特性分支并执行 `./scripts/wt.sh clean <branch>` 回收 Worktree，解锁下一波并行开发；
   - **核心 UI / 重大新交互 PR**：以 **Draft PR** 提交，待 L1–L5 验收与 CI 全绿后**暂停合并**，由人工亲自把玩审阅并拍板后再合入 `dev`。
4. **最终合入 `master`**：里程碑在 `dev` 上完成全栈联调后，发起 `dev -> master` 总 PR，经人工审阅且 CI 全绿后以 **`rebase`** 方式合入受 Rulesets 保护的 `master`。
