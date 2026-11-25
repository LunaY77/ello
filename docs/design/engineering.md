# 工程基础

本文记录 Ello 仓库的目录组织、包边界、技术栈选型、模块组织规范、测试布局与全部校验构建命令。

## 1. 仓库目录布局

```text
ello-refactor/
├── Makefile                        # 顶层统一校验、端到端与打包命令
├── python/                         # Python uv workspace（两个包共享一个 uv.lock）
│   ├── pyproject.toml              # workspace 根：成员、Ruff、Pyright、pytest 配置
│   ├── uv.lock
│   ├── packages/
│   │   ├── ello-agent/             # 纯 Python 内核包（导入名 ello_agent）
│   │   └── ello/                   # 常驻外壳与 CLI 包（导入名 ello，入口 ello serve / ello token）
│   └── tests/                      # 覆盖两个包的统一测试树（unit / integration / live）
├── client/                         # 前端工程根（pnpm workspace，Node >= 22.18.0）
│   ├── pnpm-workspace.yaml
│   ├── package.json
│   └── packages/
│       └── app/                    # @ello/app：React + Tauri v2 桌面与 Web 控制台
├── integrations/
│   └── magpie/                     # Magpie 模型切换插件（通过 models.json 对接外壳）
├── deploy/                         # 常驻部署模板与验收脚本
│   ├── docker/                     # Dockerfile、compose.yaml、冒烟脚本
│   ├── launchd/                    # macOS launchd plist
│   └── systemd/                    # Linux systemd service
└── docs/                           # 顶层设计、模块设计与工具契约文档
```

Python 依赖完全收口在 `python/` 的 uv workspace，前端与 Tauri 依赖收口在 `client/` 的 pnpm workspace 与 `src-tauri/Cargo.lock`，两者不混用。

## 2. 技术栈

### 2.1 Python 后端（`requires-python = ">=3.12,<3.14"`）

| 领域 | 选型 | 用途 |
| --- | --- | --- |
| 运行时与数据校验 | `asyncio`、Pydantic v2 | 异步事件循环、配置/工具参数/记录强类型校验 |
| 模型接入 | 官方 `openai` SDK（`>=2.54,<3`）、`httpx` | 无状态 Responses API 流式调用（关闭 SDK 重试，由内核统一重试） |
| HTTP / SSE 服务 | Starlette、uvicorn | 外壳本地/远端 REST API、长轮询 `/v1/changes`、SSE 逐字流 |
| 控制面与正文存储 | 标准库 `sqlite3`（WAL 模式）、JSONL v3 | `ello.db` 控制面事务索引与 `SessionStore` 追加式会话正文 |
| 渠道与定时 | `lark-oapi`、`cronsim` | 飞书长连接收发、标准五段 cron 表达式求值 |
| 工具与配置 | `pyyaml`、`ripgrep-bin` | Markdown frontmatter 解析、内置 bundled `rg` |
| 日志与追踪 | Loguru、可选 `ello[tracing]`（OpenTelemetry SDK / OTLP HTTP） | 结构化 JSON 日志（stdout + 10 MB 轮转文件）、可选 Trace 导出 |
| 构建与质量工具 | uv、setuptools、Ruff、Pyright、pytest、pytest-asyncio | 包管理、静态检查、格式化、类型检查与异步测试 |

### 2.2 前端与桌面端（`client/packages/app`）

| 领域 | 选型 | 用途 |
| --- | --- | --- |
| 应用框架与状态 | React 19、React Router 8（HashRouter）、TypeScript（严格模式）、Zustand 5 | 单页控制台、三库状态分层（prefs / shell / ui） |
| 构建与样式 | Vite 8、Tailwind CSS 4、Radix UI / shadcn、Lucide Icons、Sonner | Web 构建、亮暗语义 token 与可访问基础组件 |
| 内容渲染 | Streamdown（`@streamdown/code` Shiki、`@streamdown/cjk`）、`diff` | Markdown / 代码高亮与文件 diff 词级渲染 |
| 桌面壳 | Tauri v2（Rust、`@tauri-apps/api`、notification / opener 插件） | macOS 桌面封装、读取本机 token、系统通知与外链打开 |
| 质量与测试工具 | ESLint、Prettier、Vitest、Testing Library、axe-core、Storybook、Playwright、Cargo test | 静态规则、对比度与可访问性测试、组件文档、E2E 与 Rust 单元测试 |

