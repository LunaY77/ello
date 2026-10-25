"""构建信息：`_build_commit.py` 存在时带出它的 commit，否则为 None。"""

import importlib
import sys
import types

import pytest

from ello import build_info


def test_the_dev_checkout_has_no_build_commit() -> None:
    assert build_info.GIT_COMMIT is None


def test_a_written_build_commit_is_reported(monkeypatch: pytest.MonkeyPatch) -> None:
    module = types.ModuleType("ello._build_commit")
    module.COMMIT = "a" * 40  # type: ignore[attr-defined]
    monkeypatch.setitem(sys.modules, "ello._build_commit", module)
    reloaded = importlib.reload(build_info)
    try:
        assert reloaded.GIT_COMMIT == "a" * 40
    finally:
        monkeypatch.delitem(sys.modules, "ello._build_commit")
        importlib.reload(build_info)
