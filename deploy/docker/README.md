# 在 Linux 上常驻 Ello

需要 Docker Engine（支持 `host-gateway`）、Compose v2 和一个支持 OpenAI Responses 的网关。一个服务、一个命名卷，不需要在服务器上安装 App。以下均在仓库的 `deploy/docker/` 下执行。

## 首次启动

```sh
umask 077
cp ello.env.example ello.env
cp config.example.toml config.toml
```

在编辑器中填 `ello.env`：`ELLO_API_TOKEN` 取密码管理器生成的长随机串，`MAGPIE_KEY` 填网关 key。不要将其粘贴到命令行；不要分享展开后的 `compose config`、`docker inspect` 或 env 文件。能访问 Docker 套接字的人能读容器凭据。`config.toml` 只填非秘密设置，两个本机文件都不进 Git 或构建上下文。

- 选主人的 IANA 时区；若要用 `TZ`，将顶层 `timezone` 设为空并把 `TZ=时区名` 放进 `ello.env`。未指定时依次识别系统时区链接、`/etc/timezone` 和普通 localtime 文件，无法识别才告警并使用 UTC；系统明确设为 UTC 不会告警。
- 网关在 Linux 宿主机：样例将 `host.docker.internal` 映射到网桥网关。宿主机只监听 `127.0.0.1` 的网关不可从 Linux bridge 到达，让它监听可达的私有网桥地址，防火墙只放行受信容器。不要改成公网监听。网关在另一容器：让两个服务加入同一受信 Docker 网络，使用网关服务名和**容器**端口；`localhost` 是 Ello 自己。此 compose 不启动 magpie。
- **外部渠道连接器（飞书等）**：`[connectors]` 启用 `extra="forbid"`，**切勿在 `config.toml` 中写入已废弃的 `[connectors.feishu]`**。请在服务启动后，通过桌面端「连接器」页面或 `POST /v1/connectors` 热创建和管理飞书等平台连接器（飞书应用权限要求见 [Mac 部署](../launchd/README.md)）。
- **外部 CLI Harness 说明**：默认镜像不预装 Claude Code / Codex / Agy 等外部 CLI。原生模型（`native`）与 `ello serve` 控制面开箱即用；若在容器内将任务指派给未安装对应 CLI 的外部 Harness，该次子运行会以 `B2201` 失败，但不影响服务整体健康。如需使用外部 CLI，请基于本镜像构建包含对应二进制的派生镜像，并在 `[harness.*]` 中配置 `bin` 与 `env_pass`。
- **Web 自托管跨域**：如果通过浏览器自定义域名访问（非 Electron 桌面端），请在 `[api].cors_origins` 中显式列出可信来源，切勿设为 `*`。
- 数据库由 SQLAlchemy 2.0 + Alembic 统一管理（当前 36 张表，启动时自动迁移），升级前先备份卷。`[memory]` 默认启用；`[delegation]` 默认最多并行 3 个子任务；不覆盖 `[permissions].ask_bash` 就保留 `git push` 等待批规则。这是原生工具许可闸，不是任意 shell 或外部 CLI 的沙箱。

```sh
docker compose build
# 第一次把样例配置交给卷内的服务用户；绝不覆盖已有配置。
docker compose run --rm --no-deps -T --entrypoint sh ello -ec \
  'umask 077; set -C; cat > /data/config.toml' < config.toml
docker compose up -d --wait
docker compose ps
docker compose logs -f --tail=50 ello
```

`ello serve` 前台运行；compose 的 init 转发 TERM 并回收孤儿。卷保存 `/data`（含按 10 MB 轮转、留 5 份的 `logs/ello.log`），每条业务日志也发给容器标准输出。应用在容器里监听所有接口，但宿主机只发布 `127.0.0.1:8765`。不要把宿主机端口改为公网映射，也不要把不受信服务加入同网。健康探针用卷内 0600 token 调 `/v1/health`，探活成功仅表示 API 响应，不等于上游模型可用。

镜像 UID:GID 为 `10001:10001`。空命名卷会继承 `/data` 权限；若换宿主用户、恢复旧卷或换 bind mount，须先核对 UID 映射，使服务用户能读写目录，勿用 `chmod 777`。同一卷只起一个实例；`run/serve.lock` 的文件存在不等于被持有，不要靠删锁文件修复启动。锁看内核 flock，不看旧 PID 是否存在；原生运行按会话记录恢复。

## 从 Mac 连接

```sh
ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:28765:127.0.0.1:8765 user@server
```

保持隧道打开。App 的连接页地址填 `http://127.0.0.1:28765`（不加 `/v1`），token 填服务器 `ELLO_API_TOKEN`，不要读 Mac 本地 token。Electron 桌面端经主进程代理访问后端，不触发浏览器跨域；Web 端如需自定义域名访问，请在 `[api].cors_origins` 显式列出可信来源，不要为排障改成 `*`。

