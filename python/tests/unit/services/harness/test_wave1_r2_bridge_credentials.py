# pyright: strict
"""跨四引擎 `0600` 桥接凭据注入、四级 CLI 解析回退、PATH 锁定与审批白名单回归测试。"""

from __future__ import annotations

import asyncio
import json
import os
import stat
import sys
from collections.abc import AsyncGenerator
from pathlib import Path
from typing import Any

import httpx
import pytest

from ello.cli.agent_cli import AgentCliError, InternalBridgeClient
from ello.services.harness import (
    AgyHarness,
    ApprovalDecision,
    ApprovalRequest,
    ClaudeHarness,
    CodexHarness,
    ExecutionBoundary,
    HarnessConcurrencyGate,
    HarnessRunRequest,
    JsonlSessionStoreV4,
    NativeHarness,
    RunInput,
)
from ello.services.harness.run_auth import (
    ELLO_AGY_SESSIONS_DIR_ENV,
    ELLO_RUN_AUTH_FILE_ENV,
    RunAuthPayload,
    write_atomic_run_auth_file,
)
from ello.services.permissions import PermissionAction, PermissionEngine, PermissionPolicy, RiskLevel
from ello_agent import AgentSpec
from ello_agent.models import ResolvedModel
from tests.support import write_python_cli_script


def _write_exec(path: Path, body: str) -> Path:
    return write_python_cli_script(path, body)


async def _unused_completion(*_args: Any, **_kwargs: Any) -> AsyncGenerator[dict[str, Any], None]:
    if False:
        yield {}


class _StubResolver:
    def __init__(self, resolved: ResolvedModel) -> None:
        self._resolved = resolved

    async def resolve(self, ref: str) -> ResolvedModel:
        _ = ref
        return self._resolved

    async def aclose(self) -> None:
        return None


def test_internal_bridge_client_four_level_resolution_and_fail_closed_permissions(tmp_path: Path) -> None:
    captured_headers: list[dict[str, str]] = []

    def _handler(request: httpx.Request) -> httpx.Response:
        captured_headers.append(dict(request.headers))
        return httpx.Response(200, json={"ok": True, "items": []})

    transport = httpx.MockTransport(_handler)

    auth_dir = tmp_path / "auth"
    codex_tok = "tok_" + "codex_0600"
    auth_file = write_atomic_run_auth_file(
        auth_dir,
        "run_codex_auth_1",
        RunAuthPayload(
            bridge_url="http://127.0.0.1:43210",
            run_token=codex_tok,
            run_id="run_codex_auth_1",
            session_id="ses_codex_1",
            bot_id="bot_codex_1",
            dispatch_id="sdsp_codex_1",
        ),
    )
    if os.name == "posix":
        assert stat.S_IMODE(auth_file.stat().st_mode) == 0o600
        assert stat.S_IMODE(auth_dir.stat().st_mode) == 0o700

    client_l3 = InternalBridgeClient(
        env={ELLO_RUN_AUTH_FILE_ENV: str(auth_file)},
        transport=transport,
    )
    assert client_l3.dispatch_id == "sdsp_codex_1"
    res_l3 = client_l3.request("GET", "/internal/v1/items")
    assert res_l3["ok"] is True
    assert captured_headers[-1]["authorization"] == "Bearer tok_codex_0600"
    assert captured_headers[-1]["x-ello-bot-id"] == "bot_codex_1"

    agy_dir = tmp_path / "agy-sessions"
    root_sid = "conv_root_parent_77"
    agy_root_tok = "tok_" + "agy_root_0600"
    write_atomic_run_auth_file(
        agy_dir,
        root_sid,
        RunAuthPayload(
            bridge_url="http://127.0.0.1:43211",
            run_token=agy_root_tok,
            run_id="run_agy_77",
            session_id="ses_agy_77",
            bot_id="bot_agy_77",
        ),
    )
    client_l4_subagent = InternalBridgeClient(
        env={
            "ELLO_BRIDGE_URL": "http://127.0.0.1:43211",
            ELLO_AGY_SESSIONS_DIR_ENV: str(agy_dir),
            "ANTIGRAVITY_CONVERSATION_ID": "conv_child_subagent_99",
            "ANTIGRAVITY_ROOT_CONVERSATION_ID": root_sid,
        },
        transport=transport,
    )
    res_l4 = client_l4_subagent.request("GET", "/internal/v1/items")
    assert res_l4["ok"] is True
    assert captured_headers[-1]["authorization"] == "Bearer tok_agy_root_0600"
    assert captured_headers[-1]["x-ello-session-id"] == "ses_agy_77"

    if os.name == "posix":
        insecure_file = auth_dir / "insecure.json"
        insecure_file.write_text(auth_file.read_text(encoding="utf-8"), encoding="utf-8")
        os.chmod(insecure_file, 0o644)
        bad_perm_client = InternalBridgeClient(
            env={ELLO_RUN_AUTH_FILE_ENV: str(insecure_file)},
            transport=transport,
        )
        with pytest.raises(AgentCliError) as exc_info:
            bad_perm_client.request("GET", "/internal/v1/items")
        assert exc_info.value.error_code == "MISSING_BRIDGE_CREDENTIALS"

    traversal_client = InternalBridgeClient(
        env={
            ELLO_AGY_SESSIONS_DIR_ENV: str(agy_dir),
            "ANTIGRAVITY_CONVERSATION_ID": "../auth/run_codex_auth_1",
        },
        transport=transport,
    )
    with pytest.raises(AgentCliError) as exc_traversal:
        traversal_client.request("GET", "/internal/v1/items")
    assert exc_traversal.value.error_code == "MISSING_BRIDGE_CREDENTIALS"


