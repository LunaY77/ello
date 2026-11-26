# 部署与 Magpie 模型集成

Ello 服务（`ello serve`）以单进程常驻形态运行，支持 Docker 容器部署、Linux systemd 原生服务与 macOS launchd 守护三种方式，并内置 Magpie 网关插件实现外部模型清单热切换。

## 职责与边界

- **`deploy/docker/`**：多阶段非 root 镜像（`Dockerfile`）、生产编排（`compose.yaml`）、配置与环境变量样例（`config.example.toml`、`ello.env.example`）以及隔离卷端到端冒烟脚本（`compose.smoke.yaml`、`smoke.sh`、`smoke_api.py`）；
- **`deploy/systemd/`**：Linux 系统服务单元（`ello.service`）与安装指南；
- **`deploy/launchd/`**：macOS 登录用户 LaunchAgent 样例（`local.ello.serve.plist`）与脚本说明；
- **`integrations/magpie/`**：Magpie 网关插件（`ello.agent.js`）及单元测试，将模型目录同步至 `~/.ello/models.json`。

## Docker 容器与 Compose 部署（`deploy/docker/`）

### 多阶段非 root 镜像（`Dockerfile`）

1. **构建阶段**（`python:3.12-slim-bookworm AS build`）：安装锁定版本 `uv==0.11.16`，设置 `UV_PROJECT_ENVIRONMENT=/opt/venv`、`UV_PYTHON_DOWNLOADS=never`，以 `uv sync --locked --no-dev --no-editable --python /usr/local/bin/python` 将 `python/` 依赖锁定安装进 `/opt/venv`。
2. **运行阶段**（`python:3.12-slim-bookworm`）：
   - 仅安装最小运行工具 `bash`、`curl`、`git`、`tzdata`（`rg` 直接复用 `/opt/venv` 内由锁文件安装的 `ripgrep-bin`，不重复装系统包）；
   - 创建专用非 root 用户与组 **`ello:ello`（UID/GID `10001:10001`）**，创建 `0700` 权限的数据目录 `/data`；
   - 复制 `/opt/venv`，设置 `PATH="/opt/venv/bin:$PATH"`、`ELLO_HOME=/data`、`PYTHONUNBUFFERED=1`、`PYTHONDONTWRITEBYTECODE=1`；
   - 切换 `USER ello:ello`、`WORKDIR /data`、声明 `VOLUME ["/data"]`、`EXPOSE 8765`、`ENTRYPOINT ["ello", "serve"]`。

镜像默认不含 Claude Code CLI；如需在容器内分派 `claude-coder`，需基于该镜像另行派生安装 CLI 并配置 `[harness.claude_code]`。

### Compose 编排、回环绑定与健康检查（`compose.yaml`）

| 配置项 | 值与设计原因 |
| --- | --- |
| `init: true` | PID 1 代理负责转发 `SIGTERM` 并回收子进程僵尸 |
| `restart: unless-stopped` | 宿主机重启或意外退出后自动拉起 |
| `stop_grace_period: 40s` | 覆盖外部 Harness 停止与原生任务停机宽限期（调大 `recovery.shutdown_grace_seconds` 时须同步调大） |
| `ports: ["127.0.0.1:8765:8765"]` | 宿主机仅绑定回环地址，防止直接暴露到公网；远端 Mac App 通过 SSH 端口转发或宿主机 TLS 反向代理（关闭 `proxy_buffering`）接入 |
| `volumes: ["data:/data"]` | 单命名卷持久化 `$ELLO_HOME`（含 `ello.db`、`sessions/`、`memory/`、`workspace/`、`logs/`、`run/`） |
| `env_file: ./ello.env` | 通过环境变量注入 `ELLO_API_TOKEN`、模型网关 Key 与飞书凭据，密钥不写入 `config.toml`（容器内 `config.toml` 需设 `host = "0.0.0.0"` 与 `allow_remote = true`） |
| `extra_hosts: ["host.docker.internal:host-gateway"]` | 允许容器访问监听在宿主机网桥地址上的模型网关 |
| `healthcheck` | 每 30 秒执行一次（超时 5 秒、`start_period: 15s`、重试 3 次）：读取 `/data/run/api.token` 向 `http://127.0.0.1:8765/v1/health` 发起带 Bearer Token 的探活请求 |

轮换 `ELLO_API_TOKEN` 时须执行 `docker compose up -d --force-recreate --wait`（单纯 `restart` 不会重读 `env_file`），Ello 服务启动时会原子覆写 `/data/run/api.token`。

### 端到端冒烟脚本（`smoke.sh`、`compose.smoke.yaml`、`smoke_api.py`）

`smoke.sh` 合并 `compose.yaml` 与 `compose.smoke.yaml`（重置 `env_file`、随机发布 `127.0.0.1::8765`、使用随机项目名和临时卷，退出时 `trap 'docker compose down -v' EXIT` 彻底清理），在不触碰生产卷和飞书的前提下执行全链路真实模型验收：

