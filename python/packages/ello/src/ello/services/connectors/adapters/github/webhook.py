# pyright: strict
"""GitHub 直连 Webhook 验签（HMAC-SHA256）、`X-GitHub-Delivery` 幂等去重与标准化事件合成。"""

from __future__ import annotations

import asyncio
import hashlib
import hmac
import json
from collections import OrderedDict
from collections.abc import Awaitable, Callable, Collection, Mapping
from dataclasses import dataclass
from typing import Any, cast
from weakref import WeakValueDictionary

from ello.core.logging import log
from ello.models.enums import GitHubCiStatus, GitHubMergeableState, GitHubObjectState
from ello.services.github.errors import GitHubValidationError, GitHubWebhookSignatureError
from ello.services.github.guards import classify_github_actor_level, format_github_actor_id
from ello.services.github.models import GitHubNormalizedEvent
from ello.services.github.snapshot_repository import GitHubSnapshotRepository, SnapshotUpsertInput
from ello.services.sessions.idempotency import IdempotencyKeyRepository

from ...protocol import InboundMessage, utc_now_iso

MAX_DELIVERY_MEMORY_CACHE = 4096

type EventDispatchCallback = Callable[[GitHubNormalizedEvent], Awaitable[None]]


@dataclass(frozen=True, slots=True)
class WebhookProcessResult:
    """单次 GitHub Webhook 处理结论。"""

    accepted: bool
    duplicate: bool = False
    delivery_id: str = ""
    github_event: str = ""
    emitted_events: tuple[GitHubNormalizedEvent, ...] = ()
    inbound_message: InboundMessage | None = None


def compute_github_signature_256(secret: str, raw_body: bytes) -> str:
    """计算 GitHub `X-Hub-Signature-256` 标准签名值（`sha256=<hex>`）。"""
    digest = hmac.new(secret.encode("utf-8"), raw_body, hashlib.sha256).hexdigest()
    return f"sha256={digest}"


def verify_github_webhook_signature(
    *,
    secret: str | None,
    raw_body: bytes,
    signature_header: str | None,
) -> None:
    """使用恒定时间比对校验 `X-Hub-Signature-256`，缺失或篡改时抛出 HTTP 401 `GitHubWebhookSignatureError`。"""
    if not secret or not secret.strip():
        raise GitHubWebhookSignatureError("Webhook secret is not configured on this GitHub connector.")
    if not signature_header or not signature_header.strip().startswith("sha256="):
        raise GitHubWebhookSignatureError("Missing or malformed X-Hub-Signature-256 header.")
    expected = compute_github_signature_256(secret.strip(), raw_body)
    if not hmac.compare_digest(expected, signature_header.strip()):
        log.warning(
            "GitHub Webhook HMAC-SHA256 验签失败",
            event_name="github_webhook_signature_failed",
        )
        raise GitHubWebhookSignatureError("GitHub webhook signature verification failed.")


def _as_dict(value: object) -> dict[str, Any] | None:
    return cast(dict[str, Any], value) if isinstance(value, dict) else None


def _extract_repo_owner_name(payload: Mapping[str, Any]) -> tuple[str, str, str] | None:
    repo_obj = _as_dict(payload.get("repository"))
    if repo_obj is None:
        return None
    full_name = str(repo_obj.get("full_name") or "").strip()
    if "/" not in full_name:
        return None
    owner, repo = full_name.split("/", 1)
    html_url = str(repo_obj.get("html_url") or "")
    host = "github.com"
    if "://" in html_url:
        host = html_url.split("://", 1)[1].split("/", 1)[0].lower() or "github.com"
    return host, owner, repo


def _extract_sender(payload: Mapping[str, Any]) -> tuple[str | None, str | None]:
    sender = _as_dict(payload.get("sender"))
    if sender is None:
        return None, None
    actor_id = format_github_actor_id(sender.get("id"))
    raw_login = sender.get("login")
    actor_login = str(raw_login).strip() if isinstance(raw_login, str) and raw_login.strip() else None
    return actor_id, actor_login


