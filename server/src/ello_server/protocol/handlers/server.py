"""server.info 与 server.shutdown 的处理函数。"""

from ello_server.errors import ForbiddenError, ServerBusyError

from ..connection import ProtocolConnection
from ..envelope import EmptyResult, ProtocolModel
from ..methods import OpenSession, ServerInfo, ServerShutdownParams


class NoParams(ProtocolModel):
    """没有参数的方法。"""


async def server_info(conn: ProtocolConnection, params: NoParams) -> ServerInfo:
    """profile 的默认值与已打开的会话（按打开顺序）。"""
    context = conn.server.context
    return ServerInfo(
        default_agent=context.default_agent,
        default_cwd=str(context.default_cwd) if context.default_cwd is not None else None,
        sessions=_open_sessions(conn),
    )


async def server_shutdown(conn: ProtocolConnection, params: ServerShutdownParams) -> EmptyResult:
    """登记停止请求后立即返回；reject 在有活动运行时拒绝。"""
    shutdown = conn.server.context.shutdown
    if shutdown is None:
        raise ForbiddenError("This server cannot be shut down over the protocol")
    if params.mode == "reject":
        busy = [session for session in _open_sessions(conn) if session.status.state != "idle"]
        if busy:
            raise ServerBusyError(data={"sessions": [session.model_dump(mode="json") for session in busy]})
        shutdown.request("drain")
    else:
        shutdown.request(params.mode)
    return EmptyResult()


def _open_sessions(conn: ProtocolConnection) -> list[OpenSession]:
    sessions: list[OpenSession] = []
    for active in conn.server.context.engine.list():
        snapshot = active.snapshot()
        sessions.append(
            OpenSession(
                session_id=snapshot.session_id, cwd=snapshot.cwd, title=snapshot.params.title, status=snapshot.status
            )
        )
    return sessions
