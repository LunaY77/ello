"""定义 Server 共享的错误码、对外安全异常与错误对象。"""

from enum import StrEnum, unique
from typing import Self

from pydantic import BaseModel, ConfigDict, JsonValue


@unique
class ErrorCode(StrEnum):
    """对 Client、日志和监控稳定的五位错误码：A 通用、B Ello 业务、C 外部系统。"""

    SYSTEM_ERROR = "A0001"
    PARAM_ERROR = "A0002"
    MISSING_PARAMETER = "A0003"
    INVALID_PARAMETER = "A0004"
    UNAUTHORIZED = "A0005"
    FORBIDDEN = "A0006"
    NOT_FOUND = "A0007"
    TOKEN_EXPIRED = "A0008"
    TOKEN_INVALID = "A0009"
    PROTOCOL_UNSUPPORTED = "A0010"
    METHOD_NOT_FOUND = "A0011"
    SESSION_NOT_FOUND = "B2001"
    RUN_BUSY = "B2002"
    RUN_CANCELLED = "B2003"
    RUN_TIMEOUT = "B2004"
    RUN_LIMIT = "B2005"
    CONTEXT_OVERFLOW = "B2006"
    SESSION_INVALID = "B2007"
    COMPACTION_FAILED = "B2008"
    SESSION_LOCKED = "B2009"
    IMAGE_INPUT_UNSUPPORTED = "B2010"
    SERVER_DRAINING = "B2011"
    SERVER_BUSY = "B2012"
    REQUEST_NOT_PENDING = "B2013"
    TOOL_EXECUTION_FAILED = "B2101"
    TOOL_TIMEOUT = "B2102"
    TOOL_RETRY_EXHAUSTED = "B2103"
    TASK_FAILED = "B2201"
    TASK_CANCELLED = "B2202"
    TASK_UNCERTAIN = "B2203"
    MEMORY_NOT_FOUND = "B2301"
    MEMORY_CONFLICT = "B2302"
    MEMORY_INVALID = "B2303"
    MEMORY_LIMIT = "B2304"
    MODEL_PROVIDER_ERROR = "C1001"
    MODEL_AUTH_ERROR = "C1002"
    MODEL_RATE_LIMITED = "C1003"
    MODEL_TIMEOUT = "C1004"


class ElloError(Exception):
    """携带稳定错误码和可以直接展示给调用方的文案。"""

    code: ErrorCode = ErrorCode.SYSTEM_ERROR
    default_message: str = "Internal server error"

    def __init__(self, message: str | None = None, *, data: JsonValue = None) -> None:
        super().__init__(message or self.default_message)
        self.data = data

    @property
    def message(self) -> str:
        """对外展示的安全文案。"""
        return str(self)


class InternalError(ElloError):
    """隐藏未知故障细节；根因只通过异常链留在服务端日志中。"""

    def __init__(self, cause: BaseException | None = None) -> None:
        super().__init__()
        self.__cause__ = cause


class RunBusyError(ElloError):
    """同一 Agent 已有活动运行。"""

    code = ErrorCode.RUN_BUSY
    default_message = "Agent already has an active run"


class RunCancelledError(ElloError):
    """运行被调用方取消。"""

    code = ErrorCode.RUN_CANCELLED
    default_message = "Agent run cancelled"


class RunTimeoutError(ElloError):
    """运行超过 max_runtime。"""

    code = ErrorCode.RUN_TIMEOUT
    default_message = "Agent run timed out"


class RunLimitError(ElloError):
    """运行用完 max_turns。"""

    code = ErrorCode.RUN_LIMIT
    default_message = "Agent exceeded max_turns"


class ContextOverflowError(ElloError):
    """上下文超出模型窗口，且 compaction 后仍无法发出请求。"""

    code = ErrorCode.CONTEXT_OVERFLOW
    default_message = "Context exceeds the model context window"


class CompactionError(ElloError):
    """Compaction 没有可压缩的内容，或模型没有给出摘要文本。"""

    code = ErrorCode.COMPACTION_FAILED
    default_message = "Context compaction failed"


class SessionNotFoundError(ElloError):
    """找不到指定 ID 的会话。"""

    code = ErrorCode.SESSION_NOT_FOUND
    default_message = "Session not found"


class SessionInvalidError(ElloError):
    """会话文件缺少头记录、版本不受支持或中间记录损坏。"""

    code = ErrorCode.SESSION_INVALID
    default_message = "Session file is invalid"


class SessionLockedError(ElloError):
    """会话已被另一个写入者（另一个进程中的 Session）占用。"""

    code = ErrorCode.SESSION_LOCKED
    default_message = "Session is in use by another writer"


class ParamError(ElloError):
    """请求参数未通过校验（JSON 形态、字段约束）；文案给出第一条错误的位置与原因。"""

    code = ErrorCode.PARAM_ERROR
    default_message = "Invalid params"


class MissingParameterError(ElloError):
    """缺少必要参数。"""

    code = ErrorCode.MISSING_PARAMETER
    default_message = "Missing parameter"


class UnauthorizedError(ElloError):
    """连接未认证：远端连接缺少 token，或握手完成前收到其他方法。"""

    code = ErrorCode.UNAUTHORIZED
    default_message = "Unauthorized"


class ForbiddenError(ElloError):
    """调用方无权执行该操作，例如远端连接调用只对本机开放的方法。"""

    code = ErrorCode.FORBIDDEN
    default_message = "Forbidden"


class TokenExpiredError(ElloError):
    """远端连接的 token 已过期。"""

    code = ErrorCode.TOKEN_EXPIRED
    default_message = "Token expired"


