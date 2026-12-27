# 在 Linux 上用 Docker 常驻 Ello

需要 Docker Engine（支持 `host-gateway`）和 Docker Compose（`2.24.4+`）。单控制面容器配合单个命名数据卷即可独立运行，无需在服务器上安装桌面客户端。以下命令均在仓库的 `deploy/docker/` 目录执行。

镜像采用 Go 1.25 多阶段静态构建（`CGO_ENABLED=0`、`-trimpath`、`-ldflags="-s -w"`，不使用 UPX），运行阶段基于 `debian:bookworm-slim`，仅打包编译好的 `ello-server` 与 `ello` 两个原生二进制，以及 `bash`、`ca-certificates`、`curl`、`git`、`ripgrep`、`tzdata`，以非 root 用户 `ello:ello`（`10001:10001`）运行。

## 首次启动

```sh
umask 077
cp ello.env.example ello.env
cp config.example.yaml config.yaml
```

在编辑器中填写 `ello.env`：`ELLO_API_TOKEN` 使用密码管理器生成的长随机串，并按实际使用的模型服务填写对应密钥（如 `KIMI_API_KEY`、`OPENAI_API_KEY`、`ANTHROPIC_API_KEY` 或 `GEMINI_API_KEY`）。不要把密钥粘贴到命令行，也不要分享展开后的 `compose config`、`docker inspect` 或 env 文件；能访问 Docker 套接字的用户可读到容器凭据。`config.yaml` 只保留非敏感结构配置（所有 API Key、Langfuse 密钥与 OTLP 远端日志凭据只走 `ello.env` 环境变量），两个本机文件都不应提交进 Git 或进入构建上下文。

- **时区**：在 `ello.env` 中设置 `TZ=Asia/Shanghai`（或对应 IANA 时区名称）。
- **宿主机或容器内网关**：如果通过 OpenAI 兼容网关访问模型，网关在 Linux 宿主机时可将 `OPENAI_BASE_URL` 指向 `http://host.docker.internal:3425/v1`（样例已映射 `host-gateway`）。只监听 `127.0.0.1` 的宿主机网关无法从 Docker 网桥到达，应监听容器网桥地址并仅放行受信容器，切勿改成公网监听；网关在另一容器时让两个服务加入同一受信网络并使用网关服务名与容器端口。
- **外部渠道连接器（飞书与 GitHub 等）**：不在 `config.yaml` 中静态声明渠道。服务启动后，通过桌面端「连接器」页面或 `POST /v1/connectors` 热创建与管理（飞书应用权限要求见 [Mac 部署](../launchd/README.md)）。
- **外部 CLI Harness 说明**：默认镜像不预装 Claude Code / Codex / Antigravity 等外部 CLI。进程内原生引擎（`native`）与 `ello-server serve` 控制面开箱即用；如需在容器内调用外部 CLI，请基于本镜像构建包含对应二进制的派生镜像。
- **数据库与自动迁移**：控制面使用 SQLite WAL（单份规范迁移 `00001_init.sql`，共 **41 张表**），启动时自动执行内置 `goose/v3` 迁移与外键完整性校验，并强制单写连接池（`writer_max_open_conns: 1`）与多读连接池（`reader_max_open_conns: 4`）。升级前请先备份数据卷。

```sh
docker compose build
# 首次把配置文件写入命名卷内的 /data/config.yaml；set -C 确保绝不覆盖已有配置。
docker compose run --rm --no-deps -T --entrypoint sh ello -ec \
  'umask 077; set -C; cat > /data/config.yaml' < config.yaml
docker compose up -d --wait
docker compose ps
docker compose logs -f --tail=50 ello
```

