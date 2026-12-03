"""memory_read、memory_write、memory_delete：可见范围、项目限定、冲突文案、参数校验、metadata 与展示。"""

from pathlib import Path

import pytest

from ello_agent import DirectoryLibrary
from ello_agent.environment import LocalEnvironment
from ello_agent.errors import MemoryConflictError, MemoryNotFoundError, ToolError
from ello_agent.memory import MemoryStore
from ello_agent.queue import SteerQueue
from ello_agent.tasks import TaskRegistry
from ello_agent.tools import FileReadState, ToolContext, ToolDisplay, ToolRegistry, ToolRound, ToolScheduler
from ello_agent.tools.builtin import MemoryDeleteTool, MemoryReadTool, MemoryWriteTool
from tests.support import call_of, invoke, invoke_output, returned

read = MemoryReadTool()
write = MemoryWriteTool()
delete = MemoryDeleteTool()


@pytest.fixture
def home(tmp_path: Path) -> Path:
    return tmp_path / "home"


@pytest.fixture
def repo(tmp_path: Path) -> Path:
    path = tmp_path / "repo"
    (path / ".git").mkdir(parents=True)
    (path / "sub").mkdir()
    return path


def context(cwd: Path | None, home: Path) -> ToolContext:
    environment = LocalEnvironment(cwd) if cwd is not None else None
    return ToolContext("agent", TaskRegistry(), FileReadState(), environment, library=DirectoryLibrary(home))


@pytest.fixture
def ctx(repo: Path, home: Path) -> ToolContext:
    return context(repo / "sub", home)


def store(home: Path) -> MemoryStore:
    return MemoryStore(home / "memory")


async def save(ctx: ToolContext, name: str = "commit-prefix", **args: object) -> str:
    fields: dict[str, object] = {"description": "Commit prefix [mem]", "type": "feedback", "body": "Use [mem]."}
    return await invoke(write, ctx, name=name, **(fields | args))


async def revision(home: Path, name: str) -> str:
    return (await store(home).read(name)).topic.revision


async def test_create_global_and_project_memories(ctx: ToolContext, home: Path, repo: Path) -> None:
    created = await save(ctx)
    await save(ctx, "local-rule", scope="project")

    assert created.startswith("Created memory commit-prefix (rev ") and created.endswith(").")
    topics = {t.name: t.project for t in (await store(home).list()).topics}
    assert topics == {"commit-prefix": None, "local-rule": repo}


async def test_list_and_read(ctx: ToolContext, home: Path) -> None:
    assert await invoke(read, ctx) == "No memories yet."
    await save(ctx)
    await save(ctx, "local-rule", scope="project", type="project")
    rev = await revision(home, "commit-prefix")

    listed = await invoke(read, ctx)
    single = await invoke(read, ctx, name=" commit-prefix ")

    assert listed.splitlines()[0] == "2 memories:"
    assert listed.splitlines()[1].startswith(f"- commit-prefix (feedback) rev {rev}, updated ")
    assert listed.splitlines()[2].endswith(", this project only: Commit prefix [mem]")
    assert single.startswith(f"Memory commit-prefix (feedback), rev {rev}, updated ")
    assert single.endswith(", all projects\nDescription: Commit prefix [mem]\n\nUse [mem].")


async def test_list_mentions_invalid_files(ctx: ToolContext, home: Path) -> None:
    (home / "memory").mkdir(parents=True)
    (home / "memory" / "notes.md").write_text("plain")
    assert await invoke(read, ctx) == (
        "No memories yet.\n\n[Skipped invalid memory files: notes.md: missing YAML frontmatter]"
    )


async def test_other_projects_are_hidden(ctx: ToolContext, home: Path, tmp_path: Path) -> None:
    other = context(tmp_path, home)  # tmp_path 不在 repo 内，项目根是它自己
    await save(other, "theirs", scope="project")
    rev = await revision(home, "theirs")

    assert await invoke(read, ctx) == "No memories yet."
    with pytest.raises(MemoryNotFoundError, match="Memory theirs does not exist"):
        await invoke(read, ctx, name="theirs")
    with pytest.raises(MemoryConflictError, match="already exists in another project"):
        await save(ctx, "theirs")
    with pytest.raises(MemoryConflictError, match="no longer exists"):
        await save(ctx, "theirs", expected_revision=rev)
    with pytest.raises(MemoryNotFoundError, match="Memory theirs does not exist"):
        await invoke(delete, ctx, name="theirs", expected_revision=rev)


async def test_update_can_widen_or_narrow_scope(ctx: ToolContext, home: Path, repo: Path) -> None:
    await save(ctx)
    await save(ctx, scope="project", expected_revision=await revision(home, "commit-prefix"))
    assert (await store(home).read("commit-prefix")).topic.project == repo

    result = await save(ctx, body="Use [mem] always.", expected_revision=await revision(home, "commit-prefix"))

    assert result.startswith("Updated memory commit-prefix")
    assert (await store(home).read("commit-prefix")).topic.project is None


