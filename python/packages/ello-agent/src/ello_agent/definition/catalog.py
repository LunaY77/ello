"""BuiltinCatalog：按 ref 加载定义文件、用户级定义或内置定义。"""

from pathlib import Path
from typing import TYPE_CHECKING

from .loader import load_agent_definition, load_builtin_definition
from .model import AgentDefinition

if TYPE_CHECKING:
    from ello_agent.library import UserLibrary


class BuiltinCatalog:
    """以 `/` 开头的 ref 是定义文件的绝对路径；其余是名称，先查用户级定义（可以同名覆盖内置定义），再查内置定义。"""

    def __init__(self, library: "UserLibrary | None" = None) -> None:
        self._library = library

    def load(self, ref: str) -> AgentDefinition:
        """加载 ref 指向的定义。

        Raises:
            FileNotFoundError: 没有该定义或文件不存在。
            ValueError: 定义文件的 frontmatter 或字段不合法（含 YAML 语法错误）。
        """
        if ref.startswith("/"):
            return load_agent_definition(Path(ref))
        if self._library is not None and (definition := self._library.definition(ref)) is not None:
            return definition
        return load_builtin_definition(ref)
