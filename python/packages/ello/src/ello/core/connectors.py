# pyright: strict
"""外部连接器全局运行时配置模型（平台无关，具体连接器实例在 SQLite `connectors` 表中热管理）。"""

from __future__ import annotations

from pydantic import BaseModel, ConfigDict, Field


class ConnectorsConfig(BaseModel):
    """外部平台连接器控制面默认策略配置（禁止平台硬编码）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    auto_start: bool = True
    default_chunk_chars: int = Field(default=4000, gt=0)
    default_dedupe_window_minutes: int = Field(default=30, gt=0)


__all__ = ["ConnectorsConfig"]
