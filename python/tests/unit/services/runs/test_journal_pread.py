# pyright: strict
"""`SessionJournal._pread_rows_sync` 跨平台偏移读取单元测试（POSIX `os.pread` 与 Windows 独立只读句柄分支）。"""

from __future__ import annotations

import asyncio
import sys
from datetime import UTC, datetime
from pathlib import Path

import pytest

from ello.models import SessionNodeRow
from ello.services.runs import journal as journal_mod
from ello_agent.errors import SessionInvalidError
from ello_agent.messages import Message
from ello_agent.session import DagJsonlSessionStore, SessionHeaderV4


async def _seed_v4_file(tmp_path: Path) -> tuple[Path, list[SessionNodeRow]]:
    """构造含 3 条消息节点的真实 `.v4.jsonl` 文件及对应的 `SessionNodeRow` 偏移列表。"""
    store = DagJsonlSessionStore(tmp_path / "sessions")
    sid = "sess_01JTESTJOURNALPREAD000001"
    header = SessionHeaderV4(
        id=sid,
        created_at=datetime.now(UTC),
        cwd=str(tmp_path),
        agent="dev",
        model="test-model",
    )
    writer = await store.create(header)
    try:
        entries = [writer.append_item(Message.user(f"hello-{idx}")) for idx in range(3)]
        await writer.sync()
    finally:
        await writer.close()

    rows = [
        SessionNodeRow(
            session_id=sid,
            node_id=entry.node_id,
            parent_node_id=entry.parent_node_id,
            seq=entry.seq,
            kind=entry.kind,
            role=entry.role,
            byte_offset=entry.byte_offset,
            byte_length=entry.byte_length,
            has_file_changes=False,
            has_images=False,
            token_estimate=entry.token_estimate,
            is_on_active_branch=True,
            created_at=datetime.now(UTC).isoformat(),
        )
        for entry in entries
    ]
    return store.path(sid), rows


@pytest.mark.asyncio
async def test_pread_rows_sync_reads_exact_offsets_and_handles_empty_or_short_read(tmp_path: Path) -> None:
    """校验空列表快速返回、乱序偏移精确读取、并发读取零指针竞态以及截断短读抛 `SessionInvalidError`。"""
    path, rows = await _seed_v4_file(tmp_path)

    # 1. 空行列表零 I/O 返回
    assert journal_mod._pread_rows_sync(path, ()) == []  # pyright: ignore[reportPrivateUsage]

    # 2. 乱序偏移批量读取精确还原每条记录
    reversed_rows = [rows[2], rows[0], rows[1]]
    records = journal_mod._pread_rows_sync(path, reversed_rows)  # pyright: ignore[reportPrivateUsage]
    assert [rec.node_id for rec in records] == [row.node_id for row in reversed_rows]

    # 3. 并发线程同时读取同一文件（校验 Windows 独立只读句柄与 POSIX pread 均无共享偏移竞态）
    batches = await asyncio.gather(
        *(
            asyncio.to_thread(journal_mod._pread_rows_sync, path, reversed_rows)  # pyright: ignore[reportPrivateUsage]
            for _ in range(8)
        )
    )
    for batch in batches:
        assert [rec.node_id for rec in batch] == [row.node_id for row in reversed_rows]

    # 4. 越界短读必须抛出 SessionInvalidError
    truncated_row = SessionNodeRow(
        session_id=rows[0].session_id,
        node_id=rows[0].node_id,
        parent_node_id=rows[0].parent_node_id,
        seq=rows[0].seq,
        kind=rows[0].kind,
        role=rows[0].role,
        byte_offset=rows[-1].byte_offset,
        byte_length=rows[-1].byte_length + 64,
        has_file_changes=False,
        has_images=False,
        token_estimate=rows[0].token_estimate,
        is_on_active_branch=True,
        created_at=rows[0].created_at,
    )
    with pytest.raises(SessionInvalidError, match="Short pread"):
        journal_mod._pread_rows_sync(path, (truncated_row,))  # pyright: ignore[reportPrivateUsage]

    # 5. 负偏移或负长度前置拒绝，防止 Windows read(-1) 误读整文件
    for bad_offset, bad_length in ((-1, 10), (0, -1)):
        bad_row = SessionNodeRow(
            session_id=rows[0].session_id,
            node_id=rows[0].node_id,
            parent_node_id=rows[0].parent_node_id,
            seq=rows[0].seq,
            kind=rows[0].kind,
            role=rows[0].role,
            byte_offset=bad_offset,
            byte_length=bad_length,
            has_file_changes=False,
            has_images=False,
            token_estimate=rows[0].token_estimate,
            is_on_active_branch=True,
            created_at=rows[0].created_at,
        )
        with pytest.raises(SessionInvalidError, match="negative pread bounds"):
            journal_mod._pread_rows_sync(path, (bad_row,))  # pyright: ignore[reportPrivateUsage]


@pytest.mark.asyncio
async def test_pread_rows_sync_win32_branch_works_on_any_platform(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """在 POSIX 与 Windows 双平台均可显式覆盖 Windows 独立只读句柄 seek+read 分支。"""
    path, rows = await _seed_v4_file(tmp_path)
    monkeypatch.setattr(sys, "platform", "win32")

    records = journal_mod._pread_rows_sync(path, rows)  # pyright: ignore[reportPrivateUsage]
    assert [rec.node_id for rec in records] == [row.node_id for row in rows]
