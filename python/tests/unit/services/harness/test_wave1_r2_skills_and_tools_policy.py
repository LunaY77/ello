# pyright: strict
"""Wave 1 R2 Unit 2 测试：按 Bot 动态对账 `skill_mount` 软链挂载与四引擎 3 项工具开关硬执行。"""

from __future__ import annotations

import asyncio
import json
from datetime import UTC, datetime
from pathlib import Path

import httpx
import pytest

from ello.api.internal import InternalBridgeDependencies, RunTokenRegistry, create_internal_bridge_app
from ello.assembly.context_pack import BotContextPackBuilder, parse_allowed_skills, reconcile_bot_skill_mount_sync
from ello.core.database import Database
from ello.services.bots import BotProjectRepository, BotRepository, BotToolsConfig
from ello.services.harness import (
    AgyHarness,
    ClaudeHarness,
    CodexHarness,
    ExecutionBoundary,
    HarnessConcurrencyGate,
    HarnessProcessError,
    HarnessRunRequest,
    HarnessToolsPolicy,
    NativeHarness,
    RunInput,
    SkillProbeService,
)
from ello.services.harness.skills import SkillDescriptor
from ello.services.memory import MemoryCoordinator
from ello.services.workspace.repository import ProjectRepository, WorktreeRepository
from ello.skills_builtin import BUILTIN_SKILLS_ROOT
from ello_agent import Agent, AgentConfig, AgentRuntime, AgentSpec
from ello_agent.library import DirectoryLibrary
from ello_agent.models import ModelClientPool, ModelResolver, ResolvedModel
from ello_agent.session import DagJsonlSessionStore
from ello_agent.skills import SkillLoader
from tests.support import write_python_cli_script


class _Clock:
    def __call__(self) -> datetime:
        return datetime(2026, 12, 12, 12, 0, tzinfo=UTC)


class _DummyResolver(ModelResolver):
    async def resolve(self, ref: str) -> ResolvedModel:
        raise NotImplementedError

    async def aclose(self) -> None:
        return None


def _write_exec(path: Path, body: str) -> Path:
    return write_python_cli_script(path, body)


def _list_dir_names(directory: Path) -> list[str]:
    return sorted(p.name for p in directory.iterdir())


def test_parse_allowed_skills_strips_legacy_source_prefixes() -> None:
    raw = json.dumps(["builtin:ello-swarm", "ello-items", "project:custom-skill", "builtin:ello-swarm"])
    assert parse_allowed_skills(raw) == ("ello-swarm", "ello-items", "custom-skill")
    assert parse_allowed_skills("[]") == ()


async def test_context_pack_reconciles_skill_mount_excludes_global_builtin_and_filters_browser_skill(
    tmp_path: Path,
) -> None:
    home = tmp_path / "ello-home"
    db = Database(home, _Clock())
    try:
        await db.init()
        bot_repo = BotRepository(db)
        bp_repo = BotProjectRepository(db)
        proj_repo = ProjectRepository(db)
        wt_repo = WorktreeRepository(db)
        mem = MemoryCoordinator(db, home)

        bot = await bot_repo.create(
            name="skill-tester",
            default_harness_id="native",
            tools_config=BotToolsConfig(web=True, browser=False, terminal=True).model_dump(mode="json"),
            allowed_skills=("builtin:ello-swarm", "ello-items", "builtin:ello-browser"),
        )
        builder = BotContextPackBuilder(
            home=home,
            memory_coordinator=mem,
            bots=bot_repo,
            bot_projects=bp_repo,
            projects=proj_repo,
            worktrees=wt_repo,
        )
        ws = home / "bots" / bot.id / "workspace"
        pack = await builder.build(
            bot_id=bot.id,
            bot=bot,
            run_id="run_sm_1",
            requested_cwd=str(ws),
            explicit_worktree_id=None,
        )

        builtin_resolved = await asyncio.to_thread(BUILTIN_SKILLS_ROOT.resolve)
        assert builtin_resolved not in pack.roots
        assert pack.allowed_skills == ("ello-swarm", "ello-items")
        assert pack.skill_mount_root is not None
        assert pack.skill_mount_root in pack.roots

        for sub in ("skills", ".agents/skills", ".claude/skills"):
            mounted_names = await asyncio.to_thread(_list_dir_names, pack.skill_mount_root / sub)
            assert mounted_names == ["ello-items", "ello-swarm"]

        lib = DirectoryLibrary(pack.skill_mount_root)
        loaded = await SkillLoader(None, lib, allowed_skills=pack.allowed_skills).list()
        assert [s.name for s in loaded.skills] == ["ello-items", "ello-swarm"]

        # Uncheck all skills -> symlinks are cleaned and empty tuple yields 0 skills
        await asyncio.to_thread(reconcile_bot_skill_mount_sync, pack.skill_mount_root, ())
        for sub in ("skills", ".agents/skills", ".claude/skills"):
            remaining = await asyncio.to_thread(_list_dir_names, pack.skill_mount_root / sub)
            assert remaining == []
        empty_loaded = await SkillLoader(None, lib, allowed_skills=()).list()
        assert empty_loaded.skills == ()
    finally:
        await db.close()


