# pyright: strict
"""动态 Skills 探测路由（`GET /v1/skills`），支撑 FE-1 `$` 悬浮说明卡与 `/skill:<name>` 镜像。"""

from __future__ import annotations

from collections.abc import Sequence
from pathlib import Path
from typing import Annotated

from fastapi import APIRouter, Depends, Query, Request
from fastapi.params import Depends as DependsParam
from pydantic import BaseModel, ConfigDict

from ello.services.harness import (
    HarnessId,
    SkillDescriptor,
    SkillProbeService,
    SkillScanProblem,
    SkillSource,
)

from ..deps import require_auth
from ..errors import ErrorResponse, Fault


class SkillListResponse(BaseModel):
    """`GET /v1/skills` 统一响应结构。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: list[SkillDescriptor]
    problems: list[SkillScanProblem]
    roots_scanned: list[str]


def get_skill_probe_service(request: Request) -> SkillProbeService:
    """从应用状态获取 `SkillProbeService` 实例，未显式注入时回退默认扫描服务。"""
    direct = getattr(request.app.state, "skill_probe_service", None)
    if isinstance(direct, SkillProbeService):
        return direct
    shell = getattr(request.app.state, "shell", None)
    nested = getattr(shell, "skill_probe_service", None)
    if isinstance(nested, SkillProbeService):
        return nested
    return SkillProbeService()


def _parse_optional_dir(raw: str | None, *, label: str) -> Path | None:
    if raw is None or not raw.strip():
        return None
    if "\x00" in raw:
        raise Fault(400, "A0004", f"Invalid {label}: contains NUL byte")
    candidate = Path(raw).expanduser()
    if not candidate.is_absolute():
        raise Fault(400, "A0004", f"Invalid {label}: must be an absolute path")
    return candidate


def create_skills_router(*, dependencies: Sequence[DependsParam] | None = None) -> APIRouter:
    """构造挂载 `/skills` 端点的 FastAPI 路由器。"""
    api_router = APIRouter(
        prefix="/skills",
        tags=["skills"],
        dependencies=list(dependencies) if dependencies is not None else [],
    )

    @api_router.get(
        "",
        response_model=SkillListResponse,
        responses={400: {"model": ErrorResponse}},
    )
    async def list_skills(
        service: Annotated[SkillProbeService, Depends(get_skill_probe_service)],
        harness_id: Annotated[HarnessId | None, Query()] = None,
        source: Annotated[SkillSource | None, Query()] = None,
        project_root: Annotated[str | None, Query()] = None,
        bot_root: Annotated[str | None, Query()] = None,
        q: Annotated[str | None, Query(max_length=120)] = None,
    ) -> SkillListResponse:
        """动态扫描 Project / Personal / Bot / Plugin 技能目录并返回完整多行描述与 `/skill:` 镜像。"""
        parsed_project = _parse_optional_dir(project_root, label="project_root")
        parsed_bot = _parse_optional_dir(bot_root, label="bot_root")
        probe = await service.scan(
            harness_id=harness_id,
            project_root=parsed_project,
            bot_root=parsed_bot,
            source=source,
            query=q,
        )
        return SkillListResponse(
            items=list(probe.items),
            problems=list(probe.problems),
            roots_scanned=list(probe.roots_scanned),
        )

    return api_router


router = create_skills_router(dependencies=[Depends(require_auth)])

__all__ = [
    "SkillListResponse",
    "create_skills_router",
    "get_skill_probe_service",
    "router",
]