### 2.3 外围集成与部署

- `integrations/magpie`：纯 JavaScript ESM 模块，使用 Node.js 内置 `node --test` 校验。
- `deploy/`：提供 Docker（含 compose 冒烟测试）、macOS `launchd` 与 Linux `systemd` 三种托管方式，见[部署与运维](../modules/deployment.md)。

## 3. Python 包结构与依赖边界

Python 工作区包含两个包：`ello-agent` 是纯内核框架，`ello` 是常驻外壳。两者均由 setuptools 构建，版本取自各自 `__version__`。`ello_agent` 绝不导入 `ello`，由 `python/tests/unit/packaging/test_boundaries.py` 强制校验。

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
│   ├── session/             # Session、SessionDeps、JSONL v3 记录、崩溃修补、JsonlSessionStore / MemorySessionStore
│   ├── errors/              # 统一异常分类与 A/B/C 五位错误码
│   ├── events.py            # AgentEvent 判别联合（公开模块）
│   ├── messages.py          # Message、ItemMeta、ResponseUsage、UsageTotals、project()
│   ├── images.py            # UserInput 校验、图片格式识别与视图降级
│   ├── library.py           # UserLibrary 与 DirectoryLibrary
│   ├── frontmatter.py       # YAML frontmatter 解析辅助
│   └── runtime.py           # AgentRuntime、EventSink
└── ello/src/ello/
    ├── assembly/            # 装配根（Paths、build、Assembly）
    ├── config/              # 用户级 config.toml 配置模型与 FileResolver
    ├── agents/              # AgentCatalog 与内置定义（ello.md、coder.md、claude-coder.md）
    ├── harness/             # Harness 协议、NativeHarness、ClaudeCodeHarness、RawWriter、孤儿进程组回收
    ├── channels/            # ChannelSource / ChannelSender、AppSender、飞书长连接与 API
    ├── memory/              # MemoryService、后台抽取、FacadeMemory、dream/extract 提示词
    ├── observability/       # Loguru 集中日志配置（logging.py）
    ├── tracing/             # OpenTelemetry Trace 管线与导出器（file / langfuse）
    ├── devtools/            # 工程命令入口（check、lint、test-live）
    ├── serve.py             # CLI 入口（ello serve / ello token）、实例锁、宽限期停机
    ├── shell.py             # Shell 生命周期、健康视图与后台循环编排
    ├── db.py / schema.sql   # 控制面 SQLite WAL（v4）与同事务 changes 触发器
    ├── inbox.py / outbox.py # 事件收件箱去重、逐片发件箱与安静时段
    ├── worker.py            # 门面道与委派道领取、合并窗口、对账与回执
    ├── delegation.py        # Delegate 门面工具
    ├── facade_tools.py      # timer 与 send_message 门面工具
    ├── timers.py            # 跟进、周期日程与系统 dream 调度
    ├── permissions.py       # 原生工具 ToolGate 规则与审批队列执行
    ├── boundary.py          # workspace / full 执行边界与凭证过滤
    ├── attachments.py       # 收件附件校验与落盘
    ├── api.py / delegation_api.py / memory_api.py / proactive_api.py / streams.py
    │                        # Starlette HTTP 路由、长轮询与 SSE 逐字草稿广播
    ├── recovery.py          # 启动前只读记录对账与恢复
    ├── hooks.py / lock.py / timezone.py / title.py
