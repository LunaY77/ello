"""四引擎（Native / Claude / Codex / AGY）单轮文件变更快照采集与 `RunEndedData` 落盘单元测试。"""

from __future__ import annotations

import json
from datetime import UTC, datetime
from pathlib import Path
from types import SimpleNamespace
from typing import Any, cast

from ello.services.harness.agy_acp_rpc import AgyAcpEventRouter
from ello.services.harness.base import ExecutionBoundary, HarnessRunRequest
from ello.services.harness.changed_files import ChangedFilesTracker
from ello.services.harness.claude_parser import translate_claude_ndjson_event
from ello.services.harness.codex_protocol import translate_codex_exec_event
from ello.services.harness.codex_rpc import CodexAppServerEventRouter
from ello.services.harness.native_handle import NativeRunHandle
from ello.services.harness.subprocess_exec import SubprocessStreamState
from ello.services.realtime import SecretRedactor
from ello_agent.definition import AgentSpec
from ello_agent.messages import FunctionCallItem, FunctionCallOutputItem, ItemMeta, Message
from ello_agent.session import ChangedFileEntry, RunEndedData, RunEndedRecord


def _make_request(tmp_path: Path) -> HarnessRunRequest:
    return HarnessRunRequest(
        run_id="run_test_1",
        session_id="ses_test_1",
        bot_id="bot_test_1",
        boundary=ExecutionBoundary(cwd=tmp_path),
        agent_spec=AgentSpec(name="dev", prompt="test"),
    )


class _NoopSpanBridge:
    def on_first_chunk(self, _kind: str) -> None:
        return None

    def on_tool_started(self, _call_id: str, _name: str, *, arguments: object = None) -> None:
        return None

    def on_tool_finished(self, _call_id: str, *, outcome: str, result: object = None) -> None:
        return None

    def on_llm_usage(self, _usage: object) -> None:
        return None

    def record_approval(self, *_args: object, **_kwargs: object) -> None:
        return None


def test_tracker_merges_multiple_edits_and_normalizes_paths(tmp_path: Path) -> None:
    tracker = ChangedFilesTracker()
    abs_file = tmp_path / "src" / "app.ts"
    tracker.record(str(abs_file), cwd=tmp_path, change_type="added", additions=10, deletions=0, patch="+a\n+b")
    tracker.record("./src/app.ts", cwd=tmp_path, change_type="modified", additions=2, deletions=1, patch="-a\n+c")
    tracker.record("removed.txt", cwd=tmp_path, change_type="modified", additions=1, deletions=0)
    tracker.record("removed.txt", cwd=tmp_path, change_type="deleted", additions=0, deletions=5)

    snap = tracker.snapshot()
    assert len(snap) == 2
    assert snap[0].path == "src/app.ts"
    assert snap[0].change_type == "added"
    assert snap[0].additions == 12
    assert snap[0].deletions == 1
    assert snap[0].patch is not None and "+c" in snap[0].patch
    assert snap[1].path == "removed.txt"
    assert snap[1].change_type == "deleted"


