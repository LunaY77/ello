"""InputQueue 的契约：三种实现（内存、文件、SQL）的入队、去重、移除、撤回与按会话的队列。"""

from pathlib import Path

import pytest

from ello.runtime import InputQueue, QueuedInput
from ello.store import FileInputQueue
from ello_agent.images import image_part
from ello_agent.messages import text_part
from tests.unit.storage.builders import header


def steer(input_id: str, content: object = "hi") -> QueuedInput:
    return QueuedInput(id=input_id, kind="steer", content=content)  # type: ignore[arg-type]


SESSION = header().id


async def test_enqueue_is_idempotent_and_pending_keeps_order(queue: InputQueue) -> None:
    assert await queue.enqueue(SESSION, steer("a"))
    assert await queue.enqueue(SESSION, steer("b", "second"))
    assert not await queue.enqueue(SESSION, steer("a"))
    assert [item.id for item in await queue.pending(SESSION)] == ["a", "b"]
    with pytest.raises(ValueError, match="different input"):
        await queue.enqueue(SESSION, steer("a", "other"))


async def test_images_round_trip(queue: InputQueue) -> None:
    item = steer("img", [text_part("look"), image_part(b"\x89PNG\x00\xff", "image/png")])
    await queue.enqueue(SESSION, item)
    assert await queue.pending(SESSION) == [item]


async def test_remove_withdraw_and_delete(queue: InputQueue) -> None:
    other = header().id
    for input_id in ("a", "b", "c"):
        await queue.enqueue(SESSION, steer(input_id))
    await queue.enqueue(other, steer("x"))
    await queue.remove(SESSION, {"b", "missing"})
    assert [item.id for item in await queue.pending(SESSION)] == ["a", "c"]
    assert sorted(await queue.sessions_with_pending()) == sorted([SESSION, other])
    assert [item.id for item in await queue.withdraw(SESSION)] == ["a", "c"]
    assert await queue.pending(SESSION) == []
    assert await queue.withdraw(SESSION) == []
    assert await queue.enqueue(SESSION, steer("a"))  # 撤回后同一 id 可以再次入队
    await queue.delete(other)
    assert await queue.sessions_with_pending() == [SESSION]
    await queue.remove(SESSION, set())


async def test_file_queue_survives_a_new_instance_and_removes_empty_files(tmp_path: Path) -> None:
    root = tmp_path / "queue"
    first = FileInputQueue(root)
    await first.enqueue(SESSION, steer("a"))
    second = FileInputQueue(root)
    assert [item.id for item in await second.pending(SESSION)] == ["a"]
    await second.remove(SESSION, {"a"})
    assert list(root.iterdir()) == []
    assert await FileInputQueue(tmp_path / "never-created").sessions_with_pending() == []
