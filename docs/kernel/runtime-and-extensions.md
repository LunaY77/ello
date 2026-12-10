# 执行环境、Skills 加载与模型重试策略

> **Agent 速查卡**
> - **源码入口**：`python/packages/ello-agent/src/ello_agent/environment/`、`skills/`、`models/profile.py`、`models/file_resolver.py`、`models/retry.py`、`context/sources.py`；服务端 Skills 探测位于 `python/packages/ello/src/ello/services/harness/skills.py`
> - **核心职责**：为工具提供统一的文件与命令执行环境抽象（`Environment` 端口）；按优先级加载并约束 Skills 扩展；提供模型解析、参数覆盖、瞬时错误分类与双预算退避重试。
> - **不可违反的边界**：`Environment` 直接复用 Python 内置异常，不定义平行异常树；所有子进程必须在独立进程组中运行，超时、取消或 `aclose()` 时必须回收整个进程组；模型重试绝不掩盖认证/参数错误，服务端 `Retry-After` 超过 `max_delay_ms` 时必须直接失败。
> - **相关文档**：[Agent 执行循环与并发调度](./agent-loop.md) · [会话存储、上下文与记忆](./session-context-and-memory.md) · [15 个内置工具参考](./builtin-tools.md) · [配置与错误码](../operations/config-errors-and-observability.md)
> - **验证命令**：`cd python && uv run pytest tests/unit/environment tests/unit/agent/skills tests/unit/models -q`

---

## 1. `Environment` 执行环境端口与本机实现

`Environment`（`ello_agent/environment/base.py`）是工具读写文件和执行命令的唯一端口，按会话绑定，结构参考 E2B 的 `files` / `commands` 划分，方便未来无缝切换容器或远端沙箱。

### 1.1 端口接口契约

| 子端口 | 核心方法 | 语义与约束 |
| :--- | :--- | :--- |
| `Environment` | `cwd`、`platform`、`files`、`commands`、`aclose()` | `aclose()` 幂等终止所有由本环境 `spawn` 的进程组 |
| `FileSystem` | `read(text\|bytes)`、`write`、`get_info`、`exists`、`list(depth)`、`remove`、`rename`、`make_dir` | 相对路径以 `cwd` 为基准；文本读取按 UTF-8 解码（非法字节替换为 `U+FFFD`）；`list` 与 `remove` 均不跟随符号链接目录；`rename` 不覆盖已存在目标（抛 `FileExistsError`） |
| `Commands` | `run(cmd, cwd, envs, timeout, max_output_bytes, on_stdout, on_stderr)`、`spawn(cmd, cwd, envs)` | `cmd` 为 `str` 时以 `bash -c` 运行，为非空序列时直接 `exec`；非零退出码不抛异常；`spawn` 启动后台 `Process`（stdin 管道、stderr 合并进 stdout、无超时） |
| `Process` | `read(offset, timeout)`、`write_stdin`、`close_stdin`、`wait`、`kill` | 合并输出缓冲上限 `PROCESS_BUFFER_CHARS = 1_000_000` 字符；溢出丢弃旧字符并通过 `ProcessOutput.dropped` 如实报告 |

失败全部使用 Python 标准异常：`FileNotFoundError`、`IsADirectoryError`、`NotADirectoryError`、`PermissionError`、`FileExistsError`、`TimeoutError`、`BrokenPipeError`。

### 1.2 `LocalEnvironment` 的工程安全保障

`LocalEnvironment`（`ello_agent/environment/local.py`）负责本机执行，核心保障包括：

- **非阻塞 IO**：所有本机文件读写与目录遍历均经 `asyncio.to_thread` 下沉线程池，不阻塞事件循环。
- **可选目录白名单（`roots`）**：构造时传入 `roots: tuple[Path, ...]` 时，`_resolve()` 与 `_workdir()` 会校验目标真实路径必须落在授权目录内，越界抛 `PermissionError`。
- **进程组全树回收**：`run()` 与 `spawn()` 均以 `start_new_session=True` 启动子进程；发生超时、任务取消或 `aclose()` 时，向整个进程组发送 `SIGTERM`，等待 2 秒后仍有残留则发送 `SIGKILL`，防止孤儿进程泄漏。
- **输出流头尾各半截断**：`run()` 默认每路流上限 `DEFAULT_MAX_OUTPUT_BYTES = 1_048_576`（1 MiB），超限时保留头尾各一半字节并在中间插入 `[... N bytes omitted ...]`；实时回调 `on_stdout`/`on_stderr` 仍收到全部原始文本。
- **内置 `rg` 隔离暴露（`link_bundled_tools`）**：只将 `ripgrep-bin` 提供的 `rg` 符号链接到独立目录，避免将服务端自身的 `python`、`pytest` 污染进用户命令的 `PATH`。

### 1.3 内置项目指令与环境信息来源