@dataclass(frozen=True, slots=True)
class _WebhookContext:
    host: str
    owner: str
    repo: str
    delivery_id: str
    actor_id: str | None
    actor_login: str | None
    owner_github_id: str | None
    whitelist_peer_ids: Collection[str]
    occurred_at: str

    def make_event(
        self,
        *,
        event_type: str,
        number: int,
        title: str,
        body: str,
        url: str,
        base_branch: str | None = None,
        head_sha: str | None = None,
        state_suffix: str = "",
        extra: dict[str, Any] | None = None,
    ) -> GitHubNormalizedEvent:
        subject = f"{self.owner}/{self.repo}#{number}"
        raw_key = f"{self.host}|{subject}|{event_type}|{state_suffix or self.delivery_id}"
        state_key = hashlib.sha256(raw_key.encode()).hexdigest()[:20]
        actor_level = classify_github_actor_level(
            event_type=event_type,
            actor_id=self.actor_id,
            owner_github_id=self.owner_github_id,
            whitelist_peer_ids=self.whitelist_peer_ids,
        )
        return GitHubNormalizedEvent(
            event_type=event_type,
            host=self.host,
            owner=self.owner,
            repo=self.repo,
            number=number,
            subject=subject,
            delivery_id=self.delivery_id,
            state_key=state_key,
            actor_id=self.actor_id,
            actor_login=self.actor_login,
            actor_level=actor_level,
            title=title,
            body=body,
            url=url,
            base_branch=base_branch,
            head_sha=head_sha,
            occurred_at=self.occurred_at,
            source="webhook",
            extra=extra or {},
        )


def _normalize_pull_request_event(
    ctx: _WebhookContext,
    payload: Mapping[str, Any],
) -> tuple[list[GitHubNormalizedEvent], list[SnapshotUpsertInput]]:
    pr = _as_dict(payload.get("pull_request"))
    if pr is None:
        return [], []
    number = int(pr.get("number") or 0)
    if number < 1:
        return [], []
    action = str(payload.get("action") or "").strip().lower()
    merged = bool(pr.get("merged") or pr.get("merged_at"))
    raw_state = str(pr.get("state") or "open").strip().lower()
    state: GitHubObjectState = (
        "merged" if merged else ("closed" if raw_state == "closed" else ("draft" if pr.get("draft") else "open"))
    )
    mergeable_flag = pr.get("mergeable")
    mergeable_state = str(pr.get("mergeable_state") or "").lower()
    mergeable: GitHubMergeableState | None = (
        "conflicted"
        if (mergeable_flag is False or mergeable_state == "dirty")
        else ("mergeable" if mergeable_flag is True else None)
    )
    head_obj = _as_dict(pr.get("head"))
    head_sha = str(head_obj.get("sha") or "") if head_obj is not None else ""
    base_obj = _as_dict(pr.get("base"))
    base_branch = str(base_obj.get("ref") or "") if base_obj is not None else None
    title = str(pr.get("title") or "")
    body = str(pr.get("body") or "")
    url = str(pr.get("html_url") or f"https://{ctx.host}/{ctx.owner}/{ctx.repo}/pull/{number}")

    # 仅新 commit 推送（synchronize）或新建 PR 时重置 CI 为 pending；edited/labeled 等局部更新严格保留既有 CI 与审阅计数
    reset_ci = action in {"opened", "synchronize", "reopened"}
    snapshot = SnapshotUpsertInput(
        host=ctx.host,
        owner=ctx.owner,
        repo=ctx.repo,
        kind="pr",
        number=number,
        title=title,
        url=url,
        state=state,
        mergeable=mergeable,
        ci_status="pending" if reset_ci else None,
        ci_summary="" if reset_ci else None,
        unresolved_threads=None,
        head_sha=head_sha or None,
        base_branch=base_branch,
    )
    events: list[GitHubNormalizedEvent] = []
    if action == "closed":
        ev_type = "github.pr_merged" if merged else "github.pr_closed"
        suffix = f"{'merged' if merged else 'closed'}:{head_sha or 'no-sha'}"
        events.append(
            ctx.make_event(
                event_type=ev_type,
                number=number,
                title=title,
                body=body,
                url=url,
                base_branch=base_branch,
                head_sha=head_sha or None,
                state_suffix=suffix,
            )
        )
    if mergeable == "conflicted":
        events.append(
            ctx.make_event(
                event_type="github.pr_conflicted",
                number=number,
                title=title,
                body=body,
                url=url,
                base_branch=base_branch,
                head_sha=head_sha or None,
                state_suffix=f"conflicted:{head_sha or 'no-sha'}",
            )
        )
    return events, [snapshot]


