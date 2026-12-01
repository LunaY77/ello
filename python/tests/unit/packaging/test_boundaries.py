"""包边界：纯内核 ello_agent 零依赖 ello 宿主、Web/ORM 框架与外部 CLI 集成。"""

import ast
import configparser
from collections.abc import Iterator
from pathlib import Path

from ello_agent import AgentSpec
from ello_agent.session import SessionHeaderV4

PYTHON_ROOT = Path(__file__).resolve().parents[3]
PACKAGES = PYTHON_ROOT / "packages"
AGENT_SRC = PACKAGES / "ello-agent/src/ello_agent"
IMPORTLINTER_CFG = PYTHON_ROOT / ".importlinter"

FORBIDDEN_TOP_LEVEL_IMPORTS: frozenset[str] = frozenset(
    {
        "ello",
        "fastapi",
        "starlette",
        "uvicorn",
        "sqlalchemy",
        "alembic",
        "aiosqlite",
        "lark_oapi",
        "feishu",
        "playwright",
        "claude",
        "claude_code",
        "codex",
        "agy",
        "antigravity",
    }
)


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


def test_ello_agent_never_imports_host_frameworks_or_external_clis() -> None:
    offenders = [
        f"{path.relative_to(AGENT_SRC)}: {name}"
        for path, name in imports(AGENT_SRC)
        if name.split(".")[0] in FORBIDDEN_TOP_LEVEL_IMPORTS
    ]
    assert offenders == []


def test_pure_kernel_models_have_zero_host_fields() -> None:
    host_fields = {"harness", "boundary", "grants", "delegable"}
    assert host_fields.isdisjoint(AgentSpec.model_fields)
    assert "harness" not in SessionHeaderV4.model_fields


def test_importlinter_config_declares_kernel_boundary() -> None:
    assert IMPORTLINTER_CFG.is_file()
    parser = configparser.ConfigParser()
    parser.read(IMPORTLINTER_CFG, encoding="utf-8")
    section = "importlinter:contract:ello_agent_kernel_independence"
    assert parser.has_section(section)
    assert parser.get(section, "type") == "forbidden"
    sources = {line.strip() for line in parser.get(section, "source_modules").splitlines() if line.strip()}
    forbidden = {line.strip() for line in parser.get(section, "forbidden_modules").splitlines() if line.strip()}
    assert sources == {"ello_agent"}
    assert {"ello", "fastapi", "sqlalchemy", "claude", "codex", "agy"}.issubset(forbidden)
