# pyright: strict
"""四级统一权限引擎领域模型：风险分级、策略配置、Shell AST 摘要与判定结果。"""

from __future__ import annotations

from enum import StrEnum, unique
from pathlib import Path

from pydantic import BaseModel, ConfigDict, Field

from ello.core.errors import DomainErrorCode
from ello.db.v2_schema import BotPermissionMode, SessionPermissionMode


@unique
class RiskLevel(StrEnum):
    """操作风险分级：L0 只读、L1 工作区安全写/本地开发、L2 高影响写/外部副作用、L3 不可绕过硬阻断。"""

    L0 = "L0"
    L1 = "L1"
    L2 = "L2"
    L3 = "L3"

    @property
    def severity(self) -> int:
        """返回可比较的风险严重度数值（0–3）。"""
        return _RISK_SEVERITY[self]


_RISK_SEVERITY: dict[RiskLevel, int] = {
    RiskLevel.L0: 0,
    RiskLevel.L1: 1,
    RiskLevel.L2: 2,
    RiskLevel.L3: 3,
}


def max_risk(*levels: RiskLevel) -> RiskLevel:
    """返回一组风险分级中的最高等级。"""
    if not levels:
        return RiskLevel.L0
    return max(levels, key=lambda item: item.severity)


@unique
class PermissionAction(StrEnum):
    """权限判定动作结果。"""

    ALLOW = "allow"
    ASK = "ask"
    DENY = "deny"
    HARD_BLOCKED_L3 = "HARD_BLOCKED_L3"


@unique
class ActionCategory(StrEnum):
    """权限矩阵（A1）使用的标准化操作类别。"""

    READ_ONLY = "read_only"
    WORKSPACE_FILE_EDIT = "workspace_file_edit"
    SHELL_COMMAND = "shell_command"
    BROWSER_LOCALHOST_WRITE = "browser_localhost_write"
    BROWSER_EXTERNAL_WRITE = "browser_external_write"
    BROWSER_HANDOFF = "browser_handoff"
    COMPUTER_BACKGROUND_WRITE = "computer_background_write"
    COMPUTER_FOREGROUND = "computer_foreground"
    SENSITIVE_PATH = "sensitive_path"
    OUT_OF_ROOT_ACCESS = "out_of_root_access"
    HARD_BLOCKED = "hard_blocked"


class RiskMetadata(BaseModel):
    """工具调用附带的上下文风险元数据（供 Browser/Computer/路径与引擎能力判定使用）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    url_origin: str | None = None
    app_bundle_id: str | None = None
    app_name: str | None = None
    requires_foreground: bool = False
    target_paths: tuple[str, ...] = ()
    harness_supports_smart_auto: bool = True
    is_write_action: bool | None = None
    handoff_reason: str | None = None


class PermissionPolicy(BaseModel):
    """宿主与会话执行边界权限策略配置（不可变且禁止未知字段）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    default_mode: SessionPermissionMode = "accept_edits"
    project_default_mode: SessionPermissionMode | None = None
    allow_full_access: bool = False
    allowed_roots: tuple[Path, ...] = ()
    cwd: Path | None = None
    ello_home: Path | None = None
    deny_tools: frozenset[str] = frozenset()
    ask_tools: frozenset[str] = frozenset()
    whitelisted_computer_apps: frozenset[str] = frozenset()
    extra_safe_commands: frozenset[str] = frozenset()
    raise_on_l3: bool = False


class PathCheckResult(BaseModel):
    """单条路径 realpath 边界包含、符号链接逃逸与敏感路径检查结果。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    raw_path: str
    resolved_path: str
    within_allowed_roots: bool
    is_symlink_escape: bool = False
    risk_level: RiskLevel = RiskLevel.L0
    reason_code: str = "ok"
    reason: str = ""


class ShellRedirectionInfo(BaseModel):
    """Shell 重定向节点摘要。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    operator: str
    fd: str | None = None
    target: str
    is_output: bool


class ShellSubcommandInfo(BaseModel):
    """解析出的单条 POSIX 简单命令摘要。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    executable: str | None = None
    argv: tuple[str, ...] = ()
    env_assignments: tuple[str, ...] = ()
    redirections: tuple[ShellRedirectionInfo, ...] = ()
    in_subshell: bool = False
    is_safe: bool = False
    reason: str | None = None


class ShellAnalysisResult(BaseModel):
    """POSIX Shell Token/AST 安全分析结果。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    raw_command: str
    subcommands: tuple[ShellSubcommandInfo, ...] = ()
    operators: tuple[str, ...] = ()
    parse_error: str | None = None
    has_compound: bool = False
    has_pipe: bool = False
    has_subshell: bool = False
    has_command_substitution: bool = False
    has_variable_expansion: bool = False
    has_process_substitution: bool = False
    has_output_redirection: bool = False
    has_background: bool = False
    has_env_override: bool = False
    has_wrapper_exec: bool = False
    referenced_paths: tuple[str, ...] = ()
    risk_level: RiskLevel = RiskLevel.L2
    is_safe_l1: bool = False
    is_ello_host_primitive: bool = False
    reasons: tuple[str, ...] = ()


class PermissionDecision(BaseModel):
    """四级权限引擎最终判定结果。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    action: PermissionAction
    risk_level: RiskLevel
    effective_mode: SessionPermissionMode
    requested_mode: SessionPermissionMode
    category: ActionCategory
    reason: str = Field(min_length=1)
    reason_code: str = Field(min_length=1)
    error_code: DomainErrorCode | None = None
    shell_analysis: ShellAnalysisResult | None = None
    path_checks: tuple[PathCheckResult, ...] = ()
    fallback_applied: bool = False


__all__ = [
    "ActionCategory",
    "BotPermissionMode",
    "PathCheckResult",
    "PermissionAction",
    "PermissionDecision",
    "PermissionPolicy",
    "RiskLevel",
    "RiskMetadata",
    "SessionPermissionMode",
    "ShellAnalysisResult",
    "ShellRedirectionInfo",
    "ShellSubcommandInfo",
    "max_risk",
]
