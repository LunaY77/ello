# 工程基础

> **Agent 速查卡**
> - **工作区划分**：`python/`（uv workspace：`ello-agent` + `ello`）与 `client/`（pnpm workspace：`@ello/app` + `@ello/desktop-electron`），依赖完全隔离。
> - **核心规模**：36 张 SQLite ORM 表、134 条 OpenAPI 路径（182 个操作）、15 个内置工具、4 种执行引擎、78 个 Storybook 文件。
> - **全仓离线门禁**：`make check`（`python-check` + `client-check` + `magpie-check`），提交前必跑。
> - **契约导出与同步**：`make openapi` 导出 `docs/openapi.json`，`pnpm --dir client --filter @ello/app gen:api` 生成前端类型。
> - **关联文档**：[系统总览](overview.md)、[研发与测试 SOP](../sop/development-and-qa.md)、[Python 入口](../../python/README.md)、[Client 入口](../../client/README.md)。

本文记录 Ello 仓库的目录组织、技术栈选型、Python 与前端包边界、测试分层以及全部校验构建命令。

---

## 1. 仓库目录布局

```text
ello/
├── Makefile                        # 顶层统一校验、OpenAPI 导出、E2E 与桌面端构建命令
├── AGENTS.md                       # 仓库编码约束与提交流程
├── DESIGN.md                       # 桌面端视觉、语义 Token、组件交互与验收规范
├── python/                         # Python uv workspace（两个包共享一个 uv.lock）
│   ├── pyproject.toml              # workspace 根：Ruff、Pyright（全局 strict）、pytest 配置
│   ├── uv.lock
│   ├── packages/
│   │   ├── ello-agent/             # 纯 Python Agent 内核包（导入名 ello_agent）
│   │   └── ello/                   # Ello 服务端与 CLI 包（导入名 ello）
│   └── tests/                      # 覆盖两个包的统一测试树（unit / integration / live）
├── client/                         # 前端工程根（pnpm workspace，Node >= 22.18.0）
│   ├── pnpm-workspace.yaml
│   ├── package.json
│   └── packages/
│       ├── app/                    # @ello/app：React 19 Web 与桌面端渲染层
│       └── desktop-electron/       # @ello/desktop-electron：桌面端壳（Desktop）
├── integrations/
│   └── magpie/                     # Magpie 模型切换插件（通过 models.json 对接服务端）
├── deploy/                         # 常驻部署模板
│   ├── docker/                     # Dockerfile、compose.yaml、compose.langfuse.yaml
│   ├── launchd/                    # macOS launchd plist
│   └── systemd/                    # Linux systemd service
├── scripts/                        # 冒烟测试、全栈 E2E、真实模型测试与 worktree 管理脚本
└── docs/                           # 架构、内核、后端、前端、运维、SOP 文档与 openapi.json
```

---

## 2. 技术栈

### 2.1 Python 后端（`requires-python = ">=3.12,<3.14"`）

| 领域 | 选型 | 用途 |
| --- | --- | --- |
| 运行时与数据校验 | `asyncio`、Pydantic 2（`>=2.12.5`）、`pydantic-settings` | 异步事件循环、配置/工具参数/HTTP DTO 强类型校验 |
| 模型接入 | 官方 `openai` SDK（`>=2.54,<3`）、`httpx` | 无状态 Responses API 流式调用（关闭 SDK 重试，由内核统一重试） |
| HTTP / SSE / WS 服务 | FastAPI、Starlette、`sse-starlette`、uvicorn | 公开控制面 `/v1/*`（134 条路径 / 182 个操作）、Global Delta SSE（`/v1/events/stream` + `/v1/events/changes`）、单会话 SSE、终端/浏览器 WS 与本机 `/internal/v1/*` 桥接 |
| 控制面与正文存储 | 异步 SQLAlchemy 2.0（`sqlite+aiosqlite`）+ Alembic、JSONL v4 | `ello.db` 36 张 ORM 表管理与 `DagJsonlSessionStore`（`<session_id>.v4.jsonl`）追加式会话正文 |
| CLI 与渠道定时 | Typer、`lark-oapi`、`cronsim` | `ello serve` / `token` / `doctor` / `db` / `config` 与 Agent 原语 CLI、飞书长连接、五段 cron 求值 |
| 工具与配置 | `pyyaml`、`python-frontmatter`、`ripgrep-bin`、`tiktoken`、`filelock`、`psutil`、`tenacity` | Markdown frontmatter 解析、内置 `rg`、Token 计数、文件锁与进程组管理 |
| 日志与追踪 | Loguru、可选 `ello[tracing]`（OpenTelemetry SDK / Langfuse v4 OTLP） | 结构化 JSON 日志（stdout + 10 MB 轮转文件）、可选单根 Trace 导出与 Scores 客户端 |
| 构建与质量工具 | uv、setuptools、Ruff、Pyright（全局 `strict`）、pytest、pytest-asyncio | 包管理、静态检查、格式化、强类型检查与异步测试 |

