# pyright: strict
"""ClaudeHarness 真实脚本子进程离线测试：四级权限、NDJSON 流、审批回调、Steer 与 D11 默认关。"""

from __future__ import annotations

import asyncio
import json
import os
import sys
from pathlib import Path

import pytest
from loguru import logger

from ello.services.harness import (
    DEFAULT_CLAUDE_MODELS,
    ApprovalDecision,
    ApprovalRequest,
    ClaudeHarness,
    ExecutionBoundary,
    HarnessAuthRequiredError,
    HarnessConcurrencyGate,
    HarnessEvent,
    HarnessForkRequest,
    HarnessFullAccessForbiddenError,
    HarnessRunRequest,
    PermissionMode,
    RealtimeHubEventSink,
    RunInput,
)
from ello.services.harness.claude_parser import classify_claude_error_text
from ello.services.realtime import RealtimeHub, SessionEventType
from ello_agent import AgentSpec


def _write_script(path: Path, body: str) -> Path:
    path.write_text(f"#!{sys.executable}\n{body}", encoding="utf-8")
    path.chmod(0o700)
    return path


def test_claude_permission_mapping_and_prompt_suggestions_default_off(tmp_path: Path) -> None:
    harness = ClaudeHarness(binary="claude")

    def _argv_for(
        mode: PermissionMode,
        *,
        allow_full: bool = False,
        suggestions: bool = False,
        harness_ref: str | None = None,
    ) -> list[str]:
        req = HarnessRunRequest(
            run_id="r1",
            session_id="s1",
            bot_id="b1",
            harness_ref=harness_ref,
            permission_mode=mode,
            prompt_suggestions=suggestions,
            boundary=ExecutionBoundary(cwd=tmp_path, allow_full_access=allow_full),
            agent_spec=AgentSpec(name="dev"),
            inputs=(RunInput("i1", "never in argv"),),
        )
        return harness.build_argv(req, executable="/usr/local/bin/claude")

    ask_argv = _argv_for("ask")
    assert ask_argv[10:16] == [
        "--permission-mode",
        "manual",
        "--permission-prompts",
        "host",
        "--permission-prompt-tool",
        "stdio",
    ]
    assert "--prompt-suggestions" not in ask_argv
    assert all(not arg.startswith("-p=") for arg in ask_argv)

    edits_argv = _argv_for("accept_edits")
    assert "acceptEdits" in edits_argv
    assert "--permission-prompt-tool" in edits_argv and "stdio" in edits_argv

    auto_argv = _argv_for("smart_auto")
    assert "auto" in auto_argv
    assert "--permission-prompt-tool" in auto_argv and "stdio" in auto_argv

    full_argv = _argv_for("full_access", allow_full=True, suggestions=True, harness_ref="cl_ref_123")
    assert "bypassPermissions" in full_argv
    assert "--permission-prompt-tool" not in full_argv
    assert "--prompt-suggestions" in full_argv
    assert "--resume" in full_argv and "cl_ref_123" in full_argv


@pytest.mark.parametrize(
    ("boundary_mode", "os_sandbox", "permission_mode", "allow_full"),
    [
        ("workspace", True, "ask", False),
        ("workspace", True, "accept_edits", False),
        ("workspace", True, "smart_auto", False),
        ("workspace", True, "full_access", True),
        ("workspace", False, "accept_edits", False),
        ("full", True, "accept_edits", False),
    ],
)
def test_claude_build_argv_never_passes_restricted_and_keeps_workspace_roots(
    tmp_path: Path,
    boundary_mode: str,
    os_sandbox: bool,
    permission_mode: PermissionMode,
    allow_full: bool,
) -> None:
    """回归：ClaudeHarness 绝不附加 `--restricted`（避免屏蔽 `~/.claude/settings.json` 与移除工具）。"""
    harness = ClaudeHarness(binary="claude")
    extra_root = tmp_path / "bot_home"
    extra_root.mkdir()
    boundary = ExecutionBoundary(
        cwd=tmp_path,
        roots=(tmp_path, extra_root),
        mode="full" if boundary_mode == "full" else "workspace",
        allow_full_access=allow_full,
        os_sandbox=os_sandbox,
    )
    req = HarnessRunRequest(
        run_id="r_boundary",
        session_id="s1",
        bot_id="b1",
        permission_mode=permission_mode,
        boundary=boundary,
        agent_spec=AgentSpec(name="coder"),
        inputs=(RunInput("i1", "hello"),),
    )

    argv = harness.build_argv(req, executable="/usr/local/bin/claude")
    assert "--restricted" not in argv
    assert argv.count("--add-dir") == 1
    add_dir_idx = argv.index("--add-dir")
    assert argv[add_dir_idx + 1] == str(extra_root)


