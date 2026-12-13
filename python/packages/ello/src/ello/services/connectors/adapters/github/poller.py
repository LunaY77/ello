# pyright: strict
"""按需分级 ETag 条件轮询调度器（L1 活跃 watch-pr / L2 活跃 Work Item / L3 休眠 / Webhook 兜底对账）。"""

from __future__ import annotations

import asyncio
import contextlib
import time
from collections import OrderedDict
from collections.abc import Awaitable, Callable, Collection
from dataclasses import dataclass
from typing import Literal

from ello.core.logging import log
from ello.services.github.errors import GitHubAuthError, GitHubRateLimitError
from ello.services.github.models import GitHubNormalizedEvent
from ello.services.github.service import GitHubService

L1_ACTIVE_CI_INTERVAL_SEC = 15.0
L1_IDLE_CI_INTERVAL_SEC = 45.0
L1_IDLE_DOWNGRADE_AFTER_SEC = 600.0
L2_WORK_ITEM_INTERVAL_SEC = 60.0
WEBHOOK_RECONCILE_INTERVAL_SEC = 300.0
L3_SLEEP_POLL_CHECK_SEC = 30.0
MAX_SEEN_STATE_KEYS = 4096

type TokenProvider = Callable[[str], Awaitable[tuple[str, str]]]
type EventEmitter = Callable[[GitHubNormalizedEvent], Awaitable[None]]
type WhitelistProvider = Callable[[], Awaitable[Collection[str]]]


@dataclass(slots=True)
class _TargetScheduleState:
    last_polled_at: float = 0.0
    last_changed_at: float = 0.0
    ci_pending: bool = True


