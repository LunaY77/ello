# 本地快速上手、多引擎接入与排障指南

> **Agent 速查卡**
> - **源码入口**：`server/conf/{dev,prod,test}.yaml`、`server/biz/app/{cli_ops,options,serve}.go`、`server/script/build.sh`、`cli/cmd/ello/main.go`、`server/cmd/ello-node/main.go`
> - **核心职责**：5 分钟从零构建并拉起 Go `ello-server`、`ello` CLI 与 Web/Electron 40 客户端；配置模型与外部引擎；隔离临时数据目录联调；排查常见启动与运行报错
> - **不可违反的边界**：构建三二进制使用 `CGO_ENABLED=0` 且禁用 UPX；调试联调务必使用独立 `--data-dir` / `ELLO_HOME` 与动态端口，绝不污染 `~/.ello`；测试密钥只通过环境变量或 `.env` 注入，绝不提交进 Git
> - **相关文档**：[配置、错误码与可观测性](../operations/config-errors-and-observability.md) · [全栈开发实战](./fullstack-feature-walkthrough.md) · [工程基础](../architecture/engineering.md)
> - **验证命令**：`make build && make check`

---

## 1. 五分钟从零跑通

### 第 1 步：准备工具链与依赖

- **Go 1.25+**（`go.work` 要求 `go 1.25.7`）
- **Node.js >= 22.18**（推荐 Node 24 LTS）与 **pnpm 10**

```bash
# 编译三个独立二进制（dist/bin/<goos>-<goarch>/{ello-server,ello,ello-node}）
make build

# 安装前端依赖
pnpm --dir client install
```

### 第 2 步：启动控制面 `ello-server`

```bash
# 方式 A：源码直接运行开发配置（默认监听 http://127.0.0.1:18421）
(cd server && go run ./cmd/ello-server serve --config conf/dev.yaml)

# 方式 B：运行编译产物（支持指定数据目录与动态端口）
./dist/bin/<goos>-<goarch>/ello-server serve \
  --config server/conf/dev.yaml \
  --data-dir ~/.ello \
  --addr 127.0.0.1:18421
```

首次启动会自动执行嵌入式 `goose` 建表、生成本机管理凭据 `api.token` 与实例身份 `server_identity.json`。使用独立 `ello` CLI 查看令牌与健康体检：

```bash
./dist/bin/<goos>-<goarch>/ello doctor
./dist/bin/<goos>-<goarch>/ello token
```

### 第 3 步：启动 Web 或 Electron 40 桌面端

```bash
# Web 开发版（默认 http://127.0.0.1:5173）
pnpm --dir client --filter @ello/app dev

# 或启动 Electron 40 桌面端（若需打包内置 ello-server + ello，先跑 bash server/script/build.sh --stage-electron）
pnpm --dir client desktop:dev
```

在连接页填写控制面地址 `http://127.0.0.1:18421`（**末尾不要带 `/v1`**）与上一步获取的 Bearer Token，即可进入工作台。

---

## 2. 配置大模型与外部执行引擎

### 2.1 Native 引擎多 Provider 凭据

`server/pkg/agent/provider/` 原生支持三大官方 Go SDK，可通过环境变量或模型清单文件（`$ELLO_HOME/models.json`）配置：

- **OpenAI（Chat / Responses）**：`OPENAI_API_KEY`（可选自定义网关与 `models.json`，支持配合 `integrations/magpie` 热切换）
- **Anthropic**：`ANTHROPIC_API_KEY`
- **Google Gemini**：`GEMINI_API_KEY`

### 2.2 接入外部 CLI 引擎（Claude / Codex / Agy）

| 引擎 ID | 本机命令 | 前置检查 | 关键提醒 |
| :--- | :--- | :--- | :--- |
| `claude` | `claude` | `claude --version` | 双向 `stream-json` 管道，支持实时审批与转向 |
| `codex` | `codex` | `codex --version` | 主轨 `codex app-server` JSON-RPC 2.0，握手失败自动降级备轨 |
| `agy` | `agy` | `agy --version` | 直连 `agy --acp`，受身份、代理剥离与 `403 TOS_VIOLATION` 熔断保护 |

- 个人订阅制外部 CLI 跑定时工作流时，最小间隔须 `>= 15` 分钟且禁止 `parallel` 重叠（否则触发 `422 WORKFLOW_CLI_COMPLIANCE_VIOLATION`）。

### 2.3 连接远端无状态节点 `ello-node`

```bash
# 1. 在远端主机用控制面签发的配对 URI 完成注册
ello-node join "<pairing-uri>" --name "gpu-worker-1"

# 2. 启动节点常驻连接控制面 WS /v1/hosts/bridge
ello-node start
```

---

## 3. 隔离数据目录 + 动态端口本地联调

调试新功能时，请始终使用独立临时目录，避免影响日常 `~/.ello` 数据：