如需域名，TLS 在宿主机反代终止，App 改填 `https://ello.example.com`。下面是 nginx `http` 块内的最小示例（同时支持 SSE 实时流与 WebSocket 终端/桥接），自行准备证书，不在 Ello 内启 TLS：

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
    client_max_body_size 25m;
    location / {
        proxy_pass http://127.0.0.1:8765;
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

Bearer 鉴权仍然必需。必须关闭代理缓冲以保证全局/会话 SSE（`/v1/events/stream`、`/v1/sessions/{sid}/stream`）实时推送，并透传 `Upgrade`/`Connection` 头以支持终端与宿主桥接 WebSocket（`/v1/terminals/{tid}/ws`、`/v1/hosts/bridge`），代理空闲超时建议不低于 120 秒。轮换 token：在 `ello.env` 替换 `ELLO_API_TOKEN`，执行 `docker compose up -d --force-recreate --wait`，再更新 App；单纯 `restart` 不会重读 env 文件。服务启动时会原子改写 `run/api.token`。

## 升级和备份

先做一致备份，再拉新代码并 `docker compose build --pull && docker compose up -d --wait`。保持 compose 项目名和卷不变，不执行 `down -v`。若调大 `recovery.shutdown_grace_seconds`，同时调大 `stop_grace_period`。

完整备份建议停机：在本目录执行下列命令，把归档移到权限受限的加密备份位置。会话记录、附件/工作区、记忆、配置、模型清单、主人指令、agents、skills 和数据库需要一起备份；`run/` 可重建，env 文件需在密码库单独保管。恢复到**空卷**、以原 UID 解包，再启动；不要覆盖运行中的卷。

```sh
umask 077
docker compose stop ello
docker compose run --rm -T --no-deps --entrypoint tar ello -C /data --exclude=./run -czf - . > "ello-$(date +%Y%m%d-%H%M%S).tgz"
docker compose start ello
```

在线只备数据库时用 SQLite backup API，不能直接复制 WAL 模式的 `ello.db`：

```sh
umask 077
docker compose exec -T ello python -c '
import sqlite3, tempfile, sys, shutil
with tempfile.TemporaryDirectory() as d:
    src = sqlite3.connect("file:/data/ello.db?mode=ro", uri=True)
    dst = sqlite3.connect(d + "/snapshot")
    src.backup(dst); dst.close(); src.close()
    with open(d + "/snapshot", "rb") as f: shutil.copyfileobj(f, sys.stdout.buffer)
' > "ello-db-$(date +%Y%m%d-%H%M%S).sqlite"
```

该快照不保证与同时变化的 JSONL 或附件处于同一时刻；跨文件恢复用停机归档。

## 本地 Langfuse v4 追踪一键部署（3 步快速接入）

`compose.langfuse.yaml` 提供面向本地开发调试的 Langfuse v4 全栈环境（`langfuse-web` v4、`langfuse-worker` v4、`postgres:17`、`clickhouse`、`redis:7`、`minio`），并内置三项本地安全与资源约束：

- **仅回环暴露**：只有 `langfuse-web` 绑定 `127.0.0.1:3000`，其余数据库/缓存/对象存储组件不向宿主机暴露任何端口。
- **保护开发机内存**：ClickHouse 默认限制 `mem_limit: 2g`，所有服务均启用 `json-file` 日志轮转（`max-size: 10m`、`max-file: 3`）。
- **免向导初始化**：首次启动自动创建组织 `ello-local`、项目 `ello-dev` 与本机开发 Key（`pk-lf-ello-local-dev` / `sk-lf-ello-local-dev`，**仅限 `127.0.0.1` 本地开发测试**，严禁用于生产或公网暴露）。

### 第 1 步：启动本地 Langfuse v4

在仓库根目录执行：

```sh
make langfuse-up
# 等价于：docker compose -f deploy/docker/compose.langfuse.yaml up -d
```

启动完成后访问 `http://127.0.0.1:3000`（默认本地测试账号 `dev@ello.local` / `ello-local-dev-pass`）。如需停止容器（保留本地数据卷）：

```sh
make langfuse-down
```

### 第 2 步：安装 Python 追踪可选依赖并导出 Secret Key

```sh
cd python && uv sync --extra tracing
export LANGFUSE_SECRET_KEY="sk-lf-ello-local-dev"
```

Secret Key 只通过环境变量注入，不写入 `config.toml`。

### 第 3 步：在 `~/.ello/config.toml` 开启追踪并验证

```toml
[tracing]
exporter = "langfuse"
content = "metadata"     # 默认仅上报结构、耗时与 Token；排查入参/输出时可临时改为 "full"

[tracing.langfuse]
base_url = "http://127.0.0.1:3000"
public_key = "pk-lf-ello-local-dev"
secret_key_env = "LANGFUSE_SECRET_KEY"
```

- 启动 Ello 后，可通过 `GET /v1/observability/status` 查看脱敏后的 Langfuse 配置、Trace 深链模板与导出健康计数。
- **故障安全降级**：当本地 Langfuse 未启动或容器停止时，OTLP Exporter 使用 `5s` 超时与后台 `BatchSpanProcessor` 异步降级并累计 `failed_exports`/`dropped_spans`，绝不阻塞 Agent 主循环；Scores 客户端失败同样记录告警降级而不影响业务请求。

## 独立走查（`smoke.sh`）

使用一次性独立 Compose 项目执行端到端真机冒烟，不读取生产卷、不加载 `ello.env`、退出时自动清理临时容器与卷。

**前置条件**：Docker Compose `2.24.4+`（支持 `!override`）、宿主机已安装 `bash`、`curl` 与 Python `3.9+`（含 IANA 时区库）。

1. **构建镜像并准备临时密钥**：

   ```sh
   docker compose build
   export MAGPIE_KEY="你的网关密钥"   # 从密码管理器读取，勿写入命令历史
   ```

2. **运行走查脚本**（可选通过 `GATEWAY_URL`、`MODEL`、`IMAGE` 覆盖默认值，URL 勿携带凭据）：

   ```sh
   ./smoke.sh
   ```

3. **脚本自动验证项**：
   - 在随机回环端口启动临时容器与数据卷，真实请求模型并触发工具调用；
   - 在流式增量开始返回后强杀容器并重启（保留卷），核对中断运行恢复与同会话下一条回复正常；
   - 验收结束后自动销毁临时容器与卷。
