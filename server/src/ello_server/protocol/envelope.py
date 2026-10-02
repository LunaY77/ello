"""JSON-RPC 2.0 envelope 与帧大小常量。每个 WebSocket 文本帧是一条完整的消息。"""

from typing import Literal

from pydantic import BaseModel, ConfigDict, JsonValue

from ello_server.errors import ErrorInfo

MAX_INBOUND_FRAME = 32 * 1024 * 1024
"""Server 接受的单帧上限：一条含多张图片（base64 后各约 5 MB）的输入能完整通过。"""

EXPORT_MAX_BYTES = 64 * 1024 * 1024
MAX_OUTBOUND_FRAME = 2 * EXPORT_MAX_BYTES + 1024 * 1024
"""Server 发出的单帧上限，也是 Client 必须接受的上限。"""

READ_PAGE_BYTES = 16 * 1024 * 1024
"""session.read 一页记录的 JSON 字节上限。"""


class ProtocolModel(BaseModel):
    """禁止传输对象携带未声明字段；带默认值的字段在 serialization schema 中同样必填。"""

    model_config = ConfigDict(extra="forbid", json_schema_serialization_defaults_required=True)


class Request(ProtocolModel):
    """Client 发来的请求；params 省略等于 {}，按方法表的 params 模型校验。"""

    jsonrpc: Literal["2.0"]
    id: str | int
    method: str
    params: dict[str, JsonValue] = {}


class Response(ProtocolModel):
    """成功响应；result 按方法表的 result 类型编码。"""

    jsonrpc: Literal["2.0"] = "2.0"
    id: str | int
    result: JsonValue


class ErrorResponse(ProtocolModel):
    """错误响应；请求无法解析出 id 时为 null。"""

    jsonrpc: Literal["2.0"] = "2.0"
    id: str | int | None
    error: ErrorInfo


class Notification(ProtocolModel):
    """Server 发出的通知；params 按通知表的 payload 类型编码。"""

    jsonrpc: Literal["2.0"] = "2.0"
    method: str
    params: JsonValue


class EmptyResult(ProtocolModel):
    """没有内容的结果 `{}`。"""
