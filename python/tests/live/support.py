"""live 测试共用：测试档案名，以及在临时 ELLO_HOME 写一份指向它的配置。"""

import os
from pathlib import Path

from ello.assembly import Paths

PROFILE = os.environ.get("ELLO_LIVE_PROFILE", "deepseek-v4.1-flash")
"""本机配置中的模型档案名；`primary_model` 指向它。"""


def write_config(home: Path, extra: str = "") -> None:
    """复制 `$ELLO_HOME/config.toml`（缺省 `~/.ello`），把 `primary_model` 换成 PROFILE，末尾追加 extra。"""
    home.mkdir(parents=True, exist_ok=True)
    source = Paths.from_env().config.read_text()
    lines = [line for line in source.splitlines() if not line.startswith("primary_model")]
    (home / "config.toml").write_text(f'primary_model = "{PROFILE}"\n' + "\n".join(lines) + f"\n{extra}\n")
    (home / "config.toml").chmod(0o600)
