"""Append-Only DAG JSONL v4 存储测试：字节偏移 O(k) pread、非破坏性 Rewind/Restore/Fork、node_id 水位与崩溃恢复。"""

import os
from datetime import UTC, datetime
from pathlib import Path

import pytest
from pydantic import ValidationError

from ello_agent.context import Checkpoint, ContextManager
from ello_agent.errors import InvalidParameterError, SessionInvalidError, SessionLockedError
from ello_agent.images import image_part
from ello_agent.messages import Message, SourceCitation, text_part
from ello_agent.session import (
    FORMAT_VERSION_V4,
    CheckpointV4,
    DagJsonlSessionStore,
    ItemDataV4,
    ItemRecordV4,
    PruneDataV4,
    SessionHeaderV4,
    SessionModelSettingsV4,
    SessionUpdatedDataV4,
    SystemNoticeData,
    new_v4_session_id,
)
from tests.support import output, png

AT = datetime(2026, 12, 1, 10, 0, 0, tzinfo=UTC)


def _header(session_id: str | None = None) -> SessionHeaderV4:
    return SessionHeaderV4(
        id=session_id or new_v4_session_id(AT),
        created_at=AT,
        cwd="/workspace/demo",
        agent="coder",
        model="primary",
    )


async def test_dag_v4_append_metadata_and_source_citations(tmp_path: Path) -> None:
    store = DagJsonlSessionStore(tmp_path / "sessions")
    header = _header()
    writer = await store.create(header)
    try:
        u1 = writer.append_item(
            Message.user("Fix bug in parser"),
            git_checkpoint_ref="refs/ello/cp/1",
            source_kind="app",
            input_id="inp_1",
            run_id="run_1",
        )
        citation = SourceCitation(
            uri="ello://projects/p1/files/parser.py#L10-L20",
            title="parser.py",
            quote="def parse():",
            score=0.92,
        )
        a1 = writer.append_item(
            output("Patched parser.py"),
            reply_to_node_id=u1.node_id,
            has_file_changes=True,
            source_citations=(citation,),
            run_id="run_1",
        )
        u2 = writer.append_item(Message.user("Thanks"), reply_to_node_id=a1.node_id)
        await writer.sync()
    finally:
        await writer.close()

    # 用户消息禁止携带 source_citations
    with pytest.raises(ValidationError, match="assistant records"):
        ItemDataV4.from_message(Message.user("nope"), source_citations=(citation,))

    # 验证 v4 协议字段与反向聚合 has_file_changes_after
    branch = await store.active_branch(header.id)
    assert [e.node_id for e in branch] == [u1.node_id, a1.node_id, u2.node_id]
    assert branch[0].parent_node_id is None
    assert branch[1].parent_node_id == u1.node_id and branch[1].reply_to_node_id == u1.node_id
    assert branch[0].git_checkpoint_ref == "refs/ello/cp/1"
    assert await store.has_file_changes_after(header.id, u1.node_id) is True
    assert await store.has_file_changes_after(header.id, a1.node_id) is True
    assert await store.has_file_changes_after(header.id, u2.node_id) is False

    rec_a1 = await store.read_node(header.id, a1.node_id)
    assert rec_a1.v == FORMAT_VERSION_V4
    assert isinstance(rec_a1, ItemRecordV4)
    assert rec_a1.data.source_citations == (citation,)


