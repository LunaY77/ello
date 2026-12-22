# 用 magpie 给 Ello 选择模型

1. 在 Ello 仓库根目录运行 `magpie plugin add "$PWD/integrations/magpie"`。
2. 运行 `magpie models ello`，从列表中选一个 `provider/model`，再运行 `magpie ello <provider/model>`。magpie 会将所选模型固定写入 `~/.ello/models.json` 的 `default` 字段，并更新 `base_url`、`api_key` 和 `models`，保留其他顶层键不变。
3. 运行 `jq -r '.default' ~/.ello/models.json` 核对当前模型名，无需打印密钥。
4. 原生 Go `ello-server` 已自动读取并按文件变更热加载 `$ELLO_HOME/models.json`（默认 `~/.ello/models.json`），并在探测与执行期间自动发现所配置 OpenAI 兼容网关的 `/v1/models` 模型目录，无需手工重复导出环境变量；如需额外配置独立直连厂商凭据，仍可使用 `OPENAI_BASE_URL` / `OPENAI_API_KEY` / `KIMI_API_KEY` / `ANTHROPIC_API_KEY` / `GEMINI_API_KEY`（说明见 `deploy/docker/ello.env.example`）。
5. 运行 `magpie ello default` 断开连接。只要文件里的 `api_key` 仍属于 magpie 管理的密钥，magpie 会逐键恢复连接前的值并删除新增键，不会回滚整个文件。
