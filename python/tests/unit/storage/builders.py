"""存储测试的记录构造。"""

from datetime import UTC, datetime, timedelta

from litellm import Usage

from ello_agent.messages import Message
from ello_agent.session import SessionHeader
from ello_agent.session.store import new_session_id

AT = datetime(2026, 10, 1, 12, 0, tzinfo=UTC)


def header(at: datetime = AT, *, cwd: str = "/work", agent: str = "ello") -> SessionHeader:
    """一个以 at 为创建时间的头记录。"""
    return SessionHeader(id=new_session_id(at), created_at=at, cwd=cwd, agent=agent, model="primary")


def later(seconds: float) -> datetime:
    """AT 之后若干秒。"""
    return AT + timedelta(seconds=seconds)


def usage(prompt_tokens: int = 0, completion_tokens: int = 0) -> Usage:
    """一次响应的 LiteLLM 用量。"""
    return Usage(
        prompt_tokens=prompt_tokens, completion_tokens=completion_tokens, total_tokens=prompt_tokens + completion_tokens
    )


def response(text: str = "ok", *, input_tokens: int = 10, output_tokens: int = 5) -> Message:
    """带 usage 的文本响应。"""
    return Message(chat={"role": "assistant", "content": text}, usage=usage(input_tokens, output_tokens))


def tool_response(call_id: str = "c1") -> Message:
    """调用 echo 的响应。"""
    call = {"id": call_id, "type": "function", "function": {"name": "echo", "arguments": '{"value": "x"}'}}
    return Message(chat={"role": "assistant", "content": None, "tool_calls": [call]}, usage=usage(3))


def tool_result(call_id: str = "c1") -> Message:
    """echo 的成功结果。"""
    return Message.tool(call_id, "x")


def delivery(input_id: str, text: str = "hi") -> Message:
    """一条带交付 id 的用户消息。"""
    return Message.user(text, input_id=input_id)