async def test_dag_v4_tail_read_uses_o_k_pread_without_full_scan(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    store = DagJsonlSessionStore(tmp_path / "sessions")
    header = _header()
    writer = await store.create(header)
    try:
        for idx in range(60):
            writer.append_item(Message.user(f"msg-{idx} " + ("x" * 120)))
        await writer.sync()
    finally:
        await writer.close()

    # 预热索引后，验证 read_tail(limit=5) 只发 5 次 os.pread 且不整文件读取
    await store.get_index(header.id)
    pread_calls: list[tuple[int, int]] = []
    real_pread = os.pread

    def tracked_pread(fd: int, length: int, offset: int) -> bytes:
        pread_calls.append((offset, length))
        return real_pread(fd, length, offset)

    def forbid_read_bytes(self: Path) -> bytes:
        raise AssertionError("read_tail must not read entire JSONL file")

    monkeypatch.setattr(os, "pread", tracked_pread)
    monkeypatch.setattr(Path, "read_bytes", forbid_read_bytes)

    tail = await store.read_tail(header.id, limit=5)
    assert len(tail) == 5
    assert len(pread_calls) == 5
    assert [r.seq for r in tail] == [56, 57, 58, 59, 60]

    # 支持 before_seq 游标向后翻页
    pread_calls.clear()
    older = await store.read_tail(header.id, limit=3, before_seq=56)
    assert [r.seq for r in older] == [53, 54, 55]
    assert len(pread_calls) == 3


async def test_non_destructive_rewind_branch_and_restore_across_restart(tmp_path: Path) -> None:
    store = DagJsonlSessionStore(tmp_path / "sessions")
    header = _header()
    img = image_part(png(), "image/png")
    writer = await store.create(header)
    try:
        u1 = writer.append_item(Message.user("turn 1"), git_checkpoint_ref="cp_1")
        a1 = writer.append_item(output("reply 1"))
        u2 = writer.append_item(Message.user([text_part("turn 2 edit"), img]), git_checkpoint_ref="cp_2")
        a2 = writer.append_item(output("reply 2"), has_file_changes=True)
        await writer.sync()
    finally:
        await writer.close()

    file_path = store.path(header.id)
    size_before_rewind = file_path.stat().st_size

    rw = await store.rewind(header.id, u2.node_id, revert_files=False)
    assert rw.new_head_node_id == a1.node_id
    assert rw.prev_head_node_id == a2.node_id
    assert rw.discarded_count == 2
    assert rw.discarded_node_ids == (u2.node_id, a2.node_id)
    assert rw.prefill_text == "turn 2 edit"
    assert len(rw.prefill_attachments) == 1 and rw.prefill_attachments[0]["type"] == "input_image"
    assert rw.disk_changes_kept is True
    assert rw.git_checkpoint_ref == "cp_2"
    # 严格追加，绝不删减历史字节
    assert file_path.stat().st_size > size_before_rewind

    # 回退后在旧节点上分叉写入新分支
    writer2, _ = await store.open(header.id)
    try:
        u2_alt = writer2.append_item(Message.user("turn 2 alternative"))
        a2_alt = writer2.append_item(output("reply 2 alternative"))
        await writer2.sync()
    finally:
        await writer2.close()

    assert [e.node_id for e in await store.active_branch(header.id)] == [
        u1.node_id,
        a1.node_id,
        u2_alt.node_id,
        a2_alt.node_id,
    ]
    assert u2_alt.parent_node_id == a1.node_id

    # 模拟守护进程重启：用全新 Store 实例执行服务端原子 Restore，无需回传历史记录
    restarted = DagJsonlSessionStore(tmp_path / "sessions")
    restored = await restarted.restore(header.id, rw.rewind_id)
    assert restored.restored_head_node_id == a2.node_id
    assert [e.node_id for e in await restarted.active_branch(header.id)] == [
        u1.node_id,
        a1.node_id,
        u2.node_id,
        a2.node_id,
    ]

    # 重复 Restore 必须拒绝；回退至首条消息将活跃头置为 None
    with pytest.raises(InvalidParameterError, match="already been restored"):
        await restarted.restore(header.id, rw.rewind_id)
    rw_all = await restarted.rewind(header.id, u1.node_id)
    assert rw_all.new_head_node_id is None
    assert await restarted.active_branch(header.id) == []


async def test_node_id_anchored_compaction_prune_and_fork_consistency(tmp_path: Path) -> None:
    store = DagJsonlSessionStore(tmp_path / "sessions")
    header = _header()
    writer = await store.create(header)
    try:
        ctx = ContextManager(log=writer)
        ctx.append(Message.user("m0"))
        ctx.append(output("m1"))
        ctx.append(Message.user("m2"))
        ctx.append(output("m3"))
        item_ids = writer.index.active_item_node_ids()
        ctx.checkpoint(
            Checkpoint(
                summary="compacted 0..1", first_kept=2, read_files=("a.py",), modified_files=(), tokens_before=500
            )
        )
        ctx.append(Message.user("m4"))
        ctx.append(output("m5"))
        ctx.prune(4)  # 锚定到 m4 节点
        writer.append_session_updated(
            SessionUpdatedDataV4(model="aux", model_settings=SessionModelSettingsV4(fast=True), title="DAG Test")
        )
        writer.append_notice(SystemNoticeData(code="memory.tidied", text="Tidied memory"))
        await writer.sync()
    finally:
        await writer.close()

    state = await store.build_context_state(header.id)
    assert [m.text for m in state.messages] == ["m0", "m1", "m2", "m3", "m4", "m5"]
    assert state.checkpoint is not None
    assert state.checkpoint.first_kept == 2
    assert state.checkpoint.first_kept_node_id == item_ids[2]
    assert state.pruned_before == 4
    assert state.params.model == "aux" and state.params.model_settings.fast is True and state.params.title == "DAG Test"

    # Fork 会话：重新分配全局唯一 node_id 并正确重映射 Compaction/Prune 水位锚点
    forked = await store.fork(header.id)
    assert forked.parent_session_id == header.id
    assert set(forked.node_id_map.keys()).isdisjoint(set(forked.node_id_map.values()))
    fork_state = await store.build_context_state(forked.session_id)
    assert [m.text for m in fork_state.messages] == ["m0", "m1", "m2", "m3", "m4", "m5"]
    assert fork_state.checkpoint is not None and fork_state.checkpoint.first_kept == 2
    assert fork_state.checkpoint.first_kept_node_id == forked.node_id_map[item_ids[2]]
    assert fork_state.pruned_before == 4

    # Rewind 到 Compaction 之前：Compaction 与 Prune 水位自然失效，零数组越界
    rw = await store.rewind(header.id, item_ids[2])
    rewound_state = await store.build_context_state(header.id)
    assert [m.text for m in rewound_state.messages] == ["m0", "m1"]
    assert rewound_state.checkpoint is None
    assert rewound_state.pruned_before == 0

    # Restore 后 Compaction 与 Prune 水位完整恢复
    await store.restore(header.id, rw.rewind_id)
    restored_state = await store.build_context_state(header.id)
    assert restored_state.checkpoint is not None and restored_state.checkpoint.first_kept == 2
    assert restored_state.pruned_before == 4


async def test_crash_tail_scan_recovery_handles_partial_tail_and_offset(tmp_path: Path) -> None:
    store = DagJsonlSessionStore(tmp_path / "sessions")
    header = _header()
    writer = await store.create(header)
    try:
        n1 = writer.append_item(Message.user("committed-1"))
        await writer.sync()
        offset_after_n1 = writer.index.valid_bytes
        n2 = writer.append_item(output("committed-2"))
        await writer.sync()
        valid_end = writer.index.valid_bytes
    finally:
        await writer.close()

    # 模拟断电崩溃留下的半截尾行
    partial_tail = b'{"v":4,"node_id":"nd_broken","seq":3,"kind":"item"'
    path = store.path(header.id)
    path.write_bytes(path.read_bytes() + partial_tail)

    # 从 offset_after_n1 增量恢复，只恢复 n2 并报告半截字节数，不破坏原文件
    inc = await store.recover_tail(header.id, from_offset=offset_after_n1, truncate_partial=False)
    assert [e.node_id for e in inc.recovered_entries] == [n2.node_id]
    assert inc.valid_bytes == valid_end
    assert inc.truncated_bytes == len(partial_tail)
    assert inc.active_head_node_id == n2.node_id
    assert path.stat().st_size == valid_end + len(partial_tail)

    # truncate_partial=True 精准截掉崩溃尾行，保留所有已提交记录
    trimmed = await store.recover_tail(header.id, from_offset=0, truncate_partial=True)
    assert trimmed.truncated_bytes == len(partial_tail)
    assert path.stat().st_size == valid_end
    assert [e.node_id for e in await store.active_branch(header.id)] == [n1.node_id, n2.node_id]

    # 中间已提交行损坏必须报错，绝不静默丢弃
    lines = path.read_bytes().splitlines(keepends=True)
    path.write_bytes(lines[0] + b'{"v":4,"bad":true}\n' + lines[1])
    with pytest.raises(SessionInvalidError):
        await store.recover_tail(header.id, from_offset=0)


async def test_dag_writer_exclusive_lock_and_compaction_v4_render(tmp_path: Path) -> None:
    store = DagJsonlSessionStore(tmp_path / "sessions", max_cached_indexes=2)
    header = _header()
    writer = await store.create(header)
    try:
        with pytest.raises(SessionLockedError):
            await store.open(header.id)
    finally:
        await writer.close()

    cp = CheckpointV4(
        summary="Done", first_kept_node_id="nd_1", read_files=("a.py",), modified_files=("b.py",), tokens_before=100
    )
    rendered = cp.render()
    assert "## Files" in rendered and "- a.py" in rendered and "- b.py" in rendered
    assert cp.to_checkpoint({}) is None
    assert PruneDataV4(before_node_id="nd_1").resolve_index({}) is None