def test_claude_build_env_strips_host_secrets_and_preserves_home_and_run_scope(tmp_path: Path) -> None:
    """回归：CredentialFilter 保留剥离宿主密钥的安全边界，同时透传 HOME/PATH 与单 Run 作用域变量。"""
    harness = ClaudeHarness(binary="claude")
    ephemeral_run_val = "ephemeral_claude_" + "run_val_123456"
    req = HarnessRunRequest(
        run_id="r_env_1",
        session_id="s_env_1",
        bot_id="b_env_1",
        run_token=ephemeral_run_val,
        permission_mode="accept_edits",
        boundary=ExecutionBoundary(
            cwd=tmp_path,
            env={
                "HOME": str(tmp_path),
                "PATH": "/usr/local/bin:/usr/bin:/bin",
                "ANTHROPIC_API_KEY": "sk-ant-host-secret-123456",
                "ELLO_API_TOKEN": "ello-master-token-999999",
                "OPENAI_API_KEY": "sk-openai-host-secret-123456",
            },
        ),
        agent_spec=AgentSpec(name="coder"),
        inputs=(RunInput("i1", "hello"),),
    )

    env = harness.build_env(req)
    assert "ANTHROPIC_API_KEY" not in env
    assert "ELLO_API_TOKEN" not in env
    assert "OPENAI_API_KEY" not in env
    assert env["HOME"] == str(tmp_path)
    expected_python_bin = str(Path(sys.executable).resolve().parent)
    assert env["PATH"].split(os.pathsep)[0] == expected_python_bin
    assert env["PATH"].endswith("/usr/local/bin:/usr/bin:/bin")
    assert env["ELLO_RUN_ID"] == "r_env_1"
    assert env["ELLO_SESSION_ID"] == "s_env_1"
    assert env["ELLO_BOT_ID"] == "b_env_1"
    assert env["ELLO_RUN_TOKEN"] == ephemeral_run_val


def test_claude_error_classifier_recognizes_not_logged_in_message() -> None:
    """回归：Claude CLI 返回 `Not logged in · Please run /login` 时应归类为认证缺失而非内部错误。"""
    err = classify_claude_error_text("Not logged in · Please run /login")
    assert isinstance(err, HarnessAuthRequiredError)


async def test_claude_full_access_requires_host_flag(tmp_path: Path) -> None:
    harness = ClaudeHarness(binary="claude")
    req = HarnessRunRequest(
        run_id="r_full_deny",
        session_id="s1",
        bot_id="b1",
        permission_mode="full_access",
        boundary=ExecutionBoundary(cwd=tmp_path, allow_full_access=False),
        agent_spec=AgentSpec(name="dev"),
        inputs=(RunInput("i1", "hello"),),
    )
    with pytest.raises(HarnessFullAccessForbiddenError):
        await harness.start(req)


