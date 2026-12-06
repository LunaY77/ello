# pyright: strict
"""工作区目录树、强 ETag 文件读写、安全 CRUD 与检索 HTTP DTO。"""

from __future__ import annotations

from pydantic import BaseModel, ConfigDict, Field, field_validator

from ello.services.workspace.files import (
    DirectoryCreateResponse,
    FileContentResponse,
    RenamePathResponse,
    TreeResponse,
)
from ello.services.workspace.search import SearchMode, SearchResponse


def _require_non_blank(value: str, label: str = "path") -> str:
    if not value.strip():
        raise ValueError(f"{label} must not be blank.")
    return value


class WriteFileContentRequest(BaseModel):
    """`PUT /v1/worktrees/{wid}/files/content` 请求载荷（强制 `expected_etag` 与 `extra="forbid"`）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    path: str = Field(min_length=1)
    content: str
    expected_etag: str

    @field_validator("path")
    @classmethod
    def _validate_non_blank_path(cls, value: str) -> str:
        return _require_non_blank(value, "File path")


class CreateFileRequest(BaseModel):
    """`POST /v1/worktrees/{wid}/files` 请求载荷。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    path: str = Field(min_length=1)
    content: str = ""
    create_parents: bool = False

    @field_validator("path")
    @classmethod
    def _validate_non_blank_path(cls, value: str) -> str:
        return _require_non_blank(value, "File path")


class CreateDirRequest(BaseModel):
    """`POST /v1/worktrees/{wid}/dirs` 请求载荷。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    path: str = Field(min_length=1)
    parents: bool = True

    @field_validator("path")
    @classmethod
    def _validate_non_blank_path(cls, value: str) -> str:
        return _require_non_blank(value, "Directory path")


class RenamePathRequest(BaseModel):
    """`POST /v1/worktrees/{wid}/files/rename` 请求载荷。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    src_path: str = Field(min_length=1)
    dst_path: str = Field(min_length=1)
    overwrite: bool = False

    @field_validator("src_path", "dst_path")
    @classmethod
    def _validate_non_blank_paths(cls, value: str) -> str:
        return _require_non_blank(value, "Path")


__all__ = [
    "CreateDirRequest",
    "CreateFileRequest",
    "DirectoryCreateResponse",
    "FileContentResponse",
    "RenamePathRequest",
    "RenamePathResponse",
    "SearchMode",
    "SearchResponse",
    "TreeResponse",
    "WriteFileContentRequest",
]