def _normalize_check_event(
    ctx: _WebhookContext,
    event_key: str,
    payload: Mapping[str, Any],
) -> tuple[list[GitHubNormalizedEvent], list[SnapshotUpsertInput]]:
    obj = _as_dict(payload.get(event_key))
    if obj is None or str(obj.get("status") or "").lower() != "completed":
        return [], []
    conclusion = str(obj.get("conclusion") or "").lower()
    prs = obj.get("pull_requests")
    if not isinstance(prs, list):
        return [], []
    head_sha = str(obj.get("head_sha") or "")
    ci_status: GitHubCiStatus = "passed" if conclusion in {"success", "neutral", "skipped"} else "failed"
    ci_summary = f"{event_key}: {conclusion or 'completed'}"
    events: list[GitHubNormalizedEvent] = []
    snapshots: list[SnapshotUpsertInput] = []
    for pr_ref_obj in cast(list[object], prs):
        pr_ref = _as_dict(pr_ref_obj)
        if pr_ref is None:
            continue
        number = int(pr_ref.get("number") or 0)
        if number < 1:
            continue
        url = f"https://{ctx.host}/{ctx.owner}/{ctx.repo}/pull/{number}"
        # 局部刷新仅更新 CI 与 head_sha，保留既有 state(含 draft)/mergeable/unresolved_threads
        snapshots.append(
            SnapshotUpsertInput(
                host=ctx.host,
                owner=ctx.owner,
                repo=ctx.repo,
                kind="pr",
                number=number,
                url=url,
                state=None,
                mergeable=None,
                ci_status=ci_status,
                ci_summary=ci_summary,
                unresolved_threads=None,
                head_sha=head_sha or None,
            )
        )
        primary = "github.ci_passed" if ci_status == "passed" else "github.ci_failed"
        ci_key_tag = "ci_passed" if ci_status == "passed" else "ci_failed"
        events.append(
            ctx.make_event(
                event_type=primary,
                number=number,
                title=f"PR #{number}",
                body=ci_summary,
                url=url,
                head_sha=head_sha or None,
                state_suffix=f"{ci_key_tag}:{head_sha or 'no-sha'}",
            )
        )
        events.append(
            ctx.make_event(
                event_type="github.ci_finished",
                number=number,
                title=f"PR #{number}",
                body=ci_summary,
                url=url,
                head_sha=head_sha or None,
                state_suffix=f"ci_finished:{ci_status}:{head_sha or 'no-sha'}",
            )
        )
    return events, snapshots


def _normalize_comment_or_review_event(
    ctx: _WebhookContext,
    event_key: str,
    payload: Mapping[str, Any],
) -> list[GitHubNormalizedEvent]:
    if event_key == "pull_request_review":
        review = _as_dict(payload.get("review"))
        pr = _as_dict(payload.get("pull_request"))
        if review is None or pr is None:
            return []
        number = int(pr.get("number") or 0)
        if number < 1:
            return []
        return [
            ctx.make_event(
                event_type="github.pr_review_submitted",
                number=number,
                title=str(pr.get("title") or ""),
                body=str(review.get("body") or ""),
                url=str(review.get("html_url") or pr.get("html_url") or ""),
                extra={"review_state": str(review.get("state") or "").upper()},
            )
        ]

    if event_key == "pull_request_review_comment":
        comment = _as_dict(payload.get("comment"))
        pr = _as_dict(payload.get("pull_request"))
        if comment is None or pr is None:
            return []
        number = int(pr.get("number") or 0)
        if number < 1:
            return []
        return [
            ctx.make_event(
                event_type="github.pr_review_comment",
                number=number,
                title=str(pr.get("title") or ""),
                body=str(comment.get("body") or ""),
                url=str(comment.get("html_url") or pr.get("html_url") or ""),
                extra={"path": str(comment.get("path") or "")},
            )
        ]

    if event_key == "issue_comment":
        action = str(payload.get("action") or "").lower()
        comment = _as_dict(payload.get("comment"))
        issue = _as_dict(payload.get("issue"))
        if action not in {"created", "edited"} or comment is None or issue is None:
            return []
        number = int(issue.get("number") or 0)
        if number < 1:
            return []
        return [
            ctx.make_event(
                event_type="github.issue_comment",
                number=number,
                title=str(issue.get("title") or ""),
                body=str(comment.get("body") or ""),
                url=str(comment.get("html_url") or issue.get("html_url") or ""),
                extra={"is_pr": "pull_request" in issue},
            )
        ]

    return []


