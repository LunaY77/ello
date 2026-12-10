# 本地快速上手、模型/CLI 接入与常见排障

> **Agent 速查卡**
> - **源码入口**：`python/packages/ello/src/ello/core/settings.py`、`cli/serve.py`、`core/lock.py`、`services/harness/`
> - **核心职责**：5 分钟本地从零拉起 `ello serve` 与 Web/Electron 客户端；配置 OpenAI/Magpie/外部 CLI Harness；隔离 `ELLO_HOME` 联调；覆盖 Top 10 高频报错排障。
> - **不可违反的边界**：`config.toml` 全段落启用 `extra="forbid"`，严禁写入已废弃键（`primary_model`、`auxiliary_model`、`[connectors.feishu]` 等）；绝不手动删除 `run/serve.lock`；生产/联调密钥只经环境变量注入，绝不提交进 Git。
> - **相关文档**：[配置、错误码与可观测性](../operations/config-errors-and-observability.md) · [全栈开发实战](./fullstack-feature-walkthrough.md) · [工程规范](../architecture/engineering.md)
> - **验证命令**：`cd python && uv run pytest tests/unit/config/ tests/unit/test_lock.py -q`

---

## 1. 五分钟从零跑通（最小可运行路径）

### 第 1 步：安装前后端依赖

```bash
# 1) 后端（Python 3.12+ / uv）
cd python && uv sync

# 2) 前端与 Electron 桌面端（Node 22+ / pnpm）
cd ../client && pnpm install
```

### 第 2 步：准备最小合法 `~/.ello/config.toml`

Ello 默认从 `$ELLO_HOME`（缺省 `~/.ello`）读取 `config.toml` 与 `.env`。**所有配置节都开启了 `extra="forbid"`，照抄旧文档里的 `primary_model` 或 `[connectors.feishu]` 会直接启动崩溃**。按你的场景任选下面三种模板之一即可：

#### 场景 A：直连 OpenAI 官方 Responses API

```toml
# ~/.ello/config.toml
timezone = "Asia/Shanghai"

[models]
source = "config"

[models.profiles."gpt-5.4"]
api_model = "gpt-5.4"
base_url = "https://api.openai.com/v1"
api_key_env = "OPENAI_API_KEY"
context_window = 200000
max_output_tokens = 16000
reasoning_effort = "medium"
image_input = true

[models.roles]
primary = "gpt-5.4"
```

在 `~/.ello/.env` 放入密钥并收紧权限：

```bash
umask 077
printf 'OPENAI_API_KEY=sk-proj-你的密钥\n' > ~/.ello/.env
chmod 600 ~/.ello/config.toml ~/.ello/.env
```

#### 场景 B：接入本地 Magpie 网关（支持 `source = "config"` 或 `source = "file"`）

```toml
# ~/.ello/config.toml
timezone = "Asia/Shanghai"

[models]
source = "config"

[models.profiles.flash]
api_model = "fastai-deepseek/deepseek-v4.1-flash"
base_url = "http://127.0.0.1:3425/v1"
api_key_env = "MAGPIE_KEY"

[models.roles]
primary = "flash"
```

若使用 Magpie 自动同步的模型清单（`models.json`），把 `[models]` 改为：

```toml
[models]
source = "file"
file = "~/.ello/models.json"
```

#### 场景 C：只用外部 CLI Harness（Claude Code / Codex / Agy）

如果不打算走 Native 模型，只需保留最简 `[api]` / `[harness]` 即可（`[models]` 留空不影响外部 CLI Bot 运行）：

```toml
# ~/.ello/config.toml
timezone = "Asia/Shanghai"

[harness.claude_code]
bin = "claude"
env_pass = ["ANTHROPIC_API_KEY", "HTTPS_PROXY"]

[harness.antigravity]
bin = "agy"
mode = "auto"
dangerously_skip_permissions = true
```

### 第 3 步：启动服务端并查看 Token

```bash
cd python
uv run ello doctor   # 先跑一遍体检，确认配置语法与本机依赖没问题
uv run ello serve    # 默认监听 127.0.0.1:8765，首次启动自动建库与生成随机 Token
```

另开一个终端获取 Bearer Token：

```bash
cd python && uv run ello token
```

### 第 4 步：启动客户端并发出第一条消息

- **Web 开发版**：`pnpm --dir client --filter @ello/app dev`（默认打开 `http://localhost:5173`）
- **Electron 桌面开发版**：`pnpm --dir client desktop:dev`

在客户端连接页填入地址 `http://127.0.0.1:8765`（**不要加 `/v1`**）和上一步拿到的 Token，新建 Bot 或进入默认会话发送首条消息即可。

