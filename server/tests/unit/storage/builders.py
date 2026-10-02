"""存储测试的记录构造。"""

from datetime import UTC, datetime, timedelta

from pydantic_ai.messages import ModelRequest, ModelResponse, TextPart, ToolCallPart, ToolReturnPart, UserPromptPart
from pydantic_ai.usage import RequestUsage

from ello_server.agent import INPUT_ID_METADATA
from ello_server.session import SessionHeader
from ello_server.session.store import new_session_id

AT = datetime(2026, 10, 1, 12, 0, tzinfo=UTC)


def header(at: datetime = AT, *, cwd: str = "/work", agent: str = "ello") -> SessionHeader:
    """一个以 at 为创建时间的头记录。"""
    return SessionHeader(id=new_session_id(at), created_at=at, cwd=cwd, agent=agent, model="primary")


def later(seconds: float) -> datetime:
    """AT 之后若干秒。"""
    return AT + timedelta(seconds=seconds)


def response(text: str = "ok", *, input_tokens: int = 10, output_tokens: int = 5) -> ModelResponse:
    """带 usage 的文本响应。"""
    usage = RequestUsage(input_tokens=input_tokens, output_tokens=output_tokens)
    return ModelResponse(parts=[TextPart(text)], usage=usage)


def tool_response(call_id: str = "c1") -> ModelResponse:
    """调用 echo 的响应。"""
    return ModelResponse(parts=[ToolCallPart("echo", {"value": "x"}, call_id)], usage=RequestUsage(input_tokens=3))


def tool_result(call_id: str = "c1") -> ModelRequest:
    """echo 的成功结果。"""
    return ModelRequest(parts=[ToolReturnPart("echo", "x", call_id)])


def delivery(*input_ids: str, text: str = "hi") -> ModelRequest:
    """带交付 id 的用户请求。"""
    return ModelRequest(parts=[UserPromptPart(text)], metadata={INPUT_ID_METADATA: list(input_ids)})
