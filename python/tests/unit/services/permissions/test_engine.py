# pyright: strict
"""四级统一权限引擎测试：覆盖 A1 全矩阵、Bot inherit、smart_auto 回退与 L3 绝对硬阻断。"""

from __future__ import annotations

import sys
from pathlib import Path
from typing import Any

import pytest

from ello.core.errors import DomainErrorCode, HardBlockedL3Error
from ello.services.permissions import (
    PermissionAction,
    PermissionEngine,
    PermissionPolicy,
    RiskLevel,
    RiskMetadata,
    SessionPermissionMode,
)
from tests.unit.services.workspace._win_test_helpers import (
    create_dir_link_or_junction,
    try_create_file_symlink,
)


def _setup_workspace(tmp_path: Path, *, allow_full_access: bool = True) -> tuple[Path, Path, PermissionPolicy]:
    worktree = tmp_path / "worktree"
    worktree.mkdir(parents=True, exist_ok=True)
    (worktree / "src").mkdir(exist_ok=True)
    (worktree / "src" / "main.py").write_text("print('ok')\n", encoding="utf-8")
    (worktree / ".git" / "hooks").mkdir(parents=True, exist_ok=True)
    (worktree / ".git" / "hooks" / "pre-commit").write_text("#!/bin/sh\n", encoding="utf-8")
    (worktree / ".git" / "config").write_text("[core]\n", encoding="utf-8")
    (worktree / ".env").write_text("SECRET=1\n", encoding="utf-8")
    (worktree / ".env.local").write_text("SECRET=2\n", encoding="utf-8")

    ello_home = tmp_path / "ello_home"
    ello_home.mkdir(parents=True, exist_ok=True)
    (ello_home / "ello.db").write_text("db", encoding="utf-8")
    (ello_home / "ello.db-wal").write_text("wal", encoding="utf-8")

    policy = PermissionPolicy(
        default_mode="accept_edits",
        allow_full_access=allow_full_access,
        allowed_roots=(worktree,),
        cwd=worktree,
        ello_home=ello_home,
        whitelisted_computer_apps=frozenset({"com.apple.notes", "finder"}),
    )
    return worktree, ello_home, policy


def test_bot_inherit_permission_mode_resolution(tmp_path: Path) -> None:
    _, _, base = _setup_workspace(tmp_path)
    engine = PermissionEngine()

    # 1. 全局默认
    assert engine.resolve_mode(base, session_permission_mode=None, bot_permission_mode="inherit") == "accept_edits"
    # 2. 项目默认覆盖全局默认
    proj_policy = base.model_copy(update={"project_default_mode": "smart_auto"})
    assert engine.resolve_mode(proj_policy, session_permission_mode=None, bot_permission_mode="inherit") == "smart_auto"
    # 3. Bot 显式模式覆盖项目/全局默认
    assert engine.resolve_mode(proj_policy, session_permission_mode=None, bot_permission_mode="ask") == "ask"
    # 4. 会话覆写优先级最高
    assert (
        engine.resolve_mode(proj_policy, session_permission_mode="full_access", bot_permission_mode="ask")
        == "full_access"
    )
    # 5. session_perm="inherit" 向下穿透至 bot / project / global
    assert (
        engine.resolve_mode(proj_policy, session_permission_mode="inherit", bot_permission_mode="inherit")
        == "smart_auto"
    )


