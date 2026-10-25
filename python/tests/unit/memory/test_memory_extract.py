"""抽取窗口：游标之后的消息、已有记忆修改时跳过、渲染规则与预算。"""

from datetime import UTC, datetime

from ello.memory.extract import extraction_input, render_conversation, select_window
from ello_agent.messages import Message
from ello_agent.session import HeaderRecord, MessageRecord, RunEndedData, RunEndedRecord, SessionHeader

AT = datetime(2026, 10, 25, tzinfo=UTC)
HEADER = HeaderRecord(seq=0, data=SessionHeader(id="s", created_at=AT, cwd="/w", agent="ello", model="primary"))


def assistant_call(name: str, args: str, call_id: str) -> Message:
    call = {"id": call_id, "type": "function", "function": {"name": name, "arguments": args}}
    return Message(chat={"role": "assistant", "content": "", "tool_calls": [call]})


def records(*messages: Message) -> list:
    return [HEADER, *(MessageRecord(seq=i + 1, data=m) for i, m in enumerate(messages))]


def test_window_starts_at_the_cursor() -> None:
    found = records(Message.user("one"), Message.user("two"), Message.user("three"))
    found.append(RunEndedRecord(seq=4, data=RunEndedData(run_id="r", at=AT, status="completed")))

    window = select_window(found, 2)

    assert [m.text for m in window.messages] == ["two", "three"]
    assert window.end_seq == 5 and not window.wrote_memory


def test_successful_memory_write_in_window_is_detected() -> None:
    found = records(
        Message.user("remember this"),
        assistant_call("memory_write", "{}", "c1"),
        Message.tool("c1", "Created memory x (rev 1)."),
    )
    assert select_window(found, 0).wrote_memory
    failed = records(assistant_call("memory_write", "{}", "c1"), Message.tool("c1", "conflict", outcome="failed"))
    assert not select_window(failed, 0).wrote_memory
    # 调用在游标之前、结果在游标之后时同样识别
    assert select_window(found, 3).wrote_memory


def test_rendering_clips_tools_and_drops_thinking() -> None:
    image = {"type": "image_url", "image_url": {"url": "data:image/png;base64,AA"}}
    messages = [
        Message.user([{"type": "text", "text": "look"}, image]),
        Message(chat={"role": "assistant", "content": "Sure.", "reasoning_content": "secret thoughts"}),
        assistant_call("bash", '{"command": "' + "x" * 300 + '"}', "c1"),
        Message.tool("c1", "y" * 300),
    ]

    text = render_conversation(messages, 40000)

    lines = text.splitlines()
    assert lines[:2] == ["User: look", "[image]"]
    assert "[image]" in text and "secret" not in text
    assert "Assistant: Sure." in lines
    tool_call = next(line for line in lines if line.startswith("Tool call: bash("))
    assert len(tool_call) <= len("Tool call: bash()") + 200
    assert next(line for line in lines if line.startswith("Tool result: ")).endswith("…")


def test_budget_keeps_the_latest_lines() -> None:
    messages = [Message.user(f"message {i} " + "z" * 1000) for i in range(10)]
    text = render_conversation(messages, 1000)
    assert text.startswith("User: message 7") and text.splitlines()[-1].startswith("User: message 9")


def test_extraction_input_shape() -> None:
    assert extraction_input("(no memories yet)", "User: hi") == (
        "<memory-index>\n(no memories yet)\n</memory-index>\n\n<conversation>\nUser: hi\n</conversation>"
    )
