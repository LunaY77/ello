"""TaskRegistry 的状态、等待、取消和事件顺序。"""

import asyncio

import pytest

from ello_agent.tasks import TaskRegistry, TaskResult, TaskStatus


async def statuses(registry: TaskRegistry, task_id: str) -> list[TaskStatus]:
    """收集任务的全部状态事件。"""
    return [event.status async for event in registry.events(task_id)]


async def test_completed_task_reports_ordered_events_and_result() -> None:
    registry = TaskRegistry()
    finished: list[TaskResult] = []

    async def work() -> str:
        return "done"

    ref = registry.submit(work, owner_agent_id="a", task_id="job", on_complete=finished.append)
    result = await registry.wait("job")
    assert (result.status, result.content) == (TaskStatus.COMPLETED, "done")
    assert await statuses(registry, "job") == [TaskStatus.ACCEPTED, TaskStatus.RUNNING, TaskStatus.COMPLETED]
    assert finished == [result] and result.ref == ref


async def test_failed_task_hides_exception() -> None:
    registry = TaskRegistry()

    async def work() -> str:
        raise RuntimeError("private")

    registry.submit(work, owner_agent_id="a", task_id="job")
    result = await registry.wait("job")
    assert (result.status, result.content) == (TaskStatus.FAILED, None)


async def test_cancel_running_task_passes_through_cancel_requested() -> None:
    registry = TaskRegistry()
    started = asyncio.Event()

    async def work() -> str:
        started.set()
        await asyncio.Event().wait()
        return "never"

    registry.submit(work, owner_agent_id="a", task_id="job")
    await started.wait()
    assert registry.cancel("job") == TaskStatus.CANCEL_REQUESTED
    assert (await registry.wait("job")).status == TaskStatus.CANCELLED
    assert await statuses(registry, "job") == [
        TaskStatus.ACCEPTED,
        TaskStatus.RUNNING,
        TaskStatus.CANCEL_REQUESTED,
        TaskStatus.CANCELLED,
    ]
    assert registry.cancel("job") == TaskStatus.CANCELLED


async def test_cancel_before_start_finishes_immediately() -> None:
    registry = TaskRegistry()

    async def work() -> str:
        return "never"

    registry.submit(work, owner_agent_id="a", task_id="job")
    registry.cancel("job")
    assert (await registry.wait("job")).status == TaskStatus.CANCELLED


async def test_uncertain_is_terminal() -> None:
    registry = TaskRegistry()

    async def work() -> str:
        await asyncio.Event().wait()
        return "never"

    registry.submit(work, owner_agent_id="a", task_id="job")
    await asyncio.sleep(0)
    registry.mark_uncertain("job")
    assert (await registry.wait("job")).status == TaskStatus.UNCERTAIN
    with pytest.raises(ValueError):
        registry.mark_uncertain("job")


async def test_duplicate_task_id_does_not_start_second_task() -> None:
    registry = TaskRegistry()
    runs = 0

    async def work() -> str:
        nonlocal runs
        runs += 1
        return "done"

    first = registry.submit(work, owner_agent_id="a", task_id="job")
    assert registry.submit(work, owner_agent_id="a", task_id="job") == first
    with pytest.raises(ValueError):
        registry.submit(work, owner_agent_id="b", task_id="job")
    await registry.wait("job")
    assert runs == 1


async def test_event_subscriber_sees_live_transitions() -> None:
    registry = TaskRegistry()
    release = asyncio.Event()

    async def work() -> str:
        await release.wait()
        return "done"

    registry.submit(work, owner_agent_id="a", task_id="job")
    subscriber = asyncio.create_task(statuses(registry, "job"))
    await asyncio.sleep(0)
    release.set()
    assert await subscriber == [TaskStatus.ACCEPTED, TaskStatus.RUNNING, TaskStatus.COMPLETED]


async def test_task_registry_evicts_terminal_records_and_on_complete_error_does_not_skip_cancel() -> None:
    registry = TaskRegistry(max_terminal_records=2)

    async def quick() -> str:
        return "ok"

    for i in range(4):
        ref = registry.submit(quick, owner_agent_id="a", task_id=f"t{i}")
        await registry.wait(ref.task_id)
    assert len(registry._records) == 2  # pyright: ignore[reportPrivateUsage]
    with pytest.raises(KeyError):
        registry.status("t0")
    assert registry.status("t3") == TaskStatus.COMPLETED

    started = asyncio.Event()
    cancelled = asyncio.Event()

    async def slow() -> str:
        started.set()
        try:
            await asyncio.sleep(30)
        except asyncio.CancelledError:
            cancelled.set()
            raise
        return "never"

    def bad_callback(_result: object) -> None:
        raise RuntimeError("callback boom")

    uncertain = registry.submit(slow, owner_agent_id="a", task_id="uncertain-1", on_complete=bad_callback)
    await started.wait()
    registry.mark_uncertain(uncertain.task_id)
    await asyncio.wait_for(cancelled.wait(), timeout=2)
    assert registry.status(uncertain.task_id) == TaskStatus.UNCERTAIN
