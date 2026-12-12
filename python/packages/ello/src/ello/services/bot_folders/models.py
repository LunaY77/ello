# pyright: strict
"""左侧栏 Bot 文件夹分类领域模型与 HTTP DTO。"""

from __future__ import annotations

from pydantic import BaseModel, ConfigDict, Field, field_validator

BOT_FOLDER_NAME_MAX_LENGTH = 64


class _FrozenModel(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")


def normalize_bot_folder_name(raw: str) -> str:
    """规范化并校验文件夹名称（去首尾空白，长度 1..64）。"""
    cleaned = raw.strip()
    if not cleaned:
        raise ValueError("Folder name must not be empty.")
    if len(cleaned) > BOT_FOLDER_NAME_MAX_LENGTH:
        raise ValueError(f"Folder name must be at most {BOT_FOLDER_NAME_MAX_LENGTH} characters.")
    return cleaned


class BotFolderView(_FrozenModel):
    """Bot 文件夹只读视图。"""

    id: str
    name: str
    position: int = Field(ge=0)
    revision: int = Field(ge=1)
    created_at: str
    updated_at: str


class BotFolderListResponse(_FrozenModel):
    """按 `position ASC` 排序的 Bot 文件夹列表响应。"""

    items: tuple[BotFolderView, ...] = ()


class CreateBotFolderInput(_FrozenModel):
    """创建 Bot 文件夹入参；可选指定位序与原子归入的 `bot_ids`。"""

    name: str = Field(min_length=1, max_length=BOT_FOLDER_NAME_MAX_LENGTH)
    position: int | None = Field(default=None, ge=0)
    bot_ids: tuple[str, ...] = ()

    @field_validator("name", mode="before")
    @classmethod
    def _validate_name(cls, value: object) -> object:
        if isinstance(value, str):
            return normalize_bot_folder_name(value)
        return value


class UpdateBotFolderInput(_FrozenModel):
    """重命名或调整文件夹位序的 PATCH 入参。"""

    name: str | None = Field(default=None, min_length=1, max_length=BOT_FOLDER_NAME_MAX_LENGTH)
    position: int | None = Field(default=None, ge=0)
    expected_revision: int | None = Field(default=None, ge=1)

    @field_validator("name", mode="before")
    @classmethod
    def _validate_name(cls, value: object) -> object:
        if isinstance(value, str):
            return normalize_bot_folder_name(value)
        return value


class ReorderBotFoldersInput(_FrozenModel):
    """批量重排左侧栏文件夹顺序入参。"""

    ordered_ids: tuple[str, ...] = ()


class MarkBotFolderReadResponse(_FrozenModel):
    """批量将文件夹内全部 Bot 未读会话标为已读的结果。"""

    folder_id: str
    marked_session_count: int = Field(default=0, ge=0)


__all__ = [
    "BOT_FOLDER_NAME_MAX_LENGTH",
    "BotFolderListResponse",
    "BotFolderView",
    "CreateBotFolderInput",
    "MarkBotFolderReadResponse",
    "ReorderBotFoldersInput",
    "UpdateBotFolderInput",
    "normalize_bot_folder_name",
]
