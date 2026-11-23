# 用 magpie 给 Ello 选择模型

1. 在 Ello 仓库根目录运行 `magpie plugin add "$PWD/integrations/magpie"`。
2. 在 Ello 的 `config.toml` 中设置模型来源：

   ```toml
   [models]
   source = "file"
   ```

   magpie 固定写 `~/.ello/models.json`。如果自定义了 `$ELLO_HOME`，请在该目录的 `config.toml` 的 `[models]` 下另加 `file = "~/.ello/models.json"`。

3. 运行 `magpie models ello`，从列表中选一个 `provider/model`，运行 `magpie ello <provider/model>`。magpie 将所选模型写入 `default`，并更新 `base_url`、`api_key` 和 `models`；其他顶层键不变。
4. 运行 `jq -r '.default' ~/.ello/models.json` 核对模型名，无需显示密钥。
5. 运行 `magpie ello default` 断开。只要文件里的 `api_key` 仍被识别为 magpie 的密钥，magpie 就逐键恢复连接前的值，原来没有的键会删除。它不回滚整个文件。
