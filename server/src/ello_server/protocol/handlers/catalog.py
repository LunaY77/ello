"""model.list 的处理函数。"""

from ello_server.errors import InvalidParameterError

from ..connection import ProtocolConnection
from ..methods import CwdParams, ModelInfo, ModelList
from ._common import environment_at, resolve_cwd


async def model_list(conn: ProtocolConnection, params: CwdParams) -> ModelList:
    """用户配置中的全部档案（只含公开字段）与模型角色；给出 cwd 时角色合并该执行目录的项目层。"""
    context = conn.server.context
    try:
        if params.cwd is None:
            config = await context.config_for(None)
        else:
            async with environment_at(conn, resolve_cwd(conn, params.cwd)) as env:
                config = await context.config_for(env)
    except ValueError as exc:
        raise InvalidParameterError(str(exc)) from None
    models = [
        ModelInfo(name=name, image_input=profile.image_input, reasoning_effort=profile.reasoning_effort)
        for name, profile in sorted(config.models.items())
    ]
    return ModelList(models=models, roles=config.roles)
