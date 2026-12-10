# 用 launchd 守护 ello serve（macOS 按需手工安装）

建议先在前台跑通 `ello serve`，确认正常后再安装为开机自启。以下使用当前登录用户的 LaunchAgent，不需要 `sudo`（登录后自动启动，退出登录时停止）。命令中的绝对路径请换成本机实际路径；注意 `launchd` 不会加载交互式 shell 的 `~/.zshrc` 等配置。

1. 在仓库的 `python/` 目录执行 `uv sync --locked`。选定一个持久的 `ELLO_HOME` 目录并建好 `logs` 子目录（权限仅限自己访问），配好模型配置。

   **飞书连接器（可选，不用直接跳过）**：如需接入飞书，在 `config.toml` 中追加：

   ```toml
   [connectors.feishu]
   app_id_env = "ELLO_FEISHU_APP_ID"
   app_secret_env = "ELLO_FEISHU_APP_SECRET"
   owner_open_ids = ["${ELLO_FEISHU_OWNER_OPEN_ID}"]
   ```

   飞书企业自建应用需开启机器人能力、使用长连接接收事件并仅订阅 `im.message.receive_v1`；授予接收私聊、发送消息、加表情及读取消息图片/文件权限，发布版本使其对主人可用。

2. 在仓库外创建启动脚本 `start-ello`（权限 `0700`），用来加载权限为 `0600` 的本机环境文件（填入模型网关密钥，以及可选的飞书环境变量）。不要把密钥写进脚本、plist 或命令行参数；环境文件应仅允许主人读写，并符合 `sh` 语法。

   ```sh
   #!/bin/sh
   set -eu
   umask 077
   set -a; . /ABSOLUTE/PATH/ello.env; set +a; exec /ABSOLUTE/PATH/python/.venv/bin/ello serve
   ```

3. 先停掉前台运行的 `ello serve`。将 `local.ello.serve.plist` 复制到 `~/Library/LaunchAgents/`，把里面的脚本路径、`ELLO_HOME` 与日志路径替换成本机绝对路径。`EnvironmentVariables` 只放非敏感变量，不要把密钥写进 plist 或用户全局环境。校验并加载：

   ```sh
   p="$HOME/Library/LaunchAgents/local.ello.serve.plist"
   plutil -lint "$p"
   launchctl bootstrap "gui/$(id -u)" "$p"
   launchctl print "gui/$(id -u)/local.ello.serve"
   ```

4. 运行日志在 `ELLO_HOME/logs/ello.log`；如果启动失败或报路径/配置错误，先看 plist 指定的 `launchd.err`（标准输出在 `launchd.out`）。修改凭据后需重启服务生效；不要在生产常驻配置里打开 shell 跟踪或 SDK 调试输出。

5. 卸载：运行 `launchctl bootout "gui/$(id -u)/local.ello.serve"`，再删掉 `~/Library/LaunchAgents/local.ello.serve.plist`；`ELLO_HOME` 数据和凭据文件会保留。