### 2.2 前端与桌面端壳（`client/packages/{app,desktop-electron}`）

| 领域 | 选型 | 用途 |
| --- | --- | --- |
| 应用框架与状态 | React 19、React Router 8（HashRouter）、TypeScript 5.9（严格模式）、TanStack Query 5、Zustand 5 | 单页控制台、服务端缓存同步与本地状态分层 |
| 强类型 API 客户端 | `openapi-typescript`、`openapi-fetch`、`eventsource-parser`、Zod 4 | 从 `docs/openapi.json` 生成 `schema.d.ts`，零漂移对接 `/v1/*` 与 Global/Session SSE |
| 构建与样式 | Vite 8、Tailwind CSS 4、Radix UI、Lucide Icons、Sonner | Web 构建、亮/暗语义 Token 与无障碍基础组件 |
| 内容与专业面板 | Streamdown（`@streamdown/code`、`@streamdown/cjk`）、TipTap 3、`@xterm/xterm`、`@tanstack/react-virtual`、`diff` | Markdown/代码高亮、富输入编辑器、内置终端、虚拟滚动与词级 Diff 视图 |
| 桌面端壳（Desktop） | Electron 40（`@ello/desktop-electron`，TypeScript） | 原生窗口管理、内置 `WebContentsView` 浏览器、主进程受控 API/SSE/CDP 代理、本机 Token 读取与 HostBridge |
| 质量与测试工具 | ESLint（`--max-warnings 0`）、Prettier、Vitest、Testing Library、axe-core、Storybook 10、Playwright | 静态规则、组件单测、双主题与 a11y 巡检、离线冒烟与全栈 E2E |

### 2.3 外围集成与部署

- `integrations/magpie`：纯 JavaScript ESM 模块，使用 Node.js 内置 `node --test` 运行测试。
- `deploy/`：提供 Docker（含 `compose.langfuse.yaml`）、macOS `launchd` 与 Linux `systemd` 托管模板。

---

## 3. Python 包结构与模块约定

Python 工作区包含 `ello-agent`（纯内核）与 `ello`（Ello 服务端与 CLI）两个包，均使用 setuptools 构建。`ello_agent` 绝不导入 `ello`，由 `python/tests/unit/packaging/test_boundaries.py` 强制校验。

