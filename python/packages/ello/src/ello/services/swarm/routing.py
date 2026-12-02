# pyright: strict
"""上下文作用域 `@bot` 路由解析器：严格按 `swarm_id` -> `worktree_id`（非异 Swarm）-> 自动创建专属子会话隔离解析。"""

from __future__ import annotations

import asyncio
from weakref import WeakValueDictionary

from loguru import logger

from ello.db.v2_database import V2Database
from ello.db.v2_models import BotRow
from ello.db.v2_schema import ID_PREFIX_BOT, ID_PREFIX_SESSION
from ello.repositories.v2 import BotRepository, SessionV2Repository, SwarmTaskRepository, WorktreeRepository
from ello.services.runs.journal import SessionJournal

from .errors import SwarmScopeError, SwarmTargetNotFoundError
from .models import ResolvedPeerTarget


class ScopedBotRouter:
    """将 `@handle`/`bot_id`/`session_id` 解析为严格限定在当前 Swarm 作用域内的目标会话。

    隔离保证：
    1. 显式指定 `session_id` 时校验其不属于其他 `swarm_id`；
    2. 仅指定 `bot_id`/`handle` 时，优先复用当前 `swarm_id` 内该 Bot 的子会话；
    3. 次之在相同 `worktree_id` 下复用**未绑定其他 Swarm** 的 `delegation` 子会话；
    4. 否则在当前 `swarm_id` 下自动创建该 Bot 的专属 `delegation` 子会话
       （标记 `parent_call_id=swarm:<swarm_id>:<bot_id>`），确保两个独立 Swarm 绝不串消息。
    """

    def __init__(self, db: V2Database, *, journal: SessionJournal | None = None) -> None:
        self._db = db
        self._journal = journal
        self._bot_repo = BotRepository(db)
        self._session_repo = SessionV2Repository(db)
        self._task_repo = SwarmTaskRepository(db)
        self._worktree_repo = WorktreeRepository(db)
        self._route_locks: WeakValueDictionary[tuple[str, str], asyncio.Lock] = WeakValueDictionary()

    def _lock_for(self, swarm_id: str, bot_id: str) -> asyncio.Lock:
        key = (swarm_id, bot_id)
        lock = self._route_locks.get(key)
        if lock is None:
            lock = asyncio.Lock()
            self._route_locks[key] = lock
        return lock

    async def resolve(
        self,
        *,
        swarm_id: str,
        target: str,
        caller_session_id: str | None = None,
        worktree_id: str | None = None,
        project_id: str | None = None,
    ) -> ResolvedPeerTarget:
        """按上下文作用域解析目标 `@handle`、`bot_id` 或 `session_id`。"""
        cleaned = target.strip()
        if not cleaned:
            raise SwarmTargetNotFoundError(entity="peer", target=target, message="Target bot or session is empty.")

        if cleaned.startswith(ID_PREFIX_SESSION):
            return await self._resolve_explicit_session(swarm_id=swarm_id, session_id=cleaned)

        bot = await self._resolve_bot(cleaned)
        return await self._resolve_bot_session(
            swarm_id=swarm_id,
            bot=bot,
            caller_session_id=caller_session_id,
            worktree_id=worktree_id,
            project_id=project_id,
        )

    async def _resolve_explicit_session(self, *, swarm_id: str, session_id: str) -> ResolvedPeerTarget:
        session_row = await self._session_repo.get(session_id)
        if session_row is None or session_row.archived_at is not None:
            raise SwarmTargetNotFoundError(entity="session", target=session_id)

        bound_swarm = await self._task_repo.find_swarm_id_for_session(session_id)
        if bound_swarm is not None and bound_swarm != swarm_id:
            logger.warning(
                "拒绝跨 Swarm 路由到异构会话 target_session={} bound_swarm={} caller_swarm={}",
                session_id,
                bound_swarm,
                swarm_id,
            )
            raise SwarmScopeError(
                f"Session '{session_id}' belongs to swarm '{bound_swarm}', not '{swarm_id}'.",
                details={
                    "target_session_id": session_id,
                    "target_swarm_id": bound_swarm,
                    "caller_swarm_id": swarm_id,
                },
            )

        bot = await self._bot_repo.get(session_row.bot_id)
        if bot is None:
            raise SwarmTargetNotFoundError(entity="bot", target=session_row.bot_id)

        return ResolvedPeerTarget(
            bot_id=bot.id,
            bot_handle=bot.handle,
            session_id=session_row.id,
            swarm_id=swarm_id,
            created_session=False,
            resolution_scope="explicit_session",
        )

    async def _resolve_bot(self, raw_target: str) -> BotRow:
        normalized = raw_target.lstrip("@").strip()
        bot: BotRow | None = None
        if normalized.startswith(ID_PREFIX_BOT):
            bot = await self._bot_repo.get(normalized)
        if bot is None:
            bot = await self._bot_repo.get_by_handle(normalized)
        if bot is None and not normalized.startswith(ID_PREFIX_BOT):
            bot = await self._bot_repo.get(normalized)
        if bot is None or bot.archived_at is not None:
            raise SwarmTargetNotFoundError(entity="bot", target=raw_target)
        return bot

    async def _resolve_bot_session(
        self,
        *,
        swarm_id: str,
        bot: BotRow,
        caller_session_id: str | None,
        worktree_id: str | None,
        project_id: str | None,
    ) -> ResolvedPeerTarget:
        async with self._lock_for(swarm_id, bot.id):
            existing_in_swarm = await self._task_repo.find_session_for_bot_in_swarm(swarm_id, bot.id)
            if existing_in_swarm is not None:
                return ResolvedPeerTarget(
                    bot_id=bot.id,
                    bot_handle=bot.handle,
                    session_id=existing_in_swarm,
                    swarm_id=swarm_id,
                    created_session=False,
                    resolution_scope="swarm_existing",
                )

            effective_worktree_id = worktree_id
            effective_project_id = project_id
            if caller_session_id is not None and (effective_worktree_id is None or effective_project_id is None):
                caller_session = await self._session_repo.get(caller_session_id)
                if caller_session is not None:
                    if effective_worktree_id is None:
                        effective_worktree_id = caller_session.worktree_id
                    if effective_project_id is None:
                        effective_project_id = caller_session.project_id

            if effective_worktree_id is not None:
                unbound_wt_session = await self._find_unbound_worktree_session(
                    swarm_id=swarm_id,
                    bot_id=bot.id,
                    worktree_id=effective_worktree_id,
                )
                if unbound_wt_session is not None:
                    return ResolvedPeerTarget(
                        bot_id=bot.id,
                        bot_handle=bot.handle,
                        session_id=unbound_wt_session,
                        swarm_id=swarm_id,
                        created_session=False,
                        resolution_scope="worktree_existing",
                    )

            created = await self._session_repo.create(
                session_kind="delegation",
                bot_id=bot.id,
                harness_id=bot.default_harness_id,
                project_id=effective_project_id,
                worktree_id=effective_worktree_id,
                parent_session_id=caller_session_id,
                parent_call_id=f"swarm:{swarm_id}:{bot.id}",
                title=f"Swarm @{bot.handle}",
            )
            if self._journal is not None:
                worktree = (
                    await self._worktree_repo.get(effective_worktree_id) if effective_worktree_id is not None else None
                )
                cwd = worktree.path if worktree is not None else str(self._db.home / "bots" / bot.id / "workspace")
                await self._journal.init_session(
                    created.id,
                    cwd=cwd,
                    agent=bot.handle,
                    model=bot.default_model or "default",
                    parent_session_id=caller_session_id,
                )
            logger.info(
                "已为 Swarm 自动创建专属 Bot 子会话 swarm_id={} bot_id={} handle={} session_id={} worktree_id={}",
                swarm_id,
                bot.id,
                bot.handle,
                created.id,
                effective_worktree_id,
            )
            return ResolvedPeerTarget(
                bot_id=bot.id,
                bot_handle=bot.handle,
                session_id=created.id,
                swarm_id=swarm_id,
                created_session=True,
                resolution_scope="swarm_created",
            )

    async def _find_unbound_worktree_session(
        self,
        *,
        swarm_id: str,
        bot_id: str,
        worktree_id: str,
    ) -> str | None:
        candidates = await self._session_repo.list(
            bot_id=bot_id,
            worktree_id=worktree_id,
            session_kind="delegation",
            include_ephemeral=False,
            include_archived=False,
            limit=20,
        )
        for cand in candidates:
            bound = await self._task_repo.find_swarm_id_for_session(cand.id)
            if bound is None or bound == swarm_id:
                return cand.id
        return None


__all__ = ["ScopedBotRouter"]
