"""装配根：部署 profile、目录布局与进程级装配；唯一读取 ELLO_HOME 和用户配置的位置。"""

from .build import Assembly, build
from .paths import Paths
from .profiles import LOCAL, REMOTE, Profile

__all__ = ["LOCAL", "REMOTE", "Assembly", "Paths", "Profile", "build"]
