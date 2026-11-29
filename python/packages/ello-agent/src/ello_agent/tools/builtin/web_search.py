"""web_search 工具：模型无关的原生实时联网搜索工具。"""

from __future__ import annotations

import asyncio
import time
from collections.abc import Mapping
from pathlib import Path

import httpx

from ello_agent.errors import ToolError

from ..base import Tool, ToolContext, ToolDisplay
from ._search import (
    DeepSeekSearchProvider,
    GoogleGroundingProvider,
    ProviderUnavailableError,
    SearchProvider,
    SearchProviderName,
    WebSearchArgs,
    WebSearchConfig,
    WebSearchResult,
)

_MAX_SUMMARY_CHARS = 8000
_MAX_SNIPPET_CHARS = 300


class WebSearchTool(Tool[WebSearchArgs, WebSearchResult]):
    """基于可插拔 SearchProvider 的实时联网搜索工具，优先 Google Grounding，失败时自动降级。"""

    name = "web_search"
    description = (
        "Search the live web for up-to-date facts, documentation, news, and verifiable citations. "
        "Returns a concise synthesized summary together with numbered source URLs. "
        "Supports optional domain filtering (`domains`) and time filtering (`recency`). "
        "Use this when information may have changed recently or cannot be verified from the local workspace."
    )
    args_type = WebSearchArgs
    output_type = WebSearchResult
    read_only = True
    concurrent_safe = True
    timeout = 25.0

    def __init__(self, *, providers: Mapping[str, SearchProvider] | None = None) -> None:
        self._providers = dict(providers) if providers is not None else None

    async def call(self, args: WebSearchArgs, ctx: ToolContext) -> WebSearchResult:
        """按配置的降级顺序执行联网搜索；全部失败时返回三要素 ToolError。"""
        cfg = ctx.web_search or WebSearchConfig()
        if not cfg.enabled:
            raise ToolError(
                "联网搜索已禁用（[web_search] enabled = false）：当前无法发起实时联网检索。"
                "请在配置文件中将 [web_search] enabled 设为 true 后重试。"
            )

        order = tuple(dict.fromkeys(cfg.fallback_order))
        if not order:
            raise ToolError(
                "联网搜索未配置可用搜索源（fallback_order 为空）：当前无法发起实时联网检索。"
                '请在 [web_search] 中配置 fallback_order（例如 ["google", "deepseek"]）后重试。'
            )

        deadline = time.monotonic() + cfg.timeout_seconds
        failures: list[str] = []

        for idx, name in enumerate(order):
            remaining = deadline - time.monotonic()
            if remaining <= 0.05:
                failures.append(f"{name}: 总预算超时（{cfg.timeout_seconds:.1f}s）")
                break

            has_backup = self._has_configured_backup(order[idx + 1 :], cfg)
            attempt_timeout = min(remaining, max(0.05, remaining * 0.5)) if has_backup else remaining
            provider = self._build_provider(name, cfg, attempt_timeout)

            try:
                async with asyncio.timeout(attempt_timeout):
                    return await provider.search(args)
            except ProviderUnavailableError as exc:
                failures.append(f"{exc.provider}: {exc.reason}")
            except (TimeoutError, httpx.TimeoutException):
                failures.append(f"{name}: 请求超时（{attempt_timeout:.1f}s）")
            except httpx.HTTPError as exc:
                failures.append(f"{name}: 网络请求失败（{type(exc).__name__}）")

        raise ToolError(_format_all_failed_error(failures, cfg))

    def to_content(self, output: WebSearchResult) -> str:
        """生成模型可见文本：精简摘要、编号引用来源与实际搜索源标识。"""
        blocks: list[str] = []
        if output.summary:
            blocks.append(_clip_text(output.summary.strip(), _MAX_SUMMARY_CHARS))

        if output.sources:
            lines = ["Sources:"]
            for idx, src in enumerate(output.sources, start=1):
                line = f"[{idx}] {src.title} - {src.url}"
                if src.snippet:
                    line = f"{line}\n    {_clip_text(src.snippet, _MAX_SNIPPET_CHARS)}"
                lines.append(line)
            blocks.append("\n".join(lines))
        else:
            blocks.append("Sources: (none)")

        footer = f"Provider: {output.provider}"
        if output.queries:
            footer += f" | Queries: {', '.join(output.queries)}"
        blocks.append(footer)
        return "\n\n".join(blocks)

    def display(self, args: WebSearchArgs, cwd: Path | None) -> ToolDisplay:
        """展示工具标题与搜索词摘要。"""
        return ToolDisplay(title="WebSearch", summary=args.query)

    def result_summary(self, output: WebSearchResult) -> str:
        """展示命中来源数量与实际使用的搜索源。"""
        return f"{len(output.sources)} sources via {output.provider}"

    def _has_configured_backup(self, rest: tuple[SearchProviderName, ...], cfg: WebSearchConfig) -> bool:
        for name in rest:
            if self._providers is not None:
                if name in self._providers:
                    return True
                continue
            if name == "google" and GoogleGroundingProvider(cfg.google).is_configured():
                return True
            if name == "deepseek" and DeepSeekSearchProvider(cfg.deepseek).is_configured():
                return True
        return False

    def _build_provider(self, name: SearchProviderName, cfg: WebSearchConfig, attempt_timeout: float) -> SearchProvider:
        if self._providers is not None and name in self._providers:
            return self._providers[name]
        if name == "google":
            return GoogleGroundingProvider(cfg.google, timeout=attempt_timeout)
        return DeepSeekSearchProvider(cfg.deepseek, timeout=attempt_timeout)


def _clip_text(text: str, limit: int) -> str:
    if len(text) <= limit:
        return text
    return f"{text[:limit]}… [truncated]"


def _format_all_failed_error(failures: list[str], cfg: WebSearchConfig) -> str:
    reasons = "；".join(failures) if failures else "未尝试任何搜索源"
    google_env = cfg.google.api_key_env
    deepseek_env = cfg.deepseek.api_key_env
    return (
        f"联网搜索失败（{reasons}）：本次检索未能获取任何联网结果。"
        f"请检查环境变量或 .env 中是否已正确配置 {google_env} / {deepseek_env}，"
        "确认网络代理及 [web_search] 配置可用后重试。"
    )
