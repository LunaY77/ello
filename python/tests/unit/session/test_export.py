"""export_markdown 与 export_jsonl：渲染规则与去掉 provider 内部元数据。"""

from datetime import UTC, datetime

from ello_agent import Checkpoint
from ello_agent.errors import ErrorCode
from ello_agent.images import image_part
from ello_agent.messages import Message, text_part
from ello_agent.session import (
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
from ello_agent.session.records import RECORD
from ello_agent.tools import BUILTIN_TOOLS, ToolRegistry
from tests.support import call_of
from tests.unit.storage.builders import usage

AT = datetime(2026, 1, 1, tzinfo=UTC)
TOOLS = ToolRegistry(BUILTIN_TOOLS)
READ_OUTPUT = {"path": "/work/a.py", "start_line": 1, "num_lines": 3, "total_lines": 3, "media_type": None, "size": 9}


def fixture() -> list[SessionRecord]:
    header = SessionHeader(id="s1", created_at=AT, cwd="/work", agent="ello", model="fast")
    records: list[SessionRecord] = [HeaderRecord(seq=0, data=header)]

    def add(record_type: type, data: object) -> None:
        records.append(record_type(seq=len(records), data=data))

    add(SessionUpdatedRecord, SessionUpdatedData(at=AT, model="fast", title="Fix login"))
    add(MessageRecord, Message.user([text_part("Look at this"), image_part(b"png", "image/png")]))
    calls = [
        call_of("read", {"file_path": "/work/a.py"}, "c1"),
        call_of("bash", {"command": "pytest -q\nmore"}, "c2"),
        call_of("edit", {"oops": 1}, "c3"),
        call_of("mystery", {}, "c4"),
    ]
    chat = {
        "role": "assistant",
        "content": "Let me check.",
        "reasoning_content": "secret plan",
        "thinking_blocks": [
            {"type": "thinking", "thinking": "secret plan", "signature": "sig"},
            {"type": "redacted_thinking", "data": "opaque"},
        ],
        "tool_calls": calls,
    }
    add(MessageRecord, Message(chat=chat, usage=usage(10)))
    add(MessageRecord, Message.tool("c1", "a\nb\nc", metadata=READ_OUTPUT))
    add(
        MessageRecord,
        Message.tool(
            "c2", "Error (B2101): exit code 1", outcome="failed", metadata={"code": "B2101", "message": "exit code 1"}
        ),
    )
    add(MessageRecord, Message.tool("c3", "bad args", outcome="retry"))
    add(MessageRecord, Message(chat={"role": "assistant", "content": "Tests fail."}))
    add(
        CompactionRecord,
        Checkpoint(summary="hidden summary", first_kept=1, read_files=(), modified_files=(), tokens_before=100),
    )
    add(
        RunEndedRecord,
        RunEndedData(run_id="r", at=AT, status="failed", error_code=ErrorCode("C1003"), error_message="Rate limited"),
    )
    add(SessionUpdatedRecord, SessionUpdatedData(at=AT, model="slow", title="Fix login"))
    add(MessageRecord, Message.user("Try again"))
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
    for secret in ("signature", "redacted_thinking", "opaque"):
        assert secret not in text, secret
    assert '"usage"' in text and "cG5n" in text and "secret plan" in text  # base64("png")
