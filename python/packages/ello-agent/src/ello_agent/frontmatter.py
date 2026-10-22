"""`---` 包围的 YAML frontmatter 加 Markdown 正文的拆分；Agent 定义与 Skill 的加载器共用。"""

import re

import yaml

_FRONTMATTER = re.compile(r"\A---\r?\n(.*?)\r?\n---\r?\n?(.*)\Z", re.DOTALL)


def split_frontmatter(text: str) -> tuple[dict[str, object], str]:
    """拆分 YAML frontmatter 与正文，返回映射和去掉首尾空白的正文。

    Raises:
        ValueError: 没有 frontmatter、YAML 非法或 frontmatter 不是映射。
    """
    match = _FRONTMATTER.match(text)
    if match is None:
        raise ValueError("missing YAML frontmatter")
    try:
        fields = yaml.safe_load(match[1]) or {}
    except yaml.YAMLError as exc:
        raise ValueError(f"invalid YAML frontmatter: {str(exc).splitlines()[0]}") from None
    if not isinstance(fields, dict):
        raise ValueError("frontmatter must be a mapping")
    return fields, match[2].strip()
