"""方法表与通知表：路由与 codegen 的唯一来源。"""

from collections.abc import Mapping
from typing import Any

from pydantic import TypeAdapter

from ello_server.agent.skills import SkillList
from ello_server.engine import SessionEvent, SessionSnapshot, ShellResult
from ello_server.session import SessionParams
from ello_server.storage import SessionPage, SessionSummary

from .connection import Method
from .envelope import EmptyResult
from .handlers import catalog, server, session, workspace
from .handshake import Handshake, HandshakeParams
from .methods import (
    CwdParams,
    FsSearchParams,
    FsSearchResult,
    ModelList,
    ServerInfo,
    ServerShutdownParams,
    SessionChanged,
    SessionCompactParams,
    SessionCreateParams,
    SessionExportParams,
    SessionExportResult,
    SessionForkParams,
    SessionInputParams,
    SessionInterruptParams,
    SessionInterruptResult,
    SessionListParams,
    SessionReadParams,
    SessionReadResult,
    SessionRespondParams,
    SessionTarget,
    SessionUnsubscribed,
    SessionUpdateParams,
    ShellRunParams,
)


def _method[P, R](
    name: str, params: type[P], result: Any, handler: Any, *, write: bool, local_only: bool = False
) -> Method[Any, Any]:
    return Method(name, params, TypeAdapter(result), handler, write, local_only)  # type: ignore[arg-type]


METHODS: Mapping[str, Method[Any, Any]] = {
    method.name: method
    for method in (
        _method("session.create", SessionCreateParams, SessionSnapshot, session.create, write=True),
        _method("session.list", SessionListParams, SessionPage, session.list_sessions, write=False),
        _method("session.subscribe", SessionTarget, SessionSnapshot, session.subscribe, write=False),
        _method("session.unsubscribe", SessionTarget, EmptyResult, session.unsubscribe, write=False),
        _method("session.read", SessionReadParams, SessionReadResult, session.read, write=False),
        _method("session.input", SessionInputParams, EmptyResult, session.input, write=True),
        _method("session.interrupt", SessionInterruptParams, SessionInterruptResult, session.interrupt, write=True),
        _method("session.respond", SessionRespondParams, EmptyResult, session.respond, write=True),
        _method("session.update", SessionUpdateParams, SessionParams, session.update, write=True),
        _method("session.compact", SessionCompactParams, EmptyResult, session.compact, write=True),
        _method("session.fork", SessionForkParams, SessionSummary, session.fork, write=True),
        _method("session.export", SessionExportParams, SessionExportResult, session.export, write=False),
        _method("session.delete", SessionTarget, EmptyResult, session.delete, write=True),
        _method("shell.run", ShellRunParams, ShellResult, workspace.shell_run, write=True),
        _method("fs.search", FsSearchParams, FsSearchResult, workspace.fs_search, write=False),
        _method("model.list", CwdParams, ModelList, catalog.model_list, write=False),
        _method("skill.list", CwdParams, SkillList, workspace.skill_list, write=False),
        _method("server.info", server.NoParams, ServerInfo, server.server_info, write=False),
        _method(
            "server.shutdown", ServerShutdownParams, EmptyResult, server.server_shutdown, write=True, local_only=True
        ),
        # TODO(schedule)：schedule.*；TODO(memory)：memory.*；TODO(app)：config.read。
    )
}
"""方法名到方法；handshake 不在表中，由连接的握手门处理。"""

NOTIFICATIONS: Mapping[str, TypeAdapter[Any]] = {
    "session.event": TypeAdapter(SessionEvent),
    "session.unsubscribed": TypeAdapter(SessionUnsubscribed),
    "session.changed": TypeAdapter(SessionChanged),
}
"""通知名到 payload 类型。"""

HANDSHAKE = (HandshakeParams, Handshake)
"""握手的 params 与 result 模型；codegen 把它与方法表一起导出。"""
