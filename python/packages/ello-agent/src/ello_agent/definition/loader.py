"""从 Markdown + YAML frontmatter 加载 AgentDefinition；正文即提示词。"""

from pathlib import Path

from loguru import logger

from ello_agent.frontmatter import split_frontmatter

from .model import AgentDefinition


def load_agent_definition(path: Path) -> AgentDefinition:
    """解析 Agent 定义文件。

    Raises:
        ValueError: 文件没有 frontmatter、YAML 非法、frontmatter 不是映射，或字段校验失败。
    """
    try:
        definition = _parse_definition(path)
    except ValueError as exc:
        logger.debug("Failed to load agent definition {}: {}", path, exc)
        raise ValueError(f"{path}: {exc}") from exc
    logger.debug("Loaded agent definition name={} path={}", definition.name, path)
    return definition


def _parse_definition(path: Path) -> AgentDefinition:
    fields, body = split_frontmatter(path.read_text(encoding="utf-8"))
    if "prompt" in fields:
        raise ValueError("the prompt is the Markdown body, not a frontmatter field")
    fields.setdefault("name", path.stem)
    if fields["name"] != path.stem:
        raise ValueError("名字与文件名不符")
    return AgentDefinition.model_validate({**fields, "prompt": body})
