"""包边界：Agent 框架不依赖 harness 本体。"""

import ast
from collections.abc import Iterator
from pathlib import Path

PACKAGES = Path(__file__).resolve().parents[3] / "packages"
AGENT_SRC = PACKAGES / "ello-agent/src/ello_agent"


def imports(root: Path) -> Iterator[tuple[Path, str]]:
    """root 下每个 .py 文件中的绝对导入：(文件, 模块名)。"""
    for path in root.rglob("*.py"):
        for node in ast.walk(ast.parse(path.read_text(encoding="utf-8"))):
            if isinstance(node, ast.Import):
                yield from ((path, alias.name) for alias in node.names)
            elif isinstance(node, ast.ImportFrom) and node.level == 0:
                yield path, node.module or ""


def test_ello_agent_never_imports_ello() -> None:
    offenders = [
        f"{path.relative_to(AGENT_SRC)}: {name}" for path, name in imports(AGENT_SRC) if name.split(".")[0] == "ello"
    ]
    assert offenders == []