`ello-server serve` 前台运行；Compose 的 `init: true` 负责转发 `SIGTERM` 并回收孤儿进程。命名卷持久化 `/data`（含 SQLite 数据库 `/data/ello.db`、`api.token`、`connector.key`、`server_identity.json`、轮转结构化日志 `/data/logs/ello-server.jsonl` 与 `/data/logs/ello-error.jsonl`、`sessions/`、`bots/`、`items/` 等）：
- **日志轮转与检索**：服务端默认以 `0600` 权限在 `/data/logs/ello-server.jsonl`（`20 MiB × 5` gzip）与 `/data/logs/ello-error.jsonl`（仅 `ERROR+`，`10 MiB × 3` gzip）落盘脱敏 JSONL 日志，同时镜像到容器 `stderr`（可通过 `ello.env` 中的 `ELLO_LOG_LEVEL`、`ELLO_LOG_CONSOLE`、`ELLO_LOG_CONSOLE_FORMAT` 调整，或设置 `ELLO_OTLP_LOGS_ENDPOINT` / `ELLO_OTLP_BEARER_TOKEN` 启用异步 OTLP/HTTP 日志上报）；在容器内可直接执行 `docker compose exec ello ello logs --errors --tail 50` 离线检索错误日志。
- **网络与健康探针**：应用在容器内监听 `0.0.0.0:18421`，但宿主机只发布 `127.0.0.1:18421`，请勿把宿主机端口改为公网映射，也不要把不受信服务加入同一网络。健康探针通过 `curl` 读取卷内 `0600` 的 `/data/api.token` 请求 `/v1/health`，探活成功代表控制面 API 与本地 SQLite 正常，不代表上游模型服务可用。

镜像 UID:GID 为 `10001:10001`。空命名卷会自动继承 `/data` 权限；若更换宿主用户、恢复旧卷或改为 bind mount，须先核对目录属主与权限，切勿使用 `chmod 777`。同一数据卷同一时刻只运行一个 `ello-server` 实例。

## 从本机连接

最简单安全的方式是使用 SSH 本地端口转发：

```sh
ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:28421:127.0.0.1:18421 user@server
```

保持隧道打开。在桌面端连接页填入 `http://127.0.0.1:28421`（不加 `/v1`），Token 填写服务器 `ello.env` 中的 `ELLO_API_TOKEN`。也可以在本地使用独立 `ello` CLI：

```sh
ello --base-url http://127.0.0.1:28421 --token "<你的 ELLO_API_TOKEN>" doctor --ping
```

如需域名访问，请在宿主机反向代理处终止 TLS，客户端改填 `https://ello.example.com`。下面是 nginx `http` 块内的最小示例（同时支持 SSE 实时流与 WebSocket 终端/宿主桥接）：

```nginx
map $http_upgrade $connection_upgrade {
    default upgrade;
    ''      '';
}

server {
    listen 443 ssl;
    server_name ello.example.com;
    ssl_certificate /etc/nginx/tls/fullchain.pem;
    ssl_certificate_key /etc/nginx/tls/privkey.pem;
    client_max_body_size 50m;
    location / {
        proxy_pass http://127.0.0.1:18421;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $connection_upgrade;
        proxy_buffering off;
        proxy_cache off;
        proxy_read_timeout 120s;
        proxy_send_timeout 120s;
    }
}
```

Bearer 鉴权始终必需。必须关闭代理缓冲以保证全局/会话 SSE（`/v1/events/stream`、`/v1/sessions/{sid}/stream`）实时推送，并透传 `Upgrade`/`Connection` 头以支持终端与宿主桥接 WebSocket（`/v1/terminals/{tid}/ws`、`/v1/hosts/bridge`），代理空闲超时建议不低于 120 秒。轮换 Token 时，修改 `ello.env` 中的 `ELLO_API_TOKEN` 并执行 `docker compose up -d --force-recreate --wait`（单纯 `restart` 不会重读 env 文件），服务启动时会原子更新 `/data/api.token`。

## 升级和备份

先做一致备份，再拉取最新代码并执行 `docker compose build --pull && docker compose up -d --wait`。保持 Compose 项目名和卷不变，切勿执行 `down -v`。

完整备份建议停机执行，把归档保存到权限受限的加密备份位置（`ello.db`、会话 `.v4.jsonl`、Bot `SOUL.md`/记忆、工作项产物、日志、配置文件和 `server_identity.json` 需一并备份；`ello.env` 应保存在密码库中）。恢复时解包到**空卷**并保持 `10001:10001` 属主，不要直接覆盖运行中的卷：

```sh
umask 077
docker compose stop ello
docker compose run --rm -T --no-deps --entrypoint tar ello -C /data -czf - . > "ello-$(date +%Y%m%d-%H%M%S).tgz"
docker compose start ello
```

不要在容器运行时直接复制 WAL 模式下的 `/data/ello.db` 文件；离线校验迁移与外键完整性可执行：

