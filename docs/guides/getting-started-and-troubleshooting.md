# 本地快速上手、多工作树隔离与排障指南

本文档面向新进组工程师，说明本地工具链准备、三二进制（`ello-server`、`ello`、`ello-node`）编译、Electron 40 桌面端一键开发启动、多 Git Worktree 并行隔离联调、四类执行引擎与远程节点接入，以及基于 `ello doctor` 与 `ello logs` 的症状排障决策树。

- **源码目录**：`server/cmd/{ello-server,ello-node}/`、`server/script/`、`cli/cmd/ello/`、`client/packages/desktop-electron/`
- **关联文档**：[系统总览与宏观架构](../architecture/overview.md) · [Electron 40 桌面端实现](../frontend/desktop-electron.md) · [配置、错误码与可观测性](../operations/config-errors-and-observability.md) · [启动托管、配对与多机节点](../features/01-startup-pairing-and-multihost.md)

---

## 1. 本地环境准备与三二进制构建

### 1.1 工具链版本要求

| 工具链 | 版本要求 | 用途与关键约束 |
| :--- | :--- | :--- |
| **Go** | `Go 1.25+`（`go.work` 声明 `go 1.25.7`） | 编译 `server/` 与 `cli/` 双模块；全程使用纯 Go SQLite 驱动（`CGO_ENABLED=0`），跨平台禁用 UPX 壳压缩 |
| **Node.js & pnpm** | `Node.js >= 22.18`（推荐 Node 24 LTS）、`pnpm 10` | 安装与构建 `client/` 三包工作区及 `integrations/magpie` 插件（仓库根目录不设 `package.json`，统一由顶层 `Makefile` 调度） |
| **静态检查与代码生成** | `golangci-lint 2.x`、`protoc`、`hz` | Go 双模块静态检查（`.golangci.yml` 使用 `version: "2"`）；修改 `idl/public/*.proto` 时重生成路由与 `docs/openapi.json` |

### 1.2 三二进制编译与前端依赖安装

```bash
# 1. 编译三个物理隔离的二进制至 dist/bin/<goos>-<goarch>/{ello-server,ello,ello-node}
make build

# 2. 将 ello-server 与 ello 暂存至 Electron 资源目录（注意：仅暂存这两个二进制，不含 ello-node）
bash server/script/build.sh --stage-electron

# 3. 安装 client/ 工作区全部前端与桌面端依赖
pnpm --dir client install
```

三个二进制的职责严格正交：
- **`ello-server`**：唯一有状态控制面守护进程，内嵌 41 张 SQLite 控制表（`00001_init.sql`）与 `<session_id>.v4.jsonl` 双存储，对外暴露单一 `/v1/*` HTTP/SSE/WS 接口（默认监听 `127.0.0.1:18421`）；
- **`ello`**：`cli/` 独立模块编译的零 `server/` 依赖 AX-First 命令行客户端（25 个一级入口 / 110 条可执行子命令，默认输出单行紧凑 JSON，内嵌离线 `openapi.json.gz` 与技能压缩包）；
- **`ello-node`**：零 SQLite / GORM / Hertz 依赖的无状态远程执行节点，通过反向 `WS /v1/hosts/bridge` 承接跨主机命令、文件与环境操作。

---

## 2. 服务发现与一键开发启动

全端（`ello-server`、`ello` CLI、Electron 桌面端）默认共享同一数据根目录 **`~/.ello`**（可通过环境变量 `ELLO_HOME` 或 `--data-dir` 覆盖）、默认回环地址 **`http://127.0.0.1:18421`** 与本机管理员凭据 **`~/.ello/api.token`**（`0600` 权限 / Windows 用户 SID DACL）。

### 2.1 `$ELLO_HOME/run/server.json` 自动服务发现

为避免每次手工粘贴端口与 Token，同时防止遗留僵尸文件误导客户端：

