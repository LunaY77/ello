# pyright: strict
"""统一 Session 控制面 FastAPI 路由（纯 string、UTC ISO 8601、extra='forbid'）。"""

from __future__ import annotations

from collections.abc import AsyncIterator
from typing import Annotated

from fastapi import APIRouter, Depends, Header, Query, Response, status
from fastapi.responses import StreamingResponse

from ello.api.deps import OptionalRealtimeHubDep, SessionManagerDep, require_auth, require_stream_auth
from ello.services.runs import SessionOperationError
from ello.services.sessions import (
    CompactSessionRequest,
    CompactSessionResponse,
    ForkRequest,
    ForkResponse,
    HandoverRequest,
    HandoverResponse,
    MergeSideChatRequest,
    MergeSideChatResponse,
    MessageIngressRequest,
    MessageIngressResponse,
    PromoteSessionRequest,
    QueueItemPatchRequest,
    QueueItemResponse,
    QueueListResponse,
    RecordBranchMode,
    ResolveBotOfferRequest,
    ResolveBotOfferResponse,
    RestoreRequest,
    RestoreResponse,
    ResumeSessionRequest,
    ResumeSessionResponse,
    RewindRequest,
    RewindResponse,
    SessionBranchesResponse,
    SessionCreateRequest,
    SessionKind,
    SessionListResponse,
    SessionPatchRequest,
    SessionRecordsResponse,
    SessionResponse,
    StopSessionResponse,
)

router = APIRouter(tags=["sessions"])
_http_router = APIRouter(dependencies=[Depends(require_auth)])
_stream_router = APIRouter(dependencies=[Depends(require_stream_auth)])


@_http_router.get("/sessions", response_model=SessionListResponse)
async def list_sessions(
    manager: SessionManagerDep,
    bot_id: str | None = None,
    project_id: str | None = None,
    worktree_id: str | None = None,
    session_kind: SessionKind | None = None,
    include_ephemeral: bool = False,
    include_archived: bool = False,
    include_home: bool = True,
    unread_only: bool = False,
    q: str | None = None,
    cursor: str | None = None,
    limit: Annotated[int, Query(ge=1, le=200)] = 50,
) -> SessionListResponse:
    """游标分页列出符合筛选条件的会话（支持跨全量历史关键词检索与 `include_home` / `include_archived` 筛选）。"""
    return await manager.list_sessions(
        bot_id=bot_id,
        project_id=project_id,
        worktree_id=worktree_id,
        session_kind=session_kind,
        include_ephemeral=include_ephemeral,
        include_archived=include_archived,
        include_home=include_home,
        unread_only=unread_only,
        q=q,
        cursor=cursor,
        limit=limit,
    )


@_http_router.post("/sessions", response_model=SessionResponse, status_code=status.HTTP_201_CREATED)
async def create_session(
    body: SessionCreateRequest,
    manager: SessionManagerDep,
    idempotency_key: Annotated[str | None, Header(alias="Idempotency-Key")] = None,
) -> SessionResponse:
    """创建新会话（支持 `Idempotency-Key` 幂等键）。"""
    return await manager.create_session(body, idempotency_key=idempotency_key)


@_http_router.get("/sessions/{sid}", response_model=SessionResponse)
async def get_session(sid: str, manager: SessionManagerDep) -> SessionResponse:
    """读取单个会话元数据详情。"""
    return await manager.get_session(sid)


@_http_router.patch("/sessions/{sid}", response_model=SessionResponse)
async def patch_session(sid: str, body: SessionPatchRequest, manager: SessionManagerDep) -> SessionResponse:
    """按乐观锁更新会话元数据。"""
    return await manager.patch_session(sid, body)


@_http_router.delete("/sessions/{sid}", status_code=status.HTTP_204_NO_CONTENT)
async def delete_session(sid: str, manager: SessionManagerDep) -> Response:
    """软删除或移除指定会话。"""
    await manager.delete_session(sid)
    return Response(status_code=status.HTTP_204_NO_CONTENT)