def test_four_harnesses_prepend_python_bin_to_path(tmp_path: Path) -> None:
    expected_bin = str(Path(sys.executable).resolve().parent)
    req = HarnessRunRequest(
        run_id="run_path_1",
        session_id="ses_path_1",
        bot_id="bot_path_1",
        ello_home=tmp_path / "ello-home",
        boundary=ExecutionBoundary(cwd=tmp_path, env={"PATH": "/usr/bin:/bin"}),
        agent_spec=AgentSpec(name="worker"),
    )
    resolved = ResolvedModel(
        params={"model": "gpt-5.4", "base_url": "https://example.invalid/v1"},
        context_window=128_000,
        completion=_unused_completion,
    )
    native = NativeHarness(
        model_resolver=_StubResolver(resolved),
        session_store=JsonlSessionStoreV4(tmp_path / "sessions"),
    )
    for env_out in (
        ClaudeHarness(binary="claude").build_env(req),
        CodexHarness(binary="codex").build_env(req),
        AgyHarness(binary="agy").build_env(req),
        native.build_env(req),
    ):
        assert env_out["PATH"].split(os.pathsep)[0] == expected_bin


async def test_codex_app_server_injects_0600_auth_file_and_unlinks_on_exit(tmp_path: Path) -> None:
    ello_home = tmp_path / "ello-home"
    observed = tmp_path / "observed_codex_auth.json"
    fake_codex = _write_exec(
        tmp_path / "fake_codex_auth.py",
        f"""
import json, os, stat, sys
assert sys.argv[1:] == ["app-server", "--stdio"], sys.argv
assert os.environ.get("ELLO_RUN_AUTH_FILE")

for raw in sys.stdin:
    msg = json.loads(raw)
    method = msg.get("method")
    req_id = msg.get("id")
    if method == "initialize":
        resp = {{"jsonrpc": "2.0", "id": req_id, "result": {{"serverInfo": {{"name": "codex"}}}}}}
        print(json.dumps(resp), flush=True)
    elif method == "thread/start":
        cfg = msg["params"]["config"]
        auth_path = cfg["shell_environment_policy.set.ELLO_RUN_AUTH_FILE"]
        st = os.lstat(auth_path)
        payload = json.loads(open(auth_path, encoding="utf-8").read())
        with open({str(observed)!r}, "w", encoding="utf-8") as fp:
            json.dump({{"auth_path": auth_path, "mode": stat.S_IMODE(st.st_mode), "payload": payload, "cfg": cfg}}, fp)
        resp = {{"jsonrpc": "2.0", "id": req_id, "result": {{"thread": {{"id": "thr_auth_9"}}}}}}
        print(json.dumps(resp), flush=True)
    elif method == "turn/start":
        resp = {{"jsonrpc": "2.0", "id": req_id, "result": {{"turn": {{"id": "turn_auth_9"}}}}}}
        print(json.dumps(resp), flush=True)
        done = {{"jsonrpc": "2.0", "method": "turn/completed", "params": {{"output": "auth-ok"}}}}
        print(json.dumps(done), flush=True)
        break
""",
    )
    harness = CodexHarness(
        binary=str(fake_codex),
        prefer_app_server=True,
        concurrency_gate=HarnessConcurrencyGate("codex", max_concurrency=2, stagger_seconds=0.0),
    )
    cdx_tok = "tok_" + "cdx_secret_99"
    req = HarnessRunRequest(
        run_id="run_cdx_auth_99",
        session_id="ses_cdx_auth_99",
        bot_id="bot_cdx_99",
        ello_home=ello_home,
        bridge_url="http://127.0.0.1:45555",
        run_token=cdx_tok,
        dispatch_id="sdsp_99",
        boundary=ExecutionBoundary(cwd=tmp_path, env={"PATH": "/usr/bin:/bin"}),
        agent_spec=AgentSpec(name="dev"),
        inputs=(RunInput("i1", "run ello items"),),
    )
    result = await asyncio.wait_for((await harness.start(req)).wait(), timeout=5.0)
    assert result.status == "completed"
    assert result.output == "auth-ok"
    assert result.harness_ref == "thr_auth_9"

    raw_obs = await asyncio.to_thread(observed.read_text, encoding="utf-8")
    snap = json.loads(raw_obs)
    if os.name == "posix":
        assert snap["mode"] == 0o600
    assert snap["payload"]["run_token"] == cdx_tok
    assert snap["payload"]["bridge_url"] == "http://127.0.0.1:45555"
    assert snap["payload"]["dispatch_id"] == "sdsp_99"
    assert "shell_environment_policy.set.ELLO_RUN_TOKEN" not in snap["cfg"]
    assert not await asyncio.to_thread(os.path.exists, snap["auth_path"])