async def test_claude_streaming_approval_callback_steer_and_resume_cmd(tmp_path: Path) -> None:
    captured_path = tmp_path / "captured.json"
    script = _write_script(
        tmp_path / "fake_claude.py",
        f"""
import json, sys
if "--version" in sys.argv:
    print("claude-code 2.1.4")
    sys.exit(0)

argv = sys.argv[1:]
first = json.loads(sys.stdin.readline())
print(json.dumps({{"type": "system", "subtype": "init", "session_id": "cl_sess_abc"}}), flush=True)
print(
    json.dumps({{"type": "stream_event", "event": {{"delta": {{"type": "thinking_delta", "thinking": "plan"}}}}}}),
    flush=True,
)
ctrl_req = {{
    "type": "control_request",
    "request_id": "ctrl_1",
    "request": {{"subtype": "can_use_tool", "tool_name": "Bash", "input": {{"cmd": "pytest"}}}},
}}
print(json.dumps(ctrl_req), flush=True)
ctrl_resp = json.loads(sys.stdin.readline())
behavior = ctrl_resp["response"]["response"]["behavior"]
tool_res = {{
    "type": "tool_result",
    "tool_use_id": "tu_1",
    "name": "Bash",
    "content": f"approved={{behavior}} Bearer sk-ant-api03-1234567890123456789012345",
}}
print(json.dumps(tool_res), flush=True)
print(
    json.dumps({{"type": "stream_event", "event": {{"delta": {{"type": "text_delta", "text": "hello "}}}}}}),
    flush=True,
)
steer_line = json.loads(sys.stdin.readline())
steer_text = steer_line["message"]["content"]
print(
    json.dumps({{"type": "stream_event", "event": {{"delta": {{"type": "text_delta", "text": steer_text}}}}}}),
    flush=True,
)
final_res = {{
    "type": "result",
    "session_id": "cl_sess_abc",
    "is_error": False,
    "usage": {{"input_tokens": 500, "output_tokens": 120, "cache_read_input_tokens": 200}},
    "prompt_suggestion": "Run full test suite?",
}}
print(json.dumps(final_res), flush=True)
with open({str(captured_path)!r}, "w", encoding="utf-8") as fp:
    json.dump({{"argv": argv, "first": first, "ctrl_resp": ctrl_resp, "steer": steer_line}}, fp)
""",
    )

    harness = ClaudeHarness(
        binary=str(script),
        concurrency_gate=HarnessConcurrencyGate("claude", max_concurrency=2, stagger_seconds=0.0),
    )
    probe = await harness.probe()
    assert probe.installed is True
    assert probe.healthy is True
    assert probe.cli_version == "2.1.4"

    hub = RealtimeHub()
    sink = RealtimeHubEventSink(hub, max_retained=64)
    ready_for_steer = asyncio.Event()

    class _CompositeSink:
        def emit(self, event: HarnessEvent) -> None:
            sink.emit(event)
            if event.event == SessionEventType.TEXT_DELTA and event.payload.get("delta") == "hello ":
                ready_for_steer.set()

    approval_requests: list[ApprovalRequest] = []

    class _AllowBridge:
        async def request_approval(self, request: ApprovalRequest) -> ApprovalDecision:
            approval_requests.append(request)
            return ApprovalDecision(approved=True)

    req = HarnessRunRequest(
        run_id="run_cl_1",
        session_id="ses_cl_1",
        bot_id="bot_1",
        permission_mode="accept_edits",
        prompt_suggestions=True,
        boundary=ExecutionBoundary(cwd=tmp_path, env={"PATH": os.environ.get("PATH", "")}),
        agent_spec=AgentSpec(name="dev"),
        inputs=(RunInput("in1", "initial prompt via stdin"),),
        event_sink=_CompositeSink(),
        approval_bridge=_AllowBridge(),
    )

    handle = await harness.start(req)
    await asyncio.wait_for(ready_for_steer.wait(), timeout=5.0)
    assert await handle.steer(RunInput("in2", "world!")) is True
    result = await asyncio.wait_for(handle.wait(), timeout=5.0)

    assert result.status == "completed"
    assert result.output == "hello world!"
    assert result.thinking == "plan"
    assert result.harness_ref == "cl_sess_abc"
    assert result.cli_resume_command == "claude --resume cl_sess_abc"
    assert result.suggestion == "Run full test suite?"
    assert result.context is not None
    assert result.context.breakdown.precision == "estimated"
    assert result.context.tokens == 820
    assert len(approval_requests) == 1
    assert approval_requests[0].tool_name == "Bash"
    assert approval_requests[0].risk_meta.get("cwd") == str(tmp_path)

    captured = json.loads(captured_path.read_text(encoding="utf-8"))
    assert all(not arg.startswith("-p=") for arg in captured["argv"])
    assert captured["first"]["message"]["content"] == "initial prompt via stdin"
    assert captured["ctrl_resp"]["response"]["response"] == {
        "behavior": "allow",
        "updatedInput": {"cmd": "pytest"},
    }

    tool_finished = [e for e in sink.published if e.event == SessionEventType.TOOL_FINISHED]
    assert len(tool_finished) == 1
    assert "sk-ant-api03-1234567890123456789012345" not in str(tool_finished[0].payload["output"])

    # HEAD 分叉为原生，历史节点分叉降级为 handoff
    head_fork = await harness.fork(
        HarnessForkRequest(
            source_session_id="ses_cl_1",
            new_session_id="ses_cl_2",
            harness_ref="cl_sess_abc",
            boundary=ExecutionBoundary(cwd=tmp_path),
        )
    )
    assert head_fork.fork_mode == "native"
    assert head_fork.cli_resume_command == "claude --resume cl_sess_abc --fork-session"

    mid_fork = await harness.fork(
        HarnessForkRequest(
            source_session_id="ses_cl_1",
            new_session_id="ses_cl_3",
            harness_ref="cl_sess_abc",
            up_to_node_id="nd_old",
            boundary=ExecutionBoundary(cwd=tmp_path),
        )
    )
    assert mid_fork.fork_mode == "handoff"
    assert mid_fork.handoff_required is True
    await hub.close()


