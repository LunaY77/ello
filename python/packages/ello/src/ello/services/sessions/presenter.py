# pyright: strict
"""Session 视图批量水合、游标编解码与外部 CLI 接力命令 `cli_resume_command` 构造器（零 N+1 查询）。"""

from __future__ import annotations

import base64
import json
import shlex
from collections.abc import Sequence
from typing import cast

from sqlalchemy import func, select

from ello.core.database import Database
from ello.core.uris import session_uri
from ello.models import BotRow, RunQueueItemRow, RunRow, SessionNodeRow, SessionRow, WorktreeRow
from ello.models.enums import (
    ComputerTarget,
    ContextBreakdown,
    RunStatus,
    SessionKind,
    SessionPermissionMode,
)
from ello.services.runs.errors import SessionOperationError
from ello_agent.session import SessionRecordV4

from .models import (
    ActiveRunSummary,
    RecordItemResponse,
    SessionContextStats,
    SessionEffectiveConfig,
    SessionOverrides,
    SessionResponse,
    SideChatSummary,
)

_CLI_RESUME_TEMPLATES: dict[str, tuple[str, ...]] = {
    "claude": ("claude", "--resume"),
    "codex": ("codex", "resume"),
    "agy": ("agy", "--conversation"),
}


def build_cli_resume_command(
    harness_id: str,
    harness_ref: str | None,
    *,
    harness_ref_stale: bool,
) -> str | None:
    """仅在 `harness_ref_valid == True` 时生成外部 CLI 终端接力只读命令。"""
    if not harness_ref or harness_ref_stale:
        return None
    template = _CLI_RESUME_TEMPLATES.get(harness_id)
    if template is None:
        return None
    return f"{' '.join(template)} {shlex.quote(harness_ref)}"


def encode_session_cursor(pinned: int, updated_at: str, session_id: str) -> str:
    """将 `(pinned, updated_at, id)` 键编码为 URL-safe Base64 游标。"""
    raw = f"{pinned}|{updated_at}|{session_id}".encode()
    return base64.urlsafe_b64encode(raw).decode("ascii")


def decode_session_cursor(cursor: str | None) -> tuple[int, str, str] | None:
    """严格解码会话列表游标，非法时抛出 400 `INVALID_CURSOR`。"""
    if not cursor:
        return None
    try:
        decoded = base64.b64decode(cursor, altchars=b"-_", validate=True).decode("utf-8")
    except ValueError as exc:
        raise SessionOperationError("INVALID_CURSOR", "Invalid pagination cursor.", http_status=400) from exc
    parts = decoded.split("|")
    if len(parts) != 3 or not parts[1] or not parts[2]:
        raise SessionOperationError("INVALID_CURSOR", "Invalid pagination cursor.", http_status=400)
    try:
        pinned = int(parts[0])
    except ValueError as exc:
        raise SessionOperationError("INVALID_CURSOR", "Invalid pagination cursor.", http_status=400) from exc
    if pinned not in (0, 1):
        raise SessionOperationError("INVALID_CURSOR", "Invalid pagination cursor.", http_status=400)
    return pinned, parts[1], parts[2]


def encode_seq_cursor(seq: int) -> str:
    """将单整数 `seq` 编码为 URL-safe Base64 游标。"""
    return base64.urlsafe_b64encode(str(seq).encode("ascii")).decode("ascii")


def decode_seq_cursor(cursor: str | None) -> int | None:
    """严格解码单整数 `seq` 游标。"""
    if not cursor:
        return None
    try:
        decoded = base64.b64decode(cursor, altchars=b"-_", validate=True).decode("ascii")
        value = int(decoded)
    except ValueError as exc:
        raise SessionOperationError("INVALID_CURSOR", "Invalid record pagination cursor.", http_status=400) from exc
    if value < 0:
        raise SessionOperationError("INVALID_CURSOR", "Invalid record pagination cursor.", http_status=400)
    return value


def _parse_breakdown(raw_json: str | None) -> ContextBreakdown | None:
    if not raw_json:
        return None
    try:
        return ContextBreakdown.model_validate(json.loads(raw_json))
    except ValueError:
        return None


