# 本地快速上手、服务发现与排障指南

本文档说明 Ello 本地开发环境的工具链要求、三二进制（`ello-server`、`ello`、`ello-node`）源码构建、Electron 桌面端自动服务发现与托管启动机制、四引擎接入方式及高频故障排查路径。
- **源码目录**：`server/cmd/{ello-server,ello-node}/`、`server/biz/app/`、`server/script/`、`cli/cmd/ello/`、`client/packages/desktop-electron/`
- **关联文档**：[系统总览](../architecture/overview.md) · [Electron 桌面端实现](../frontend/desktop-electron.md) · [配置、错误码与可观测性](../operations/config-errors-and-observability.md) · [启动、连接与多机节点规范](../product/01-startup-connection-and-multihost.md)

---

## 1. 环境依赖与三二进制构建

### 1.1 工具链基线

| 组件 | 版本要求 | 用途说明 |
| :--- | :--- | :--- |
| **Go** | `1.25+`（`go.work` 声明 `go 1.25.7`） | 编译 `server/` 与 `cli/` 双模块（全程 `CGO_ENABLED=0`，Windows 禁用 UPX） |
| **Node.js & pnpm** | `Node.js >= 22.18`（推荐 Node 24 LTS）、`pnpm 10` | 构建 `client/`（`@ello/desktop-contract`、`@ello/desktop-electron`、`@ello/app`） |
| **代码生成与静态检查** | `golangci-lint 2.x`、`protoc`、`hz` | Go 双模块静态检查，以及修改 `idl/` 后重新生成路由与 `docs/openapi.json` |

### 1.2 从零编译与安装

```bash
# 1. 编译三个独立二进制至 dist/bin/<goos>-<goarch>/{ello-server,ello,ello-node}
make build

# 2. 将 ello-server 与 ello 暂存进 Electron 打包资源目录（供桌面端直接拉起）
bash server/script/build.sh --stage-electron

# 3. 安装前端与桌面端依赖
pnpm --dir client install
```

---

## 2. 统一目录、服务发现与启动方式

全端（`ello-server`、`ello` CLI、Electron 桌面端）统一默认数据目录为 **`~/.ello`**（可通过 `ELLO_HOME` 或 `--data-dir` 覆盖），统一默认监听地址为 **`http://127.0.0.1:18421`**。

### 2.1 本机服务发现与自动托管流程

为消除手工复制端口与 Token 的摩擦，并防止僵尸文件指向已退出进程，三端围绕 `$ELLO_HOME/run/server.json` 协同发现本机控制面：

```mermaid
sequenceDiagram
    autonumber
    participant Desktop as "Electron 主进程 / ello CLI"
    participant Disc as "$ELLO_HOME/run/server.json"
    participant Token as "$ELLO_HOME/api.token"
    participant Server as "ello-server serve (:18421)"

    Desktop->>Disc: "读取 { url, pid, started_at }（校验常规文件与 0600 权限）"
    alt 发现文件存在且 PID 存活、/healthz 响应正常
        Desktop->>Token: "防符号链接读取本机 api.token"
        Desktop->>Server: "直接建立受控连接进入工作台"
    else 未运行或 PID 已失效（仅 Electron 桌面端托管拉起）
        Desktop->>Server: "继承登录 Shell 环境拉起内置 ello-server serve"
        Server->>Token: "首次启动执行 goose 迁移并初始化 api.token"
        Server->>Disc: "监听就绪后原子写入 run/server.json"
        Desktop->>Server: "读取凭据并静默进入工作台"
    end
```

**核心工程不变量**：
- **生命周期绑定**：`ello-server` 仅在控制面监听器开始接受连接后，才通过原子替换写入 `$ELLO_HOME/run/server.json`；优雅停机时校验记录的 `pid == os.Getpid()` 后再清理该文件，避免误删新实例发布的信息。
- **桌面端开箱即用**：打包态与开发态 Electron 启动时优先探测 `~/.ello/run/server.json`，未运行则自动拉起内置 `ello-server` 直接进入工作台；桌面窗口退出时优雅断开连接，不强杀正在后台运行长任务的守护进程（首次引导与远端配对交互见 [启动、连接与多机节点规范](../product/01-startup-connection-and-multihost.md)）。
- **CLI 自动寻址**：`ello` CLI 按 `--base-url` > `ELLO_URL` / `ELLO_BASE_URL` > 存活的 `$ELLO_DATA_DIR/run/server.json` > `http://127.0.0.1:18421` 顺序解析目标地址，本机端点自动读取 `$ELLO_DATA_DIR/api.token`。

### 2.2 常用本地启动模式