def normalize_github_webhook_payload(
    *,
    github_event: str,
    delivery_id: str,
    payload: Mapping[str, Any],
    owner_github_id: str | None = None,
    whitelist_peer_ids: Collection[str] = (),
) -> tuple[list[GitHubNormalizedEvent], list[SnapshotUpsertInput]]:
    """将 GitHub Webhook 原生载荷标准化为与 ETag 轮询器完全同构的事件与快照更新输入列表。"""
    event_key = github_event.strip().lower()
    if event_key == "ping":
        return [], []
    repo_meta = _extract_repo_owner_name(payload)
    if repo_meta is None:
        return [], []
    actor_id, actor_login = _extract_sender(payload)
    ctx = _WebhookContext(
        host=repo_meta[0],
        owner=repo_meta[1],
        repo=repo_meta[2],
        delivery_id=delivery_id,
        actor_id=actor_id,
        actor_login=actor_login,
        owner_github_id=owner_github_id,
        whitelist_peer_ids=whitelist_peer_ids,
        occurred_at=utc_now_iso(),
    )
    if event_key == "pull_request":
        return _normalize_pull_request_event(ctx, payload)
    if event_key in {"check_suite", "check_run"}:
        return _normalize_check_event(ctx, event_key, payload)
    return _normalize_comment_or_review_event(ctx, event_key, payload), []


