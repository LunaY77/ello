# 用 launchd 守护 ello serve（按需手工安装）

先前台验证，再决定是否安装。使用登录用户的 LaunchAgent，不需要 sudo；登录后启动，退出登录时停止。以下命令中的绝对路径换成本机实际路径。launchd 不读取交互式 shell 的配置文件。

1. 在仓库的 `python/` 目录执行 `uv sync --locked`。选择持久的专用 `ELLO_HOME`，先建好该目录及其 `logs` 子目录，只允许自己访问。配置模型，并在 `config.toml` 加：

   ```toml
   [connectors.feishu]
   app_id_env = "ELLO_FEISHU_APP_ID"
   app_secret_env = "ELLO_FEISHU_APP_SECRET"
   owner_open_ids = ["${ELLO_FEISHU_OWNER_OPEN_ID}"]
   ```

   企业自建应用要启用机器人，选长连接接收事件，仅订阅 `im.message.receive_v1`。授予机器人接收私聊、发送消息、加表情、读取消息中图片和文件的权限；发布版本，使应用对主人可用。

2. 自行在仓库外创建 `start-ello`（权限 `0700`）。下面是启动脚本的内容；指向已准备好的本机 `0600` 环境文件，不要把凭据写进脚本、plist 或命令行参数。文件只允许主人修改，内容必须适合由 sh 加载。模型需要的环境变量也应由启动环境提供。

   ```sh
   #!/bin/sh
   set -eu
   umask 077
   set -a; . /ABSOLUTE/PATH/feishu.env; set +a; exec /ABSOLUTE/PATH/python/.venv/bin/ello serve
   ```

3. 结束前台的 `ello serve`。复制 `local.ello.serve.plist` 到 `~/Library/LaunchAgents/`，替换脚本、`ELLO_HOME`、日志的绝对路径。`EnvironmentVariables` 只用于不敏感的环境变量。不要把密钥设进用户域的全局环境。检查并安装：

   ```sh
   p="$HOME/Library/LaunchAgents/local.ello.serve.plist"
   plutil -lint "$p"
   launchctl bootstrap "gui/$(id -u)" "$p"
   launchctl print "gui/$(id -u)/local.ello.serve"
   ```

4. `ELLO_HOME/logs/ello.log` 记录飞书连接和事件处理情况；脚本路径、启动与配置错误先看 plist 指定的 `launchd.err`，标准输出在 `launchd.out`。凭据变更后重启服务。不要打开 shell 跟踪或 SDK 调试输出。

5. 卸载：执行 `launchctl bootout "gui/$(id -u)/local.ello.serve"`，再移走自己安装的 plist；保留 `ELLO_HOME` 及凭据文件。