```bash
DEV_HOME="$(mktemp -d /tmp/ello-dev.XXXXXX)"

# 终端 1：启动隔离控制面（127.0.0.1:18499）
(cd server && go run ./cmd/ello-server serve \
  --config conf/dev.yaml \
  --data-dir "$DEV_HOME" \
  --db "$DEV_HOME/ello.db" \
  --addr 127.0.0.1:18499 \
  --token "dev-local-token")

# 终端 2：启动独立 Electron 开发实例（不抢占单实例锁与 5173 端口）
ELLO_HOME="$DEV_HOME" \
ELLO_DEV_APP_PORT=5199 \
ELLO_DESKTOP_DISABLE_SINGLE_INSTANCE=1 \
ELLO_DESKTOP_DISABLE_TRAY=1 \
pnpm --dir client desktop:dev
```

---

## 4. 启动与运行排障决策树

```mermaid
flowchart TD
    S["启动 ello-server 或请求失败"] --> Q1{"控制面进程启动失败?"}
    Q1 -- "是" --> C1{"端口被占用或配置校验失败?"}
    C1 -- "端口冲突" --> F1["检查占用端口或通过 --addr 127.0.0.1:0 改用动态端口"]
    C1 -- "YAML 校验失败" --> F2["核对 server.addr、sse_heartbeat_interval_ms > 0、writer_max_open_conns == 1"]
    C1 -- "内部桥接拒绝绑定" --> F3["--internal-addr 只允许回环地址 (127.0.0.1:0) 或 unix:// 路径"]

    Q1 -- "否 (已启动)" --> Q2{"HTTP / SSE 异常?"}
    Q2 -- "401 / 403 网络边界" --> F4["核对 ello token 与地址末尾不带 /v1；非回环访问需配置网络边界策略"]
    Q2 -- "409 冲突" --> F5["REVISION_CONFLICT / ETAG_CONFLICT / DIFF_STALE 刷新重试；STALE_DISPATCH 立即停止旧派发"]
    Q2 -- "422 / 403 合规" --> F6["422 WORKFLOW_CLI_COMPLIANCE_VIOLATION: 调整周期>=15m 或切 native；403 TOS_VIOLATION: 停止重试并切 API 模型"]
    Q2 -- "503 排水或宿主离线" --> F7["503 DESKTOP_HOST_UNAVAILABLE 检查桌面 HostBridge 连接；503 服务不可用等待重启恢复"]
```

---

## 5. 常见报错速查表

| # | 现象 / 错误码 | 常见原因 | 解决方法 |
| :-: | :--- | :--- | :--- |
| 1 | `database.writer_max_open_conns must be 1` | 修改 YAML 时把写池连接数改成了大于 1 的值 | SQLite WAL 强制单写连接，保持 `writer_max_open_conns: 1`、`reader_max_open_conns: 4` |
| 2 | `invalid internal bridge address` | 将 `--internal-addr` 设为 `0.0.0.0:*` 等公网网卡 | Internal Agent Bridge 仅允许本机回环或 `unix://`，恢复默认 `127.0.0.1:0` |
| 3 | `401 UNAUTHORIZED` | Token 与目标 `--data-dir` 不一致或客户端地址末尾多写了 `/v1` | 运行 `ello token` 核对，确认连接地址形如 `http://127.0.0.1:18421` |
| 4 | `422 VALIDATION_ERROR` | 请求体包含未知字段、尾随垃圾字符或企图通过 body 覆写 path/query 参数 | 对照 `docs/openapi.json` 修正请求字段（`StrictBinder` 开启 `DisallowUnknownFields`） |
| 5 | 日志打印慢写事务告警（`>100ms`） | `DBPair.WriteTx` 内意外执行了网络请求或同步大文件 IO | 将所有外部 IO 移出 `WriteTx`，事务内仅执行 SQL 读写并返回 `[]OutboxEvent` |
| 6 | `409 STALE_DISPATCH` | Swarm 旧派发尝试覆盖已被改派的新任务 | 不可重试；旧执行者立即停止本次派发任务 |
| 7 | `409 ETAG_CONFLICT` / `DIFF_STALE` | 工作区文件或 Git 状态已被其他编辑方修改 | 重新读取最新文件/Diff 后再提交变更 |
| 8 | `503 DESKTOP_HOST_UNAVAILABLE` | 在没有在线 Electron 桌面宿主的情况下调用 `computer_*` 动作 | 启动并连接桌面端壳建立 `WS /v1/hosts/bridge`，或改用支持无头降级的 `browser_*` |
| 9 | SSE 反复提示 `resync_required` | 断线时间过长超出重放窗口，或反向代理缓存了流响应 | 反代必须关闭缓冲（`proxy_buffering off`），客户端按协议先调用 `/v1/events/changes` 再必要时回退 `/v1/bootstrap` |
| 10 | Langfuse 无数据 | `telemetry.otlp_endpoint` 未配置、未启动本地容器或密钥缺失 | 运行 `make langfuse-up` 并检查 `GET /v1/observability/status` 的健康计数与 `last_error` |
