"""RetryPolicy 的错误分类、预算与退避。"""

import httpx
import pytest
from pydantic_ai.exceptions import ModelAPIError, ModelHTTPError, UnexpectedModelBehavior

from ello_server.errors import ErrorCode
from ello_server.models import RetryPolicy, classify_model_error, is_model_error


class SdkStatusError(Exception):
    """模拟流中途抛出、未被 pydantic_ai 包装的 SDK 状态错误。"""

    def __init__(self, status_code: int, headers: dict[str, str] | None = None) -> None:
        super().__init__("sdk")
        self.status_code = status_code
        self.response = httpx.Response(status_code, headers=headers or {})


class APIConnectionError(Exception):
    """与 SDK 同名的连接错误。"""


@pytest.mark.parametrize(
    "error",
    [
        ModelHTTPError(503, "m"),
        ModelHTTPError(429, "m"),
        ModelHTTPError(408, "m"),
        ModelAPIError("m", "connection reset"),
        UnexpectedModelBehavior("stream ended early"),
        httpx.ReadTimeout("slow"),
        SdkStatusError(529),
        APIConnectionError(),
    ],
)
def test_transient_errors_are_retried(error: Exception) -> None:
    assert is_model_error(error)
    assert RetryPolicy().delay(error, attempt=1, streamed=False) is not None


@pytest.mark.parametrize("error", [ModelHTTPError(401, "m"), ModelHTTPError(400, "m"), SdkStatusError(403)])
def test_client_and_auth_errors_are_not_retried(error: Exception) -> None:
    assert RetryPolicy().delay(error, attempt=1, streamed=False) is None


def test_budgets_are_separate_for_request_and_stream_failures() -> None:
    policy = RetryPolicy(request_max_retries=1, stream_max_retries=2)
    error = ModelHTTPError(503, "m")
    assert policy.delay(error, attempt=1, streamed=False) is not None
    assert policy.delay(error, attempt=2, streamed=False) is None
    assert policy.delay(error, attempt=2, streamed=True) is not None
    assert policy.delay(error, attempt=3, streamed=True) is None


def test_backoff_is_bounded_and_retry_after_is_honoured() -> None:
    policy = RetryPolicy(max_delay_ms=2000)
    for attempt in range(1, 4):
        delay = policy.delay(ModelHTTPError(503, "m"), attempt=attempt, streamed=False)
        assert delay is not None and 0 < delay <= 2
    wrapped = ModelHTTPError(429, "m")
    wrapped.__cause__ = SdkStatusError(429, {"retry-after": "1.5"})
    assert policy.delay(wrapped, attempt=1, streamed=False) == 1.5
    assert policy.delay(SdkStatusError(429, {"retry-after-ms": "250"}), attempt=1, streamed=False) == 0.25
    assert policy.delay(SdkStatusError(429, {"retry-after": "60"}), attempt=1, streamed=False) is None


def test_final_errors_map_to_safe_codes() -> None:
    assert classify_model_error(ModelHTTPError(401, "m")).code == ErrorCode.MODEL_AUTH_ERROR
    assert classify_model_error(ModelHTTPError(429, "m")).code == ErrorCode.MODEL_RATE_LIMITED
    assert classify_model_error(httpx.ReadTimeout("slow")).code == ErrorCode.MODEL_TIMEOUT
    assert classify_model_error(ModelHTTPError(500, "m", "secret body")).code == ErrorCode.MODEL_PROVIDER_ERROR
    assert "secret" not in classify_model_error(ModelHTTPError(500, "m", "secret body")).message


def test_bugs_are_not_model_errors() -> None:
    assert not is_model_error(KeyError("bug"))
