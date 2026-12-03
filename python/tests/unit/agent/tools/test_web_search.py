"""web_search 工具与 SearchProvider 的离线单元测试（含 MockTransport）。"""

from __future__ import annotations

import asyncio
import json
from pathlib import Path
from typing import Any

import httpx
import pytest

from ello_agent.errors import ErrorCode
from ello_agent.queue import SteerQueue
from ello_agent.tasks import TaskRegistry
from ello_agent.tools import BUILTIN_TOOLS, FileReadState, ToolContext, ToolRegistry, ToolRound, ToolScheduler
from ello_agent.tools.builtin import (
    DeepSeekSearchConfig,
    DeepSeekSearchProvider,
    GoogleGroundingProvider,
    GoogleSearchConfig,
    ProviderUnavailableError,
    SearchSource,
    WebSearchArgs,
    WebSearchConfig,
    WebSearchResult,
    WebSearchTool,
)
from tests.support import returned


def _ctx(web_search: WebSearchConfig | None = None) -> ToolContext:
    return ToolContext("agent", TaskRegistry(), FileReadState(), web_search=web_search)


def _google_payload() -> dict[str, Any]:
    return {
        "candidates": [
            {
                "finishReason": "STOP",
                "content": {
                    "parts": [
                        {"text": "hidden thought", "thought": True},
                        {"text": "Python 3.13 introduced experimental free-threaded mode."},
                    ]
                },
                "groundingMetadata": {
                    "webSearchQueries": ["python 3.13 release notes", "python 3.13 free threaded"],
                    "groundingChunks": [
                        {
                            "web": {
                                "uri": "https://docs.python.org/3.13/whatsnew/3.13.html",
                                "title": "What's New In Python 3.13",
                            }
                        },
                        {
                            "web": {
                                "uri": "https://docs.python.org/3.13/whatsnew/3.13.html",
                                "title": "Duplicate",
                            }
                        },
                        {"web": {"uri": "https://peps.python.org/pep-0703/", "title": ""}},
                        {"web": {}},
                    ],
                    "groundingSupports": [
                        {
                            "segment": {
                                "startIndex": 0,
                                "endIndex": 55,
                                "text": "Python 3.13 introduced experimental free-threaded mode.",
                            },
                            "groundingChunkIndices": [0, 2],
                            "confidenceScores": [0.95, 0.88],
                        }
                    ],
                    "searchEntryPoint": {"renderedContent": "<div>Google Search</div>"},
                },
            }
        ]
    }


def _deepseek_payload() -> dict[str, Any]:
    return {
        "choices": [
            {
                "message": {
                    "role": "assistant",
                    "content": "Python 3.13 adds free-threaded support and JIT.",
                    "server_tool_calls": [
                        {
                            "index": 0,
                            "calls": [
                                {
                                    "index": 0,
                                    "id": "srvtoolu_1",
                                    "type": "deepseek_web_search",
                                    "kind": "search",
                                    "action": {"type": "search", "queries": ["python 3.13 features"]},
                                    "status": "completed",
                                    "sources": [
                                        {
                                            "type": "url",
                                            "url": "https://docs.python.org/3.13/",
                                            "title": "Python 3.13 Docs",
                                            "snippet": "Official documentation for Python 3.13.",
                                        },
                                        {
                                            "type": "url",
                                            "url": "https://docs.python.org/3.13/",
                                            "title": "Duplicate",
                                            "snippet": "Should be deduplicated.",
                                        },
                                    ],
                                }
                            ],
                        }
                    ],
                    "annotations": [
                        {
                            "type": "url_citation",
                            "url_citation": {
                                "url": "https://peps.python.org/pep-0703/",
                                "title": "PEP 703",
                                "start_index": 0,
                                "end_index": 10,
                            },
                        }
                    ],
                }
            }
        ]
    }


