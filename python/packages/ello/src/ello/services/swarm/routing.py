# pyright: strict
"""上下文作用域 `@bot` 路由解析器：严格按 `swarm_id` -> `worktree_id`（非异 Swarm）-> 自动创建专属子会话隔离解析。"""

from __future__ import annotations

import asyncio
from weakref import WeakValueDictionary

from ello.core.database import Database
from ello.core.logging import log
from ello.models import ID_PREFIX_BOT, ID_PREFIX_SESSION, BotRow
from ello.services.runs.journal import SessionJournal

from .errors import SwarmScopeError, SwarmTargetNotFoundError
from .message_repository import SwarmPeerDirectory
from .models import ResolvedPeerTarget
from .task_repository import SwarmTaskRepository


class ScopedBotRouter:
    """将 Bot `name`/`bot_id`/`bot:<bot_id>`/`session_id` 解析为严格限定在当前 Swarm 作用域内的目标会话。"""

    def __init__(self, db: Database, *, journal: SessionJournal | None = None) -> None:
        self._db = db
        self._journal = journal
        self._peers = SwarmPeerDirectory(db)
        self._task_repo = SwarmTaskRepository(db)
        self._route_locks: WeakValueDictionary[tuple[str, str], asyncio.Lock] = WeakValueDictionary()

    def _lock_for(self, swarm_id: str, bot_id: str) -> asyncio.Lock:
        """获取指定 `(swarm_id, bot_id)` 的并发路由互斥锁（弱引用自动回收）。"""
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
        dedicated_session: bool = False,
        task_title: str | None = None,
        inherit_caller_worktree: bool = True,
    ) -> ResolvedPeerTarget:
        """按上下文作用域解析目标 Bot `name`（含可选 `@` 或 `bot:` 前缀）、`bot_id` 或 `session_id`。

        当 `dedicated_session=True` 时（Swarm 任务派发），严格保证 `1 SwarmTask = 1 独立 delegation 会话`，
        杜绝同 Bot 并发接多单时共享会话导致 Fencing Token 串台。
        """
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
            dedicated_session=dedicated_session,
            task_title=task_title,
            inherit_caller_worktree=inherit_caller_worktree,
        )

    async def _resolve_explicit_session(self, *, swarm_id: str, session_id: str) -> ResolvedPeerTarget:
        """校验显式 `session_id` 存在且未绑定其他 Swarm。"""
        session_row = await self._peers.get_session(session_id)
        if session_row is None or session_row.archived_at is not None:
            raise SwarmTargetNotFoundError(entity="session", target=session_id)

        bound_swarm = await self._task_repo.find_swarm_id_for_session(session_id)
        if bound_swarm is not None and bound_swarm != swarm_id:
            log.warning(
                "拒绝跨 Swarm 路由到异构会话",
                event_name="swarm_cross_scope_route_rejected",
                target_session_id=session_id,
                bound_swarm_id=bound_swarm,
                caller_swarm_id=swarm_id,
            )
            raise SwarmScopeError(
                f"Session '{session_id}' belongs to swarm '{bound_swarm}', not '{swarm_id}'.",
                details={
                    "target_session_id": session_id,
                    "target_swarm_id": bound_swarm,
                    "caller_swarm_id": swarm_id,
                },
            )

        bot = await self._peers.get_bot(session_row.bot_id)
        if bot is None:
            raise SwarmTargetNotFoundError(entity="bot", target=session_row.bot_id)

        return ResolvedPeerTarget(
            bot_id=bot.id,
            bot_name=bot.name,
            session_id=session_row.id,
            swarm_id=swarm_id,
            created_session=False,
            resolution_scope="explicit_session",
        )

    async def _resolve_bot(self, raw_target: str) -> BotRow:
        """按 `bot_id`、`bot:<bot_id>` 或唯一 `name`（大小写不敏感，剥离可选 `@` 或 `bot:` 前缀）查找活跃 Bot。"""
        cleaned = raw_target.strip()
        if cleaned.casefold().startswith("bot:"):
            cleaned = cleaned[4:].strip()
        normalized = cleaned.lstrip("@").strip()
        if not normalized:
            raise SwarmTargetNotFoundError(entity="bot", target=raw_target)

        bot: BotRow | None = None
        if normalized.startswith(ID_PREFIX_BOT):
            bot = await self._peers.get_bot(normalized)
        if bot is None:
            bot = await self._peers.get_bot_by_name(normalized)
        if bot is None and not normalized.startswith(ID_PREFIX_BOT):
            bot = await self._peers.get_bot(normalized)
        if bot is None or bot.archived_at is not None:
            raise SwarmTargetNotFoundError(entity="bot", target=raw_target)
        return bot

    async def _resolve_effective_context(
        self,
        *,
        caller_session_id: str | None,
        worktree_id: str | None,
        project_id: str | None,
        inherit_caller_worktree: bool = True,
    ) -> tuple[str | None, str | None]:
        """按策略解析目标会话的 `worktree_id` 与 `project_id`；禁用隐式继承时仅继承 `project_id`。"""
        if caller_session_id is None or (worktree_id is not None and project_id is not None):
            return worktree_id, project_id
        caller_session = await self._peers.get_session(caller_session_id)
        if caller_session is None:
            return worktree_id, project_id
        resolved_wt = (
            worktree_id
            if worktree_id is not None
            else (caller_session.worktree_id if inherit_caller_worktree else None)
        )
        return (
            resolved_wt,
            project_id if project_id is not None else caller_session.project_id,
        )

    async def _resolve_bot_session(
        self,
        *,
        swarm_id: str,
        bot: BotRow,
        caller_session_id: str | None,
        worktree_id: str | None,
        project_id: str | None,
        dedicated_session: bool = False,
        task_title: str | None = None,
        inherit_caller_worktree: bool = True,
    ) -> ResolvedPeerTarget:
        """在 `(swarm_id, bot_id)` 互斥保护下复用或创建目标 Bot 的专属子会话。"""
        async with self._lock_for(swarm_id, bot.id):
            if not dedicated_session:
                existing_in_swarm = await self._task_repo.find_session_for_bot_in_swarm(swarm_id, bot.id)
                if existing_in_swarm is not None:
                    return ResolvedPeerTarget(
                        bot_id=bot.id,
                        bot_name=bot.name,
                        session_id=existing_in_swarm,
                        swarm_id=swarm_id,
                        created_session=False,
                        resolution_scope="swarm_existing",
                    )

            effective_worktree_id, effective_project_id = await self._resolve_effective_context(
                caller_session_id=caller_session_id,
                worktree_id=worktree_id,
                project_id=project_id,
                inherit_caller_worktree=inherit_caller_worktree,
            )

            if not dedicated_session and effective_worktree_id is not None:
                unbound_wt_session = await self._find_unbound_worktree_session(
                    swarm_id=swarm_id,
                    bot_id=bot.id,
                    worktree_id=effective_worktree_id,
                )
                if unbound_wt_session is not None:
                    return ResolvedPeerTarget(
                        bot_id=bot.id,
                        bot_name=bot.name,
                        session_id=unbound_wt_session,
                        swarm_id=swarm_id,
                        created_session=False,
                        resolution_scope="worktree_existing",
                    )

            session_title = f"Swarm {bot.name}: {task_title[:48]}" if task_title else f"Swarm {bot.name}"
            created = await self._peers.create_delegation_session(
                bot_id=bot.id,
                harness_id=bot.default_harness_id,
                project_id=effective_project_id,
                worktree_id=effective_worktree_id,
                parent_session_id=caller_session_id,
                parent_call_id=f"swarm:{swarm_id}:{bot.id}",
                title=session_title,
            )
            await self._init_journal_if_configured(
                session_id=created.id,
                bot=bot,
                worktree_id=effective_worktree_id,
                caller_session_id=caller_session_id,
            )
            log.info(
                "已为 Swarm 自动创建专属 Bot 子会话",
                event_name="swarm_bot_session_created",
                swarm_id=swarm_id,
                bot_id=bot.id,
                bot_name=bot.name,
                session_id=created.id,
                worktree_id=effective_worktree_id,
            )
            return ResolvedPeerTarget(
                bot_id=bot.id,
                bot_name=bot.name,
                session_id=created.id,
                swarm_id=swarm_id,
                created_session=True,
                resolution_scope="swarm_created",
            )

    async def _init_journal_if_configured(
        self,
        *,
        session_id: str,
        bot: BotRow,
        worktree_id: str | None,
        caller_session_id: str | None,
    ) -> None:
        """若启用会话日志则初始化新创建子会话的本地 JSONL 日志文件。"""
        if self._journal is None:
            return
        worktree = await self._peers.get_worktree(worktree_id) if worktree_id is not None else None
        cwd = worktree.path if worktree is not None else str(self._db.home / "bots" / bot.id / "workspace")
        await self._journal.init_session(
            session_id,
            cwd=cwd,
            agent=bot.name,
            model=bot.default_model or "default",
            parent_session_id=caller_session_id,
        )

    async def _find_unbound_worktree_session(
        self,
        *,
        swarm_id: str,
        bot_id: str,
        worktree_id: str,
    ) -> str | None:
        """在指定工作树下查找尚未绑定其他 Swarm 的 delegation 会话。"""
        candidates = await self._peers.list_worktree_delegation_sessions(
            bot_id=bot_id,
            worktree_id=worktree_id,
            limit=20,
        )
        for cand in candidates:
            bound = await self._task_repo.find_swarm_id_for_session(cand.id)
            if bound is None or bound == swarm_id:
                return cand.id
        return None


__all__ = ["ScopedBotRouter"]