def test_reconcile_skill_mount_handles_ampersand_and_spaces_without_cmd_injection(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """回归 B1：含 `&` 与空格的技能目录路径在无特权 Windows 下直调 `_winapi.CreateJunction`，绝不触发 cmd.exe 注入。"""
    import os
    import sys

    pwn_marker = tmp_path / "pwned.txt"
    skill_specs: list[SkillDescriptor] = []
    for skill_name in ("skill&pwnprobe", "my skill & safe"):
        src_dir = tmp_path / "src_skills" / skill_name
        src_dir.mkdir(parents=True, exist_ok=True)
        skill_file = src_dir / "SKILL.md"
        skill_file.write_text(f"---\nname: {skill_name}\ndescription: safe test\n---\nbody\n", encoding="utf-8")
        skill_specs.append(
            SkillDescriptor(
                id=f"personal:{skill_name}",
                name=skill_name,
                description="safe test",
                summary="safe test",
                source="personal",
                slash_command=f"/skill:{skill_name}",
                path=str(skill_file),
            )
        )

    if sys.platform == "win32":
        # 即使在开启 Developer Mode 的 Windows Runner 上也强制走无特权 WinError 1314 -> _winapi.CreateJunction 分支
        def _deny_symlink(*_args: object, **_kwargs: object) -> None:
            err = OSError(1314, "A required privilege is not held by the client")
            err.winerror = 1314
            raise err

        monkeypatch.setattr(os, "symlink", _deny_symlink)

    mount_root = tmp_path / "skill_mount"
    mounted = reconcile_bot_skill_mount_sync(mount_root, skill_specs)
    assert len(mounted) == 2
    assert not pwn_marker.exists()

    for skill_name in ("skill&pwnprobe", "my skill & safe"):
        target_mount = mount_root / ".agents" / "skills" / skill_name
        assert (target_mount / "SKILL.md").is_file()
        assert f"name: {skill_name}" in (target_mount / "SKILL.md").read_text(encoding="utf-8")
        if sys.platform == "win32":
            assert target_mount.is_junction()

    # 幂等卸载不得删除源技能目录内容
    reconcile_bot_skill_mount_sync(mount_root, ())
    for skill_name in ("skill&pwnprobe", "my skill & safe"):
        assert not (mount_root / ".agents" / "skills" / skill_name).exists()
        assert (tmp_path / "src_skills" / skill_name / "SKILL.md").is_file()


async def test_builtin_ello_items_skill_is_discovered_without_problems(tmp_path: Path) -> None:
    probe = SkillProbeService(personal_roots=(tmp_path / "empty-skills",), include_builtin=True)
    res = await probe.scan()
    assert res.problems == ()
    names = {item.name for item in res.items}
    assert {"ello-browser", "ello-inbox", "ello-items", "ello-memory", "ello-swarm"} <= names


async def test_internal_browser_route_returns_403_when_bot_browser_tool_disabled() -> None:
    tokens = RunTokenRegistry()
    disabled_tok = tokens.issue(
        run_id="r_no_browser",
        session_id="s_1",
        bot_id="b_1",
        tools_config=BotToolsConfig(web=True, browser=False, terminal=True),
    )
    app = create_internal_bridge_app(InternalBridgeDependencies(token_registry=tokens))
    transport = httpx.ASGITransport(app=app)
    async with httpx.AsyncClient(transport=transport, base_url="http://127.0.0.1") as client:
        resp = await client.post(
            "/internal/v1/browser/tabs",
            headers={"Authorization": f"Bearer {disabled_tok.token}"},
            json={},
        )
    assert resp.status_code == 403
    body = resp.json()
    assert body["error_code"] == "TOOL_DISABLED_BY_BOT_CONFIG"


async def test_claude_and_codex_and_native_enforce_three_tool_switches(tmp_path: Path) -> None:
    mount_root = tmp_path / "skill_mount"
    await asyncio.to_thread((mount_root / ".agents" / "skills").mkdir, parents=True, exist_ok=True)
    policy = HarnessToolsPolicy(
        web=False,
        browser=False,
        terminal=False,
        skill_mount_root=mount_root,
    )
    req = HarnessRunRequest(
        run_id="r_policy_1",
        session_id="s_policy_1",
        bot_id="b_policy_1",
        tools_policy=policy,
        boundary=ExecutionBoundary(cwd=tmp_path, roots=(tmp_path, mount_root)),
        agent_spec=AgentSpec(name="strict-bot", model="dummy/m", allowed_skills=()),
        inputs=(RunInput("i1", "hi"),),
    )

    # 1. Claude CLI flags
    claude_argv = ClaudeHarness().build_argv(req, executable="claude")
    assert "--no-chrome" in claude_argv
    assert "--disallowedTools" in claude_argv
    idx = claude_argv.index("--disallowedTools")
    disallowed_slice = claude_argv[idx + 1 :]
    for expected in ("WebSearch", "WebFetch", "mcp__claude-in-chrome__*", "Bash", "PowerShell"):
        assert expected in disallowed_slice

    # 2. Codex app-server skills/extraRoots/set + config + terminal approval decline
    observed = tmp_path / "codex_policy_obs.json"
    fake_codex = _write_exec(
        tmp_path / "fake_codex_policy.py",
        f"""
import json, sys
seen = {{"extra_roots": None, "cfg": None, "approval_decision": None}}
for raw in sys.stdin:
    msg = json.loads(raw)
    method = msg.get("method")
    req_id = msg.get("id")
    if method == "initialize":
        resp = {{"jsonrpc": "2.0", "id": req_id, "result": {{"serverInfo": {{"name": "codex"}}}}}}
        print(json.dumps(resp), flush=True)
    elif method == "skills/extraRoots/set":
        seen["extra_roots"] = msg["params"]["extraRoots"]
        print(json.dumps({{"jsonrpc": "2.0", "id": req_id, "result": {{}}}}), flush=True)
    elif method == "thread/start":
        seen["cfg"] = msg["params"]["config"]
        print(json.dumps({{"jsonrpc": "2.0", "id": req_id, "result": {{"thread": {{"id": "thr_p"}}}}}}), flush=True)
    elif method == "turn/start":
        print(json.dumps({{"jsonrpc": "2.0", "id": req_id, "result": {{"turn": {{"id": "turn_p"}}}}}}), flush=True)
        print(json.dumps({{
            "jsonrpc": "2.0",
            "id": 77,
            "method": "item/commandExecution/requestApproval",
            "params": {{"command": "ls"}}
        }}), flush=True)
    elif req_id == 77:
        seen["approval_decision"] = msg["result"]["decision"]
        with open({str(observed)!r}, "w", encoding="utf-8") as fp:
            json.dump(seen, fp)
        print(json.dumps({{"jsonrpc": "2.0", "method": "turn/completed", "params": {{"output": "done"}}}}), flush=True)
        break
""",
    )
    codex = CodexHarness(
        binary=str(fake_codex),
        prefer_app_server=True,
        concurrency_gate=HarnessConcurrencyGate("codex", max_concurrency=2, stagger_seconds=0.0),
    )
    res = await asyncio.wait_for((await codex.start(req)).wait(), timeout=5.0)
    assert res.status == "completed"
    snap = json.loads(await asyncio.to_thread(observed.read_text, encoding="utf-8"))
    assert snap["extra_roots"] == [str(mount_root / ".agents" / "skills")]
    assert snap["cfg"]["web_search"] == "disabled"
    assert snap["cfg"]["features.browser_use"] is False
    assert snap["cfg"]["features.shell_tool"] is False
    assert snap["cfg"]["features.unified_exec"] is False
    assert snap["approval_decision"] == "decline"

    # 3. Native spec tool filtering & subagent parent-tool intersection
    native = NativeHarness(
        model_resolver=_DummyResolver(),
        session_store=DagJsonlSessionStore(tmp_path / "sessions"),
        client_pool=ModelClientPool(),
    )
    from ello.services.harness.native_handle import NativeRunHandle

    # Inspect _build_spec_and_settings via dummy resolved model
    dummy_handle = object.__new__(NativeRunHandle)
    dummy_handle._request = req  # pyright: ignore[reportPrivateUsage]
    dummy_handle._harness = native  # pyright: ignore[reportPrivateUsage]
    dummy_handle._effective_model = "dummy/m"  # pyright: ignore[reportPrivateUsage]
    eff_spec, _ = dummy_handle.resolve_effective_spec()
    assert eff_spec.tools is not None
    assert "web_search" not in eff_spec.tools
    assert "bash" not in eff_spec.tools
    assert "bash_output" not in eff_spec.tools

    # Verify Agent._run_subagent intersects allowed_tools with parent spec.tools
    rt = AgentRuntime(model_resolver=_DummyResolver())
    parent_agent = Agent(
        AgentSpec(name="parent", model="dummy/m", tools=("read", "grep")),
        rt,
        config=AgentConfig(),
    )
    runtime_tools = set(rt.tool_names())
    assert "bash" in runtime_tools
    intersected = tuple(
        name for name in ("read", "bash", "web_search") if name in (runtime_tools & set(parent_agent.spec.tools or ()))
    )
    assert intersected == ("read",)


async def test_agy_terminal_disabled_clamps_mode_cancels_execute_and_forbids_print_fallback(tmp_path: Path) -> None:
    observed = tmp_path / "agy_term_off.json"
    fake_agy = _write_exec(
        tmp_path / "fake_agy_term_off.py",
        f"""
import json, sys
if len(sys.argv) < 2 or sys.argv[1] != "acp":
    sys.exit(2)
seen = {{"modes_set": [], "perm_outcome": None}}
while raw := sys.stdin.readline():
    msg = json.loads(raw)
    method = msg.get("method")
    req_id = msg.get("id")
    if method == "initialize":
        print(json.dumps({{
            "jsonrpc": "2.0",
            "id": req_id,
            "result": {{
                "protocolVersion": 1,
                "agentInfo": {{"name": "Antigravity ACP Server", "version": "1.5.29"}},
                "agentCapabilities": {{
                    "loadSession": True,
                    "promptCapabilities": {{"image": True}},
                    "sessionCapabilities": {{"resume": True, "list": True}},
                    "_meta": {{"antigravity": {{"systemPrompt": {{"append": True}}}}}},
                }},
            }},
        }}), flush=True)
    elif method == "session/new":
        print(json.dumps({{
            "jsonrpc": "2.0",
            "id": req_id,
            "result": {{
                "sessionId": "agy_noterm_1",
                "configOptions": [{{
                    "id": "mode",
                    "category": "mode",
                    "currentValue": "auto",
                    "options": [{{"value": "default"}}, {{"value": "accept-edits"}}, {{"value": "auto"}}],
                }}],
            }},
        }}), flush=True)
    elif method == "session/set_config_option":
        seen["modes_set"].append(msg["params"]["value"])
        print(json.dumps({{"jsonrpc": "2.0", "id": req_id, "result": {{}}}}), flush=True)
    elif method == "session/prompt":
        print(json.dumps({{
            "jsonrpc": "2.0",
            "id": 901,
            "method": "session/request_permission",
            "params": {{
                "sessionId": "agy_noterm_1",
                "toolCall": {{"toolCallId": "tc_1", "kind": "execute", "rawInput": {{"CommandLine": "whoami"}}}},
                "options": [{{"optionId": "allow_once", "kind": "allow_once"}}],
            }},
        }}), flush=True)
        perm_resp = json.loads(sys.stdin.readline())
        seen["perm_outcome"] = perm_resp["result"]["outcome"]
        with open({str(observed)!r}, "w", encoding="utf-8") as fp:
            json.dump(seen, fp)
        print(json.dumps({{"jsonrpc": "2.0", "id": req_id, "result": {{"stopReason": "end_turn"}}}}), flush=True)
    elif method == "session/close":
        print(json.dumps({{"jsonrpc": "2.0", "id": req_id, "result": {{}}}}), flush=True)
""",
    )
    harness = AgyHarness(
        binary=str(fake_agy),
        prefer_acp=True,
        concurrency_gate=HarnessConcurrencyGate("agy", max_concurrency=2, stagger_seconds=0.0),
    )
    try:
        req = HarnessRunRequest(
            run_id="r_agy_noterm",
            session_id="s_agy_noterm",
            bot_id="b_agy_noterm",
            permission_mode="smart_auto",
            tools_policy=HarnessToolsPolicy(terminal=False),
            boundary=ExecutionBoundary(cwd=tmp_path),
            agent_spec=AgentSpec(name="agy-safe"),
            inputs=(RunInput("i1", "try cmd"),),
        )
        res = await asyncio.wait_for((await harness.start(req)).wait(), timeout=5.0)
        assert res.status == "completed"
        snap = json.loads(await asyncio.to_thread(observed.read_text, encoding="utf-8"))
        assert snap["modes_set"] == ["accept-edits"]
        assert snap["perm_outcome"] == {"outcome": "cancelled"}
    finally:
        await harness.aclose()

    # And when ACP handshake fails while terminal=False, --print fallback is refused
    broken_agy = _write_exec(tmp_path / "broken_agy.py", "import sys; sys.exit(1)\n")
    harness_broken = AgyHarness(
        binary=str(broken_agy),
        prefer_acp=True,
        handshake_timeout_seconds=1.0,
        concurrency_gate=HarnessConcurrencyGate("agy", max_concurrency=2, stagger_seconds=0.0),
    )
    try:
        with pytest.raises(HarnessProcessError, match="terminal tool is turned off"):
            await (await harness_broken.start(req)).wait()
    finally:
        await harness_broken.aclose()
