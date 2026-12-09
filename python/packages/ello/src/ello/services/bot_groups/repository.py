# pyright: strict
"""多 Bot 群聊强类型异步数据访问仓储（CRUD、成员排序、策略回退持久化与消息键集分页）。"""

from __future__ import annotations

import base64
import json
from collections.abc import Sequence
from typing import cast

from pydantic import TypeAdapter
from sqlalchemy import and_, delete, or_, select, update
from sqlalchemy.ext.asyncio import AsyncSession

from ello.core.database import Database
from ello.core.errors import InvalidRequestError, ResourceNotFoundError
from ello.models import (
    ID_PREFIX_BOT_GROUP,
    ID_PREFIX_BOT_GROUP_MESSAGE,
    BotGroupMemberRow,
    BotGroupMessageRow,
    BotGroupRow,
    BotRow,
    generate_id,
)
from ello.models.enums import BotGroupMessageSenderKind, BotGroupMessageStatus

from .models import (
    DEFAULT_BOT_GROUP_MESSAGES_LIMIT,
    MAX_GROUP_MEMBERS,
    BotGroupLastMessagePreview,
    BotGroupMessageListResponse,
    BotGroupMessageView,
    BotGroupView,
    CreateBotGroupInput,
    GroupReplyPolicy,
    GroupReplyPolicyAll,
    GroupReplyPolicyBot,
    GroupReplyPolicyMentionedOnly,
    UpdateBotGroupInput,
)
from .routing import resolve_effective_reply_policy

_POLICY_ADAPTER: TypeAdapter[GroupReplyPolicy] = TypeAdapter(GroupReplyPolicy)


def _encode_cursor(created_at: str, msg_id: str) -> str:
    raw = json.dumps({"c": created_at, "i": msg_id}, separators=(",", ":")).encode("utf-8")
    return base64.urlsafe_b64encode(raw).decode("ascii")


def _decode_cursor(cursor: str) -> tuple[str, str]:
    try:
        decoded = base64.urlsafe_b64decode(cursor.encode("ascii"))
        loaded = json.loads(decoded.decode("utf-8"))
    except (ValueError, UnicodeDecodeError) as exc:
        raise InvalidRequestError("Invalid message pagination cursor.") from exc
    if not isinstance(loaded, dict):
        raise InvalidRequestError("Invalid message pagination cursor.")
    mapping = cast(dict[str, object], loaded)
    created_at = mapping.get("c")
    msg_id = mapping.get("i")
    if not isinstance(created_at, str) or not isinstance(msg_id, str) or not created_at or not msg_id:
        raise InvalidRequestError("Invalid message pagination cursor.")
    return created_at, msg_id


def _dedupe_preserve_order(items: Sequence[str]) -> tuple[str, ...]:
    seen: set[str] = set()
    ordered: list[str] = []
    for item in items:
        cleaned = item.strip()
        if cleaned and cleaned not in seen:
            seen.add(cleaned)
            ordered.append(cleaned)
    return tuple(ordered)


def _stored_policy_from_row(row: BotGroupRow) -> GroupReplyPolicy | None:
    if row.reply_policy_kind == "all":
        return GroupReplyPolicyAll()
    if row.reply_policy_kind == "mentioned_only":
        return GroupReplyPolicyMentionedOnly()
    if row.reply_policy_bot_id:
        return GroupReplyPolicyBot(bot_id=row.reply_policy_bot_id)
    return None


def _policy_columns(policy: GroupReplyPolicy) -> tuple[str, str | None]:
    if policy.kind == "bot":
        return "bot", policy.bot_id
    return policy.kind, None


def _dumps_policy(policy: GroupReplyPolicy | None) -> str | None:
    if policy is None:
        return None
    return json.dumps(policy.model_dump(mode="json"), ensure_ascii=False, separators=(",", ":"))


def _loads_policy(raw: str | None) -> GroupReplyPolicy | None:
    if not raw:
        return None
    try:
        return _POLICY_ADAPTER.validate_json(raw)
    except ValueError:
        return None


def _loads_str_tuple(raw: str | None) -> tuple[str, ...]:
    if not raw:
        return ()
    try:
        loaded = json.loads(raw)
    except ValueError:
        return ()
    if not isinstance(loaded, list):
        return ()
    items = cast(list[object], loaded)
    return tuple(item for item in items if isinstance(item, str))


