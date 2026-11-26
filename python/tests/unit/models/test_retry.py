"""RetryPolicy 的错误分类、预算与退避。"""

import httpx
import pytest

from ello_agent.errors import ErrorCode
from ello_agent.models import IncompleteResponseError, RetryPolicy, classify_model_error, is_model_error
from tests.support import status_error


class SdkStatusError(Exception):
    """模拟流中途抛出、流式 SDK 状态错误。"""

    def __init__(self, status_code: int, headers: dict[str, str] | None = None) -> None:
        super().__init__("sdk")
        self.status_code = status_code
        self.response = httpx.Response(status_code, headers=headers or {})


class APIConnectionError(Exception):
    """与 SDK 同名的连接错误。"""


def unavailable() -> Exception:
    return status_error(503, "down")


@pytest.mark.parametrize(
    "error",
    [
        unavailable(),
        status_error(429, "slow down"),
        httpx.ReadTimeout("slow"),
        httpx.ConnectError("connection reset"),
        status_error(500, "boom"),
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
        status_error(401, "bad key"),
        status_error(400, "bad"),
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
    wrapped = status_error(429, "slow down")
    wrapped.__cause__ = SdkStatusError(429, {"retry-after": "1.5"})
    assert policy.delay(wrapped, attempt=1, streamed=False) == 1.5
    assert policy.delay(SdkStatusError(429, {"retry-after-ms": "250"}), attempt=1, streamed=False) == 0.25
    assert policy.delay(SdkStatusError(429, {"retry-after": "60"}), attempt=1, streamed=False) is None


def test_final_errors_map_to_safe_codes() -> None:
    assert classify_model_error(status_error(401, "k")).code == ErrorCode.MODEL_AUTH_ERROR
    assert classify_model_error(status_error(429, "r")).code == ErrorCode.MODEL_RATE_LIMITED
    assert classify_model_error(httpx.ReadTimeout("slow")).code == ErrorCode.MODEL_TIMEOUT
    secret = status_error(500, "secret body")
    assert classify_model_error(secret).code == ErrorCode.MODEL_PROVIDER_ERROR
    assert "secret" not in classify_model_error(secret).message


def test_context_overflow_is_recognised() -> None:
    overflow = status_error(400, "context_length_exceeded")
    assert classify_model_error(overflow).code == ErrorCode.CONTEXT_OVERFLOW
    unmapped = status_error(400, "prompt is too long: 210000 tokens")
    assert classify_model_error(unmapped).code == ErrorCode.CONTEXT_OVERFLOW


def test_bugs_are_not_model_errors() -> None:
    assert not is_model_error(KeyError("bug"))


def test_api_timeout_and_408_classify_as_timeout_and_preserve_cause() -> None:
    from openai import APITimeoutError

    api_timeout = APITimeoutError(request=httpx.Request("POST", "https://example.invalid/v1/responses"))
    classified = classify_model_error(api_timeout)
    assert classified.code == ErrorCode.MODEL_TIMEOUT
    assert classified.__cause__ is api_timeout

    http_408 = status_error(408, "request timeout")
    classified_408 = classify_model_error(http_408)
    assert classified_408.code == ErrorCode.MODEL_TIMEOUT
    assert classified_408.__cause__ is http_408


def test_naive_http_date_retry_after_does_not_crash() -> None:
    policy = RetryPolicy(max_delay_ms=60_000)
    err = SdkStatusError(429, {"retry-after": "Wed, 21 Oct 2015 07:28:00"})
    assert policy.delay(err, attempt=1, streamed=False) == 0.0
