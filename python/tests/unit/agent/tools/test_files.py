"""read、write、edit 与 FileReadState：输出格式、分页、截断、前置条件和错误文案。"""

import os
from collections.abc import AsyncIterator
from pathlib import Path

import pytest
from pydantic import ValidationError

from ello_agent.environment import LocalEnvironment
from ello_agent.errors import ToolError
from ello_agent.images import MAX_IMAGE_BYTES, image_part
from ello_agent.messages import JsonObject, text_part
from ello_agent.models import ScriptInfo
from ello_agent.tasks import TaskRegistry
from ello_agent.tools import FileReadState, ToolContext, ToolDisplay
from ello_agent.tools.builtin import EditTool, ReadArgs, ReadTool, WriteTool
from tests.support import invoke, invoke_output, make_agent, png, tool_call

read, write, edit = ReadTool(), WriteTool(), EditTool()


def touch_later(path: Path) -> None:
    """把文件修改时间推后，模拟外部修改。"""
    stat = path.stat()
    os.utime(path, ns=(stat.st_atime_ns, stat.st_mtime_ns + 10**9))


# read


async def test_read_whole_file_in_cat_n_format(ctx: ToolContext, tmp_path: Path) -> None:
    (tmp_path / "a.py").write_text("import asyncio\n\nasync def main() -> None:\n")
    assert await invoke(read, ctx, file_path="a.py") == (
        "     1\timport asyncio\n     2\t\n     3\tasync def main() -> None:"
    )


async def test_read_pages_with_offset_limit_and_notice(ctx: ToolContext, tmp_path: Path) -> None:
    (tmp_path / "n.txt").write_text("".join(f"line{i}\n" for i in range(1, 11)))
    assert await invoke(read, ctx, file_path="n.txt", offset=3, limit=2) == (
        "     3\tline3\n     4\tline4\n[Showing lines 3-4 of 10. Use offset to read more.]"
    )
    assert (await invoke(read, ctx, file_path="n.txt", offset=9)).endswith("    10\tline10")
    with pytest.raises(ToolError, match=r"offset 11 is beyond end of file \(10 lines\)"):
        await invoke(read, ctx, file_path="n.txt", offset=11)


async def test_read_truncates_long_lines(ctx: ToolContext, tmp_path: Path) -> None:
    (tmp_path / "long.txt").write_text("x" * 2500)
    assert await invoke(read, ctx, file_path="long.txt") == f"     1\t{'x' * 2000}… [line truncated]"


async def test_read_empty_invalid_utf8_and_absolute_path(ctx: ToolContext, tmp_path: Path) -> None:
    (tmp_path / "empty").write_text("")
    (tmp_path / "latin").write_bytes(b"caf\xe9\n")
    assert await invoke(read, ctx, file_path="empty") == "(File is empty)"
    assert await invoke(read, ctx, file_path=str(tmp_path / "latin")) == "     1\tcaf�"


def _create_sparse_file(path: Path, size: int) -> None:
    with path.open("wb") as handle:
        handle.truncate(size)


async def test_read_rejects_directories_binaries_huge_and_missing(ctx: ToolContext, tmp_path: Path) -> None:
    (tmp_path / "dir").mkdir()
    (tmp_path / "blob").write_bytes(b"PK\x00\x03")
    _create_sparse_file(tmp_path / "huge", 20 * 1024 * 1024 + 1)
    with pytest.raises(ToolError, match=r"dir is a directory\. Use glob"):
        await invoke(read, ctx, file_path="dir")
    with pytest.raises(ToolError, match="blob appears to be a binary file"):
        await invoke(read, ctx, file_path="blob")
    with pytest.raises(ToolError, match="larger than the 20 MB limit"):
        await invoke(read, ctx, file_path="huge")
    with pytest.raises(ToolError, match=r"File not found: missing\.txt"):
        await invoke(read, ctx, file_path="missing.txt")


async def test_read_arguments_are_validated() -> None:
    with pytest.raises(ValidationError):
        ReadTool.args_type.model_validate({"file_path": "a", "offset": 0})
    with pytest.raises(ValidationError):
        ReadTool.args_type.model_validate({"file_path": "a", "limit": 0})