def _message_row_to_view(row: BotGroupMessageRow) -> BotGroupMessageView:
    sender_kind: BotGroupMessageSenderKind = "bot" if row.sender_kind == "bot" else "user"
    status: BotGroupMessageStatus = (
        row.status if row.status in ("pending", "streaming", "completed", "failed") else "completed"
    )
    return BotGroupMessageView(
        id=row.id,
        group_id=row.group_id,
        sender_kind=sender_kind,
        sender_bot_id=row.sender_bot_id,
        sender_name=row.sender_name,
        content=row.content,
        reply_policy=_loads_policy(row.reply_policy_json),
        mentioned_bot_ids=_loads_str_tuple(row.mentioned_bot_ids_json),
        status=status,
        error_message=row.error_message,
        created_at=row.created_at,
    )


def _message_row_to_preview(row: BotGroupMessageRow) -> BotGroupLastMessagePreview:
    sender_kind: BotGroupMessageSenderKind = "bot" if row.sender_kind == "bot" else "user"
    status: BotGroupMessageStatus = (
        row.status if row.status in ("pending", "streaming", "completed", "failed") else "completed"
    )
    return BotGroupLastMessagePreview(
        id=row.id,
        sender_kind=sender_kind,
        sender_bot_id=row.sender_bot_id,
        sender_name=row.sender_name,
        content=row.content,
        status=status,
        created_at=row.created_at,
    )