async def test_google_grounding_provider_parses_metadata_domains_and_truncation(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setenv("GEMINI_API_KEY", "AIza-test-secret-key")
    captured: dict[str, Any] = {}

    def handler(request: httpx.Request) -> httpx.Response:
        captured["url"] = str(request.url)
        captured["headers"] = dict(request.headers)
        captured["body"] = json.loads(request.content.decode("utf-8"))
        return httpx.Response(200, json=_google_payload())

    provider = GoogleGroundingProvider(
        GoogleSearchConfig(base_url="https://generativelanguage.googleapis.com/"),
        transport=httpx.MockTransport(handler),
    )
    args = WebSearchArgs(
        query="python 3.13 free-threaded",
        domains=["docs.python.org", "site:peps.python.org", "docs.python.org", ""],
        recency="month",
        max_sources=2,
    )
    result = await provider.search(args)

    assert captured["url"] == "https://generativelanguage.googleapis.com/v1beta/models/gemini-2.5-flash:generateContent"
    assert captured["headers"]["x-goog-api-key"] == "AIza-test-secret-key"
    assert captured["body"]["tools"] == [{"google_search": {}}]
    assert captured["body"]["generationConfig"] == {"temperature": 0.0}
    prompt = captured["body"]["contents"][0]["parts"][0]["text"]
    assert "site:docs.python.org OR site:peps.python.org" in prompt
    assert "past 30 days" in prompt

    assert result.provider == "google"
    assert result.queries == ["python 3.13 release notes", "python 3.13 free threaded"]
    assert result.summary == "Python 3.13 introduced experimental free-threaded mode."
    assert len(result.sources) == 2
    assert result.sources[0].url == "https://docs.python.org/3.13/whatsnew/3.13.html"
    assert result.sources[1].title == "peps.python.org"
    assert result.supports[0].chunk_indices == [0, 1]
    assert result.search_entry_html == "<div>Google Search</div>"


async def test_google_grounding_handles_missing_metadata_and_max_sources_cap(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setenv("GEMINI_API_KEY", "AIza-test-key")

    def no_meta_handler(_: httpx.Request) -> httpx.Response:
        return httpx.Response(
            200,
            json={"candidates": [{"finishReason": "STOP", "content": {"parts": [{"text": "Direct summary"}]}}]},
        )

    provider = GoogleGroundingProvider(transport=httpx.MockTransport(no_meta_handler))
    res = await provider.search(WebSearchArgs(query="what is 2+2"))
    assert res.summary == "Direct summary"
    assert res.sources == []
    assert res.queries == []

    def many_chunks_handler(_: httpx.Request) -> httpx.Response:
        chunks = [{"web": {"uri": f"https://example.com/{i}", "title": f"Item {i}"}} for i in range(10)]
        return httpx.Response(
            200,
            json={
                "candidates": [
                    {
                        "content": {"parts": [{"text": "Many sources"}]},
                        "groundingMetadata": {"groundingChunks": chunks},
                    }
                ]
            },
        )

    capped = await GoogleGroundingProvider(transport=httpx.MockTransport(many_chunks_handler)).search(
        WebSearchArgs(query="many", max_sources=3)
    )
    assert len(capped.sources) == 3
    assert [s.url for s in capped.sources] == [
        "https://example.com/0",
        "https://example.com/1",
        "https://example.com/2",
    ]


async def test_google_grounding_safety_block_raises_provider_error(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("GEMINI_API_KEY", "AIza-test-key")
    provider = GoogleGroundingProvider(
        transport=httpx.MockTransport(lambda _: httpx.Response(200, json={"candidates": [{"finishReason": "SAFETY"}]}))
    )
    with pytest.raises(ProviderUnavailableError, match="SAFETY"):
        await provider.search(WebSearchArgs(query="blocked"))


async def test_deepseek_provider_parses_tool_calls_and_annotations(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("DEEPSEEK_API_KEY", "sk-deepseek-test")
    captured: dict[str, Any] = {}

    def handler(request: httpx.Request) -> httpx.Response:
        captured["url"] = str(request.url)
        captured["auth"] = request.headers.get("authorization")
        captured["body"] = json.loads(request.content.decode("utf-8"))
        return httpx.Response(200, json=_deepseek_payload())

    provider = DeepSeekSearchProvider(
        DeepSeekSearchConfig(base_url="https://api.deepseek.com/v1/"),
        transport=httpx.MockTransport(handler),
    )
    res = await provider.search(WebSearchArgs(query="python 3.13", max_sources=5))

    assert captured["url"] == "https://api.deepseek.com/v1/chat/completions"
    assert captured["auth"] == "Bearer sk-deepseek-test"
    assert captured["body"]["model"] == "deepseek-flash"
    assert captured["body"]["tools"] == [{"type": "deepseek_web_search", "name": "deepseek_web_search"}]
    assert captured["body"]["thinking"] == {"type": "disabled"}
    assert captured["body"]["stream"] is False

    assert res.provider == "deepseek"
    assert res.queries == ["python 3.13 features"]
    assert res.summary == "Python 3.13 adds free-threaded support and JIT."
    assert [(s.url, s.title) for s in res.sources] == [
        ("https://docs.python.org/3.13/", "Python 3.13 Docs"),
        ("https://peps.python.org/pep-0703/", "PEP 703"),
    ]


async def test_deepseek_provider_failed_server_tool_call_triggers_error(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("DEEPSEEK_API_KEY", "sk-deepseek-test")
    payload: dict[str, object] = {
        "choices": [
            {
                "message": {
                    "content": "Unable to search right now.",
                    "server_tool_calls": [
                        {
                            "index": 0,
                            "calls": [
                                {
                                    "index": 0,
                                    "type": "deepseek_web_search",
                                    "status": "failed",
                                    "error": {"code": "unavailable"},
                                    "sources": [],
                                }
                            ],
                        }
                    ],
                }
            }
        ]
    }
    provider = DeepSeekSearchProvider(transport=httpx.MockTransport(lambda _: httpx.Response(200, json=payload)))
    with pytest.raises(ProviderUnavailableError, match="unavailable"):
        await provider.search(WebSearchArgs(query="news"))


@pytest.mark.parametrize(
    "scenario",
    ["missing_key", "timeout", "connect_error", "region_403", "rate_limit_429", "server_503"],
)
async def test_web_search_falls_back_to_deepseek_on_primary_failure(
    monkeypatch: pytest.MonkeyPatch, scenario: str
) -> None:
    monkeypatch.setenv("DEEPSEEK_API_KEY", "sk-deepseek-fallback")
    if scenario == "missing_key":
        monkeypatch.delenv("GEMINI_API_KEY", raising=False)
    else:
        monkeypatch.setenv("GEMINI_API_KEY", "AIza-primary-key")

    def google_handler(request: httpx.Request) -> httpx.Response:
        if scenario == "timeout":
            raise httpx.ReadTimeout("timed out", request=request)
        if scenario == "connect_error":
            raise httpx.ConnectError("connection refused", request=request)
        if scenario == "region_403":
            return httpx.Response(
                403,
                json={
                    "error": {
                        "status": "PERMISSION_DENIED",
                        "message": "User location is not supported for the API use",
                    }
                },
            )
        if scenario == "rate_limit_429":
            return httpx.Response(429, json={"error": {"status": "RESOURCE_EXHAUSTED", "message": "Quota exceeded"}})
        return httpx.Response(503, json={"error": {"status": "UNAVAILABLE", "message": "Backend unavailable"}})

    google = GoogleGroundingProvider(transport=httpx.MockTransport(google_handler))
    deepseek = DeepSeekSearchProvider(
        transport=httpx.MockTransport(lambda _: httpx.Response(200, json=_deepseek_payload()))
    )
    tool = WebSearchTool(providers={"google": google, "deepseek": deepseek})

    result = await tool.call(WebSearchArgs(query="python 3.13"), _ctx())
    assert result.provider == "deepseek"
    assert len(result.sources) == 2


async def test_web_search_timeout_budget_allows_fallback_when_primary_hangs() -> None:
    class HangingGoogle:
        name = "google"

        async def search(self, args: WebSearchArgs) -> WebSearchResult:
            await asyncio.sleep(5)
            return WebSearchResult(provider="google", summary="too late")

    class FastDeepSeek:
        name = "deepseek"

        async def search(self, args: WebSearchArgs) -> WebSearchResult:
            return WebSearchResult(
                provider="deepseek",
                summary="Recovered via fallback",
                sources=[SearchSource(title="Example", url="https://example.com")],
            )

    tool = WebSearchTool(providers={"google": HangingGoogle(), "deepseek": FastDeepSeek()})
    cfg = WebSearchConfig(timeout_seconds=0.4)
    result = await tool.call(WebSearchArgs(query="timeout budget"), _ctx(cfg))
    assert result.provider == "deepseek"
    assert result.summary == "Recovered via fallback"


async def test_web_search_all_failed_and_disabled_return_three_part_tool_error(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.delenv("GEMINI_API_KEY", raising=False)
    monkeypatch.delenv("DEEPSEEK_API_KEY", raising=False)

    tool = WebSearchTool()
    scheduler = ToolScheduler(ToolRegistry((tool,)), _ctx(), SteerQueue())
    tool_round = ToolRound(
        [{"call_id": "c1", "type": "function_call", "name": "web_search", "arguments": '{"query": "ello"}'}]
    )
    await scheduler.run(tool_round, lambda _: None)
    (part,) = tool_round.results()
    assert part.outcome == "failed"
    assert returned(part)["code"] == ErrorCode.TOOL_EXECUTION_FAILED.value
    msg = returned(part)["message"]
    assert "GEMINI_API_KEY" in msg and "DEEPSEEK_API_KEY" in msg
    assert "未能获取" in msg and "请检查" in msg

    disabled_scheduler = ToolScheduler(ToolRegistry((tool,)), _ctx(WebSearchConfig(enabled=False)), SteerQueue())
    disabled_round = ToolRound(
        [{"call_id": "c2", "type": "function_call", "name": "web_search", "arguments": '{"query": "ello"}'}]
    )
    await disabled_scheduler.run(disabled_round, lambda _: None)
    (disabled_part,) = disabled_round.results()
    assert disabled_part.outcome == "failed"
    assert "enabled = false" in returned(disabled_part)["message"]
    assert "设为 true" in returned(disabled_part)["message"]


async def test_web_search_scheduler_validation_output_split_and_builtin_registration() -> None:
    builtin = next(t for t in BUILTIN_TOOLS if t.name == "web_search")
    assert isinstance(builtin, WebSearchTool)
    assert builtin.read_only is True and builtin.concurrent_safe is True and builtin.parallel is True
    assert builtin.timeout == 25.0

    class StubProvider:
        name = "google"

        async def search(self, args: WebSearchArgs) -> WebSearchResult:
            return WebSearchResult(
                provider="google",
                queries=["ello framework"],
                summary="Ello is a local-first AI assistant.",
                sources=[
                    SearchSource(
                        title="Ello Repo",
                        url="https://github.com/LunaY77/ello",
                        snippet="Repo snippet",
                    )
                ],
            )

    tool = WebSearchTool(providers={"google": StubProvider()})
    registry = ToolRegistry((tool,))
    scheduler = ToolScheduler(registry, _ctx(), SteerQueue())
    tool_round = ToolRound(
        [
            {"call_id": "bad1", "type": "function_call", "name": "web_search", "arguments": '{"query": "   "}'},
            {
                "call_id": "bad2",
                "type": "function_call",
                "name": "web_search",
                "arguments": '{"query": "ok", "max_sources": 99}',
            },
            {"call_id": "ok1", "type": "function_call", "name": "web_search", "arguments": '{"query": "ello"}'},
        ]
    )
    await scheduler.run(tool_round, lambda _: None)
    bad1, bad2, ok1 = tool_round.results()
    assert bad1.outcome == "retry"
    assert bad2.outcome == "retry"
    assert ok1.outcome == "success"
    assert "Ello is a local-first AI assistant." in ok1.text
    assert "[1] Ello Repo - https://github.com/LunaY77/ello" in ok1.text
    assert "Provider: google | Queries: ello framework" in ok1.text
    assert isinstance(ok1.metadata, dict)
    assert "summary" not in ok1.metadata
    assert ok1.metadata["provider"] == "google"
    assert ok1.metadata["queries"] == ["ello framework"]
    assert isinstance(ok1.metadata["sources"], list) and len(ok1.metadata["sources"]) == 1
    assert tool.display(WebSearchArgs(query="ello"), Path(".")).summary == "ello"
    assert registry.describe_result("web_search", ok1) == "1 sources via google"
