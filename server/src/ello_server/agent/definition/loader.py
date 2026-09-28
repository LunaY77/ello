"""从 Markdown + YAML frontmatter 文件加载 AgentDefinition；正文即提示词。"""

import re
from pathlib import Path

import yaml

from .model import AgentDefinition

_FRONTMATTER = re.compile(r"\A---\r?\n(.*?)\r?\n---\r?\n?(.*)\Z", re.DOTALL)


def load_agent_definition(path: Path) -> AgentDefinition:
    """解析 Agent 定义文件。

    Raises:
        ValueError: 文件没有 frontmatter、frontmatter 不是映射，或字段校验失败。
    """
    match = _FRONTMATTER.match(path.read_text(encoding="utf-8"))
    if match is None:
        raise ValueError(f"{path}: missing YAML frontmatter")
    fields = yaml.safe_load(match[1]) or {}
    if not isinstance(fields, dict):
        raise ValueError(f"{path}: frontmatter must be a mapping")
    if "prompt" in fields:
        raise ValueError(f"{path}: the prompt is the Markdown body, not a frontmatter field")
    return AgentDefinition.model_validate({**fields, "prompt": match[2].strip()})