class BotGroupRepository:
    """封装 `bot_groups`、`bot_group_members` 与 `bot_group_messages` 的异步读写仓储。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def _load_bots_in_order(
        self,
        session: AsyncSession,
        bot_ids: Sequence[str],
        *,
        require_unarchived: bool,
        allowed_archived_ids: frozenset[str] = frozenset(),
    ) -> list[BotRow]:
        if not bot_ids:
            return []
        stmt = select(BotRow).where(BotRow.id.in_(bot_ids))
        rows = list((await session.execute(stmt)).scalars().all())
        by_id = {row.id: row for row in rows}
        ordered: list[BotRow] = []
        for bot_id in bot_ids:
            bot = by_id.get(bot_id)
            if bot is None:
                raise ResourceNotFoundError(entity="bot", entity_id=bot_id)
            if require_unarchived and bot.archived_at is not None and bot_id not in allowed_archived_ids:
                raise ResourceNotFoundError(entity="bot", entity_id=bot_id)
            ordered.append(bot)
        return ordered

    async def _load_ordered_members(self, session: AsyncSession, group_id: str) -> list[BotRow]:
        stmt = (
            select(BotRow)
            .join(BotGroupMemberRow, BotGroupMemberRow.bot_id == BotRow.id)
            .where(BotGroupMemberRow.group_id == group_id)
            .order_by(BotGroupMemberRow.position.asc(), BotGroupMemberRow.joined_at.asc())
        )
        return list((await session.execute(stmt)).scalars().all())

    async def _load_last_message(self, session: AsyncSession, group_id: str) -> BotGroupMessageRow | None:
        stmt = (
            select(BotGroupMessageRow)
            .where(BotGroupMessageRow.group_id == group_id)
            .order_by(BotGroupMessageRow.created_at.desc(), BotGroupMessageRow.id.desc())
            .limit(1)
        )
        return (await session.execute(stmt)).scalar_one_or_none()

    async def _build_group_view(self, session: AsyncSession, row: BotGroupRow) -> BotGroupView:
        members = await self._load_ordered_members(session, row.id)
        last_msg = await self._load_last_message(session, row.id)
        effective_policy = resolve_effective_reply_policy(_stored_policy_from_row(row), members)
        return BotGroupView(
            id=row.id,
            name=row.name,
            member_bot_ids=tuple(member.id for member in members),
            reply_policy=effective_policy,
            muted=bool(row.muted),
            unread=bool(row.unread),
            last_message=_message_row_to_preview(last_msg) if last_msg is not None else None,
            last_message_at=row.last_message_at,
            revision=row.revision,
            created_at=row.created_at,
            updated_at=row.updated_at,
        )

    async def list_groups(self) -> list[BotGroupView]:
        """按活跃时间倒序列出所有群聊及有效策略、成员列表与最新消息预览。"""
        async with self.db.read_session() as session:
            stmt = select(BotGroupRow).order_by(
                BotGroupRow.last_message_at.desc().nulls_last(),
                BotGroupRow.updated_at.desc(),
                BotGroupRow.id.desc(),
            )
            rows = list((await session.execute(stmt)).scalars().all())
            return [await self._build_group_view(session, row) for row in rows]

    async def get_group(self, group_id: str) -> BotGroupView:
        """读取单个群聊详情。"""
        async with self.db.read_session() as session:
            row = await session.get(BotGroupRow, group_id)
            if row is None:
                raise ResourceNotFoundError(entity="bot_group", entity_id=group_id)
            return await self._build_group_view(session, row)

    async def load_group_context(self, group_id: str) -> tuple[BotGroupRow, list[BotRow], GroupReplyPolicy]:
        """读取群主记录、有序成员 Bot 行与当前有效回复策略。"""
        async with self.db.read_session() as session:
            row = await session.get(BotGroupRow, group_id)
            if row is None:
                raise ResourceNotFoundError(entity="bot_group", entity_id=group_id)
            members = await self._load_ordered_members(session, group_id)
            effective_policy = resolve_effective_reply_policy(_stored_policy_from_row(row), members)
            return row, members, effective_policy

    async def create_group(self, payload: CreateBotGroupInput) -> BotGroupView:
        """创建群聊并写入有序成员，默认策略取首位有效成员。"""
        name = payload.name.strip()
        if not name:
            raise InvalidRequestError("Group name cannot be blank.")
        member_ids = _dedupe_preserve_order(payload.member_bot_ids)
        if not member_ids:
            raise InvalidRequestError("At least one valid member_bot_id is required.")

        now = self.db.now()
        group_id = generate_id(ID_PREFIX_BOT_GROUP)
        async with self.db.uow() as uow:
            members = await self._load_bots_in_order(uow.session, member_ids, require_unarchived=True)
            if (
                payload.reply_policy is not None
                and payload.reply_policy.kind == "bot"
                and payload.reply_policy.bot_id not in member_ids
            ):
                raise InvalidRequestError(
                    "reply_policy.bot_id must belong to member_bot_ids.",
                    details={"bot_id": payload.reply_policy.bot_id},
                )
            effective_policy = resolve_effective_reply_policy(payload.reply_policy, members)
            policy_kind, policy_bot_id = _policy_columns(effective_policy)

            row = BotGroupRow(
                id=group_id,
                name=name,
                reply_policy_kind=policy_kind,
                reply_policy_bot_id=policy_bot_id,
                muted=int(payload.muted),
                unread=0,
                last_message_at=None,
                revision=1,
                created_at=now,
                updated_at=now,
            )
            uow.session.add(row)
            await uow.session.flush()
            for pos, bot_id in enumerate(member_ids):
                uow.session.add(
                    BotGroupMemberRow(
                        group_id=group_id,
                        bot_id=bot_id,
                        position=pos,
                        joined_at=now,
                    )
                )
            await uow.session.flush()
            uow.track(
                "bot_group",
                "created",
                group_id,
                scope={"group_id": group_id},
                revision=1,
                patch={
                    "name": name,
                    "member_bot_ids": list(member_ids),
                    "reply_policy": effective_policy.model_dump(mode="json"),
                    "muted": payload.muted,
                },
            )
            return await self._build_group_view(uow.session, row)

    def _compute_next_member_ids(
        self,
        current_ids: tuple[str, ...],
        payload: UpdateBotGroupInput,
    ) -> tuple[str, ...] | None:
        has_replace = payload.member_bot_ids is not None
        has_delta = payload.add_bot_ids is not None or payload.remove_bot_ids is not None
        if has_replace and has_delta:
            raise InvalidRequestError("Cannot specify member_bot_ids together with add_bot_ids/remove_bot_ids.")
        if has_replace:
            next_ids = _dedupe_preserve_order(payload.member_bot_ids or ())
            if not next_ids:
                raise InvalidRequestError("Group must contain at least one member.")
            return next_ids
        if not has_delta:
            return None
        remove_set = set(_dedupe_preserve_order(payload.remove_bot_ids or ()))
        kept = [bid for bid in current_ids if bid not in remove_set]
        for bid in _dedupe_preserve_order(payload.add_bot_ids or ()):
            if bid not in kept:
                kept.append(bid)
        if not kept:
            raise InvalidRequestError("Group must contain at least one member.")
        if len(kept) > MAX_GROUP_MEMBERS:
            raise InvalidRequestError(
                f"Group cannot exceed {MAX_GROUP_MEMBERS} members.",
                details={"max_members": MAX_GROUP_MEMBERS, "requested_members": len(kept)},
            )
        return tuple(kept)

    async def update_group(self, group_id: str, payload: UpdateBotGroupInput) -> BotGroupView:
        """更新群名、成员列表、回复策略或静音态；成员变更后自动回退无效策略。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            row = await uow.session.get(BotGroupRow, group_id)
            if row is None:
                raise ResourceNotFoundError(entity="bot_group", entity_id=group_id)

            current_members = await self._load_ordered_members(uow.session, group_id)
            current_ids = tuple(member.id for member in current_members)
            next_ids = self._compute_next_member_ids(current_ids, payload)

            if next_ids is not None:
                members = await self._load_bots_in_order(
                    uow.session,
                    next_ids,
                    require_unarchived=True,
                    allowed_archived_ids=frozenset(current_ids),
                )
                await uow.session.execute(delete(BotGroupMemberRow).where(BotGroupMemberRow.group_id == group_id))
                await uow.session.flush()
                for pos, bot_id in enumerate(next_ids):
                    uow.session.add(
                        BotGroupMemberRow(
                            group_id=group_id,
                            bot_id=bot_id,
                            position=pos,
                            joined_at=now,
                        )
                    )
                await uow.session.flush()
            else:
                members = current_members

            final_member_ids = tuple(member.id for member in members)
            candidate_policy = (
                payload.reply_policy if payload.reply_policy is not None else _stored_policy_from_row(row)
            )
            if (
                payload.reply_policy is not None
                and payload.reply_policy.kind == "bot"
                and payload.reply_policy.bot_id not in final_member_ids
            ):
                raise InvalidRequestError(
                    "reply_policy.bot_id must belong to group members.",
                    details={"bot_id": payload.reply_policy.bot_id},
                )
            effective_policy = resolve_effective_reply_policy(candidate_policy, members)
            policy_kind, policy_bot_id = _policy_columns(effective_policy)

            if payload.name is not None:
                cleaned_name = payload.name.strip()
                if not cleaned_name:
                    raise InvalidRequestError("Group name cannot be blank.")
                row.name = cleaned_name
            if payload.muted is not None:
                row.muted = int(payload.muted)
            row.reply_policy_kind = policy_kind
            row.reply_policy_bot_id = policy_bot_id
            row.revision += 1
            row.updated_at = now
            await uow.session.flush()

            uow.track(
                "bot_group",
                "updated",
                group_id,
                scope={"group_id": group_id},
                revision=row.revision,
                patch={
                    "name": row.name,
                    "member_bot_ids": list(final_member_ids),
                    "reply_policy": effective_policy.model_dump(mode="json"),
                    "muted": bool(row.muted),
                },
            )
            return await self._build_group_view(uow.session, row)

    async def delete_group(self, group_id: str) -> None:
        """删除群聊（仅级联清理群成员与群消息，绝不删除 Bot 本身）。"""
        async with self.db.uow() as uow:
            row = await uow.session.get(BotGroupRow, group_id)
            if row is None:
                raise ResourceNotFoundError(entity="bot_group", entity_id=group_id)
            await uow.session.execute(delete(BotGroupRow).where(BotGroupRow.id == group_id))
            uow.track("bot_group", "deleted", group_id, scope={"group_id": group_id})

    async def set_unread(self, group_id: str, *, unread: bool) -> BotGroupView:
        """标记群聊已读或未读。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            row = await uow.session.get(BotGroupRow, group_id)
            if row is None:
                raise ResourceNotFoundError(entity="bot_group", entity_id=group_id)
            if bool(row.unread) != unread:
                row.unread = int(unread)
                row.revision += 1
                row.updated_at = now
                await uow.session.flush()
                uow.track(
                    "bot_group",
                    "updated",
                    group_id,
                    scope={"group_id": group_id},
                    revision=row.revision,
                    patch={"unread": unread},
                )
            return await self._build_group_view(uow.session, row)

    async def list_messages(
        self,
        group_id: str,
        *,
        cursor: str | None = None,
        limit: int = DEFAULT_BOT_GROUP_MESSAGES_LIMIT,
    ) -> BotGroupMessageListResponse:
        """按 `(created_at ASC, id ASC)` 稳定顺序键集分页读取群消息。"""
        decoded_cursor = _decode_cursor(cursor) if cursor else None
        async with self.db.read_session() as session:
            group = await session.get(BotGroupRow, group_id)
            if group is None:
                raise ResourceNotFoundError(entity="bot_group", entity_id=group_id)

            stmt = select(BotGroupMessageRow).where(BotGroupMessageRow.group_id == group_id)
            if decoded_cursor is not None:
                cursor_created_at, cursor_id = decoded_cursor
                stmt = stmt.where(
                    or_(
                        BotGroupMessageRow.created_at > cursor_created_at,
                        and_(
                            BotGroupMessageRow.created_at == cursor_created_at,
                            BotGroupMessageRow.id > cursor_id,
                        ),
                    )
                )
            stmt = stmt.order_by(BotGroupMessageRow.created_at.asc(), BotGroupMessageRow.id.asc()).limit(limit + 1)
            rows = list((await session.execute(stmt)).scalars().all())
            has_more = len(rows) > limit
            page = rows[:limit]
            next_cursor = _encode_cursor(page[-1].created_at, page[-1].id) if (has_more and page) else None
            return BotGroupMessageListResponse(
                items=tuple(_message_row_to_view(row) for row in page),
                next_cursor=next_cursor,
                has_more=has_more,
            )

    async def list_recent_messages(self, group_id: str, *, limit: int = 20) -> list[BotGroupMessageView]:
        """读取群最近 `limit` 条消息并按时间升序返回（供 Bot 回复上下文注入）。"""
        async with self.db.read_session() as session:
            stmt = (
                select(BotGroupMessageRow)
                .where(BotGroupMessageRow.group_id == group_id)
                .order_by(BotGroupMessageRow.created_at.desc(), BotGroupMessageRow.id.desc())
                .limit(limit)
            )
            rows = list((await session.execute(stmt)).scalars().all())
            rows.reverse()
            return [_message_row_to_view(row) for row in rows]

    async def append_message(
        self,
        *,
        group_id: str,
        sender_kind: BotGroupMessageSenderKind,
        sender_bot_id: str | None,
        sender_name: str,
        content: str,
        reply_policy: GroupReplyPolicy | None = None,
        mentioned_bot_ids: Sequence[str] = (),
        status: BotGroupMessageStatus = "completed",
        error_message: str | None = None,
        mark_unread: bool = False,
        mark_read: bool = False,
    ) -> BotGroupMessageView:
        """持久化一条群消息，更新群 `last_message_at`/未读态并发布实时增量事件。"""
        now = self.db.now()
        msg_id = generate_id(ID_PREFIX_BOT_GROUP_MESSAGE)
        mentioned_list = list(mentioned_bot_ids)
        async with self.db.uow() as uow:
            group = await uow.session.get(BotGroupRow, group_id)
            if group is None:
                raise ResourceNotFoundError(entity="bot_group", entity_id=group_id)

            msg_row = BotGroupMessageRow(
                id=msg_id,
                group_id=group_id,
                sender_kind=sender_kind,
                sender_bot_id=sender_bot_id,
                sender_name=sender_name,
                content=content,
                reply_policy_json=_dumps_policy(reply_policy),
                mentioned_bot_ids_json=json.dumps(mentioned_list, ensure_ascii=False, separators=(",", ":")),
                status=status,
                error_message=error_message,
                created_at=now,
            )
            uow.session.add(msg_row)

            next_unread = int(group.unread)
            if mark_unread:
                next_unread = 1
            elif mark_read:
                next_unread = 0

            next_revision = group.revision + 1
            await uow.session.execute(
                update(BotGroupRow)
                .where(BotGroupRow.id == group_id)
                .values(
                    last_message_at=now,
                    unread=next_unread,
                    revision=next_revision,
                    updated_at=now,
                )
            )
            await uow.session.flush()

            view = _message_row_to_view(msg_row)
            uow.track(
                "bot_group_message",
                "created",
                msg_id,
                scope={"group_id": group_id, "message_id": msg_id},
                revision=1,
                patch=view.model_dump(mode="json"),
            )
            uow.track(
                "bot_group",
                "updated",
                group_id,
                scope={"group_id": group_id},
                revision=next_revision,
                patch={
                    "last_message_at": now,
                    "unread": bool(next_unread),
                    "last_message": _message_row_to_preview(msg_row).model_dump(mode="json"),
                },
            )
            return view


__all__ = ["BotGroupRepository"]
