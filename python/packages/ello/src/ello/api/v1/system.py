"""系统健康检查与模型目录路由。"""

from typing import Annotated

from fastapi import APIRouter, Depends

from ello.services.shell import Shell

from ..deps import get_shell, require_auth
from ..schemas import HealthResponse, ModelsResponse

router = APIRouter(tags=["system"], dependencies=[Depends(require_auth)])


@router.get("/health", response_model=HealthResponse)
async def get_health(shell: Annotated[Shell, Depends(get_shell)]) -> dict[str, object]:
    """返回 Ello 服务健康状态、队列计数、连接器状态与配置来源状态。"""
    return await shell.health()


@router.get("/models", response_model=ModelsResponse)
async def get_models(shell: Annotated[Shell, Depends(get_shell)]) -> dict[str, object]:
    """返回当前模型目录视图（不包含 API Key）。"""
    return shell.models
