"""Agent 生命周期内固定的工具集合，以及从工具调用与 tool 消息重算的通用展示。"""

from collections.abc import Iterable
from pathlib import Path

from loguru import logger
from pydantic import ValidationError

from ello_agent.messages import FunctionCallItem, JsonObject, Message

from .base import AnyTool, TaskAccepted, ToolDisplay


class ToolRegistry:
    """按名称查找工具；创建后不可修改，名称重复时抛出 ValueError。"""

    def __init__(self, tools: Iterable[AnyTool] = ()) -> None:
        self._tools: dict[str, AnyTool] = {}
        for tool in tools:
            if tool.name in self._tools:
                raise ValueError(f"Tool name conflict: {tool.name}")
            self._tools[tool.name] = tool
        self.definitions: tuple[JsonObject, ...] = tuple(tool.definition() for tool in self._tools.values())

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
        selected = tuple(names)
        unknown = [name for name in selected if name not in self._tools]
        if unknown:
            raise ValueError(f"Unknown tools: {', '.join(unknown)}")
        return ToolRegistry(self._tools[name] for name in selected)

    def describe_call(self, call: FunctionCallItem | JsonObject, cwd: Path | None = None) -> ToolDisplay:
        """一个工具调用（assistant 消息中的 `tool_calls` 项）的通用展示；工具未知或参数无效时只显示工具名。"""
        name, arguments = call_name(call), call_arguments(call)
        tool = self.get(name)
        if tool is None:
            return ToolDisplay(title=name)
        try:
            args = tool.args_type.model_validate_json(arguments)
        except ValidationError:
            return ToolDisplay(title=tool.name)
        return tool.display(args, cwd)

    def describe_result(self, name: str, result: Message) -> str | None:
        """工具 `name` 的成功结果（tool 消息）的一行摘要，从 metadata（文本输出为 content）重算。

        先区分 `TaskAccepted` 形态，否则按工具的输出类型解析，同一工具的阻塞与后台结果都能回放。
        失败、参数重试、工具未知，或 metadata 两者都不符合时返回 None。
        """
        if result.outcome != "success":
            return None
        tool = self.get(name)
        if tool is None:
            return None
        if (
            isinstance(result.metadata, dict)
            and result.metadata.get("status") == "accepted"
            and "task_id" in result.metadata
        ):
            try:
                accepted = TaskAccepted.model_validate(result.metadata)
            except ValidationError as exc:
                logger.warning("Invalid TaskAccepted metadata for tool {}: {}", name, exc)
                return None
            return f"Running in background (task {accepted.task_id})"
        output = result.content if result.metadata is None else result.metadata
        try:
            return tool.result_summary(tool.output_adapter.validate_python(output))
        except ValidationError as exc:
            logger.warning("Failed to validate output for tool {} in describe_result: {}", name, exc)
            return None


def call_name(call: FunctionCallItem | JsonObject) -> str:
    """工具调用的函数名。"""
    if isinstance(call, FunctionCallItem):
        return call.name
    return str(call.get("name") or "")


def call_arguments(call: FunctionCallItem | JsonObject) -> str:
    """工具调用的参数 JSON；没有参数的调用可能是空串，按空对象处理。"""
    if isinstance(call, FunctionCallItem):
        return call.arguments or "{}"
    return str(call.get("arguments") or "{}")
