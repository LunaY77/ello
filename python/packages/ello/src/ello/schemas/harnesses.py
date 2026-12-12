# pyright: strict
"""多 Harness 探测、Antigravity 登录/额度契约与动态 Skills 扫描 HTTP DTO（`/v1/harnesses/*`、`/v1/skills`）。"""

from __future__ import annotations

from pydantic import BaseModel, ConfigDict, Field

from ello.services.harness import (
    AgyAuthFlowStatus,
    AgyAuthStatusResponse,
    AgyQuotaBucket,
    AgyQuotaSnapshot,
    AgySignInIntent,
    HarnessId,
    HarnessProbeResult,
    SkillDescriptor,
    SkillScanProblem,
)


class HarnessProbeRequest(BaseModel):
    """手动触发 Harness 探测缓存刷新的严格请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    harness_ids: list[HarnessId] | None = None


class HarnessListResponse(BaseModel):
    """`/v1/harnesses` 与 `/v1/harnesses/probe` 统一响应信封。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: list[HarnessProbeResult]


class AgyAuthLoginRequest(BaseModel):
    """`POST /v1/harnesses/agy/auth/login` 请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    intent: AgySignInIntent = "sign_in"


class AgyAuthCompleteRequest(BaseModel):
    """`POST /v1/harnesses/agy/auth/complete` 请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    flow_id: str = Field(min_length=1, max_length=128)
    code_or_url: str = Field(min_length=1, max_length=16_384)


class AgyAuthCancelRequest(BaseModel):
    """`POST /v1/harnesses/agy/auth/cancel` 请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    flow_id: str = Field(min_length=1, max_length=128)


class SkillListResponse(BaseModel):
    """`GET /v1/skills` 统一响应结构。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: list[SkillDescriptor]
    problems: list[SkillScanProblem]
    roots_scanned: list[str]


__all__ = [
    "AgyAuthCancelRequest",
    "AgyAuthCompleteRequest",
    "AgyAuthFlowStatus",
    "AgyAuthLoginRequest",
    "AgyAuthStatusResponse",
    "AgyQuotaBucket",
    "AgyQuotaSnapshot",
    "HarnessListResponse",
    "HarnessProbeRequest",
    "SkillListResponse",
]
