# 工程基础

本文记录 Ello 仓库的目录组织、包边界、技术栈选型、模块组织规范、测试布局与全部校验构建命令。

## 1. 仓库目录布局

```text
ello/
├── Makefile                        # 顶层统一校验、OpenAPI 导出、端到端与桌面构建命令
├── python/                         # Python uv workspace（两个包共享一个 uv.lock）
│   ├── pyproject.toml              # workspace 根：成员、Ruff、Pyright（全局 strict）、pytest 配置
│   ├── uv.lock
│   ├── packages/
│   │   ├── ello-agent/             # 纯 Python 内核包（导入名 ello_agent）
│   │   └── ello/                   # 常驻控制面与 CLI 包（导入名 ello）
│   └── tests/                      # 覆盖两个包的统一测试树（unit / integration / live）
├── client/                         # 前端工程根（pnpm workspace，Node >= 22.18.0）
│   ├── pnpm-workspace.yaml
│   ├── package.json
│   └── packages/
│       ├── app/                    # @ello/app：React 19 Web 与桌面渲染层 SPA
│       └── desktop-electron/       # @ello/desktop-electron：Electron 桌面壳、本地 Token 与 API/CDP 代理
├── integrations/
│   └── magpie/                     # Magpie 模型切换插件（通过 models.json 对接服务）
├── deploy/                         # 常驻部署模板与验收脚本
│   ├── docker/                     # Dockerfile、compose.yaml、compose.langfuse.yaml
│   ├── launchd/                    # macOS launchd plist
│   └── systemd/                    # Linux systemd service
├── scripts/                        # 冒烟、全栈 E2E、live 测试与 worktree 管理脚本
└── docs/                           # 顶层设计、模块设计、SOP 与权威 openapi.json
```

Python 依赖完全收口在 `python/` 的 uv workspace，前端与 Electron 桌面壳依赖收口在 `client/` 的 pnpm workspace，两者不混用。

## 2. 技术栈

### 2.1 Python 后端（`requires-python = ">=3.12,<3.14"`）

| 领域 | 选型 | 用途 |
| --- | --- | --- |
| 运行时与数据校验 | `asyncio`、Pydantic 2（`>=2.12`）、`pydantic-settings` | 异步事件循环、配置/工具参数/HTTP DTO 强类型校验 |
| 模型接入 | 官方 `openai` SDK（`>=2.54,<3`）、`httpx` | 无状态 Responses API 流式调用（关闭 SDK 重试，由内核统一重试） |
| HTTP / SSE / WS 服务 | FastAPI、Starlette、`sse-starlette`、uvicorn | 公开控制面 `/v1/*`（112 条路径 / 151 个操作）、Global/Session SSE、终端/浏览器 WS 与本机 `/internal/v1/*` 桥接 |
| 控制面与正文存储 | 异步 SQLAlchemy 2.0（`sqlite+aiosqlite`）+ Alembic、JSONL v3 | `ello.db` 控制面 29 张表 ORM/UoW/EventBus 与 `DagJsonlSessionStore` 追加式会话正文 |
| CLI 与渠道定时 | Typer、`lark-oapi`、`cronsim` | `ello serve` / `ello token` / Agent 原语 CLI、飞书长连接收发、标准五段 cron 求值 |
| 工具与配置 | `pyyaml`、`ripgrep-bin` | Markdown frontmatter 解析、内置 bundled `rg` |
| 日志与追踪 | Loguru、可选 `ello[tracing]`（OpenTelemetry SDK / Langfuse v4 OTLP） | 结构化 JSON 日志（stdout + 10 MB 轮转文件）、可选单根 Trace 导出与 Scores 客户端 |
| 构建与质量工具 | uv、setuptools、Ruff、Pyright（全局 `strict`）、pytest、pytest-asyncio | 包管理、静态检查、格式化、强类型检查与异步测试 |

### 2.2 前端与桌面端（`client/packages/{app,desktop-electron}`）