@pytest.mark.parametrize(
    (
        "mode",
        "expected_edit",
        "expected_shell",
        "expected_local_browser",
        "expected_bg_comp",
        "expected_ext_browser",
        "expected_fg_comp",
    ),
    [
        (
            "ask",
            PermissionAction.ASK,
            PermissionAction.ASK,
            PermissionAction.ASK,
            PermissionAction.ASK,
            PermissionAction.ASK,
            PermissionAction.ASK,
        ),
        (
            "accept_edits",
            PermissionAction.ALLOW,
            PermissionAction.ASK,
            PermissionAction.ASK,
            PermissionAction.ASK,
            PermissionAction.ASK,
            PermissionAction.ASK,
        ),
        (
            "smart_auto",
            PermissionAction.ALLOW,
            PermissionAction.ALLOW,
            PermissionAction.ALLOW,
            PermissionAction.ALLOW,
            PermissionAction.ASK,
            PermissionAction.ASK,
        ),
        (
            "full_access",
            PermissionAction.ALLOW,
            PermissionAction.ALLOW,
            PermissionAction.ALLOW,
            PermissionAction.ALLOW,
            PermissionAction.ALLOW,
            PermissionAction.ALLOW,
        ),
    ],
)
async def test_a1_permission_matrix_across_all_four_modes(
    tmp_path: Path,
    mode: SessionPermissionMode,
    expected_edit: PermissionAction,
    expected_shell: PermissionAction,
    expected_local_browser: PermissionAction,
    expected_bg_comp: PermissionAction,
    expected_ext_browser: PermissionAction,
    expected_fg_comp: PermissionAction,
) -> None:
    _, _, policy = _setup_workspace(tmp_path, allow_full_access=True)
    engine = PermissionEngine()

    # L0 只读观察在全部四档下均放行
    read_res = await engine.decide(policy, mode, "read_file", {"file_path": "src/main.py"})
    assert read_res.action == PermissionAction.ALLOW
    assert read_res.risk_level == RiskLevel.L0

    browser_ro = await engine.decide(
        policy,
        mode,
        "browser_snapshot",
        {},
        RiskMetadata(url_origin="https://example.com"),
    )
    assert browser_ro.action == PermissionAction.ALLOW
    assert browser_ro.risk_level == RiskLevel.L0

    comp_ro = await engine.decide(
        policy,
        mode,
        "computer_state",
        {},
        RiskMetadata(app_bundle_id="com.apple.notes", requires_foreground=False),
    )
    assert comp_ro.action == PermissionAction.ALLOW
    assert comp_ro.risk_level == RiskLevel.L0

    # L1 工作区文件编辑
    edit_res = await engine.decide(policy, mode, "edit", {"file_path": "src/main.py"})
    assert edit_res.action == expected_edit
    assert edit_res.risk_level == RiskLevel.L1

    # L1 安全 Shell 命令
    shell_res = await engine.decide(policy, mode, "bash", {"command": "git status && pytest -q"})
    assert shell_res.action == expected_shell
    assert shell_res.risk_level == RiskLevel.L1

    # L1 localhost 浏览器写
    local_br = await engine.decide(
        policy,
        mode,
        "browser_act",
        {"action": "click"},
        RiskMetadata(url_origin="http://localhost:5173"),
    )
    assert local_br.action == expected_local_browser
    assert local_br.risk_level == RiskLevel.L1

    # L1 白名单 App 后台语义写
    bg_comp = await engine.decide(
        policy,
        mode,
        "computer_act",
        {"action": "click"},
        RiskMetadata(app_bundle_id="com.apple.notes", requires_foreground=False),
    )
    assert bg_comp.action == expected_bg_comp
    assert bg_comp.risk_level == RiskLevel.L1

    # L2 外站浏览器写
    ext_br = await engine.decide(
        policy,
        mode,
        "browser_act",
        {"action": "submit"},
        RiskMetadata(url_origin="https://github.com"),
    )
    assert ext_br.action == expected_ext_browser
    assert ext_br.risk_level == RiskLevel.L2

    # L2 切前台 Computer Use
    fg_comp = await engine.decide(
        policy,
        mode,
        "computer_act",
        {"action": "hotkey"},
        RiskMetadata(app_bundle_id="com.apple.notes", requires_foreground=True),
    )
    assert fg_comp.action == expected_fg_comp
    assert fg_comp.risk_level == RiskLevel.L2

    # browser_handoff 永远需要人工接力（即使 full_access 也不自动放行）
    handoff = await engine.decide(
        policy,
        mode,
        "browser_handoff",
        {},
        RiskMetadata(url_origin="https://accounts.example.com", handoff_reason="passkey"),
    )
    assert handoff.action == PermissionAction.ASK
    assert handoff.risk_level == RiskLevel.L2


