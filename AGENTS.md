# Ello 开发约束

## 工作流与设计门禁

- 开工前先阅读[研发与测试 SOP](docs/sop/development-and-qa-sop.md)与[设计文档索引](docs/README.md)。改变公共契约（Agent API、AgentDefinition、事件、错误码、配置字段、HTTP/SSE 接口）或做结构重构前，先与用户逐项对齐确认，再建立 GitHub Issue。
- **前端工程与视觉品质门禁**：不再使用 OpenDesign 静态原型。涉及 UI 新增或改版的任务，必须按 [研发与测试 SOP](docs/sop/development-and-qa-sop.md) 加载对应前端专业 Skill 矩阵（`interface-design`、`gemini-frontend-design`、`frontend-design`、`impeccable`、`ui-ux-pro-max`、`web-design-guidelines`），遵守 Anti-AI-Slop、五态+表单三态与动效克制红线，以 Storybook 活体五态矩阵驱动实现并经独立 `fe-verifier` 五维评分四象限验收；**核心 UI / 重大新交互必须以 Draft PR 暂停合并，等待人工审阅拍板后再合入 `dev`**。
- 发现设计冲突时修改源头文档和实现，不在调用方堆兼容分支；代码改变契约、包结构或命令时，同一 PR 内同步更新对应文档与 `docs/openapi.json`（及前端生成类型）。
- 本地草稿目录 `docs/research/`、`docs/.scratch/`、`docs/implementation/` 与 `design/mockups/` 均已 gitignore，永不提交；不使用 `adr/` 目录。

## 结构

- 依赖方向：Ello 服务 `ello`（或 SDK 嵌入方）→ Session → Agent 公共 API → Agent 内部服务 → 端口（`ModelResolver`、`Environment`、`MessageLog`、`MessageSource`）。具体实现由调用方显式注入，Agent 不读全局状态；包结构见[工程基础](docs/design/engineering.md)。
- 能力包只从 `__init__.py` 导出公共对象。只为有真实调用方的能力建模块、字段和抽象；未实现的能力写明确的 TODO，不写占位接口或伪实现。

## 编码与双语规范

- 模型请求只经 `ello_agent.models` 调用官方 OpenAI Responses SDK。会话保存原始 item 和独立的 `meta`；发送时投影完整历史，使用 `store=false`，按模型配置带回加密推理项。
- 工具继承 `Tool[Args, Output]`：`call` 返回类型化输出，`to_content` 给模型、metadata 给界面；业务失败抛 `ToolError`，配对由 `ToolScheduler` 完成。内置工具一个模块一个，共享代码放在 `builtin/_*.py`，工具模块之间不互相 import。
- 运行局部状态放在状态对象里。IO 一律 async：文件用 `asyncio.to_thread`，子进程用 `asyncio.create_subprocess_exec`。
- 取消只通过 `asyncio.Task.cancel()` 传播；工具调用无论成功、失败或取消都在历史中配对结果。
- 限制类配置用 `-1` 表示不限制；配置模型使用 `frozen=True, extra="forbid"`。
- 对外错误只暴露 `ElloError` 的错误码和安全文案，未知异常包装为 `InternalError`。不深拷贝、冻结或重复校验已由类型和所有权保证的数据。
- Loguru sink 只由 `observability/logging.py` 的 `configure_logging` 配置。
- 前端严禁硬编码颜色字面量（统一走 CSS 语义变量与 `color-mix()`）；新增或修改的界面文案必须支持 `中文 / English` 双语切换。
- Docstring 用中文，只写模块、公共类和公共函数，首句说明行为；注释和文档使用当前术语，不写迁移叙事（legacy、兼容旧逻辑、fallback）。

## 完成条件（五层验证门禁）

- `make check` 全部通过（离线：`python-check` + `client-check` + `magpie-check`），且 `make openapi` 与前端 `gen:api` 零未提交差异。
- 改动模型请求路径、provider 配置、工具、compaction 或 `ello serve` 控制面时，额外经 `scripts/run-live.sh python` 运行对应 live 用例。
- 改动 UI 或桌面端时，必须额外通过：
  1. 新增/改动组件具备完整五态 Story，`make storybook-check` 与 `./scripts/run-smoke.sh` 全绿；
  2. 由独立只读验证子 Agent（`fe-verifier`，加载 `web-design-guidelines`）使用内置 `browser` 子 Agent 完成五维设计评审与 `Dark/Light × 中文/English` 四象限及双视口实测截图（涉及原生桌面窗口壳层时叠加 `orca computer` macOS 真机后台验收）。

## 安全、分支与 PR 规矩

- 主分支为 `master`（受 GitHub Rulesets 保护）。多波次大型迭代通过集成分支 `dev` 推进：通过 `./scripts/wt.sh create <type>/<issue-id>-<slug> dev` 在 `../worktrees/` 隔离开发，经独立 Verifier 与 GitHub Actions CI 全绿后 `squash merge` 合入 `dev`（核心 UI 以 Draft PR 暂停待人工审阅后再合入 `dev`）；最终由 `dev` 向 `master` 提交总 PR，经人工审阅通过后以 `rebase` 合入 `master`（小修小改可直接基于 `master` 提 PR）。不用裸 `git stash`，合入后用 `./scripts/wt.sh clean` 清理。
- commit message 使用 Conventional Commits 前缀（如 `feat: ...`、`fix: ...`、`refactor: ...`、`docs: ...`、`test: ...`、`chore: ...`），不写内部编号或临时路径；**绝不加 `Co-Authored-By` 或任何署名行**。
- 清理临时测试进程必须按记录的 PID 精准 `kill`，严禁 `pkill`/`killall`。
