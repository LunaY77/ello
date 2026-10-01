"""BuiltinCatalog：按 ref 加载内置定义或定义文件。"""

from pathlib import Path

from .loader import load_agent_definition, load_builtin_definition
from .model import AgentDefinition


class BuiltinCatalog:
    """以 `/` 开头的 ref 是定义文件的绝对路径，其余是内置定义名。"""

    def load(self, ref: str) -> AgentDefinition:
        """加载 ref 指向的定义。

        Raises:
            FileNotFoundError: 没有该内置定义或文件不存在。
            ValueError: 定义文件的 frontmatter 或字段不合法（含 YAML 语法错误）。
        """
        return load_agent_definition(Path(ref)) if ref.startswith("/") else load_builtin_definition(ref)