```bash
# 模式 A：一键启动 Electron 40 桌面开发环境（自动构建/定位并拉起 ello-server + Vite）
pnpm --dir client desktop:dev

# 模式 B：双终端独立启动（适合纯浏览器 Web 调试）
# 终端 1：启动控制面（默认 --data-dir ~/.ello --addr 127.0.0.1:18421）
(cd server && go run ./cmd/ello-server serve --config conf/dev.yaml)
# 终端 2：启动 Web 前端（http://127.0.0.1:5173，连接页填 http://127.0.0.1:18421，末尾不加 /v1）
pnpm --dir client --filter @ello/app dev

# 使用独立 CLI 执行只读诊断三连并阅读内嵌离线排障指南
./dist/bin/<goos>-<goarch>/ello version
./dist/bin/<goos>-<goarch>/ello doctor --ping
./dist/bin/<goos>-<goarch>/ello skills get ello-help
```

---

## 3. 四引擎与远端执行节点接入

### 3.1 四类执行引擎（Harness）配置对照

| 引擎 ID | 运行形态与本机命令 | 凭据与环境要求 | 关键协议与运行约束 |
| :--- | :--- | :--- | :--- |
| `native` | `ello-server` 进程内 `server/pkg/agent/` | `OPENAI_API_KEY`、`ANTHROPIC_API_KEY`、`GEMINI_API_KEY` 或 `$ELLO_HOME/models.json` | 官方一等 Go SDK 直连，支持通过 `$ELLO_HOME/models.json` 标准 JSON 清单热加载外部 OpenAI 兼容网关模型 |
| `claude` | 本机 `claude` CLI 子进程 | 本机已完成 `claude` 登录或环境变量注入 | 双向 `stream-json` 管道，支持运行中转向、工具审批回调与线程续接 |
| `codex` | 本机 `codex app-server` 子进程 | 本机已完成 `codex` 登录或 `OPENAI_API_KEY` | 标准输入输出 JSON-RPC 2.0 长会话协议（无 `codex exec` 降级分支），支持 `thread/rollback` |
| `agy` | 本机 `agy acp` 子进程 | 设置页 Google OAuth 登录或本机 `agy` 凭据 | ACP JSON-RPC 协议，内置代理环境变量清洗与 `403 harness.policy_violation` 合规熔断保护 |

> 个人订阅制外部 CLI（`claude` / `codex` / `agy`）用于定时自动化时，受合规守卫限制：最小调度间隔须 `>= 15` 分钟且禁止 `parallel` 并发重叠，违规返回 `422`。四引擎底层握手细节见 [多引擎执行协议](../backend/harness-protocols.md)。

### 3.2 跨主机无状态节点 `ello-node`

```bash
# 1. 在控制面生成 role=node 的一次性 ello://pair?v=1... 配对链接，在远端机器执行注册
./ello-node join 'ello://pair?v=1&...' --name 'linux-build-node'

# 2. 启动无状态节点，建立反向 WS /v1/hosts/bridge 长连接
./ello-node start
```

---

## 4. 隔离数据目录与多实例并行联调

在多 Worktree 并行开发或运行破坏性实验时，必须使用独立临时 `ELLO_HOME` 与非默认端口，严禁污染宿主机日常使用的 `~/.ello` 或覆写 `~/.claude`、`~/.codex` 配置：

```bash
DEV_HOME="$(mktemp -d /tmp/ello-dev.XXXXXX)"

# 终端 1：在隔离目录与独立端口启动 ello-server（自动写入 $DEV_HOME/run/server.json）
(cd server && go run ./cmd/ello-server serve \
  --config conf/dev.yaml \
  --data-dir "$DEV_HOME" \
  --db "$DEV_HOME/ello.db" \
  --addr 127.0.0.1:18499)

# 终端 2：启动隔离 Electron 实例（跳过单实例锁与系统托盘，Vite 绑定独立端口）
ELLO_HOME="$DEV_HOME" \
ELLO_DEV_APP_PORT=5199 \
ELLO_DESKTOP_DISABLE_SINGLE_INSTANCE=1 \
ELLO_DESKTOP_DISABLE_TRAY=1 \
pnpm --dir client desktop:dev
```

联调结束后按记录的真实 PID 精确执行 `kill <pid>` 并删除 `$DEV_HOME`，严禁执行 `pkill` 或 `killall`。

---

## 5. 启动与运行排障决策树

