"""Agent 生命周期内固定的工具集合，以及从原生 parts 重算的通用展示。"""

from collections.abc import Iterable
from pathlib import Path

from pydantic import ValidationError
from pydantic_ai.messages import RetryPromptPart, ToolCallPart, ToolReturnPart
from pydantic_ai.tools import ToolDefinition

from .base import AnyTool, TaskAccepted, ToolDisplay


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

    def describe_call(self, part: ToolCallPart, cwd: Path | None = None) -> ToolDisplay:
        """调用的通用展示；工具未知或参数无效时只显示工具名。"""
        tool = self.get(part.tool_name)
        if tool is None:
            return ToolDisplay(title=part.tool_name)
        try:
            args = tool.args_type.model_validate_json(part.args_as_json_str())
        except ValidationError:
            return ToolDisplay(title=tool.name)
        return tool.display(args, cwd)

    def describe_result(self, part: ToolReturnPart | RetryPromptPart) -> str | None:
        """成功结果的一行摘要，从 metadata（文本输出为 content）重算。

        先按工具的输出类型解析，失败时再按 `TaskAccepted` 解析，同一工具的阻塞与后台结果都能回放。
        失败、参数重试、工具未知，或 metadata 两者都不符合（例如回放旧会话）时返回 None。
        """
        if not isinstance(part, ToolReturnPart) or part.outcome != "success":
            return None
        tool = self.get(part.tool_name)
        if tool is None:
            return None
        output = part.content if part.metadata is None else part.metadata
        try:
            return tool.result_summary(tool.output_adapter.validate_python(output))
        except ValidationError:
            pass
        try:
            return f"Running in background (task {TaskAccepted.model_validate(part.metadata).task_id})"
        except ValidationError:
            return None
