"""处理函数共用：执行目录解析、领域异常到参数错误的转换、远端限制。"""

from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from pathlib import Path

from ello.runtime import ActiveSession
from ello_agent.environment import Environment
from ello_agent.errors import ForbiddenError, InvalidParameterError, MissingParameterError

from ..connection import ProtocolConnection


def resolve_cwd(conn: ProtocolConnection, cwd: str | None) -> Path:
    """params 中的执行目录；None 时取 profile 的 default_cwd。

    Raises:
        MissingParameterError: cwd 为 None 且 profile 没有 default_cwd。
        InvalidParameterError: cwd 不是绝对路径。
        ForbiddenError: 远端连接的 cwd 不在 workspace 之内。
    """
    if cwd is None:
        default = conn.server.context.default_cwd
        if default is None:
            raise MissingParameterError("cwd is required")
        return default
    path = Path(cwd)
    if not path.is_absolute():
        raise InvalidParameterError(f"cwd must be an absolute path: {cwd}")
    # 远端连接的执行目录限定在 workspace 之内：会话列表、文件补全与 skill 都以 workspace 为根。
    root = conn.server.context.default_cwd
    if conn.remote and root is not None and not path.resolve().is_relative_to(root.resolve()):
        raise ForbiddenError(f"cwd must be inside the workspace: {cwd}")
    return path


@asynccontextmanager
async def environment_at(conn: ProtocolConnection, cwd: Path) -> AsyncIterator[Environment]:
    """在 cwd 上构造一个短期执行环境，结束时关闭。

    Raises:
        InvalidParameterError: 执行目录不存在或不是目录。
    """
    try:
        environment = conn.server.context.environment(cwd)
    except (FileNotFoundError, NotADirectoryError) as exc:
        raise InvalidParameterError(str(exc)) from None
    try:
        yield environment
    finally:
        await environment.aclose()


def check_remote_model(conn: ProtocolConnection, model: str | None) -> None:
    """远端连接只接受档案名或角色名，不接受 LiteLLM 模型名（`provider/model`）。

    Raises:
        ForbiddenError: 远端连接给出了 `provider/model`。
    """
    if conn.remote and model is not None and "/" in model:
        raise ForbiddenError("Remote clients can only use configured model profiles")


async def open_session(conn: ProtocolConnection, session_id: str) -> ActiveSession:
    """经 Engine 打开会话；执行目录、定义或项目配置的问题转为 A0004。"""
    try:
        return await conn.server.context.engine.open(session_id)
    except (FileNotFoundError, NotADirectoryError, ValueError) as exc:
        raise InvalidParameterError(str(exc)) from None