`Agent` 装配 `environment` 时会自动挂载两个 `_LoadOnce` 上下文源（首次 `build()` 读取并缓存，保持 Prompt Cache 前缀稳定）：
- **`ProjectInstructionsSource`**：按外层到内层顺序加载 `UserLibrary` 用户级指令，以及从 git 根目录到 `cwd` 沿途每一级的 `AGENTS.md` 与 `ELLO.md`（同目录 `AGENTS.md` 在前，去空白后重复则去重），包裹在 `<project-instructions path="...">` 标签内。
- **`EnvironmentInfoSource`**：注入 `<environment>`，包含 `cwd`、平台标识（`uname -sr`，超时 5s）、当天 UTC 日期与是否位于 git 仓库内。

---

## 2. Skills 加载体系与服务端五源探测

Skills 用于按需加载特定任务的指令包（`<name>/SKILL.md`），在内核与服务端分为两层协同工作。

### 2.1 内核加载与 `SkillCatalogSource`（`ello_agent/skills/`）

1. **格式校验**：`SKILL.md` 体积上限 `MAX_SKILL_BYTES = 64 KiB`；frontmatter 必填 `name`（必须与目录名完全一致，满足 `^[a-z0-9]+(-[a-z0-9]+)*$` 且 `≤ 64` 字符）与 `description`（合并空白后 `≤ 1,024` 字符），可选布尔字段 `disable-model-invocation`（默认 `False`）；正文不可为空。
2. **两级合并与白名单**：`SkillLoader` 合并项目级（`<git_root>/.ello/skills`）与用户级（`UserLibrary`），同名时**项目级覆盖用户级**；当 `AgentSpec.allowed_skills` 非 `None` 时强制按白名单过滤（空集合表示禁用全部 skill）。
3. **目录注入与预算控制**：`SkillCatalogSource` 在首次 `build()` 时将所有 `model_invocable=True` 的 skill 渲染进 `<available-skills>` 系统指令并缓存。字符总预算 `CATALOG_BUDGET = 8,000`（约 2k token）：超出时按技能数均分截断描述；若单条可用描述不足 `20` 字符则退化为只列名称。每次模型调用 `skill` 工具时实时重读磁盘文件，不读缓存。

### 2.2 服务端五源探测（`ello/services/harness/skills.py`）

前端悬浮说明卡、`/skill:<name>` 斜杠补全与多 Harness 发现由 `SkillProbeService` 统一提供，通过 `asyncio.gather` + `asyncio.to_thread` 并发扫描 5 类目录并按固定优先级合并：

```text
优先级（高覆盖低）：project (4) > bot (3) > personal (2) > plugin (1) > builtin (0)
```

| 来源（`SkillSource`） | 默认扫描路径 | 典型用途 |
| :--- | :--- | :--- |
| `project` | `<project_root>/.ello/skills`、`<project_root>/.agents/skills` | 当前仓库专属工作流与规范 |
| `bot` | `<bot_root>/skills`、`<bot_root>` | 单个 Bot 绑定的私有技能 |
| `personal` | `ello serve` 实际装配仅扫 `$ELLO_HOME/skills`（`core/runtime.py`）；独立构造且不传 `personal_roots` 时默认扫 `~/.ello/skills`、`~/.agents/skills`、`~/.gemini/config/skills` | 本机用户级通用技能 |
| `plugin` | 由插件装配传入的 `plugin_roots` | 外部插件扩展技能 |
| `builtin` | `ello.skills_builtin.BUILTIN_SKILLS_ROOT` | Ello 内置默认技能 |

探测特性：
- **非致命容错**：单个损坏或超限的 `SKILL.md` 写入 `SkillProbeResult.problems[]`，绝不中断其余技能的发现。
- **多行描述与斜杠镜像**：保留 frontmatter 多行 `description`（及可选 `details` 或正文前 3 行摘录）支撑 UI 悬浮卡片，同时为每个技能生成 `slash_command = "/skill:<name>"`。

---

## 3. 模型解析与双预算重试策略

### 3.1 `ModelProfile`、`FileModelResolver` 与参数覆盖

- **`ModelProfile`（`models/profile.py`）**：声明单个上游模型的 `api_model`、`base_url`、`api_key` 或 `api_key_env`（二选一互斥）、`http_headers`、`context_window`、`max_output_tokens`、`reasoning_effort`、`image_input`。
- **`FileModelResolver` / `FileResolver`（`models/file_resolver.py` & `ello/core/settings.py`）**：当 `[models] source = "file"` 时，每次 `resolve(ref)` 从 `models.json` 读取快照，解析 `primary`（取 `default`）、`auxiliary` 或显式模型 ID，并复用共享 `ModelClientPool`。

`models.json` 真实结构样例（对应 `ModelFile` / `FileModel`）：

