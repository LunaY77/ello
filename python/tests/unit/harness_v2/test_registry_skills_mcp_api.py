# pyright: strict
"""HarnessRegistry、SkillProbeService、ello-mcp-bridge 与 `/v1/harnesses` & `/v1/skills` ASGI 路由测试。"""

from __future__ import annotations

import os
import stat
import sys
from collections.abc import AsyncGenerator, Mapping, Sequence
from pathlib import Path
from typing import Any

import httpx
from fastapi import FastAPI
from pydantic import JsonValue

from ello.api.errors import register_exception_handlers
from ello.api.v1.harnesses import create_harnesses_router
from ello.api.v1.skills import create_skills_router
from ello.harness.v2 import (
    AgyCircuitBreaker,
    AgyHarness,
    ApprovalDecision,
    ApprovalRequest,
    ClaudeHarness,
    CodexHarness,
    HarnessRegistry,
    JsonlSessionStoreV4,
    McpBridgeContext,
    McpBridgeDispatcher,
    MemoryScope,
    ModelCapabilitySchema,
    NativeHarness,
    SkillProbeService,
    mcp_tool_schemas,
    scoped_mcp_config_file,
)
from ello.realtime import RealtimeHub
from ello_agent.messages import JsonObject
from ello_agent.models import ResolvedModel, StaticResolver
from ello_agent.models.base import StreamEvent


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


