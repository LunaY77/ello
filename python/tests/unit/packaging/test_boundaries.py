"""包边界：Agent 框架不依赖 harness 本体。"""

import ast
from pathlib import Path

AGENT_SRC = Path(__file__).resolve().parents[3] / "packages/ello-agent/src/ello_agent"


def test_ello_agent_never_imports_ello() -> None:
    offenders: list[str] = []
    for path in AGENT_SRC.rglob("*.py"):
        for node in ast.walk(ast.parse(path.read_text(encoding="utf-8"))):
            names = (
                [alias.name for alias in node.names]
                if isinstance(node, ast.Import)
                else [node.module or ""]
                if isinstance(node, ast.ImportFrom) and node.level == 0
                else []
            )
            offenders += [f"{path.relative_to(AGENT_SRC)}: {name}" for name in names if name.split(".")[0] == "ello"]
    assert offenders == []
