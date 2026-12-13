# pyright: strict
"""HarnessRegistry、SkillProbeService（含 builtin 层）、零 MCP 注入与 `/v1/harnesses` & `/v1/skills` 测试。"""

from __future__ import annotations

import sys
from collections.abc import AsyncGenerator
from pathlib import Path
from typing import Any

import httpx
from fastapi import FastAPI

from ello.api.deps import require_auth
from ello.api.errors import register_exception_handlers
from ello.api.v1.harnesses import router as harnesses_router
from ello.api.v1.skills import router as skills_router
from ello.services.harness import (
    AgyCircuitBreaker,
    AgyHarness,
    ClaudeHarness,
    CodexHarness,
    ExecutionBoundary,
    HarnessRegistry,
    HarnessRunRequest,
    JsonlSessionStoreV4,
    ModelCapabilitySchema,
    NativeHarness,
    SkillProbeService,
)
from ello.services.realtime import RealtimeHub
from ello_agent import AgentSpec
from ello_agent.messages import JsonObject
from ello_agent.models import ResolvedModel, StaticResolver
from ello_agent.models.base import StreamEvent
from tests.runtime_helpers import mount_test_runtime

_PACKAGE_ROOT = Path(__file__).resolve().parents[4] / "packages/ello/src/ello"


async def _empty_completion(**_kwargs: Any) -> AsyncGenerator[StreamEvent | JsonObject]:
    if False:
        yield {}


def _write_version_script(path: Path, version_out: str) -> Path:
    path.write_text(f"#!{sys.executable}\nprint({version_out!r})\n", encoding="utf-8")
    path.chmod(0o700)
    return path


def _write_skill(root: Path, name: str, description: str, body: str) -> Path:
    skill_dir = root / name
    skill_dir.mkdir(parents=True, exist_ok=True)
    desc_indented = "\n".join(f"  {line}" for line in description.splitlines())
    content = f"---\nname: {name}\ndescription: |\n{desc_indented}\n---\n\n{body}\n"
    skill_file = skill_dir / "SKILL.md"
    skill_file.write_text(content, encoding="utf-8")
    return skill_file


def test_zero_mcp_injection_across_harness_and_browser(tmp_path: Path) -> None:
    """确认 `mcp_bridge.py` 已彻底移除，且全部 Harness 与 Browser 零 MCP 配置注入残留。"""
    harness_dir = _PACKAGE_ROOT / "services" / "harness"
    browser_dir = _PACKAGE_ROOT / "services" / "browser"
    assert not (harness_dir / "mcp_bridge.py").exists()
    assert not hasattr(HarnessRunRequest, "mcp_config_path")

    forbidden_tokens = (
        "ello-mcp-bridge",
        "mcp_bridge",
        "mcp_config_path",
        "--mcp-config",
        "mcp_servers.ello",
        "scoped_mcp_config_file",
    )
    for directory in (harness_dir, browser_dir):
        for py_file in sorted(directory.glob("*.py")):
            source = py_file.read_text(encoding="utf-8")
            for token in forbidden_tokens:
                assert token not in source, f"Residual MCP token {token!r} found in {py_file}"

    sample_run_tok = "tok_" + "nomcp_123456"
    req = HarnessRunRequest(
        run_id="run_nomcp_1",
        session_id="ses_nomcp_1",
        bot_id="bot_1",
        boundary=ExecutionBoundary(cwd=tmp_path),
        agent_spec=AgentSpec(name="worker"),
        bridge_url="http://127.0.0.1:41234",
        run_token=sample_run_tok,
    )
    claude_argv = ClaudeHarness(binary="claude").build_argv(req, executable="claude")
    codex_exec_argv = CodexHarness(binary="codex").build_argv(req, executable="codex")
    codex_app_argv = CodexHarness(binary="codex").build_app_server_argv(req, executable="codex")
    agy_argv = AgyHarness(binary="agy").build_argv(req, executable="agy")

    for argv in (claude_argv, codex_exec_argv, codex_app_argv, agy_argv):
        assert "--mcp-config" not in argv
        assert "--settings" not in argv
        assert not any("mcp_servers" in arg for arg in argv)


