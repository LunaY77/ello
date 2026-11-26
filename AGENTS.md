# Ello 开发约束

## 工作流

- 先从[设计文档索引](docs/README.md)找到所属模块的设计文档；改变公共契约（Agent API、AgentDefinition、事件、错误码、配置字段）或做大的重构前，先和用户逐项确认（grill），确认前不改代码。
- 发现设计冲突时修改源头文档和实现，不在调用方堆兼容分支；代码改变契约、包结构或命令时，同一改动内更新对应设计文档。
- `docs/implementation/` 是本地实施记录，不提交。

## 结构

- 依赖方向：Ello 服务 `ello`（或 SDK 嵌入方）→ Session → Agent 公共 API → Agent 内部服务 → 端口（`ModelResolver`、`Environment`、`MessageLog`、`MessageSource`）。具体实现由调用方显式注入，Agent 不读全局状态；包结构见[工程基础](docs/design/engineering.md)。
- 能力包只从 `__init__.py` 导出公共对象。只为有真实调用方的能力建模块、字段和抽象；未实现的能力写明确的 TODO，不写占位接口或伪实现。

## 编码

- 模型请求只经 `ello_agent.models` 调用官方 OpenAI Responses SDK。会话保存原始 item 和独立的 `meta`；发送时投影完整历史，使用 `store=false`，按模型配置带回加密推理项。
- 工具继承 `Tool[Args, Output]`：`call` 返回类型化输出，`to_content` 给模型、metadata 给界面；业务失败抛 `ToolError`，配对由 `ToolScheduler` 完成。内置工具一个模块一个，共享代码放在 `builtin/_*.py`，工具模块之间不互相 import。
- 运行局部状态放在状态对象里。IO 一律 async：文件用 `asyncio.to_thread`，子进程用 `asyncio.create_subprocess_exec`。
- 取消只通过 `asyncio.Task.cancel()` 传播；工具调用无论成功、失败或取消都在历史中配对结果。
- 限制类配置用 `-1` 表示不限制；配置模型使用 `frozen=True, extra="forbid"`。
- 对外错误只暴露 `ElloError` 的错误码和安全文案，未知异常包装为 `InternalError`。不深拷贝、冻结或重复校验已由类型和所有权保证的数据。
- Loguru sink 只由 `observability/logging.py` 的 `configure_logging` 配置。
- Docstring 用中文，只写模块、公共类和公共函数，首句说明行为；注释和文档使用当前术语，不写迁移叙事（legacy、兼容旧逻辑、fallback）。

## 完成条件

- `make check` 全部通过（离线：`python-check` + `client-check` + `magpie-check`）。改动模型请求路径、provider 配置、工具、compaction 或 `ello serve` 控制面时，额外经 `scripts/run-live.sh python` 运行对应 live 用例；改动 UI 时额外通过 `make storybook-check` 与 `scripts/run-smoke.sh`。

## 安全与 Git 规矩

- 合入 `master` 使用 rebase + `git merge --ff-only`，不用 merge commit，不用裸 `git stash`。
- commit message 使用 Conventional Commits 前缀加中文描述（如 `feat: ...`、`fix: ...`、`refactor: ...`、`docs: ...`、`test: ...`、`chore: ...`），不写工作包编号、决策编号或文档路径；**绝不加 `Co-Authored-By` 或任何署名行**。

- 清理临时测试进程必须按 PID 精准 `kill`，严禁 `pkill`/`killall`。