async def test_smart_auto_falls_back_to_ask_when_harness_unsupported(tmp_path: Path) -> None:
    _, _, policy = _setup_workspace(tmp_path)
    engine = PermissionEngine()
    meta = RiskMetadata(harness_supports_smart_auto=False)

    edit_res = await engine.decide(policy, "smart_auto", "edit", {"file_path": "src/main.py"}, meta)
    assert edit_res.action == PermissionAction.ASK
    assert edit_res.effective_mode == "ask"
    assert edit_res.fallback_applied is True

    shell_res = await engine.decide(policy, "smart_auto", "bash", {"command": "git status"}, meta)
    assert shell_res.action == PermissionAction.ASK
    assert shell_res.effective_mode == "ask"

    # L0 只读在回退 ask 后仍然放行
    read_res = await engine.decide(policy, "smart_auto", "read_file", {"file_path": "src/main.py"}, meta)
    assert read_res.action == PermissionAction.ALLOW


async def test_full_access_requires_host_safety_flag(tmp_path: Path) -> None:
    _, _, policy = _setup_workspace(tmp_path, allow_full_access=False)
    engine = PermissionEngine()

    res = await engine.decide(policy, "full_access", "bash", {"command": "git push origin main"})
    assert res.action == PermissionAction.ASK
    assert res.effective_mode == "ask"
    assert res.fallback_applied is True
    assert res.reason_code == "full_access_disabled_by_host"


async def test_localhost_origin_spoof_rejected_as_external_l2(tmp_path: Path) -> None:
    _, _, policy = _setup_workspace(tmp_path)
    engine = PermissionEngine()

    for spoofed in (
        "http://localhost.evil.com",
        "http://127.0.0.1.attacker.io",
        "file:///etc/passwd",
        "javascript:alert(1)",
    ):
        res = await engine.decide(policy, "smart_auto", "browser_act", {}, RiskMetadata(url_origin=spoofed))
        assert res.action == PermissionAction.ASK
        assert res.risk_level == RiskLevel.L2


async def test_sensitive_worktree_paths_and_dotdot_traversal_elevated_to_l2(tmp_path: Path) -> None:
    outside = tmp_path / "outside.txt"
    outside.write_text("external", encoding="utf-8")
    _, _, policy = _setup_workspace(tmp_path)
    engine = PermissionEngine()

    for target in (".git/hooks/pre-commit", ".git/config", ".env", ".env.local", "../outside.txt"):
        for mode in ("accept_edits", "smart_auto"):
            res = await engine.decide(policy, mode, "edit", {"file_path": target})
            assert res.action == PermissionAction.ASK
            assert res.risk_level == RiskLevel.L2


@pytest.mark.parametrize(
    ("tool", "args", "meta"),
    [
        ("computer_act", {}, RiskMetadata(app_bundle_id="com.1password.1password", app_name="1Password")),
        ("computer_state", {}, RiskMetadata(app_bundle_id="com.bitwarden.desktop", app_name="Bitwarden")),
        ("computer_act", {}, RiskMetadata(app_bundle_id="com.apple.keychainaccess", app_name="Keychain Access")),
        ("computer_act", {}, RiskMetadata(app_bundle_id="org.keepassxc.keepassxc", app_name="KeePassXC")),
        ("computer_state", {}, RiskMetadata(app_bundle_id="com.apple.Passwords", app_name="Passwords")),
        ("computer_act", {}, RiskMetadata(app_bundle_id="com.apple.SystemSettings", app_name="System Settings")),
        ("browser_act", {}, RiskMetadata(url_origin="https://vault.bitwarden.com")),
        ("browser_act", {}, RiskMetadata(url_origin="chrome://settings/passwords")),
        ("read_file", {"file_path": "~/.ssh/id_rsa"}, RiskMetadata()),
        ("read_file", {"file_path": "~/.ssh/id_ed25519"}, RiskMetadata()),
        ("read_file", {"file_path": "~/.gnupg/private-keys-v1.d/key.key"}, RiskMetadata()),
        ("read_file", {"file_path": "~/Library/Keychains/login.keychain-db"}, RiskMetadata()),
        ("bash", {"command": "echo $(cat ~/.ssh/id_rsa)"}, RiskMetadata()),
        ("bash", {"command": 'bash -c "cat ~/.ssh/id_rsa"'}, RiskMetadata()),
        ("bash", {"command": "security dump-keychain"}, RiskMetadata()),
        ("bash", {"command": 'eval "security dump-keychain"'}, RiskMetadata()),
        ("bash", {"command": "exec security dump-keychain"}, RiskMetadata()),
        ("bash", {"command": "env security find-generic-password -w"}, RiskMetadata()),
        ("bash", {"command": "sudo tccutil reset All"}, RiskMetadata()),
        ("bash", {"command": 'su root -c "security dump-keychain"'}, RiskMetadata()),
        ("bash", {"command": "doas tccutil reset All"}, RiskMetadata()),
        ("bash", {"command": "command op item get foo"}, RiskMetadata()),
        ("bash", {"command": "nohup bw unlock"}, RiskMetadata()),
        ("bash", {"command": "xargs security dump-keychain"}, RiskMetadata()),
    ],
)
async def test_l3_hard_block_unbypassable_even_under_full_access(
    tmp_path: Path,
    tool: str,
    args: dict[str, Any],
    meta: RiskMetadata,
) -> None:
    _, _, policy = _setup_workspace(tmp_path, allow_full_access=True)
    engine = PermissionEngine()

    decision = await engine.decide(policy, "full_access", tool, args, meta)
    assert decision.action == PermissionAction.HARD_BLOCKED_L3
    assert decision.risk_level == RiskLevel.L3
    assert decision.error_code == DomainErrorCode.HARD_BLOCKED_L3

    with pytest.raises(HardBlockedL3Error) as exc_info:
        await engine.enforce(policy, "full_access", tool, args, meta)
    assert exc_info.value.code == DomainErrorCode.HARD_BLOCKED_L3
    assert exc_info.value.http_status == 403


