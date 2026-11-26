"""权限门禁审批查询与批复路由。"""

from typing import Annotated, Any

from fastapi import APIRouter, Depends, Path, Query

from ello.repositories import ApprovalRepository
from ello.services.permissions import AlreadyAnswered
from ello.services.shell import Shell

from ..deps import get_approval_repo, get_shell, require_auth
from ..errors import ErrorResponse, Fault
from ..pagination import decode_int_cursor, encode_cursor
from ..schemas import ApprovalAnswerRequest, ApprovalItem, ApprovalListResponse

router = APIRouter(prefix="/approvals", tags=["approvals"], dependencies=[Depends(require_auth)])

_ALLOWED_STATUSES = frozenset({"pending", "allowed", "denied", "executing", "executed", "failed", "uncertain"})


def _parse_statuses(raw: list[str] | None) -> list[str] | None:
    if not raw:
        return None
    values: list[str] = []
    for item in raw:
        for part in item.split(","):
            token = part.strip()
            if not token or token not in _ALLOWED_STATUSES:
                raise Fault(400, "A0004", "Invalid approval status")
            values.append(token)
    return values


@router.get("", response_model=ApprovalListResponse)
async def list_approvals(
    approval_repo: Annotated[ApprovalRepository, Depends(get_approval_repo)],
    status: Annotated[str | None, Query()] = None,
    exclude_status: Annotated[list[str] | None, Query()] = None,
    cursor: Annotated[str | None, Query()] = None,
    limit: Annotated[int, Query(ge=1, le=200)] = 50,
) -> dict[str, Any]:
    """分页查询审批列表，支持按状态筛选或排除指定状态。"""
    if status is not None and status not in _ALLOWED_STATUSES:
        raise Fault(400, "A0004", "Invalid approval status")
    excluded = _parse_statuses(exclude_status)
    decoded_cursor = decode_int_cursor(cursor)
    rows = await approval_repo.list_views(
        status=status,
        exclude_statuses=excluded,
        cursor=decoded_cursor,
        limit=limit,
    )
    items = rows[:limit]
    next_cur = encode_cursor(items[-1]["id"]) if len(rows) > limit else None
    return {"items": items, "next_cursor": next_cur}


@router.post(
    "/{aid}",
    response_model=ApprovalItem,
    responses={404: {"model": ErrorResponse}, 409: {"model": ErrorResponse}},
)
async def answer_approval(
    aid: Annotated[int, Path(ge=0)],
    payload: ApprovalAnswerRequest,
    shell: Annotated[Shell, Depends(get_shell)],
    approval_repo: Annotated[ApprovalRepository, Depends(get_approval_repo)],
) -> dict[str, Any]:
    """批复待审批请求（allow 或 deny）。"""
    try:
        await shell.approvals.answer(aid, payload.decision == "allow", "app")
    except KeyError as exc:
        raise Fault(404, "A0007", "审批编号不存在") from exc
    except AlreadyAnswered as exc:
        raise Fault(409, "B2013", "这条审批已处理") from exc
    view = await approval_repo.get_view(aid)
    if view is None:
        raise Fault(404, "A0007", "审批编号不存在")
    return view