---

## 2. 接入外部 CLI Harness（Claude Code / Codex / Agy）

| Harness ID | 本地 CLI 命令 | 前置检查命令 | `config.toml` 配置位置 |
| :--- | :--- | :--- | :--- |
| `claude` | `claude` | `which claude && claude --version` | `[harness.claude_code]`（`bin`、`env_pass`） |
| `codex` | `codex` | `which codex && codex --version` | 从 `PATH` 与 `execution.env_allow` 继承环境 |
| `agy` | `agy` | `which agy && agy --version` | `[harness.antigravity]`（`bin`、`mode`、`dangerously_skip_permissions`、`model`、`effort`、`timeout`、`env_pass`） |

注意事项：
1. **环境变量白名单隔离**：Ello 启动子进程时默认只透传 `[execution].env_allow` 中的基础变量（`PATH`/`HOME`/`LANG` 等），**不会把你当前终端的所有 API Key 盲目传给外部 CLI**。如果需要透传特定代理或密钥，请显式加入 `[harness.claude_code].env_pass` 或 `[harness.antigravity].env_pass`。
2. **个人订阅制 CLI 防封号红线**：使用个人订阅登录态的外部 CLI 跑定时工作流时，频率必须 `≥ 15` 分钟且禁止 `parallel` 重叠，否则会被控制面拦截（高频/并发自动化请改用 API Key 模式的 `native` Harness）。

---

## 3. 隔离 `ELLO_HOME` + 动态端口真机联调（复制即用）

调试新功能或复现问题时，**绝不要污染你自己的 `~/.ello` 生产数据**。直接用临时目录 + 动态端口起一套独立环境：

```bash
# 1) 创建隔离的 ELLO_HOME 与最小配置
export DEV_HOME="$(mktemp -d /tmp/ello-dev.XXXXXX)"
export ELLO_HOME="$DEV_HOME"
export ELLO_API_TOKEN="dev-token-$(date +%s)"
export ELLO_LOG_FORMAT="dev"
export ELLO_API__PORT="18765"

cat > "$ELLO_HOME/config.toml" <<'EOF'
timezone = "Asia/Shanghai"
[logging]
level = "DEBUG"
EOF

# 2) 在隔离目录启动真实后端（终端 1）
(cd python && uv run ello serve)

# 3) 拉起独立 Electron 实例联调（终端 2）
#    - ELLO_HOME="$DEV_HOME"：指向隔离目录（启动后在连接页填写 http://127.0.0.1:18765）
#    - ELLO_DESKTOP_DISABLE_SINGLE_INSTANCE=1：允许与正式版 Ello 同时运行
#    - ELLO_DESKTOP_DISABLE_TRAY=1：不抢占系统托盘图标
#    - --use-mock-keychain：避免 macOS 开发版反复弹出 Keychain 授权框
ELLO_HOME="$DEV_HOME" \
ELLO_DESKTOP_DISABLE_SINGLE_INSTANCE=1 \
ELLO_DESKTOP_DISABLE_TRAY=1 \
pnpm --dir client desktop:dev -- --use-mock-keychain
```

联调结束后直接 `rm -rf "$DEV_HOME"` 即可彻底清理。

---

## 4. 启动与故障排障决策树

```mermaid
flowchart TD
    S["启动 ello serve 或发起请求失败"] --> Q1{"ello serve 进程本身起不来?"}
    Q1 -- "是" --> C1{"报错含 Extra inputs are not permitted?"}
    C1 -- "是" --> F1["删掉废弃键 (primary_model / [connectors.feishu])\n改用 [models.profiles.*] + [models.roles]"]
    C1 -- "否" --> C2{"报错端口占用或已有实例?"}
    C2 -- "端口 8765 占用" --> F2["lsof -i :8765 查进程，或设 ELLO_API__PORT 换端口"]
    C2 -- "锁冲突" --> F3["先停掉已运行的 ello serve\n切忌手动 rm run/serve.lock"]

    Q1 -- "否 (服务已启动)" --> Q2{"HTTP 返回 4xx / 5xx?"}
    Q2 -- "401 / CORS" --> F4["核对 uv run ello token 与 [api].cors_origins\n地址末尾不要带 /v1"]
    Q2 -- "409 冲突" --> F5["按错误码分流: REVISION/ETAG 刷新重试\nRUN_ACTIVE 等运行结束 / STALE_DISPATCH 立即停手"]
    Q2 -- "422 / 403 合规" --> F6["422 WORKFLOW_CLI_COMPLIANCE_VIOLATION: 改间隔>=15m 或切 native\n403 TOS_VIOLATION: 触发运行时条款熔断，切 API Key 模型"]
    Q2 -- "B2201 / SSE 异常" --> F7["B2201: 检查外部 CLI 是否在 PATH 且可执行\nSSE resync_required: 查是否长时间断网或积压超限，刷新全量快照"]
```