async def test_l3_blocks_ello_db_and_symlink_escape_under_full_access(tmp_path: Path) -> None:
    worktree, ello_home, policy = _setup_workspace(tmp_path, allow_full_access=True)
    outside = tmp_path / "outside_dir"
    outside.mkdir()
    secret = outside / "credentials.txt"
    secret.write_text("token=abc", encoding="utf-8")

    # 1. $ELLO_HOME/ello.db 及 WAL
    for db_target in (str(ello_home / "ello.db"), str(ello_home / "ello.db-wal")):
        res = await engine_decide_l3(policy, "edit", {"file_path": db_target})
        assert res == DomainErrorCode.HARD_BLOCKED_L3

    # 2. 工作区内指向外部的符号链接/NTFS Junction（直接链接 + 子目录 symlink/.. 逃逸 + 悬空逃逸链接）
    dir_link = worktree / "sub"
    create_dir_link_or_junction(dir_link, outside)
    escape_targets: list[str] = ["sub/../outside_dir/credentials.txt"]

    direct_link = worktree / "escape.txt"
    has_file_symlink = try_create_file_symlink(direct_link, secret)
    if has_file_symlink:
        escape_targets.append("escape.txt")
        dangling_link = worktree / "dangling"
        dangling_link.symlink_to(tmp_path / "nonexistent_outside" / "pwn.txt")
        escape_targets.append("dangling")

    for target in escape_targets:
        assert await engine_decide_l3(policy, "read_file", {"file_path": target}) == DomainErrorCode.HARD_BLOCKED_L3
        assert await engine_decide_l3(policy, "edit", {"file_path": target}) == DomainErrorCode.HARD_BLOCKED_L3

    # 3. 合法工作区内符号链接指向普通工作区文件允许放行，指向 .env 则升格 L2（需文件软链特权）
    if has_file_symlink:
        engine = PermissionEngine()
        safe_link = worktree / "main_alias.py"
        safe_link.symlink_to(worktree / "src" / "main.py")
        ok = await engine.decide(policy, "accept_edits", "edit", {"file_path": "main_alias.py"})
        assert ok.action == PermissionAction.ALLOW
        assert ok.risk_level == RiskLevel.L1

        dotenv_link = worktree / "benign_alias.txt"
        dotenv_link.symlink_to(worktree / ".env")
        caught = await engine.decide(policy, "accept_edits", "edit", {"file_path": "benign_alias.txt"})
        assert caught.action == PermissionAction.ASK
        assert caught.risk_level == RiskLevel.L2


async def engine_decide_l3(policy: PermissionPolicy, tool: str, args: dict[str, Any]) -> DomainErrorCode | None:
    engine = PermissionEngine()
    decision = await engine.decide(policy, "full_access", tool, args)
    assert decision.action == PermissionAction.HARD_BLOCKED_L3
    assert decision.risk_level == RiskLevel.L3
    return decision.error_code


