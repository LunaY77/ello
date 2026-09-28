# 配置

状态：已确认，Phase 2 实现。

Server 读取 `$ELLO_HOME/config.toml`（缺省 `~/.ello/config.toml`），由标准库 `tomllib` 解析，映射为 `ElloConfig`。该文件由新 Server 独占，所有层级使用 `frozen=True, extra="forbid"` 严格校验；文件不存在时使用空配置。代码位于 `ello_server/config/`。

```toml
primary_model = "deepseek-v4-pro"
auxiliary_model = "deepseek-v4-flash"

[model_retry]
request_max_retries = 3
stream_max_retries = 3
max_delay_ms = 30000

[context]
compact_buffer_tokens = 20000
keep_recent_tokens = 20000
max_context_tokens = -1

[models.deepseek-v4-pro]
protocol = "anthropic"
auth_scheme = "bearer"
api_model = "deepseek-v4-pro-official"
base_url = "http://v2.open.venus.oa.com/llmproxy/anthropic/v1"
api_key = "..."
context_window = 1000000
max_output_tokens = 64000
reasoning_effort = "max"
http_headers = { Venus-Sticky-Routing = "token" }
```

| 段 | 模型 | 权威设计 |
| --- | --- | --- |
| `primary_model`、`auxiliary_model`、`[models.*]` | `ModelProfile` | [ADR-0019](../adr/0019-named-model-profiles-and-resolution.md) |
| `[model_retry]` | `RetryPolicy` | [模型请求重试](model-retry.md) |
| `[context]` | `CompactionPolicy` | [Compaction](compaction.md#配置) |

## 模型凭据

- 档案中 `api_key`（明文）与 `api_key_env`（环境变量名）二选一，同时出现时报错；都缺省时使用 provider SDK 的默认环境变量。
- `config.toml` 可能包含明文 key。Server 读取时若文件权限对 group 或 other 可读，记录 `warning` 提示执行 `chmod 600`；不拒绝加载。
- `prompt_cache`（缺省 `true`）控制 Anthropic 协议档案是否开启 prompt cache，见 [Compaction](compaction.md#缓存友好)。

## 目录

```text
$ELLO_HOME/
├── config.toml
├── AGENTS.md          # 可选：用户级项目指令
├── sessions/          # 会话 JSONL
└── logs/ello.log
```