| 领域 | 选型 | 用途 |
| --- | --- | --- |
| 应用框架与状态 | React 19、React Router 8（HashRouter）、TypeScript 5.9（严格模式）、TanStack Query 5、Zustand 5 | 单页控制台、服务端缓存同步与本地状态分层 |
| 强类型 API 客户端 | `openapi-typescript`、`openapi-fetch`、`eventsource-parser`、Zod 4 | 从 `docs/openapi.json` 生成 `schema.d.ts`，零漂移对接 `/v1/*` 与 SSE/WS |
| 构建与样式 | Vite 8、Tailwind CSS 4、Radix UI / shadcn、Lucide Icons、Sonner | Web 构建、亮暗语义 token 与可访问基础组件 |
| 内容与专业面板 | Streamdown（`@streamdown/code` Shiki、`@streamdown/cjk`）、TipTap 3、`@xterm/xterm`、`diff` | Markdown/代码高亮、富输入编辑器、内置终端与词级 Diff 视图 |
| 桌面壳 | Electron 40（`@ello/desktop-electron`，TypeScript） | macOS 桌面窗口管理、主进程 API/SSE/CDP 代理、本机 Token 读取与 HostBridge 通道 |
| 质量与测试工具 | ESLint（`--max-warnings 0`）、Prettier、Vitest、Testing Library、axe-core、Storybook 10、Playwright | 静态规则、组件单测、五态 Story 亮暗与 a11y 巡检、Fake 与全栈 E2E |

### 2.3 外围集成与部署

- `integrations/magpie`：纯 JavaScript ESM 模块，使用 Node.js 内置 `node --test` 校验。
- `deploy/`：提供 Docker（含 `compose.langfuse.yaml`）、macOS `launchd` 与 Linux `systemd` 托管模板。

## 3. Python 包结构与依赖边界

Python 工作区包含两个包：`ello-agent` 是纯内核框架，`ello` 是常驻控制面服务与 CLI。两者均由 setuptools 构建，`ello_agent` 绝不导入 `ello`，由 `python/tests/unit/packaging/test_boundaries.py` 强制校验。

```text
python/packages/
├── ello-agent/src/ello_agent/
│   ├── api/                 # create_agent、Agent 公共 API、final_result
│   ├── definition/          # AgentDefinition、AgentDefaults、Markdown loader
│   ├── context/             # ContextManager、MessageSource、Compactor、pruning、tokens
│   ├── loop/                # ReActLoop、RunState
│   ├── models/              # ResolvedModel、responses()、CatalogResolver、RetryPolicy、ScriptedCompletion
│   ├── tools/               # Tool[Args, Output]、ToolContext、ToolRegistry、ToolScheduler、ToolGate、builtin/（14 个内置工具）
│   ├── queue/               # SteerQueue、QueueItem、QueueReceipt
│   ├── tasks/               # TaskRegistry、TaskStatus、TaskResult
│   ├── memory/              # 记忆模型、文件存储与 MemoryIndexSource
│   ├── skills/              # Skill 发现校验与 SkillCatalogSource
│   ├── environment/         # Environment 端口、LocalEnvironment、进程组回收
│   ├── session/             # Session、SessionDeps、JSONL v3 记录、崩溃修补、DagJsonlSessionStore / MemorySessionStore
│   ├── errors/              # 统一异常分类与 A/B/C 五位错误码
│   ├── events.py            # AgentEvent 判别联合（公开模块）
│   ├── messages.py          # Message、ItemMeta、ResponseUsage、UsageTotals、project()
│   ├── images.py            # UserInput 校验、图片格式识别与视图降级
│   ├── library.py           # UserLibrary 与 DirectoryLibrary
│   ├── frontmatter.py       # YAML frontmatter 解析辅助
│   └── runtime.py           # AgentRuntime、EventSink
└── ello/src/ello/
    ├── main.py              # FastAPI create_app()、create_openapi_app() 与 make_lifespan() 入口
    ├── core/                # 跨领域基础设施：runtime.py（AppRuntime）、database.py、errors.py（DomainError）、logging.py、settings.py、lifespan.py、lock.py、supervisor.py、hooks.py、timezone.py、uris.py 等
    ├── middleware/          # 通用 HTTP 中间件：request_context.py、trace_context.py、body_limit.py
    ├── models/              # 按领域拆分的 29 张 SQLAlchemy 2.0 ORM 表（base、enums、bot、browser、connector、inbox、session、swarm、system、workflow、workspace）
    ├── migrations/          # 单一 Alembic 迁移目录（alembic.ini、env.py、versions/0001_initial.py）
    ├── schemas/             # 公共 HTTP Request / Response / Error Pydantic DTO（common、bootstrap、bots、sessions、memory、projects、worktrees、workspace_files、terminals、browser、connectors、inbox、workflows、swarm、harnesses、events、settings、observability）
    ├── api/                 # 薄路由层：deps.py 集中依赖图、errors.py 单一异常出口、auth.py、pagination.py、v1/ 静态公开路由、internal/ 本机 Agent Bridge 路由
    ├── services/            # 领域内聚包（各领域自带 repository.py 与子模块）：bots、memory、sessions、runs、inbox、permissions、swarm、usage、workflows、workspace、browser、connectors、harness、host_bridge、realtime、attachments.py、settings.py
    ├── assembly/            # 环境路径（paths.py）、基础装配（build.py）与桥接辅助（bridges.py）
    ├── config/              # 配置导出转发层（转发 ello.core.settings）
    ├── observability/       # Loguru Trace 上下文关联（context.py、loguru.py）与审计日志（audit.py）
    ├── tracing/             # OpenTelemetry / Langfuse v4 追踪管线、导出健康与 Scores 客户端
    ├── cli/                 # Typer CLI（serve.py、agent_cli.py、swarm_cli.py）
    ├── skills_builtin/      # 内置宿主原语 Skill（ello-memory、ello-inbox、ello-browser、ello-swarm）
    └── devtools/            # 工程命令入口（check、lint、test-live）
```

