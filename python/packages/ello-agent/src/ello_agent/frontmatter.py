"""`---` 包围的 YAML frontmatter 加 Markdown 正文的拆分；Agent 定义与 Skill 的加载器共用。"""

import yaml
from frontmatter.default_handlers import YAMLHandler

_HANDLER = YAMLHandler()


def split_frontmatter(text: str) -> tuple[dict[str, object], str]:
    """拆分 YAML frontmatter 与正文，返回映射和去掉首尾空白的正文。

    Raises:
        ValueError: 没有 frontmatter、YAML 非法或 frontmatter 不是映射。
    """
    if not _HANDLER.detect(text):
        raise ValueError("missing YAML frontmatter")
    raw_fm, content = _HANDLER.split(text)
    try:
        fields = yaml.safe_load(raw_fm) or {}
    except yaml.YAMLError as exc:
        raise ValueError(f"invalid YAML frontmatter: {str(exc).splitlines()[0]}") from exc
    if not isinstance(fields, dict):
        raise ValueError("frontmatter must be a mapping")
    return fields, content.strip()
