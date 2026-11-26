"""验证 ClaudeRun._safe() 脱敏最小长度与最长优先替换。"""

from __future__ import annotations

from pathlib import Path

from ello.harness import ExecutionBoundary, HarnessRequest, RunInput
from ello.harness.claude_code import ClaudeRun
from ello_agent import AgentDefinition


def test_claude_safe_redaction_min_length_and_longest_first(tmp_path: Path) -> None:
    boundary = ExecutionBoundary(
        mode="workspace",
        cwd=tmp_path,
        roots=(tmp_path,),
        env={
            "FLAG_TOKEN": "1",
            "BOOL_SECRET": "true",
            "SHORT_KEY": "abc",
            "API_TOKEN": "secret-token",
            "LONG_API_TOKEN": "secret-token-extended",
        },
    )
    req = HarnessRequest(
        session_id="s1",
        run_id="r1",
        harness_ref=None,
        definition=AgentDefinition(name="claude-coder", prompt="p", model="primary", harness="claude-code"),
        inputs=(RunInput("i1", "hi"),),
        cwd=tmp_path,
        boundary=boundary,
        raw=None,
        model=None,
    )
    # 仅测试 _safe 脱敏逻辑，不启动子进程
    run = object.__new__(ClaudeRun)
    run.req = req

    redacted = run._safe("status=1 ok=true short=abc val=secret-token-extended and secret-token")
    assert "status=1" in redacted
    assert "ok=true" in redacted
    assert "short=abc" in redacted
    assert "secret-token" not in redacted
    assert "-extended" not in redacted
    assert redacted.endswith("val=*** and ***")