### 3.1 模块组织与编码约定

- **单向分层与领域内聚**：严格遵守 `api/` → `services/<domain>/` → `models/` & `core/`；路由层不写业务规则，数据访问 `repository.py` 内聚在所属领域服务包内；不为单一实现制造空抽象层。
- **静态路由与集中依赖图**：`api/v1/*.py` 只声明静态 `router = APIRouter(...)`，依赖统一通过 `api/deps.py` 的 `Annotated[..., Depends(...)]` 注入；所有 HTTP 错误统一由 `api/errors.py` 映射。
- **窄公共出口**：每个能力包通过 `__init__.py` 暴露公共接口，调用方不穿透导入私有实现。
- **中文文档与当前术语**：模块、公共类和公共函数使用中文 docstring，说明当前真实行为；注释与文档只用当前术语，不写迁移叙事。
- **异常、类型与日志约束**：
  - 后端全局启用 Pyright `strict` 与 `ruff format`；前端严禁 `as any` / `@ts-ignore` 与硬编码颜色字面量，界面文案支持中英双语。
  - 领域异常继承 `ello.core.errors.DomainError`，共享内核异常位于 `ello_agent.errors`；未知异常在边界收敛为 `InternalError`。
  - 日志统一由 `ello/core/logging.py` 与 `ello/observability/` 配置；两库导入时默认 `logger.disable(...)`，全 sink `diagnose=False`。
- **可测试性**：离线测试使用 `ello_agent.models.ScriptedCompletion` 与 `StaticResolver`；前端单测与 Playwright 冒烟使用严格对齐 `docs/openapi.json` 的 `FakeBackend`。

## 4. 校验、测试与构建命令

### 4.1 顶层 Makefile 命令