def test_claude_extracts_structured_patch_and_fallback_filters_errors(tmp_path: Path) -> None:
    req = _make_request(tmp_path)
    state = SubprocessStreamState()
    redactor = SecretRedactor()

    def _redact_out(_name: str, payload: Any) -> Any:
        return payload

    # 1. Edit tool_use -> TOOL_STARTED (peek must NOT pop args) -> successful structuredPatch tool_result
    translate_claude_ndjson_event(
        {
            "type": "assistant",
            "message": {
                "content": [
                    {
                        "type": "tool_use",
                        "id": "tu_1",
                        "name": "Edit",
                        "input": {
                            "file_path": str(tmp_path / "index.html"),
                            "old_string": "<h1>Old</h1>",
                            "new_string": "<h1>New</h1>",
                        },
                    }
                ]
            },
        },
        req,
        state,
        default_context_window=200_000,
        redact_output=_redact_out,
        redact_text=redactor.redact_text,
    )
    assert state.peek_tool_arguments("tu_1") is not None

    translate_claude_ndjson_event(
        {
            "type": "user",
            "tool_use_result": {
                "filePath": str(tmp_path / "index.html"),
                "structuredPatch": [
                    {
                        "oldStart": 1,
                        "oldLines": 1,
                        "newStart": 1,
                        "newLines": 1,
                        "lines": ["-<h1>Old</h1>", "+<h1>New</h1>"],
                    }
                ],
            },
            "message": {
                "content": [
                    {"type": "tool_result", "tool_use_id": "tu_1", "is_error": False, "content": "ok"},
                ]
            },
        },
        req,
        state,
        default_context_window=200_000,
        redact_output=_redact_out,
        redact_text=redactor.redact_text,
    )

    # 2. Write without tool_use_result falls back to cached tool_use arguments
    translate_claude_ndjson_event(
        {
            "type": "assistant",
            "message": {
                "content": [
                    {
                        "type": "tool_use",
                        "id": "tu_2",
                        "name": "Write",
                        "input": {"file_path": str(tmp_path / "notes.md"), "content": "line 1\nline 2\n"},
                    }
                ]
            },
        },
        req,
        state,
        default_context_window=200_000,
        redact_output=_redact_out,
        redact_text=redactor.redact_text,
    )
    translate_claude_ndjson_event(
        {
            "type": "user",
            "message": {
                "content": [
                    {"type": "tool_result", "tool_use_id": "tu_2", "is_error": False, "content": "File created"},
                ]
            },
        },
        req,
        state,
        default_context_window=200_000,
        redact_output=_redact_out,
        redact_text=redactor.redact_text,
    )

    # 3. Failed Edit must NOT be recorded
    translate_claude_ndjson_event(
        {
            "type": "assistant",
            "message": {
                "content": [
                    {
                        "type": "tool_use",
                        "id": "tu_3",
                        "name": "Edit",
                        "input": {"file_path": str(tmp_path / "denied.txt"), "old_string": "a", "new_string": "b"},
                    }
                ]
            },
        },
        req,
        state,
        default_context_window=200_000,
        redact_output=_redact_out,
        redact_text=redactor.redact_text,
    )
    translate_claude_ndjson_event(
        {
            "type": "user",
            "message": {
                "content": [
                    {"type": "tool_result", "tool_use_id": "tu_3", "is_error": True, "content": "Permission denied"},
                ]
            },
        },
        req,
        state,
        default_context_window=200_000,
        redact_output=_redact_out,
        redact_text=redactor.redact_text,
    )

    snap = state.changed_files_snapshot()
    assert [item.path for item in snap] == ["index.html", "notes.md"]
    assert snap[0].additions == 1
    assert snap[0].deletions == 1
    assert snap[0].patch is not None and "+<h1>New</h1>" in snap[0].patch
    assert snap[1].change_type == "added"
    assert snap[1].additions == 2


