"""读取 `$ELLO_HOME/config.toml`：模型档案、模型角色、模型请求重试策略和 compaction 参数。

该文件由 Server 独占，所有层级严格校验，未知键直接报错。
"""

import os
import stat
import tomllib
from pathlib import Path
from typing import Self

from loguru import logger
from pydantic import BaseModel, ConfigDict, Field, model_validator

from ello_server.agent.context import CompactionPolicy
from ello_server.models.profile import ModelProfile
from ello_server.models.retry import RetryPolicy


def ello_home() -> Path:
    """Ello 用户目录：`ELLO_HOME`，缺省为 `~/.ello`。"""
    return Path(os.environ.get("ELLO_HOME") or Path.home() / ".ello")


class ElloConfig(BaseModel):
    """`config.toml` 的全部内容。"""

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

    @classmethod
    def load(cls, path: Path | None = None) -> Self:
        """读取配置文件；文件不存在时返回空配置。

        文件对 group 或 other 可读时记录 warning，但仍然加载。

        Raises:
            tomllib.TOMLDecodeError: 文件不是合法的 TOML。
            ValidationError: 字段校验失败或存在未知键。
        """
        path = path or ello_home() / "config.toml"
        if not path.exists():
            return cls()
        if path.stat().st_mode & (stat.S_IRWXG | stat.S_IRWXO):
            logger.warning("{} may contain API keys and is accessible by other users; run `chmod 600 {}`", path, path)
        return cls.model_validate(tomllib.loads(path.read_text(encoding="utf-8")))
