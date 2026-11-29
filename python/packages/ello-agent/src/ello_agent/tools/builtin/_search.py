"""联网搜索抽象与 Provider 实现：优先 Gemini Grounding，自动降级至 DeepSeek 联网搜索。"""

from __future__ import annotations

import os
from datetime import UTC, datetime, timedelta
from typing import Any, Literal, Protocol, cast
from urllib.parse import urlparse

import httpx
from pydantic import BaseModel, ConfigDict, Field, field_validator

type SearchProviderName = Literal["google", "deepseek"]
type SearchRecency = Literal["day", "week", "month", "year"]

_RECENCY_DELTAS: dict[SearchRecency, timedelta] = {
    "day": timedelta(days=1),
    "week": timedelta(days=7),
    "month": timedelta(days=30),
    "year": timedelta(days=365),
}

_RECENCY_LABELS: dict[SearchRecency, str] = {
    "day": "past 24 hours",
    "week": "past 7 days",
    "month": "past 30 days",
    "year": "past 1 year",
}

_GEMINI_BLOCKED_FINISH_REASONS = frozenset({"SAFETY", "RECITATION", "PROHIBITED_CONTENT", "BLOCKLIST", "SPII"})


class GoogleSearchConfig(BaseModel):
    """`[web_search.google]`：Google Gemini Grounding 搜索配置。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    model: str = Field(default="gemini-2.5-flash", min_length=1)
    api_key_env: str = Field(default="GEMINI_API_KEY", min_length=1)
    base_url: str = Field(default="https://generativelanguage.googleapis.com", min_length=1)


class DeepSeekSearchConfig(BaseModel):
    """`[web_search.deepseek]`：DeepSeek 联网搜索降级配置。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    model: str = Field(default="deepseek-flash", min_length=1)
    api_key_env: str = Field(default="DEEPSEEK_API_KEY", min_length=1)
    base_url: str = Field(default="https://api.deepseek.com", min_length=1)