def _resolve_permission_mode(row: SessionRow, bot: BotRow | None) -> SessionPermissionMode:
    if row.permission_mode_override is not None:
        return cast("SessionPermissionMode", row.permission_mode_override)
    if bot is not None and bot.default_permission_mode != "inherit":
        return cast("SessionPermissionMode", bot.default_permission_mode)
    return "accept_edits"


def _resolve_computer_target(row: SessionRow, bot: BotRow | None) -> ComputerTarget:
    if row.computer_target_override is not None:
        return cast("ComputerTarget", row.computer_target_override)
    if bot is not None:
        return cast("ComputerTarget", bot.computer_target)
    return "local"


async def hydrate_sessions(db: Database, rows: Sequence[SessionRow]) -> list[SessionResponse]:
    """批量加载关联 Bot、Worktree、活跃 Run、排队计数与 `btw` 旁路索引，构造完整 `SessionResponse` 列表。"""
    if not rows:
        return []
    session_ids = [row.id for row in rows]
    bot_ids = list({row.bot_id for row in rows})
    worktree_ids = list({row.worktree_id for row in rows if row.worktree_id is not None})

    async with db.read_session() as db_session:
        bots = {
            bot.id: bot
            for bot in (await db_session.execute(select(BotRow).where(BotRow.id.in_(bot_ids)))).scalars().all()
        }
        worktrees: dict[str, WorktreeRow] = {}
        if worktree_ids:
            worktrees = {
                wt.id: wt
                for wt in (await db_session.execute(select(WorktreeRow).where(WorktreeRow.id.in_(worktree_ids))))
                .scalars()
                .all()
            }
        active_runs = {
            run.session_id: run
            for run in (
                await db_session.execute(
                    select(RunRow).where(
                        RunRow.session_id.in_(session_ids),
                        RunRow.status.in_(("queued", "running", "waiting_for_user")),
                    )
                )
            )
            .scalars()
            .all()
        }
        queue_counts_raw = (
            await db_session.execute(
                select(RunQueueItemRow.session_id, func.count())
                .where(
                    RunQueueItemRow.session_id.in_(session_ids),
                    RunQueueItemRow.status.in_(("queued", "steering")),
                )
                .group_by(RunQueueItemRow.session_id)
            )
        ).all()
        queue_counts: dict[str, int] = {str(sid): int(cnt) for sid, cnt in queue_counts_raw}

        side_rows = (
            (
                await db_session.execute(
                    select(SessionRow)
                    .where(
                        SessionRow.forked_from_session_id.in_(session_ids),
                        SessionRow.session_kind == "btw",
                    )
                    .order_by(SessionRow.updated_at.desc(), SessionRow.id.desc())
                )
            )
            .scalars()
            .all()
        )

    sides_by_main: dict[str, list[SideChatSummary]] = {}
    for side in side_rows:
        parent_id = side.forked_from_session_id
        if parent_id is None:
            continue
        sides_by_main.setdefault(parent_id, []).append(
            SideChatSummary(
                id=side.id,
                title=side.title,
                forked_at_node_id=side.forked_at_node_id,
                updated_at=side.updated_at,
            )
        )

    return [
        _assemble_session_response(
            row,
            bot=bots.get(row.bot_id),
            worktree=worktrees.get(row.worktree_id) if row.worktree_id else None,
            active_run=active_runs.get(row.id),
            queued_count=queue_counts.get(row.id, 0),
            side_chats=tuple(sides_by_main.get(row.id, ())),
        )
        for row in rows
    ]