1. 核验运行用户 UID 为 `10001`、`/data/run/api.token` 权限为 `600`、卷内日志与标准输出、`git`/`bash`/`curl`/`rg` 可用；
2. 订阅 SSE 流式输出发消息，校验收到 `delta`、`end`、落盘记录与最终回复；
3. 验证 `docker stop -t 40` 收到 `SIGTERM` 优雅退出（退出码 0），以及 `compose down/up` 重建容器后历史记录一致；
4. 在流式输出吐出首个 `delta` 时对容器发 `SIGKILL`，重启后核验 `serve.lock` 身份更新、旧任务转入中断恢复且同会话新消息正常回复；
5. 触发默认 `ask_bash` 规则（`git push`）进入权限门禁并经 `POST /v1/approvals/{id}` 拒绝；
6. 验证未装 `claude` 时分派 `claude-coder` 仅子任务以 `B2201` 失败而服务仍健康；注入模拟脚本子进程组并在 `SIGKILL` 重启后核验 `stop_orphan` 彻底回收整个进程组；
7. 测试单次提醒创建与触发，并在停服后实测 `owner_zone` 识别普通 `localtime` / 缺失告警回退 `UTC` 以及 10 MB 日志轮转压缩。

## Linux systemd 原生服务（`deploy/systemd/ello.service`）

适用于无容器的 Linux 宿主机部署（与 Compose 二选一）：

- **进程与目录**：`Type=exec`，以无登录系统用户 `ello:ello` 运行，`WorkingDirectory=/opt/ello/python`，`StateDirectory=ello` + `StateDirectoryMode=0700`（对应 `ELLO_HOME=/var/lib/ello`），`EnvironmentFile=/etc/ello/ello.env`（`0600`），启动命令为 `/usr/local/bin/uv run --offline --no-sync ello serve`；本地 `config.toml` 应设 `host = "127.0.0.1"`、`allow_remote = false`。
- **停机与重启策略**：
  - **`KillMode=mixed`**：停止服务时先仅向主进程发送 `SIGTERM`，让 Ello 服务按 `recovery.shutdown_grace_seconds` 自行停止外部 Harness 并收尾原生任务；主进程退出或达到 `TimeoutStopSec=40s` 后，由 systemd 清理控制组内其余子进程；
  - `Restart=on-failure`、`RestartSec=5s`（故障退出自动重启，手动停止不重启）。
- **最小权限加固**：`UMask=0077`、`NoNewPrivileges=true`、`ProtectSystem=strict`、`ProtectHome=true`、`PrivateTmp=true`（仅开放 `StateDirectory` 写入，不暴露管理员家目录；仍允许工具启动 `bash`，不构成恶意工具沙箱）。

## macOS launchd 守护（`deploy/launchd/local.ello.serve.plist`）

适用于本机 macOS 登录用户常驻（LaunchAgent，无需 `sudo`，登录后启动、退出登录停止）：

- `Label` 为 `local.ello.serve`，`RunAtLoad = true`、`KeepAlive = true`、`ThrottleInterval = 15`；
- 通过 `EnvironmentVariables` 仅传递非敏感的 `ELLO_HOME`，将标准输出/错误重定向至 `$ELLO_HOME/logs/launchd.{out,err}`；
- `ProgramArguments` 指向仓库外 `0700` 权限的包装脚本 `start-ello`：以 `umask 077` 加载本机 `0600` 环境文件后 `exec` 运行 `.venv/bin/ello serve`，避免将密钥写入 plist 或命令行参数；
- 经 `plutil -lint` 校验后，使用 `launchctl bootstrap "gui/$(id -u)" <plist>` 安装，卸载使用 `launchctl bootout`。

## Magpie 模型目录集成（`integrations/magpie/`）

Magpie 插件（`integrations/magpie/ello.agent.js`）用于把 Magpie 网关管理的模型列表导出给 Ello 服务，实现免重启切换模型：

### 插件导出与文件写入

- 元数据 `agent` 声明写入路径 `config: "~/.ello/models.json"`、`format: "json"`、`model: "default"`；
- `connect({ gateway, models })` 将网关地址 `gateway.v1`、密钥 `gateway.key` 以及模型列表（`id`、`name`、`context`、`output`、`images`、`efforts`）映射为完全符合 `ello.config.settings.ModelFile` 结构的 JSON；
- 使用命令：
  1. 在仓库根目录执行 `magpie plugin add "$PWD/integrations/magpie"`；
  2. 在 `$ELLO_HOME/config.toml` 配置：
     ```toml
     [models]
     source = "file"
     # 若自定义了非 ~/.ello 的 ELLO_HOME，需显式指定：
     # file = "~/.ello/models.json"
     ```
  3. 执行 `magpie ello <provider/model>` 更新 `~/.ello/models.json` 中的 `default`、`base_url`、`api_key` 与 `models`（保留其余顶层键）；执行 `magpie ello default` 逐键断开还原。

### 服务端热加载与实时通知

1. **按任务读快照**：`FileResolver` 实现 `RunModelResolver`，每次新任务开始时在工作线程读取一次 `models.json` 快照，热切换不影响正在进行中的模型请求；
2. **后台监测与长轮询推送**：`Shell._monitor()` 每 5 秒在工作线程按 `(st_mtime_ns, st_size)` 探测 `models.json` 变化，内容变更时在主事件循环更新 `self.models` 并写入 `db.notify("models", "file")`；App 收到 `entity = "models"` 变更后立即刷新健康状态与设置中的模型配置视图；
3. **凭据隔离**：`boundary.py` 每次构造子进程环境时自动读取 `models.json` 中的 `api_key` 并登记到进程级 `CredentialFilter.values`，即使后续轮换密钥也不会向子进程泄漏新旧网关 Key。
