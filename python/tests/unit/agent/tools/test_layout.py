"""内置工具的模块边界：一个工具一个模块，工具模块之间不互相 import。"""

import ast
from pathlib import Path

from ello_agent.tools import BUILTIN_TOOLS, builtin

BUILTIN = Path(builtin.__file__).parent
TOOL_MODULES = {path.stem for path in BUILTIN.glob("*.py") if not path.stem.startswith("_")}


def test_each_tool_lives_in_its_own_module() -> None:
    assert {type(tool).__module__.rsplit(".", 1)[1] for tool in BUILTIN_TOOLS} == TOOL_MODULES
    assert {tool.name for tool in BUILTIN_TOOLS} == TOOL_MODULES


def test_tool_modules_only_import_shared_modules() -> None:
    for name in TOOL_MODULES | {path.stem for path in BUILTIN.glob("_*.py")} - {"__init__"}:
        tree = ast.parse((BUILTIN / f"{name}.py").read_text(encoding="utf-8"))
        imported = {node.module for node in ast.walk(tree) if isinstance(node, ast.ImportFrom) and node.level == 1}
        assert not imported & TOOL_MODULES, f"{name} imports another tool module"