def _assemble_session_response(
    row: SessionRow,
    *,
    bot: BotRow | None,
    worktree: WorktreeRow | None,
    active_run: RunRow | None,
    queued_count: int,
    side_chats: tuple[SideChatSummary, ...],
) -> SessionResponse:
    harness_ref_stale = bool(row.harness_ref_stale)
    harness_ref_valid = bool(row.harness_ref and not harness_ref_stale)
    cli_resume_command = build_cli_resume_command(
        row.harness_id,
        row.harness_ref,
        harness_ref_stale=harness_ref_stale,
    )
    effective_fast = (
        bool(row.fast_override)
        if row.fast_override is not None
        else (bool(bot.default_fast) if bot is not None else False)
    )
    effective_config = SessionEffectiveConfig(
        model=row.model_override or (bot.default_model if bot is not None else None),
        fallback_model=bot.fallback_model if bot is not None else None,
        effort=row.effort_override or (bot.default_effort if bot is not None else "medium"),
        fast=effective_fast,
        permission_mode=_resolve_permission_mode(row, bot),
        computer_target=_resolve_computer_target(row, bot),
    )
    overrides = SessionOverrides(
        model=row.model_override,
        effort=row.effort_override,
        fast=bool(row.fast_override) if row.fast_override is not None else None,
        permission_mode=cast("SessionPermissionMode | None", row.permission_mode_override),
        computer_target=cast("ComputerTarget | None", row.computer_target_override),
    )
    context = SessionContextStats(
        tokens=row.context_tokens,
        prev_tokens=row.context_prev_tokens,
        window=row.context_window,
        breakdown=_parse_breakdown(row.context_breakdown_json),
    )
    active_summary = (
        ActiveRunSummary(
            id=active_run.id,
            status=cast("RunStatus", active_run.status),
            started_at=active_run.started_at,
        )
        if active_run is not None
        else None
    )
    return SessionResponse(
        id=row.id,
        session_kind=cast("SessionKind", row.session_kind),
        bot_id=row.bot_id,
        bot_handle=bot.handle if bot is not None else row.bot_id,
        project_id=row.project_id,
        worktree_id=row.worktree_id,
        branch=worktree.branch if worktree is not None else None,
        harness_id=row.harness_id,
        harness_ref_valid=harness_ref_valid,
        cli_resume_command=cli_resume_command,
        parent_session_id=row.parent_session_id,
        parent_call_id=row.parent_call_id,
        forked_from_session_id=row.forked_from_session_id,
        forked_at_node_id=row.forked_at_node_id,
        ephemeral=bool(row.ephemeral),
        title=row.title,
        pinned=bool(row.pinned),
        muted=bool(row.muted),
        archived_at=row.archived_at,
        latest_seq=row.latest_seq,
        last_read_seq=row.last_read_seq,
        unread_count=max(0, row.latest_seq - row.last_read_seq),
        active_run=active_summary,
        queued_count=queued_count,
        side_chats=side_chats,
        effective_config=effective_config,
        overrides=overrides,
        context=context,
        last_suggestion=row.last_suggestion,
        revision=row.revision,
        created_at=row.created_at,
        updated_at=row.updated_at,
    )


def build_record_items(
    session_id: str,
    page_rows: Sequence[SessionNodeRow],
    records: Sequence[SessionRecordV4],
    *,
    max_changed_seq: int | None,
) -> tuple[RecordItemResponse, ...]:
    """将 SQLite 节点偏移行与 pread 得到的 JSONL 记录组装为 `RecordItemResponse` 元组。"""
    return tuple(
        RecordItemResponse(
            node_id=row.node_id,
            parent_node_id=row.parent_node_id,
            seq=row.seq,
            kind=row.kind,
            role=row.role,
            uri=session_uri(session_id, row.node_id),
            reply_to_node_id=row.reply_to_node_id,
            run_id=row.run_id,
            input_id=row.input_id,
            source_kind=row.source_kind,
            source_connector_id=row.source_connector_id,
            git_checkpoint_ref=row.git_checkpoint_ref,
            has_file_changes=bool(row.has_file_changes),
            has_file_changes_after=bool(
                row.is_on_active_branch and max_changed_seq is not None and max_changed_seq >= row.seq
            ),
            has_images=bool(row.has_images),
            token_estimate=row.token_estimate,
            is_on_active_branch=bool(row.is_on_active_branch),
            created_at=row.created_at,
            data=record.data.model_dump(mode="json", exclude_none=True),
        )
        for row, record in zip(page_rows, records, strict=True)
    )


__all__ = [
    "build_cli_resume_command",
    "build_record_items",
    "decode_seq_cursor",
    "decode_session_cursor",
    "encode_seq_cursor",
    "encode_session_cursor",
    "hydrate_sessions",
]