def test_codex_exec_and_app_server_extract_file_changes(tmp_path: Path) -> None:
    req = _make_request(tmp_path)
    redactor = SecretRedactor()

    def _redact_out(_name: str, payload: Any) -> Any:
        return payload

    # Exec track
    exec_state = SubprocessStreamState()
    translate_codex_exec_event(
        {
            "type": "item.completed",
            "item": {
                "id": "fc_1",
                "type": "file_change",
                "status": "completed",
                "changes": [
                    {
                        "path": str(tmp_path / "src/a.py"),
                        "kind": "update",
                        "diff": "--- a/src/a.py\n+++ b/src/a.py\n@@ -1 +1 @@\n-old\n+new",
                    }
                ],
            },
        },
        req,
        exec_state,
        default_context_window=200_000,
        redact_output=_redact_out,
        redact_text=redactor.redact_text,
    )
    translate_codex_exec_event(
        {
            "type": "item.completed",
            "item": {
                "id": "fc_2",
                "type": "file_change",
                "status": "failed",
                "changes": [{"path": "ignored.py", "kind": "add"}],
            },
        },
        req,
        exec_state,
        default_context_window=200_000,
        redact_output=_redact_out,
        redact_text=redactor.redact_text,
    )
    exec_snap = exec_state.changed_files_snapshot()
    assert len(exec_snap) == 1
    assert exec_snap[0].path == "src/a.py"
    assert exec_snap[0].additions == 1
    assert exec_snap[0].deletions == 1

    # App-server track
    rpc_state = SubprocessStreamState()

    async def _noop_send(_payload: Any) -> bool:
        return True

    router = CodexAppServerEventRouter(
        harness=cast(Any, SimpleNamespace()),
        request=req,
        stream_state=rpc_state,
        run_redactor=redactor,
        span_bridge=cast(Any, _NoopSpanBridge()),
        emit=lambda _ev: None,
        send_jsonrpc=_noop_send,
    )
    router.handle_notification(
        "item/completed",
        {
            "item": {
                "id": "fc_rpc_1",
                "type": "fileChange",
                "status": "completed",
                "changes": [
                    {
                        "path": str(tmp_path / "README.md"),
                        "kind": "add",
                        "diff": "--- /dev/null\n+++ b/README.md\n@@ -0,0 +1,2 @@\n+# Hello\n+World",
                    }
                ],
            }
        },
    )
    router.handle_notification(
        "item/completed",
        {
            "item": {
                "id": "fc_rpc_2",
                "type": "fileChange",
                "status": "declined",
                "changes": [{"path": "declined.md", "kind": "add"}],
            }
        },
    )
    rpc_snap = rpc_state.changed_files_snapshot()
    assert len(rpc_snap) == 1
    assert rpc_snap[0].path == "README.md"
    assert rpc_snap[0].change_type == "added"
    assert rpc_snap[0].additions == 2


def test_agy_acp_extracts_diff_blocks_and_fallback_filters_failures(tmp_path: Path) -> None:
    req = _make_request(tmp_path)
    state = SubprocessStreamState()
    redactor = SecretRedactor()

    async def _noop_respond(
        _rpc_id: object,
        _result: Any = None,
        _error: Any = None,
    ) -> bool:
        return True

    router = AgyAcpEventRouter(
        request=req,
        stream_state=state,
        run_redactor=redactor,
        span_bridge=cast(Any, _NoopSpanBridge()),
        emit=lambda _ev: None,
        respond=_noop_respond,
    )

    # 1. Diff content block completed
    router.handle_notification(
        "session/update",
        {
            "update": {
                "sessionUpdate": "tool_call",
                "toolCallId": "agy_1",
                "title": "edit_file",
                "kind": "edit",
                "status": "in_progress",
                "content": [
                    {
                        "type": "diff",
                        "path": str(tmp_path / "app.tsx"),
                        "oldText": "const x = 1;\n",
                        "newText": "const x = 2;\nconst y = 3;\n",
                    }
                ],
            }
        },
    )
    router.handle_notification(
        "session/update",
        {
            "update": {
                "sessionUpdate": "tool_call_update",
                "toolCallId": "agy_1",
                "title": "edit_file",
                "status": "completed",
            }
        },
    )

    # 2. Failed write_file must be ignored
    router.handle_notification(
        "session/update",
        {
            "update": {
                "sessionUpdate": "tool_call",
                "toolCallId": "agy_2",
                "title": "write_file",
                "status": "failed",
                "rawInput": {"Path": str(tmp_path / "bad.txt"), "Content": "nope"},
            }
        },
    )

    # 3. Completed write_file without diff content falls back to rawInput
    router.handle_notification(
        "session/update",
        {
            "update": {
                "sessionUpdate": "tool_call",
                "toolCallId": "agy_3",
                "title": "write_file",
                "status": "completed",
                "rawInput": {"Path": str(tmp_path / "new.txt"), "Content": "alpha\nbeta\n"},
            }
        },
    )

    snap = state.changed_files_snapshot()
    assert [item.path for item in snap] == ["app.tsx", "new.txt"]
    assert snap[0].additions == 2
    assert snap[0].deletions == 1
    assert snap[1].change_type == "added"
    assert snap[1].additions == 2


