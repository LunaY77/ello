"""RetryPolicy 的错误分类、预算与退避。"""

import httpx
import pytest
from litellm import exceptions as litellm

from ello_agent.errors import ErrorCode
from ello_agent.models import IncompleteResponseError, RetryPolicy, classify_model_error, is_model_error


class SdkStatusError(Exception):
    """模拟流中途抛出、未经 LiteLLM 映射的 SDK 状态错误。"""

    def __init__(self, status_code: int, headers: dict[str, str] | None = None) -> None:
        super().__init__("sdk")
        self.status_code = status_code
        self.response = httpx.Response(status_code, headers=headers or {})


class APIConnectionError(Exception):
    """与 SDK 同名的连接错误。"""


def unavailable() -> Exception:
    return litellm.ServiceUnavailableError("down", "openai", "m")


@pytest.mark.parametrize(
    "error",
    [
        unavailable(),
        litellm.RateLimitError("slow down", "openai", "m"),
        litellm.Timeout("slow", "m", "openai"),
        litellm.APIConnectionError("connection reset", "openai", "m"),
        litellm.InternalServerError("boom", "openai", "m"),
        IncompleteResponseError("stream ended early"),
        httpx.ReadTimeout("slow"),
        SdkStatusError(529),
        APIConnectionError(),
    ],
)
def test_transient_errors_are_retried(error: Exception) -> None:
    assert is_model_error(error)
    assert RetryPolicy().delay(error, attempt=1, streamed=False) is not None


@pytest.mark.parametrize(
    "error",
    [
        litellm.AuthenticationError("bad key", "openai", "m"),
        litellm.BadRequestError("bad", "m", "openai"),
        SdkStatusError(403),
    ],
)
def test_client_and_auth_errors_are_not_retried(error: Exception) -> None:
    assert RetryPolicy().delay(error, attempt=1, streamed=False) is None


def test_budgets_are_separate_for_request_and_stream_failures() -> None:
    policy = RetryPolicy(request_max_retries=1, stream_max_retries=2)
    error = unavailable()
    assert policy.delay(error, attempt=1, streamed=False) is not None
    assert policy.delay(error, attempt=2, streamed=False) is None
    assert policy.delay(error, attempt=2, streamed=True) is not None
    assert policy.delay(error, attempt=3, streamed=True) is None


def test_backoff_is_bounded_and_retry_after_is_honoured() -> None:
    policy = RetryPolicy(max_delay_ms=2000)
    for attempt in range(1, 4):
        delay = policy.delay(unavailable(), attempt=attempt, streamed=False)
        assert delay is not None and 0 < delay <= 2
    wrapped = litellm.RateLimitError("slow down", "openai", "m")
    wrapped.__cause__ = SdkStatusError(429, {"retry-after": "1.5"})
    assert policy.delay(wrapped, attempt=1, streamed=False) == 1.5
    assert policy.delay(SdkStatusError(429, {"retry-after-ms": "250"}), attempt=1, streamed=False) == 0.25
    assert policy.delay(SdkStatusError(429, {"retry-after": "60"}), attempt=1, streamed=False) is None


def test_final_errors_map_to_safe_codes() -> None:
    assert classify_model_error(litellm.AuthenticationError("k", "openai", "m")).code == ErrorCode.MODEL_AUTH_ERROR
    assert classify_model_error(litellm.RateLimitError("r", "openai", "m")).code == ErrorCode.MODEL_RATE_LIMITED
    assert classify_model_error(httpx.ReadTimeout("slow")).code == ErrorCode.MODEL_TIMEOUT
    secret = litellm.InternalServerError("secret body", "openai", "m")
    assert classify_model_error(secret).code == ErrorCode.MODEL_PROVIDER_ERROR
    assert "secret" not in classify_model_error(secret).message


def test_context_overflow_is_recognised() -> None:
    overflow = litellm.ContextWindowExceededError("too long", "m", "anthropic")
    assert classify_model_error(overflow).code == ErrorCode.CONTEXT_OVERFLOW
    unmapped = litellm.BadRequestError("prompt is too long: 210000 tokens", "m", "openai")
    assert classify_model_error(unmapped).code == ErrorCode.CONTEXT_OVERFLOW


def test_bugs_are_not_model_errors() -> None:
    assert not is_model_error(KeyError("bug"))
