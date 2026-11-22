"""在传输边界检查模型档案与进程环境隔离。"""

import httpx
import pytest

from ello_agent.messages import Message
from ello_agent.models import CatalogResolver, ModelProfile


@pytest.mark.parametrize("use_profile_key", [False, True])
async def test_only_profile_sets_gateway_and_headers(monkeypatch: pytest.MonkeyPatch, use_profile_key: bool) -> None:
    marker = "outside-profile"
    for name in ("API_KEY", "ADMIN_KEY", "ORG_ID", "PROJECT_ID"):
        monkeypatch.setenv(f"OPENAI_{name}", marker)
    monkeypatch.setenv("OPENAI_BASE_URL", f"https://{marker}.invalid/v1")
    monkeypatch.setenv("OPENAI_CUSTOM_HEADERS", f"X-Other: {marker}\nx-Profile: {marker}")
    monkeypatch.setenv("PROFILE_TEST_KEY", "chosen")
    requests: list[httpx.Request] = []

    async def capture(self: httpx.AsyncHTTPTransport, request: httpx.Request) -> httpx.Response:
        requests.append(request)
        return httpx.Response(200, headers={"content-type": "text/event-stream"}, content=b"data: [DONE]\n\n")

    monkeypatch.setattr(httpx.AsyncHTTPTransport, "handle_async_request", capture)
    profile = ModelProfile(
        api_model="m",
        base_url="https://selected.invalid/v1",
        http_headers={"X-Profile": "yes"},
        api_key_env="PROFILE_TEST_KEY" if use_profile_key else None,
    )
    model = CatalogResolver({"p": profile}, {"primary": "p"}).resolve("primary")
    async for _ in model.stream([Message.user("test")]):
        pass
    [req] = requests
    assert str(req.url) == "https://selected.invalid/v1/responses"
    assert not any(marker in value for value in req.headers.values())
    assert not {"openai-organization", "openai-project", "x-other"}.intersection(req.headers)
    assert req.headers["X-Profile"] == "yes"
    assert req.headers.get("authorization") == ("Bearer chosen" if use_profile_key else None)
