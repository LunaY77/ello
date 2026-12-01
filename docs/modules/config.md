# 配置

配置由 `pydantic-settings`、`python-dotenv` 与标准库 `tomllib` 解析并经 Pydantic 严格校验，汇总于 `ello/core/settings.py` 与 `ello/core/connectors.py`（并由 `ello/config/` 导出）。加载优先级为 **`OS Env > 当前目录 .env > $ELLO_HOME/.env > $ELLO_HOME/config.toml > 默认值`**（支持 `ELLO_` 前缀与 `__` 嵌套分隔符，如 `ELLO_API__PORT`），所有配置模型均启用 `frozen=True, extra="forbid"`，任何未知键或非法字段值都会在启动阶段直接拒绝。

`ello/config/` 只被[装配根](assembly.md)与 Ello 服务内部模块消费；内核 `ello_agent` 不导入 `ello.config`，模型重试策略、压缩策略与模型配置等结构直接以领域模型传入内核。

## 职责与边界

- 读取并校验 `$ELLO_HOME/config.toml`，生成不可变的顶层配置对象 `ElloConfig`；
- 管理两种互斥的配置来源（`[models] source = "config" | "file"`），封装 `ModelFile` 校验与按任务读取快照的 `FileResolver`；
- 校验全部服务子系统配置节（API、飞书连接器、权限门禁、执行边界、分派、外部 Harness、Worker、崩溃恢复、定时器、免打扰时段、外发队列、日志、记忆、可观测性、联网搜索、重试与上下文压缩）。

不负责：

- 决定 `$ELLO_HOME` 路径（由[装配根](assembly.md)的 `Paths.from_env()` 唯一读取环境变量）；
- 凭据的进程环境过滤与按值剥离（由[分派与执行边界](delegation.md)的 `boundary.py` 负责）；
- 运行期热修改 `config.toml`（除 `source = "file"` 指向的外部 `models.json` 外，修改 `config.toml` 需重启 `ello serve`）。

## 加载与安全规则

```python
@classmethod
def ElloConfig.load(cls, path: Path) -> ElloConfig:
    """读取用户配置文件；文件不存在时返回全部取默认值的配置。

    Raises:
        ValueError: TOML 语法非法、出现不支持的键或字段校验失败，消息以 `<path>:` 开头。
    """
```

- **缺省可启动**：`$ELLO_HOME/config.toml` 不存在时返回默认 `ElloConfig()`（若此时 `[models] source = "config"` 且未配置模型配置，后续模型解析仍会因缺少 `primary` 角色失败）。
- **权限告警**：加载时若检测到 `config.toml` 对 group 或 other 可读（`st_mode & (S_IRGRP | S_IROTH)`），记录一条 warning 提示执行 `chmod 600 <path>`，不阻断加载。
- **严格校验**：所有配置类设置 `extra="forbid"`；顶层不接受旧版扁平角色键，模型角色必须在 `[models.roles]` 中声明。
- **凭据实践**：建议所有密钥（模型 API Key、HTTP API Token、飞书凭据、Langfuse Secret Key）通过环境变量注入，避免在 `config.toml` 中存放明文。

## 完整配置节参考

以下默认值与约束均对应 `python/packages/ello/src/ello/core/settings.py`、`python/packages/ello/src/ello/core/connectors.py` 及内核策略模型。

### 顶层字段

| 键 | 类型 | 默认值 | 约束与说明 |
| --- | --- | --- | --- |
| `timezone` | `str` | `""` | 用户的 IANA 时区名（如 `"Asia/Shanghai"`）。为空时按 `TZ` 环境变量、系统 `/etc/localtime`、`/etc/timezone` 顺序识别，均失败则回退 `UTC` 并告警 |

### `[api]`（HTTP 控制面与鉴权）

