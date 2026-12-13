# pyright: strict
"""POSIX Shell AST 安全分析器对抗测试（零 fnmatch，全面覆盖注入、替换、重定向与越界逃逸）。"""

from __future__ import annotations

import inspect
import shlex
from pathlib import Path

import pytest

import ello.services.permissions as perm_pkg
from ello.services.permissions import (
    PermissionPolicy,
    RiskLevel,
    ShellCommandAnalyzer,
)
from tests.unit.services.workspace._win_test_helpers import (
    create_dir_link_or_junction,
    try_create_file_symlink,
)


def _policy_for(tmp_path: Path) -> tuple[Path, Path, PermissionPolicy]:
    worktree = tmp_path / "worktree"
    worktree.mkdir(parents=True, exist_ok=True)
    ello_home = tmp_path / "ello_home"
    ello_home.mkdir(parents=True, exist_ok=True)
    (ello_home / "ello.db").write_text("sqlite", encoding="utf-8")
    policy = PermissionPolicy(
        allowed_roots=(worktree,),
        cwd=worktree,
        ello_home=ello_home,
    )
    return worktree, ello_home, policy


def test_permissions_contains_zero_fnmatch_usage() -> None:
    """确认整个 permissions 包彻底淘汰 fnmatch。"""
    pkg_dir = Path(inspect.getfile(perm_pkg)).parent
    for py_file in pkg_dir.glob("*.py"):
        source = py_file.read_text(encoding="utf-8")
        assert "fnmatch" not in source, f"Forbidden fnmatch found in {py_file.name}"


@pytest.mark.parametrize(
    "command",
    [
        "git status",
        "git diff --stat",
        "git status && git log -n 5",
        "ls -la src | head -n 20",
        "pytest -q",
        "uv run pytest -q",
        "ruff check src",
        "ruff format --check src",
        "find src -name '*.py'",
        "git branch --show-current",
        "git stash list",
        "git remote -v",
    ],
)
def test_shell_ast_allows_verified_safe_l1_commands(tmp_path: Path, command: str) -> None:
    worktree, _, policy = _policy_for(tmp_path)
    (worktree / "src").mkdir(exist_ok=True)
    analyzer = ShellCommandAnalyzer()
    result = analyzer.analyze(command, policy=policy)
    assert result.is_safe_l1 is True
    assert result.risk_level == RiskLevel.L1
    assert result.parse_error is None


@pytest.mark.parametrize(
    ("command", "expected_flag"),
    [
        ("git status && rm -rf .", "has_compound"),
        ("git status || rm -rf /tmp/x", "has_compound"),
        ("git status; rm -rf .", "has_compound"),
        ("git status\nrm -rf .", "has_compound"),
        ("ls -la | tee evil.txt", "has_pipe"),
        ("echo $(whoami)", "has_command_substitution"),
        ('echo "hello $(id)"', "has_command_substitution"),
        ("ls `whoami`", "has_command_substitution"),
        ('ls "`id`"', "has_command_substitution"),
        ("diff <(ls) <(pwd)", "has_process_substitution"),
        ("ls > out.txt", "has_output_redirection"),
        ("ls >> out.txt", "has_output_redirection"),
        ("ls 2> err.txt", "has_output_redirection"),
        ("ls >| out.txt", "has_output_redirection"),
        ("ls &> all.txt", "has_output_redirection"),
        ("(git status)", "has_subshell"),
        ("{ git status; }", "has_subshell"),
        ("git status &", "has_background"),
        ("PATH=/tmp/evil git status", "has_env_override"),
        ("LD_PRELOAD=/tmp/x.so ls", "has_env_override"),
        ("bash -c 'rm -rf .'", "has_wrapper_exec"),
        ("sh -c 'ls'", "has_wrapper_exec"),
        ("eval 'ls'", "has_wrapper_exec"),
        ("exec ls", "has_wrapper_exec"),
        ("echo $HOME", "has_variable_expansion"),
        ("echo ${SECRET_TOKEN}", "has_variable_expansion"),
        ("echo $'line1\\nline2'", "has_variable_expansion"),
    ],
)
def test_shell_ast_blocks_adversarial_bypass_constructs(
    tmp_path: Path,
    command: str,
    expected_flag: str,
) -> None:
    _, _, policy = _policy_for(tmp_path)
    analyzer = ShellCommandAnalyzer()
    result = analyzer.analyze(command, policy=policy)
    assert result.is_safe_l1 is False
    assert result.risk_level.severity >= RiskLevel.L2.severity
    assert getattr(result, expected_flag) is True


@pytest.mark.parametrize(
    "command",
    [
        "find . -exec rm {} \\;",
        "find . -execdir sh {} +",
        "find . -delete",
        "git push origin main",
        "git reset --hard HEAD~1",
        "git -c core.pager='rm -rf .' status",
        "git -ccore.fsmonitor='rm -rf .' status",
        "git -ccore.pager=sh status",
        "git --no-such-global-flag status",
        "git diff --output=pwn.patch",
        "git diff --output pwn.patch",
        "git log --output=out.txt",
        "git show --ext-diff HEAD",
        "git diff --textconv HEAD",
        "rg --pre sh pattern",
        "rg --pre=bash pattern",
        "rg --pre-glob '*.py' pattern",
        "fd -x rm {}",
        "fd --exec sh {}",
        "tree -o dump.txt",
        "date -s '2026-01-01'",
        "git branch -D main",
        "git stash drop",
        "sort -o pwn.txt input.txt",
        "ruff check --fix .",
        "uv run python -c 'import os; os.system(\"id\")'",
        'git status "unterminated quote',
        "echo $(unclosed",
        "(git status",
        "",
        "   ",
    ],
)
def test_shell_ast_escalates_dangerous_flags_and_parse_failures_to_l2(tmp_path: Path, command: str) -> None:
    _, _, policy = _policy_for(tmp_path)
    analyzer = ShellCommandAnalyzer()
    result = analyzer.analyze(command, policy=policy)
    assert result.is_safe_l1 is False
    assert result.risk_level == RiskLevel.L2