```json
{
  "default": "gpt-5.4",
  "base_url": "http://127.0.0.1:3425/v1",
  "api_key": "你的网关密钥",
  "models": [
    {
      "id": "gpt-5.4",
      "name": "GPT-5.4",
      "context": 200000,
      "output": 16000,
      "images": true,
      "efforts": ["low", "medium", "high"]
    },
    {
      "id": "fastai-deepseek/deepseek-v4.1-flash",
      "name": "DeepSeek Flash",
      "context": 128000,
      "output": 8192,
      "images": false,
      "efforts": []
    }
  ]
}
```
- **允许覆盖的生成参数**：`ResolvedModel.with_params()` 仅允许定义层与会话层覆盖 `reasoning_effort`、`temperature`、`max_output_tokens`、`top_p`、`fast`、`service_tier`（传 `None` 表示移除该键；若 `reasoning_effort` 不在模型声明的 `efforts` 列表中则记录告警并省略）。

### 3.2 `RetryPolicy` 双预算与错误分类（`models/retry.py`）

`ReActLoop._send()` 通过 `tenacity.AsyncRetrying` 结合 `RetryPolicy`（对应 `config.toml` 的 `[model_retry]` 段）控制瞬时故障重试，**底层 OpenAI SDK 客户端固定 `max_retries=0`**，避免双重重试。

| 配置项 | 默认值 | 含义 |
| :--- | :--- | :--- |
| `request_max_retries` | `3` | **未收到任何流式事件前**失败的额外重试预算 |
| `stream_max_retries` | `3` | **已收到流式增量后**中途断流或失败的额外重试预算（两类独立计数） |
| `max_delay_ms` | `30_000` | 单次重试等待上限（毫秒）；默认 30 秒 |

退避与重试判定规则：
1. **可重试集合（`is_retryable`）**：HTTP 状态码 `408`、`409`、`429` 或 `≥ 500`；无状态码的 `OpenAIError`、`httpx.TransportError`、`TimeoutError`、`IncompleteResponseError` 及 `APIConnectionError`/`APITimeoutError`。
2. **退避计算（`RetryPolicy.delay`）**：
   - 优先读取上游响应头 `Retry-After-Ms` 或 `Retry-After`（支持秒数或 HTTP-date）；若服务端建议等待时间超过 `max_delay_ms`，**直接放弃重试并失败**，防止运行无限挂起。
   - 无服务端建议时采用截断指数退避加半区间随机抖动：
     ```text
     delay = min(max_delay_ms / 1000, 0.5 * 2^(attempt - 1)) * uniform(0.5, 1.0)
     ```
3. **流式重试回滚信号**：每次决定重试时清空 `_inflight` 用量并发出 `ModelRetrying(attempt, delay, error)`，通知上游 UI/消费者丢弃本次已渲染的半截流式增量。

```mermaid
flowchart TD
    Err["模型请求抛出异常 exc"] --> IsMod{"is_model_error(exc)?"}
    IsMod -- "否" --> RaiseRaw["原样抛出 (非模型错误)"]
    IsMod -- "是" --> Bucket{"失败前是否已收到\n流式增量 (streamed)?"}
    Bucket -- "否 (首帧前)" --> CntReq["request 计数 +1\n对照 request_max_retries (默认 3)"]
    Bucket -- "是 (流中途)" --> CntStr["stream 计数 +1\n对照 stream_max_retries (默认 3)"]
    CntReq --> CanRetry{"attempt <= 预算 且\nis_retryable(exc)?"}
    CntStr --> CanRetry
    CanRetry -- "否" --> Classify["classify_model_error()\n映射 B2006 / C1001~C1004 并抛出"]
    CanRetry -- "是" --> HasRA{"响应头含 Retry-After\n或 Retry-After-Ms?"}
    HasRA -- "是" --> CheckCap{"suggested <= max_delay_ms?"}
    CheckCap -- "否" --> Classify
    CheckCap -- "是" --> WaitRetry["清空 _inflight -> 发 ModelRetrying\n等待 delay 秒后重发"]
    HasRA -- "否" --> Backoff["指数退避 0.5*2^(attempt-1)\n截断至 max_delay_ms * uniform(0.5, 1.0)"]
    Backoff --> WaitRetry
```
4. **最终错误映射（`classify_model_error`）**：重试耗尽或不可重试时，保留原始异常链并映射为对外安全的稳定错误码：

| 上游特征 | 映射异常 | 错误码 | 后续动作 |
| :--- | :--- | :--- | :--- |
| HTTP `400`/`413` 且响应体命中上下文溢出特征词（如 `context_length_exceeded`、`prompt is too long` 等） | `ContextOverflowError` | `B2006` | `ReActLoop` 自动触发一次 `reactive` 压缩后重发 |
| HTTP `401` / `403` | `ModelAuthError` | `C1002` | 立即失败（不重试） |
| HTTP `429` | `ModelRateLimitedError` | `C1003` | 预算耗尽或 `Retry-After` 超限时失败 |
| HTTP `408` 或 `TimeoutError` / `httpx.TimeoutException` / `APITimeoutError` | `ModelTimeoutError` | `C1004` | 预算耗尽后失败 |
| 其他模型/网络错误 | `ModelProviderError` | `C1001` | 预算耗尽或不可重试时失败 |
