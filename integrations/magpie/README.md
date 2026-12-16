# 用 magpie 给 Ello 选择模型

1. 在 Ello 仓库根目录运行 `magpie plugin add "$PWD/integrations/magpie"`。
2. 运行 `magpie models ello`，从列表中选一个 `provider/model`，再运行 `magpie ello <provider/model>`。magpie 会将所选模型固定写入 `~/.ello/models.json` 的 `default` 字段，并更新 `base_url`、`api_key` 和 `models`，保留其他顶层键不变。
3. 运行 `jq -r '.default' ~/.ello/models.json` 核对当前模型名，无需打印密钥。
4. 启动原生 Go `ello-server` 时，如需将 `~/.ello/models.json` 中的网关地址与模型映射到进程环境，可导出 `OPENAI_BASE_URL`、`OPENAI_API_KEY`、`ELLO_OPENAI_MODEL`（或使用 `KIMI_API_KEY` / `ANTHROPIC_API_KEY` / `GEMINI_API_KEY`）；相关环境变量说明见 `deploy/docker/ello.env.example`。
5. 运行 `magpie ello default` 断开连接。只要文件里的 `api_key` 仍属于 magpie 管理的密钥，magpie 会逐键恢复连接前的值并删除新增键，不会回滚整个文件。