```text
python/packages/
├── ello-agent/src/ello_agent/
│   ├── api/                 # create_agent、Agent 公共 API、final_result
│   ├── definition/          # AgentDefinition、AgentDefaults、Markdown 定义加载器
│   ├── context/             # ContextManager、MessageSource、压缩与裁剪、Token 估算
│   ├── loop/                # ReActLoop、RunState
│   ├── models/              # OpenAI Responses SDK 封装、ModelProfile、CatalogResolver、FileModelResolver、重试、ScriptedCompletion
│   ├── tools/               # Tool[Args, Output]、ToolContext、ToolRegistry、ToolScheduler、ToolGate、builtin/（15 个内置工具）
│   ├── queue/               # SteerQueue、QueueItem、QueueReceipt
│   ├── tasks/               # TaskRegistry、TaskStatus、TaskResult
│   ├── memory/              # 记忆模型、文件存储与 MemoryIndexSource
│   ├── skills/              # Skill 发现校验与 SkillCatalogSource
│   ├── environment/         # Environment 端口、LocalEnvironment、进程组回收
│   ├── session/             # Session、SessionDeps、JSONL v4（<session_id>.v4.jsonl）记录、崩溃修补、DagJsonlSessionStore / MemorySessionStore
│   ├── errors/              # 统一异常分类与 A/B/C 五位错误码
│   └── events.py / messages.py / images.py / library.py / frontmatter.py / runtime.py
└── ello/src/ello/
    ├── main.py              # FastAPI create_app()、create_openapi_app()、make_lifespan()
    ├── core/                # AppRuntime、Database、DomainError、Logging、Settings、Lifespan、InstanceLock、Supervisor、Hooks、Timezone、URIs
    ├── middleware/          # request_context.py、trace_context.py、body_limit.py
    ├── models/              # 36 张 SQLAlchemy 2.0 ORM 表（bot、bot_group、browser、connector、inbox、session、swarm、system、work_item、workflow、workspace）
    ├── migrations/          # Alembic 迁移目录（alembic.ini、env.py、versions/）
    ├── schemas/             # 公共 HTTP Request / Response / Error Pydantic DTO
    ├── api/                 # deps.py 集中依赖图、errors.py 单一异常出口、auth.py、pagination.py、v1/ 静态公开路由、internal/ 本机桥接路由
    ├── services/            # 领域内聚包（自带 repository.py）：bots、bot_groups、sessions、runs、items、inbox、swarm、workflows、connectors、harness、workspace、browser、host_bridge、permissions、memory、realtime、usage、attachments.py、settings.py
    ├── assembly/            # ELLO_HOME 路径（paths.py）、基础装配（build.py）与桥接辅助（bridges.py）
    ├── config/              # 配置导出转发层
    ├── observability/       # Loguru Trace 上下文关联与审计日志
    ├── tracing/             # OpenTelemetry / Langfuse v4 追踪管线、导出健康与 Scores 客户端
    ├── cli/                 # Typer CLI（serve.py、agent_cli.py、swarm_cli.py）
    ├── skills_builtin/      # 内置宿主原语 Skill（ello-memory、ello-inbox、ello-browser、ello-swarm）
    └── devtools/            # 工程脚本入口（check、lint、test-live）
```

核心工程约定：
- **单向分层与领域内聚**：遵守 `api/` → `services/<domain>/` → `models/` & `core/`；路由层不写业务规则，数据访问 `repository.py` 内聚在所属领域服务包内。
- **静态路由与窄公共出口**：`api/v1/*.py` 只声明静态 `router = APIRouter(...)`，依赖经 `api/deps.py` 注入；能力包通过 `__init__.py` 暴露公共接口。
- **强类型与可测试性**：后端全局启用 Pyright `strict` 与 `ruff format`；前端禁止 `as any` / `@ts-ignore` 与颜色字面量，离线测试使用 `ScriptedCompletion`（后端）与对齐 `docs/openapi.json` 的本地假后端 `FakeBackend`（前端）。

---

## 4. 校验、测试与构建命令

### 4.1 顶层 `Makefile` 命令

