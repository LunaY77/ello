# pyright: strict
"""工作项域服务门面：整合公开 CRUD、幂等去重与 `/internal/v1/items/*` 跨 Bot 作用域守卫。"""

from __future__ import annotations

from collections.abc import Awaitable, Callable

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError
from ello.core.logging import log
from ello.models import WorkItemRow
from ello.models.enums import WorkItemStatus
from ello.services.sessions.idempotency import IdempotencyGuard
from ello.services.swarm.guard import resolve_caller_swarm_id
from ello.services.swarm.task_repository import SwarmTaskRepository

from .errors import WorkItemScopeForbiddenError
from .models import (
    DEFAULT_ITEMS_PAGE_LIMIT,
    CreateWorkItemCommentInput,
    CreateWorkItemDependencyInput,
    CreateWorkItemInput,
    CreateWorkItemLinkInput,
    UpdateWorkItemInput,
    WorkItemCommentListResponse,
    WorkItemCommentView,
    WorkItemDependencyView,
    WorkItemDetailView,
    WorkItemLinkView,
    WorkItemListResponse,
    WorkItemView,
)
from .repository import WorkItemRepository


class WorkItemService:
    """跨 Bot 工作项控制面服务（支持 Owner 全览与内部 Bot 严格作用域隔离）。"""

    def __init__(
        self,
        db: Database,
        *,
        swarm_task_repo: SwarmTaskRepository | None = None,
        on_item_closed: Callable[[str, str], Awaitable[object]] | None = None,
    ) -> None:
        self._repo = WorkItemRepository(db)
        self._idempotency = IdempotencyGuard(db)
        self._swarm_task_repo = swarm_task_repo or SwarmTaskRepository(db)
        self._on_item_closed = on_item_closed

    async def _notify_if_closed(self, item_id: str, status_val: str) -> None:
        if status_val in ("done", "cancelled") and self._on_item_closed is not None:
            await self._on_item_closed(item_id, f"item_{status_val}")

    async def list_items(
        self,
        *,
        status: WorkItemStatus | None = None,
        owner_bot_id: str | None = None,
        origin_bot_id: str | None = None,
        project_id: str | None = None,
        parent_item_id: str | None = None,
        root_only: bool = False,
        q: str | None = None,
        cursor: str | None = None,
        limit: int = DEFAULT_ITEMS_PAGE_LIMIT,
    ) -> WorkItemListResponse:
        """Owner 跨 Bot 全览键集分页列表。"""
        return await self._repo.list_items(
            status=status,
            owner_bot_id=owner_bot_id,
            origin_bot_id=origin_bot_id,
            project_id=project_id,
            parent_item_id=parent_item_id,
            root_only=root_only,
            q=q,
            cursor=cursor,
            limit=limit,
        )

    async def create_item(
        self,
        payload: CreateWorkItemInput,
        *,
        idempotency_key: str | None = None,
    ) -> WorkItemView:
        """创建工作项（支持 `Idempotency-Key` 幂等重放与冲突检测）。"""
        view, _ = await self._idempotency.execute(
            idem_key=idempotency_key,
            method="POST",
            route="/v1/items",
            payload=payload.model_dump(mode="json"),
            status_code=201,
            response_model=WorkItemView,
            action=lambda: self._repo.create_item(payload),
        )
        return view

    async def get_item(self, item_id: str) -> WorkItemDetailView:
        """读取工作项完整详情。"""
        return await self._repo.get_detail(item_id)

    async def update_item(
        self,
        item_id: str,
        payload: UpdateWorkItemInput,
        *,
        force: bool = False,
        force_reason: str | None = None,
    ) -> WorkItemView:
        """按乐观锁更新工作项。"""
        updated = await self._repo.update_item(item_id, payload, force=force, force_reason=force_reason)
        await self._notify_if_closed(item_id, updated.status)
        return updated

    async def delete_item(self, item_id: str, *, force: bool = False) -> None:
        """删除工作项。"""
        await self._repo.delete_item(item_id, force=force)
        if self._on_item_closed is not None:
            await self._on_item_closed(item_id, "item_deleted")

    async def list_comments(
        self,
        item_id: str,
        *,
        cursor: str | None = None,
        limit: int = DEFAULT_ITEMS_PAGE_LIMIT,
    ) -> WorkItemCommentListResponse:
        """键集分页读取工作项评论。"""
        return await self._repo.list_comments(item_id, cursor=cursor, limit=limit)

    async def add_comment(
        self,
        item_id: str,
        payload: CreateWorkItemCommentInput,
        *,
        idempotency_key: str | None = None,
    ) -> WorkItemCommentView:
        """追加工作项评论（支持 `Idempotency-Key`）。"""
        view, _ = await self._idempotency.execute(
            idem_key=idempotency_key,
            method="POST",
            route=f"/v1/items/{item_id}/comments",
            payload=payload.model_dump(mode="json"),
            status_code=201,
            response_model=WorkItemCommentView,
            action=lambda: self._repo.add_comment(item_id, payload),
        )
        return view

    async def add_link(self, item_id: str, payload: CreateWorkItemLinkInput) -> WorkItemLinkView:
        """绑定工作项资源链接。"""
        return await self._repo.add_link(item_id, payload)

    async def delete_link(self, item_id: str, link_id: str) -> None:
        """解除工作项资源链接。"""
        await self._repo.delete_link(item_id, link_id)

    async def add_dependency(
        self,
        item_id: str,
        payload: CreateWorkItemDependencyInput,
    ) -> WorkItemDependencyView:
        """新增工作项依赖边（含事务内有界环检测）。"""
        return await self._repo.add_dependency(item_id, payload.depends_on_item_id)

    async def remove_dependency(self, item_id: str, depends_on_item_id: str) -> None:
        """移除工作项依赖边。"""
        await self._repo.remove_dependency(item_id, depends_on_item_id)

    # ---- 内部 Bot 作用域隔离接口（/internal/v1/items/*） ----

    async def resolve_owner_bot_id(self, owner_ref: str) -> str:
        """将 Bot ID 或精确 Bot 名称解析为活跃 Bot ID，不存在抛出 404 `ResourceNotFoundError`。"""
        return await self._repo.resolve_owner_bot_id(owner_ref)

    async def _resolve_caller_swarm(
        self,
        *,
        caller_session_id: str,
        token_swarm_id: str | None,
    ) -> str | None:
        if token_swarm_id is not None:
            return await resolve_caller_swarm_id(
                self._swarm_task_repo,
                caller_session_id,
                explicit_swarm_id=token_swarm_id,
                create_if_missing=False,
            )
        return await self._swarm_task_repo.find_swarm_id_for_session(caller_session_id)

    async def _has_internal_write_scope(
        self,
        row: WorkItemRow,
        *,
        caller_bot_id: str,
        caller_session_id: str,
        token_swarm_id: str | None,
    ) -> tuple[bool, str | None]:
        """判断内部 Bot 对工作项是否具备读写作用域权限，并返回解析后的 `caller_swarm_id`。"""
        if row.owner_bot_id == caller_bot_id or row.origin_bot_id == caller_bot_id:
            return True, None
        if row.parent_item_id is not None:
            parent_owner, parent_origin = await self._repo.get_parent_owner_and_origin(row.parent_item_id)
            if parent_owner == caller_bot_id or parent_origin == caller_bot_id:
                return True, None
        if await self._repo.is_bot_linked_to_item_tasks(row, caller_bot_id):
            return True, None
        caller_swarm_id = await self._resolve_caller_swarm(
            caller_session_id=caller_session_id,
            token_swarm_id=token_swarm_id,
        )
        item_swarm_ids = await self._repo.get_swarm_ids_for_item(row)
        if caller_swarm_id is not None and caller_swarm_id in item_swarm_ids:
            return True, caller_swarm_id
        if item_swarm_ids and await self._repo.is_bot_member_of_swarms(item_swarm_ids, caller_bot_id):
            return True, caller_swarm_id
        return False, caller_swarm_id

    async def _assert_internal_scope(
        self,
        row: WorkItemRow,
        *,
        caller_bot_id: str,
        caller_session_id: str,
        token_swarm_id: str | None,
        allow_child_parent_readonly: bool = False,
    ) -> None:
        """校验内部 Bot 读写作用域；当 `allow_child_parent_readonly=True` 时额外放行子项执行者只读父项上下文。"""
        allowed, caller_swarm_id = await self._has_internal_write_scope(
            row,
            caller_bot_id=caller_bot_id,
            caller_session_id=caller_session_id,
            token_swarm_id=token_swarm_id,
        )
        if allowed:
            return
        if allow_child_parent_readonly and await self._repo.is_child_worker_of_parent(
            parent_item_id=row.id,
            actor_bot_id=caller_bot_id,
            actor_swarm_id=caller_swarm_id,
        ):
            return
        log.warning(
            "拒绝跨 Bot 越权访问工作项",
            event_name="work_item_scope_forbidden",
            item_id=row.id,
            caller_bot_id=caller_bot_id,
            caller_session_id=caller_session_id,
            owner_bot_id=row.owner_bot_id,
        )
        raise WorkItemScopeForbiddenError(
            f"Bot '{caller_bot_id}' is not authorized to access work item '{row.id}'.",
            item_id=row.id,
            caller_bot_id=caller_bot_id,
        )

    async def internal_list_items(
        self,
        *,
        caller_bot_id: str,
        caller_session_id: str,
        token_swarm_id: str | None,
        status: WorkItemStatus | None = None,
        parent_item_id: str | None = None,
        root_only: bool = False,
        q: str | None = None,
        cursor: str | None = None,
        limit: int = DEFAULT_ITEMS_PAGE_LIMIT,
    ) -> WorkItemListResponse:
        """内部 Bot 作用域过滤后的工作项列表（有权访问父项时 `--parent` 返回该父项下全部子项）。"""
        caller_swarm_id = await self._resolve_caller_swarm(
            caller_session_id=caller_session_id,
            token_swarm_id=token_swarm_id,
        )
        scoped_bot: str | None = caller_bot_id
        scoped_swarm: str | None = caller_swarm_id
        if parent_item_id is not None:
            parent_row = await self._repo.get_row(parent_item_id)
            if parent_row is not None:
                can_view_all_children, _ = await self._has_internal_write_scope(
                    parent_row,
                    caller_bot_id=caller_bot_id,
                    caller_session_id=caller_session_id,
                    token_swarm_id=token_swarm_id,
                )
                if can_view_all_children:
                    scoped_bot = None
                    scoped_swarm = None
        return await self._repo.list_items(
            status=status,
            parent_item_id=parent_item_id,
            root_only=root_only,
            q=q,
            cursor=cursor,
            limit=limit,
            scoped_bot_id=scoped_bot,
            scoped_swarm_id=scoped_swarm,
        )

    async def internal_get_item(
        self,
        item_id: str,
        *,
        caller_bot_id: str,
        caller_session_id: str,
        token_swarm_id: str | None,
    ) -> WorkItemDetailView:
        """内部 Bot 读取工作项详情（含子项承接 Bot 只读父工作项背景上下文）。"""
        row = await self._repo.get_row(item_id)
        if row is None:
            raise ResourceNotFoundError(entity="work_item", entity_id=item_id)
        await self._assert_internal_scope(
            row,
            caller_bot_id=caller_bot_id,
            caller_session_id=caller_session_id,
            token_swarm_id=token_swarm_id,
            allow_child_parent_readonly=True,
        )
        return await self._repo.get_detail(item_id)

    async def _assert_swarm_task_in_scope(
        self,
        swarm_task_id: str,
        *,
        caller_bot_id: str,
        caller_session_id: str,
        token_swarm_id: str | None,
    ) -> None:
        caller_swarm_id = await self._resolve_caller_swarm(
            caller_session_id=caller_session_id,
            token_swarm_id=token_swarm_id,
        )
        task = await self._swarm_task_repo.get(swarm_task_id)
        if caller_swarm_id is None or task is None or task.swarm_id != caller_swarm_id:
            raise WorkItemScopeForbiddenError(
                f"Swarm task '{swarm_task_id}' is outside caller swarm scope.",
                caller_bot_id=caller_bot_id,
            )

    async def _assert_item_ref_in_scope(
        self,
        target_item_id: str,
        *,
        caller_bot_id: str,
        caller_session_id: str,
        token_swarm_id: str | None,
    ) -> None:
        target_row = await self._repo.get_row(target_item_id)
        if target_row is None:
            raise ResourceNotFoundError(entity="work_item", entity_id=target_item_id)
        await self._assert_internal_scope(
            target_row,
            caller_bot_id=caller_bot_id,
            caller_session_id=caller_session_id,
            token_swarm_id=token_swarm_id,
        )

    async def internal_create_item(
        self,
        payload: CreateWorkItemInput,
        *,
        caller_bot_id: str,
        caller_session_id: str,
        token_swarm_id: str | None,
        idempotency_key: str | None = None,
    ) -> WorkItemView:
        """内部 Bot 创建工作项；允许显式委派 `owner_bot_id` 给其他活跃 Bot（保留 `origin_bot_id` 为发起方）。"""
        if payload.swarm_task_id is not None:
            await self._assert_swarm_task_in_scope(
                payload.swarm_task_id,
                caller_bot_id=caller_bot_id,
                caller_session_id=caller_session_id,
                token_swarm_id=token_swarm_id,
            )
        if payload.parent_item_id is not None:
            await self._assert_item_ref_in_scope(
                payload.parent_item_id,
                caller_bot_id=caller_bot_id,
                caller_session_id=caller_session_id,
                token_swarm_id=token_swarm_id,
            )
        for dep_id in dict.fromkeys(payload.depends_on_item_ids):
            await self._assert_item_ref_in_scope(
                dep_id,
                caller_bot_id=caller_bot_id,
                caller_session_id=caller_session_id,
                token_swarm_id=token_swarm_id,
            )

        return await self.create_item(payload, idempotency_key=idempotency_key)

    async def internal_update_item(
        self,
        item_id: str,
        payload: UpdateWorkItemInput,
        *,
        caller_bot_id: str,
        caller_session_id: str,
        token_swarm_id: str | None,
        force: bool = False,
        force_reason: str | None = None,
    ) -> WorkItemView:
        """内部 Bot 更新工作项：支持协作写作用域内移交 `owner_bot_id`，严防解绑 `swarm_task_id`。"""
        row = await self._repo.get_row(item_id)
        if row is None:
            raise ResourceNotFoundError(entity="work_item", entity_id=item_id)
        await self._assert_internal_scope(
            row,
            caller_bot_id=caller_bot_id,
            caller_session_id=caller_session_id,
            token_swarm_id=token_swarm_id,
        )

        fields = payload.model_fields_set
        if "swarm_task_id" in fields:
            if row.swarm_task_id is not None and payload.swarm_task_id != row.swarm_task_id:
                raise WorkItemScopeForbiddenError(
                    (
                        f"Bot '{caller_bot_id}' cannot unbind or replace existing swarm_task_id "
                        f"'{row.swarm_task_id}' on work item '{item_id}'."
                    ),
                    item_id=item_id,
                    caller_bot_id=caller_bot_id,
                )
            if payload.swarm_task_id is not None:
                await self._assert_swarm_task_in_scope(
                    payload.swarm_task_id,
                    caller_bot_id=caller_bot_id,
                    caller_session_id=caller_session_id,
                    token_swarm_id=token_swarm_id,
                )
        if "parent_item_id" in fields and payload.parent_item_id is not None:
            await self._assert_item_ref_in_scope(
                payload.parent_item_id,
                caller_bot_id=caller_bot_id,
                caller_session_id=caller_session_id,
                token_swarm_id=token_swarm_id,
            )

        updated = await self._repo.update_item(item_id, payload, force=force, force_reason=force_reason)
        await self._notify_if_closed(item_id, updated.status)
        return updated

    async def internal_add_comment(
        self,
        item_id: str,
        payload: CreateWorkItemCommentInput,
        *,
        caller_bot_id: str,
        caller_session_id: str,
        token_swarm_id: str | None,
        idempotency_key: str | None = None,
    ) -> WorkItemCommentView:
        """内部 Bot 追加评论（强制绑定 `author_kind='bot'` 与 `author_bot_id=caller_bot_id`）。"""
        row = await self._repo.get_row(item_id)
        if row is None:
            raise ResourceNotFoundError(entity="work_item", entity_id=item_id)
        await self._assert_internal_scope(
            row,
            caller_bot_id=caller_bot_id,
            caller_session_id=caller_session_id,
            token_swarm_id=token_swarm_id,
        )
        bot_payload = CreateWorkItemCommentInput(
            author_kind="bot",
            author_bot_id=caller_bot_id,
            body=payload.body,
            attachments=payload.attachments,
        )
        return await self.add_comment(item_id, bot_payload, idempotency_key=idempotency_key)

    async def internal_add_link(
        self,
        item_id: str,
        payload: CreateWorkItemLinkInput,
        *,
        caller_bot_id: str,
        caller_session_id: str,
        token_swarm_id: str | None,
    ) -> WorkItemLinkView:
        """内部 Bot 绑定工作项资源链接。"""
        row = await self._repo.get_row(item_id)
        if row is None:
            raise ResourceNotFoundError(entity="work_item", entity_id=item_id)
        await self._assert_internal_scope(
            row,
            caller_bot_id=caller_bot_id,
            caller_session_id=caller_session_id,
            token_swarm_id=token_swarm_id,
        )
        return await self._repo.add_link(item_id, payload)


__all__ = ["WorkItemService"]
