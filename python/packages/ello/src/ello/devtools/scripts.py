"""`[project.scripts]` 的入口：在 python 工作区根目录下依次执行工程命令，任一失败即退出。"""

import os
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[5]
PATHS = ["packages", "tests"]


def lint() -> None:
    """自动修复 lint 问题并格式化代码。"""
    _run(["ruff", "check", "--fix", *PATHS], ["ruff", "format", *PATHS])


def check() -> None:
    """lint、格式、类型、测试和协议生成物漂移检查；与 CI 一致。"""
    _run(
        ["ruff", "check", *PATHS],
        ["ruff", "format", "--check", *PATHS],
        ["pyright", *PATHS],
        ["pytest", "-q"],
        [sys.executable, "-m", "ello.devtools.codegen", "--check"],
    )


def test_live() -> None:
    """调用 `$ELLO_HOME/config.toml` 中配置的真实模型运行 live 测试。"""
    _run(["pytest", "-q", "tests/live", *sys.argv[1:]], env={"ELLO_LIVE_TESTS": "1"})


def _run(*commands: list[str], env: dict[str, str] | None = None) -> None:
    for command in commands:
        print(f"$ {' '.join(command)}", flush=True)
        result = subprocess.run(command, cwd=ROOT, env={**os.environ, **(env or {})})
        if result.returncode != 0:
            sys.exit(result.returncode)