```mermaid
sequenceDiagram
  autonumber
  participant Client as "Electron 主进程 / ello CLI"
  participant RunFile as "$ELLO_HOME/run/server.json"
  participant Token as "$ELLO_HOME/api.token"
  participant Server as "ello-server serve (:18421)"

  Client->>RunFile: "读取 { url, pid, started_at } (校验非符号链接、<= 64 KiB)"
  alt PID 存活且 GET {url}/healthz 1,500ms 内返回健康
    Client->>Token: "防符号链接读取本机 api.token"
    Client->>Server: "复用存活实例直连 (自动兼容非 18421 动态端口)"
  else 未运行或旧 PID 已退出 (仅 Electron 主进程自动托管拉起)
    Client->>Server: "继承登录 Shell 环境拉起内置 ello-server serve --ready-file"
    Server->>Token: "执行 goose 迁移 00001_init.sql 并初始化 api.token"
    Server->>RunFile: "监听就绪后原子替换写入 run/server.json"
    Client->>Server: "读取凭据并打开主工作台窗口"
  end
```

### 2.2 两种日常本地开发启动方式

```bash
# 方式 A（推荐）：一键启动 Electron 40 桌面开发环境
# 自动构建 @ello/desktop-electron -> 复用或拉起 ello-server (:18421) -> 启动 Vite (:5173) -> 剥离 ELECTRON_RUN_AS_NODE 拉起真实桌面窗口
pnpm --dir client desktop:dev

# 方式 B：双终端分离启动（适合纯浏览器调试或频繁重启 Go 后端）
# 终端 1：启动 Go 控制面（默认 --data-dir ~/.ello --addr 127.0.0.1:18421）
(cd server && go run ./cmd/ello-server serve --config conf/dev.yaml)

# 终端 2：启动纯 Web 前端（访问 http://127.0.0.1:5173，连接地址填 http://127.0.0.1:18421，末尾不要加 /v1）
pnpm --dir client --filter @ello/app dev
```

启动后可随时通过独立 CLI 做自检与查阅内嵌文档：

```bash
./dist/bin/$(go env GOOS)-$(go env GOARCH)/ello doctor --ping
./dist/bin/$(go env GOOS)-$(go env GOARCH)/ello whoami
./dist/bin/$(go env GOOS)-$(go env GOARCH)/ello skills get ello-help
```

---

## 3. 多 Worktree 并行隔离联调

在同一台开发机上同时推进多个分支或运行破坏性测试时，**严禁共用日常 `~/.ello` 数据目录，也严禁向 `~/.claude` 或 `~/.codex` 写入测试配置**。使用以下隔离环境变量可在同一台机器上安全并开多套前后端与桌面窗口：

```bash
# 1. 创建独立临时数据目录
WT_HOME="$(mktemp -d /tmp/ello-dev.XXXXXX)"

# 2. 在独立端口启动隔离 ello-server 并记录精确 PID
(cd server && go run ./cmd/ello-server serve \
  --config conf/dev.yaml \
  --data-dir "$WT_HOME" \
  --db "$WT_HOME/ello.db" \
  --addr 127.0.0.1:18499) &
SERVER_PID=$!

# 3. 启动指向同一 WT_HOME 与独立 Vite 端口的隔离 Electron 实例
ELLO_HOME="$WT_HOME" \
ELLO_DEV_APP_PORT=5199 \
ELLO_DESKTOP_DISABLE_SINGLE_INSTANCE=1 \
ELLO_DESKTOP_DISABLE_TRAY=1 \
pnpm --dir client desktop:dev

# 4. 调试结束后按精确 PID 清场（严禁使用 pkill / killall 误杀其他实例）
kill "$SERVER_PID"
rm -rf "$WT_HOME"
```

| 隔离环境变量 | 默认值 | 作用说明 |
| :--- | :--- | :--- |
| `ELLO_HOME` / `ELLO_DATA_DIR` | `~/.ello` | 隔离 SQLite `ello.db`、`sessions/*.v4.jsonl`、`logs/`、`api.token`、`run/server.json` 与 `bots/` |
| `ELLO_DEV_APP_PORT` | `5173` | 指定 Vite 开发服务器端口（`strictPort: true`，冲突立即报错不静默漂移） |
| `ELLO_DEV_API_PORT` | 读 `run/server.json` 或 `18421` | 显式覆盖开发期目标控制面端口 |
| `ELLO_DESKTOP_DISABLE_SINGLE_INSTANCE` | 未启用 | 设为 `1` 时跳过 `requestSingleInstanceLock()`，允许与正式版 Ello.app 同机并开 |
| `ELLO_DESKTOP_DISABLE_TRAY` | 未启用 | 设为 `1` 时禁用系统托盘常驻，关闭窗口直接退出进程 |

