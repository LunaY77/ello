# Ello Python Workspace

> **Agent 速查卡**
> - **包构成**：单 uv workspace 包含两个包：`ello-agent`（纯内核 `ello_agent`）与 `ello`（Ello 服务端 `ello serve` 与 CLI）。
> - **模型协议**：直连官方 `openai` SDK Responses API（无第三方模型代理层）。
> - **核心入口**：`uv run ello serve`（常驻控制面）、`uv run ello token` / `doctor` / `db` / `config` 及 Agent 原语 CLI。
> - **离线门禁**：`cd python && uv run check`（Ruff lint/format + Pyright strict + pytest）。
> - **关联文档**：[工程基础](../docs/architecture/engineering.md)、[Agent 内核](../docs/kernel/agent-loop.md)、[控制面](../docs/backend/control-plane.md)。

Ello 的 Python 工程采用单个 `uv` workspace，包含两个职责分离的包：

- **`ello-agent`（导入名 `ello_agent`）**：纯 Python Agent 内核，直接基于官方 `openai` SDK 调用 Responses API。包含 ReAct 循环、工具框架与 15 个内置工具、上下文裁剪与压缩、Skill、Agent 定义、会话持久化（JSONL v3）、`Environment` 端口与本机实现。第三方嵌入只需依赖它。
- **`ello`（导入名 `ello`）**：**Ello 服务端（`ello serve`）** 与命令行工具。包含 FastAPI/uvicorn 控制面（`/v1/*` REST、Global Delta SSE、Per-Session SSE、终端/浏览器 WS、本机 Internal Agent Bridge）、36 张表 SQLite（SQLAlchemy 2.0 + Alembic）控制库、4 种执行引擎（Native / Claude / Codex / Agy）、多 Bot / 群聊 / Swarm / 工作项 / 工作流 / 审批收件箱 / 外部渠道连接器、记忆整理、Loguru 结构化日志与可选 OpenTelemetry/Langfuse v4 追踪。

## 快速开始

```bash
cd python
uv sync
uv run check        # Ruff lint、格式化检查、Pyright strict、pytest
```

### 启动 Ello 服务端

```bash
uv run ello serve   # 默认监听 127.0.0.1:8765，读取 $ELLO_HOME/config.toml（缺省 ~/.ello/config.toml）
uv run ello token   # 查看当前 ELLO_HOME 的 HTTP API Bearer Token
uv run ello doctor  # 检查本地环境、配置与依赖健康状态
```

### 在 Python 中直接嵌入 `ello-agent`

模型请求统一走官方 `openai` Responses API。通过 `ModelProfile` 与 `CatalogResolver` 配置模型：

```python
from ello_agent import AgentDefinition, AgentRuntime, create_agent
from ello_agent.models import CatalogResolver, ModelProfile

profile = ModelProfile(
    api_model="gpt-5.4",
    base_url="https://api.openai.com/v1",
    api_key_env="OPENAI_API_KEY",
    context_window=200_000,
    max_output_tokens=16_000,
)
resolver = CatalogResolver(profiles={"default": profile}, roles={"primary": "default"})
agent = create_agent(
    AgentDefinition(name="assistant", prompt="Answer briefly."),
    AgentRuntime(model_resolver=resolver),
)

async for event in agent.stream("hello"):
    ...
result = await agent.run("what did I just say?")
```

需要持久化会话时，通过 `Session` 与 `SessionDeps` 组合会话存储、执行环境与定义目录：

```python
from pathlib import Path

from ello_agent import AgentDefinition
from ello_agent.environment import LocalEnvironment
from ello_agent.session import DagJsonlSessionStore, Session, SessionDeps, fixed_runtime


class Catalog:
    def load(self, ref: str) -> AgentDefinition:
        return AgentDefinition(name=ref, tools=())


deps = SessionDeps(
    DagJsonlSessionStore(Path("sessions")),
    LocalEnvironment,
    Catalog(),
    fixed_runtime(runtime),
)
async with await Session.create(deps, cwd=Path("."), agent="ello") as session:
    await session.run("修好失败的测试")
async with await Session.resume(deps, session.id) as session:
    await session.run("改了哪些文件？")
```

离线测试与演示使用 `ScriptedCompletion` 替代真实模型，无需网络：

```python
from ello_agent.models import ScriptedCompletion, StaticResolver, tool_call


async def script(messages, info):
    if messages[-1].get("type") == "function_call_output":
        yield "done"
    else:
        yield tool_call("read", '{"file_path": "README.md"}')


runtime = AgentRuntime(model_resolver=StaticResolver(ScriptedCompletion(script).resolved()))
```

也可以从 Markdown 定义文件创建 Agent（`create_agent.from_file(path, runtime)`），frontmatter 保存结构化字段，正文为系统提示词：

```markdown
---
name: reviewer
description: Review implementation changes
model: auxiliary            # 角色名或 config.toml 中的命名模型档案
tools: [read, grep, glob]
max_turns: -1               # -1 表示不限制
max_runtime: -1             # 秒；-1 表示不限制
---
你负责审查实现并输出问题列表。
```

