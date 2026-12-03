# pyright: strict
"""工作区目录树、强 ETag 文件读写与检索 HTTP DTO。"""

from __future__ import annotations

from pydantic import BaseModel, ConfigDict, Field, field_validator

from ello.services.workspace.files import FileContentResponse, TreeResponse
from ello.services.workspace.search import SearchMode, SearchResponse


class WriteFileContentRequest(BaseModel):
    """`PUT /v1/worktrees/{wid}/files/content` 请求载荷（强制 `expected_etag` 与 `extra="forbid"`）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    path: str = Field(min_length=1)
    content: str
    expected_etag: str

    @field_validator("path")
    @classmethod
    def _validate_non_blank_path(cls, value: str) -> str:
        if not value.strip():
            raise ValueError("File path must not be blank.")
        return value


__all__ = [
    "FileContentResponse",
    "SearchMode",
    "SearchResponse",
    "TreeResponse",
    "WriteFileContentRequest",
]
