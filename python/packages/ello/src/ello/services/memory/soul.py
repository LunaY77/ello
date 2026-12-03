# pyright: strict
"""独立 `SOUL.md` 原子读写存储：强 ETag (`sha256[:16]`) 乐观锁、跨进程 `FileLock` 与 DB/SSE 同步。"""

from __future__ import annotations

import asyncio
from collections.abc import Awaitable, Callable
from pathlib import Path

from filelock import FileLock

from ello.core.database import Database
from ello.core.errors import EtagConflictError, ResourceNotFoundError
from ello.services.realtime import RealtimeHub

from .layout import (
    MemoryLayout,
    compute_etag,
    read_regular_file_bytes,
    replace_file_atomic,
)
from .models import SoulDocument
from .repository import MemoryTidyRunRepository

type SoulUpdatedHook = Callable[[str, str, str], Awaitable[None] | None]


class SoulStore:
    """管理 `$ELLO_HOME/bots/<bot_id>/SOUL.md` 的异步原子读写与强 ETag 并发保护。"""

    def __init__(
        self,
        db: Database,
        layout: MemoryLayout,
        *,
        realtime: RealtimeHub | None = None,
        on_soul_updated: SoulUpdatedHook | None = None,
    ) -> None:
        self._repo = MemoryTidyRunRepository(db)
        self._layout = layout
        self._realtime = realtime
        self._on_soul_updated = on_soul_updated

    def set_updated_hook(self, hook: SoulUpdatedHook | None) -> None:
        """设置 `SOUL.md` 经 API 写入成功后的异步热重载回调。"""
        self._on_soul_updated = hook

    async def read(self, bot_id: str) -> SoulDocument:
        """异步读取指定 Bot 的 `SOUL.md` 正文与 16 位强 ETag。"""
        bot = await self._repo.get_bot(bot_id)
        if bot is None:
            raise ResourceNotFoundError(entity="bot", entity_id=bot_id)
        paths = self._layout.bot_paths(bot_id)
        loaded = await asyncio.to_thread(read_regular_file_bytes, self._layout.home, paths.soul_file)
        if loaded is None:
            empty_etag = compute_etag(b"")
            return SoulDocument(
                bot_id=bot_id,
                content="",
                etag=empty_etag,
                revision=empty_etag,
                updated_at=bot.updated_at,
            )
        raw, updated_at = loaded
        etag = compute_etag(raw)
        return SoulDocument(
            bot_id=bot_id,
            content=raw.decode("utf-8", errors="replace"),
            etag=etag,
            revision=etag,
            updated_at=updated_at,
        )

    async def write(
        self,
        bot_id: str,
        *,
        content: str,
        expected_etag: str,
    ) -> SoulDocument:
        """按强 ETag 乐观锁原子更新 `SOUL.md`，冲突时抛出 409 `EtagConflictError`。"""
        bot = await self._repo.get_bot(bot_id)
        if bot is None:
            raise ResourceNotFoundError(entity="bot", entity_id=bot_id)

        paths = self._layout.bot_paths(bot_id)
        new_etag, updated_at, changed = await asyncio.to_thread(
            self._write_sync,
            paths.root,
            paths.soul_file,
            paths.soul_lock_file,
            content,
            expected_etag,
        )

        if changed or bot.soul_revision != new_etag:
            bot_revision = await self._repo.update_bot_soul_revision(bot_id, new_etag)

            if self._realtime is not None and not self._realtime.is_closed:
                self._realtime.publish_global(
                    "bot",
                    bot_id,
                    "updated",
                    event="bot.soul_updated",
                    revision=bot_revision,
                    scope={"bot_id": bot_id},
                    payload={"soul_revision": new_etag, "etag": new_etag},
                )

            if self._on_soul_updated is not None:
                maybe_awaitable = self._on_soul_updated(bot_id, content, new_etag)
                if maybe_awaitable is not None:
                    await maybe_awaitable

        return SoulDocument(
            bot_id=bot_id,
            content=content,
            etag=new_etag,
            revision=new_etag,
            updated_at=updated_at,
        )

    def _write_sync(
        self,
        bot_root: Path,
        soul_file: Path,
        lock_file: Path,
        content: str,
        expected_etag: str,
    ) -> tuple[str, str, bool]:
        """在进程间 `FileLock` 保护下校验 ETag 并原子替换 `SOUL.md`。"""
        bot_root.mkdir(mode=0o700, parents=True, exist_ok=True)
        with FileLock(lock_file):
            loaded = read_regular_file_bytes(self._layout.home, soul_file)
            current_bytes = loaded[0] if loaded is not None else b""
            current_etag = compute_etag(current_bytes)
            if current_etag != expected_etag:
                raise EtagConflictError(
                    path=str(soul_file),
                    expected_etag=expected_etag,
                    current_etag=current_etag,
                )
            new_bytes = content.encode("utf-8")
            new_etag = compute_etag(new_bytes)
            if loaded is not None and new_bytes == current_bytes:
                return new_etag, loaded[1], False
            updated_at = replace_file_atomic(self._layout.home, soul_file, new_bytes)
            return new_etag, updated_at, True


__all__ = ["SoulStore", "SoulUpdatedHook"]