async def test_without_environment_update_keeps_scope_and_project_scope_fails(home: Path, ctx: ToolContext) -> None:
    await save(ctx, scope="project")
    bare = context(None, home)
    await save(bare, body="New text.", expected_revision=await revision(home, "commit-prefix"))
    assert (await store(home).read("commit-prefix")).topic.project is not None
    with pytest.raises(ToolError, match=r'This agent has no project; use scope "global"\.'):
        await save(bare, "new-one", scope="project")


async def test_unchanged_write(ctx: ToolContext, home: Path) -> None:
    await save(ctx)
    rev = await revision(home, "commit-prefix")
    assert await save(ctx, expected_revision=rev) == f"Memory commit-prefix is unchanged (rev {rev})."


async def test_delete(ctx: ToolContext, home: Path) -> None:
    await save(ctx)
    with pytest.raises(MemoryConflictError, match="Read it again before deleting"):
        await invoke(delete, ctx, name="commit-prefix", expected_revision="000000000000")

    rev = await revision(home, "commit-prefix")
    output = await invoke_output(delete, ctx, name="commit-prefix", expected_revision=rev)

    assert delete.to_content(output) == "Deleted memory commit-prefix."
    assert delete.metadata(output) == {"name": "commit-prefix", "operation": "deleted", "revision": None}
    assert delete.result_summary(output) == "deleted commit-prefix"


async def test_no_library_means_no_memory(repo: Path) -> None:
    bare = ToolContext("agent", TaskRegistry(), FileReadState(), LocalEnvironment(repo))
    for tool, args in ((read, {}), (delete, {"name": "a", "expected_revision": "b"})):
        with pytest.raises(ToolError, match=r"Memory is not available for this agent\."):
            await invoke(tool, bare, **args)


async def test_metadata_and_display(ctx: ToolContext) -> None:
    created = await invoke_output(write, ctx, name="a-b", description="d", type="user", body="b")
    listed = await invoke_output(read, ctx)
    single = await invoke_output(read, ctx, name="a-b")

    assert write.metadata(created) == {
        "name": "a-b",
        "operation": "created",
        "revision": created.revision,
        "unchanged": False,
    }
    assert write.result_summary(created) == "created a-b"
    assert "body" not in str(read.metadata(single))
    assert read.result_summary(listed) == "1 memory" and read.result_summary(single) == "Read a-b"
    assert read.display(read.args_type(), None) == ToolDisplay(title="Memory", summary="list")
    assert write.display(
        write.args_type.model_validate({"name": "a-b", "description": "d", "type": "user", "body": "b"}), None
    ) == ToolDisplay(title="Write memory", summary="a-b")


@pytest.mark.parametrize(
    "args",
    [
        {"name": "Bad Name", "description": "d", "type": "user", "body": "b"},
        {"name": "ok", "description": "two\nlines", "type": "user", "body": "b"},
        {"name": "ok", "description": "d", "type": "user", "body": "x" * 8001},
        {"name": "ok", "description": "d", "type": "opinion", "body": "b"},
    ],
)
async def test_invalid_arguments_ask_the_model_to_retry(ctx: ToolContext, args: dict[str, object]) -> None:
    tool_round = ToolRound([call_of("memory_write", args)])
    await ToolScheduler(ToolRegistry((write,)), ctx, SteerQueue()).run(tool_round, lambda event: None)
    [result] = tool_round.results()
    assert result.outcome == "retry"


async def test_conflict_is_a_failed_result_with_its_code(ctx: ToolContext) -> None:
    await save(ctx)
    args = {"name": "commit-prefix", "description": "d", "type": "user", "body": "b"}
    tool_round = ToolRound([call_of("memory_write", args)])
    await ToolScheduler(ToolRegistry((write,)), ctx, SteerQueue()).run(tool_round, lambda event: None)
    [result] = tool_round.results()
    assert result.outcome == "failed" and returned(result)["code"] == "B2302"


def test_tool_definitions_do_not_depend_on_memory_content() -> None:
    assert write.definition()["parameters"]["required"] == ["name", "description", "type", "body"]
    assert read.definition()["description"].startswith("Read your persistent memory.")


async def test_reserved_index_name_is_rejected_before_writing(ctx: ToolContext, home: Path) -> None:
    with pytest.raises(ToolError, match="reserved"):
        await save(ctx, "memory")
    assert not store(home).root.exists()


async def test_memory_read_and_delete_do_not_call_store_list(
    ctx: ToolContext, home: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    await save(ctx, "single-mem")
    rev = await revision(home, "single-mem")

    async def fail_list(*_args: object, **_kwargs: object) -> object:
        raise AssertionError("store.list() should not be called")

    monkeypatch.setattr(MemoryStore, "list", fail_list)
    assert "Use [mem]." in await invoke(read, ctx, name="single-mem")
    assert await invoke(delete, ctx, name="single-mem", expected_revision=rev) == "Deleted memory single-mem."
