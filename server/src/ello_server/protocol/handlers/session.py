"""session.* 的处理函数。"""

import asyncio
from pathlib import Path

from pydantic_ai.messages import ModelRequest, ModelResponse, RetryPromptPart, ToolCallPart, ToolReturnPart

from ello_server.agent.tools import ToolDisplay
from ello_server.engine import ActiveSession, SessionSnapshot
from ello_server.errors import (
    ForbiddenError,
    InternalError,
    InvalidParameterError,
    RequestNotPendingError,
    SessionNotFoundError,
)
from ello_server.session import (
    EXPORT_MAX_BYTES,
    MessageRecord,
    SessionHeader,
    SessionParams,
    export_jsonl,
    export_markdown,
    fork_session,
)
from ello_server.session.records import RECORD
from ello_server.storage import SessionPage, SessionSummary

from ..connection import ProtocolConnection
from ..envelope import READ_PAGE_BYTES, EmptyResult
from ..methods import (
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
    SessionUpdateParams,
)
from ._common import check_remote_model, open_session, resolve_cwd


async def create(conn: ProtocolConnection, params: SessionCreateParams) -> SessionSnapshot:
    """新建会话并订阅它；执行目录、定义或项目配置的问题转为 A0004。"""
    context = conn.server.context
    if conn.remote and params.agent is not None and params.agent.startswith("/"):
        raise ForbiddenError("Remote clients can only use built-in agent definitions")
    check_remote_model(conn, params.model)
    cwd = resolve_cwd(conn, params.cwd)
    try:
        active = await context.engine.create(
            cwd=cwd, agent=params.agent or context.default_agent, model=params.model, interactive=params.interactive
        )
    except (FileNotFoundError, NotADirectoryError, ValueError) as exc:
        raise InvalidParameterError(str(exc)) from None
    return _subscribe(conn, active)


async def list_sessions(conn: ProtocolConnection, params: SessionListParams) -> SessionPage:
    """会话列表；cwd 按 realpath 查询，路径不存在时按原字符串。"""
    cwd = params.cwd
    if cwd is not None:
        try:
            cwd = str(resolve_cwd(conn, cwd).resolve(strict=True))
        except OSError:
            pass
    try:
        return await conn.server.context.state.list_sessions(
            cwd=cwd, agent=params.agent, cursor=params.cursor, limit=params.limit
        )
    except ValueError as exc:
        raise InvalidParameterError(str(exc)) from None


async def subscribe(conn: ProtocolConnection, params: SessionTarget) -> SessionSnapshot:
    """打开会话并订阅；同一连接再次订阅同一会话时替换旧订阅。"""
    return _subscribe(conn, await open_session(conn, params.session_id))


async def unsubscribe(conn: ProtocolConnection, params: SessionTarget) -> EmptyResult:
    """关闭本连接对该会话的订阅。"""
    conn.unsubscribe(params.session_id)
    return EmptyResult()


async def read(conn: ProtocolConnection, params: SessionReadParams) -> SessionReadResult:
    """一页会话记录：seq < before 的最后 limit 条，超过 READ_PAGE_BYTES 时从最早一端截掉。"""
    records = await conn.server.context.engine.records(params.session_id)
    header = records[0].data
    assert isinstance(header, SessionHeader)
    end = len(records) if params.before is None else min(params.before, len(records))
    start = max(0, end - params.limit)
    size = 0
    first = end
    while first > start:
        size += len(RECORD.dump_json(records[first - 1]))
        if size > READ_PAGE_BYTES and first < end:
            break
        first -= 1
    page = records[first:end]
    tools = conn.server.context.tools
    cwd = Path(header.cwd)
    displays: dict[str, ToolDisplay] = {}
    summaries: dict[str, str] = {}
    for record in page:
        if not isinstance(record, MessageRecord):
            continue
        message = record.data
        if isinstance(message, ModelResponse):
            for part in message.parts:
                if isinstance(part, ToolCallPart):
                    displays[part.tool_call_id] = tools.describe_call(part, cwd)
        elif isinstance(message, ModelRequest):
            for part in message.parts:
                if isinstance(part, ToolReturnPart | RetryPromptPart) and part.tool_call_id:
                    if (summary := tools.describe_result(part)) is not None:
                        summaries[part.tool_call_id] = summary
    return SessionReadResult(records=page, displays=displays, summaries=summaries, has_more=first > 0)


async def input(conn: ProtocolConnection, params: SessionInputParams) -> EmptyResult:
    """接收一条输入；返回即已持久化。"""
    active = await open_session(conn, params.session_id)
    await active.submit(params.content, kind=params.kind, input_id=params.input_id)
    return EmptyResult()


async def interrupt(conn: ProtocolConnection, params: SessionInterruptParams) -> SessionInterruptResult:
    """撤回未交付的输入并取消当前在做的事；会话未打开时返回空列表。"""
    active = conn.server.context.engine.get(params.session_id)
    if active is None:
        return SessionInterruptResult(withdrawn=[])
    return SessionInterruptResult(withdrawn=await active.interrupt(params.run_id))


async def respond(conn: ProtocolConnection, params: SessionRespondParams) -> EmptyResult:
    """回答挂起的请求；返回时 request.resolved 已发布。未打开的会话没有挂起请求，不为回答而打开它。"""
    active = conn.server.context.engine.get(params.session_id)
    if active is None:
        raise RequestNotPendingError()
    active.respond(params.request_id, params.response)
    return EmptyResult()


async def update(conn: ProtocolConnection, params: SessionUpdateParams) -> SessionParams:
    """修改模型、effort 或标题。"""
    check_remote_model(conn, params.model)
    active = await open_session(conn, params.session_id)
    return await active.update(model=params.model, model_settings=params.model_settings, title=params.title)


async def compact(conn: ProtocolConnection, params: SessionCompactParams) -> EmptyResult:
    """手动压缩，完成后返回。"""
    active = await open_session(conn, params.session_id)
    await active.compact(params.instructions)
    return EmptyResult()


async def fork(conn: ProtocolConnection, params: SessionForkParams) -> SessionSummary:
    """分叉会话；新会话不被打开，Client 需要时订阅它。"""
    context = conn.server.context
    header = await fork_session(context.store, params.session_id, before=params.before)
    try:
        return await context.state.get_session(header.id)
    except SessionNotFoundError:
        # 投影提交失败只记日志；会话文件完整，下一次恢复扫描补齐投影。
        raise InternalError() from None  # noqa: RSE102


async def export(conn: ProtocolConnection, params: SessionExportParams) -> SessionExportResult:
    """导出会话记录；大会话在线程中渲染。"""
    records = await conn.server.context.engine.records(params.session_id)
    if params.format == "markdown":
        tools = conn.server.context.tools
        content = await asyncio.to_thread(lambda: export_markdown(records, tools=tools))
    else:
        content = await asyncio.to_thread(export_jsonl, records)
    if len(content.encode()) > EXPORT_MAX_BYTES:
        raise InvalidParameterError("Export is larger than 64 MiB; copy the session file instead.")
    return SessionExportResult(format=params.format, content=content)


async def delete(conn: ProtocolConnection, params: SessionTarget) -> EmptyResult:
    """删除会话的记录与投影。"""
    await conn.server.context.engine.delete(params.session_id)
    return EmptyResult()


def _subscribe(conn: ProtocolConnection, active: ActiveSession) -> SessionSnapshot:
    snapshot, subscription = active.subscribe()
    conn.subscribe(active.id, subscription)
    return snapshot