```mermaid
flowchart TD
    S["启动或连接异常"] --> Q1{"ello-server 进程能否启动?"}
    Q1 -- "启动失败" --> C1{"查看 stderr 首行报错"}
    C1 -- "address already in use" --> F1["检查 ~/.ello/run/server.json 对应存活实例，或传 --addr 127.0.0.1:0 改用动态端口"]
    C1 -- "writer_max_open_conns != 1" --> F2["SQLite WAL 强制单写连接，恢复 YAML 中 writer_max_open_conns: 1"]
    C1 -- "public listen address refused" --> F3["默认禁止直接绑定公网 IP，使用 127.0.0.1:18421 或显式核对反向代理并传 --allow-public"]

    Q1 -- "已启动" --> Q2{"桌面端 / Web / CLI 请求异常?"}
    Q2 -- "Electron 报 app is undefined" --> F4["父 Shell 残留 ELECTRON_RUN_AS_NODE=1；执行 unset ELECTRON_RUN_AS_NODE 或走 pnpm desktop:dev"]
    Q2 -- "401 auth.unauthenticated" --> F5["确认地址形如 http://127.0.0.1:18421（末尾不带 /v1），运行 ello doctor 核对数据目录与 api.token"]
    Q2 -- "409 冲突" --> F6["common.revision_conflict 重新拉取最新快照重试；common.conflict（过期派发）旧派发立即退场"]
    Q2 -- "422 common.validation_error" --> F7["StrictBinder 拦截未知 JSON 字段或参数覆盖，对照 docs/openapi.json 修正请求体"]
    Q2 -- "本地 HTML 预览被拒" --> F8["确认文件位于已授权项目工作区或 ~/.ello/worktrees/ 受管工作树下，且不含敏感凭据文件名"]
```

---

## 6. 高频错误码与根因速查表

| 现象或错误码 | 触发根因 | 处置步骤 |
| :--- | :--- | :--- |
| `database.writer_max_open_conns must be 1` | 配置把 SQLite 写连接池改为了大于 1 | 保持 `writer_max_open_conns: 1`、`reader_max_open_conns: 4` |
| `agent_run_loopback_required` | `RoleAgentRun`（`ert_*`）令牌尝试经非回环地址访问 `/v1/*` | Agent Run 令牌物理限制仅允许本机回环或 UDS 访问，确保 `ELLO_URL` 指向 `127.0.0.1` / `unix://` |
| `401 auth.unauthenticated` / 连接页反复吊销 | 连接地址末尾误加 `/v1`，或目标 `ello-server` 使用了另一套 `--data-dir` | 去掉末尾 `/v1`；核对 `ello doctor --ping` 中的 `base_url` 与 `data_dir` |
| 需要随时查阅 CLI 命令或排障步骤 | 离线或需要按当前环境裁剪的命令手册 | 执行 `ello skills get ello`（主指南）、`ello skills get ello --reference <topic>` 或 `ello skills get ello-help`（默认原始 Markdown，详见 [AX-First CLI 与技能分发架构](../backend/cli-ax-and-skills-architecture.md)） |
| `422 common.validation_error` | 请求 JSON 含 Proto 未声明字段、尾随字符，或企图在 Body 中覆写 Path/Query 同名字段 | `pack.NewStrictBinder()` 默认开启 `DisallowUnknownFields`，严格按 `docs/openapi.json` 传参 |
| 日志出现 `slow write tx (>100ms)` 告警 | 在 `DBPair.WriteTx` 事务闭包内执行了网络请求、文件扫描或子进程调用 | 将外部慢 IO 移出 `WriteTx`，写事务内仅执行纯 SQL 读写与组装 `[]dal.OutboxEvent` |
| `409 common.conflict`（过期派发） | Swarm 任务已被改派新 `dispatch_id`，旧 Worker 仍尝试写回状态 | 围栏令牌已失效，旧 Worker 必须立即终止当前派发，禁止重试 |
| `Refused to authorize sensitive local directory` | 内置浏览器尝试打开 `~/.ssh`、`~/.aws` 或 `$ELLO_HOME` 根目录下的敏感文件 | 仅允许预览用户授权项目工作区及 `~/.ello/worktrees/<project>/<wt>/` 下的静态 HTML |
| SSE 频繁收到 `resync_required` | 断流时长超出 `change_events` 保留窗口，或反向代理开启了响应缓冲 | 反向代理配置 `proxy_buffering off`；客户端按协议执行 `/v1/events/changes` 追平或快照重载 |
| macOS 开发版反复弹系统钥匙串授权框 | 未签名开发态 Electron 调用 `safeStorage` 读写远端主机加密凭据 | 本机连接直接走 `api.token` 免钥匙串；调试远端配对时可给 Electron 传 `--use-mock-keychain` |
| Langfuse 本地无追踪数据 | 未启动本地容器或未配置 `telemetry.otlp_endpoint` | 运行 `make langfuse-up`，并请求 `GET /v1/observability/status` 检查导出器计数与 `last_error` |
