"""构建信息：打包或评测构建时写入 `_build_commit.py`（不受版本控制），开发检出中为 None。"""

import importlib


def _commit() -> str | None:
    try:
        module = importlib.import_module("ello._build_commit")
    except ImportError:
        return None
    commit = getattr(module, "COMMIT", None)
    return commit if isinstance(commit, str) and commit else None


GIT_COMMIT: str | None = _commit()
"""构建 Server 时源码的完整 commit；握手与 `ello -p` 的版本头原样带出。"""
