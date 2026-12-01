"""记忆的领域模型：topic 的元数据与正文、无效文件、一次写入的内容与一次已提交的修改。"""

from datetime import datetime
from enum import StrEnum
from pathlib import Path
from typing import Annotated, Literal

from pydantic import BaseModel, ConfigDict, StringConstraints, field_validator

MAX_TOPICS = 120
"""有效 topic 的数量上限；与描述长度一起把索引限制在约 24 KB。"""

NAME_PATTERN = r"^[a-z0-9]+(-[a-z0-9]+)*$"
MAX_NAME = 64
MAX_DESCRIPTION = 120
MAX_BODY = 8000


class MemoryType(StrEnum):
    """四类封闭分类；索引按这个顺序排列。"""

    USER = "user"
    FEEDBACK = "feedback"
    PROJECT = "project"
    REFERENCE = "reference"


type MemoryMaintenance = Literal["auto", "manual"]
"""记忆维护模式：`auto` 允许自动 tidy 整理，`manual` 受保护并在自动整理时跳过。"""


class _Model(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")


class MemoryTopic(_Model):
    """一个有效 topic 的元数据；正文由 `MemoryStore.read` 按需读取。"""

    name: str
    description: str
    type: MemoryType
    project: Path | None
    revision: str
    """文件字节 SHA-256 的前 12 个十六进制字符。"""
    updated_at: datetime
    """文件 mtime（UTC）。"""
    maintenance: MemoryMaintenance = "auto"
    """维护策略：`manual` 表示人工精修条目，自动 tidy 必须跳过。"""


class LoadedTopic(_Model):
    """一个 topic 与它去掉首尾空白的正文。"""

    topic: MemoryTopic
    body: str


class MemoryProblem(_Model):
    """一个被跳过的无效文件；`revision` 用于覆盖修复或删除它，不是普通文件时为 None。"""

    file: str
    message: str
    revision: str | None


class MemoryList(_Model):
    """有效 topic（按类型、名称排序）与无效文件（按文件名排序）。"""

    topics: tuple[MemoryTopic, ...]
    problems: tuple[MemoryProblem, ...]


type TopicName = Annotated[str, StringConstraints(pattern=NAME_PATTERN, max_length=MAX_NAME)]
type TopicDescription = Annotated[
    str, StringConstraints(strip_whitespace=True, min_length=1, max_length=MAX_DESCRIPTION, pattern=r"^[^\r\n]*$")
]
type TopicBody = Annotated[str, StringConstraints(strip_whitespace=True, min_length=1, max_length=MAX_BODY)]


class TopicDraft(_Model):
    """一次写入的内容；工具参数与 store 共用这些约束。"""

    name: TopicName
    description: TopicDescription
    type: MemoryType
    body: TopicBody
    project: Path | None = None
    maintenance: MemoryMaintenance = "auto"

    @field_validator("project")
    @classmethod
    def _absolute(cls, project: Path | None) -> Path | None:
        if project is not None and not project.is_absolute():
            raise ValueError("project must be an absolute path")
        return project


class MemoryChange(_Model):
    """一次已提交的修改；`revision` 是修改后的 revision，删除时为 None。"""

    name: str
    operation: Literal["created", "updated", "deleted"]
    revision: str | None