def _write_claude_version_stub(tmp_path: Path, version: str = "claude-code 2.1.8") -> Path:
    return _write_script(
        tmp_path / "claude_ver.py",
        f"import sys\nprint({version!r})\n",
    )


async def test_claude_probe_reads_whitelisted_settings_and_maps_capabilities(tmp_path: Path) -> None:
    """验证 ClaudeHarness.probe 从 ~/.claude/settings.json 白名单字段解析真实模型、去重并准确映射能力。"""
    stub = _write_claude_version_stub(tmp_path)
    settings_path = tmp_path / "settings.json"
    settings_path.write_text(
        json.dumps(
            {
                "model": "zero-cat/claude-opus-5-5[1m]",
                "availableModels": ["custom/available-sonnet", "zero-cat/claude-opus-5-5[1m]"],
                "env": {
                    "CLAUDE_CODE_MODEL_CAPABILITIES": (
                        "zero-cat/claude-opus-5-5=effort,xhigh_effort,max_effort;"
                        "zero-cat/claude-sonnet-5-5=effort,xhigh_effort,max_effort;"
                        "zerocat-0-15/qwen3.8-max-0902=effort,xhigh_effort;"
                        "zerocat-gemini/gemini-4-argon=effort"
                    ),
                    "ANTHROPIC_DEFAULT_OPUS_MODEL": "zero-cat/claude-opus-5-5:medium[1m]",
                    "ANTHROPIC_DEFAULT_SONNET_MODEL": "zero-cat/claude-sonnet-5-5:medium[1m]",
                    "ANTHROPIC_DEFAULT_HAIKU_MODEL": "fastai-deepseek/deepseek-v4.1-flash:medium[1m]",
                    "ANTHROPIC_DEFAULT_FABLE_MODEL": "zero-cat/claude-fable-5-2:medium[1m]",
                    "ANTHROPIC_SMALL_FAST_MODEL": "fastai-deepseek/deepseek-v4.1-flash:medium[1m]",
                },
            }
        ),
        encoding="utf-8",
    )

    harness = ClaudeHarness(binary=str(stub), settings_probe_path=settings_path, environ={})
    probe = await harness.probe()
    assert probe.installed is True
    assert probe.cli_version == "2.1.8"

    by_id = {m.model_id: m for m in probe.models}
    ids = [m.model_id for m in probe.models]

    # 默认配置 model 排在首位，且与 ANTHROPIC_DEFAULT_OPUS_MODEL / CAPABILITIES 去重无重复
    assert ids[0] == "zero-cat/claude-opus-5-5[1m]"
    assert len(ids) == len(set(ids))
    assert "zero-cat/claude-opus-5-5" not in by_id
    assert "zero-cat/claude-opus-5-5:medium[1m]" not in by_id

    opus = by_id["zero-cat/claude-opus-5-5[1m]"]
    assert opus.context_window == 1_000_000
    assert opus.effort_levels == ("low", "medium", "high", "xhigh", "max")
    assert opus.routing_group == "zero-cat"
    assert opus.available is True

    sonnet = by_id["zero-cat/claude-sonnet-5-5[1m]"]
    assert sonnet.context_window == 1_000_000
    assert sonnet.effort_levels == ("low", "medium", "high", "xhigh", "max")

    haiku = by_id["fastai-deepseek/deepseek-v4.1-flash[1m]"]
    assert haiku.context_window == 1_000_000
    assert haiku.fast is True

    assert "zero-cat/claude-fable-5-2[1m]" in by_id
    assert "custom/available-sonnet" in by_id
    assert by_id["zerocat-0-15/qwen3.8-max-0902"].effort_levels == ("low", "medium", "high", "xhigh")
    assert by_id["zerocat-gemini/gemini-4-argon"].effort_levels == ("low", "medium", "high")


