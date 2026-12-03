"""复数集合 `ello://` URI 纯函数与领域 `ElloError` 错误码单元测试。"""

from __future__ import annotations

import pytest

from ello.core.errors import (
    BotProjectForbiddenError,
    DesktopHostUnavailableError,
    DomainError,
    DomainErrorCode,
    EtagConflictError,
    HardBlockedL3Error,
    InvalidUriError,
    ModelUnavailableError,
    RevisionConflictError,
    TosViolationError,
)
from ello.core.uris import (
    ArtifactUri,
    BotMemoryUri,
    CanvasUri,
    HighlightUri,
    ProjectFileUri,
    ProjectKbUri,
    ProjectMemoryUri,
    SessionUri,
    VaultKbUri,
    artifact_uri,
    bot_memory_uri,
    canvas_uri,
    format_ello_uri,
    highlight_uri,
    parse_ello_uri,
    project_file_uri,
    project_kb_uri,
    project_memory_uri,
    session_uri,
    vault_kb_uri,
)
from ello_agent.errors import ElloError


def test_all_core_and_reserved_plural_uris_roundtrip_cleanly() -> None:
    cases = [
        (session_uri("sess_01J"), SessionUri(session_id="sess_01J", node_id=None), False),
        (session_uri("sess_01J", "nd_01K"), SessionUri(session_id="sess_01J", node_id="nd_01K"), False),
        (bot_memory_uri("bot_01J", "style/python"), BotMemoryUri(bot_id="bot_01J", topic="style/python"), False),
        (
            project_file_uri("proj_01J", "src/ello/db/uow.py"),
            ProjectFileUri(project_id="proj_01J", path="src/ello/db/uow.py"),
            False,
        ),
        (
            project_file_uri("proj_01J", "src/ello/db/uow.py", start_line=12),
            ProjectFileUri(project_id="proj_01J", path="src/ello/db/uow.py", start_line=12, end_line=None),
            False,
        ),
        (
            project_file_uri("proj_01J", "docs/架构 设计.md", start_line=10, end_line=42),
            ProjectFileUri(project_id="proj_01J", path="docs/架构 设计.md", start_line=10, end_line=42),
            False,
        ),
        (
            project_memory_uri("proj_01J", "architecture"),
            ProjectMemoryUri(project_id="proj_01J", topic="architecture"),
            False,
        ),
        # v3 reserved namespaces per A3
        (
            project_kb_uri("proj_01J", "adr/wal.md", fragment="sec-1"),
            ProjectKbUri(project_id="proj_01J", path="adr/wal.md", fragment="sec-1"),
            True,
        ),
        (
            vault_kb_uri("personal", "papers/react.pdf", fragment="p3"),
            VaultKbUri(vault_id="personal", path="papers/react.pdf", fragment="p3"),
            True,
        ),
        (canvas_uri("cvs_01J", "node_7"), CanvasUri(canvas_id="cvs_01J", node_id="node_7"), True),
        (highlight_uri("hl_01J"), HighlightUri(highlight_id="hl_01J"), True),
        (artifact_uri("art_01J"), ArtifactUri(artifact_id="art_01J"), True),
    ]

    for raw_uri, expected_obj, expected_v3 in cases:
        parsed = parse_ello_uri(raw_uri)
        assert parsed == expected_obj
        assert parsed.is_v3_reserved is expected_v3
        assert format_ello_uri(parsed) == raw_uri
        assert parsed.to_uri() == raw_uri


@pytest.mark.parametrize(
    "bad_uri",
    [
        "",
        "http://sessions/sess_1",
        "ello://session/sess_1",  # 拒绝单数集合段
        "ello://bot/bot_1/memory/topic",
        "ello://project/proj_1/files/a.py",
        "ello://projects/proj_1/file/a.py",
        "ello://highlight/hl_1",
        "ello://artifact/art_1",
        "ello://sessions/sess_1?query=1",
        "ello://projects/proj_1/files/../etc/passwd",
        "ello://projects/proj_1/files/a.py#L0",
        "ello://projects/proj_1/files/a.py#L20-L10",
        "ello://projects/proj_1/files/a.py#bad",
        "ello://bots/bot_1/other/topic",
        "ello://bots/bot_1/memory/topic#frag",
        "ello://highlights/hl_1#frag",
        "ello://artifacts/art_1#frag",
        "ello://sessions/",
        "ello://sessions//sess_1",
        "ello://sessions/a/b",
        "ello://projects/proj_1/files//a.py",
        "ello://bots//memory/topic",
    ],
)
def test_invalid_or_singular_uris_raise_invalid_uri_error(bad_uri: str) -> None:
    with pytest.raises(InvalidUriError) as exc_info:
        parse_ello_uri(bad_uri)
    assert isinstance(exc_info.value, ElloError)
    assert exc_info.value.code == DomainErrorCode.INVALID_URI
    assert exc_info.value.http_status == 400


def test_domain_error_codes_and_envelopes() -> None:
    errors: list[tuple[DomainError, DomainErrorCode, int, bool]] = [
        (
            RevisionConflictError(entity="session", entity_id="sess_1", expected_revision=2, current_revision=3),
            DomainErrorCode.REVISION_CONFLICT,
            409,
            True,
        ),
        (
            EtagConflictError(path="src/a.py", expected_etag="aaa", current_etag="bbb"),
            DomainErrorCode.ETAG_CONFLICT,
            409,
            True,
        ),
        (
            BotProjectForbiddenError(bot_id="bot_1", project_id="proj_1"),
            DomainErrorCode.BOT_PROJECT_FORBIDDEN,
            403,
            False,
        ),
        (
            ModelUnavailableError(model="claude-opus-4-6", fallback_model="claude-sonnet-4-6"),
            DomainErrorCode.MODEL_UNAVAILABLE,
            503,
            True,
        ),
        (TosViolationError(), DomainErrorCode.TOS_VIOLATION, 403, False),
        (DesktopHostUnavailableError(), DomainErrorCode.DESKTOP_HOST_UNAVAILABLE, 503, True),
        (HardBlockedL3Error(), DomainErrorCode.HARD_BLOCKED_L3, 403, False),
    ]

    for err, expected_code, expected_status, expected_retryable in errors:
        assert isinstance(err, ElloError)
        assert isinstance(err, DomainError)
        assert err.code == expected_code
        assert err.http_status == expected_status
        assert err.retryable is expected_retryable
        envelope = err.to_envelope()
        assert envelope["error"]["code"] == expected_code.value
        assert envelope["error"]["retryable"] is expected_retryable
        assert isinstance(envelope["error"]["message"], str) and envelope["error"]["message"]
        assert isinstance(envelope["error"]["details"], dict)