---

## 4. 四类执行引擎与远程节点接入

### 4.1 四类执行引擎（Harness）接入要求

| 引擎 (`HarnessID`) | 运行形态与底层协议 | 本地准备方式 | 关键运行特性 |
| :--- | :--- | :--- | :--- |
| **`native`** | `ello-server` 进程内运行 `server/pkg/agent/` ReAct 循环（无外部 CLI 子进程） | 配置 `OPENAI_API_KEY`、`ANTHROPIC_API_KEY`、`GEMINI_API_KEY` 或编写 `$ELLO_HOME/models.json` | 官方 Go SDK 直连（含 OpenAI Chat + Responses API），支持 17 个基础工具 + 5 个域工具与热重载模型表 |
| **`claude`** | 本机 `claude` CLI 子进程（双向 `stream-json` NDJSON stdio + `proc.TreeGuard`） | 本机安装并完成 `claude` 登录或配置 API 环境变量 | 支持运行中实时 Steering、交互式 `control_request` 工具审批与原生会话续接 |
| **`codex`** | 本机 `codex app-server` 子进程（双向 JSON-RPC 2.0 stdio + `proc.TreeGuard`） | 本机安装 `codex` 并完成登录或配置 `OPENAI_API_KEY` | 固定走 `codex app-server` 长会话协议，支持 `model/list` 活体模型探测（8s 限时 + 60s 缓存）与审批回调 |
| **`agy`** | 本机 `agy acp` 持久连接池（`ACPPool` ACP JSON-RPC 2.0 子进程池） | 在 `设置 -> 引擎` 完成 Google OAuth 登录或复用本机 `agy` 凭据 | 单 Run 取消不误杀共享池进程，内置合规 `CircuitBreaker` 熔断器与零计费 `/usage` 额度轮询 |

### 4.2 远程无状态执行节点（`ello-node`）接入

```bash
# 1. 在控制面（设置 -> 连接 或 CLI）生成 role=execution_node 的一次性配对 URI，在远端机器执行绑定
./ello-node join 'ello://pair?...' --name 'linux-builder'

# 2. 启动无状态节点，建立反向 WS /v1/hosts/bridge (JSON-RPC 2.0) 长连接
./ello-node start

# 3. 在远端机器自检节点连通性与能力集
./ello-node doctor
```

---

## 5. 基于 `ello doctor` 与 `ello logs` 的症状排障决策树

控制面所有结构化日志默认由 `server/pkg/logger`（Zap + Lumberjack）写入 **`$ELLO_HOME/logs/ello-server.jsonl`**（20 MiB × 5）与 **`$ELLO_HOME/logs/ello-error.jsonl`**（10 MiB × 3），且每个 HTTP 响应均携带 `X-Trace-ID` 与 `X-Request-ID`。排障时无需手工翻找日志文件，直接使用离线只读的 **`ello doctor`** 与 **`ello logs`** 即可精准定位：

```bash
# 1. 检查数据目录权限、run/server.json 存活状态、api.token 与 /healthz 连通性
ello doctor --ping

# 2. 离线检索最近 15 分钟的 ERROR 级别日志（即使 ello-server 已停止也能直接读取）
ello logs --errors --since 15m

# 3. 拿到前端报错弹窗或 HTTP 响应头中的 trace_id / run_id，一键串联整条调用链
ello logs --trace-id <32位十六进制trace_id>
ello logs --run <run_id>
```