---

## 5. Top 10 常见报错排障清单

| # | 典型现象 / 错误码 | 真实根因 | 立即修复动作 |
| :-: | :--- | :--- | :--- |
| 1 | `Extra inputs are not permitted` 启动崩溃 | `config.toml` 里写了旧版键（`primary_model`、`auxiliary_model`、`channels`、`[connectors.feishu]`）或拼错字段 | 对照 [配置参考](../operations/config-errors-and-observability.md#1-分层配置系统settings--configtoml) 改为 `[models.profiles.*]` + `[models.roles]`；飞书等连接器改为启动后经 `/v1/connectors` 或桌面端添加 |
| 2 | `run/serve.lock` 提示已有实例运行 | Ello 使用内核 `flock` 持有排他锁；文件存在本身不代表加锁，报错说明真的有另一个进程占着这个 `ELLO_HOME` | **切忌手动 `rm run/serve.lock`**；用 `lsof "$ELLO_HOME/run/serve.lock"` 找到并停止旧进程，或换一个隔离 `ELLO_HOME` |
| 3 | `Address already in use`（8765 端口占用） | 本机已有另一个 `ello serve` 或其他服务占用 `127.0.0.1:8765` | 用 `lsof -i :8765` 排查，或在联调时设置 `ELLO_API__PORT=18765` |
| 4 | 任务失败 `B2201`（`TASK_FAILED`）且提示找不到命令 | 选用了 `claude` / `codex` / `agy` Harness，但镜像或当前 `PATH` 中未安装对应 CLI | 运行 `which claude` 等核查；在 `config.toml` 的 `[harness.*].bin` 写绝对路径，或 Docker 场景改用 `native` / 自建带 CLI 的派生镜像 |
| 5 | `401 UNAUTHORIZED` 或浏览器报 CORS 跨域错误 | Token 不匹配（读错了本地/远端 `ELLO_HOME`）、URL 多写了 `/v1`，或 Web 来源不在 `[api].cors_origins` | 执行 `uv run ello token` 重新复制；确认连接地址为 `http://127.0.0.1:8765`；Web 自定义域名加入 `[api].cors_origins`（不要写 `*`） |
| 6 | 日志出现 `SlowTransactionError` | SQLite 写事务（`db.uow()`）内意外做了网络请求、文件大 IO 或耗时超过慢事务阈值 | 把外部 IO / LLM 调用移出 `async with db.uow():` 代码块，事务内只做纯 DB 读写与 `uow.track()` |
| 7 | 各类 `409` 冲突（`REVISION_CONFLICT` / `ETAG_CONFLICT` / `RUN_ACTIVE` / `STALE_DISPATCH`） | 并发写入版本号过期、会话正在跑 Run，或 Swarm Worker 拿了被重派后的旧 `dispatch_id` | `REVISION_CONFLICT` / `ETAG_CONFLICT` / `RUN_ACTIVE` 均可刷新后重试；`STALE_DISPATCH` 不可重试，Worker 必须立即停止该任务 |
| 8 | `422 WORKFLOW_CLI_COMPLIANCE_VIOLATION` vs `403 TOS_VIOLATION` | 前者在**创建/更新工作流校验阶段**拦截个人订阅制 CLI 的 `< 15m` 高频或 `parallel` 配置；后者在**运行期**触发上游服务条款熔断 | 将高频/并发定时任务切到 API Key 驱动的 `native` Harness，或把周期调至 `≥ 15` 分钟且 `overlap_policy = "skip"` |
| 9 | 前端反复收到 SSE `resync_required` 并陷入重拉循环 | 客户端断线过久导致 `Last-Event-ID` 落后于服务端 `change_events` 保留窗口，或代理缓存了 SSE 响应 | 反代必须配置 `proxy_buffering off` 与 `proxy_read_timeout >= 120s`；排查客户端是否在 `resync_required` 后正确推进了最新 `cursor` |
| 10 | 开启了 Langfuse 却在界面看不到 Trace | 未安装 `uv sync --extra tracing`、`LANGFUSE_SECRET_KEY` 未导出，或本地 Langfuse 容器未起导致静默降级 | 调 `curl -H "Authorization: Bearer $(uv run ello token)" http://127.0.0.1:8765/v1/observability/status` 检查 `langfuse_configured` 与 `export_health.last_error` |
