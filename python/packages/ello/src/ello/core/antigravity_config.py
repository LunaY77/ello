"""Antigravity（agy CLI）外部 Harness 的独立配置子模型。"""

from typing import Literal

from pydantic import BaseModel, ConfigDict, Field, field_validator

UNLIMITED = -1


class AntigravityConfig(BaseModel):
    """Antigravity CLI（agy）外部 Harness 配置。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    bin: str = Field(default="agy", min_length=1)
    mode: Literal["accept-edits", "auto", "plan"] = "auto"
    dangerously_skip_permissions: bool = True
    model: str | None = Field(default=None, min_length=1)
    effort: Literal["low", "medium", "high", "xhigh", "max"] | None = None
    timeout: float = Field(default=UNLIMITED, allow_inf_nan=False)
    env_pass: tuple[str, ...] = ()
    prefer_acp: bool = True
    handshake_timeout_seconds: float = Field(default=10.0, gt=0.0, allow_inf_nan=False)
    shared_server_idle_seconds: float = Field(default=60.0, ge=0.0, allow_inf_nan=False)

    @field_validator("timeout")
    @classmethod
    def _positive_or_unlimited(cls, value: float) -> float:
        if value != UNLIMITED and value <= 0:
            raise ValueError("Must be positive, or -1 for unlimited")
        return value
