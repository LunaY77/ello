# Linux 原生部署（与 compose 二选一）

适用于 systemd 系统服务。准备 `/opt/ello` 源码、系统级 `/usr/local/bin/uv`、所有用户可执行的 Python 3.12 或 3.13、git、bash、curl、系统时区库；rg 由锁文件提供。不要引用管理员家目录里的 uv 或 Python，单元对家目录不可见。

首次安装（管理员执行，以下假定系统级解释器是 `/usr/bin/python3.12`）：

```sh
cd /opt/ello
useradd --system --user-group --home-dir /var/lib/ello --no-create-home --shell /usr/sbin/nologin ello
install -d -m 0700 -o ello -g ello /var/lib/ello
install -d -m 0700 /etc/ello
install -m 0600 deploy/docker/ello.env.example /etc/ello/ello.env
install -m 0600 -o ello -g ello deploy/docker/config.example.toml /var/lib/ello/config.toml
cd python
/usr/local/bin/uv sync --locked --no-dev --python /usr/bin/python3.12
```

代码、解释器和 `.venv` 保持管理员所有、服务用户可读可执行，不给它写权限。用编辑器填写 `/etc/ello/ello.env`（`名称=值`，不写 `export`）；在 `/var/lib/ello/config.toml` **把 `host` 改为 `127.0.0.1`、`allow_remote` 改为 `false`**，网关在同机则用 `http://127.0.0.1:3425/v1`。按需改时区，默认不启用飞书。

```sh
cd /opt/ello
install -m 0644 deploy/systemd/ello.service /etc/systemd/system/ello.service
systemd-analyze verify /etc/systemd/system/ello.service
systemctl daemon-reload
systemctl enable --now ello.service
systemctl status ello.service
journalctl -u ello.service -f
```

`Type=exec` 让缺少用户、启动程序等立即报错，不代表 API 已就绪。`uv run --offline --no-sync` 只运行预装环境。`KillMode=mixed` 先让主进程接收 TERM、服务按 recovery 宽限收尾；主进程退出或达到 40 秒后由 systemd 清理控制组余下的子进程。增大应用的停机宽限时也要相应增大此超时。故障退出等 5 秒重启，手动停止不重启。

`StateDirectory` 为严格只读系统留下可写的持久目录；临时目录私有，禁止提权，不禁止启动 bash。此单元不是恶意工具的沙箱。升级：`systemctl stop ello`、备份 `/var/lib/ello`、更新代码并重跑锁定同步，再 `systemctl start ello`。密钥轮换后 `systemctl restart ello`。SSH 隧道、反代、备份要点见[容器部署](../docker/README.md)。
