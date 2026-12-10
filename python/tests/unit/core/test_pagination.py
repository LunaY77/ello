# pyright: strict
"""统一分页游标编解码器（`ello.core.pagination`）单元测试。"""

from __future__ import annotations

import base64

import pytest

from ello.core.errors import DomainErrorCode, InvalidRequestError
from ello.core.pagination import (
    decode_cursor_parts,
    decode_int_cursor,
    decode_pair_cursor,
    encode_cursor,
)


def test_encode_and_decode_cursors_roundtrip() -> None:
    assert decode_cursor_parts(None, 2) is None
    assert decode_cursor_parts("", 2) is None
    assert decode_int_cursor(None) is None
    assert decode_pair_cursor(None) is None

    int_cur = encode_cursor(42)
    assert decode_int_cursor(int_cur) == 42

    zero_cur = encode_cursor(0)
    assert decode_int_cursor(zero_cur) == 0

    pair_cur = encode_cursor("2026-12-10T12:00:00.000Z", "witem_01J")
    assert decode_pair_cursor(pair_cur) == ("2026-12-10T12:00:00.000Z", "witem_01J")

    triple_cur = encode_cursor(1, "2026-12-10T12:00:00.000Z", "wt_01J")
    assert decode_cursor_parts(triple_cur, 3) == ["1", "2026-12-10T12:00:00.000Z", "wt_01J"]


@pytest.mark.parametrize(
    "bad_cursor",
    [
        "not-valid-base64!!!",
        base64.urlsafe_b64encode(b"\xff\xfe").decode("ascii"),
        encode_cursor("only-one-part"),
        encode_cursor("a", "b", "c"),
        encode_cursor("", "id_1"),
        encode_cursor("ts_1", ""),
    ],
)
def test_decode_pair_cursor_rejects_malformed_input_with_invalid_request(bad_cursor: str) -> None:
    with pytest.raises(InvalidRequestError) as exc_info:
        decode_pair_cursor(bad_cursor)
    assert exc_info.value.code == DomainErrorCode.INVALID_REQUEST
    assert exc_info.value.http_status == 400


@pytest.mark.parametrize(
    "bad_cursor",
    [
        "!!!",
        encode_cursor("not-an-int"),
        encode_cursor(-1),
        encode_cursor(1, 2),
    ],
)
def test_decode_int_cursor_rejects_invalid_or_negative_input(bad_cursor: str) -> None:
    with pytest.raises(InvalidRequestError) as exc_info:
        decode_int_cursor(bad_cursor)
    assert exc_info.value.code == DomainErrorCode.INVALID_REQUEST
    assert exc_info.value.http_status == 400