def test_native_handle_extracts_edit_and_write_filters_failed(tmp_path: Path) -> None:
    req = _make_request(tmp_path)
    handle = object.__new__(NativeRunHandle)
    handle._request = req  # type: ignore[attr-defined]

    history = [
        Message(
            item=FunctionCallItem(
                call_id="c1",
                name="edit",
                arguments=json.dumps({"file_path": "main.py", "old_string": "a", "new_string": "b"}),
            ),
            meta=ItemMeta(run_id=req.run_id),
        ),
        Message(
            item=FunctionCallOutputItem(call_id="c1", output="Edited main.py"),
            meta=ItemMeta(
                run_id=req.run_id,
                outcome="success",
                metadata={
                    "path": "main.py",
                    "replacements": 1,
                    "patch": [{"old_start": 1, "old_lines": 1, "new_start": 1, "new_lines": 1, "lines": ["-a", "+b"]}],
                },
            ),
        ),
        Message(
            item=FunctionCallItem(
                call_id="c2",
                name="write",
                arguments=json.dumps({"file_path": "created.py", "content": "print(1)\nprint(2)\n"}),
            ),
            meta=ItemMeta(run_id=req.run_id),
        ),
        Message(
            item=FunctionCallOutputItem(call_id="c2", output="Created created.py"),
            meta=ItemMeta(
                run_id=req.run_id,
                outcome="success",
                metadata={"path": "created.py", "created": True, "num_lines": 2, "patch": None},
            ),
        ),
        Message(
            item=FunctionCallItem(
                call_id="c3",
                name="write",
                arguments=json.dumps({"file_path": "denied.py", "content": "x"}),
            ),
            meta=ItemMeta(run_id=req.run_id),
        ),
        Message(
            item=FunctionCallOutputItem(call_id="c3", output="Approval denied"),
            meta=ItemMeta(run_id=req.run_id, outcome="failed", metadata={"approved": False}),
        ),
    ]
    fake_agent = cast(Any, SimpleNamespace(context=SimpleNamespace(history=history)))
    snap = handle._extract_run_changed_files(fake_agent)  # type: ignore[attr-defined]
    assert [item.path for item in snap] == ["main.py", "created.py"]
    assert snap[0].change_type == "modified"
    assert snap[0].additions == 1
    assert snap[0].deletions == 1
    assert snap[1].change_type == "added"
    assert snap[1].additions == 2


def test_run_ended_data_changed_files_roundtrip_and_legacy_compat() -> None:
    now = datetime.now(UTC)
    data = RunEndedData(
        run_id="r1",
        at=now,
        status="completed",
        changed_files=(
            ChangedFileEntry(path="index.html", change_type="added", additions=5, deletions=0, patch="+<p>hi</p>"),
        ),
    )
    record = RunEndedRecord(seq=7, data=data)
    raw = record.model_dump_json()
    restored = RunEndedRecord.model_validate_json(raw)
    assert len(restored.data.changed_files) == 1
    assert restored.data.changed_files[0].path == "index.html"

    # Legacy record without changed_files field still validates cleanly
    legacy = RunEndedRecord.model_validate(
        {"seq": 8, "kind": "run.ended", "data": {"run_id": "r0", "at": now.isoformat(), "status": "completed"}}
    )
    assert legacy.data.changed_files == ()


def test_tracker_multi_edit_same_file_strips_duplicate_diff_headers(tmp_path: Path) -> None:
    """同一轮对同一文件多次编辑时，后续补丁的重复 ---/+++ 文件头应被剥离，保留干净的多 hunk diff。"""
    tracker = ChangedFilesTracker()
    first = "--- a/src/demo.ts\n+++ b/src/demo.ts\n@@ -1,2 +1,2 @@\n-const a = 1;\n+const a = 2;\n const b = 3;"
    second = "--- a/src/demo.ts\n+++ b/src/demo.ts\n@@ -10,2 +10,2 @@\n-const c = 4;\n+const c = 5;\n const d = 6;"
    tracker.record(str(tmp_path / "src/demo.ts"), cwd=tmp_path, additions=1, deletions=1, patch=first)
    tracker.record(str(tmp_path / "src/demo.ts"), cwd=tmp_path, additions=1, deletions=1, patch=second)

    snap = tracker.snapshot()
    assert len(snap) == 1
    patch = snap[0].patch or ""
    assert patch.count("--- a/src/demo.ts") == 1
    assert patch.count("+++ b/src/demo.ts") == 1
    assert "@@ -1,2 +1,2 @@" in patch
    assert "@@ -10,2 +10,2 @@" in patch
    assert snap[0].additions == 2
    assert snap[0].deletions == 2