async def test_claude_probe_env_whitelist_priority_and_json_capabilities(tmp_path: Path) -> None:
    """验证进程环境变量白名单优先级高于 settings.json，且支持 JSON 格式能力映射。"""
    stub = _write_claude_version_stub(tmp_path)
    settings_path = tmp_path / "settings.json"
    settings_path.write_text(
        json.dumps(
            {
                "model": "settings-default-model",
                "env": {
                    "CLAUDE_CODE_MODEL_CAPABILITIES": "settings-default-model=effort",
                },
            }
        ),
        encoding="utf-8",
    )

    env_caps = json.dumps(
        {
            "env-primary-model": {
                "display_name": "Env Primary Model",
                "routing_group": "EnvGroup",
                "context_window": 500_000,
                "effort_levels": ["low", "high", "max"],
                "fast": True,
                "ultracode": True,
                "supports_vision": False,
            },
            "settings-default-model": ["effort", "xhigh_effort"],
        }
    )
    harness = ClaudeHarness(
        binary=str(stub),
        settings_probe_path=settings_path,
        environ={
            "ANTHROPIC_MODEL": "env-primary-model",
            "CLAUDE_CODE_MODEL_CAPABILITIES": env_caps,
        },
    )
    probe = await harness.probe()
    ids = [m.model_id for m in probe.models]
    assert ids[0] == "env-primary-model"
    assert "settings-default-model" in ids

    by_id = {m.model_id: m for m in probe.models}
    primary = by_id["env-primary-model"]
    assert primary.display_name == "Env Primary Model"
    assert primary.routing_group == "EnvGroup"
    assert primary.context_window == 500_000
    assert primary.effort_levels == ("low", "high", "max")
    assert primary.fast is True
    assert primary.ultracode is True
    assert primary.supports_vision is False

    # 进程环境变量能力覆盖 settings.json 能力
    assert by_id["settings-default-model"].effort_levels == ("low", "medium", "high", "xhigh")


