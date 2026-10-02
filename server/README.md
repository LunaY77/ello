# ello-server

Ello 的 Python Server：拥有 Agent 执行、模型调用、工具、后台任务和跨语言协议定义。以本机 daemon（`ello-server daemon`、`ello-server serve`）的形式运行，Client 经协议 v1 连接；非交互入口是 TS Client 的 `ello -p`。

## 快速开始

```bash
cd server
uv sync
uv run check        # lint、格式、pyright、pytest、协议生成物漂移检查
```

在代码中创建并运行 Agent：

```python
from ello_server.agent import AgentDefinition, AgentRuntime, create_agent
from ello_server.config import ElloConfig
from ello_server.models.resolver import CatalogResolver

config = ElloConfig.load()  # ~/.ello/config.toml
runtime = AgentRuntime(model_resolver=CatalogResolver(config), retry=config.model_retry)
agent = create_agent(AgentDefinition(name="assistant", prompt="Answer briefly."), runtime)

async for event in agent.stream("hello"):
    ...
result = await agent.run("what did I just say?")
```

持久化的会话由 `Session` 装配执行环境（`LocalEnvironment`）与 JSONL 日志：

```python
from pathlib import Path

from ello_server.agent import load_builtin_definition
from ello_server.config import ello_home
from ello_server.session import Session

runtime = AgentRuntime(
    model_resolver=CatalogResolver(config), retry=config.model_retry, compaction=config.context, home=ello_home()
)
async with await Session.create(cwd=Path("."), definition=load_builtin_definition("ello"), runtime=runtime) as session:
    await session.run("修好失败的测试")
async with await Session.resume(session.id, runtime=runtime) as session:
    await session.run("改了哪些文件？")
```

也可以从 Markdown 定义文件创建：`create_agent.from_file(path, runtime)`。frontmatter 保存结构化字段，正文就是提示词：

```markdown
---
name: reviewer
description: Review implementation changes
model: auxiliary            # 角色、config.toml 中的档案名，或 provider:model
model_settings: {temperature: 0.2}
tools: [task_status, task_wait]
max_turns: -1               # -1 表示不限制
max_runtime: -1             # 秒；-1 表示不限制
---
你负责审查实现并输出问题列表。
```

## 模型配置

Server 读取 `$ELLO_HOME/config.toml`（缺省 `~/.ello/config.toml`），文件由 Server 独占并严格校验，未知键直接报错；完整结构见 [配置](../docs/modules/config.md)。`AgentDefinition.model` 依次按角色、命名档案、`provider:model` 解析，缺省为 `primary`。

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
reasoning_effort = "low"          # → ModelSettings.thinking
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
src/ello_server/
├── agent/          # Agent 本体：api、definition、context、loop、tools、queue、tasks、events、runtime
├── environment/    # Environment 端口（files、commands）与 LocalEnvironment
├── session/        # 会话 JSONL、create/resume、运行记录
├── cli/            # ello-server serve
├── models/         # 模型端口、模型档案、重试策略；provider SDK 只在 providers.py / resolver.py 导入
├── config/         # ~/.ello/config.toml 的加载
├── protocol/       # 跨语言传输模型与事件编解码；schema 的事实来源
├── errors/         # 五位字符串错误码与对外安全异常
├── observability/  # Loguru 集中配置
├── devtools/       # 工程脚本（check、lint、codegen、test-live）
└── app.py          # 进程入口
tests/
├── unit/           # 单模块行为
├── integration/    # 穿过 Agent 公共 API 的端到端行为（FunctionModel）
├── contract/       # 协议 fixtures、schema 漂移、消息 envelope
└── live/           # 真实模型，默认跳过
```

设计与约束见仓库根目录的 [AGENTS.md](../AGENTS.md) 和 [docs/](../docs/README.md)。