class GitHubEventPoller:
    """按需分级 ETag 条件轮询器：绝不全仓盲扫，无活跃依赖自动休眠，Webhook 模式退居 5 分钟兜底。"""

    def __init__(
        self,
        *,
        github_service: GitHubService,
        token_provider: TokenProvider,
        on_event: EventEmitter,
        transport_mode: Literal["polling", "reverse"] = "polling",
        owner_github_id: str | None = None,
        whitelist_provider: WhitelistProvider | None = None,
        clock: Callable[[], float] = time.monotonic,
    ) -> None:
        self._github = github_service
        self._token_provider = token_provider
        self._on_event = on_event
        self._transport_mode = transport_mode
        self._owner_github_id = owner_github_id
        self._whitelist_provider = whitelist_provider
        self._clock = clock

        self._states: dict[tuple[str, str, str, int], _TargetScheduleState] = {}
        self._seen_state_keys: OrderedDict[str, None] = OrderedDict()
        self._wake_event = asyncio.Event()
        self._task: asyncio.Task[None] | None = None
        self._stopping = False

    def record_seen_state_key(self, state_key: str) -> None:
        """记录已由 Webhook 或轮询消费过的 `state_key`，防止双模重复触发工作流。"""
        if not state_key:
            return
        self._seen_state_keys[state_key] = None
        self._seen_state_keys.move_to_end(state_key)
        while len(self._seen_state_keys) > MAX_SEEN_STATE_KEYS:
            self._seen_state_keys.popitem(last=False)

    def has_seen_state_key(self, state_key: str) -> bool:
        """判断给定 `state_key` 是否已触发过工作流事件。"""
        return state_key in self._seen_state_keys

    def wake(self) -> None:
        """立即唤醒轮询循环（例如新增 `watch-pr` 升级 L1 追踪时）。"""
        self._wake_event.set()

    def start(self, *, name: str = "github-poller") -> asyncio.Task[None]:
        """启动后台轮询协程（幂等）。"""
        if self._task is not None and not self._task.done():
            return self._task
        self._stopping = False
        self._task = asyncio.create_task(self._run_loop(), name=name)
        return self._task

    async def stop(self) -> None:
        """优雅停止轮询协程并等待其退出。"""
        self._stopping = True
        self._wake_event.set()
        task = self._task
        self._task = None
        if task is not None and not task.done():
            task.cancel()
            with contextlib.suppress(asyncio.CancelledError):
                await task

    def compute_target_interval(
        self,
        *,
        tier: Literal["L1", "L2"],
        state: _TargetScheduleState,
        host: str,
        account: str,
    ) -> float | None:
        """计算目标对象的有效轮询间隔；返回 `None` 表示当前应跳过（如 L2 因配额低水位暂停）。"""
        if self._transport_mode == "reverse":
            return WEBHOOK_RECONCILE_INTERVAL_SEC

        if tier == "L2":
            if self._github.rate_limits.should_pause_l2(host=host, account=account):
                return None
            return L2_WORK_ITEM_INTERVAL_SEC

        now = self._clock()
        if state.ci_pending:
            base = L1_ACTIVE_CI_INTERVAL_SEC
        elif now - state.last_changed_at >= L1_IDLE_DOWNGRADE_AFTER_SEC:
            base = L1_IDLE_CI_INTERVAL_SEC
        else:
            base = L1_ACTIVE_CI_INTERVAL_SEC

        return self._github.rate_limits.recommended_l1_interval(
            base_interval_sec=base,
            host=host,
            account=account,
        )

    async def _poll_single_target(
        self,
        *,
        tier: Literal["L1", "L2"],
        key: tuple[str, str, str, int],
        now: float,
        whitelist_ids: Collection[str],
    ) -> tuple[list[GitHubNormalizedEvent], bool]:
        """轮询单个 PR 目标；返回 `(新事件列表, 是否命中限流需中止本轮)`。"""
        host, owner, repo, number = key
        state = self._states.setdefault(key, _TargetScheduleState(last_polled_at=0.0, last_changed_at=now))
        try:
            token, account = await self._token_provider(host)
        except GitHubAuthError:
            return [], False

        interval = self.compute_target_interval(tier=tier, state=state, host=host, account=account)
        if interval is None or (state.last_polled_at > 0.0 and (now - state.last_polled_at) < interval):
            return [], False

        state.last_polled_at = now
        try:
            snapshot, diff_events, resp = await self._github.sync_pr_snapshot(
                host=host,
                owner=owner,
                repo=repo,
                number=number,
                token=token,
                account=account,
                include_reviews=(tier == "L1"),
                owner_github_id=self._owner_github_id,
                whitelist_peer_ids=whitelist_ids,
            )
        except GitHubRateLimitError:
            return [], True
        except Exception as exc:  # noqa: BLE001  # 单条 PR 网络故障不拖垮整体调度循环
            log.warning(
                "GitHub 条件轮询单条 PR 异常",
                event_name="github_poller_target_error",
                repo=f"{owner}/{repo}",
                number=number,
                error=str(exc),
            )
            return [], False

        state.ci_pending = snapshot.ci_status == "pending"
        if not resp.not_modified:
            state.last_changed_at = now

        emitted: list[GitHubNormalizedEvent] = []
        for event in diff_events:
            if self.has_seen_state_key(event.state_key):
                continue
            self.record_seen_state_key(event.state_key)
            # 无论 polling 还是 reverse 5 分钟兜底对账，只要发现尚未见过的状态跃迁即按 state_key 幂等补发
            emitted.append(event)
            await self._on_event(event)
        return emitted, False

    async def poll_once(self) -> list[GitHubNormalizedEvent]:
        """执行一轮按需分级条件轮询，返回本轮实际派发的全部新事件。"""
        l1_targets = await self._github.watch_pr_service.list_active_l1_targets()
        l1_set = set(l1_targets)

        l2_raw = await self._github.snapshots.list_active_work_item_targets()
        l2_targets = [
            (t.host, t.owner, t.repo, t.number)
            for t in l2_raw
            if t.kind == "pr" and (t.host, t.owner, t.repo, t.number) not in l1_set
        ]

        if not l1_targets and not l2_targets:
            self._states.clear()
            return []

        active_keys = l1_set | set(l2_targets)
        for stale_key in [key for key in self._states if key not in active_keys]:
            self._states.pop(stale_key, None)

        whitelist_ids: Collection[str] = (
            await self._whitelist_provider() if self._whitelist_provider is not None else ()
        )
        now = self._clock()
        emitted: list[GitHubNormalizedEvent] = []
        ordered_plan: list[tuple[Literal["L1", "L2"], tuple[str, str, str, int]]] = [
            *[("L1", target) for target in l1_targets],
            *[("L2", target) for target in l2_targets],
        ]

        for tier, key in ordered_plan:
            target_events, rate_limited = await self._poll_single_target(
                tier=tier,
                key=key,
                now=now,
                whitelist_ids=whitelist_ids,
            )
            emitted.extend(target_events)
            if rate_limited:
                break

        return emitted

    async def _run_loop(self) -> None:
        while not self._stopping:
            try:
                await self.poll_once()
            except asyncio.CancelledError:
                raise
            except Exception as exc:  # noqa: BLE001  # 后台调度循环必须兜底保护
                log.warning("GitHub 轮询循环单轮异常", event_name="github_poller_loop_error", error=str(exc))

            sleep_s = (
                WEBHOOK_RECONCILE_INTERVAL_SEC
                if self._transport_mode == "reverse"
                else (L1_ACTIVE_CI_INTERVAL_SEC if self._states else L3_SLEEP_POLL_CHECK_SEC)
            )
            self._wake_event.clear()
            with contextlib.suppress(TimeoutError):
                await asyncio.wait_for(self._wake_event.wait(), timeout=sleep_s)


__all__ = [
    "L1_ACTIVE_CI_INTERVAL_SEC",
    "L1_IDLE_CI_INTERVAL_SEC",
    "L1_IDLE_DOWNGRADE_AFTER_SEC",
    "L2_WORK_ITEM_INTERVAL_SEC",
    "L3_SLEEP_POLL_CHECK_SEC",
    "WEBHOOK_RECONCILE_INTERVAL_SEC",
    "GitHubEventPoller",
]