async def test_mcp_bridge_memory_scope_v3_hook_redaction_and_temp_config(tmp_path: Path) -> None:
    schemas = {item["name"]: item for item in mcp_tool_schemas()}
    assert "memory_search" in schemas
    assert "memory_read" in schemas
    search_props = schemas["memory_search"]["inputSchema"]["properties"]
    read_props = schemas["memory_read"]["inputSchema"]["properties"]
    assert search_props["scope"]["default"] == "bot"
    assert set(search_props["scope"]["enum"]) == {"bot", "project", "personal"}
    assert read_props["scope"]["default"] == "bot"
    assert set(read_props["scope"]["enum"]) == {"bot", "project", "personal"}

    calls: list[tuple[str, MemoryScope]] = []

    class _FakeMemory:
        async def search(
            self,
            *,
            bot_id: str,
            project_id: str | None,
            query: str,
            limit: int,
            scope: MemoryScope = "bot",
        ) -> Sequence[Mapping[str, JsonValue]]:
            calls.append(("search", scope))
            return [{"topic": "arch", "snippet": f"scope={scope} Bearer sk-proj-1234567890123456789012345"}]

        async def read(
            self,
            *,
            bot_id: str,
            project_id: str | None,
            topic: str,
            scope: MemoryScope = "bot",
        ) -> Mapping[str, JsonValue]:
            calls.append(("read", scope))
            return {"topic": topic, "content": f"notes from {scope}"}

        async def write(
            self,
            *,
            bot_id: str,
            project_id: str | None,
            topic: str,
            content: str,
            expected_revision: str | None = None,
            scope: MemoryScope = "bot",
        ) -> Mapping[str, JsonValue]:
            calls.append(("write", scope))
            return {"topic": topic, "revision": "rev_2"}

    class _ChoiceBridge:
        async def request_approval(self, request: ApprovalRequest) -> ApprovalDecision:
            assert request.kind == "choice"
            return ApprovalDecision(approved=True, choice_value="Option A")

    ctx = McpBridgeContext.create(
        session_id="ses_mcp_1",
        bot_id="bot_1",
        run_id="run_mcp_1",
        harness="claude",
        project_id="proj_1",
    )
    dispatcher = McpBridgeDispatcher(ctx, memory_backend=_FakeMemory(), approval_bridge=_ChoiceBridge())

    # 缺省 None、空串与错误 Token 均必须返回 -32001，严禁匿名放行
    unauth_none = await dispatcher.handle_jsonrpc({"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
    assert unauth_none["error"]["code"] == -32001
    unauth_empty = await dispatcher.handle_jsonrpc({"jsonrpc": "2.0", "id": 1, "method": "tools/list"}, token="")
    assert unauth_empty["error"]["code"] == -32001
    mismatched = f"{ctx.scope_token}-mismatch"
    unauth = await dispatcher.handle_jsonrpc(
        {"jsonrpc": "2.0", "id": 1, "method": "tools/list"},
        token=mismatched,
    )
    assert unauth["error"]["code"] == -32001

    # 默认 scope="bot" 且输出自动脱敏
    resp_default = await dispatcher.handle_jsonrpc(
        {
            "jsonrpc": "2.0",
            "id": 2,
            "method": "tools/call",
            "params": {"name": "memory_search", "arguments": {"query": "architecture"}},
        },
        token=ctx.scope_token,
    )
    assert resp_default["result"]["structuredContent"]["scope"] == "bot"
    assert "sk-proj-1234567890123456789012345" not in resp_default["result"]["content"][0]["text"]
    assert "[REDACTED]" in resp_default["result"]["content"][0]["text"]

    # 显式传入 v3 scope="project" / "personal"
    resp_proj = await dispatcher.handle_jsonrpc(
        {
            "jsonrpc": "2.0",
            "id": 3,
            "method": "tools/call",
            "params": {"name": "memory_read", "arguments": {"topic": "adr-01", "scope": "project"}},
        },
        token=ctx.scope_token,
    )
    assert resp_proj["result"]["structuredContent"]["scope"] == "project"

    resp_personal = await dispatcher.handle_jsonrpc(
        {
            "jsonrpc": "2.0",
            "id": 4,
            "method": "tools/call",
            "params": {"name": "memory_search", "arguments": {"query": "papers", "scope": "personal"}},
        },
        token=ctx.scope_token,
    )
    assert resp_personal["result"]["structuredContent"]["scope"] == "personal"

    # ask_user 经 ApprovalBridge 返回 choice
    resp_ask = await dispatcher.handle_jsonrpc(
        {
            "jsonrpc": "2.0",
            "id": 5,
            "method": "tools/call",
            "params": {"name": "ask_user", "arguments": {"question": "Pick one", "options": ["Option A", "Option B"]}},
        },
        token=ctx.scope_token,
    )
    assert resp_ask["result"]["structuredContent"]["choice"] == "Option A"
    assert calls == [("search", "bot"), ("read", "project"), ("search", "personal")]

    # 验证 0600 临时配置文件创建与退出自动清理
    async with scoped_mcp_config_file(tmp_path / "runtime", ctx, command=("ello", "mcp-bridge")) as cfg_path:
        assert cfg_path.is_file()
        mode = stat.S_IMODE(os.stat(cfg_path).st_mode)
        assert mode == 0o600
    assert not cfg_path.exists()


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

    # 准备四类技能目录（Project / Personal / Bot / Plugin）与一条损坏技能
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
    app.state.harness_registry = registry
    app.state.skill_probe_service = skill_service
    app.include_router(create_harnesses_router(), prefix="/v1")
    app.include_router(create_skills_router(), prefix="/v1")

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
        assert bad_probe.status_code == 400

        # 4. GET /v1/skills 扫描四类目录 + 多行描述 + /skill: 镜像 + project 覆盖 plugin
        skills_resp = await client.get("/v1/skills", params={"project_root": str(project_dir)})
        assert skills_resp.status_code == 200
        skills_body = skills_resp.json()
        by_name = {item["name"]: item for item in skills_body["items"]}
        assert set(by_name.keys()) == {"shared-skill", "code-review", "bot-triage"}
        assert by_name["shared-skill"]["source"] == "project"
        assert "Project override line 1\nProject override line 2" in by_name["shared-skill"]["description"]
        assert by_name["shared-skill"]["slash_command"] == "/skill:shared-skill"
        assert by_name["code-review"]["source"] == "personal"
        assert "\n" in by_name["code-review"]["description"]
        assert by_name["bot-triage"]["source"] == "bot"
        assert len(skills_body["problems"]) == 1

        # 5. 非绝对路径 project_root 返回 400
        bad_skills = await client.get("/v1/skills", params={"project_root": "relative/path"})
        assert bad_skills.status_code == 400

    await registry.aclose()
    await hub.close()