async def test_claude_probe_never_leaks_sensitive_settings_fields(tmp_path: Path) -> None:
    """验证 settings.json 与 env 中敏感凭据/密钥字段绝不泄露到 probe 返回值或日志。"""
    stub = _write_claude_version_stub(tmp_path)
    settings_path = tmp_path / "settings.json"
    canary_api_val = "sk-ant-canary-secret-api-key-99999"
    canary_auth_val = "canary-auth-sentinel-88888"
    canary_helper = "/usr/local/bin/secret-key-helper --flag=canary777"
    canary_base_url = "https://private-canary-gateway.internal/v1"
    settings_path.write_text(
        json.dumps(
            {
                "model": "safe-org/claude-sonnet-5",
                "apiKeyHelper": canary_helper,
                "env": {
                    "ANTHROPIC_API_KEY": canary_api_val,
                    "ANTHROPIC_AUTH_TOKEN": canary_auth_val,
                    "ANTHROPIC_BASE_URL": canary_base_url,
                    "CLAUDE_CODE_MODEL_CAPABILITIES": "safe-org/claude-sonnet-5=effort",
                },
            }
        ),
        encoding="utf-8",
    )

    logged_lines: list[str] = []
    sink_id = logger.add(lambda msg: logged_lines.append(str(msg)), level="DEBUG")
    try:
        harness = ClaudeHarness(
            binary=str(stub),
            settings_probe_path=settings_path,
            environ={
                "ANTHROPIC_API_KEY": canary_api_val,
                "ANTHROPIC_AUTH_TOKEN": canary_auth_val,
                "ANTHROPIC_BASE_URL": canary_base_url,
            },
        )
        probe = await harness.probe()
    finally:
        logger.remove(sink_id)

    serialized = probe.model_dump_json()
    all_logs = "\n".join(logged_lines)
    for secret in (canary_api_val, canary_auth_val, canary_helper, canary_base_url):
        assert secret not in serialized
        assert secret not in all_logs
    assert [m.model_id for m in probe.models] == ["safe-org/claude-sonnet-5"]


async def test_claude_probe_gracefully_falls_back_on_missing_or_corrupt_settings(tmp_path: Path) -> None:
    """验证 settings.json 缺失、JSON 损坏或能力格式非法时安全降级回 DEFAULT_CLAUDE_MODELS 且不抛异常。"""
    stub = _write_claude_version_stub(tmp_path)
    default_ids = [m.model_id for m in DEFAULT_CLAUDE_MODELS]

    # 1. 文件缺失
    h_missing = ClaudeHarness(binary=str(stub), settings_probe_path=tmp_path / "does_not_exist.json", environ={})
    assert [m.model_id for m in (await h_missing.probe()).models] == default_ids

    # 2. JSON 损坏
    corrupt_path = tmp_path / "corrupt.json"
    corrupt_path.write_text("{not valid json!!!", encoding="utf-8")
    h_corrupt = ClaudeHarness(binary=str(stub), settings_probe_path=corrupt_path, environ={})
    assert [m.model_id for m in (await h_corrupt.probe()).models] == default_ids

    # 2b. 非法 UTF-8 字节（UnicodeDecodeError）安全降级
    bad_utf8_path = tmp_path / "bad_utf8.json"
    bad_utf8_path.write_bytes(b"\xff\xfe\x00\x80")
    h_bad_utf8 = ClaudeHarness(binary=str(stub), settings_probe_path=bad_utf8_path, environ={})
    assert [m.model_id for m in (await h_bad_utf8.probe()).models] == default_ids

    # 3. CLAUDE_CODE_MODEL_CAPABILITIES 非法（断 JSON / 垃圾文本）
    bad_caps_path = tmp_path / "bad_caps.json"
    bad_caps_path.write_text(
        json.dumps({"env": {"CLAUDE_CODE_MODEL_CAPABILITIES": "{broken-json"}}),
        encoding="utf-8",
    )
    h_bad_json_caps = ClaudeHarness(binary=str(stub), settings_probe_path=bad_caps_path, environ={})
    assert [m.model_id for m in (await h_bad_json_caps.probe()).models] == default_ids

    h_garbage_caps = ClaudeHarness(
        binary=str(stub),
        settings_probe_path=tmp_path / "does_not_exist.json",
        environ={"CLAUDE_CODE_MODEL_CAPABILITIES": "not-a-valid-capability-spec"},
    )
    assert [m.model_id for m in (await h_garbage_caps.probe()).models] == default_ids


