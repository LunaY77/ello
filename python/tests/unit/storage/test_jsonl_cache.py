"""JsonlSessionStore 的摘要缓存：writer 逐条折叠、外部修改后重读、其他实例与不合法的文件。"""

from pathlib import Path

from ello_agent.session import JsonlSessionStore, RunStartedData, SessionUpdatedData
from tests.unit.storage.builders import header, later


async def test_a_second_instance_sees_the_closed_session(tmp_path: Path) -> None:
    root = tmp_path / "sessions"
    store = JsonlSessionStore(root)
    h = header()
    writer = await store.create(h)
    writer.write(SessionUpdatedData(at=later(1), model="primary", title="First"))
    await writer.close()
    other = JsonlSessionStore(root)
    assert (await other.get_session(h.id)).title == "First"


async def test_an_external_append_invalidates_the_cache(tmp_path: Path) -> None:
    root = tmp_path / "sessions"
    store = JsonlSessionStore(root)
    h = header()
    await (await store.create(h)).close()
    assert (await store.get_session(h.id)).title is None
    writer, _ = await JsonlSessionStore(root).open(h.id)  # 另一个实例写入
    writer.write(SessionUpdatedData(at=later(2), model="primary", title="Renamed"))
    writer.write(RunStartedData(run_id="r", at=later(3)))
    await writer.close()
    summary = await store.get_session(h.id)
    assert (summary.title, summary.run_status) == ("Renamed", "interrupted")


async def test_invalid_files_are_skipped_in_the_list(tmp_path: Path) -> None:
    root = tmp_path / "sessions"
    store = JsonlSessionStore(root)
    good, bad = header(), header(later(5))
    await (await store.create(good)).close()
    await (await store.create(bad)).close()
    [path] = root.rglob(f"*-{bad.id}.jsonl")
    path.write_text(path.read_text().replace('"v":2', '"v":1'))
    assert [s.id for s in (await store.list_sessions()).items] == [good.id]