@_http_router.get("/sessions/{sid}/records", response_model=SessionRecordsResponse)
async def list_records(
    sid: str,
    manager: SessionManagerDep,
    after_seq: Annotated[int | None, Query(ge=0)] = None,
    before_seq: Annotated[int | None, Query(ge=0)] = None,
    cursor: str | None = None,
    limit: Annotated[int, Query(ge=1, le=200)] = 50,
    branch: RecordBranchMode = "active",
) -> SessionRecordsResponse:
    """分页读取会话记录（支持活动分支与全量分支视图）。"""
    return await manager.list_records(
        sid,
        after_seq=after_seq,
        before_seq=before_seq,
        cursor=cursor,
        limit=limit,
        branch=branch,
    )


@_stream_router.get("/sessions/{sid}/stream")
async def stream_session(
    sid: str,
    manager: SessionManagerDep,
    hub: OptionalRealtimeHubDep,
    last_event_id_header: Annotated[str | None, Header(alias="Last-Event-ID")] = None,
    last_event_id_query: Annotated[str | None, Query(alias="last_event_id")] = None,
) -> StreamingResponse:
    """订阅单会话实时事件 SSE 流（支持 `Last-Event-ID` 断点续传）。"""
    await manager.get_session(sid)
    if hub is None:
        raise SessionOperationError(
            "STREAM_UNAVAILABLE",
            "RealtimeHub is not attached to this router.",
            http_status=503,
            retryable=True,
        )
    cursor = last_event_id_header if last_event_id_header is not None else last_event_id_query

    async def _events() -> AsyncIterator[str]:
        async for frame in hub.stream_session_sse(sid, last_event_id=cursor):
            yield frame

    return StreamingResponse(
        _events(),
        media_type="text/event-stream",
        headers={
            "Cache-Control": "no-cache",
            "X-Accel-Buffering": "no",
        },
    )


@_http_router.post(
    "/sessions/{sid}/messages",
    response_model=MessageIngressResponse,
    status_code=status.HTTP_202_ACCEPTED,
)
async def send_message(
    sid: str,
    body: MessageIngressRequest,
    manager: SessionManagerDep,
    idempotency_key: Annotated[str | None, Header(alias="Idempotency-Key")] = None,
) -> MessageIngressResponse:
    """向会话提交用户消息并触发异步运行或排队。"""
    return await manager.send_message(sid, body, idempotency_key=idempotency_key)


@_http_router.get("/sessions/{sid}/queue", response_model=QueueListResponse)
async def list_queue(sid: str, manager: SessionManagerDep) -> QueueListResponse:
    """列举会话待执行消息队列。"""
    return await manager.list_queue(sid)


@_http_router.patch("/sessions/{sid}/queue/{qid}", response_model=QueueItemResponse)
async def patch_queue_item(
    sid: str,
    qid: str,
    body: QueueItemPatchRequest,
    manager: SessionManagerDep,
) -> QueueItemResponse:
    """更新排队消息内容或投递模式。"""
    return await manager.patch_queue_item(sid, qid, body)


@_http_router.delete("/sessions/{sid}/queue/{qid}", status_code=status.HTTP_204_NO_CONTENT)
async def delete_queue_item(sid: str, qid: str, manager: SessionManagerDep) -> Response:
    """取消并删除单条排队消息。"""
    await manager.delete_queue_item(sid, qid)
    return Response(status_code=status.HTTP_204_NO_CONTENT)


@_http_router.post("/sessions/{sid}/queue/{qid}/promote", response_model=QueueItemResponse)
async def promote_queue_item(sid: str, qid: str, manager: SessionManagerDep) -> QueueItemResponse:
    """将指定排队消息置顶或立即插队执行。"""
    return await manager.promote_queue_item(sid, qid)


@_http_router.post("/sessions/{sid}/stop", response_model=StopSessionResponse)
async def stop_session(sid: str, manager: SessionManagerDep) -> StopSessionResponse:
    """停止会话当前活跃运行。"""
    return await manager.stop_session(sid)


