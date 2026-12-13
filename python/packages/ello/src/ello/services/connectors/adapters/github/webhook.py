# pyright: strict
"""GitHub 直连 Webhook 验签（HMAC-SHA256）、`X-GitHub-Delivery` 幂等去重与标准化事件合成。"""

from __future__ import annotations

import hashlib
import hmac
import json
from collections import OrderedDict
from collections.abc import Awaitable, Callable, Collection, Mapping
from dataclasses import dataclass
from typing import Any, cast

from ello.core.logging import log
from ello.models.enums import GitHubCiStatus, GitHubMergeableState, GitHubObjectState
from ello.services.github.errors import GitHubWebhookSignatureError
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
) -> tuple[list[GitHubNormalizedEvent], SnapshotUpsertInput | None]:
    pr = _as_dict(payload.get("pull_request"))
    if pr is None:
        return [], None
    number = int(pr.get("number") or 0)
    if number < 1:
        return [], None
    action = str(payload.get("action") or "").strip().lower()
    merged = bool(pr.get("merged") or pr.get("merged_at"))
    raw_state = str(pr.get("state") or "open").strip().lower()
    state: GitHubObjectState = (
        "merged" if merged else ("closed" if raw_state == "closed" else ("draft" if pr.get("draft") else "open"))
    )
    mergeable_flag = pr.get("mergeable")
    mergeable_state = str(pr.get("mergeable_state") or "").lower()
    mergeable: GitHubMergeableState = (
        "conflicted"
        if (mergeable_flag is False or mergeable_state == "dirty")
        else ("mergeable" if mergeable_flag is True else "unknown")
    )
    head_obj = _as_dict(pr.get("head"))
    head_sha = str(head_obj.get("sha") or "") if head_obj is not None else ""
    base_obj = _as_dict(pr.get("base"))
    base_branch = str(base_obj.get("ref") or "") if base_obj is not None else None
    title = str(pr.get("title") or "")
    body = str(pr.get("body") or "")
    url = str(pr.get("html_url") or f"https://{ctx.host}/{ctx.owner}/{ctx.repo}/pull/{number}")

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
        ci_status="pending",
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
    return events, snapshot


def _normalize_check_event(
    ctx: _WebhookContext,
    event_key: str,
    payload: Mapping[str, Any],
) -> tuple[list[GitHubNormalizedEvent], SnapshotUpsertInput | None]:
    obj = _as_dict(payload.get(event_key))
    if obj is None or str(obj.get("status") or "").lower() != "completed":
        return [], None
    conclusion = str(obj.get("conclusion") or "").lower()
    prs = obj.get("pull_requests")
    if not isinstance(prs, list):
        return [], None
    head_sha = str(obj.get("head_sha") or "")
    ci_status: GitHubCiStatus = "passed" if conclusion in {"success", "neutral", "skipped"} else "failed"
    ci_summary = f"{event_key}: {conclusion or 'completed'}"
    events: list[GitHubNormalizedEvent] = []
    snapshot: SnapshotUpsertInput | None = None
    for pr_ref_obj in cast(list[object], prs):
        pr_ref = _as_dict(pr_ref_obj)
        if pr_ref is None:
            continue
        number = int(pr_ref.get("number") or 0)
        if number < 1:
            continue
        url = f"https://{ctx.host}/{ctx.owner}/{ctx.repo}/pull/{number}"
        snapshot = SnapshotUpsertInput(
            host=ctx.host,
            owner=ctx.owner,
            repo=ctx.repo,
            kind="pr",
            number=number,
            url=url,
            state="open",
            ci_status=ci_status,
            ci_summary=ci_summary,
            head_sha=head_sha or None,
        )
        primary = "github.ci_passed" if ci_status == "passed" else "github.ci_failed"
        events.append(
            ctx.make_event(
                event_type=primary,
                number=number,
                title=f"PR #{number}",
                body=ci_summary,
                url=url,
                head_sha=head_sha or None,
                state_suffix=f"{primary}:{head_sha or 'no-sha'}",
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
    return events, snapshot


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
) -> tuple[list[GitHubNormalizedEvent], SnapshotUpsertInput | None]:
    """将 GitHub Webhook 原生载荷标准化为与 ETag 轮询器完全同构的事件与快照更新输入。"""
    event_key = github_event.strip().lower()
    if event_key == "ping":
        return [], None
    repo_meta = _extract_repo_owner_name(payload)
    if repo_meta is None:
        return [], None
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
    return _normalize_comment_or_review_event(ctx, event_key, payload), None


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

        clean_delivery = delivery_id.strip() or hashlib.sha256(raw_body).hexdigest()[:32]
        dedupe_key = f"gh_webhook:{connector_id}:{clean_delivery}"
        route_key = f"/v1/connectors/{connector_id}/webhooks/github"
        req_hash = hashlib.sha256(raw_body).hexdigest()

        if not self._mark_memory_delivery(dedupe_key):
            return WebhookProcessResult(
                accepted=True, duplicate=True, delivery_id=clean_delivery, github_event=github_event
            )

        if self._idem_repo is not None:
            existing = await self._idem_repo.lookup(
                idem_key=dedupe_key, method="POST", route=route_key, request_hash=req_hash
            )
            if existing is not None:
                return WebhookProcessResult(
                    accepted=True, duplicate=True, delivery_id=clean_delivery, github_event=github_event
                )

        try:
            parsed: object = json.loads(raw_body.decode("utf-8"))
        except ValueError:
            parsed = {}
        payload_dict = cast(dict[str, Any], parsed) if isinstance(parsed, dict) else {}

        events, snapshot_in = normalize_github_webhook_payload(
            github_event=github_event,
            delivery_id=clean_delivery,
            payload=payload_dict,
            owner_github_id=owner_github_id,
            whitelist_peer_ids=whitelist_peer_ids,
        )
        if self._snapshots is not None and snapshot_in is not None:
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

        if self._idem_repo is not None:
            await self._idem_repo.insert(
                idem_key=dedupe_key,
                method="POST",
                route=route_key,
                request_hash=req_hash,
                status_code=200,
                response={"delivery_id": clean_delivery, "events": len(events)},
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