```mermaid
flowchart TD
  Start["本地启动或请求异常"] --> Step1["运行 ello doctor --ping"]
  Step1 --> Alive{"ello-server 是否存活健康?"}

  Alive -- "未启动 / 启动即退" --> BootErr{"查看终端 stderr 或 ello logs --errors"}
  BootErr -- "address already in use" --> FixPort["检查 run/server.json 中存活 PID，或改传 --addr 127.0.0.1:0"]
  BootErr -- "writer_max_open_conns != 1" --> FixPool["SQLite WAL 写池强制单连接，恢复 writer_max_open_conns: 1"]
  BootErr -- "public listen refused" --> FixBind["默认仅允许回环绑定，使用 127.0.0.1:18421 或配好反向代理再显式放行"]

  Alive -- "健康在线" --> ReqErr{"客户端遇到哪类报错?"}
  ReqErr -- "Electron 报 app is undefined" --> FixEnv["父终端残留 ELECTRON_RUN_AS_NODE=1，执行 unset 或走 pnpm --dir client desktop:dev"]
  ReqErr -- "401 auth.unauthenticated" --> FixAuth["检查地址末尾是否误加了 /v1，核对客户端与服务端是否指向同一 ELLO_HOME"]
  ReqErr -- "403 auth.host_token_required" --> FixScope["当前处于单次运行 agent_run (ert_*) 令牌下，该管理命令仅限宿主机 api.token 调用"]
  ReqErr -- "422 common.validation_error" --> FixBindDTO["StrictBinder 拦截了未知 JSON 字段，执行 ello schema {关键词} 对照公开契约"]
  ReqErr -- "5xx / 上游引擎 502" --> FixTrace["复制报错中的 trace_id 执行 ello logs --trace-id {id} 查看边界栈帧与上游输出"]
```

### 高频报错与根因速查表

| 现象或 `domain.reason` 错误码 | 一手触发根因 | 解决步骤 |
| :--- | :--- | :--- |
| `401 auth.unauthenticated`（Web 连接页反复退回） | 连接地址填成了 `http://127.0.0.1:18421/v1`（多加了 `/v1`），或服务端运行在另一套 `--data-dir` | 地址统一填 `http://127.0.0.1:18421`；用 `ello doctor --ping` 核对 `data_dir` |
| `403 auth.host_token_required` | 在 Agent 子进程环境（携带 `ELLO_RUN_TOKEN=ert_*`）中调用了 `ello token`、`ello logs`、`ello devices` 等宿主机专属命令 | `agent_run` 角色仅拥有 25 项最小 Scope（可调 100 个 RPC），宿主机运维操作须在宿主终端由 `local_admin` 执行 |
| `409 common.revision_conflict` | 多端并发修改同一 Bot、`SOUL.md`、记忆或工作项导致 `expected_revision` / ETag 失配 | 重新读取最新实体拿到新 `revision` 后合并提交 |
| `409 common.conflict`（过期派发冲突） | 委派任务（`delegation_tasks`）已推进到新一轮 `active_dispatch_id`，旧派发会话仍尝试上报结果（`details` 含 `task_id`、`dispatch_id`、`active_dispatch_id`） | 单写围栏已生效，旧派发直接退出即可，无需重试 |
| `502 harness.auth_required` / `connector.auth_error` | 外部引擎（`claude`/`codex`/`agy`）或飞书/GitHub 连接器凭据过期（注意：`origin: 'upstream'`，并非 Ello 控制面 401） | 按界面内联登录引导卡重新登录对应引擎，或更新连接器密钥 |
| `503 session.stop_unknown` | 取消会话或释放委派锁时，底层子进程树尚未确认完全退出 | 控制面拒绝在进程存活未明时提前释放 `worktree_leases`，稍后调用 `ello delegate status` 或重试 `stop` |
| `db_slow_transaction`（日志告警 `> 100ms`） | 在 `DBPair.WriteTx` 闭包内混入了网络请求、子进程调用或大目录扫描 | 将所有外部 IO 移出 `WriteTx`，写事务内只做纯 SQL 读写与组装 `OutboxEvent` |
| 本地 `.html` 预览被网页预览板拦截 | 文件不在当前会话绑定的 `allowedLocalRoot` 工作树内，或本地 HTML 脚本发起了 `file://` XHR/fetch | 将静态 HTML 放在已绑定项目目录或 `$ELLO_HOME/worktrees/` 受管子目录下，且不通过脚本异步读取本地文件 |