```sh
docker compose stop ello
docker compose run --rm --no-deps -T --entrypoint ello-server ello --config /data/config.yaml --data-dir /data db migrate --json
docker compose start ello
```

如需导出脱敏后的运行与评分遥测，可直接运行：

```sh
docker compose run --rm --no-deps -T --entrypoint ello-server ello --config /data/config.yaml --data-dir /data telemetry export --format json
```

## 本地 Langfuse 追踪一键部署（3 步接入）

`compose.langfuse.yaml` 提供面向本地开发调试的 Langfuse OTLP 观测栈（`langfuse-web`、`langfuse-worker`、`postgres:17`、`clickhouse`、`redis:7`、`minio`），内置三项本地安全与资源约束：

- **仅回环暴露**：仅 `langfuse-web` 绑定 `127.0.0.1:3000`，其余组件不向宿主机暴露端口。
- **限制开发机内存**：ClickHouse 默认 `mem_limit: 2g`，所有服务开启 `json-file` 日志轮转（`max-size: 10m`、`max-file: 3`）。
- **免向导初始化**：首次启动自动创建组织 `ello-local`、项目 `ello-dev` 与本地开发 Key（`pk-lf-ello-local-dev` / `sk-lf-ello-local-dev`，**仅限 `127.0.0.1` 本地调试**，严禁用于生产或公网环境）。

### 第 1 步：启动本地 Langfuse

在仓库根目录执行：

```sh
make langfuse-up
# 等价于：docker compose -f deploy/docker/compose.langfuse.yaml up -d
```

启动完成后可访问 `http://127.0.0.1:3000`（本地默认测试账号 `dev@ello.local` / `ello-local-dev-pass`）。停止容器（保留本地卷）：

```sh
make langfuse-down
```

### 第 2 步：通过环境变量注入 Langfuse 凭据

`ello-server` 已原生内置 OpenTelemetry OTLP 与 Langfuse 导出支持。在启动环境或 `ello.env` 中配置：

```sh
export LANGFUSE_BASE_URL="http://127.0.0.1:3000"
export LANGFUSE_PUBLIC_KEY="pk-lf-ello-local-dev"
export LANGFUSE_SECRET_KEY="sk-lf-ello-local-dev"
```

Secret Key 只通过环境变量注入，切勿写入 `config.yaml`。如果 `ello-server` 运行在容器内而 Langfuse 运行在宿主机，请按网络拓扑将 `LANGFUSE_BASE_URL` 指向可达的宿主机网桥地址或共享 Docker 网络地址。

### 第 3 步：核对 `config.yaml` 并验证

在 `config.yaml` 中保留 `telemetry` 段（如需直连自定义 OTLP/HTTP Trace 端点，可填写 `otlp_endpoint`）：

```yaml
telemetry:
  service_name: "ello-server"
  otlp_endpoint: ""
```

- 启动 `ello-server` 后，可通过 `GET /v1/observability/status` 查看脱敏后的追踪配置与导出计数。
- **故障降级**：当本地 Langfuse 未启动或不可达时，后台异步导出会在超时后自动降级计数，绝不阻塞主循环或业务请求。

## 独立走查（`smoke.sh`）

使用一次性独立 Compose 项目执行端到端容器冒烟，不读取生产卷、不加载 `ello.env`、退出时自动清理临时容器与卷。

**前置条件**：Docker Compose `2.24.4+`（支持 `!override`）、宿主机已安装 `bash`、`curl` 与 Node.js `22+`。

1. **构建镜像**：

   ```sh
   docker compose build
   ```

2. **运行走查脚本**（可选通过 `IMAGE` 覆盖镜像名）：

   ```sh
   ./smoke.sh
   ```

3. **脚本自动验证项**：
   - 在随机回环端口启动临时容器与数据卷，核对非 root UID（`10001`）、`0600` 权限的 `/data/api.token`、`/v1/health` 与 `/v1/events/stream` SSE；
   - 创建 Bot 与 Session，核对容器内独立 `ello` CLI 回环访问正常；
   - 验证 `SIGTERM` 优雅停机（退出码 `0`）、`compose down/up` 卷持久化、`SIGKILL`（退出码 `137`）强杀重启恢复，以及离线 `ello-server db migrate --json` 迁移与外键校验；
   - 验收结束后自动销毁临时容器与数据卷。
