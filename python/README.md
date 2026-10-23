# Ello Python workspace

Ello 的 Python 部分，一个 uv workspace、两个包：

- `ello-agent`（`ello_agent`）：Agent 框架，直接用 LiteLLM 请求模型。ReAct 循环、工具框架与内置 coding 工具、上下文与压缩、skill、Agent 定义、会话记录、Environment 端口与本机实现。嵌入方只依赖它。
- `ello`（`ello`）：harness。多会话宿主（`ello.runtime`）、协议 v1、传输、装配根与 Profile、SQLite 状态库、daemon 与进程入口 `ello-server`。

`ello-server` 以本机 daemon（`ello-server daemon`、`ello-server serve`）的形式运行，Client 经协议 v1 连接；非交互入口是 TS Client 的 `ello -p`。

## 快速开始

```bash
cd python
uv sync
uv run check        # lint、格式、pyright、pytest、协议生成物漂移检查
```

在代码中创建并运行 Agent。模型请求直接走 LiteLLM：任何 LiteLLM 模型名（`provider/model`）都能用，凭据来自 provider 的默认环境变量。

```python
from ello_agent import AgentDefinition, AgentRuntime, create_agent
from ello_agent.models import CatalogResolver

resolver = CatalogResolver(profiles={}, roles={"primary": "anthropic/claude-sonnet-5"})
agent = create_agent(AgentDefinition(name="assistant", prompt="Answer briefly."), AgentRuntime(model_resolver=resolver))

async for event in agent.stream("hello"):
    ...
result = await agent.run("what did I just say?")
```

用 `~/.ello/config.toml` 中的命名档案时，从配置构造同一个解析器：

```python
from pathlib import Path

from ello.config import ElloConfig

config = ElloConfig.load(Path.home() / ".ello/config.toml")
runtime = AgentRuntime(
    model_resolver=CatalogResolver(config.models, config.roles), retry=config.model_retry, compaction=config.context
)
```

持久化的会话由 `Session` 装配执行环境、定义目录与会话存储：

```python
from ello_agent import BuiltinCatalog
from ello_agent.environment import LocalEnvironment
from ello_agent.session import JsonlSessionStore, Session, SessionDeps, fixed_runtime

deps = SessionDeps(JsonlSessionStore(Path("sessions")), LocalEnvironment, BuiltinCatalog(), fixed_runtime(runtime))
async with await Session.create(deps, cwd=Path("."), agent="ello") as session:
    await session.run("修好失败的测试")
async with await Session.resume(deps, session.id) as session:
    await session.run("改了哪些文件？")
```

离线测试与演示用 `ScriptedCompletion` 代替模型：脚本按收到的消息产出文本片段或工具调用。

```python
from ello_agent.models import ScriptedCompletion, StaticResolver, tool_call

async def script(messages, info):
    if messages[-1]["role"] == "tool":
        yield "done"
    else:
        yield tool_call("read", '{"file_path": "README.md"}')

runtime = AgentRuntime(model_resolver=StaticResolver(ScriptedCompletion(script).resolved()))
```

也可以从 Markdown 定义文件创建：`create_agent.from_file(path, runtime)`。frontmatter 保存结构化字段，正文就是提示词：

```markdown
---
name: reviewer
description: Review implementation changes
model: auxiliary            # 角色、config.toml 中的档案名，或 LiteLLM 模型名（provider/model）
model_settings: {temperature: 0.2}   # 叠加在档案之上的 LiteLLM 请求参数
tools: [task_status, task_wait]
max_turns: -1               # -1 表示不限制
max_runtime: -1             # 秒；-1 表示不限制
---
你负责审查实现并输出问题列表。
```

## 模型配置

Server 读取 `$ELLO_HOME/config.toml`（缺省 `~/.ello/config.toml`），文件由 Server 独占并严格校验，未知键直接报错；完整结构见 [配置](../docs/modules/config.md)。`AgentDefinition.model` 依次按角色、命名档案、LiteLLM 模型名（`provider/model`）解析，缺省为 `primary`。档案字段到 LiteLLM 参数的映射见 [配置的模型解析器](../docs/modules/config.md#模型解析器)。

```toml
primary_model = "deepseek-v4.1-flash"

[model_retry]
request_max_retries = 3
stream_max_retries = 3
max_delay_ms = 30000

[models."deepseek-v4.1-flash"]
protocol = "anthropic"            # anthropic | openai
auth_scheme = "bearer"            # 仅 anthropic：x-api-key | bearer
api_model = "deepseek-v4.1-flash-official"
base_url = "http://example/anthropic/v1"
api_key_env = "ANTHROPIC_API_KEY" # 或 api_key = "..."（明文），二者选一
context_window = 1000000
max_output_tokens = 8000
reasoning_effort = "low"          # → LiteLLM reasoning_effort（off 为不传）
```

文件可能包含明文 key，应设为 `chmod 600`；对 group 或 other 可读时 Server 记录 warning。

## 命令

| 命令 | 作用 |
| --- | --- |
| `uv run check` | 完整检查，与根目录 `make python-check` 相同 |
| `uv run lint` | `ruff check --fix` 并格式化 |
| `uv run codegen [--check]` | 从协议模型生成 `api/schema/v1` 与 Python fixtures；`--check` 只检查漂移 |
| `uv run test-live` | 调用真实模型的冒烟测试；需要内网和 API key，可用 `ELLO_LIVE_PROFILE`、`ELLO_LIVE_API_MODEL` 覆盖 |
| `uv run ello-server daemon` | 确保本机 daemon 在运行（通常由 Launcher 按需调用） |

## 包结构

```text
packages/ello-agent/src/ello_agent/
├── api/ definition/ context/ loop/ tools/ queue/ tasks/ skills/   # Agent 框架；tools/builtin 是内置 coding 工具
├── environment/    # Environment 端口（files、commands）与 LocalEnvironment
├── session/        # 会话记录、create/resume、运行记录
├── messages.py     # 历史消息：LiteLLM Chat 消息加 Ello 元数据；UsageTotals
├── models/         # 模型端口（LiteLLM 参数 + completion 函数）、档案、解析器、重试策略、ScriptedCompletion
├── errors/         # 五位字符串错误码与对外安全异常
├── runtime.py      # AgentRuntime、EventSink
└── events.py       # AgentEvent
packages/ello/src/ello/
├── runtime/        # Engine：多会话宿主
├── store/          # Stores 装配单元、输入队列的文件与内存实现；sql/ 是 ello[sql] 的 SQL 存储
├── protocol/       # 跨语言传输模型与事件编解码；schema 的事实来源
├── transport/      # WebSocket over Unix socket / TCP
├── assembly/       # 装配根与 Profile
├── config/         # ~/.ello/config.toml 的加载
├── daemon/ cli/    # 本机 daemon、ello-server serve
├── observability/  # Loguru 集中配置
├── devtools/       # 工程脚本（check、lint、codegen、test-live）
└── app.py          # 进程入口
tests/
├── unit/           # 单模块行为；packaging/ 检查 ello_agent 不导入 ello
├── integration/    # 穿过公共 API 的端到端行为
├── contract/       # 协议 fixtures、schema 漂移、消息 envelope
└── live/           # 真实模型，默认跳过
```

设计与约束见仓库根目录的 [AGENTS.md](../AGENTS.md) 和 [docs/](../docs/README.md)。
