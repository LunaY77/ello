# 配置

状态：用户层已在 Phase 2 实现；项目层与优先级链在 T1 实现，session 层的写入方在 T3 补齐。

配置由标准库 `tomllib` 解析，映射为 `ElloConfig`，所有层级使用 `frozen=True, extra="forbid"` 严格校验。代码位于 `ello/config/`，它是汇总各配置段的叶子包：只被[装配根](assembly.md)导入，`session/`、`agent/`、`models/`、`observability/` 都不导入它。

## 优先级

会话生效的配置按四层合并，后者覆盖前者（ello-dev ADR-0020）：

| 层 | 来源 | 读取方 | 能设置的内容 |
| --- | --- | --- | --- |
| builtin | 各配置模型的字段默认值 | — | 全部 |
| user | `$ELLO_HOME/config.toml`（本机缺省 `~/.ello/config.toml`） | `build` 启动时读一次 | 全部 |
| project | `<项目根>/.ello/config.toml` | `Assembly.runtime_for` 每次 create/resume 时读 | `primary_model`、`auxiliary_model`、`[context]`、`[model_retry]` |
| session | 会话记录中的 `session.updated` | `Session.resume` | `model`、`model_settings`（见 [Session](session.md#会话参数)） |

- 项目根：执行目录向上最近的含 `.git` 的目录；不在 git 仓库内时取执行目录本身（决策 Q2，与项目 `AGENTS.md` 相同）。只读项目根下的这一个文件，不逐级合并中间目录。
- 合并粒度：标量整体替换；`[context]`、`[model_retry]` 按键合并（项目层只写 `keep_recent_tokens` 时，其他键保留用户层的值）。
- 修改用户配置需要重启进程；修改项目配置只影响之后创建或恢复的会话。

### 项目层的限制

项目配置来自可能不受信的仓库，因此（决策 Q1）：

- 只允许上表列出的四个顶层键；出现 `[models.*]` 或任何其他键时报错，不静默忽略；
- `primary_model`、`auxiliary_model` 只能引用用户层已定义的档案名，不接受 `provider:model`（与用户层同一条校验）；
- 密钥不能出现在项目配置中：`api_key`、`api_key_env`、`base_url`、`http_headers` 只存在于 `[models.*]` 档案里，而档案只能在用户层定义。

### 合并算法

```python
class ElloConfig(BaseModel):
    ...
    @property
    def roles(self) -> dict[str, str | None]:
        """模型角色到档案名：{"primary": primary_model, "auxiliary": auxiliary_model}。"""

    def with_project(self, text: str, *, origin: str) -> Self:
        """在本配置（用户层）之上合并项目层 TOML 文本，返回生效配置。

        Raises:
            ValueError: TOML 非法、出现项目层不允许的键，或合并结果校验失败；消息以 `Invalid {origin}:` 开头。
        """
```

1. `project = tomllib.loads(text)`；顶层键不在 `PROJECT_KEYS = {"primary_model", "auxiliary_model", "context", "model_retry"}` 中时报错，消息列出这些键。
2. `merged = self.model_dump()`；标量键直接替换，`context`、`model_retry` 两个 dict 做 `{**merged[key], **project[key]}`。
3. `ElloConfig.model_validate(merged)`：字段模型的 `extra="forbid"` 拒绝段内未知键，`_check_roles` 拒绝未定义的档案名。

不引入配置层对象、来源追踪或 `ConfigSource` 端口：层是固定的两个文件加会话记录，一个方法就能表达。

## 用户层文件

```toml
primary_model = "deepseek-v4.1-flash"

[model_retry]
request_max_retries = 3
stream_max_retries = 3
max_delay_ms = 30000

[context]
compact_buffer_tokens = 20000
keep_recent_tokens = 20000
max_context_tokens = -1
prune_tool_output = true
prune_keep_recent_tokens = 40000
prune_min_tokens = 20000

[models."deepseek-v4.1-flash"]
protocol = "anthropic"
auth_scheme = "bearer"
api_model = "deepseek-v4.1-flash-official"
base_url = "http://v2.open.venus.oa.com/llmproxy/anthropic/v1"
api_key = "..."
context_window = 1000000
max_output_tokens = 64000
reasoning_effort = "max"
http_headers = { Venus-Sticky-Routing = "token" }
```

| 段 | 模型 | 权威设计 | 项目层 |
| --- | --- | --- | --- |
| `primary_model`、`auxiliary_model` | `str \| None`（档案名） | [ADR-0019](../adr/0019-named-model-profiles-and-resolution.md) | 允许 |
| `[models.*]` | `ModelProfile` | ADR-0019 | 禁止 |
| `[model_retry]` | `RetryPolicy` | [模型请求重试](model-retry.md) | 允许 |
| `[context]` | `CompactionPolicy` | [Compaction](compaction.md#配置)、[请求级工具输出裁剪](context-pruning.md#配置) | 允许 |
| `[memory]` | `MemoryPolicy` | [Memory §9](memory.md#9-配置) | 禁止 |
| `[tracing]`、`[tracing.langfuse]` | `TracingConfig` | [可观测性](observability.md#配置模型) | 禁止 |
| `[trajectory]` | `TrajectoryPolicy` | [Trajectory](trajectory.md#构造与写入) | 禁止 |
| `[remote]` | `RemoteSettings` | [传输层 §远端与认证](transport.md#远端与认证) | 禁止 |

`[remote]` 只被 `ello-server serve --profile remote` 读取：

```toml
[remote]
host = "127.0.0.1"          # 非 loopback 地址需要 tls_cert/tls_key，或在 TLS 反向代理之后设 allow_plaintext = true
port = 8765
workspace = "/srv/ello/workspace"   # 远端会话的缺省执行目录，cwd 必须在它之内
token_env = "ELLO_REMOTE_TOKEN"     # 访问 token 所在的环境变量；token 不写进配置
# tls_cert = "/etc/ello/cert.pem"
# tls_key = "/etc/ello/key.pem"
# app_dir = "/opt/ello/app"         # App 的 Web 构建产物，与 /ws 同源提供
```

`[context]` 的 `prune_tool_output`、`prune_keep_recent_tokens`、`prune_min_tokens` 与 compaction 字段同属 `CompactionPolicy`，因此同样可以在项目层按键覆盖。

### `[memory]`

记忆的开关、抽取与整理的节奏，字段、默认值和消费方见 [Memory §9](memory.md#9-配置)：

```toml
[memory]
enabled = true                 # false：不注入索引、不抽取、不整理，App 的 memory.* 返回 B2306
# model = "auxiliary"          # 缺省：配置了 auxiliary_model 时为 auxiliary，否则为 primary
extract = true                 # 只在 daemon、claw server 中生效
extract_idle_minutes = 10      # 会话空闲多久后抽取；关闭时另补抽一次
extract_max_window_tokens = 40000
extract_max_turns = 8
auto_dream = true
dream_min_extracts = 4
dream_min_hours = 24
dream_max_turns = 30
dream_snapshots = 5
```

- 只在用户层设置。项目层出现 `[memory]` 时按[项目层的限制](#项目层的限制)报错：记忆是用户的数据，仓库不能关闭它或改变它使用的模型。
- `MemoryPolicy` 定义在 `agent/memory/model.py`，`ElloConfig.memory` 组合它；`MemoryPolicy.resolved(config)` 由装配根调用一次，补全 `model`。

### `[tracing]` 与 `[trajectory]`

Trace 的导出目标与 content policy、Trajectory 的开关；字段与消费方见[可观测性](observability.md#配置模型)与 [Trajectory](trajectory.md#构造与写入)：

```toml
[tracing]
exporter = "none"              # "none" | "file"（<home>/traces/）| "langfuse"
content = "metadata"           # "metadata"：不含原文 | "full"：含输入、输出、工具参数与结果

[tracing.langfuse]             # exporter = "langfuse" 时必填
base_url = "http://localhost:3000"
public_key = "pk-lf-..."
# secret_key = "sk-lf-..."     # 与 secret_key_env 二选一；都缺省时读 LANGFUSE_SECRET_KEY
# secret_key_env = "LANGFUSE_SECRET_KEY"

[trajectory]
enabled = false                # true：每次运行写 <home>/trajectories/<session_id>/<run_id>.json
```

- 只在用户层设置。项目层出现 `[tracing]` 或 `[trajectory]` 时报错：不受信的仓库不能把会话内容发到它指定的端点，也不能替用户开启数据采集。
- `TracingConfig` 定义在 `tracing/config.py`，`TrajectoryPolicy` 定义在 `trajectory/models.py`，分别由 `ElloConfig.tracing`、`ElloConfig.trajectory` 组合。`secret_key_env` 指向的环境变量由装配根在 `build` 时读取，缺失时 `build` 抛 `ValueError`。
- 修改这两段需要重启进程（与其他用户层配置相同）。

按 profile 划分的配置段（claw 的 `[server]`、`[auth]`、`[channels.*]`、`[environment] pass_env`）由各自的消费包定义模型、由 `ElloConfig` 组合；本机 profile 遇到它们时报错。`[channels]` 只允许 `feishu` 一个子段，模型见[飞书适配器](channels/feishu.md#配置)，profile 检查见 [Channel](channel.md#装配根)。

## 加载

```python
@classmethod
def load(cls, path: Path) -> Self:
    """读取用户层配置文件；文件不存在时返回空配置。文件对 group 或 other 可读时记录 warning，仍然加载。

    Raises:
        ValueError: TOML 非法或字段校验失败；消息以 `Invalid {path}:` 开头。
    """
```

- `path` 必填：库代码不读取 `ELLO_HOME`，路径由装配根的 `Paths.config` 给出。删除 `config.ello_home()`。
- 错误消息格式保持 `Invalid <path>:\n<detail>`，exec 原样输出到 stderr，退出码 2。

## 模型凭据

- 档案中 `api_key`（明文）与 `api_key_env`（环境变量名）二选一，同时出现时报错；都缺省时使用 LiteLLM 读取的 provider 默认环境变量。凭据来自用户配置文件或 Server 进程环境，不进入会话记录或 SQLite。
- `config.toml` 可能包含明文 key。读取时若文件权限对 group 或 other 可读，记录 `warning` 提示执行 `chmod 600`；不拒绝加载。
- `prompt_cache`（缺省 `true`）控制 Anthropic 协议档案是否开启 prompt cache，见 [Compaction](compaction.md#缓存友好)。

## 模型能力

- `image_input`（`bool`，缺省 `true`）：该档案的模型是否接受图片输入。为 `false` 时，带图片的新用户输入以 `B2010` 拒绝，历史中的图片在请求视图中替换为占位文本（[Agent 架构 §5.4](../design/agent.md#54-用户输入与图片)）。LiteLLM 的模型表不覆盖经代理的模型，因此由档案声明。消费方：`CatalogResolver` 写入 `ResolvedModel.image_input`，Agent 用它校验输入和生成视图。
- 缺省为 `true`：当前使用的 Anthropic 与 OpenAI 协议主流模型都接受图片；只有纯文本模型需要显式写 `false`。

## 模型解析器

```python
class CatalogResolver:
    def __init__(self, profiles: Mapping[str, ModelProfile], roles: Mapping[str, str | None]) -> None: ...
    def resolve(self, ref: str) -> ResolvedModel: ...
    def with_roles(self, roles: Mapping[str, str | None]) -> CatalogResolver:
        """同一组档案、不同角色映射的解析器；与本解析器共享已解析的模型。"""
```

解析顺序：角色 → 命名档案 → LiteLLM 模型名（含 `/`，如 `openai/gpt-4o`，凭据来自 provider 默认环境变量）。档案按下表映射为 `acompletion` 参数（`ModelProfile.params()`），字段与旧版相同，已有的 `config.toml` 不用改：

| 档案字段 | LiteLLM 参数 |
| --- | --- |
| `protocol = "anthropic"`、`api_model` | `model = "anthropic/<api_model>"` |
| `protocol = "openai"`、`endpoint = "chat"` 或缺省 | `model = "openai/<api_model>"` |
| `protocol = "openai"`、`endpoint = "responses"` | `model = "openai/responses/<api_model>"`（LiteLLM 的 Responses 桥接） |
| `base_url` | `api_base`；Anthropic 去掉末尾的 `/v1`，LiteLLM 自己追加 `/v1/messages` |
| `api_key` / `api_key_env` | `api_key`；`auth_scheme = "bearer"` 时改为 `Authorization: Bearer` 头 |
| `http_headers` | `extra_headers` |
| `max_output_tokens` | `max_tokens` |
| `reasoning_effort` | `reasoning_effort`（`off` 为不传），并以 `allowed_openai_params` 放行 LiteLLM 模型表之外的模型 |
| `prompt_cache`（Anthropic） | `cache_control_injection_points`：system 与最后一条消息 |

另外总是传 `num_retries = 0`。

TODO(O1)：模型请求的 OpenTelemetry span 改用 LiteLLM 的 callback（`litellm.callbacks`），由装配根按 `Tracing` 配置注册；`CatalogResolver` 不再包装模型。

`CatalogResolver` 不再依赖 `ElloConfig`，`models/` 因此不导入 `config/`（CFG-3、MOD-1）。已构造的 `ResolvedModel` 按档案名（或 `provider:model`）缓存在一个由 `with_roles` 派生链共享的 dict 中：项目层改变角色映射时，同一档案的 HTTP client 在进程内只构造一次。

## 目录

本机 profile 的 `ELLO_HOME` 布局由装配根的 `Paths` 定义：

```text
$ELLO_HOME/
├── config.toml        # 用户层配置
├── AGENTS.md          # 可选：用户级项目指令（DirectoryLibrary）
├── agents/            # 可选：用户级 Agent 定义 <name>.md，同名覆盖内置定义
├── ELLO.md            # 可选：用户级、只给 Ello 的指令，排在 AGENTS.md 之后
├── sessions/          # JsonlSessionStore 的根
├── skills/            # 用户级 skill（见 Skill）
├── memory/            # 记忆：topic 文件、MEMORY.md、调度状态与快照（见 Memory §2.1）
├── logs/ello.log
├── traces/            # [tracing] exporter = "file" 时：traces-YYYY-MM-DD.jsonl
├── trajectories/      # [trajectory] enabled = true 时：<session_id>/<run_id>.json
└── run/bin/rg         # 指向 bundled ripgrep 的符号链接
```

## 测试要点

- `[memory]`：缺省时全部字段取默认值；`model` 缺省时 `resolved` 在有 `auxiliary_model` 时得到 `auxiliary`，否则 `primary`；`extract_idle_minutes = 0`、未知键被拒绝；项目层出现 `[memory]` 被拒绝。
- `[tracing]`、`[trajectory]`：缺省时 `exporter == "none"`、`content == "metadata"`、`enabled is False`；`exporter = "langfuse"` 缺 `[tracing.langfuse]`、`secret_key` 与 `secret_key_env` 同时出现、未知 exporter 被拒绝；项目层出现任一段被拒绝；`CatalogResolver(instrument=settings)` 解析出 `InstrumentedModel`，`with_roles` 派生的解析器同样包装且返回同一对象。
- 正常：四个段的读取；项目层覆盖 `primary_model`；项目层 `[context]` 只写一个键时其他键保留用户层的值；`CatalogResolver.with_roles` 派生的解析器解析同一档案返回同一对象。
- 边界：文件不存在返回空配置；项目层为空文件；用户层没有 `primary_model` 而项目层设置。
- 非法输入：项目层出现 `[models.x]`、`api_key`、`unknown = 1`、`[context] bogus = 1`，或 `primary_model = "anthropic:claude"`、未定义的档案名，均抛 `ValueError` 且消息以 `Invalid <项目路径>:` 开头；用户层 TOML 语法错误的消息以用户配置路径开头；权限 warning。