| 键 | 类型 | 默认值 | 约束与说明 |
| --- | --- | --- | --- |
| `host` | `str` | `"127.0.0.1"` | 监听地址；非 `localhost` 且非回环 IP 时要求 `allow_remote = true` |
| `port` | `int` | `8765` | `0 <= port <= 65535` |
| `allow_remote` | `bool` | `false` | 显式允许非回环地址监听（如容器内监听 `0.0.0.0`） |
| `token_env` | `str` | `"ELLO_API_TOKEN"` | 读取外部指定 Bearer Token 的环境变量名；为空时回退读取或生成 `$ELLO_HOME/run/api.token` |
| `cors_origins` | `list[str]` | `["tauri://localhost", "http://tauri.localhost", "http://127.0.0.1:5173", "http://localhost:5173"]` | 允许跨域访问的前端 Origin 列表 |

### `[models]`、`[models.profiles.<name>]` 与 `[models.roles]`

`[models]` 通过 `source` 选择**唯一生效**的配置来源：

| 键 | 类型 | 默认值 | 约束与说明 |
| --- | --- | --- | --- |
| `source` | `"config" \| "file"` | `"config"` | `"config"` 使用本文件 `[models.profiles.*]` 与 `[models.roles]`；`"file"` 从外部 JSON 文件按任务读取快照 |
| `file` | `str \| None` | `None` | 仅 `source = "file"` 生效；缺省指向 `$ELLO_HOME/models.json`，支持 `~` 展开 |
| `roles.primary` | `str \| None` | `None` | `source = "config"` 且存在 `profiles` 时必填，必须引用已定义的配置名 |
| `roles.auxiliary` | `str \| None` | `None` | 辅助模型（自动标题、记忆抽取、`dream` 整理）；缺省回退到 `primary`（`file` 模式下若未指定或不在模型列表中则回退到文件 `default`） |

当 `source = "file"` 时，校验前会自动清空 `config.toml` 中未启用的 `[models.profiles.*]`（不影响运行，但其中若残留 `api_key` 或 `api_key_env`，仍会被凭据过滤器收集以防泄漏给子进程）。

**`[models.profiles.<name>]`（`ModelProfile`，仅 `source = "config"` 生效）**：

| 键 | 类型 | 默认值 | 约束与说明 |
| --- | --- | --- | --- |
| `api_model` | `str` | 必填 | `min_length=1`，OpenAI Responses API 的模型名 |
| `base_url` | `str` | 必填 | 合法 HTTP/HTTPS URL，指向兼容 OpenAI Responses API 的端点 |
| `api_key` | `SecretStr \| None` | `None` | 明文凭据；与 `api_key_env` 互斥，不可同时设置 |
| `api_key_env` | `str \| None` | `None` | 读取 API Key 的环境变量名；与 `api_key` 互斥 |
| `http_headers` | `dict[str, str]` | `{}` | 附加到每次模型请求的自定义 HTTP 头 |
| `context_window` | `int \| None` | `None` | `> 0`；提供时用于自动上下文压缩阈值计算 |
| `max_output_tokens` | `int \| None` | `None` | `> 0`；单次响应最大输出 token |
| `reasoning_effort` | `"none" \| "minimal" \| "low" \| "medium" \| "high" \| "xhigh" \| "max" \| "ultra" \| None` | `None` | 推理档位；非 `"none"` 时请求加密推理项以支持跨轮往返 |
| `image_input` | `bool` | `true` | 是否支持图片输入；为 `false` 时原生 Harness 自动将图片块降级为占位文本 |

**外部模型清单 `models.json`（`source = "file"`，对应 `ModelFile`）**：

```json
{
  "default": "provider/model-id",
  "base_url": "http://127.0.0.1:3425/v1",
  "api_key": "gateway-key",
  "models": [
    {
      "id": "provider/model-id",
      "name": "Model Display Name",
      "context": 200000,
      "output": 16384,
      "images": true,
      "efforts": ["low", "medium", "high"]
    }
  ]
}
```

