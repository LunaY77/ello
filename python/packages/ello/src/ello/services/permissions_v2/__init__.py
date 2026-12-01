# pyright: strict
"""Ello v2 四级统一权限引擎与 POSIX Shell AST 安全分析包公共导出。"""

from __future__ import annotations

from .engine import PermissionEngine, resolve_permission_mode
from .models import (
    ActionCategory,
    BotPermissionMode,
    PathCheckResult,
    PermissionAction,
    PermissionDecision,
    PermissionPolicy,
    RiskLevel,
    RiskMetadata,
    SessionPermissionMode,
    ShellAnalysisResult,
    ShellRedirectionInfo,
    ShellSubcommandInfo,
    max_risk,
)
from .paths import check_l3_metadata, inspect_path_sync, is_localhost_origin
from .shell_ast import ShellCommandAnalyzer

__all__ = [
    "ActionCategory",
    "BotPermissionMode",
    "PathCheckResult",
    "PermissionAction",
    "PermissionDecision",
    "PermissionEngine",
    "PermissionPolicy",
    "RiskLevel",
    "RiskMetadata",
    "SessionPermissionMode",
    "ShellAnalysisResult",
    "ShellCommandAnalyzer",
    "ShellRedirectionInfo",
    "ShellSubcommandInfo",
    "check_l3_metadata",
    "inspect_path_sync",
    "is_localhost_origin",
    "max_risk",
    "resolve_permission_mode",
]