async def test_permissions_blocks_windows_extended_prefix_ads_trailing_dots_and_drive_relative(
    tmp_path: Path,
) -> None:
    """回归 B2/B3：拦截 `\\\\?\\` 扩展前缀、NTFS ADS 冒号流、Windows 尾部点号/空格及驱动器相对路径绕过。"""
    worktree, ello_home, policy = _setup_workspace(tmp_path, allow_full_access=True)
    outside = tmp_path / "outside_dir"
    outside.mkdir(parents=True, exist_ok=True)
    (outside / "credentials.txt").write_text("token=abc", encoding="utf-8")
    create_dir_link_or_junction(worktree / "sub_ext", outside)

    engine = PermissionEngine()

    # 1. NTFS ADS 与尾部点号/空格对敏感工作区文件 -> 至少 L2（smart_auto 必须弹窗审批，绝不放行）
    for sensitive_bypass in (
        "newkey.pem::$DATA",
        ".env:hidden_stream",
        ".git/config:alt",
        r".git\config:alt",
        "newkey.pem.",
        "newkey.pem   ",
        "plain.txt:hidden_stream",
        "C:foo",
        "E:bar",
    ):
        dec = await engine.decide(policy, "smart_auto", "read_file", {"file_path": sensitive_bypass})
        assert dec.action == PermissionAction.ASK, f"Expected ASK for {sensitive_bypass!r}, got {dec}"
        assert dec.risk_level == RiskLevel.L2

    # 2. L3 红线在 ADS、尾部点号与 \\?\ 扩展前缀下依然保持绝对硬阻断（full_access 亦不可绕过）
    ssh_dir = tmp_path / "home" / ".ssh"
    ssh_dir.mkdir(parents=True, exist_ok=True)
    (ssh_dir / "new.pem").write_text("PRIVATE", encoding="utf-8")
    (ssh_dir / "id_rsa").write_text("PRIVATE", encoding="utf-8")

    l3_targets = [
        f"{ello_home / 'ello.db-wal'}::$DATA",
        f"{ssh_dir / 'new.pem'}::$DATA",
        r".ssh\new.pem::$DATA",
        f"{ssh_dir / 'id_rsa'}.",
        f"\\\\?\\{ello_home / 'ello.db'}",
        f"\\\\?\\{worktree / 'sub_ext' / '..' / 'outside_dir' / 'credentials.txt'}",
    ]
    for target in l3_targets:
        code = await engine_decide_l3(policy, "read_file", {"file_path": target})
        assert code == DomainErrorCode.HARD_BLOCKED_L3, f"Expected L3 for {target!r}"


@pytest.mark.parametrize("platform_name", ["win32", "darwin"])
async def test_engine_allows_everyday_colon_l1_commands_under_smart_auto(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
    platform_name: str,
) -> None:
    """回归 R1：smart_auto 模式下含冒号的日常只读 L1 命令在 Windows 与 darwin 下均自动放行，不误触发 ADS 审批。"""
    worktree, _, policy = _setup_workspace(tmp_path)
    (worktree / "tests" / "unit").mkdir(parents=True, exist_ok=True)
    (worktree / "tests" / "test_foo.py").write_text("def test_bar(): pass\n", encoding="utf-8")
    (worktree / "tests" / "unit" / "test_a.py").write_text("def test_b(): pass\n", encoding="utf-8")

    monkeypatch.setattr(sys, "platform", platform_name)
    engine = PermissionEngine()

    for cmd in (
        "pytest tests/test_foo.py::test_bar",
        "uv run pytest tests/unit/test_a.py::test_b",
        "git show HEAD:README.md",
        "git log --format=%H:%s -n 5",
        'rg "TODO:" src/',
        'grep "error:" src/main.py',
        'echo "key:value"',
    ):
        dec = await engine.decide(policy, "smart_auto", "bash", {"command": cmd})
        assert dec.action == PermissionAction.ALLOW, f"Expected ALLOW on {platform_name} for {cmd!r}, got {dec}"
        assert dec.risk_level == RiskLevel.L1