```

### 3.1 模块组织与编码约定

- **窄公共出口**：每个能力包通过 `__init__.py` 暴露公共接口，调用方不穿透导入内部私有文件。
- **能力包分层**：不套用 MVC 模板；按真实职责拆分为领域模型、服务协调、协议端口与外部集成实现，不为形式制造空层。
- **中文文档与注释**：模块、公共类和公共函数使用中文 docstring，说明当前真实行为；注释解释设计理由，不写迁移历史。
- **异常与日志约束**：
  - 共享异常分类位于 `ello_agent.errors`；工具与环境业务失败转为 `outcome="failed"` 的工具消息，未知异常在运行边界收敛为 `InternalError` 并在日志中记录调用栈。
  - 模型请求重试只在内核按 `RetryPolicy` 执行一层，provider SDK 重试关闭。
  - 日志只在 `ello/observability/logging.py` 集中配置；两库在各自 `__init__.py` 中默认 `logger.disable("ello_agent")`、`logger.disable("ello")`，由装配根启用；全 sink `diagnose=False`。
- **可测试性**：离线测试使用 `ello_agent.models.ScriptedCompletion` 与 `StaticResolver`；涉及时间与调度的逻辑注入可控时钟，不依赖真实睡眠等待。

## 4. 校验、测试与构建命令

### 4.1 顶层 Makefile 命令

| 命令 | 底层执行 | 说明 |
| --- | --- | --- |
| `make check` | `python-check` + `client-check` + `magpie-check` | 全仓离线质量门禁，提交前必跑 |
| `make python-check` | `cd python && uv run check` | Ruff lint + Ruff format `--check` + Pyright + `pytest -q` |
| `make client-check` | `pnpm --dir client typecheck` / `lint` / `test` / `--filter @ello/app build` + `cargo test --locked` | 前端类型检查、ESLint、Prettier、Vitest、Web 生产构建与 Tauri Rust 单元测试 |
| `make magpie-check` | `cd integrations/magpie && node --test` | Magpie 插件单元测试 |
| `make test-live` | `cd python && uv run test-live` | 调用配置中真实模型的 live 测试（`ELLO_LIVE_TESTS=1`），不纳入 `make check` |
| `make app-smoke` | `pnpm --dir client --filter @ello/app e2e` | Web 版对接 `scripts/fake-backend.ts` 的 Playwright Chromium 冒烟测试，不调用模型 |
| `make app-live` | `pnpm --dir client --filter @ello/app e2e:live` | 在临时 `ELLO_HOME` 启动真 `ello serve` 与真实模型的 Playwright E2E，不读写 `~/.ello` |
| `make app-desktop` | `pnpm --dir client --filter @ello/app tauri:build` | 构建未签名 macOS 桌面包（`client/packages/app/src-tauri/target/release/bundle/macos/Ello.app`） |

### 4.2 常用单包开发命令

- **Python**（在 `python/` 目录下）：
  - `uv run lint`：自动修复 Ruff lint 问题并格式化代码；
  - `uv run ello serve`：启动常驻外壳；`uv run ello token`：输出当前 `ELLO_HOME` 的 API token。
- **前端 App**（在 `client/` 目录下或通过 `pnpm --dir client --filter @ello/app`）：
  - `dev`：启动 Vite 开发服务器；`fake-backend`：启动本地模拟外壳；
  - `lint:fix` / `format`：修复 ESLint 与格式化；
  - `storybook`：启动组件文档与无障碍审查（端口 6006）；`tauri:dev`：启动桌面开发窗口。

## 5. 测试布局

```text
python/tests/
├── unit/                   # 离线单元测试，按模块分目录
│   ├── agent/              # ReActLoop、Context、Compaction、Tools、Queue、Tasks 等
│   ├── assembly/           # 装配根与 Paths
│   ├── config/             # config.toml 与 FileResolver
│   ├── environment/        # LocalEnvironment、边界与进程组回收
│   ├── memory/             # 记忆存储、索引与抽取服务
│   ├── models/             # Responses 客户端、投影、解析与重试
│   ├── packaging/          # 包边界检查（ello_agent 不导入 ello）
│   ├── session/            # Session、JSONL v3、修补与恢复
│   ├── storage/            # 控制面与外壳存储相关测试
│   └── tracing/            # OpenTelemetry 管线与导出器
├── integration/            # 穿过公共 API 的端到端离线集成测试（外壳、API、委派、审批、恢复等）
└── live/                   # 真实模型验收测试（仅 make test-live 运行）
```

前端测试紧邻源码放置（`*.test.ts` / `*.test.tsx`），另有 `client/packages/app/e2e/` 存放 Playwright 冒烟与 live E2E 用例，以及 `client/packages/app/src-tauri/` 内的 Rust 单元测试。
