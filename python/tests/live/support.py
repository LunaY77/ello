"""live 测试共用的配置类型和档案名。"""

import os
from collections.abc import Callable
from pathlib import Path

type WriteConfig = Callable[[Path, str], None]

PROFILE = os.environ.get("ELLO_LIVE_PROFILE", "deepseek-v4.1-flash")
"""本机配置中的模型档案名；`primary_model` 指向它。"""
