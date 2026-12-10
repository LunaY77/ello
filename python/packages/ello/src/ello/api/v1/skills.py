# pyright: strict
"""动态 Skills 探测路由（`GET /v1/skills`），支撑 FE-1 `$` 悬浮说明卡与 `/skill:<name>` 镜像。"""

from __future__ import annotations

from pathlib import Path
from typing import Annotated

from fastapi import APIRouter, Depends, Query

from ello.api.deps import SkillProbeServiceDep, require_auth
from ello.api.errors import ErrorResponse
from ello.core.errors import InvalidRequestError
from ello.schemas.harnesses import SkillListResponse
from ello.services.harness import HarnessId, SkillSource

router = APIRouter(prefix="/skills", tags=["skills"], dependencies=[Depends(require_auth)])


def _parse_optional_dir(raw: str | None, *, label: str) -> Path | None:
    if raw is None or not raw.strip():
        return None
    if "\x00" in raw:
        raise InvalidRequestError(f"Invalid {label}: contains NUL byte")
    candidate = Path(raw).expanduser()
    if not candidate.is_absolute():
        raise InvalidRequestError(f"Invalid {label}: must be an absolute path")
    return candidate


@router.get(
    "",
    response_model=SkillListResponse,
    responses={400: {"model": ErrorResponse}},
)
async def list_skills(
    service: SkillProbeServiceDep,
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


__all__ = ["router"]
