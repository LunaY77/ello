# pyright: strict
"""Ello 内置极简 `SKILL.md` 资产定位入口（供 `SkillProbeService` 按需发现）。"""

from __future__ import annotations

from pathlib import Path

BUILTIN_SKILLS_ROOT: Path = Path(__file__).resolve().parent

__all__ = ["BUILTIN_SKILLS_ROOT"]