async def test_claude_probe_reads_model_picker_options_and_top_level_capabilities(tmp_path: Path) -> None:
    """回归 P0-3：解析真实 `~/.claude/settings.json` 的 `modelPicker.options` 与顶层 `modelCapabilities` 并去重。"""
    stub = _write_claude_version_stub(tmp_path)
    settings_path = tmp_path / "settings.json"
    settings_path.write_text(
        json.dumps(
            {
                "model": "zero-cat/claude-opus-5-5[1m]",
                "modelPicker": {
                    "options": [
                        {
                            "label": "Claude Opus 5.5 · routing group",
                            "model": "auto/claude-opus-5-5[1m]",
                            "description": "via magpie",
                        },
                        {
                            "label": "GLM-5.4 · Z.ai",
                            "model": "zai/glm-5.4[1m]",
                            "description": "private-user@example.com · via magpie",
                        },
                        # 重复 base_id 与非法条目必须安全容错去重
                        {"label": "Duplicate GLM", "model": "zai/glm-5.4"},
                        {"label": "Missing model field"},
                        "",
                        12345,
                        "custom/plain-picker-model",
                    ]
                },
                "modelCapabilities": {
                    "zai/glm-5.4": {
                        "effortLevels": ["low", "medium", "high"],
                        "supportsVision": True,
                    },
                    "top-cap/custom-model[200k]": ["effort", "fast"],
                },
                "env": {
                    "CLAUDE_CODE_MODEL_CAPABILITIES": "zai/glm-5.4=effort,xhigh_effort",
                },
            }
        ),
        encoding="utf-8",
    )

    harness = ClaudeHarness(binary=str(stub), settings_probe_path=settings_path, environ={})
    probe = await harness.probe()
    by_id = {m.model_id: m for m in probe.models}
    ids = [m.model_id for m in probe.models]

    assert len(ids) == len(set(ids))
    assert ids[0] == "zero-cat/claude-opus-5-5[1m]"
    assert "zai/glm-5.4[1m]" in by_id
    assert "zai/glm-5.4" not in by_id
    assert "auto/claude-opus-5-5[1m]" in by_id
    assert "custom/plain-picker-model" in by_id
    assert "top-cap/custom-model" in by_id

    glm = by_id["zai/glm-5.4[1m]"]
    assert glm.display_name == "GLM-5.4 · Z.ai"
    assert glm.routing_group == "zai"
    assert glm.context_window == 1_000_000
    # env CLAUDE_CODE_MODEL_CAPABILITIES 优先级高于顶层 modelCapabilities
    assert glm.effort_levels == ("low", "medium", "high", "xhigh")
    assert glm.supports_vision is True

    top_cap = by_id["top-cap/custom-model"]
    assert top_cap.context_window == 200_000
    assert top_cap.fast is True

    # description 中的隐私邮箱绝不进入模型目录
    assert "private-user@example.com" not in probe.model_dump_json()