async def test_paths_outside_cwd_are_shown_absolute(ctx: ToolContext, tmp_path: Path) -> None:
    outside = tmp_path.parent / f"{tmp_path.name}-outside.txt"
    try:
        assert await invoke(write, ctx, file_path=str(outside), content="x") == f"Created {outside} (1 lines)"
    finally:
        outside.unlink()


# write


async def test_write_creates_file_and_parents(ctx: ToolContext, tmp_path: Path) -> None:
    assert await invoke(write, ctx, file_path="pkg/sub/mod.py", content="a\r\nb\n") == (
        "Created pkg/sub/mod.py (2 lines)"
    )
    assert (tmp_path / "pkg/sub/mod.py").read_bytes() == b"a\r\nb\n"
    assert await invoke(read, ctx, file_path="pkg/sub/mod.py") == "     1\ta\n     2\tb"


async def test_write_overwrite_requires_fresh_read(ctx: ToolContext, tmp_path: Path) -> None:
    path = tmp_path / "f.txt"
    path.write_text("old")
    with pytest.raises(ToolError, match=r"f\.txt exists but has not been read\. Read it first before overwriting\."):
        await invoke(write, ctx, file_path="f.txt", content="new")
    await invoke(read, ctx, file_path="f.txt")
    touch_later(path)
    with pytest.raises(ToolError, match=r"f\.txt has been modified since it was last read"):
        await invoke(write, ctx, file_path="f.txt", content="new")
    await invoke(read, ctx, file_path="f.txt")
    assert await invoke(write, ctx, file_path="f.txt", content="one") == "Updated f.txt (1 lines)"
    assert await invoke(write, ctx, file_path="f.txt", content="two\nlines") == "Updated f.txt (2 lines)"
    assert path.read_text() == "two\nlines"


async def test_write_to_directory_is_rejected(ctx: ToolContext, tmp_path: Path) -> None:
    (tmp_path / "dir").mkdir()
    with pytest.raises(ToolError, match="dir is a directory"):
        await invoke(write, ctx, file_path="dir", content="x")


async def test_file_state_is_per_context(ctx: ToolContext, tmp_path: Path) -> None:
    (tmp_path / "f.txt").write_text("x")
    await invoke(read, ctx, file_path="f.txt")
    other = ToolContext("other", TaskRegistry(), FileReadState(), ctx.environment)
    with pytest.raises(ToolError, match="has not been read"):
        await invoke(write, other, file_path="f.txt", content="y")


# edit


async def test_edit_replaces_unique_match_and_shows_snippet(ctx: ToolContext, tmp_path: Path) -> None:
    lines = [f"line {i}" for i in range(1, 21)]
    (tmp_path / "m.py").write_text("\n".join(lines) + "\n")
    await invoke(read, ctx, file_path="m.py")
    output = await invoke(edit, ctx, file_path="m.py", old_string="line 10\n", new_string="ten\nTEN\n")
    assert output == "\n".join(
        [
            "Edited m.py: replaced 1 occurrence.",
            *(f"{n:>6}\tline {n}" for n in range(6, 10)),
            "    10\tten",
            "    11\tTEN",
            *(f"{n:>6}\tline {n - 1}" for n in range(12, 16)),
        ]
    )
    assert (tmp_path / "m.py").read_text().splitlines()[9:11] == ["ten", "TEN"]


async def test_edit_multiple_matches_need_replace_all(ctx: ToolContext, tmp_path: Path) -> None:
    (tmp_path / "r.txt").write_text("a x\nb x\nc x\n")
    await invoke(read, ctx, file_path="r.txt")
    with pytest.raises(ToolError, match=r"old_string appears 3 times in r\.txt"):
        await invoke(edit, ctx, file_path="r.txt", old_string="x", new_string="y")
    output = await invoke(edit, ctx, file_path="r.txt", old_string="x", new_string="y", replace_all=True)
    assert output.startswith("Edited r.txt: replaced 3 occurrences.\n     1\ta y")
    assert (tmp_path / "r.txt").read_text() == "a y\nb y\nc y\n"