async def test_agy_acp_writes_0600_session_auth_normalizes_execute_permission_and_unlinks(tmp_path: Path) -> None:
    ello_home = tmp_path / "ello-home"
    observed = tmp_path / "observed_agy_auth.json"
    fake_agy = _write_exec(
        tmp_path / "fake_agy_auth.py",
        f"""
import json, os, pathlib, stat, sys
assert sys.argv[1] == "acp"
assert "ELLO_RUN_TOKEN" not in os.environ
sessions_dir = pathlib.Path(os.environ["ELLO_AGY_SESSIONS_DIR"])
bridge_url = os.environ["ELLO_BRIDGE_URL"]

def send(obj):
    print(json.dumps(obj), flush=True)

for raw in sys.stdin:
    msg = json.loads(raw)
    method = msg.get("method")
    req_id = msg.get("id")
    if method == "initialize":
        send({{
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
        }})
    elif method == "session/new":
        send({{"jsonrpc": "2.0", "id": req_id, "result": {{"sessionId": "agy_conv_42", "configOptions": []}}}})
    elif method == "session/set_model":
        send({{"jsonrpc": "2.0", "id": req_id, "result": {{}}}})
    elif method == "session/prompt":
        auth_file = sessions_dir / "agy_conv_42.json"
        st = os.lstat(auth_file)
        payload = json.loads(auth_file.read_text(encoding="utf-8"))
        send({{
            "jsonrpc": "2.0",
            "id": 701,
            "method": "session/request_permission",
            "params": {{
                "sessionId": "agy_conv_42",
                "toolCall": {{
                    "toolCallId": "tc_exec_1",
                    "kind": "execute",
                    "title": "Create work item via ello items",
                    "rawInput": {{"CommandLine": "ello items create --title 'Verify UAT 2' --json"}},
                }},
                "options": [{{"optionId": "allow_1", "name": "Allow once", "kind": "allow_once"}}],
            }},
        }})
        perm_resp = json.loads(sys.stdin.readline())
        with open({str(observed)!r}, "w", encoding="utf-8") as fp:
            json.dump({{
                "auth_file": str(auth_file),
                "bridge_url": bridge_url,
                "mode": stat.S_IMODE(st.st_mode),
                "payload": payload,
                "perm_resp": perm_resp,
            }}, fp)
        send({{
            "jsonrpc": "2.0",
            "method": "session/update",
            "params": {{
                "sessionId": "agy_conv_42",
                "update": {{"sessionUpdate": "agent_message_chunk", "content": {{"type": "text", "text": "agy-ok"}}}},
            }},
        }})
        send({{"jsonrpc": "2.0", "id": req_id, "result": {{"stopReason": "end_turn"}}}})
    elif method == "session/close":
        send({{"jsonrpc": "2.0", "id": req_id, "result": {{}}}})
""",
    )

    engine = PermissionEngine()
    policy = PermissionPolicy(cwd=tmp_path, allowed_roots=(tmp_path,), ello_home=ello_home)
    seen_approvals: list[ApprovalRequest] = []

    class _RealPermissionBridge:
        async def request_approval(self, request: ApprovalRequest) -> ApprovalDecision:
            seen_approvals.append(request)
            decision = await engine.decide(policy, request.permission_mode, request.tool_name, request.arguments)
            return ApprovalDecision(approved=decision.action == PermissionAction.ALLOW, reason=decision.reason)

    harness = AgyHarness(
        binary=str(fake_agy),
        prefer_acp=True,
        concurrency_gate=HarnessConcurrencyGate("agy", max_concurrency=2, stagger_seconds=0.0),
    )
    agy_tok = "tok_" + "agy_secret_42"
    try:
        req = HarnessRunRequest(
            run_id="run_agy_auth_1",
            session_id="ses_agy_auth_1",
            bot_id="bot_agy_1",
            ello_home=ello_home,
            bridge_url="http://127.0.0.1:46666",
            run_token=agy_tok,
            permission_mode="accept_edits",
            boundary=ExecutionBoundary(cwd=tmp_path, env={"PATH": "/usr/bin:/bin"}),
            agent_spec=AgentSpec(name="agy-bot"),
            inputs=(RunInput("i1", "create item"),),
            approval_bridge=_RealPermissionBridge(),
        )
        result = await asyncio.wait_for((await harness.start(req)).wait(), timeout=8.0)
        assert result.status == "completed"
        assert result.output == "agy-ok"
    finally:
        await harness.aclose()

    assert len(seen_approvals) == 1
    assert seen_approvals[0].tool_name == "run_command"
    raw_agy_obs = await asyncio.to_thread(observed.read_text, encoding="utf-8")
    snap = json.loads(raw_agy_obs)
    assert snap["bridge_url"] == "http://127.0.0.1:46666"
    if os.name == "posix":
        assert snap["mode"] == 0o600
    assert snap["payload"]["run_token"] == agy_tok
    assert snap["perm_resp"]["result"]["outcome"] == {"outcome": "selected", "optionId": "allow_1"}
    assert not await asyncio.to_thread(os.path.exists, snap["auth_file"])

    l0_decision = await engine.decide(
        policy,
        "ask",
        "run_command",
        {"CommandLine": "ello items list --json"},
    )
    assert l0_decision.action == PermissionAction.ALLOW
    assert l0_decision.risk_level == RiskLevel.L0
