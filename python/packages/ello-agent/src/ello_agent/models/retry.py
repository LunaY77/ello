"""模型请求的错误分类和重试策略。"""

import secrets
from collections.abc import Iterator
from datetime import UTC, datetime
from email.utils import parsedate_to_datetime

import httpx
from openai import APITimeoutError, OpenAIError
from pydantic import BaseModel, ConfigDict, Field

from ello_agent.errors import (
    ContextOverflowError,
    ElloError,
    ModelAuthError,
    ModelProviderError,
    ModelRateLimitedError,
    ModelTimeoutError,
)

_RETRYABLE_STATUS = frozenset({408, 409, 429})
_AUTH_STATUS = frozenset({401, 403})
_CONNECTION_ERRORS = frozenset({"APIConnectionError", "APITimeoutError"})
_BASE_DELAY = 0.5
_OVERFLOW_STATUS = frozenset({400, 413, 422})
_OVERFLOW_PATTERNS = (
    "prompt is too long",
    "context_length_exceeded",
    "context length",
    "maximum context length",
    "context window",
    "too many tokens",
    "input is too long",
    "exceeds the context",
    "token limit",
    "reduce the length",
    "request too large",
    "exceeded model token limit",
    "input tokens exceed",
)
_JITTER_RNG = secrets.SystemRandom()


class IncompleteResponseError(Exception):
    """流正常结束却没有给出可用的响应（没有任何增量）；按瞬时错误重试。"""


class ResponseFailedError(Exception):
    """SSE 流内上游返回 `response.failed` / `error` 事件，携带错误码与原始文案。"""

    def __init__(
        self,
        message: str,
        *,
        code: str | None = None,
        error_type: str | None = None,
        status_code: int | None = None,
    ) -> None:
        super().__init__(message)
        self.code = code
        self.error_type = error_type
        self.status_code = status_code
        self.body = {"code": code, "type": error_type, "message": message}


class RetryPolicy(BaseModel):
    """`config.toml` 的 `[model_retry]` 段；两类预算都是首次请求之外的额外重试次数。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    request_max_retries: int = Field(default=5, ge=0)
    stream_max_retries: int = Field(default=3, ge=0)
    max_delay_ms: int = Field(default=75_000, gt=0)

    def delay(self, error: BaseException, *, attempt: int, streamed: bool) -> float | None:
        """返回第 `attempt` 次重试前应等待的秒数；不应重试时返回 None。

        Args:
            error: 本次请求失败的异常。
            attempt: 即将进行的重试序号，从 1 开始，按请求/流两类分别计数。
            streamed: 失败发生前是否已收到流式事件。
        """
        budget = self.stream_max_retries if streamed else self.request_max_retries
        if attempt > budget or not is_retryable(error):
            return None
        max_delay = self.max_delay_ms / 1000
        suggested = _retry_after(error)
        if suggested is not None:
            # 服务端要求的等待超过上限时直接失败，不让运行无限挂起。
            return suggested if suggested <= max_delay else None
        return min(max_delay, _BASE_DELAY * 2 ** (attempt - 1)) * _JITTER_RNG.uniform(0.5, 1.0)


def is_model_error(error: BaseException) -> bool:
    """判断异常是否来自模型请求本身，而不是 Ello 自身的缺陷。"""
    return any(
        isinstance(item, (OpenAIError, httpx.HTTPError, TimeoutError, IncompleteResponseError, ResponseFailedError))
        or _status(item) is not None
        or _is_connection_error(item)
        for item in _chain(error)
    )


def is_context_overflow(error: BaseException) -> bool:
    """按上游状态码（400/413/422）或 SSE `ResponseFailedError` 识别上下文超限。"""
    for item in _chain(error):
        body = _body(item)
        if isinstance(item, ResponseFailedError) and any(pattern in body for pattern in _OVERFLOW_PATTERNS):
            return True
        if _status(item) in _OVERFLOW_STATUS and any(pattern in body for pattern in _OVERFLOW_PATTERNS):
            return True
    return False


def is_retryable(error: BaseException) -> bool:
    """瞬时错误可重试：408/409/429/5xx、网络错误、超时和未完成的流；上下文超限不可重试。"""
    if is_context_overflow(error):
        return False
    status = next((code for item in _chain(error) if (code := _status(item)) is not None), None)
    if status is not None:
        return status in _RETRYABLE_STATUS or status >= 500
    for item in _chain(error):
        if isinstance(item, ResponseFailedError):
            code = (item.code or "").lower()
            err_type = (item.error_type or "").lower()
            if code in {"rate_limit_exceeded", "server_error", "overloaded", "timeout"} or "server_error" in err_type:
                return True
            if err_type in {"invalid_request_error", "authentication_error", "permission_error"}:
                return False
            return code not in {"invalid_request_error", "authentication_error", "invalid_api_key", "permission_error"}
    return any(
        # 没有状态码的 OpenAIError 是流中途的连接失败或无法解析的响应。
        isinstance(item, (OpenAIError, httpx.TransportError, TimeoutError, IncompleteResponseError))
        or _is_connection_error(item)
        for item in _chain(error)
    )


def classify_model_error(error: BaseException) -> ElloError:
    """把最终失败的模型异常映射为对外安全的错误，并保留原始异常链。"""
    classified = _classify(error)
    classified.__cause__ = error
    return classified


def _classify(error: BaseException) -> ElloError:
    if is_context_overflow(error):
        return ContextOverflowError()
    status = next((code for item in _chain(error) if (code := _status(item)) is not None), None)
    if status in _AUTH_STATUS:
        return ModelAuthError()
    if status == 429:
        return ModelRateLimitedError()
    if status == 408 or any(
        isinstance(item, (TimeoutError, httpx.TimeoutException, APITimeoutError)) for item in _chain(error)
    ):
        return ModelTimeoutError()
    return ModelProviderError()


def _chain(error: BaseException) -> Iterator[BaseException]:
    seen: set[int] = set()
    current: BaseException | None = error
    while current is not None and id(current) not in seen:
        seen.add(id(current))
        yield current
        current = current.__cause__ or current.__context__


def _status(error: BaseException) -> int | None:
    status = getattr(error, "status_code", None)
    return status if isinstance(status, int) else None


def _body(error: BaseException) -> str:
    body = getattr(error, "body", None)
    return f"{body if body is not None else ''} {error}".lower()


def _is_connection_error(error: BaseException) -> bool:
    return any(cls.__name__ in _CONNECTION_ERRORS for cls in type(error).__mro__)


def _retry_after(error: BaseException) -> float | None:
    for item in _chain(error):
        headers = getattr(getattr(item, "response", None), "headers", None)
        if headers is None:
            continue
        if (parsed := _parse_retry_after(headers)) is not None:
            return parsed
    return None


def _parse_retry_after(headers: object) -> float | None:
    getter = getattr(headers, "get", None)
    if not callable(getter):
        return None
    millis = getter("retry-after-ms")
    if isinstance(millis, str) and (seconds := _parse_float(millis)) is not None:
        return max(0.0, seconds / 1000)
    value = getter("retry-after")
    if not isinstance(value, str):
        return None
    if (seconds := _parse_float(value)) is not None:
        return max(0.0, seconds)
    return _parse_http_date(value)


def _parse_float(value: str) -> float | None:
    try:
        return float(value)
    except ValueError:
        return None


def _parse_http_date(value: str) -> float | None:
    try:
        dt = parsedate_to_datetime(value)
    except (TypeError, ValueError):
        return None
    if dt.tzinfo is None:
        dt = dt.replace(tzinfo=UTC)
    return max(0.0, (dt - datetime.now(UTC)).total_seconds())
