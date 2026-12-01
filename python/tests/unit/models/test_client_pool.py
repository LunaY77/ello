"""ModelClientPool 复用、LRU 淘汰、FileModelResolver 零泄漏与 AgentRuntime.aclose 清理测试。"""

import json
from pathlib import Path

import httpx
import pytest

from ello.core.settings import FileResolver
from ello_agent import AgentRuntime, AgentSpec, create_agent
from ello_agent.errors import ModelConfigError
from ello_agent.messages import Message
from ello_agent.models import FileModelResolver, ModelClientPool
from ello_agent.models.base import responses as unpooled_responses


def _write_models_json(path: Path, *, base_url: str = "https://pool-test.invalid/v1", api_key: str = "k1") -> None:
    payload = {
        "default": "m1",
        "base_url": base_url,
        "api_key": api_key,
        "models": [
            {"id": "m1", "name": "M1", "context": 128000, "output": 4096, "images": True, "efforts": ["low", "medium"]},
            {"id": "m2", "name": "M2", "context": 64000, "output": 2048, "images": False, "efforts": ["high"]},
        ],
    }
    path.write_text(json.dumps(payload), encoding="utf-8")


async def test_model_client_pool_reuses_clients_evicts_lru_and_closes_cleanly() -> None:
    pool = ModelClientPool(max_clients=2)
    c1 = pool.client_for(base_url="https://a.invalid/v1", api_key="k1")
    c1_again = pool.client_for(base_url="https://a.invalid/v1", api_key="k1")
    assert c1 is c1_again
    assert pool.cached_clients == 1
    assert pool.has_http_client

    c2 = pool.client_for(base_url="https://b.invalid/v1", api_key="k2")
    assert c2 is not c1
    assert pool.cached_clients == 2

    # 访问 c1 使其成为最近使用，再插入 c3 应淘汰 c2
    assert pool.client_for(base_url="https://a.invalid/v1", api_key="k1") is c1
    _ = pool.client_for(base_url="https://c.invalid/v1", api_key="k3")
    assert pool.cached_clients == 2
    assert pool.client_for(base_url="https://a.invalid/v1", api_key="k1") is c1

    await pool.aclose()
    await pool.aclose()
    assert pool.is_closed
    assert pool.cached_clients == 0
    assert not pool.has_http_client

    with pytest.raises(RuntimeError, match="closed"):
        pool.client_for(base_url="https://a.invalid/v1", api_key="k1")


