"""export_markdown 与 export_jsonl：渲染规则与去掉 provider 内部元数据。"""

from datetime import UTC, datetime

from pydantic_ai.messages import (
    BinaryContent,
    ModelRequest,
    ModelResponse,
    RetryPromptPart,
    TextPart,
    ThinkingPart,
    ToolCallPart,
    ToolReturnPart,
    UserPromptPart,
)
from pydantic_ai.usage import RequestUsage

from ello_server.agent import Checkpoint
from ello_server.agent.tools import BUILTIN_TOOLS, ToolRegistry
from ello_server.errors import ErrorCode
from ello_server.session import (
    CompactionRecord,
    HeaderRecord,
    MessageRecord,
    RunEndedData,
    RunEndedRecord,
    SessionHeader,
    SessionRecord,
    SessionUpdatedData,
    SessionUpdatedRecord,
    export_jsonl,
    export_markdown,
)
from ello_server.session.records import RECORD

AT = datetime(2026, 1, 1, tzinfo=UTC)
TOOLS = ToolRegistry(BUILTIN_TOOLS)
READ_OUTPUT = {"path": "/work/a.py", "start_line": 1, "num_lines": 3, "total_lines": 3, "media_type": None, "size": 9}


def fixture() -> list[SessionRecord]:
    header = SessionHeader(id="s1", created_at=AT, cwd="/work", agent="ello", model="fast")
    records: list[SessionRecord] = [HeaderRecord(seq=0, data=header)]

    def add(record_type: type, data: object) -> None:
        records.append(record_type(seq=len(records), data=data))

    add(SessionUpdatedRecord, SessionUpdatedData(at=AT, model="fast", title="Fix login"))
    add(
        MessageRecord,
        ModelRequest(parts=[UserPromptPart(["Look at this", BinaryContent(b"png", media_type="image/png")])]),
    )
    add(
        MessageRecord,
        ModelResponse(
            parts=[
                ThinkingPart("secret plan", signature="sig", provider_details={"x": 1}),
                TextPart("Let me check.", id="t1"),
                ToolCallPart("read", {"file_path": "/work/a.py"}, "c1"),
                ToolCallPart("bash", {"command": "pytest -q\nmore"}, "c2"),
                ToolCallPart("edit", {"oops": 1}, "c3"),
                ToolCallPart("mystery", {}, "c4"),
            ],
            usage=RequestUsage(input_tokens=10),
            provider_response_id="resp-1",
            provider_details={"y": 2},
        ),
    )
    add(
        MessageRecord,
        ModelRequest(
            parts=[
                ToolReturnPart("read", "a\nb\nc", "c1", metadata=READ_OUTPUT),
                ToolReturnPart("bash", {"code": "B2101", "message": "exit code 1"}, "c2", outcome="failed"),
                RetryPromptPart("bad args", tool_name="edit", tool_call_id="c3"),
            ]
        ),
    )
    add(MessageRecord, ModelResponse(parts=[TextPart("Tests fail.")]))
    add(
        CompactionRecord,
        Checkpoint(summary="hidden summary", first_kept=1, read_files=(), modified_files=(), tokens_before=100),
    )
    add(
        RunEndedRecord,
        RunEndedData(run_id="r", at=AT, status="failed", error_code=ErrorCode("C1003"), error_message="Rate limited"),
    )
    add(SessionUpdatedRecord, SessionUpdatedData(at=AT, model="slow", title="Fix login"))
    add(MessageRecord, ModelRequest(parts=[UserPromptPart("Try again")]))
    return records


EXPECTED = """# Fix login

- Session: s1
- Directory: /work
- Agent: ello
- Model: slow
- Created: 2026-01-01T00:00:00Z

## User

Look at this

[image: image/png]

## Assistant

Let me check.

- `Read a.py` → 3 lines
- `Bash pytest -q more` → failed: exit code 1
- `edit` → invalid call
- `mystery` → no result

Tests fail.

---
*Earlier messages were compacted.*

> Run failed (C1003): Rate limited

*Model switched to slow.*

## User

Try again
"""


def test_markdown_renders_the_conversation_without_thinking_or_summaries() -> None:
    assert export_markdown(fixture(), tools=TOOLS) == EXPECTED


def test_markdown_of_an_untitled_header_only_session_uses_the_id() -> None:
    header = SessionHeader(id="s2", created_at=AT, cwd="/gone", agent="ello", model="fast")
    assert export_markdown([HeaderRecord(seq=0, data=header)], tools=TOOLS).startswith("# s2\n\n- Session: s2\n")


def test_jsonl_keeps_every_record_but_drops_provider_internals() -> None:
    records = fixture()
    text = export_jsonl(records)
    lines = text.splitlines()
    assert [RECORD.validate_json(line).seq for line in lines] == [r.seq for r in records]
    for secret in ("signature", "provider_details", "provider_response_id", "vendor_metadata", '"id":"t1"'):
        assert secret not in text, secret
    assert '"usage"' in text and "cG5n" in text  # base64("png")
