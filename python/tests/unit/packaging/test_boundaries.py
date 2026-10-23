"""包边界：Agent 框架不依赖 harness 本体；SQL 依赖只出现在 `ello.store.sql` 中（`ello[sql]` extra）。"""

import ast
import subprocess
import sys
from collections.abc import Iterator
from pathlib import Path

PACKAGES = Path(__file__).resolve().parents[3] / "packages"
AGENT_SRC = PACKAGES / "ello-agent/src/ello_agent"
ELLO_SRC = PACKAGES / "ello/src/ello"
SQL_SRC = ELLO_SRC / "store/sql"
SQL_MODULES = {"sqlalchemy", "alembic", "aiosqlite"}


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


def test_sql_dependencies_stay_in_the_sql_store() -> None:
    offenders = [
        f"{path.relative_to(ELLO_SRC)}: {name}"
        for root in (AGENT_SRC, ELLO_SRC)
        for path, name in imports(root)
        if name.split(".")[0] in SQL_MODULES and not path.is_relative_to(SQL_SRC)
    ]
    offenders += [
        f"{path.relative_to(ELLO_SRC)}: {name}"
        for path, name in imports(ELLO_SRC)
        if name.startswith("ello.store.sql") and not path.is_relative_to(SQL_SRC)
    ]
    assert offenders == []


def test_the_local_daemon_does_not_load_sql_dependencies(tmp_path: Path) -> None:
    """全新进程中按本机 profile 装配：sqlalchemy 等不被导入。"""
    script = (
        "import sys\n"
        "from pathlib import Path\n"
        "from ello.assembly import LOCAL, Paths, build\n"
        "build(LOCAL, Paths(Path(sys.argv[1])))\n"
        "print(sorted(m for m in sys.modules if m.split('.')[0] in ('sqlalchemy', 'alembic', 'aiosqlite')))\n"
    )
    result = subprocess.run(
        [sys.executable, "-c", script, str(tmp_path / "home")], capture_output=True, text=True, check=True
    )
    assert result.stdout.strip() == "[]"
