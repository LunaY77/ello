"""`---` 包围的 YAML frontmatter 加 Markdown 正文的拆分；Agent 定义与 Skill 的加载器共用。"""

from typing import cast

import yaml
from frontmatter.default_handlers import YAMLHandler

_HANDLER = YAMLHandler()


def split_frontmatter(text: str) -> tuple[dict[str, object], str]:
    """拆分 YAML frontmatter 与正文，返回映射和去掉首尾空白的正文。

    Raises:
        ValueError: 没有 frontmatter 或 YAML 非法。
        TypeError: frontmatter 不是映射。
    """
    normalized = text.replace("\r\n", "\n")
    if not _HANDLER.detect(normalized):
        raise ValueError("missing YAML frontmatter")
    raw_fm, content = _HANDLER.split(normalized)
    try:
        loaded: object = yaml.safe_load(raw_fm)
    except yaml.YAMLError as exc:
        raise ValueError(f"invalid YAML frontmatter: {str(exc).splitlines()[0]}") from exc
    if loaded is None:
        return {}, content.strip()
    if not isinstance(loaded, dict):
        raise TypeError("frontmatter must be a mapping")
    return cast(dict[str, object], loaded), content.strip()