class TokenInvalidError(ElloError):
    """远端连接的 token 无效。"""

    code = ErrorCode.TOKEN_INVALID
    default_message = "Token invalid"


class ProtocolUnsupportedError(ElloError):
    """握手的协议版本不受支持；data 带 Server 的协议版本与 Server 版本。"""

    code = ErrorCode.PROTOCOL_UNSUPPORTED
    default_message = "Protocol version is not supported"


class MethodNotFoundError(ElloError):
    """JSON-RPC 方法不存在。"""

    code = ErrorCode.METHOD_NOT_FOUND
    default_message = "Method not found"


class RequestNotPendingError(ElloError):
    """回答的请求不在挂起中：从未存在、已被回答，或已随运行取消。"""

    code = ErrorCode.REQUEST_NOT_PENDING
    default_message = "This question is no longer waiting for an answer"


class ServerBusyError(ElloError):
    """有活动运行，停止请求未指定 drain 或 force；data 列出活动会话。"""

    code = ErrorCode.SERVER_BUSY
    default_message = "Sessions are still running; stop them first or shut down with drain or force."


class InvalidParameterError(ElloError):
    """调用参数非法：例如同一输入 id 用于不同的输入、会话标题为空或过长。"""

    code = ErrorCode.INVALID_PARAMETER
    default_message = "Invalid parameter"


class ServerDrainingError(ElloError):
    """Server 正在停止，不接受新的会话或运行。"""

    code = ErrorCode.SERVER_DRAINING
    default_message = "The server is shutting down; try again after it restarts."


class InvalidInputError(ElloError):
    """用户输入的格式非法：不支持的内容类型、图片格式或超过体积上限、空序列。"""

    code = ErrorCode.INVALID_PARAMETER
    default_message = "User input is invalid"


class ImageInputUnsupportedError(ElloError):
    """输入含图片，而当前模型不接受图片。"""

    code = ErrorCode.IMAGE_INPUT_UNSUPPORTED
    default_message = (
        "The current model does not accept image input. Remove the images or switch to a model that supports them."
    )


class ToolError(ElloError):
    """工具业务失败；错误作为失败结果交还模型，由模型决定下一步。"""

    code = ErrorCode.TOOL_EXECUTION_FAILED
    default_message = "Tool execution failed"


class ToolTimeoutError(ToolError):
    """单次工具调用超过工具自身期限。"""

    code = ErrorCode.TOOL_TIMEOUT
    default_message = "Tool execution timed out"


class MemoryNotFoundError(ToolError):
    """记忆不存在、名称不合法，或限定到其他项目。"""

    code = ErrorCode.MEMORY_NOT_FOUND
    default_message = "Memory does not exist"


class MemoryConflictError(ToolError):
    """`expected_revision` 与当前 revision 不一致，或创建时目标已存在。"""

    code = ErrorCode.MEMORY_CONFLICT
    default_message = "Memory has changed"


class MemoryInvalidError(ToolError):
    """记忆文件存在但格式不合法。"""

    code = ErrorCode.MEMORY_INVALID
    default_message = "Memory file is invalid"


class MemoryLimitError(ToolError):
    """创建后会超过记忆数量上限。"""

    code = ErrorCode.MEMORY_LIMIT
    default_message = "Memory is full"


class ToolRetryExhaustedError(ElloError):
    """模型连续多次无法给出有效的工具调用。"""

    code = ErrorCode.TOOL_RETRY_EXHAUSTED
    default_message = "Model repeatedly produced invalid tool calls"


class ModelConfigError(ElloError):
    """模型引用无法解析，或模型档案配置不完整。"""

    code = ErrorCode.INVALID_PARAMETER
    default_message = "Model configuration is invalid"


class ModelProviderError(ElloError):
    """模型 provider 请求失败。"""

    code = ErrorCode.MODEL_PROVIDER_ERROR
    default_message = "Model request failed"


class ModelAuthError(ModelProviderError):
    """模型 provider 拒绝了凭据。"""

    code = ErrorCode.MODEL_AUTH_ERROR
    default_message = "Model authentication failed"


class ModelRateLimitedError(ModelProviderError):
    """模型 provider 限流，且重试预算内无法恢复。"""

    code = ErrorCode.MODEL_RATE_LIMITED
    default_message = "Model provider rate limited"


class ModelTimeoutError(ModelProviderError):
    """模型请求超时。"""

    code = ErrorCode.MODEL_TIMEOUT
    default_message = "Model request timed out"


__all__ = [
    "CompactionError",
    "ContextOverflowError",
    "ElloError",
    "ErrorCode",
    "ImageInputUnsupportedError",
    "InternalError",
    "InvalidInputError",
    "MemoryConflictError",
    "MemoryInvalidError",
    "MemoryLimitError",
    "MemoryNotFoundError",
    "ModelAuthError",
    "ModelConfigError",
    "ModelProviderError",
    "ModelRateLimitedError",
    "ModelTimeoutError",
    "RunBusyError",
    "RunCancelledError",
    "RunLimitError",
    "RunTimeoutError",
    "SessionInvalidError",
    "SessionLockedError",
    "SessionNotFoundError",
    "ToolError",
    "ToolRetryExhaustedError",
    "ToolTimeoutError",
]


class ErrorInfo(BaseModel):
    """对外的错误对象：错误码、安全文案与可选的结构化数据；Client 只按 code 与 data 分支。"""

    model_config = ConfigDict(frozen=True, extra="forbid", json_schema_serialization_defaults_required=True)

    code: ErrorCode
    message: str
    data: JsonValue = None

    @classmethod
    def of(cls, error: ElloError) -> Self:
        """由 ElloError 构造：错误码、安全文案与结构化数据。"""
        return cls(code=error.code, message=error.message, data=error.data)
