# Ello 开发约束

> **Agent 速查卡**
> - **适用范围**：全仓所有代码、文档、契约与测试改动。
> - **核心原则**：依赖单向、契约同步、术语统一（Ello 服务端 `ello serve` / 本地假后端 `fake-backend` / 桌面端壳 Desktop）。
> - **必跑门禁**：`make check`、`make openapi` + 前端 `gen:api` 零漂移；UI 改动补跑 `make storybook-check` 与 `./scripts/run-smoke.sh`。
> - **分支与提交**：在隔离 worktree 开发，Conventional Commits，绝不加 `Co-Authored-By`。
> - **关联文档**：[研发与测试 SOP](docs/sop/development-and-qa.md)、[文档导航](docs/README.md)、[DESIGN.md](DESIGN.md)。

## 工作流与设计门禁

- 开工前先阅读 [研发与测试 SOP](docs/sop/development-and-qa.md) 与 [文档总览](docs/README.md)。改动公共契约（Agent API、`AgentDefinition`、事件、错误码、配置字段、HTTP/SSE 接口）或做结构重构前，先与负责人对齐确认并建立 GitHub Issue。
- **前端工程与视觉质量门禁**：涉及 UI 新增或改版的任务，严格遵守 [DESIGN.md](DESIGN.md) 中的语义 Token、交互约束与无障碍标准，为新增或改动组件补齐五态 Storybook 用例（Default / Empty / Loading / Error / Overflow），并经独立只读前端视觉验收角色完成双主题、中英双语与双视口实测；**核心 UI 或重大新交互必须以 Draft PR 暂停合并，等待人工审阅确认后再合入 `dev`**。
- 发现设计冲突时直接修改源头文档和实现，不在调用方堆兼容分支；代码改变契约、包结构或命令时，在同一 PR 内同步更新对应文档、`docs/openapi.json` 及前端生成类型。
- 本地草稿目录 `docs/research/`、`docs/.scratch/`、`docs/implementation/` 与 `design/mockups/` 均已写入 `.gitignore`，绝不提交；不使用 `adr/` 目录。

## 架构与包边界

- 依赖严格单向流动：前端（`@ello/app` + `@ello/desktop-electron`）→ HTTP/SSE/WS → Ello 服务端（`ello`）→ Session → Agent 公共 API → Agent 内部服务 → 端口（`ModelResolver`、`Environment`、`MessageLog`、`MessageSource`）。具体实现由调用方显式注入，内核不读全局状态；包结构详见 [工程基础](docs/architecture/engineering.md)。
- `ello_agent` 绝不导入 `ello`（由 `python/tests/unit/packaging/test_boundaries.py` 强制守护）。
- 能力包只从 `__init__.py` 导出公共对象。只为有真实调用方的能力建模块、字段和抽象；未实现的能力写明 TODO，不写占位接口或空壳实现。

## 编码与双语规范

- 模型请求只经 `ello_agent.models` 调用官方 OpenAI Responses SDK（关闭 SDK 内置重试，由内核统一重试）。会话保存原始 item 和独立 `meta`；发送时投影完整历史，使用 `store=false`，按模型配置带回加密推理项。
- 工具继承 `Tool[Args, Output]`：`call` 返回类型化输出，`to_content` 给模型、`metadata` 给界面；业务失败抛 `ToolError`，结果配对由 `ToolScheduler` 完成。内置工具每个独立一个模块，共享代码放在 `builtin/_*.py`，工具模块之间不互相 import。
- 运行局部状态放在状态对象内。IO 一律 async：文件用 `asyncio.to_thread`，子进程用 `asyncio.create_subprocess_exec`。
- 取消只通过 `asyncio.Task.cancel()` 传播；工具调用无论成功、失败或取消都在历史中配对结果。
- 限制类配置用 `-1` 表示不限制；配置模型使用 `frozen=True, extra="forbid"`。
- 对外错误只暴露 `DomainError` / `ElloError` 的错误码和安全文案，未知异常包装为 `InternalError`。不深拷贝、冻结或重复校验已由类型和所有权保证的数据。
- Loguru sink 只由 `ello/core/logging.py` 与 `ello/observability/` 统一配置，全 sink 固定 `diagnose=False`。
- 前端严禁硬编码颜色字面量（统一使用 `src/index.css` 语义 CSS 变量与 `color-mix()`）；所有新增或修改的界面文案必须支持 `中文 / English` 双语切换。
- Docstring 使用中文，只写模块、公共类和公共函数，首句说明行为；注释和文档使用当前真实术语，不写迁移叙事或历史兼容故事。

## 完成条件（五层验证门禁）

- `make check` 全部通过（离线：`python-check` + `client-check` + `magpie-check`），且 `make openapi` 与前端 `gen:api` 零未提交差异。
- 改动模型请求路径、模型配置、工具、压缩（compaction）或 Ello 服务端控制面时，额外经 `scripts/run-live.sh python` 运行对应 live 用例；改动前后端接口契约时加跑 `./scripts/run-fullstack-smoke.sh` 验证真实控制面联调。
- 改动 UI 或桌面端壳（Desktop）时，必须额外通过：
  1. 新增或改动组件具备完整五态 Story，`make storybook-check`、`./scripts/run-smoke.sh` 与 `./scripts/run-fullstack-smoke.sh`（涉及真实契约时）全绿；
  2. 由独立只读前端视觉验收角色完成设计走查，以及 `Dark/Light × 中文/English` 四象限与双视口实测截图（涉及原生桌面窗口或内嵌浏览器时在 Orca 环境下叠加 `orca computer` 后台验收，通用本地环境直接启动桌面端实测）。

## 安全、分支与 PR 规矩

- 主分支为 `master`（受 GitHub Rulesets 保护）。多波次迭代通过集成分支 `dev` 推进：使用 `./scripts/wt.sh create <type>/<issue-id>-<slug> dev` 在 `../worktrees/` 隔离开发，经独立审查与 GitHub Actions CI 全绿后以 `squash merge` 合入 `dev`（核心 UI 以 Draft PR 暂停，待人工审阅确认后再合入 `dev`）；里程碑完成后由 `dev` 向 `master` 提总 PR，经人工审阅通过后以 `rebase` 合入 `master`（小修小改可直接基于 `master` 提 PR）。不用裸 `git stash`，合入后用 `./scripts/wt.sh clean` 清理。
- commit message 使用 Conventional Commits 前缀（如 `feat: ...`、`fix: ...`、`refactor: ...`、`docs: ...`、`test: ...`、`chore: ...`），不写内部编号或临时路径；**绝不加 `Co-Authored-By` 或任何署名行**。
- 清理临时测试进程必须按记录的 PID 精准 `kill`，严禁使用 `pkill` / `killall`。
