"""Server 配置：用户层 `config.toml` 与项目层 `.ello/config.toml` 的读取、合并和严格校验。

所有层级使用 `frozen=True, extra="forbid"`，未知键直接报错。本包只被装配根导入。
"""

import stat
import tomllib
from pathlib import Path
from typing import Any, Self

from loguru import logger
from pydantic import BaseModel, ConfigDict, Field, ValidationError, model_validator

from ello_server.agent.context import CompactionPolicy
from ello_server.models.profile import ModelProfile
from ello_server.models.retry import RetryPolicy

# 项目配置来自可能不受信的仓库：模型档案与凭据只能在用户层定义。
_PROJECT_KEYS = frozenset({"primary_model", "auxiliary_model", "context", "model_retry"})

_MERGED_SECTIONS = ("context", "model_retry")


class ElloConfig(BaseModel):
    """会话生效的配置：builtin 默认值之上合并用户层，再合并项目层。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    primary_model: str | None = None
    auxiliary_model: str | None = None
    models: dict[str, ModelProfile] = Field(default_factory=dict)
    model_retry: RetryPolicy = Field(default_factory=RetryPolicy)
    context: CompactionPolicy = Field(default_factory=CompactionPolicy)

    @model_validator(mode="after")
    def _check_roles(self) -> Self:
        for role in (self.primary_model, self.auxiliary_model):
            if role is not None and role not in self.models:
                raise ValueError(f"Model role references unknown profile: {role}")
        return self

    @property
    def roles(self) -> dict[str, str | None]:
        """模型角色到档案名：{"primary": primary_model, "auxiliary": auxiliary_model}。"""
        return {"primary": self.primary_model, "auxiliary": self.auxiliary_model}

    @classmethod
    def load(cls, path: Path) -> Self:
        """读取用户层配置文件；文件不存在时返回空配置。文件对 group 或 other 可读时记录 warning，仍然加载。

        Raises:
            ValueError: TOML 非法或字段校验失败；消息以 `Invalid {path}:` 开头。
        """
        if not path.exists():
            return cls()
        if path.stat().st_mode & (stat.S_IRWXG | stat.S_IRWXO):
            logger.warning("{} may contain API keys and is accessible by other users; run `chmod 600 {}`", path, path)
        return _validated(cls, _toml(path.read_text(encoding="utf-8"), str(path)), str(path))

    def with_project(self, text: str, *, origin: str) -> Self:
        """在本配置（用户层）之上合并项目层 TOML 文本，返回生效配置。

        标量整体替换，`[context]`、`[model_retry]` 按键合并。

        Raises:
            ValueError: TOML 非法、出现项目层不允许的键，或合并结果校验失败；消息以 `Invalid {origin}:` 开头。
        """
        project = _toml(text, origin)
        if forbidden := sorted(project.keys() - _PROJECT_KEYS):
            allowed = ", ".join(sorted(_PROJECT_KEYS))
            raise ValueError(
                f"Invalid {origin}:\nkeys not allowed in project config: {', '.join(forbidden)} (allowed: {allowed})"
            )
        merged = self.model_dump()
        for key, value in project.items():
            merged[key] = {**merged[key], **value} if key in _MERGED_SECTIONS and isinstance(value, dict) else value
        return _validated(type(self), merged, origin)


def _toml(text: str, origin: str) -> dict[str, Any]:
    try:
        return tomllib.loads(text)
    except tomllib.TOMLDecodeError as exc:
        raise ValueError(f"Invalid {origin}:\n{exc}") from exc


def _validated[ConfigT: ElloConfig](cls: type[ConfigT], data: dict[str, Any], origin: str) -> ConfigT:
    try:
        return cls.model_validate(data)
    except ValidationError as exc:
        raise ValueError(f"Invalid {origin}:\n{exc}") from exc