class WebSearchConfig(BaseModel):
    """`[web_search]`：原生联网搜索工具与降级链配置。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    enabled: bool = True
    timeout_seconds: float = Field(default=25.0, gt=0, allow_inf_nan=False)
    fallback_order: tuple[SearchProviderName, ...] = ("google", "deepseek")
    google: GoogleSearchConfig = GoogleSearchConfig()
    deepseek: DeepSeekSearchConfig = DeepSeekSearchConfig()


class WebSearchArgs(BaseModel):
    """web_search 工具入参。"""

    query: str = Field(min_length=1, description="Search query or natural language question")
    domains: list[str] | None = Field(
        default=None,
        description="Optional domain allowlist, e.g. ['docs.python.org', 'github.com']",
    )
    recency: SearchRecency | None = Field(
        default=None,
        description="Optional time filter: 'day', 'week', 'month', or 'year'",
    )
    max_sources: int = Field(
        default=8,
        ge=1,
        le=15,
        description="Maximum number of cited sources to return (1-15)",
    )

    @field_validator("query")
    @classmethod
    def _validate_non_blank_query(cls, value: str) -> str:
        cleaned = value.strip()
        if not cleaned:
            raise ValueError("query must not be blank")
        return cleaned


class SearchSource(BaseModel):
    """单条可核验引用来源。"""

    title: str
    url: str
    snippet: str | None = None


class SearchSupport(BaseModel):
    """摘要片段与引用来源下标的映射。"""

    text: str
    chunk_indices: list[int] = Field(default_factory=list[int])
    confidence_scores: list[float] = Field(default_factory=list[float])


class WebSearchResult(BaseModel):
    """联网搜索结构化输出；摘要正文仅交付模型上下文，不重复写入 metadata。"""

    provider: str
    queries: list[str] = Field(default_factory=list[str])
    summary: str = Field(default="", exclude=True)
    sources: list[SearchSource] = Field(default_factory=list[SearchSource])
    supports: list[SearchSupport] = Field(default_factory=list[SearchSupport])
    search_entry_html: str | None = None


class SearchProvider(Protocol):
    """可插拔联网搜索源协议。"""

    name: str

    async def search(self, args: WebSearchArgs) -> WebSearchResult:
        """执行一次联网搜索并返回结构化结果。"""
        ...


class ProviderUnavailableError(RuntimeError):
    """搜索源不可用（未配置密钥、网络超时、限流、区域受限或响应异常），可触发降级。"""

    def __init__(self, provider: str, reason: str) -> None:
        self.provider = provider
        self.reason = reason
        super().__init__(f"{provider}: {reason}")


def normalize_domains(domains: list[str] | None) -> list[str]:
    """清理域名列表：去除空白、`site:` 前缀并保持顺序去重。"""
    if not domains:
        return []
    cleaned: list[str] = []
    seen: set[str] = set()
    for raw in domains:
        item = raw.strip()
        if item.lower().startswith("site:"):
            item = item[5:].strip()
        if not item or item in seen:
            continue
        seen.add(item)
        cleaned.append(item)
    return cleaned


def build_search_prompt(args: WebSearchArgs) -> str:
    """结合域名限定与时效范围构造发送给搜索模型的检索提示词。"""
    domains = normalize_domains(args.domains)
    query_part = args.query
    if domains:
        site_expr = " OR ".join(f"site:{domain}" for domain in domains)
        query_part = f"{args.query} ({site_expr})"

    lines = [
        "Search the web and provide a concise, factual summary with verifiable sources.",
        f"Query: {query_part}",
    ]
    if domains:
        lines.append(f"Restrict results to these domains: {', '.join(domains)}.")
    if args.recency is not None:
        cutoff = (datetime.now(UTC) - _RECENCY_DELTAS[args.recency]).strftime("%Y-%m-%d")
        lines.append(f"Prioritize information from the {_RECENCY_LABELS[args.recency]} (since {cutoff} UTC).")
    return "\n".join(lines)


def _fallback_title(url: str) -> str:
    parsed = urlparse(url)
    return parsed.netloc or url


def _as_dict(value: object) -> dict[str, Any] | None:
    return cast(dict[str, Any], value) if isinstance(value, dict) else None


def _as_list(value: object) -> list[Any]:
    return cast(list[Any], value) if isinstance(value, list) else []


def _extract_error_detail(response: httpx.Response) -> str:
    try:
        payload = response.json()
    except ValueError:
        text = response.text.strip()
        return f"HTTP {response.status_code}: {text[:200]}" if text else f"HTTP {response.status_code}"

    root = _as_dict(payload)
    if root is None:
        return f"HTTP {response.status_code}"
    err = _as_dict(root.get("error"))
    if err is not None:
        message = str(err.get("message") or "").strip()
        status = str(err.get("status") or err.get("code") or "").strip()
        detail = f"{status}: {message}" if status and message else (message or status)
        if detail:
            return f"HTTP {response.status_code} ({detail[:200]})"
    return f"HTTP {response.status_code}"


def _read_api_key(provider: str, env_name: str) -> str:
    key = os.getenv(env_name, "").strip()
    if not key:
        raise ProviderUnavailableError(provider, f"环境变量 {env_name} 未设置")
    return key


def _make_client(timeout: float, transport: httpx.AsyncBaseTransport | None) -> httpx.AsyncClient:
    http_timeout = httpx.Timeout(timeout, connect=min(10.0, timeout))
    if transport is not None:
        return httpx.AsyncClient(timeout=http_timeout, transport=transport, trust_env=True)
    return httpx.AsyncClient(timeout=http_timeout, trust_env=True)


async def _post_json(
    provider: str,
    url: str,
    headers: dict[str, str],
    payload: dict[str, Any],
    timeout: float,
    transport: httpx.AsyncBaseTransport | None,
) -> dict[str, Any]:
    try:
        async with _make_client(timeout, transport) as client:
            response = await client.post(url, headers=headers, json=payload)
    except httpx.TimeoutException as exc:
        raise ProviderUnavailableError(provider, f"请求超时（{timeout:.1f}s）") from exc
    except httpx.HTTPError as exc:
        raise ProviderUnavailableError(provider, f"网络请求失败（{type(exc).__name__}）") from exc

    if response.status_code >= 400:
        raise ProviderUnavailableError(provider, _extract_error_detail(response))

    try:
        parsed = response.json()
    except ValueError as exc:
        raise ProviderUnavailableError(provider, "响应不是合法 JSON") from exc

    data = _as_dict(parsed)
    if data is None:
        raise ProviderUnavailableError(provider, "响应 JSON 根节点格式异常")
    return data


class GoogleGroundingProvider:
    """基于 Gemini REST API（`google_search` Grounding）的联网搜索源。"""

    name = "google"

    def __init__(
        self,
        config: GoogleSearchConfig | None = None,
        *,
        timeout: float = 25.0,
        transport: httpx.AsyncBaseTransport | None = None,
    ) -> None:
        self._config = config or GoogleSearchConfig()
        self._timeout = timeout
        self._transport = transport

    def is_configured(self) -> bool:
        """检查是否已设置对应的 API Key 环境变量。"""
        return bool(os.getenv(self._config.api_key_env, "").strip())

    async def search(self, args: WebSearchArgs) -> WebSearchResult:
        """调用 Gemini `:generateContent` 并解析 `groundingMetadata`。"""
        api_key = _read_api_key(self.name, self._config.api_key_env)
        base_url = self._config.base_url.rstrip("/")
        url = f"{base_url}/v1beta/models/{self._config.model}:generateContent"
        headers = {"x-goog-api-key": api_key, "Content-Type": "application/json"}
        payload: dict[str, Any] = {
            "contents": [{"parts": [{"text": build_search_prompt(args)}]}],
            "tools": [{"google_search": {}}],
            "generationConfig": {"temperature": 0.0},
        }
        data = await _post_json(self.name, url, headers, payload, self._timeout, self._transport)
        return _parse_gemini_response(self.name, data, args.max_sources)


def _parse_gemini_response(provider: str, data: dict[str, Any], max_sources: int) -> WebSearchResult:
    candidates = _as_list(data.get("candidates"))
    if not candidates:
        raise ProviderUnavailableError(provider, "响应缺少 candidates")
    candidate = _as_dict(candidates[0])
    if candidate is None:
        raise ProviderUnavailableError(provider, "响应 candidate 格式异常")

    finish_reason = str(candidate.get("finishReason") or "")
    summary = _extract_gemini_text(candidate)
    if not summary and finish_reason in _GEMINI_BLOCKED_FINISH_REASONS:
        raise ProviderUnavailableError(provider, f"响应被内容策略拦截（finishReason={finish_reason}）")

    grounding = _as_dict(candidate.get("groundingMetadata"))
    if grounding is None:
        if not summary:
            raise ProviderUnavailableError(provider, "响应缺少有效文本与 groundingMetadata")
        return WebSearchResult(provider=provider, summary=summary)

    queries = [q.strip() for q in _as_list(grounding.get("webSearchQueries")) if isinstance(q, str) and q.strip()]
    sources, index_map = _extract_gemini_sources(_as_list(grounding.get("groundingChunks")), max_sources)
    supports = _extract_gemini_supports(_as_list(grounding.get("groundingSupports")), index_map)
    entry_point = _as_dict(grounding.get("searchEntryPoint"))
    rendered = entry_point.get("renderedContent") if entry_point else None
    search_entry_html = rendered if isinstance(rendered, str) and rendered.strip() else None

    if not summary and not sources:
        raise ProviderUnavailableError(provider, "未返回有效摘要与引用来源")

    return WebSearchResult(
        provider=provider,
        queries=queries,
        summary=summary,
        sources=sources,
        supports=supports,
        search_entry_html=search_entry_html,
    )


def _extract_gemini_text(candidate: dict[str, Any]) -> str:
    content = _as_dict(candidate.get("content"))
    if content is None:
        return ""
    texts: list[str] = []
    for raw_part in _as_list(content.get("parts")):
        part = _as_dict(raw_part)
        if part is None or part.get("thought") is True:
            continue
        text = part.get("text")
        if isinstance(text, str) and text.strip():
            texts.append(text.strip())
    return "\n\n".join(texts)


def _extract_gemini_sources(raw_chunks: list[Any], max_sources: int) -> tuple[list[SearchSource], dict[int, int]]:
    sources: list[SearchSource] = []
    index_map: dict[int, int] = {}
    url_to_idx: dict[str, int] = {}
    for orig_idx, raw_chunk in enumerate(raw_chunks):
        chunk = _as_dict(raw_chunk)
        web = _as_dict(chunk.get("web")) if chunk is not None else None
        if web is None:
            continue
        raw_uri = web.get("uri")
        if not isinstance(raw_uri, str) or not raw_uri.strip():
            continue
        uri = raw_uri.strip()
        if uri in url_to_idx:
            index_map[orig_idx] = url_to_idx[uri]
            continue
        if len(sources) >= max_sources:
            continue
        raw_title = web.get("title")
        title = raw_title.strip() if isinstance(raw_title, str) and raw_title.strip() else _fallback_title(uri)
        new_idx = len(sources)
        sources.append(SearchSource(title=title, url=uri))
        url_to_idx[uri] = new_idx
        index_map[orig_idx] = new_idx
    return sources, index_map


def _extract_gemini_supports(raw_supports: list[Any], index_map: dict[int, int]) -> list[SearchSupport]:
    supports: list[SearchSupport] = []
    for raw_support in raw_supports:
        support = _as_dict(raw_support)
        if support is None:
            continue
        segment = _as_dict(support.get("segment"))
        text = segment.get("text") if segment is not None else None
        if not isinstance(text, str) or not text.strip():
            continue
        raw_indices = _as_list(support.get("groundingChunkIndices"))
        raw_scores = _as_list(support.get("confidenceScores"))
        mapped_indices: list[int] = []
        mapped_scores: list[float] = []
        for pos, raw_idx in enumerate(raw_indices):
            if not isinstance(raw_idx, int) or raw_idx not in index_map:
                continue
            mapped_indices.append(index_map[raw_idx])
            if pos < len(raw_scores) and isinstance(raw_scores[pos], (int, float)):
                mapped_scores.append(float(raw_scores[pos]))
        if mapped_indices:
            supports.append(SearchSupport(text=text, chunk_indices=mapped_indices, confidence_scores=mapped_scores))
    return supports


class DeepSeekSearchProvider:
    """基于 DeepSeek `deepseek_web_search` 服务端工具的降级联网搜索源。"""

    name = "deepseek"

    def __init__(
        self,
        config: DeepSeekSearchConfig | None = None,
        *,
        timeout: float = 25.0,
        transport: httpx.AsyncBaseTransport | None = None,
    ) -> None:
        self._config = config or DeepSeekSearchConfig()
        self._timeout = timeout
        self._transport = transport

    def is_configured(self) -> bool:
        """检查是否已设置对应的 API Key 环境变量。"""
        return bool(os.getenv(self._config.api_key_env, "").strip())

    async def search(self, args: WebSearchArgs) -> WebSearchResult:
        """调用 DeepSeek `/chat/completions`（开启 `deepseek_web_search`）并解析摘要与来源。"""
        api_key = _read_api_key(self.name, self._config.api_key_env)
        base = self._config.base_url.rstrip("/")
        url = base if base.endswith("/chat/completions") else f"{base}/chat/completions"
        headers = {"Authorization": f"Bearer {api_key}", "Content-Type": "application/json"}
        payload: dict[str, Any] = {
            "model": self._config.model,
            "thinking": {"type": "disabled"},
            "tools": [{"type": "deepseek_web_search", "name": "deepseek_web_search"}],
            "messages": [{"role": "user", "content": build_search_prompt(args)}],
            "stream": False,
        }
        data = await _post_json(self.name, url, headers, payload, self._timeout, self._transport)
        return _parse_deepseek_response(self.name, data, args.max_sources)


def _parse_deepseek_response(provider: str, data: dict[str, Any], max_sources: int) -> WebSearchResult:
    choices = _as_list(data.get("choices"))
    if not choices:
        raise ProviderUnavailableError(provider, "响应缺少 choices")
    choice = _as_dict(choices[0])
    message = _as_dict(choice.get("message")) if choice is not None else None
    if message is None:
        raise ProviderUnavailableError(provider, "响应缺少 message")

    raw_content = message.get("content")
    summary = raw_content.strip() if isinstance(raw_content, str) else ""

    queries, sources, failed_error = _extract_deepseek_tool_calls(
        _as_list(message.get("server_tool_calls")), max_sources
    )
    if len(sources) < max_sources:
        _merge_deepseek_annotations(_as_list(message.get("annotations")), sources, max_sources)

    if failed_error is not None and not sources:
        raise ProviderUnavailableError(provider, f"服务端搜索调用失败（{failed_error}）")
    if not summary and not sources:
        raise ProviderUnavailableError(provider, "未返回有效摘要与引用来源")

    return WebSearchResult(provider=provider, queries=queries, summary=summary, sources=sources)


def _extract_deepseek_tool_calls(
    server_tool_calls: list[Any], max_sources: int
) -> tuple[list[str], list[SearchSource], str | None]:
    queries: list[str] = []
    seen_queries: set[str] = set()
    sources: list[SearchSource] = []
    seen_urls: set[str] = set()
    failed_error: str | None = None

    for raw_step in server_tool_calls:
        step = _as_dict(raw_step)
        if step is None:
            continue
        for raw_call in _as_list(step.get("calls")):
            call = _as_dict(raw_call)
            if call is None:
                continue
            _collect_deepseek_queries(call, queries, seen_queries)
            if call.get("status") == "failed":
                err = _as_dict(call.get("error"))
                failed_error = str(err.get("code") or err.get("message") or "unavailable") if err else "unavailable"
            _collect_deepseek_sources(_as_list(call.get("sources")), sources, seen_urls, max_sources)
    return queries, sources, failed_error


def _collect_deepseek_queries(call: dict[str, Any], queries: list[str], seen: set[str]) -> None:
    action = _as_dict(call.get("action"))
    if action is None:
        return
    for raw_q in _as_list(action.get("queries")):
        if isinstance(raw_q, str) and (q := raw_q.strip()) and q not in seen:
            seen.add(q)
            queries.append(q)


def _collect_deepseek_sources(
    raw_sources: list[Any], sources: list[SearchSource], seen_urls: set[str], max_sources: int
) -> None:
    for raw_src in raw_sources:
        if len(sources) >= max_sources:
            break
        src = _as_dict(raw_src)
        if src is None:
            continue
        raw_url = src.get("url")
        if not isinstance(raw_url, str) or not (url := raw_url.strip()) or url in seen_urls:
            continue
        seen_urls.add(url)
        raw_title = src.get("title")
        title = raw_title.strip() if isinstance(raw_title, str) and raw_title.strip() else _fallback_title(url)
        raw_snippet = src.get("snippet")
        snippet = raw_snippet.strip() if isinstance(raw_snippet, str) and raw_snippet.strip() else None
        sources.append(SearchSource(title=title, url=url, snippet=snippet))


def _merge_deepseek_annotations(annotations: list[Any], sources: list[SearchSource], max_sources: int) -> None:
    seen_urls = {src.url for src in sources}
    for raw_ann in annotations:
        if len(sources) >= max_sources:
            break
        ann = _as_dict(raw_ann)
        if ann is None or ann.get("type") != "url_citation":
            continue
        citation = _as_dict(ann.get("url_citation"))
        if citation is None:
            continue
        raw_url = citation.get("url")
        if not isinstance(raw_url, str) or not (url := raw_url.strip()) or url in seen_urls:
            continue
        seen_urls.add(url)
        raw_title = citation.get("title")
        title = raw_title.strip() if isinstance(raw_title, str) and raw_title.strip() else _fallback_title(url)
        sources.append(SearchSource(title=title, url=url))