def test_claude_multi_tool_result_frame_ignores_read_block(tmp_path: Path) -> None:
    """单条 user 帧同时包含 Read 与 Edit 两个 tool_result 时，仅 Edit 可消费顶层 structuredPatch。"""
    req = _make_request(tmp_path)
    state = SubprocessStreamState()
    redactor = SecretRedactor()

    def _redact_out(_name: str, payload: Any) -> Any:
        return payload

    translate_claude_ndjson_event(
        {
            "type": "assistant",
            "message": {
                "content": [
                    {
                        "type": "tool_use",
                        "id": "tu_read",
                        "name": "Read",
                        "input": {"file_path": str(tmp_path / "readme.md")},
                    },
                    {
                        "type": "tool_use",
                        "id": "tu_edit",
                        "name": "Edit",
                        "input": {
                            "file_path": str(tmp_path / "app.py"),
                            "old_string": "x",
                            "new_string": "y",
                        },
                    },
                ]
            },
        },
        req,
        state,
        default_context_window=200_000,
        redact_output=_redact_out,
        redact_text=redactor.redact_text,
    )
    translate_claude_ndjson_event(
        {
            "type": "user",
            "message": {
                "content": [
                    {"type": "tool_result", "tool_use_id": "tu_read", "is_error": False, "content": "file content"},
                    {"type": "tool_result", "tool_use_id": "tu_edit", "is_error": False, "content": "Updated"},
                ]
            },
            "tool_use_result": {
                "filePath": str(tmp_path / "app.py"),
                "structuredPatch": [
                    {"oldStart": 1, "oldLines": 1, "newStart": 1, "newLines": 1, "lines": ["-x", "+y"]}
                ],
            },
        },
        req,
        state,
        default_context_window=200_000,
        redact_output=_redact_out,
        redact_text=redactor.redact_text,
    )

    snap = state.changed_files_snapshot()
    assert len(snap) == 1
    assert snap[0].path == "app.py"
    assert snap[0].additions == 1
    assert snap[0].deletions == 1


def test_agy_duplicate_diff_across_in_progress_and_completed_is_idempotent(tmp_path: Path) -> None:
    """AGY 同一 call_id 在 in_progress 与 completed 重复携带相同 diff 块时，增删行数不得翻倍。"""
    req = _make_request(tmp_path)
    state = SubprocessStreamState()
    redactor = SecretRedactor()

    async def _noop_respond(
        _rpc_id: object,
        _result: Any = None,
        _error: Any = None,
    ) -> bool:
        return True

    router = AgyAcpEventRouter(
        request=req,
        stream_state=state,
        run_redactor=redactor,
        span_bridge=cast(Any, _NoopSpanBridge()),
        emit=lambda _ev: None,
        respond=_noop_respond,
    )

    diff_block = {"type": "diff", "path": str(tmp_path / "dup.py"), "oldText": "a = 1\n", "newText": "a = 2\nb = 3\n"}
    router.handle_notification(
        "session/update",
        {
            "sessionId": "acp-s1",
            "update": {
                "sessionUpdate": "tool_call_update",
                "toolCallId": "agy_dup_1",
                "title": "edit_file",
                "kind": "edit",
                "status": "in_progress",
                "content": [diff_block],
            },
        },
    )
    router.handle_notification(
        "session/update",
        {
            "sessionId": "acp-s1",
            "update": {
                "sessionUpdate": "tool_call_update",
                "toolCallId": "agy_dup_1",
                "title": "edit_file",
                "kind": "edit",
                "status": "completed",
                "content": [diff_block],
            },
        },
    )

    snap = state.changed_files_snapshot()
    assert len(snap) == 1
    assert snap[0].path == "dup.py"
    assert snap[0].additions == 2
    assert snap[0].deletions == 1
