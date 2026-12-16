# 用 launchd 守护 ello-server（macOS 按需手工安装）

建议先在前台跑通 `ello-server serve`，确认正常后再安装为开机自启。以下使用当前登录用户的 LaunchAgent，不需要 `sudo`（登录后自动启动，退出登录时停止）。命令中的绝对路径请换成本机实际路径；注意 `launchd` 不会加载交互式 shell 的 `~/.zshrc` 等配置。

1. 在仓库根目录执行 `make build` 编译原生 Go 二进制（产物位于 `dist/bin/darwin-<arch>/ello-server` 与 `dist/bin/darwin-<arch>/ello`，也可复制到 `/usr/local/bin/`）。选定一个持久的 `ELLO_HOME` 目录并建好 `logs` 子目录（权限仅限自己访问），将 `deploy/docker/config.example.yaml` 复制为 `ELLO_HOME/config.yaml`，并把 `server.addr` 改为 `"127.0.0.1:18421"`、`database.path` 改为 `"/ABSOLUTE/PATH/ello-home/ello.db"`。

   **飞书等外部渠道连接器（可选，不用直接跳过）**：不在 `config.yaml` 中静态声明渠道。如需接入飞书，请在 `ello-server serve` 启动后通过桌面端「连接器」页面或 `POST /v1/connectors` 热创建。

   飞书企业自建应用需开启机器人能力、使用长连接接收事件并仅订阅 `im.message.receive_v1`；授予接收私聊、发送消息、加表情及读取消息图片/文件权限，发布版本使其对主人可用。

2. 在仓库外创建启动脚本 `start-ello`（权限 `0700`），用来加载权限为 `0600` 的本机环境文件（填入 `ELLO_API_TOKEN`、模型 Provider 密钥以及可选的飞书环境变量）。不要把密钥写进脚本、plist 或命令行参数；环境文件应仅允许主人读写，并符合 `sh` 语法。

   ```sh
   #!/bin/sh
   set -eu
   umask 077
   set -a; . /ABSOLUTE/PATH/ello.env; set +a
   exec /usr/local/bin/ello-server serve \
     --config /ABSOLUTE/PATH/ello-home/config.yaml \
     --data-dir /ABSOLUTE/PATH/ello-home
   ```

3. 先停掉前台运行的 `ello-server serve`。将 `local.ello.serve.plist` 复制到 `~/Library/LaunchAgents/`，把里面的脚本路径、`ELLO_HOME`、`ELLO_DATA_DIR` 与日志路径替换成本机绝对路径。`EnvironmentVariables` 只放非敏感变量，不要把密钥写进 plist 或用户全局环境。校验并加载：

   ```sh
   p="$HOME/Library/LaunchAgents/local.ello.serve.plist"
   plutil -lint "$p"
   launchctl bootstrap "gui/$(id -u)" "$p"
   launchctl print "gui/$(id -u)/local.ello.serve"
   ```

4. 标准输出与错误日志分别写入 plist 指定的 `launchd.out` 和 `launchd.err`；如果启动失败或报路径/配置错误，先查看 `launchd.err`。修改凭据后需重启服务生效（`launchctl kickstart -k "gui/$(id -u)/local.ello.serve"`）；不要在常驻脚本里打开 shell 跟踪（`set -x`）。

5. 卸载：运行 `launchctl bootout "gui/$(id -u)/local.ello.serve"`，再删掉 `~/Library/LaunchAgents/local.ello.serve.plist`；`ELLO_HOME` 数据和凭据文件会保留。
