# pyright: strict
"""Ello 控制面 Alembic 迁移包。"""

from __future__ import annotations

from pathlib import Path

ALEMBIC_INI_PATH: Path = Path(__file__).resolve().parent / "alembic.ini"

__all__ = ["ALEMBIC_INI_PATH"]