| 命令 | 底层执行 | 说明 |
| --- | --- | --- |
| `make check` | `python-check` + `client-check` + `magpie-check` | 全仓离线质量门禁，提交前必跑 |
| `make python-check` | `cd python && uv run check` | Ruff lint + Ruff format `--check` + Pyright strict + `pytest -q` |
| `make openapi` | `cd python && uv run python scripts/export_openapi.py` | 导出控制面 OpenAPI 3.1 Schema 到 `docs/openapi.json` |
| `make client-check` | `pnpm --dir client typecheck` / `lint` / `test` + `@ello/desktop-electron build` + `@ello/app build` | 前端与 Electron 桌面壳类型检查、ESLint、Prettier、Vitest 与生产构建 |
| `make storybook-check` | `pnpm --dir client --filter @ello/app build-storybook` + `verify-storybook` | 构建 Storybook 并自动巡检全部 Story 的亮暗渲染与 a11y |
| `make magpie-check` | `cd integrations/magpie && node --test` | Magpie 插件单元测试 |
| `make app-smoke` | `pnpm --dir client --filter @ello/app e2e` | Web 版对接 `scripts/fake-backend.ts` 的 Playwright Chromium 冒烟测试 |
| `make test-live` | `cd python && uv run test-live` | 调用真实模型的 live 测试（推荐经 `scripts/run-live.sh python` 运行），不纳入 `make check` |
| `make app-live` | `pnpm --dir client --filter @ello/app e2e:live` | 临时 `ELLO_HOME` 下真 `ello serve` + 真实模型的 Playwright E2E，不读写 `~/.ello` |
| `make app-desktop` | `pnpm --dir client --filter @ello/desktop-electron build` + `--filter @ello/app build` | 构建 Electron 桌面壳与渲染层产物 |
| `make langfuse-up` / `langfuse-down` | `docker compose -f deploy/docker/compose.langfuse.yaml up -d / down` | 启停本地 Langfuse v4 开发追踪服务（仅监听 `127.0.0.1:3000`） |

另提供 `./scripts/run-fullstack-smoke.sh`：在独立临时 `ELLO_HOME` 与动态空闲端口上启动真实 Python `AppRuntime`（`ello serve`）+ `@ello/app`，执行零 LLM 费用的全栈 Playwright 冒烟验收。

### 4.2 常用单包开发命令

- **Python**（在 `python/` 目录下）：
  - `uv run lint`：自动修复 Ruff lint 问题并格式化代码；
  - `uv run ello serve`：启动常驻控制面服务；`uv run ello token`：输出当前 `ELLO_HOME` 的 API Token。
- **前端与桌面端**（在 `client/` 目录下或通过 `pnpm --dir client --filter @ello/app`）：
  - `gen:api`：从 `docs/openapi.json` 重新生成 `src/lib/api/schema.d.ts` 并格式化；
  - `dev` / `fake-backend`：启动 Vite 开发服务器与本地模拟后端；
  - `lint:fix` / `format`：修复 ESLint 与 Prettier 格式；
  - `storybook`：启动组件文档与无障碍审查（端口 6006）；
  - `pnpm --dir client desktop:dev`（或 `desktop:dev:mock`）：启动 Electron 桌面开发环境。

## 5. 测试布局

```text
python/tests/
├── unit/                   # 离线单元测试，镜像源码分层组织
│   ├── agent/              # ReActLoop、Context、Compaction、Tools、Queue、Tasks 等
│   ├── api/                # FastAPI 路由、deps、统一异常出口与鉴权
│   ├── assembly/           # Paths 与装配辅助
│   ├── cli/                # serve、agent_cli、swarm_cli
│   ├── config/             # config.toml 与 FileResolver
│   ├── core/               # AppRuntime、Database、DomainError、Lifespan 等
│   ├── environment/        # LocalEnvironment、边界与进程组回收
│   ├── internal_bridge/    # Internal Agent Bridge 路由与单 Run 凭据
│   ├── models/             # ORM 模型与 Alembic 迁移
│   ├── observability/      # Loguru Trace 关联与审计日志
│   ├── packaging/          # 包边界检查（ello_agent 不导入 ello）
│   ├── services/           # 各领域服务与仓储单测
│   ├── session/            # Session、JSONL v3、修补与恢复
│   ├── storage/            # 控制面存储与幂等/并发测试
│   └── tracing/            # OpenTelemetry / Langfuse v4 管线与导出器
├── integration/            # 穿过公共 API 的端到端离线集成测试（控制面、调度、审批、Swarm、Trace 等）
└── live/                   # 真实模型验收测试（仅 make test-live 运行）
```

前端单元测试与 Story 紧邻源码放置（`*.test.ts` / `*.test.tsx` / `*.stories.tsx`）；`client/packages/app/e2e/` 存放 Playwright Fake 冒烟、全栈冒烟（`e2e/live/fullstack.spec.ts`）与真实模型 E2E 用例；`client/packages/desktop-electron/src/*.test.ts` 覆盖 Electron 主进程代理、Token 存储、窗口管理与 HostBridge 客户端。
