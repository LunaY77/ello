"""从 Markdown + YAML frontmatter 加载 AgentSpec 与 AgentDefinition；正文即提示词。"""

from pathlib import Path

from loguru import logger

from ello_agent.frontmatter import split_frontmatter

from .model import AgentDefinition, AgentSpec


def load_agent_spec(path: Path) -> AgentSpec:
    """解析纯内核 AgentSpec 文件（拒绝任何宿主字段）。

    Raises:
        ValueError: 文件没有 frontmatter、YAML 非法、frontmatter 不是映射或字段校验失败。
    """
    return _load(path, AgentSpec)


def load_agent_definition(path: Path) -> AgentDefinition:
    """解析完整 AgentDefinition 文件。

    Raises:
        ValueError: 文件没有 frontmatter、YAML 非法、frontmatter 不是映射或字段校验失败。
    """
    return _load(path, AgentDefinition)


def _load[SpecT: AgentSpec](path: Path, model_type: type[SpecT]) -> SpecT:
    try:
        loaded = _parse(path, model_type)
    except (ValueError, TypeError) as exc:
        logger.debug("Failed to load {} from {}: {}", model_type.__name__, path, exc)
        raise ValueError(f"{path}: {exc}") from exc
    logger.debug("Loaded {} name={} path={}", model_type.__name__, loaded.name, path)
    return loaded


def _parse[SpecT: AgentSpec](path: Path, model_type: type[SpecT]) -> SpecT:
    fields, body = split_frontmatter(path.read_text(encoding="utf-8"))
    if "prompt" in fields:
        raise ValueError("the prompt is the Markdown body, not a frontmatter field")
    fields.setdefault("name", path.stem)
    if fields["name"] != path.stem:
        raise ValueError("名字与文件名不符")
    return model_type.model_validate({**fields, "prompt": body})
