# pyright: strict
"""单 Run 作用域临时令牌注册表（256-bit 随机熵、常量时间校验、Run 结束立即吊销）。"""

from __future__ import annotations

import hashlib
import hmac
import secrets
import threading
import time
from collections.abc import AsyncGenerator, Generator
from contextlib import asynccontextmanager, contextmanager
from dataclasses import dataclass
from datetime import UTC, datetime

from pydantic import BaseModel, ConfigDict, Field

from ello.core.logging import log
from ello.models.enums import SessionPermissionMode
from ello.services.bots.models import BotToolsConfig
from ello.services.realtime.session_bus import HarnessId

DEFAULT_MAX_ACTIVE_RUN_TOKENS = 4096


def _utc_now_iso() -> str:
    return datetime.now(UTC).isoformat(timespec="milliseconds").replace("+00:00", "Z")


def _token_digest(token: str) -> bytes:
    return hashlib.sha256(token.encode("utf-8")).digest()


class RunTokenScope(BaseModel):
    """绑定到单次 Run 的不可变内部桥接身份与权限作用域。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    run_id: str = Field(min_length=1)
    session_id: str = Field(min_length=1)
    bot_id: str = Field(min_length=1)
    project_id: str | None = None
    worktree_id: str | None = None
    swarm_id: str | None = None
    dispatch_id: str | None = None
    harness: HarnessId = "native"
    permission_mode: SessionPermissionMode = "accept_edits"
    allow_full_access: bool = False
    tools_config: BotToolsConfig = Field(default_factory=lambda: BotToolsConfig(browser=True))
    issued_at: str = Field(default_factory=_utc_now_iso)


@dataclass(frozen=True, slots=True)
class IssuedRunToken:
    """签发给单次 Run 的临时凭据对（调用方仅通过受控环境变量注入子进程）。"""

    token: str
    scope: RunTokenScope


@dataclass(frozen=True, slots=True)
class _StoredTokenEntry:
    raw_token: str
    scope: RunTokenScope
    expires_mono: float | None


class RunTokenRegistry:
    """进程内有界、线程安全的单 Run 临时令牌注册表。

    - 每次 `issue()` 生成 256-bit 密码学随机 `ELLO_RUN_TOKEN`；
    - `verify()` 使用 SHA-256 桶索引 + `hmac.compare_digest` 常量时间比对，且校验 TTL；
    - Run 结束或取消时调用 `revoke(run_id)` 立即使该 Run 令牌失效。
    """

    def __init__(self, *, max_active: int = DEFAULT_MAX_ACTIVE_RUN_TOKENS) -> None:
        if max_active < 1:
            raise ValueError("max_active must be >= 1")
        self._max_active = max_active
        self._lock = threading.Lock()
        self._by_digest: dict[bytes, _StoredTokenEntry] = {}
        self._digests_by_run: dict[str, set[bytes]] = {}

    @property
    def max_active(self) -> int:
        """注册表允许同时持有的最大活跃令牌数。"""
        return self._max_active

    @property
    def active_count(self) -> int:
        """当前有效（未过期且未吊销）的令牌数量。"""
        with self._lock:
            self._evict_expired_locked(time.monotonic())
            return len(self._by_digest)

    def _evict_expired_locked(self, now_mono: float) -> int:
        expired = [
            digest
            for digest, entry in self._by_digest.items()
            if entry.expires_mono is not None and now_mono >= entry.expires_mono
        ]
        for digest in expired:
            self._remove_digest_locked(digest)
        return len(expired)

    def _remove_digest_locked(self, digest: bytes) -> _StoredTokenEntry | None:
        entry = self._by_digest.pop(digest, None)
        if entry is None:
            return None
        run_digests = self._digests_by_run.get(entry.scope.run_id)
        if run_digests is not None:
            run_digests.discard(digest)
            if not run_digests:
                self._digests_by_run.pop(entry.scope.run_id, None)
        return entry

    def issue(
        self,
        *,
        run_id: str,
        session_id: str,
        bot_id: str,
        project_id: str | None = None,
        worktree_id: str | None = None,
        swarm_id: str | None = None,
        dispatch_id: str | None = None,
        harness: HarnessId = "native",
        permission_mode: SessionPermissionMode = "accept_edits",
        allow_full_access: bool = False,
        tools_config: BotToolsConfig | None = None,
        ttl_seconds: float | None = None,
    ) -> IssuedRunToken:
        """为指定 Run 签发 256-bit 随机临时令牌。"""
        if ttl_seconds is not None and ttl_seconds <= 0:
            raise ValueError("ttl_seconds must be > 0 when specified")

        scope = RunTokenScope(
            run_id=run_id,
            session_id=session_id,
            bot_id=bot_id,
            project_id=project_id,
            worktree_id=worktree_id,
            swarm_id=swarm_id,
            dispatch_id=dispatch_id,
            harness=harness,
            permission_mode=permission_mode,
            allow_full_access=allow_full_access,
            tools_config=tools_config if tools_config is not None else BotToolsConfig(browser=True),
        )
        raw_token = secrets.token_urlsafe(32)
        digest = _token_digest(raw_token)
        now_mono = time.monotonic()
        expires_mono = now_mono + ttl_seconds if ttl_seconds is not None else None

        with self._lock:
            self._evict_expired_locked(now_mono)
            if len(self._by_digest) >= self._max_active:
                raise RuntimeError(f"RunTokenRegistry capacity reached (max_active={self._max_active}).")
            self._by_digest[digest] = _StoredTokenEntry(
                raw_token=raw_token,
                scope=scope,
                expires_mono=expires_mono,
            )
            self._digests_by_run.setdefault(run_id, set()).add(digest)

        log.debug(
            "已签发单 Run 内部桥接令牌",
            event_name="internal_run_token_issued",
            run_id=run_id,
            session_id=session_id,
            bot_id=bot_id,
            dispatch_id=dispatch_id,
        )
        return IssuedRunToken(token=raw_token, scope=scope)

    def verify(self, token: str | None) -> RunTokenScope | None:
        """常量时间校验临时令牌，有效则返回绑定的 `RunTokenScope`，无效/过期/已吊销返回 None。"""
        if not token or not token.isascii():
            return None
        digest = _token_digest(token)
        now_mono = time.monotonic()
        with self._lock:
            entry = self._by_digest.get(digest)
            if entry is None:
                return None
            if entry.expires_mono is not None and now_mono >= entry.expires_mono:
                self._remove_digest_locked(digest)
                return None
            if not hmac.compare_digest(entry.raw_token, token):
                return None
            return entry.scope

    def revoke(self, run_id: str) -> int:
        """立即吊销指定 `run_id` 关联的全部临时令牌，返回被吊销数量。"""
        with self._lock:
            digests = self._digests_by_run.pop(run_id, None)
            if not digests:
                return 0
            removed = 0
            for digest in digests:
                if self._by_digest.pop(digest, None) is not None:
                    removed += 1
        log.debug(
            "已吊销单 Run 内部桥接令牌",
            event_name="internal_run_token_revoked",
            run_id=run_id,
            revoked=removed,
        )
        return removed

    def revoke_token(self, token: str) -> bool:
        """按令牌明文立即吊销单个临时令牌。"""
        if not token:
            return False
        digest = _token_digest(token)
        with self._lock:
            entry = self._by_digest.get(digest)
            if entry is None or not hmac.compare_digest(entry.raw_token, token):
                return False
            self._remove_digest_locked(digest)
        log.debug(
            "已按令牌吊销单 Run 内部桥接令牌",
            event_name="internal_run_token_revoked_by_value",
            run_id=entry.scope.run_id,
        )
        return True

    def clear(self) -> None:
        """清空所有活跃令牌（通常用于停机清理）。"""
        with self._lock:
            self._by_digest.clear()
            self._digests_by_run.clear()

    @contextmanager
    def scoped_token_sync(
        self,
        *,
        run_id: str,
        session_id: str,
        bot_id: str,
        project_id: str | None = None,
        worktree_id: str | None = None,
        swarm_id: str | None = None,
        dispatch_id: str | None = None,
        harness: HarnessId = "native",
        permission_mode: SessionPermissionMode = "accept_edits",
        allow_full_access: bool = False,
        ttl_seconds: float | None = None,
    ) -> Generator[IssuedRunToken]:
        """同步上下文管理器：进入时签发单 Run 令牌，退出时保证立即吊销。"""
        issued = self.issue(
            run_id=run_id,
            session_id=session_id,
            bot_id=bot_id,
            project_id=project_id,
            worktree_id=worktree_id,
            swarm_id=swarm_id,
            dispatch_id=dispatch_id,
            harness=harness,
            permission_mode=permission_mode,
            allow_full_access=allow_full_access,
            ttl_seconds=ttl_seconds,
        )
        try:
            yield issued
        finally:
            self.revoke_token(issued.token)

    @asynccontextmanager
    async def scoped_token(
        self,
        *,
        run_id: str,
        session_id: str,
        bot_id: str,
        project_id: str | None = None,
        worktree_id: str | None = None,
        swarm_id: str | None = None,
        dispatch_id: str | None = None,
        harness: HarnessId = "native",
        permission_mode: SessionPermissionMode = "accept_edits",
        allow_full_access: bool = False,
        ttl_seconds: float | None = None,
    ) -> AsyncGenerator[IssuedRunToken]:
        """异步上下文管理器：进入时签发单 Run 令牌，退出或取消时立即吊销。"""
        issued = self.issue(
            run_id=run_id,
            session_id=session_id,
            bot_id=bot_id,
            project_id=project_id,
            worktree_id=worktree_id,
            swarm_id=swarm_id,
            dispatch_id=dispatch_id,
            harness=harness,
            permission_mode=permission_mode,
            allow_full_access=allow_full_access,
            ttl_seconds=ttl_seconds,
        )
        try:
            yield issued
        finally:
            self.revoke_token(issued.token)


__all__ = [
    "DEFAULT_MAX_ACTIVE_RUN_TOKENS",
    "IssuedRunToken",
    "RunTokenRegistry",
    "RunTokenScope",
]
