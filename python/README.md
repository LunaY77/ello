# Ello Python Workspace

> **Agent 速查卡**
> - **包构成**：单 `uv` workspace 包含两个包：`ello-agent`（纯内核 `ello_agent`）与 `ello`（Ello 服务端 `ello serve` 与 CLI）。
> - **模型协议**：直连官方 `openai` SDK Responses API（无第三方模型代理层）。
> - **核心入口**：`uv run ello serve`（常驻控制面）、`uv run ello token` / `doctor` / `db` / `config` 及 Agent 原语 CLI。
> - **离线门禁**：`cd python && uv run check`（Ruff lint/format + Pyright strict + pytest）。
> - **关联文档**：[本地快速上手与排障](../docs/guides/getting-started-and-troubleshooting.md) · [工程规范](../docs/architecture/engineering.md) · [Agent 内核](../docs/kernel/agent-loop.md) · [控制面](../docs/backend/control-plane.md)

Ello 的 Python 工程采用单个 `uv` workspace，包含两个职责分离的包：

- **`ello-agent`（导入名 `ello_agent`）**：纯 Python Agent 内核，直接基于官方 `openai` SDK 调用 Responses API。包含 ReAct 循环、工具框架与 15 个内置工具、上下文裁剪与压缩、Skill、Agent 定义、会话持久化（JSONL v4，`<session_id>.v4.jsonl`）、`Environment` 端口与本机实现。第三方嵌入只需依赖它。
- **`ello`（导入名 `ello`）**：**Ello 服务端（`ello serve`）** 与命令行工具。包含 FastAPI/uvicorn 控制面（`/v1/*` REST、Global Delta SSE、Per-Session SSE、终端/浏览器 WS、本机 Internal Agent Bridge）、36 张表 SQLite（SQLAlchemy 2.0 + Alembic）控制库、4 种执行引擎（Native / Claude / Codex / Agy）、多 Bot / 群聊 / Swarm / 工作项 / 工作流 / 审批收件箱 / 外部渠道连接器、记忆整理、Loguru 结构化日志与可选 OpenTelemetry/Langfuse v4 追踪。

## 快速开始

```bash
cd python
uv sync
uv run check        # Ruff lint/format + Pyright strict + pytest
uv run ello doctor  # 检查本地环境、配置与依赖健康状态
uv run ello serve   # 默认监听 127.0.0.1:8765，读取 $ELLO_HOME/config.toml
uv run ello token   # 查看当前 ELLO_HOME 的 HTTP API Bearer Token
```

完整 5 分钟上手、隔离 `ELLO_HOME` 联调与 Top 10 排障见 [本地快速上手与排障](../docs/guides/getting-started-and-troubleshooting.md)。

## 在 Python 中直接嵌入 `ello-agent`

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

## 模型配置（`$ELLO_HOME/config.toml`）

Ello 服务端读取 `$ELLO_HOME/config.toml`（默认 `~/.ello/config.toml`），所有配置模型启用 `frozen=True, extra="forbid"`，未知或废弃键（如旧版 `primary_model`）会直接拒绝启动：

```toml
[models]
source = "config"

[models.profiles."gpt-5.4"]
api_model = "gpt-5.4"
base_url = "https://api.openai.com/v1"
api_key_env = "OPENAI_API_KEY"   # 或 api_key = "..."（明文），二选一
context_window = 200000
max_output_tokens = 16000
reasoning_effort = "medium"      # none | minimal | low | medium | high | xhigh | max | ultra
image_input = true

[models.roles]
primary = "gpt-5.4"

[model_retry]
request_max_retries = 3
stream_max_retries = 3
max_delay_ms = 30000
```

若配置文件包含明文密钥，请设为 `chmod 600`。完整 19 个配置节与环境变量覆盖见 [配置、错误码与可观测性](../docs/operations/config-errors-and-observability.md)。

## 高频命令速查

| 命令 | 作用 |
| :--- | :--- |
| `uv run check` | 完整离线门禁（Ruff + Pyright strict + pytest），与根目录 `make python-check` 一致 |
| `uv run lint` | 自动修复 Ruff lint 问题并格式化代码 |
| `uv run ello serve` / `token` / `doctor` | 启动控制面、查看 Bearer Token、检查本机环境与配置 |
| `uv run test-live` | 调用真实模型的冒烟测试（推荐经 `scripts/run-live.sh python` 运行） |

完整仓库目录结构、工程边界与更多研发命令见 [工程规范](../docs/architecture/engineering.md) 与 [文档总览](../docs/README.md)。