async def test_file_model_resolver_shares_pool_without_per_request_client_leak(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    path = tmp_path / "models.json"
    _write_models_json(path)
    created_http_clients = 0
    closed_http_clients = 0
    original_init = httpx.AsyncClient.__init__
    original_aclose = httpx.AsyncClient.aclose

    def counted_init(self: httpx.AsyncClient, *args: object, **kwargs: object) -> None:
        nonlocal created_http_clients
        created_http_clients += 1
        original_init(self, *args, **kwargs)  # type: ignore[arg-type]

    async def counted_aclose(self: httpx.AsyncClient) -> None:
        nonlocal closed_http_clients
        closed_http_clients += 1
        await original_aclose(self)

    async def fake_transport(self: httpx.AsyncHTTPTransport, request: httpx.Request) -> httpx.Response:
        return httpx.Response(200, headers={"content-type": "text/event-stream"}, content=b"data: [DONE]\n\n")

    monkeypatch.setattr(httpx.AsyncClient, "__init__", counted_init)
    monkeypatch.setattr(httpx.AsyncClient, "aclose", counted_aclose)
    monkeypatch.setattr(httpx.AsyncHTTPTransport, "handle_async_request", fake_transport)

    resolver = FileModelResolver(path, auxiliary="m2")
    for ref in ("primary", "auxiliary", "primary"):
        resolved = await resolver.resolve(ref)
        assert resolved.completion != unpooled_responses
        async for _ in resolved.stream([Message.user("hello")]):
            pass

    assert created_http_clients == 1
    assert resolver.pool.cached_clients == 1

    await resolver.aclose()
    assert closed_http_clients == 1
    assert not resolver.pool.has_http_client


async def test_agent_runtime_upgrades_unpooled_file_resolver_and_closes_with_zero_leaks(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    path = tmp_path / "models.json"
    _write_models_json(path)
    created_http_clients = 0
    closed_http_clients = 0
    original_init = httpx.AsyncClient.__init__
    original_aclose = httpx.AsyncClient.aclose

    def counted_init(self: httpx.AsyncClient, *args: object, **kwargs: object) -> None:
        nonlocal created_http_clients
        created_http_clients += 1
        original_init(self, *args, **kwargs)  # type: ignore[arg-type]

    async def counted_aclose(self: httpx.AsyncClient) -> None:
        nonlocal closed_http_clients
        closed_http_clients += 1
        await original_aclose(self)

    sse = (
        b"event: response.completed\n"
        b'data: {"type":"response.completed","response":{"id":"resp_1","model":"m1",'
        b'"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}}\n\n'
    )

    async def fake_transport(self: httpx.AsyncHTTPTransport, request: httpx.Request) -> httpx.Response:
        return httpx.Response(200, headers={"content-type": "text/event-stream"}, content=sse)

    monkeypatch.setattr(httpx.AsyncClient, "__init__", counted_init)
    monkeypatch.setattr(httpx.AsyncClient, "aclose", counted_aclose)
    monkeypatch.setattr(httpx.AsyncHTTPTransport, "handle_async_request", fake_transport)

    # 即使注入未显式持池的 FileResolver，AgentRuntime 也会自动升级至共享 ModelClientPool 并在 aclose 回收
    runtime = AgentRuntime(model_resolver=FileResolver(path, None))
    agent = create_agent(AgentSpec(name="worker", model="primary", tools=()), runtime)
    result1 = await agent.run("first")
    result2 = await agent.run("second")
    assert result1.output == "ok" and result2.output == "ok"
    assert created_http_clients == 1
    assert runtime.client_pool.cached_clients == 1

    await runtime.aclose()
    assert closed_http_clients == 1
    assert runtime.client_pool.is_closed
    assert not runtime.client_pool.has_http_client


async def test_agent_runtime_aclose_still_closes_pool_when_resolver_close_fails() -> None:
    class _BrokenResolver:
        async def resolve(self, ref: str):  # type: ignore[no-untyped-def]
            raise ModelConfigError(ref)

        async def aclose(self) -> None:
            raise OSError("resolver close boom")

    pool = ModelClientPool()
    pool.client_for(base_url="https://x.invalid/v1", api_key="k")
    runtime = AgentRuntime(model_resolver=_BrokenResolver(), client_pool=pool)

    with pytest.raises(OSError, match="resolver close boom"):
        await runtime.aclose()
    assert pool.is_closed and not pool.has_http_client


def test_file_model_resolver_rejects_invalid_and_fast_validation(tmp_path: Path) -> None:
    resolver = FileModelResolver(tmp_path / "missing.json")
    with pytest.raises(ModelConfigError, match="Cannot read model file"):
        resolver.resolve_sync("primary")

    path = tmp_path / "models.json"
    _write_models_json(path)
    resolved = FileModelResolver(path).resolve_sync("primary")
    with pytest.raises(ModelConfigError, match="boolean"):
        resolved.with_params({"fast": "yes"})


async def test_file_model_resolver_preserves_externally_injected_shared_pool_on_aclose(tmp_path: Path) -> None:
    path = tmp_path / "models.json"
    _write_models_json(path)
    shared_pool = ModelClientPool()
    shared_pool.client_for(base_url="https://pool-test.invalid/v1", api_key="k1")

    resolver_a = FileModelResolver(path, pool=shared_pool)
    resolver_b = FileModelResolver(path, pool=shared_pool)
    await resolver_a.aclose()
    assert not shared_pool.is_closed
    assert shared_pool.cached_clients == 1
    assert (await resolver_b.resolve("primary")).name == "m1"

    await shared_pool.aclose()
    assert shared_pool.is_closed
