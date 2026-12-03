"""core/errors.py 单一领域异常树与统一错误信封单元测试。"""

from __future__ import annotations

from ello.core.errors import (
    ConflictError,
    DomainError,
    DomainErrorCode,
    ForbiddenError,
    InvalidRequestError,
    PayloadTooLargeError,
    RateLimitedError,
    ResourceNotFoundError,
    ServerDrainingError,
    ServiceUnavailableError,
    UnauthorizedError,
)
from ello_agent.errors import ElloError


class _CustomDomainError(DomainError):
    error_code = "CUSTOM_DOMAIN_CODE"
    http_status = 422
    retryable = False
    default_message = "Custom domain validation failed."


def test_standard_domain_error_subclasses_and_envelopes() -> None:
    cases: list[tuple[DomainError, str, int, bool]] = [
        (InvalidRequestError("bad input"), DomainErrorCode.INVALID_REQUEST.value, 400, False),
        (UnauthorizedError(), DomainErrorCode.UNAUTHORIZED.value, 401, False),
        (UnauthorizedError(missing=True), DomainErrorCode.MISSING_AUTH.value, 401, False),
        (ForbiddenError(), DomainErrorCode.FORBIDDEN.value, 403, False),
        (ResourceNotFoundError(entity="bot", entity_id="bot_1"), DomainErrorCode.RESOURCE_NOT_FOUND.value, 404, False),
        (ConflictError("already exists"), DomainErrorCode.CONFLICT.value, 409, False),
        (PayloadTooLargeError(), DomainErrorCode.PAYLOAD_TOO_LARGE.value, 413, False),
        (RateLimitedError(details={"retry_after_ms": 1500}), DomainErrorCode.RATE_LIMITED.value, 429, True),
        (ServiceUnavailableError(), DomainErrorCode.SERVICE_UNAVAILABLE.value, 503, True),
        (ServerDrainingError(), DomainErrorCode.SERVER_DRAINING.value, 503, True),
    ]

    for err, expected_code, expected_status, expected_retryable in cases:
        assert isinstance(err, ElloError)
        assert isinstance(err, DomainError)
        assert err.public_code == expected_code
        assert err.http_status == expected_status
        assert err.retryable is expected_retryable
        envelope = err.to_envelope()
        assert envelope["error"]["code"] == expected_code
        assert envelope["error"]["retryable"] is expected_retryable
        assert envelope["error"]["message"] == err.message


def test_custom_domain_error_inherits_envelope_without_override() -> None:
    err = _CustomDomainError(details={"field": "name"})
    assert err.public_code == "CUSTOM_DOMAIN_CODE"
    assert err.http_status == 422
    assert err.to_envelope() == {
        "error": {
            "code": "CUSTOM_DOMAIN_CODE",
            "message": "Custom domain validation failed.",
            "retryable": False,
            "details": {"field": "name"},
        }
    }

    ad_hoc = DomainError("custom", code="DYNAMIC_CODE", http_status=418, retryable=True, details={"k": 1})
    assert ad_hoc.public_code == "DYNAMIC_CODE"
    assert ad_hoc.http_status == 418
    assert ad_hoc.retryable is True
    assert ad_hoc.to_envelope()["error"]["details"] == {"k": 1}
