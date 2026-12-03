# pyright: strict
"""多 Harness 探测与动态 Skills 扫描 HTTP DTO（`/v1/harnesses/*`、`/v1/skills`）。"""

from __future__ import annotations

from pydantic import BaseModel, ConfigDict

from ello.services.harness import (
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


class SkillListResponse(BaseModel):
    """`GET /v1/skills` 统一响应结构。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: list[SkillDescriptor]
    problems: list[SkillScanProblem]
    roots_scanned: list[str]


__all__ = [
    "HarnessListResponse",
    "HarnessProbeRequest",
    "SkillListResponse",
]