async def test_claude_thinking_accumulates_redacts_and_deduplicates_assistant_blocks(tmp_path: Path) -> None:
    """回归 P0-4：流式 thinking_delta 累积、多块分隔、凭据脱敏且不被后续 assistant thinking 块重复叠加。"""
    script = _write_script(
        tmp_path / "fake_claude_thinking.py",
        """
import json, sys
_ = sys.stdin.readline()
secret_tok = "sk-ant-api03-1234567890123456789012345"
frames = [
    {"type": "stream_event", "event": {"type": "content_block_start", "content_block": {"type": "thinking"}}},
    {"type": "stream_event", "event": {"delta": {"type": "thinking_delta", "thinking": "Step 1 "}}},
    {"type": "stream_event", "event": {"delta": {"type": "thinking_delta", "thinking": f"token {secret_tok}"}}},
    {"type": "assistant", "message": {"content": [{"type": "thinking", "thinking": f"Step 1 token {secret_tok}"}]}},
    {"type": "stream_event", "event": {"type": "content_block_start", "content_block": {"type": "thinking"}}},
    {"type": "stream_event", "event": {"delta": {"type": "thinking_delta", "thinking": "Step 2 done"}}},
    {"type": "stream_event", "event": {"delta": {"type": "text_delta", "text": "Answer"}}},
    {"type": "result", "session_id": "cl_think_1", "is_error": False},
]
for frame in frames:
    print(json.dumps(frame), flush=True)
""",
    )
    harness = ClaudeHarness(
        binary=str(script),
        concurrency_gate=HarnessConcurrencyGate("claude", max_concurrency=2, stagger_seconds=0.0),
    )
    req = HarnessRunRequest(
        run_id="run_think_1",
        session_id="ses_think_1",
        bot_id="bot_1",
        permission_mode="ask",
        boundary=ExecutionBoundary(cwd=tmp_path, env={"PATH": os.environ.get("PATH", "")}),
        agent_spec=AgentSpec(name="dev"),
        inputs=(RunInput("i1", "think"),),
    )
    result = await asyncio.wait_for((await harness.start(req)).wait(), timeout=5.0)
    assert result.status == "completed"
    assert result.output == "Answer"
    assert "sk-ant-api03-1234567890123456789012345" not in result.thinking
    assert result.thinking.startswith("Step 1 ")
    assert "\n\nStep 2 done" in result.thinking
    assert result.thinking.count("Step 1 ") == 1


async def test_claude_ask_mode_denies_tool_via_control_response_without_updated_input(tmp_path: Path) -> None:
    """回归 P0-5：ask 模式下拒绝审批返回标准 `behavior=deny` + `message` 且不带 `updatedInput`。"""
    captured_path = tmp_path / "deny_captured.json"
    script = _write_script(
        tmp_path / "fake_claude_deny.py",
        f"""
import json, sys
argv = sys.argv[1:]
_ = sys.stdin.readline()
print(json.dumps({{
    "type": "control_request",
    "request_id": "req_deny_1",
    "request": {{"subtype": "can_use_tool", "tool_name": "Bash", "input": {{"command": "touch a.txt"}}}},
}}), flush=True)
resp = json.loads(sys.stdin.readline())
print(json.dumps({{"type": "result", "session_id": "cl_deny_1", "is_error": False, "result": "Aborted."}}), flush=True)
with open({str(captured_path)!r}, "w", encoding="utf-8") as fp:
    json.dump({{"argv": argv, "resp": resp}}, fp)
""",
    )
    seen: list[ApprovalRequest] = []

    class _DenyBridge:
        async def request_approval(self, request: ApprovalRequest) -> ApprovalDecision:
            seen.append(request)
            return ApprovalDecision(approved=False, reason="Rejected in inbox")

    harness = ClaudeHarness(
        binary=str(script),
        concurrency_gate=HarnessConcurrencyGate("claude", max_concurrency=2, stagger_seconds=0.0),
    )
    req = HarnessRunRequest(
        run_id="run_deny_1",
        session_id="ses_deny_1",
        bot_id="bot_1",
        permission_mode="ask",
        boundary=ExecutionBoundary(cwd=tmp_path, env={"PATH": os.environ.get("PATH", "")}),
        agent_spec=AgentSpec(name="dev"),
        inputs=(RunInput("i1", "run bash"),),
        approval_bridge=_DenyBridge(),
    )
    result = await asyncio.wait_for((await harness.start(req)).wait(), timeout=5.0)
    assert result.status == "completed"
    assert result.output == "Aborted."
    assert len(seen) == 1
    assert seen[0].permission_mode == "ask"
    assert seen[0].risk_meta.get("cwd") == str(tmp_path)

    captured = json.loads(captured_path.read_text(encoding="utf-8"))
    assert "--permission-prompt-tool" in captured["argv"]
    idx = captured["argv"].index("--permission-prompt-tool")
    assert captured["argv"][idx + 1] == "stdio"
    assert captured["resp"] == {
        "type": "control_response",
        "response": {
            "subtype": "success",
            "request_id": "req_deny_1",
            "response": {"behavior": "deny", "message": "Rejected in inbox"},
        },
    }
