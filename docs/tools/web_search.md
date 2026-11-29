# `web_search`

模型无关的原生实时联网搜索工具：优先调用 Google Gemini Grounding（`google_search`），主源未配置、超时、网络/区域受限、限流或服务端错误时自动降级至 DeepSeek 联网搜索（`deepseek_web_search`）。

## 参数

| 参数 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `query` | `str`（`min_length=1`、非空白） | 必填 | 搜索关键词或自然语言检索问题 |
| `domains` | `list[str] \| None` | `None` | 可选的限定域名列表（如 `["docs.python.org", "github.com"]`），工具层自动转化为 `site:` 约束 |
| `recency` | `"day" \| "week" \| "month" \| "year" \| None` | `None` | 可选的时效范围提示 |
| `max_sources` | `int`（`1 <= max_sources <= 15`） | `8` | 最多保留的引用来源数量（按 URL 去重后裁剪） |

## 行为

工具属性：`read_only = True`、`concurrent_safe = True`、`timeout = 25.0`。

1. 读取 `ctx.web_search`（默认 `WebSearchConfig()`），若 `enabled = false` 直接抛出三要素 `ToolError`；
2. 按 `fallback_order`（默认 `("google", "deepseek")`）依次尝试搜索源，并动态分配请求超时预算，使主源超时后仍保留余量执行降级源；
3. 主搜索源 `GoogleGroundingProvider` 通过 `httpx` 请求 `POST {base_url}/v1beta/models/{model}:generateContent`（默认 `gemini-2.5-flash`），请求头携带 `x-goog-api-key`，启用 `tools: [{"google_search": {}}]` 与 `generationConfig.temperature = 0.0`，解析 `candidates[0].content.parts` 与 `groundingMetadata`（`webSearchQueries`、`groundingChunks`、`groundingSupports`、`searchEntryPoint.renderedContent`）；
4. 降级搜索源 `DeepSeekSearchProvider` 通过 `httpx` 请求 `POST {base_url}/chat/completions`（默认 `deepseek-flash`），使用 `Authorization: Bearer <key>`，启用 `tools: [{"type": "deepseek_web_search", "name": "deepseek_web_search"}]`，解析回答正文、`server_tool_calls[].calls[].action.queries`、`server_tool_calls[].calls[].sources[]` 与 `annotations[].url_citation`；
5. API Key 仅从进程环境变量（包含 `Settings.load()` 加载的 `.env` 与 `$ELLO_HOME/.env`）读取，且已登记到 `SECRET_ENV_FIELDS`，不会透传到 `bash` 或外部 Harness 子进程；
6. 全部搜索源均未配置或失败时，抛出包含原因、影响与可执行恢复建议的三要素 `ToolError`。

## 输出

- **模型可见文本**：精简检索摘要（超长截断至 8000 字符）+ 编号来源列表 `[1] 标题 - URL`（附裁剪后的摘要片段）+ 底部 `Provider` 与实际检索词 `Queries`；
- **结构化 `metadata`**：`WebSearchResult`（保留 `provider`、`queries`、`sources`、`supports` 与 `search_entry_html`；`summary` 标记 `exclude=True`，不重复写入 metadata）；
- **通用展示**：`display` 为 `WebSearch` / `<query>`；`result_summary` 为 `<count> sources via <provider>`。

## 错误

| 情况 | 结果 |
| --- | --- |
| `query` 为空或纯空白 | 参数校验失败，返回 `outcome = "retry"` |
| `max_sources` 超出 `1..15` | 参数校验失败，返回 `outcome = "retry"` |
| `[web_search] enabled = false` | `ToolError`：提示已禁用、无法联网及开启方法 |
| 全部搜索源未配置或失败 | `ToolError`：汇总各源失败原因、影响与配置/网络恢复建议 |
| 超过总超时预算（`25s`） | `ToolTimeoutError`（`B2102`） |
