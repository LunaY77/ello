# pyright: strict
"""AST 与源码扫描门禁：断言 `adapters/feishu/` 之外零 `"feishu"` 硬编码且未引入 QQ 适配器。"""

from __future__ import annotations

import ast
from pathlib import Path

_REPO_PYTHON_SRC = Path(__file__).resolve().parents[3] / "packages" / "ello" / "src" / "ello"
_CONNECTORS_V2_ROOT = _REPO_PYTHON_SRC / "connectors" / "v2"
_FEISHU_ADAPTER_DIR = _CONNECTORS_V2_ROOT / "adapters" / "feishu"
_CONNECTORS_API_FILE = _REPO_PYTHON_SRC / "api" / "v1" / "connectors.py"

_FORBIDDEN_PLATFORM_TOKEN = "fei" + "shu"
_FORBIDDEN_SCOPE_TOKENS = ("qq_onebot", "onebot")


def _iter_non_adapter_python_files() -> list[Path]:
    files: list[Path] = []
    for path in sorted(_CONNECTORS_V2_ROOT.rglob("*.py")):
        if _FEISHU_ADAPTER_DIR in path.parents:
            continue
        files.append(path)
    files.append(_CONNECTORS_API_FILE)
    return files


def _collect_ast_hits(path: Path, token: str) -> list[str]:
    source = path.read_text(encoding="utf-8")
    tree = ast.parse(source, filename=str(path))
    hits: list[str] = []
    lowered = token.lower()
    for node in ast.walk(tree):
        if isinstance(node, ast.Constant) and isinstance(node.value, str) and lowered in node.value.lower():
            hits.append(f"{path.name}:{node.lineno}:str={node.value!r}")
        elif isinstance(node, ast.Name) and lowered in node.id.lower():
            hits.append(f"{path.name}:{node.lineno}:name={node.id}")
        elif isinstance(node, ast.Attribute) and lowered in node.attr.lower():
            hits.append(f"{path.name}:{node.lineno}:attr={node.attr}")
        elif isinstance(node, ast.alias):
            if lowered in node.name.lower() or (node.asname and lowered in node.asname.lower()):
                hits.append(f"{path.name}:{node.lineno}:import={node.name}")
        elif isinstance(node, ast.ImportFrom) and node.module and lowered in node.module.lower():
            hits.append(f"{path.name}:{node.lineno}:from={node.module}")
    return hits


def test_zero_feishu_hardcoding_outside_feishu_adapter() -> None:
    """除 `adapters/feishu/` 外，`connectors/v2/` 与 `api/v1/connectors.py` 必须零 `"feishu"` 出现（AST + 原文）。"""
    targets = _iter_non_adapter_python_files()
    assert len(targets) >= 8

    ast_violations: list[str] = []
    raw_violations: list[str] = []
    for path in targets:
        ast_violations.extend(_collect_ast_hits(path, _FORBIDDEN_PLATFORM_TOKEN))
        text = path.read_text(encoding="utf-8").lower()
        if _FORBIDDEN_PLATFORM_TOKEN in text:
            raw_violations.append(str(path.relative_to(_REPO_PYTHON_SRC)))

    assert ast_violations == [], f"Found forbidden platform token in AST: {ast_violations}"
    assert raw_violations == [], f"Found forbidden platform token in source: {raw_violations}"


def test_zero_qq_connector_code_in_scope() -> None:
    """严守范围红线：本任务范围禁止出现任何 QQ / OneBot 适配器实现。"""
    all_v2_files = [*sorted(_CONNECTORS_V2_ROOT.rglob("*.py")), _CONNECTORS_API_FILE]
    violations: list[str] = []
    for path in all_v2_files:
        text = path.read_text(encoding="utf-8").lower()
        violations.extend(
            f"{path.relative_to(_REPO_PYTHON_SRC)}:{token}" for token in _FORBIDDEN_SCOPE_TOKENS if token in text
        )
    assert violations == [], f"Forbidden out-of-scope connector references found: {violations}"
