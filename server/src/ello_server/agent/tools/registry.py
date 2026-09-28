"""Agent 生命周期内固定的工具集合。"""

from collections.abc import Iterable

from pydantic_ai.tools import ToolDefinition

from .base import AnyTool


class ToolRegistry:
    """按名称查找工具；创建后不可修改，名称重复时抛出 ValueError。"""

    def __init__(self, tools: Iterable[AnyTool] = ()) -> None:
        self._tools: dict[str, AnyTool] = {}
        for tool in tools:
            if tool.name in self._tools:
                raise ValueError(f"Tool name conflict: {tool.name}")
            self._tools[tool.name] = tool
        self.definitions: tuple[ToolDefinition, ...] = tuple(tool.definition() for tool in self._tools.values())

    def get(self, name: str) -> AnyTool | None:
        """按名称查找工具。"""
        return self._tools.get(name)

    def names(self) -> tuple[str, ...]:
        """全部工具名称。"""
        return tuple(self._tools)

    def select(self, names: Iterable[str]) -> "ToolRegistry":
        """按名称挑选子集，保持给定顺序。

        Raises:
            ValueError: 名称不存在。
        """
        unknown = [name for name in names if name not in self._tools]
        if unknown:
            raise ValueError(f"Unknown tools: {', '.join(unknown)}")
        return ToolRegistry(self._tools[name] for name in names)
