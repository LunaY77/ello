"""联网搜索 live 验收：真实调用搜索 API（DeepSeek / Gemini）并验证 $ELLO_HOME/.env 装配加载。"""

from __future__ import annotations

import os
from pathlib import Path

import pytest

from ello.assembly import Paths, build
from ello_agent.tasks import TaskRegistry
from ello_agent.tools import FileReadState, ToolContext
from ello_agent.tools.builtin import (
    DeepSeekSearchProvider,
    GoogleGroundingProvider,
    WebSearchArgs,
    WebSearchConfig,
    WebSearchTool,
)
from tests.live.support import WriteConfig

pytestmark = [
    pytest.mark.live,
    pytest.mark.skipif(os.environ.get("ELLO_LIVE_TESTS") != "1", reason="set ELLO_LIVE_TESTS=1 to run live search"),
]


def _has_any_search_key() -> bool:
    return bool(os.environ.get("DEEPSEEK_API_KEY") or os.environ.get("GEMINI_API_KEY"))


@pytest.mark.skipif(not _has_any_search_key(), reason="GEMINI_API_KEY or DEEPSEEK_API_KEY is required for live search")
async def test_live_web_search_tool_via_assembly_and_home_dotenv(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch, write_config: WriteConfig
) -> None:
    home = tmp_path / "home"
    write_config(home, "")
    deepseek_key = os.environ.get("DEEPSEEK_API_KEY", "").strip()
    gemini_key = os.environ.get("GEMINI_API_KEY", "").strip()

    # 验证通过 $ELLO_HOME/.env 写入的密钥可被 build() -> Settings.load() 加载并由 WebSearchTool 读取。
    dotenv_lines: list[str] = []
    if deepseek_key:
        dotenv_lines.append(f"DEEPSEEK_API_KEY={deepseek_key}")
        monkeypatch.delenv("DEEPSEEK_API_KEY", raising=False)
    if gemini_key:
        dotenv_lines.append(f"GEMINI_API_KEY={gemini_key}")
        monkeypatch.delenv("GEMINI_API_KEY", raising=False)
    (home / ".env").write_text("\n".join(dotenv_lines) + "\n", encoding="utf-8")

    assembly = build(Paths(home))
    try:
        runtime = await assembly.runtime_for(assembly.deps.environment(tmp_path))
        ctx = ToolContext(
            "live-agent",
            TaskRegistry(),
            FileReadState(),
            session_id="live-session",
            web_search=runtime.web_search,
        )
        tool = WebSearchTool()
        result = await tool.call(WebSearchArgs(query="Python 3.13 release date", max_sources=5), ctx)
        assert result.provider in {"google", "deepseek"}
        assert result.summary.strip()
        assert len(result.sources) >= 1
    finally:
        await assembly.close()


@pytest.mark.skipif(not os.environ.get("DEEPSEEK_API_KEY"), reason="DEEPSEEK_API_KEY is required")
async def test_live_deepseek_fallback_when_gemini_key_missing(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.delenv("GEMINI_API_KEY", raising=False)
    ctx = ToolContext("live-agent", TaskRegistry(), FileReadState(), web_search=WebSearchConfig())
    result = await WebSearchTool().call(WebSearchArgs(query="Model Context Protocol specification", max_sources=4), ctx)
    assert result.provider == "deepseek"
    assert result.summary.strip()
    assert len(result.sources) >= 1


@pytest.mark.skipif(not os.environ.get("DEEPSEEK_API_KEY"), reason="DEEPSEEK_API_KEY is required")
async def test_live_deepseek_provider_direct() -> None:
    result = await DeepSeekSearchProvider().search(WebSearchArgs(query="httpx python async client", max_sources=3))
    assert result.provider == "deepseek"
    assert result.summary.strip()
    assert len(result.sources) >= 1


@pytest.mark.skipif(not os.environ.get("GEMINI_API_KEY"), reason="GEMINI_API_KEY is required")
async def test_live_google_grounding_provider_direct() -> None:
    result = await GoogleGroundingProvider().search(WebSearchArgs(query="Python 3.13 release date", max_sources=3))
    assert result.provider == "google"
    assert result.summary.strip()
    assert len(result.sources) >= 1
