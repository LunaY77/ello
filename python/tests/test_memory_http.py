"""记忆面板的 HTTP 契约、文件边界和并发修改。"""

import asyncio

import pytest

from tests.test_shell import client_for, setup

DRAFT = dict(description="简短说明", type="project", body="已做与剩下的事", expected_revision=None)


async def test_topic_crud_and_revision(tmp_path):
    shell = setup(tmp_path)
    async with client_for(shell) as c:
        assert (await c.get("memory")).json() == {"topics": [], "problems": []}
        assert (await c.get("memory/task")).json()["error"]["code"] == "B2301"
        item = (await c.put("memory/task", json=DRAFT)).json()
        assert item == (await c.get("memory/task")).json()
        assert item.keys() == {"name", "type", "revision", "description", "body", "updated_at"}
        assert (await c.get("memory")).json()["topics"] == [{k: v for k, v in item.items() if k != "body"}]
        after = (await c.get("changes?wait=0")).json()["seq"]
        results = await asyncio.gather(
            *(c.put("memory/task", json=DRAFT | dict(body=v, expected_revision=item["revision"])) for v in ("甲", "乙"))
        )
        assert sorted(r.status_code for r in results) == [200, 409]
        assert next(r for r in results if r.status_code == 409).json()["error"]["code"] == "B2302"
        revision = next(r for r in results if r.status_code == 200).json()["revision"]
        assert (await c.delete("memory/task")).status_code == 400
        assert (await c.delete("memory/task?expected_revision=stale")).status_code == 409
        assert (await c.delete(f"memory/task?expected_revision={revision}")).status_code == 204
        assert (await c.delete(f"memory/task?expected_revision={revision}")).status_code == 404
        [change] = (await c.get(f"changes?after={after}&wait=0")).json()["changes"]
        assert (change["entity"], change["entity_id"]) == ("memory", "task")
    await shell.db.close()


@pytest.mark.parametrize("name", ["%2e%2e%2foutside", "sub%2fname", "a%5Cb", "%00", ".state.json", "MEMORY", "a" * 65])
async def test_topic_name_cannot_escape(tmp_path, name):
    shell = setup(tmp_path)
    async with client_for(shell) as c:
        for method in ("GET", "PUT", "DELETE"):
            result = await c.request(method, f"memory/{name}", json=DRAFT)
            assert result.status_code == 400 and result.json()["error"]["code"] == "B2303"
    assert not (tmp_path / "outside.md").exists()
    await shell.db.close()


async def test_invalid_topics_and_limit(tmp_path, monkeypatch):
    shell = setup(tmp_path)
    monkeypatch.setattr("ello_agent.memory.store.MAX_TOPICS", 1)
    folder = tmp_path / "memory"
    (folder / "broken.md").write_text("bad")
    (folder / "linked.md").symlink_to(tmp_path / "config.toml")
    async with client_for(shell) as c:
        problems = (await c.get("memory")).json()["problems"]
        assert [p["file"] for p in problems] == ["broken.md", "linked.md"]
        for data in (DRAFT | {"type": "invalid"}, DRAFT | {"body": ""}, DRAFT | {"name": "../other"}, {}):
            assert (await c.put("memory/broken", json=data)).json()["error"]["code"] == "B2303"
        assert (await c.get("memory/linked")).status_code == 400
        assert (await c.put("memory/linked", json=DRAFT)).status_code == 400
        assert (
            await c.put("memory/broken", json=DRAFT | dict(expected_revision=problems[0]["revision"]))
        ).status_code == 200
        assert (await c.put("memory/full", json=DRAFT)).json()["error"]["code"] == "B2304"
        assert (await c.put("memory/missing", json=DRAFT | dict(expected_revision="gone"))).status_code == 409
    await shell.db.close()


async def test_instruction_files_compare_and_swap(tmp_path):
    shell = setup(tmp_path)
    async with client_for(shell) as c:
        empty = {"text": "", "revision": None}
        assert (await c.get("instructions")).json() == {"agents_md": empty, "ello_md": empty}
        for name in ("agents_md", "ello_md"):
            path = f"instructions/{name}"
            assert (await c.put(path, json={"text": "wrong"})).status_code == 400
            results = await asyncio.gather(
                *(c.put(path, json={"text": text, "expected_revision": None}) for text in ("甲", "乙"))
            )
            winner = next(r.json() for r in results if r.status_code == 200)
            assert next(r for r in results if r.status_code == 409).json()["error"]["code"] == "B2302"
            assert (await c.get("instructions")).json()[name] == winner
            assert (await c.put(path, json={"text": "新", "expected_revision": winner["revision"]})).status_code == 200
        assert (await c.put("instructions/other", json={})).status_code == 404
        (tmp_path / "ELLO.md").unlink()
        (tmp_path / "ELLO.md").symlink_to(tmp_path / "config.toml")
        assert (await c.get("instructions")).status_code == 400
        assert (await c.put("instructions/ello_md", json={"text": "", "expected_revision": None})).status_code == 400
    await shell.db.close()


async def test_reserved_index_name_is_rejected_before_writing(tmp_path):
    shell = setup(tmp_path)
    async with client_for(shell) as c:
        result = await c.put("memory/memory", json=DRAFT)
        assert result.status_code == 400 and result.json()["error"]["code"] == "B2303"
        assert "reserved" in result.json()["error"]["message"]
        assert not list((tmp_path / "memory").iterdir())
    await shell.db.close()