| 命令 | 底层执行 | 说明 |
| --- | --- | --- |
| `make check` | `python-check` + `client-check` + `magpie-check` | 全仓离线质量门禁，提交前必跑 |
| `make python-check` | `cd python && uv run check` | Ruff lint + Ruff format `--check` + Pyright strict + `pytest` |
| `make openapi` | `cd python && uv run python scripts/export_openapi.py` | 导出控制面 OpenAPI 3.1 Schema 到 `docs/openapi.json` |
| `make client-check` | `pnpm --dir client typecheck` / `lint` / `test` + `@ello/desktop-electron build` + `@ello/app build` | 前端与桌面端壳类型检查、ESLint、Prettier、Vitest 与生产构建 |
| `make storybook-check` | `pnpm --dir client --filter @ello/app build-storybook` + `verify-storybook` | 构建 Storybook 并自动巡检全部 78 个 Story 文件的亮/暗渲染与 a11y |
| `make magpie-check` | `cd integrations/magpie && node --test` | Magpie 插件单元测试 |
| `make app-smoke` | `pnpm --dir client --filter @ello/app e2e` | Web 端对接本地假后端（`scripts/fake-backend.ts`）的 Playwright 冒烟测试 |
| `./scripts/run-smoke.sh` | 动态空闲端口 + `fake-backend` + Playwright | 多 worktree 并行安全的离线 Playwright 冒烟测试 |
| `./scripts/run-fullstack-smoke.sh` | 临时 `ELLO_HOME` + 动态空闲端口 + 真 `ello serve` + `@ello/app` | 零模型费用、对接真实后端控制面的全栈 Playwright 冒烟验收 |
| `make test-live` | `cd python && uv run test-live` | 调用真实模型的 live 测试（推荐经 `scripts/run-live.sh python` 运行） |
| `make app-live` | `pnpm --dir client --filter @ello/app e2e:live` | 临时 `ELLO_HOME` 下真实 `ello serve` + 真实模型的 Playwright E2E，不读写 `~/.ello` |
| `make app-desktop` | `pnpm --dir client --filter @ello/desktop-electron build` + `--filter @ello/app build` | 构建桌面端壳（Desktop）与渲染层产物 |
| `make langfuse-up` / `langfuse-down` | `docker compose -f deploy/docker/compose.langfuse.yaml up -d / down` | 启停本地 Langfuse v4 开发追踪服务（仅监听 `127.0.0.1:3000`） |

> 本表是全仓常用开发、校验与测试命令的唯一完整参考；日常真模型验收可统一通过 `./scripts/run-live.sh python | app-live` 加载 `.env.live` 执行。

### 4.2 常用单包开发命令

- **Python**（在 `python/` 目录下）：
  - `uv run lint`：自动修复 Ruff lint 问题并格式化代码；
  - `uv run ello serve`：启动 Ello 服务端；
  - `uv run ello token` / `uv run ello doctor`：查看 API Token 与检查本地运行环境。
- **前端与桌面端**（在 `client/` 目录下或通过 `pnpm --dir client --filter @ello/app`）：
  - `gen:api`：从 `docs/openapi.json` 重新生成 `src/lib/api/schema.d.ts` 并格式化；
  - `dev` / `fake-backend`：启动 Vite 开发服务器与本地假后端；
  - `lint:fix` / `format`：修复 ESLint 与 Prettier 格式；
  - `storybook`：启动组件 Storybook（端口 6006）；
  - `pnpm --dir client desktop:dev`（或 `desktop:dev:mock`）：启动桌面端壳（Desktop）开发环境。

---

## 5. 测试布局

```text
python/tests/
├── unit/                   # 离线单元测试，镜像源码分层组织
│   ├── agent/              # ReActLoop、Context、Compaction、Tools、Queue、Tasks 等
│   ├── api/                # FastAPI 路由、deps、统一异常出口与鉴权
│   ├── assembly/           # Paths 与装配辅助
│   ├── cli/                # serve、agent_cli、swarm_cli
│   ├── config/             # config.toml 与 FileModelResolver
│   ├── core/               # AppRuntime、Database、DomainError、Lifespan 等
│   ├── environment/        # LocalEnvironment、边界与进程组回收
│   ├── internal_bridge/    # Internal Agent Bridge 路由与单 Run 凭据
│   ├── models/             # ORM 模型与 Alembic 迁移
│   ├── observability/      # Loguru Trace 关联与审计日志
│   ├── packaging/          # 包边界检查（ello_agent 不导入 ello）
│   ├── services/           # 各领域服务与仓储单测
│   ├── session/            # Session、JSONL v4、修补与恢复
│   ├── storage/            # 控制面存储与幂等/并发测试
│   └── tracing/            # OpenTelemetry / Langfuse v4 管线与导出器
├── integration/            # 穿过公共 API 的端到端离线集成测试
└── live/                   # 真实模型验收测试（仅 make test-live 运行）
```

前端单元测试与 Story 紧邻源码放置（`*.test.ts` / `*.test.tsx` / `*.stories.tsx`）；`client/packages/app/e2e/` 存放 7 份离线 Playwright 冒烟 spec 与 `e2e/live/` 下 7 份真实服务端全栈 E2E spec；`client/packages/desktop-electron/src/*.test.ts` 覆盖桌面端壳主进程代理、Token 存储、窗口管理与 HostBridge 客户端。
