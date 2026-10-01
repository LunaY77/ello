"""从 Markdown + YAML frontmatter 加载 AgentDefinition；正文即提示词。"""

import re
from importlib import resources
from pathlib import Path

import yaml

from .model import AgentDefinition

_FRONTMATTER = re.compile(r"\A---\r?\n(.*?)\r?\n---\r?\n?(.*)\Z", re.DOTALL)


def load_agent_definition(path: Path) -> AgentDefinition:
    """解析 Agent 定义文件。

    Raises:
        ValueError: 文件没有 frontmatter、frontmatter 不是合法 YAML 或不是映射，或字段校验失败。
    """
    return _parse(path.read_text(encoding="utf-8"), str(path))


def load_builtin_definition(name: str) -> AgentDefinition:
    """加载随包分发的内置定义，例如 `ello`。

    Raises:
        FileNotFoundError: 没有该名称的内置定义。
    """
    source = resources.files(__package__).joinpath("builtin", f"{name}.md")
    if not source.is_file():
        raise FileNotFoundError(f"No builtin agent definition named {name!r}")
    return _parse(source.read_text(encoding="utf-8"), f"builtin:{name}")


def _parse(text: str, origin: str) -> AgentDefinition:
    match = _FRONTMATTER.match(text)
    if match is None:
        raise ValueError(f"{origin}: missing YAML frontmatter")
    try:
        fields = yaml.safe_load(match[1]) or {}
    except yaml.YAMLError as exc:
        raise ValueError(f"{origin}: invalid YAML: {exc}") from exc
    if not isinstance(fields, dict):
        raise ValueError(f"{origin}: frontmatter must be a mapping")
    if "prompt" in fields:
        raise ValueError(f"{origin}: the prompt is the Markdown body, not a frontmatter field")
    return AgentDefinition.model_validate({**fields, "prompt": match[2].strip()})
