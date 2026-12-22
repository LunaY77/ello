# Linux 原生部署（与 Docker Compose 二选一）

适用于 systemd 系统服务。准备好编译后的原生 Go 二进制 `ello-server` 与 `ello`（静态编译 `CGO_ENABLED=0`，无运行时语言依赖），以及系统包 `git`、`bash`、`curl`、`ripgrep` 与时区数据（`tzdata`）。不要引用管理员家目录中的二进制，systemd 单元开启了 `ProtectHome=true`，对家目录不可见。

首次安装（管理员执行）：

```sh
# 1. 在源码目录编译 Linux 静态二进制（或直接拷贝发布产物）
cd /opt/ello
bash server/script/build.sh --target linux/amd64
install -m 0755 dist/bin/linux-amd64/ello-server /usr/local/bin/ello-server
install -m 0755 dist/bin/linux-amd64/ello /usr/local/bin/ello

# 2. 创建系统用户、数据目录与配置
useradd --system --user-group --home-dir /var/lib/ello --no-create-home --shell /usr/sbin/nologin ello
install -d -m 0700 -o ello -g ello /var/lib/ello
install -d -m 0700 /etc/ello
install -m 0600 deploy/docker/ello.env.example /etc/ello/ello.env
install -m 0600 -o ello -g ello deploy/docker/config.example.yaml /var/lib/ello/config.yaml
```

二进制文件保持 `root:root` 所有、`0755` 权限，服务用户仅可读可执行、无写权限。用编辑器填写 `/etc/ello/ello.env`（每行 `名称=值`，不写 `export`）；在 `/var/lib/ello/config.yaml` 中将 `server.addr` 改为 `"127.0.0.1:18421"`、`database.path` 改为 `"/var/lib/ello/ello.db"`，并确保 `database.writer_max_open_conns: 1`。如果模型网关在同一台机器，在 `/etc/ello/ello.env` 中指向 `http://127.0.0.1:3425/v1`。

安装并启动服务：

```sh
cd /opt/ello
install -m 0644 deploy/systemd/ello.service /etc/systemd/system/ello.service
systemd-analyze verify /etc/systemd/system/ello.service
systemctl daemon-reload
systemctl enable --now ello.service
systemctl status ello.service
journalctl -u ello.service -f
```

`Type=exec` 会在缺少用户或二进制时立即报错，但不代表 HTTP 监听已就绪。`KillMode=mixed` 会先向主进程 `ello-server` 发送 `SIGTERM` 触发排水与优雅停机；主进程退出或达到 40 秒后，systemd 会清理控制组内残留子进程。进程异常退出后间隔 5 秒自动重启，手动停止不会重启。

`StateDirectory=ello` 在 `ProtectSystem=strict` 下只开放 `/var/lib/ello` 写权限；私有临时目录并禁止提权，但仍允许工作流与 Agent 工具调用子进程，此单元不是恶意工具的强沙箱。

升级流程：`systemctl stop ello` -> 备份 `/var/lib/ello` -> 替换 `/usr/local/bin/ello-server` 与 `/usr/local/bin/ello` -> 可选执行 `sudo -u ello /usr/local/bin/ello-server --config /var/lib/ello/config.yaml --data-dir /var/lib/ello db migrate --json` -> `systemctl start ello`。密钥轮换后执行 `systemctl restart ello`。SSH 隧道、反向代理与备份注意事项见 [容器部署](../docker/README.md)。