async def test_edit_consecutive_edits_and_external_change(ctx: ToolContext, tmp_path: Path) -> None:
    path = tmp_path / "c.txt"
    path.write_text("alpha beta")
    with pytest.raises(ToolError, match=r"c\.txt exists but has not been read"):
        await invoke(edit, ctx, file_path="c.txt", old_string="alpha", new_string="A")
    await invoke(read, ctx, file_path="c.txt")
    await invoke(edit, ctx, file_path="c.txt", old_string="alpha", new_string="A")
    await invoke(edit, ctx, file_path="c.txt", old_string="beta", new_string="B")
    assert path.read_text() == "A B"
    touch_later(path)
    with pytest.raises(ToolError, match="modified since it was last read"):
        await invoke(edit, ctx, file_path="c.txt", old_string="A", new_string="a")


async def test_edit_matches_lf_text_in_crlf_file(ctx: ToolContext, tmp_path: Path) -> None:
    path = tmp_path / "w.txt"
    path.write_bytes(b"one\r\ntwo\r\nthree\r\n")
    await invoke(read, ctx, file_path="w.txt")
    await invoke(edit, ctx, file_path="w.txt", old_string="one\ntwo", new_string="1\n2")
    assert path.read_bytes() == b"1\r\n2\r\nthree\r\n"


async def test_edit_rejects_invalid_requests(ctx: ToolContext, tmp_path: Path) -> None:
    (tmp_path / "e.txt").write_text("text")
    await invoke(read, ctx, file_path="e.txt")
    with pytest.raises(ToolError, match=r"old_string must not be empty\. Use write to create a file\."):
        await invoke(edit, ctx, file_path="e.txt", old_string="", new_string="x")
    with pytest.raises(ToolError, match="new_string must differ from old_string"):
        await invoke(edit, ctx, file_path="e.txt", old_string="text", new_string="text")
    with pytest.raises(ToolError, match=r"old_string not found in e\.txt\. Read the file again"):
        await invoke(edit, ctx, file_path="e.txt", old_string="TEXT", new_string="x")
    with pytest.raises(ToolError, match=r"File not found: nope\.txt"):
        await invoke(edit, ctx, file_path="nope.txt", old_string="a", new_string="b")


async def test_tools_without_environment_fail_as_tool_errors(tmp_path: Path) -> None:
    bare = ToolContext("agent", TaskRegistry(), FileReadState())
    with pytest.raises(ToolError, match="no execution environment"):
        await invoke(read, bare, file_path="a")


# 类型化输出与展示


async def test_read_output_keeps_lines_out_of_metadata(ctx: ToolContext, tmp_path: Path) -> None:
    (tmp_path / "n.txt").write_bytes(b"a\nb\nc\n")
    output = await invoke_output(read, ctx, file_path="n.txt", offset=2, limit=1)
    assert output.lines == ["b"]
    assert read.metadata(output) == {
        "path": "n.txt",
        "start_line": 2,
        "num_lines": 1,
        "total_lines": 3,
        "media_type": None,
        "size": 6,
    }
    assert read.result_summary(output) == "1 of 3 lines"
    assert read.display(ReadArgs(file_path=str(tmp_path / "n.txt")), tmp_path) == ToolDisplay(
        title="Read", summary="n.txt"
    )
    assert read.display(ReadArgs(file_path="n.txt", offset=5, limit=10), None).summary == "n.txt · lines 5-14"