async def test_harnesses_and_skills_asgi_endpoints(tmp_path: Path) -> None:
    claude_bin = _write_version_script(tmp_path / "claude", "claude 2.0.1")
    codex_bin = _write_version_script(tmp_path / "codex", "codex 0.24.0")
    agy_bin = _write_version_script(tmp_path / "agy", "agy 1.5.20")

    resolved = ResolvedModel(
        params={"model": "gpt-5.4", "base_url": "https://example.invalid/v1"},
        context_window=200_000,
        completion=_empty_completion,
    )
    native = NativeHarness(
        model_resolver=StaticResolver(resolved),
        session_store=JsonlSessionStoreV4(tmp_path / "sessions"),
        models=(
            ModelCapabilitySchema(
                model_id="gpt-5.4",
                display_name="GPT-5.4",
                context_window=200_000,
                available=True,
                effort_levels=("low", "medium", "high"),
                fast=True,
                ultracode=True,
            ),
        ),
    )
    agy_breaker = AgyCircuitBreaker()
    hub = RealtimeHub()
    registry = HarnessRegistry(
        (
            native,
            ClaudeHarness(binary=str(claude_bin)),
            CodexHarness(binary=str(codex_bin)),
            AgyHarness(binary=str(agy_bin), circuit_breaker=agy_breaker, settings_probe_path=tmp_path / "none.json"),
        ),
        realtime_hub=hub,
    )

    # 准备五类技能目录（Project / Personal / Bot / Plugin + 默认 Builtin）与一条损坏技能
    project_dir = tmp_path / "repo"
    personal_dir = tmp_path / "personal-skills"
    bot_dir = tmp_path / "bot-skills"
    plugin_dir = tmp_path / "plugin-skills"

    _write_skill(
        plugin_dir,
        "shared-skill",
        "Plugin line 1\nPlugin line 2",
        "Plugin body",
    )
    _write_skill(
        project_dir / ".ello" / "skills",
        "shared-skill",
        "Project override line 1\nProject override line 2",
        "Project body overrides plugin",
    )
    _write_skill(
        personal_dir,
        "code-review",
        "Structured code review\nChecks tests and edge cases.",
        "Review checklist",
    )
    _write_skill(
        bot_dir,
        "bot-triage",
        "Triage incoming issues\nPrioritizes P0/P1 defects.",
        "Triage workflow",
    )
    broken = personal_dir / "broken-skill"
    broken.mkdir(parents=True)
    (broken / "SKILL.md").write_text("---\nname: mismatch\ndescription: bad\n---\nbody\n", encoding="utf-8")

    skill_service = SkillProbeService(
        personal_roots=(personal_dir,),
        bot_roots=(bot_dir,),
        plugin_roots=(plugin_dir,),
    )

    app = FastAPI()
    register_exception_handlers(app)
    app.dependency_overrides[require_auth] = lambda: None
    mount_test_runtime(app, harness_registry=registry, skill_probe_service=skill_service)
    app.include_router(harnesses_router, prefix="/v1")
    app.include_router(skills_router, prefix="/v1")

    async with httpx.AsyncClient(
        transport=httpx.ASGITransport(app=app, raise_app_exceptions=False),
        base_url="http://testserver",
    ) as client:
        # 1. GET /v1/harnesses
        resp = await client.get("/v1/harnesses")
        assert resp.status_code == 200
        body = resp.json()
        by_id = {item["harness_id"]: item for item in body["items"]}
        assert list(by_id.keys()) == ["native", "claude", "codex", "agy"]
        assert by_id["claude"]["cli_version"] == "2.0.1"
        assert by_id["codex"]["cli_version"] == "0.24.0"
        assert by_id["agy"]["cli_version"] == "1.5.20"
        assert by_id["agy"]["healthy"] is True
        assert by_id["agy"]["circuit_breaker"]["state"] == "closed"
        assert by_id["native"]["models"][0]["ultracode"] is True
        assert len(by_id["claude"]["provider_commands"]) > 0

        # 2. 熔断 AGY 后调用 POST /v1/harnesses/probe 刷新缓存并反映健康态
        agy_breaker.trip(reason="403 TOS_VIOLATION test")
        probe_resp = await client.post("/v1/harnesses/probe", json={"harness_ids": ["agy"]})
        assert probe_resp.status_code == 200
        agy_probe = probe_resp.json()["items"][0]
        assert agy_probe["harness_id"] == "agy"
        assert agy_probe["healthy"] is False
        assert agy_probe["circuit_breaker"]["state"] == "open"

        # 3. 严格 extra="forbid" 校验
        bad_probe = await client.post("/v1/harnesses/probe", json={"unknown_field": 1})
        assert bad_probe.status_code == 422
        assert bad_probe.json()["error"]["code"] == "VALIDATION_ERROR"

        # 4. GET /v1/skills 扫描五类目录（含内置 builtin 层）+ 多行描述 + /skill: 镜像 + project 覆盖 plugin
        skills_resp = await client.get("/v1/skills", params={"project_root": str(project_dir)})
        assert skills_resp.status_code == 200
        skills_body = skills_resp.json()
        by_name = {item["name"]: item for item in skills_body["items"]}
        assert set(by_name.keys()) == {
            "shared-skill",
            "code-review",
            "bot-triage",
            "ello-memory",
            "ello-inbox",
            "ello-browser",
            "ello-computer",
            "ello-items",
            "ello-swarm",
            "ello-space",
            "ello-chat-visuals",
            "ello-github",
        }
        assert by_name["shared-skill"]["source"] == "project"
        assert "Project override line 1\nProject override line 2" in by_name["shared-skill"]["description"]
        assert by_name["shared-skill"]["slash_command"] == "/skill:shared-skill"
        assert by_name["code-review"]["source"] == "personal"
        assert "\n" in by_name["code-review"]["description"]
        assert by_name["bot-triage"]["source"] == "bot"
        for builtin_name in (
            "ello-memory",
            "ello-inbox",
            "ello-browser",
            "ello-computer",
            "ello-items",
            "ello-swarm",
            "ello-space",
            "ello-chat-visuals",
        ):
            assert by_name[builtin_name]["source"] == "builtin"
            assert by_name[builtin_name]["slash_command"] == f"/skill:{builtin_name}"
        assert len(skills_body["problems"]) == 1

        # 5. 按 source=builtin 按需筛选内置技能
        builtin_resp = await client.get("/v1/skills", params={"source": "builtin"})
        assert builtin_resp.status_code == 200
        builtin_names = {item["name"] for item in builtin_resp.json()["items"]}
        assert builtin_names == {
            "ello-memory",
            "ello-inbox",
            "ello-browser",
            "ello-computer",
            "ello-items",
            "ello-swarm",
            "ello-space",
            "ello-chat-visuals",
            "ello-github",
        }

        # 6. 非绝对路径 project_root 返回 400
        bad_skills = await client.get("/v1/skills", params={"project_root": "relative/path"})
        assert bad_skills.status_code == 400

    await registry.aclose()
    await hub.close()
