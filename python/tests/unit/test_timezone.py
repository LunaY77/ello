"""验证 POSIX TZ 格式处理与回退。"""

from __future__ import annotations

from pathlib import Path
from zoneinfo import ZoneInfo

import pytest

from ello.core.timezone import owner_zone


def test_posix_colon_tz_is_stripped(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("TZ", ":Asia/Shanghai")
    assert owner_zone("", tmp_path) == ZoneInfo("Asia/Shanghai")


def test_invalid_posix_offset_tz_falls_back_gracefully(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("TZ", "CST-8")
    (tmp_path / "timezone").write_text("Asia/Tokyo\n", encoding="utf-8")
    assert owner_zone("", tmp_path) == ZoneInfo("Asia/Tokyo")

    (tmp_path / "timezone").unlink()
    assert owner_zone("", tmp_path) == ZoneInfo("UTC")