async def test_write_and_edit_report_structured_patches(ctx: ToolContext, tmp_path: Path) -> None:
    created = await invoke_output(write, ctx, file_path="c.py", content="a\nb\nc\n")
    assert (created.created, created.patch, write.result_summary(created)) == (True, None, "created, 3 lines")
    updated = await invoke_output(write, ctx, file_path="c.py", content="a\nB\nc\n")
    hunk = {"old_start": 1, "old_lines": 3, "new_start": 1, "new_lines": 3, "lines": [" a", "-b", "+B", " c"]}
    assert write.metadata(updated) == {"path": "c.py", "created": False, "num_lines": 3, "patch": [hunk]}
    assert write.result_summary(updated) == "+1 -1"
    edited = await invoke_output(edit, ctx, file_path="c.py", old_string="c\n", new_string="c\nd\ne\n")
    hunk = {"old_start": 1, "old_lines": 3, "new_start": 1, "new_lines": 5, "lines": [" a", " B", " c", "+d", "+e"]}
    assert edit.metadata(edited) == {"path": "c.py", "replacements": 1, "patch": [hunk]}
    assert (edited.replacements, edit.result_summary(edited)) == (1, "+2 -0")


# read：图片

IMAGES = {
    "image/png": png(),
    "image/jpeg": b"\xff\xd8\xff\xe0" + b"\0" * 16,
    "image/gif": b"GIF89a" + b"\0" * 16,
    "image/webp": b"RIFF\x10\0\0\0WEBPVP8 " + b"\0" * 8,
}


@pytest.mark.parametrize("media_type", sorted(IMAGES))
async def test_read_returns_images_by_content(ctx: ToolContext, tmp_path: Path, media_type: str) -> None:
    data = IMAGES[media_type]
    (tmp_path / "picture.txt").write_bytes(data)
    output = await invoke_output(read, ctx, file_path="picture.txt", offset=5)
    assert read.to_content(output) == [
        text_part(f"Image picture.txt ({media_type}, {len(data)} bytes)"),
        image_part(data, media_type),
    ]
    assert read.metadata(output) == {
        "path": "picture.txt",
        "start_line": 0,
        "num_lines": 0,
        "total_lines": 0,
        "media_type": media_type,
        "size": len(data),
    }
    assert read.result_summary(output) == f"image, {len(data)} bytes"
    ctx.file_state.check(await ctx.env.files.get_info("picture.txt"), "picture.txt")


async def test_read_text_named_png_stays_text(ctx: ToolContext, tmp_path: Path) -> None:
    (tmp_path / "fake.png").write_text("not an image\n")
    assert await invoke(read, ctx, file_path="fake.png") == "     1\tnot an image"


async def test_read_rejects_images_over_the_limit(ctx: ToolContext, tmp_path: Path) -> None:
    (tmp_path / "ok.png").write_bytes(IMAGES["image/png"].ljust(MAX_IMAGE_BYTES, b"\0"))
    (tmp_path / "big.png").write_bytes(IMAGES["image/png"].ljust(MAX_IMAGE_BYTES + 1, b"\0"))
    assert (await invoke_output(read, ctx, file_path="ok.png")).size == MAX_IMAGE_BYTES
    with pytest.raises(ToolError, match=r"big.png is an image of 3932161 bytes, larger than the 3.75 MB"):
        await invoke_output(read, ctx, file_path="big.png")


async def test_read_tool_result_carries_the_image_through_the_scheduler(tmp_path: Path) -> None:
    async def read_then_answer(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[str | JsonObject]:
        if not any(m.get("type") == "function_call_output" for m in messages):
            yield tool_call("read", '{"file_path": "a.png"}')
        else:
            yield "seen"

    (tmp_path / "a.png").write_bytes(IMAGES["image/png"])
    agent = make_agent(read_then_answer, environment=LocalEnvironment(tmp_path), tools=("read",))
    await agent.run("look")
    [part] = [m for m in agent.context.history if m.role == "tool"]
    size = len(IMAGES["image/png"])
    assert part.content == [
        text_part(f"Image a.png (image/png, {size} bytes)"),
        image_part(IMAGES["image/png"], "image/png"),
    ]
    assert isinstance(part.metadata, dict)
    assert part.metadata == {**part.metadata, "media_type": "image/png", "size": size} and "image" not in part.metadata


def test_file_errors_maps_generic_oserror() -> None:
    import errno

    from ello_agent.tools.builtin._fs import file_errors

    with pytest.raises(ToolError, match="very_long_name"), file_errors("very_long_name"):
        raise OSError(errno.ENAMETOOLONG, "File name too long")
