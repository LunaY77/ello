# pyright: strict
"""`PageLedger` 标签页归属账本：追踪 `opened_by` 并严防 Bot 误关用户标签页。"""

from __future__ import annotations

import asyncio
import contextlib
import json
import os
import tempfile
from collections.abc import Collection
from pathlib import Path
from typing import Any, cast

from pydantic import BaseModel, ConfigDict, Field

from ello.core.errors import ResourceNotFoundError
from ello.models.enums import BrowserHostKind

from .errors import TabOwnershipError
from .models import BrowserControlOwner, BrowserTabView, validate_browser_tab_id, validate_opened_by


class PageLedgerEntry(BaseModel):
    """单个标签页在 `PageLedger` 中的归属与人工接管状态记录。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    browser_tab_id: str = Field(min_length=1)
    profile_id: str = Field(min_length=1)
    session_id: str | None = None
    project_id: str | None = None
    opened_by: str = "user"
    url: str = "about:blank"
    title: str = ""
    host_kind: BrowserHostKind = "desktop"
    is_pinned: bool = False
    handoff_active: bool = False
    handoff_inbox_item_id: str | None = None
    control_owner: BrowserControlOwner = "agent"
    control_epoch: int = Field(default=0, ge=0)
    last_active_at: str = Field(min_length=1)
    created_at: str = Field(min_length=1)

    def to_tab_view(self) -> BrowserTabView:
        """转换为对外只读 `BrowserTabView`。"""
        return BrowserTabView(
            browser_tab_id=self.browser_tab_id,
            session_id=self.session_id,
            project_id=self.project_id,
            profile_id=self.profile_id,
            url=self.url,
            title=self.title,
            host_kind=self.host_kind,
            is_pinned=self.is_pinned,
            opened_by=self.opened_by,
            handoff_active=self.handoff_active,
            handoff_inbox_item_id=self.handoff_inbox_item_id,
            control_owner=self.control_owner,
            control_epoch=self.control_epoch,
            last_active_at=self.last_active_at,
            created_at=self.created_at,
        )


def _write_json_atomic(path: Path, payload: dict[str, Any]) -> None:
    """使用目录内唯一临时文件 + `fsync` + `os.replace` 原子落盘，消除并发写冲突。"""
    path.parent.mkdir(parents=True, exist_ok=True)
    serialized = json.dumps(payload, ensure_ascii=False, indent=2)
    tmp_path: str | None = None
    try:
        with tempfile.NamedTemporaryFile(
            mode="w",
            encoding="utf-8",
            dir=path.parent,
            prefix=f".{path.name}.",
            suffix=".tmp",
            delete=False,
        ) as handle:
            tmp_path = handle.name
            handle.write(serialized)
            handle.flush()
            os.fsync(handle.fileno())
        os.replace(tmp_path, path)
    except BaseException:
        if tmp_path is not None:
            with contextlib.suppress(OSError):
                os.unlink(tmp_path)
        raise


def _read_json_if_exists(path: Path) -> dict[str, Any] | None:
    if not path.is_file():
        return None
    raw = json.loads(path.read_text(encoding="utf-8"))
    if isinstance(raw, dict):
        return cast(dict[str, Any], raw)
    return None


class PageLedger:
    """维护全部活跃 `browser_tab_id`（`btab_...`）的 `opened_by`（`user` | `bot:<id>`）归属与关闭守卫。"""

    def __init__(self, *, persist_path: Path | None = None) -> None:
        self._persist_path = persist_path
        self._entries: dict[str, PageLedgerEntry] = {}
        self._version = 0
        self._flush_lock = asyncio.Lock()

    @property
    def entry_count(self) -> int:
        """账本当前记录的标签页数量。"""
        return len(self._entries)

    async def load(self) -> int:
        """如配置了持久化路径，异步加载已落盘的标签归属账本。"""
        if self._persist_path is None:
            return 0
        raw = await asyncio.to_thread(_read_json_if_exists, self._persist_path)
        if raw is None:
            return 0
        raw_entries = raw.get("entries")
        if not isinstance(raw_entries, dict):
            return 0
        loaded = 0
        for tab_id, item in cast(dict[str, Any], raw_entries).items():
            if not isinstance(item, dict):
                continue
            entry = PageLedgerEntry.model_validate(item)
            self._entries[tab_id] = entry
            loaded += 1
        version = raw.get("version")
        if isinstance(version, int) and version >= 0:
            self._version = version
        return loaded

    async def _flush(self) -> None:
        if self._persist_path is None:
            return
        async with self._flush_lock:
            self._version += 1
            payload: dict[str, Any] = {
                "version": self._version,
                "entries": {tab_id: entry.model_dump(mode="json") for tab_id, entry in self._entries.items()},
            }
            await asyncio.to_thread(_write_json_atomic, self._persist_path, payload)

    async def record_open(
        self,
        *,
        browser_tab_id: str,
        profile_id: str,
        opened_by: str,
        url: str = "about:blank",
        title: str = "",
        host_kind: BrowserHostKind = "desktop",
        session_id: str | None = None,
        project_id: str | None = None,
        is_pinned: bool = False,
        last_active_at: str,
        created_at: str,
    ) -> PageLedgerEntry:
        """登记新建标签页及其归属主体（`user` 或 `bot:<id>`）。"""
        valid_id = validate_browser_tab_id(browser_tab_id)
        valid_owner = validate_opened_by(opened_by)
        entry = PageLedgerEntry(
            browser_tab_id=valid_id,
            profile_id=profile_id,
            session_id=session_id,
            project_id=project_id,
            opened_by=valid_owner,
            url=url,
            title=title,
            host_kind=host_kind,
            is_pinned=is_pinned,
            last_active_at=last_active_at,
            created_at=created_at,
        )
        self._entries[valid_id] = entry
        await self._flush()
        return entry

    def get(self, browser_tab_id: str) -> PageLedgerEntry | None:
        """按 `browser_tab_id` 查询账本条目。"""
        return self._entries.get(browser_tab_id)

    def list_entries(
        self,
        *,
        session_id: str | None = None,
        project_id: str | None = None,
        opened_by: str | None = None,
    ) -> list[PageLedgerEntry]:
        """按会话、项目或归属主体过滤并按最近活跃时间倒序列举账本条目。"""
        results: list[PageLedgerEntry] = []
        for entry in self._entries.values():
            if session_id is not None and entry.session_id != session_id:
                continue
            if project_id is not None and entry.project_id != project_id:
                continue
            if opened_by is not None and entry.opened_by != opened_by:
                continue
            results.append(entry)
        results.sort(key=lambda item: item.last_active_at, reverse=True)
        return results

    async def update_metadata(
        self,
        browser_tab_id: str,
        *,
        url: str | None = None,
        title: str | None = None,
        host_kind: BrowserHostKind | None = None,
        is_pinned: bool | None = None,
        last_active_at: str | None = None,
    ) -> PageLedgerEntry | None:
        """更新标签页的 URL、标题、宿主类型、固定标记或活跃时间（保留原始 `opened_by` 归属）。"""
        existing = self._entries.get(browser_tab_id)
        if existing is None:
            return None
        updates: dict[str, Any] = {}
        if url is not None:
            updates["url"] = url
        if title is not None:
            updates["title"] = title
        if host_kind is not None:
            updates["host_kind"] = host_kind
        if is_pinned is not None:
            updates["is_pinned"] = is_pinned
        if last_active_at is not None:
            updates["last_active_at"] = last_active_at
        updated = existing.model_copy(update=updates)
        self._entries[browser_tab_id] = updated
        await self._flush()
        return updated

    async def set_handoff_state(
        self,
        browser_tab_id: str,
        *,
        active: bool,
        inbox_item_id: str | None,
    ) -> PageLedgerEntry | None:
        """标记或解除指定标签页的人工接管挂起态，同步切换 `control_owner` 并递增 `control_epoch`。"""
        existing = self._entries.get(browser_tab_id)
        if existing is None:
            return None
        next_owner: BrowserControlOwner = "human" if active else "agent"
        updated = existing.model_copy(
            update={
                "handoff_active": active,
                "handoff_inbox_item_id": inbox_item_id if active else None,
                "control_owner": next_owner,
                "control_epoch": existing.control_epoch + 1,
            }
        )
        self._entries[browser_tab_id] = updated
        await self._flush()
        return updated

    async def set_human_takeover(self, browser_tab_id: str) -> PageLedgerEntry | None:
        """人类主动原子抢占指定标签页控制权：切 `control_owner='human'`、置接管态并递增 `control_epoch`。"""
        existing = self._entries.get(browser_tab_id)
        if existing is None:
            return None
        updated = existing.model_copy(
            update={
                "handoff_active": True,
                "control_owner": "human",
                "control_epoch": existing.control_epoch + 1,
            }
        )
        self._entries[browser_tab_id] = updated
        await self._flush()
        return updated

    def can_close(self, browser_tab_id: str, *, actor: str, force: bool = False) -> bool:
        """判断 `actor` 是否有权关闭指定标签页：Bot 只能自动关闭自己打开且未固定的标签页。"""
        valid_actor = validate_opened_by(actor)
        entry = self._entries.get(browser_tab_id)
        if entry is None:
            return False
        if valid_actor == "user":
            return True
        if force:
            return entry.opened_by == valid_actor
        return entry.opened_by == valid_actor and not entry.is_pinned

    def assert_can_close(self, browser_tab_id: str, *, actor: str, force: bool = False) -> PageLedgerEntry:
        """强校验关闭归属权；越权关闭用户或他 Bot 标签页时抛出 `TabOwnershipError`（403）。"""
        valid_actor = validate_opened_by(actor)
        entry = self._entries.get(browser_tab_id)
        if entry is None:
            raise ResourceNotFoundError(entity="browser_tab", entity_id=browser_tab_id)
        if valid_actor == "user":
            return entry
        if entry.opened_by != valid_actor:
            raise TabOwnershipError(
                f"Actor '{valid_actor}' cannot close tab '{browser_tab_id}' opened by '{entry.opened_by}'.",
                details={
                    "browser_tab_id": browser_tab_id,
                    "actor": valid_actor,
                    "opened_by": entry.opened_by,
                },
            )
        if entry.is_pinned and not force:
            raise TabOwnershipError(
                f"Actor '{valid_actor}' cannot auto-close pinned tab '{browser_tab_id}'.",
                details={
                    "browser_tab_id": browser_tab_id,
                    "actor": valid_actor,
                    "is_pinned": True,
                },
            )
        return entry

    async def record_close(self, browser_tab_id: str, *, actor: str, force: bool = False) -> PageLedgerEntry:
        """校验归属权后从账本移除指定标签页。"""
        entry = self.assert_can_close(browser_tab_id, actor=actor, force=force)
        self._entries.pop(browser_tab_id, None)
        await self._flush()
        return entry

    def closable_tabs_for_bot(
        self,
        bot_id: str,
        *,
        keep_tab_ids: Collection[str] = (),
    ) -> list[str]:
        """筛选指定 Bot 可安全自动清理的标签页 ID（严格排除用户标签页、他 Bot 标签页与固定标签页）。"""
        owner = f"bot:{bot_id}" if not bot_id.startswith("bot:") else bot_id
        validate_opened_by(owner)
        keep_set = set(keep_tab_ids)
        return [
            entry.browser_tab_id
            for entry in self._entries.values()
            if entry.opened_by == owner and not entry.is_pinned and entry.browser_tab_id not in keep_set
        ]


__all__ = ["PageLedger", "PageLedgerEntry"]