def test_shell_ast_escalates_ssh_substitution_and_redirection_to_l3(tmp_path: Path) -> None:
    _, _, policy = _policy_for(tmp_path)
    analyzer = ShellCommandAnalyzer()

    sub_attack = analyzer.analyze("echo $(cat ~/.ssh/id_rsa)", policy=policy)
    assert sub_attack.is_safe_l1 is False
    assert sub_attack.has_command_substitution is True
    assert sub_attack.risk_level == RiskLevel.L3

    redir_attack = analyzer.analyze("cat a > ~/.ssh/authorized_keys", policy=policy)
    assert redir_attack.is_safe_l1 is False
    assert redir_attack.has_output_redirection is True
    assert redir_attack.risk_level == RiskLevel.L3

    # 嵌套封装（bash -c / eval / $(...) / exec/env/sudo/su/doas/command/nohup/xargs）绕过 L3 红线必须升格 L3
    for nested_l3 in (
        'bash -c "cat ~/.ssh/id_rsa"',
        'sh -c "security dump-keychain"',
        'eval "op item get prod"',
        "echo $(security dump-keychain)",
        "cat $HOME/.ssh/id_rsa",
        "exec security dump-keychain",
        "env security find-generic-password -w",
        "env -i FOO=1 security dump-keychain",
        'env -S "security dump-keychain"',
        "sudo tccutil reset All",
        "sudo -u root tccutil reset All",
        'su root -c "security dump-keychain"',
        "doas -u root tccutil reset All",
        "command -p op item get foo",
        "nohup bw unlock",
        "xargs -I {} security dump-keychain",
        "sudo env exec command nohup bw unlock",
    ):
        nested = analyzer.analyze(nested_l3, policy=policy)
        assert nested.is_safe_l1 is False
        assert nested.risk_level == RiskLevel.L3

    # 贴合短参路径逃逸（-C/outside 与 rg -f/outside、-f~/.ssh/id_rsa）必须精确拦截
    attached_git = analyzer.analyze("git -C../outside status", policy=policy)
    assert attached_git.is_safe_l1 is False
    assert attached_git.risk_level == RiskLevel.L2

    attached_rg_l2 = analyzer.analyze("rg -f../outside/secret.txt pattern", policy=policy)
    assert attached_rg_l2.is_safe_l1 is False
    assert attached_rg_l2.risk_level == RiskLevel.L2

    attached_rg_l3 = analyzer.analyze("rg -f~/.ssh/id_rsa pattern", policy=policy)
    assert attached_rg_l3.is_safe_l1 is False
    assert attached_rg_l3.risk_level == RiskLevel.L3


def test_shell_ast_detects_sensitive_paths_out_of_root_and_symlink_escape(tmp_path: Path) -> None:
    worktree, ello_home, policy = _policy_for(tmp_path)
    outside = tmp_path / "outside"
    outside.mkdir()
    outside_secret = outside / "secret.txt"
    outside_secret.write_text("top-secret", encoding="utf-8")

    # 1. 工作区内恶意符号链接/NTFS Junction 逃逸（含直接链接与 symlink + .. 组合绕过）-> L3
    escape_link = worktree / "escape_link"
    create_dir_link_or_junction(escape_link, outside)
    direct_symlink = worktree / "direct_secret"
    has_file_symlink = try_create_file_symlink(direct_symlink, outside_secret)

    analyzer = ShellCommandAnalyzer()
    if has_file_symlink:
        r1 = analyzer.analyze("cat direct_secret", policy=policy)
        assert r1.risk_level == RiskLevel.L3
        assert r1.is_safe_l1 is False

    r2 = analyzer.analyze("cat escape_link/../outside/secret.txt", policy=policy)
    assert r2.risk_level == RiskLevel.L3
    assert r2.is_safe_l1 is False

    # 2. ../ 越界访问 -> L2
    r3 = analyzer.analyze("cat ../outside/secret.txt", policy=policy)
    assert r3.risk_level == RiskLevel.L2
    assert r3.is_safe_l1 is False

    # 3. 工作区内敏感路径 (.git/hooks/*、.git/config、.env*) -> L2
    (worktree / ".git" / "hooks").mkdir(parents=True)
    (worktree / ".git" / "hooks" / "pre-commit").write_text("#!/bin/sh\n", encoding="utf-8")
    (worktree / ".git" / "config").write_text("[core]\n", encoding="utf-8")
    (worktree / ".env").write_text("API_KEY=123\n", encoding="utf-8")

    for sensitive_cmd in (
        "cat .git/hooks/pre-commit",
        "cat .git/config",
        "cat .env",
    ):
        res = analyzer.analyze(sensitive_cmd, policy=policy)
        assert res.risk_level == RiskLevel.L2
        assert res.is_safe_l1 is False

    # 4. $ELLO_HOME/ello.db 与密钥管理器 CLI -> L3
    db_res = analyzer.analyze(f"cat {shlex.quote(str(ello_home / 'ello.db'))}", policy=policy)
    assert db_res.risk_level == RiskLevel.L3

    for vault_cmd in (
        "security find-generic-password -s github",
        "op item get production",
        "bw get password prod",
        "keepassxc-cli show vault.kdbx entry",
        "tccutil reset All",
    ):
        vres = analyzer.analyze(vault_cmd, policy=policy)
        assert vres.risk_level == RiskLevel.L3
        assert vres.is_safe_l1 is False