@_http_router.post("/sessions/{sid}/cancel", response_model=StopSessionResponse)
async def cancel_session(sid: str, manager: SessionManagerDep) -> StopSessionResponse:
    """取消会话当前活跃运行（`stop` 等价入口）。"""
    return await manager.stop_session(sid)


@_http_router.post(
    "/sessions/{sid}/resume",
    response_model=ResumeSessionResponse,
    status_code=status.HTTP_202_ACCEPTED,
)
async def resume_session(
    sid: str,
    manager: SessionManagerDep,
    body: ResumeSessionRequest | None = None,
) -> ResumeSessionResponse:
    """恢复中断或等待中的会话运行。"""
    return await manager.resume_session(sid, body or ResumeSessionRequest())


@_http_router.post("/sessions/{sid}/compact", response_model=CompactSessionResponse)
async def compact_session(
    sid: str,
    manager: SessionManagerDep,
    body: CompactSessionRequest | None = None,
) -> CompactSessionResponse:
    """显式手动压缩会话上下文并返回压缩前后精确整型 Token 统计。"""
    return await manager.compact_session(sid, body or CompactSessionRequest())


@_http_router.post("/sessions/{sid}/rewind", response_model=RewindResponse)
async def rewind_session(sid: str, body: RewindRequest, manager: SessionManagerDep) -> RewindResponse:
    """将对话历史回退至指定轮次。"""
    return await manager.rewind_session(sid, body)


@_http_router.post("/sessions/{sid}/restore", response_model=RestoreResponse)
async def restore_session(sid: str, body: RestoreRequest, manager: SessionManagerDep) -> RestoreResponse:
    """将对话或工作区文件恢复至指定检查点。"""
    return await manager.restore_session(sid, body)


@_http_router.post("/sessions/{sid}/fork", response_model=ForkResponse, status_code=status.HTTP_201_CREATED)
async def fork_session(sid: str, body: ForkRequest, manager: SessionManagerDep) -> ForkResponse:
    """从指定记录分叉创建新会话。"""
    return await manager.fork_session(sid, body)


@_http_router.get("/sessions/{sid}/branches", response_model=SessionBranchesResponse)
async def list_session_branches(sid: str, manager: SessionManagerDep) -> SessionBranchesResponse:
    """按 `forked_at_node_id` 聚合返回同源分支摘要列表，支撑 `< 1 / 2 >` 分支胶囊。"""
    return await manager.list_branches(sid)


@_http_router.post("/sessions/{sid}/promote", response_model=SessionResponse)
async def promote_session(
    sid: str,
    manager: SessionManagerDep,
    body: PromoteSessionRequest | None = None,
) -> SessionResponse:
    """将临时或侧栏会话晋升为正式会话。"""
    return await manager.promote_session(sid, body or PromoteSessionRequest())


@_http_router.post("/sessions/{sid}/side-chats/{side_id}/merge", response_model=MergeSideChatResponse)
async def merge_side_chat(
    sid: str,
    side_id: str,
    manager: SessionManagerDep,
    body: MergeSideChatRequest | None = None,
) -> MergeSideChatResponse:
    """将侧栏对话摘要合并回主会话上下文。"""
    return await manager.merge_side_chat(sid, side_id, body or MergeSideChatRequest())


@_http_router.post("/sessions/{sid}/handover", response_model=HandoverResponse)
async def handover_session(sid: str, body: HandoverRequest, manager: SessionManagerDep) -> HandoverResponse:
    """将会话移交至另一 Bot 或 Harness。"""
    return await manager.handover_session(sid, body)


@_http_router.post(
    "/sessions/{sid}/bot-offers/{offer_id}",
    response_model=ResolveBotOfferResponse,
)
async def resolve_bot_offer(
    sid: str,
    offer_id: str,
    body: ResolveBotOfferRequest,
    manager: SessionManagerDep,
) -> ResolveBotOfferResponse:
    """持久化更新对话流中某条 Bot 创建提议卡片的状态（`created` / `dismissed` / `pending`）。"""
    return await manager.resolve_bot_offer(sid, offer_id, body)


router.include_router(_http_router)
router.include_router(_stream_router)

__all__ = ["router"]
