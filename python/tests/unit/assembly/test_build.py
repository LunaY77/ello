"""控制面装配根测试：Paths、build / AppRuntime 配置校验、4 Harness 注册、日志与 5 步有序停机。"""

from __future__ import annotations

import json
import re
import subprocess
import sys
from collections.abc import AsyncIterator, Iterator
from pathlib import Path

import pytest
from loguru import logger

from ello.assembly import AppRuntime, Paths, build_runtime
from ello_agent.errors import ModelConfigError

USER_CONFIG = """
[models.roles]
primary = "flash"

[models.profiles.flash]
base_url="https://example.invalid/v1"
api_model = "flash-model"

[models.profiles.pro]
base_url="https://example.invalid/v1"
api_model = "pro-model"
"""


@pytest.fixture(autouse=True)
def _restore_logging() -> Iterator[None]:
    """build 会替换全部 Loguru handler；测试结束后恢复默认的 stderr handler。"""
    yield
    logger.remove()
    logger.add(sys.stderr)


@pytest.fixture(autouse=True)
async def _close_assemblies(monkeypatch: pytest.MonkeyPatch) -> AsyncIterator[None]:
    """测试结束后关闭本模块构造的全部 AppRuntime。"""
    built: list[AppRuntime] = []
    original = build_runtime

    def tracking(paths: Paths) -> AppRuntime:
        built.append(cp := original(paths))
        return cp

    monkeypatch.setitem(globals(), "build_runtime", tracking)
    yield
    for cp in built:
        await cp.close()


@pytest.fixture
def paths(tmp_path: Path) -> Paths:
    home = tmp_path / "home"
    home.mkdir()
    (home / "config.toml").write_text(USER_CONFIG)
    (home / "config.toml").chmod(0o600)
    return Paths(home)


def test_paths_layout_and_environment(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    p = Paths(tmp_path)
    assert (p.config, p.sessions, p.logs, p.run) == (
        tmp_path / "config.toml",
        tmp_path / "sessions",
        tmp_path / "logs",
        tmp_path / "run",
    )
    assert Paths.from_env({"ELLO_HOME": "/srv/ello"}).home == Path("/srv/ello")
    monkeypatch.setenv("HOME", str(tmp_path))
    if sys.platform == "win32":
        monkeypatch.setenv("USERPROFILE", str(tmp_path))
    assert Paths.from_env({}).home == tmp_path / ".ello"


async def test_build_assembles_control_plane_with_four_harnesses(paths: Paths) -> None:
    cp = build_runtime(paths)
    assert (cp.paths, cp.config.models.roles.primary) == (paths, "flash")
    assert cp.harness_registry.registered_ids() == ("native", "claude", "codex", "agy")
    if sys.platform == "win32":
        assert (paths.run / "bin" / "rg.exe").is_file()
    else:
        assert (paths.run / "bin" / "rg").is_symlink()

    report = await cp.start(start_internal_bridge=False, start_workflows=False, start_connectors=False)
    assert len(report.interrupted_run_ids) == 0
    shutdown = await cp.close()
    assert shutdown.db_closed is True
    assert shutdown.remaining_tasks == 0


def test_build_without_user_config(tmp_path: Path) -> None:
    with pytest.raises(ModelConfigError):
        build_runtime(Paths(tmp_path / "empty"))


def test_invalid_user_config_names_the_file(paths: Paths) -> None:
    paths.config.write_text("primary_model = ")
    with pytest.raises(ValueError, match=f"^{re.escape(str(paths.config))}:"):
        build_runtime(paths)
    paths.config.write_text('primary_model = "missing"')
    with pytest.raises(ValueError, match=f"^{re.escape(str(paths.config))}:"):
        build_runtime(paths)


def test_unwritable_home_is_an_os_error(tmp_path: Path) -> None:
    (tmp_path / "home").write_text("not a directory")
    with pytest.raises(OSError):
        build_runtime(Paths(tmp_path / "home"))


@pytest.mark.skipif(sys.platform == "win32", reason="POSIX 权限位 (chmod 600) 告警仅在 POSIX 平台触发")
def test_library_logging_is_disabled_until_build(paths: Paths) -> None:
    """库内 warning（配置权限提示）：build 之前不输出；build 先初始化日志再读配置。"""
    paths.config.chmod(0o644)
    paths.run.mkdir()
    (paths.run / "api.token").write_text("")
    script = (
        "import sys\n"
        "from pathlib import Path\n"
        "from loguru import logger\n"
        "from ello.assembly import Paths, build_runtime\n"
        "from ello.config import ElloConfig\n"
        "paths = Paths(Path(sys.argv[1]))\n"
        "ElloConfig.load(paths.config)\n"
        "print('built', file=sys.stderr)\n"
        "build_runtime(paths)\n"
        "ElloConfig.load(paths.config)\n"
        "logger.complete()\n"
    )
    result = subprocess.run(  # noqa: S603  # 测试子进程执行受控 Python 诊断脚本
        [sys.executable, "-c", script, str(paths.home)], capture_output=True, text=True, check=True
    )
    before, _ = result.stderr.split("built\n")
    assert "chmod 600" not in before
    records = [json.loads(line)["record"] for line in (paths.logs / "ello.log").read_text().splitlines()]
    assert len(records) == 2
    assert all("chmod 600" in r["message"] and r["name"] == "ello.core.settings" for r in records)