- `default` 必须命中 `models` 中某一项的 `id`，且 `models` 内 `id` 不得重复；
- `context` 与 `output` 为非负整数（`0` 视为未声明）；`efforts` 非空时优先选用 `"medium"`，否则取列表最后一项；
- `FileResolver` 实现 `RunModelResolver`，每次任务开始时经 `asyncio.to_thread` 重新读取文件快照，支持外部工具（如 [Magpie 插件](deployment.md#magpie-模型目录集成integrationsmagpie)）运行时热切换模型而不干扰进行中的请求；文件缺失或格式非法时抛 `ModelConfigError`（`A0004`），Ello 服务本身照常启动并将健康状态标记为 `degraded`。

### `[connectors]`（外部连接器路由）

| 键 | 类型 | 默认值 | 约束与说明 |
| --- | --- | --- | --- |
| `proactive_targets` | `list["feishu" \| "qq" \| "app"]` | `[]` | 无人等待的主动消息、审批通知与中断提示的优先渠道顺序；未配置或均不可用时回退已注册的外部连接器或 `"app"` |

### `[connectors.feishu]`（飞书长连接连接器）

整节缺省（`None`）时不启用飞书连接器。配置该节后，`owner_open_ids` 必填。

| 键 | 类型 | 默认值 | 约束与说明 |
| --- | --- | --- | --- |
| `app_id_env` | `str` | `"ELLO_FEISHU_APP_ID"` | `min_length=1`，读取飞书应用 `app_id` 的环境变量名 |
| `app_secret_env` | `str` | `"ELLO_FEISHU_APP_SECRET"` | `min_length=1`，读取飞书应用 `app_secret` 的环境变量名 |
| `owner_open_ids` | `list[str]` | 必填（`min_length=1`） | 用户白名单；每项须匹配 `ou_[\w-]+` 或 `${ENV_VAR}` 环境变量占位符；主动消息发给第一项 |
| `reaction_emoji` | `str` | `"OK"` | `min_length=1`，收到私聊消息后立即添加的飞书表情回执类型 |
| `max_file_mb` | `int` | `30` | `> 0`，非图片文件附件下载大小上限（MB） |
| `chunk_chars` | `int` | `4000` | `> 0`，出站消息单分片最大字符数 |
| `dedupe_window_minutes` | `int` | `30` | `> 0`，外发队列按同一 `uuid` 安全重试的时间窗口（分钟） |

### `[connectors.qq]`（QQ OneBot v11 连接器）

整节缺省（`None`）或 `enabled = false` 时不启用 QQ 连接器；启用时 `owner_qq_ids` 不能为空。详情见[QQ 连接器](connectors/qq.md)。

| 键 | 类型 | 默认值 | 约束与说明 |
| --- | --- | --- | --- |
| `enabled` | `bool` | `true` | 是否启用 QQ 连接器 |
| `mode` | `"forward" \| "reverse"` | `"forward"` | `"forward"` 为 Ello 主动连接协议端 WS；`"reverse"` 为 Ello 在 `reverse_path` 暴露反向 WS 端点等待协议端接入 |
| `ws_url` | `str` | `"ws://127.0.0.1:3001"` | 合法 `ws://` 或 `wss://` 地址（`mode = "forward"` 时使用） |
| `reverse_path` | `str` | `"/onebot/v11/ws"` | 须以 `/` 开头、不含空白或 `?`/`#`，且不能占用 `/v1` 路径（`mode = "reverse"` 时使用） |
| `access_token_env` | `str` | `"ELLO_QQ_ACCESS_TOKEN"` | 须匹配 `^[A-Za-z_][A-Za-z0-9_]*$`，读取 OneBot v11 `access_token` 的环境变量名（自动加入凭据脱敏） |
| `owner_qq_ids` | `list[str \| int]` | `[]`（启用时必填） | 私聊白名单 QQ 号列表；每项须为 5–15 位数字 QQ 号或 `${ENV_VAR}` 占位符；主动消息发给第一项 |
| `max_message_chars` | `int` | `1500` | `> 0`，出站消息按段落切分的单分片最大字符数 |
| `max_file_mb` | `int` | `30` | `> 0`，非图片文件附件下载大小上限（MB） |
| `max_forward_depth` | `int` | `5` | `0 <= max_forward_depth <= 10`，单聊合并转发记录最大递归解包层数 |
| `reaction_emoji_id` | `str` | `"124"` | 入站落库后调用 `set_msg_emoji_like` 回执的表情 ID；为空字符串时不发送回执 |
| `dedupe_window_minutes` | `int` | `30` | `> 0`，外发队列安全重试时间窗口（分钟） |
| `action_timeout_seconds` | `float` | `15.0` | `> 0`（禁止 NaN/Inf），OneBot Action 调用与附件下载超时时间（秒） |
| `min_send_interval_ms` | `int` | `800` | `>= 0`，连续出站发送之间的最小间隔（毫秒） |

### `[permissions]`（原生工具权限门禁）

对主助手及所有原生被分派 Agent 生效，详情见[权限门禁与审批流](permissions.md)。

| 键 | 类型 | 默认值 | 约束与说明 |
| --- | --- | --- | --- |
| `ask_tools` | `list[str]` | `[]` | 调用前需用户批准的工具名列表 |
| `deny_tools` | `list[str]` | `[]` | 直接拒绝的工具名列表（优先级高于 `ask_tools` / `ask_bash`） |
| `ask_bash` | `list[str]` | `["git push*", "gh pr create*", "gh pr merge*", "gh issue comment*", "gh pr comment*", "gh release create*"]` | 对去除首尾空白后的整条 `bash` 命令做 `fnmatch` 匹配，命中即进入审批 |

### `[execution]`（执行边界与环境变量）

| 键 | 类型 | 默认值 | 约束与说明 |
| --- | --- | --- | --- |
| `grants` | `list[str]` | `[]` | 全局额外授权给 `workspace` 边界的目录列表（须为绝对路径或 `~/` 路径） |
| `env_allow` | `list[str]` | `["PATH", "HOME", "LANG", "LC_ALL", "TZ", "TERM", "USER", "SHELL", "TMPDIR"]` | `workspace` 边界从宿主环境继承的变量白名单 |
| `env` | `dict[str, str]` | `{}` | 额外注入子进程的显式环境变量（仍受凭据黑名单与按值过滤约束） |
| `env_deny` | `list[str]` | `["ELLO_API_TOKEN"]` | 附加屏蔽的变量名列表（与服务内置敏感变量名单及配置声明的凭据变量合并） |

### `[delegation]`、`[harness.claude_code]` 与 `[harness.antigravity]`

| 节与键 | 类型 | 默认值 | 约束与说明 |
| --- | --- | --- | --- |
| `delegation.max_parallel` | `int` | `3` | `> 0`，分派通道同时运行的子会话上限 |
| `delegation.result_max_chars` | `int` | `8000` | `> 0`，写回父会话 `delegation.done` 回执的文本截断上限 |
| `harness.claude_code.bin` | `str` | `"claude"` | `min_length=1`，Claude Code CLI 可执行文件名或绝对路径 |
| `harness.claude_code.env_pass` | `list[str]` | `[]` | 额外透传给 Claude Code 子进程的环境变量名（仍受服务凭据黑名单与按值过滤约束） |
| `harness.antigravity.bin` | `str` | `"agy"` | `min_length=1`，Antigravity CLI 可执行文件名或绝对路径（默认同时探测 `~/.local/bin/agy`） |
| `harness.antigravity.mode` | `"accept-edits" \| "auto" \| "plan"` | `"auto"` | `dangerously_skip_permissions = false` 时传给 `--mode` 的执行模式 |
| `harness.antigravity.dangerously_skip_permissions` | `bool` | `true` | 为真时附加 `--dangerously-skip-permissions` 允许无交互命令执行 |
| `harness.antigravity.model` | `str \| None` | `None` | 非空时附加 `--model <model>` 覆盖默认模型 |
| `harness.antigravity.effort` | `"low" \| "medium" \| "high" \| "xhigh" \| "max" \| None` | `None` | 非空时附加 `--effort <effort>` 指定推理档位 |
| `harness.antigravity.timeout` | `float` | `-1` | `> 0` 或 `-1`（不限制），单次运行超时秒数（与 Agent 定义的 `max_runtime` 取较小正值） |
| `harness.antigravity.env_pass` | `list[str]` | `[]` | 额外透传给 Antigravity 子进程的环境变量名（仍受服务凭据黑名单与按值过滤约束） |

### `[worker]` 与 `[recovery]`

| 节与键 | 类型 | 默认值 | 约束与说明 |
| --- | --- | --- | --- |
| `worker.merge_window_seconds` | `float` | `2` | `>= 0`（禁止 NaN/Inf），空闲会话收到首条 `owner.message` 后的事件合并窗口（秒） |
| `recovery.max_resumes` | `int` | `2` | `>= 0`，崩溃重启后单条事件允许自动续跑/退回的最大次数 |
| `recovery.shutdown_grace_seconds` | `float` | `10` | `>= 0`（禁止 NaN/Inf），停机时等待进行中原生任务自然结束的宽限秒数；超时直接退出保留恢复现场 |

### `[timers]`、`[quiet_hours]` 与 `[outbox]`

| 节与键 | 类型 | 默认值 | 约束与说明 |
| --- | --- | --- | --- |
| `timers.poll_seconds` | `float` | `30` | `> 0`（禁止 NaN/Inf），定时器数据库轮询间隔（秒） |
| `timers.schedule_catchup_hours` | `float` | `12` | `>= 0`（禁止 NaN/Inf），周期日程错过后的最大补跑窗口（小时）；超出则跳过并递增 `skipped` |
| `timers.max_active` | `int` | `50` | `>= 1`，Agent 创建的活跃/暂停定时器总数上限（系统日程 `dream` 不占名额） |
| `quiet_hours.enabled` | `bool` | `true` | 是否启用免打扰时段顺延 |
| `quiet_hours.start` | `str` | `"23:00"` | `HH:MM`（24 小时制），免打扰时段开始时间（按用户本地时区） |
| `quiet_hours.end` | `str` | `"08:00"` | `HH:MM`（24 小时制），免打扰时段结束时间（支持跨午夜） |
| `outbox.backoff_seconds` | `list[int]` | `[10, 60, 600, 3600]` | `min_length=1`，各项 `>= 0`，外发队列失败重试的退避秒数序列 |
| `outbox.max_attempts` | `int` | `5` | `>= 1`，单条外发队列记录的最大尝试次数 |
| `outbox.max_sends_per_run` | `int` | `5` | `>= 1`，单次主助手任务调用 `send_message` 的次数上限 |

### `[memory]`（持久记忆与自动整理）

详见 [Memory](memory.md)。

| 键 | 类型 | 默认值 | 约束与说明 |
| --- | --- | --- | --- |
| `enabled` | `bool` | `true` | 为 `false` 时不注入记忆索引、不后台抽取、停用 `dream` 且记忆 HTTP API 返回 `409 B2306` |
| `model` | `str` | `""` | 记忆抽取使用的模型引用；为空时由 `ElloConfig.memory_model` 解析为 `"auxiliary"` |
| `feedback_max_chars` | `int` | `8000` | `>= -1`，直接注入系统提示词的 `feedback` 记忆正文总字符上限；`-1` 表示不限 |
| `dream_cron` | `str` | `"0 4 * * *"` | 系统日程 `dream` 的 5 段 cron 表达式（须满足最小 1 小时间隔） |
| `extract` | `bool` | `true` | 是否在主助手会话空闲后自动后台抽取记忆 |
| `extract_idle_minutes` | `float` | `10` | `> 0`，主助手会话空闲多久后触发后台抽取（分钟） |
| `extract_max_window_tokens` | `int` | `40000` | `>= 1000`，单次抽取窗口的估算 token 上限 |
| `extract_max_turns` | `int` | `8` | `>= 1`，后台抽取 Agent 的最大 ReAct 轮数 |

### `[context]`、`[model_retry]`、`[tracing]` 与 `[logging]`

| 节与键 | 类型 | 默认值 | 约束与说明 |
| --- | --- | --- | --- |
| `context.compact_buffer_tokens` | `int` | `20000` | `>= 0`，自动压缩触发的预留缓冲（见 [Compaction](compaction.md)） |
| `context.keep_recent_tokens` | `int` | `20000` | `>= 0`，压缩后保留的最近消息 token 预算 |
| `context.max_context_tokens` | `int` | `-1` | `-1` 表示采用模型 `context_window`，否则须 `> 0` |
| `context.prune_tool_output` | `bool` | `true` | 是否启用请求级工具输出裁剪（见 [请求级工具输出裁剪](context-pruning.md)） |
| `context.prune_keep_recent_tokens` | `int` | `40000` | `>= 0`，裁剪保护的最近窗口 token 数 |
| `context.prune_min_tokens` | `int` | `20000` | `>= 0`，触发单次裁剪的最小节省 token 数 |
| `model_retry.request_max_retries` | `int` | `3` | `>= 0`，首字节前请求失败的额外重试次数（见 [模型请求重试](model-retry.md)） |
| `model_retry.stream_max_retries` | `int` | `3` | `>= 0`，已收到流式增量后中断的额外重试次数 |
| `model_retry.max_delay_ms` | `int` | `30000` | `> 0`，单次退避等待上限（毫秒） |
| `tracing.exporter` | `"none" \| "file" \| "langfuse"` | `"none"` | Trace 导出目标（见 [可观测性](observability.md)） |
| `tracing.content` | `"metadata" \| "full"` | `"metadata"` | `"metadata"` 不导出文本原文；`"full"` 包含输入、输出、工具参数与结果 |
| `tracing.langfuse.base_url` | `HttpUrl` | 无（`exporter="langfuse"` 时必填） | Langfuse OTLP/HTTP 根地址 |
| `tracing.langfuse.public_key` | `str` | 无（必填，`min_length=1`） | Langfuse Public Key（自动加入凭据过滤值集合） |
| `tracing.langfuse.secret_key_env` | `str` | `"LANGFUSE_SECRET_KEY"` | `min_length=1`，读取 Langfuse Secret Key 的环境变量名 |
| `logging.level` | `"TRACE" \| "DEBUG" \| "INFO" \| "SUCCESS" \| "WARNING" \| "ERROR" \| "CRITICAL"` | `"INFO"` | Loguru 日志级别 |

### `[web_search]`（原生联网搜索与降级链）

| 节与键 | 类型 | 默认值 | 约束与说明 |
| --- | --- | --- | --- |
| `web_search.enabled` | `bool` | `true` | 是否启用原生 `web_search` 工具 |
| `web_search.timeout_seconds` | `float` | `25.0` | `> 0`（禁止 NaN/Inf），单次工具调用总超时预算（秒） |
| `web_search.fallback_order` | `list["google" \| "deepseek"]` | `["google", "deepseek"]` | 搜索源优先级与自动降级顺序 |
| `web_search.google.model` | `str` | `"gemini-2.5-flash"` | `min_length=1`，Gemini Grounding 使用的模型 |
| `web_search.google.api_key_env` | `str` | `"GEMINI_API_KEY"` | `min_length=1`，读取 Gemini API Key 的环境变量名（已登记到凭据过滤器） |
| `web_search.google.base_url` | `str` | `"https://generativelanguage.googleapis.com"` | `min_length=1`，Gemini REST API 根地址 |
| `web_search.deepseek.model` | `str` | `"deepseek-flash"` | `min_length=1`，DeepSeek 联网搜索使用的模型 |
| `web_search.deepseek.api_key_env` | `str` | `"DEEPSEEK_API_KEY"` | `min_length=1`，读取 DeepSeek API Key 的环境变量名（已登记到凭据过滤器） |
| `web_search.deepseek.base_url` | `str` | `"https://api.deepseek.com"` | `min_length=1`，DeepSeek API 根地址 |

## 配置样例

```toml
timezone = "Asia/Shanghai"

[api]
host = "127.0.0.1"
port = 8765

[models]
source = "config"

[models.profiles.main]
api_model = "gpt-5"
base_url = "https://api.example.com/v1"
api_key_env = "ELLO_MODEL_API_KEY"
context_window = 200000
max_output_tokens = 16384
reasoning_effort = "medium"

[models.roles]
primary = "main"
```

使用外部模型目录（如 Magpie）时，只需将 `[models]` 切换为文件模式：

```toml
[models]
source = "file"
# file = "~/.ello/models.json"   # 缺省即 $ELLO_HOME/models.json
```