class GitHubWebhookHandler:
    """直连 GitHub Webhook 入口：HMAC-SHA256 验签、`X-GitHub-Delivery` 持久化幂等与多路径分发。"""

    def __init__(
        self,
        *,
        snapshots: GitHubSnapshotRepository | None = None,
        idempotency_repo: IdempotencyKeyRepository | None = None,
        on_event: EventDispatchCallback | None = None,
        on_inbound: Callable[[InboundMessage], Awaitable[object]] | None = None,
        record_seen_state_key: Callable[[str], None] | None = None,
    ) -> None:
        self._snapshots = snapshots
        self._idem_repo = idempotency_repo
        self._on_event = on_event
        self._on_inbound = on_inbound
        self._record_seen_state_key = record_seen_state_key
        self._seen_deliveries: OrderedDict[str, None] = OrderedDict()
        self._delivery_locks: WeakValueDictionary[str, asyncio.Lock] = WeakValueDictionary()

    def _lock_for(self, delivery_key: str) -> asyncio.Lock:
        lock = self._delivery_locks.get(delivery_key)
        if lock is None:
            lock = asyncio.Lock()
            self._delivery_locks[delivery_key] = lock
        return lock

    def _mark_memory_delivery(self, delivery_key: str) -> bool:
        """返回 `True` 表示首次见到，返回 `False` 表示重复投递。"""
        if delivery_key in self._seen_deliveries:
            self._seen_deliveries.move_to_end(delivery_key)
            return False
        self._seen_deliveries[delivery_key] = None
        while len(self._seen_deliveries) > MAX_DELIVERY_MEMORY_CACHE:
            self._seen_deliveries.popitem(last=False)
        return True

    async def _maybe_forward_inbound_mention(
        self,
        *,
        connector_id: str,
        delivery_id: str,
        events: list[GitHubNormalizedEvent],
    ) -> InboundMessage | None:
        if self._on_inbound is None:
            return None
        for event in events:
            if (
                event.event_type in {"github.issue_comment", "github.pr_review_comment"}
                and event.body.lstrip().startswith("@")
                and event.actor_id is not None
            ):
                msg = InboundMessage(
                    connector_id=connector_id,
                    peer_id=event.actor_id,
                    peer_kind="dm",
                    message_id=f"{delivery_id}:{event.event_type}",
                    text=event.body,
                    metadata={
                        "source": "github",
                        "subject": event.subject,
                        "url": event.url,
                        "actor_level": event.actor_level,
                    },
                )
                await self._on_inbound(msg)
                return msg
        return None

    @staticmethod
    def _parse_json_object(raw_body: bytes, *, github_event: str) -> dict[str, Any]:
        """严格校验 UTF-8 与 JSON 对象格式，非法载荷抛 HTTP 400 且绝不污染幂等表。"""
        try:
            parsed: object = json.loads(raw_body.decode("utf-8"))
        except (UnicodeDecodeError, ValueError) as exc:
            raise GitHubValidationError(
                f"Invalid GitHub webhook JSON payload: {exc}",
                details={"github_event": github_event},
            ) from exc
        if not isinstance(parsed, dict):
            raise GitHubValidationError(
                "GitHub webhook JSON payload must be a JSON object.",
                details={"github_event": github_event},
            )
        return cast(dict[str, Any], parsed)

    async def _claim_delivery(
        self,
        *,
        connector_id: str,
        clean_delivery: str,
        github_event: str,
        req_hash: str,
    ) -> bool:
        """原子占位写入 `X-GitHub-Delivery` 幂等键；首次占位成功返回 `True`，重复返回 `False`。"""
        dedupe_key = f"gh_webhook:{connector_id}:{clean_delivery}"
        route_key = f"/v1/connectors/{connector_id}/webhooks/github"
        async with self._lock_for(dedupe_key):
            if dedupe_key in self._seen_deliveries:
                self._seen_deliveries.move_to_end(dedupe_key)
                return False
            if self._idem_repo is not None:
                reserved = await self._idem_repo.try_reserve(
                    idem_key=dedupe_key,
                    method="POST",
                    route=route_key,
                    request_hash=req_hash,
                    status_code=200,
                    response={"delivery_id": clean_delivery, "github_event": github_event},
                )
                if not reserved:
                    self._mark_memory_delivery(dedupe_key)
                    return False
            self._mark_memory_delivery(dedupe_key)
            return True

    async def handle_webhook(
        self,
        *,
        connector_id: str,
        raw_body: bytes,
        github_event: str,
        delivery_id: str,
        signature_256: str | None,
        webhook_secret: str | None,
        owner_github_id: str | None = None,
        whitelist_peer_ids: Collection[str] = (),
        enable_channel_mentions: bool = False,
    ) -> WebhookProcessResult:
        """校验签名与幂等性，更新快照、派发标准事件并按需将 `@bot` 评论转入 `ChannelRouter`。"""
        verify_github_webhook_signature(
            secret=webhook_secret,
            raw_body=raw_body,
            signature_header=signature_256,
        )
        payload_dict = self._parse_json_object(raw_body, github_event=github_event)

        clean_delivery = delivery_id.strip() or hashlib.sha256(raw_body).hexdigest()[:32]
        req_hash = hashlib.sha256(raw_body).hexdigest()
        if not await self._claim_delivery(
            connector_id=connector_id,
            clean_delivery=clean_delivery,
            github_event=github_event,
            req_hash=req_hash,
        ):
            return WebhookProcessResult(
                accepted=True, duplicate=True, delivery_id=clean_delivery, github_event=github_event
            )

        events, snapshot_inputs = normalize_github_webhook_payload(
            github_event=github_event,
            delivery_id=clean_delivery,
            payload=payload_dict,
            owner_github_id=owner_github_id,
            whitelist_peer_ids=whitelist_peer_ids,
        )
        if self._snapshots is not None:
            for snapshot_in in snapshot_inputs:
                await self._snapshots.upsert_snapshot(snapshot_in)

        for event in events:
            if self._record_seen_state_key is not None:
                self._record_seen_state_key(event.state_key)
            if self._on_event is not None:
                await self._on_event(event)

        inbound_msg = (
            await self._maybe_forward_inbound_mention(
                connector_id=connector_id, delivery_id=clean_delivery, events=events
            )
            if enable_channel_mentions
            else None
        )

        log.info(
            "已处理 GitHub Webhook 事件",
            event_name="github_webhook_processed",
            connector_id=connector_id,
            github_event=github_event,
            delivery_id=clean_delivery,
            emitted=len(events),
        )
        return WebhookProcessResult(
            accepted=True,
            duplicate=False,
            delivery_id=clean_delivery,
            github_event=github_event,
            emitted_events=tuple(events),
            inbound_message=inbound_msg,
        )


__all__ = [
    "MAX_DELIVERY_MEMORY_CACHE",
    "EventDispatchCallback",
    "GitHubWebhookHandler",
    "WebhookProcessResult",
    "compute_github_signature_256",
    "normalize_github_webhook_payload",
    "verify_github_webhook_signature",
]
