"""读取 `~/.ello/config.yaml` 中 Server 当前需要的配置段。

该文件与其他 Ello 程序共用，未识别的顶层键一律忽略；已识别的配置段内部仍严格校验。
"""

import os
from pathlib import Path
from typing import Self

import yaml
from pydantic import BaseModel, ConfigDict, Field, model_validator

from ello_server.models.profile import ModelProfile
from ello_server.models.retry import RetryPolicy


def ello_home() -> Path:
    """Ello 用户目录：`ELLO_HOME`，缺省为 `~/.ello`。"""
    return Path(os.environ.get("ELLO_HOME") or Path.home() / ".ello")


class ElloConfig(BaseModel):
    """命名模型档案、模型角色和模型重试策略。"""

    model_config = ConfigDict(frozen=True, extra="ignore")

    primary_model: str | None = None
    auxiliary_model: str | None = None
    models: dict[str, ModelProfile] = Field(default_factory=dict)
    model_retry: RetryPolicy = Field(default_factory=RetryPolicy)

    @model_validator(mode="after")
    def _check_roles(self) -> Self:
        for role in (self.primary_model, self.auxiliary_model):
            if role is not None and role not in self.models:
                raise ValueError(f"Model role references unknown profile: {role}")
        return self

    @classmethod
    def load(cls, path: Path | None = None) -> Self:
        """读取配置文件；文件不存在时返回空配置。"""
        path = path or ello_home() / "config.yaml"
        if not path.exists():
            return cls()
        return cls.model_validate(yaml.safe_load(path.read_text(encoding="utf-8")) or {})