## 模型配置

Ello 服务端读取 `$ELLO_HOME/config.toml`（默认 `~/.ello/config.toml`），配置模型使用 `frozen=True, extra="forbid"` 严格校验，未知字段直接报错；完整配置项见 [配置、错误码与可观测性](../docs/operations/config-errors-and-observability.md)。

```toml
primary_model = "gpt-5.4"

[model_retry]
request_max_retries = 3
stream_max_retries = 3
max_delay_ms = 30000

[models."gpt-5.4"]
api_model = "gpt-5.4"
base_url = "https://api.openai.com/v1"
api_key_env = "OPENAI_API_KEY"   # 或 api_key = "..."（明文），二选一
context_window = 200000
max_output_tokens = 16000
reasoning_effort = "medium"      # none | minimal | low | medium | high | xhigh | max | ultra
image_input = true
```

若配置文件包含明文密钥，请设为 `chmod 600`；对同组或其他用户可读时服务会记录警告日志。

## 常用命令

| 命令 | 作用 |
| --- | --- |
| `uv run check` | 完整离线检查（Ruff lint/format + Pyright strict + pytest），与根目录 `make python-check` 一致 |
| `uv run lint` | 自动修复 Ruff lint 问题并格式化代码 |
| `uv run test-live` | 调用真实模型的冒烟测试（推荐经根目录 `scripts/run-live.sh python` 运行） |
| `uv run ello serve` | 启动 Ello 服务端常驻进程 |
| `uv run ello token` | 输出当前 `ELLO_HOME` 的 API Bearer Token |
| `uv run ello doctor` | 诊断本机运行环境、配置与依赖 |
| `uv run ello db ...` / `config ...` | 数据库迁移与配置管理子命令 |

## 目录结构

```text
python/
├── packages/
│   ├── ello-agent/src/ello_agent/
│   │   ├── api/            # create_agent、Agent 公共 API、final_result
│   │   ├── definition/     # AgentDefinition、Markdown 定义加载器
│   │   ├── context/        # ContextManager、MessageSource、压缩与裁剪
│   │   ├── loop/           # ReActLoop、RunState
│   │   ├── models/         # OpenAI Responses SDK 封装、ModelProfile、CatalogResolver、重试、ScriptedCompletion
│   │   ├── tools/          # Tool[Args, Output]、ToolScheduler、ToolGate、builtin/（15 个内置工具）
│   │   ├── queue/          # SteerQueue（运行中插话与排队）
│   │   ├── tasks/          # TaskRegistry（后台子任务管理）
│   │   ├── memory/         # 记忆存储与 MemoryIndexSource
│   │   ├── skills/         # Skill 发现、校验与 SkillCatalogSource
│   │   ├── environment/    # Environment 端口与 LocalEnvironment
│   │   ├── session/        # Session、SessionDeps、DagJsonlSessionStore / MemorySessionStore
│   │   ├── errors/         # 五位字符串错误码与对外安全异常
│   │   └── events.py / messages.py / images.py / library.py / runtime.py
│   └── ello/src/ello/
│       ├── main.py         # FastAPI create_app()、create_openapi_app()、make_lifespan()
│       ├── api/            # 静态 /v1/* 公开路由、/internal/v1/* 本机桥接、deps.py 与统一异常出口
│       ├── core/           # AppRuntime 组合根、Database、DomainError、Lifespan、InstanceLock、Settings
│       ├── middleware/     # 请求上下文、W3C Trace 透传与请求体限制中间件
│       ├── models/         # 36 张 SQLAlchemy 2.0 ORM 表（按领域拆分）
│       ├── migrations/     # Alembic 迁移脚本
│       ├── schemas/        # Pydantic HTTP Request / Response DTO
│       ├── services/       # 领域服务与仓储（bots、bot_groups、sessions、runs、items、inbox、swarm、workflows、connectors、harness、workspace、browser、host_bridge、permissions、memory、realtime、usage）
│       ├── assembly/       # 装配目录布局与桥接适配（Paths、bridges）
│       ├── cli/            # Typer CLI（serve / token / doctor / db / config 及 Agent 原语 CLI）
│       ├── skills_builtin/ # 内置宿主原语 Skill
│       ├── observability/  # Loguru 结构化日志与审计日志
│       ├── tracing/        # OpenTelemetry / Langfuse v4 OTLP 追踪与 Scores 客户端
│       └── devtools/       # check / lint / test-live 脚本入口
└── tests/
    ├── unit/               # 单元测试（含 packaging/ 校验 ello_agent 不导入 ello）
    ├── integration/        # 穿过公共 API 的离线集成测试
    └── live/               # 真实模型测试（默认跳过）
```

更多规范与架构细节见根目录 [AGENTS.md](../AGENTS.md) 与 [文档总览](../docs/README.md)。
