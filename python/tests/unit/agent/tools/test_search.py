"""glob 与 grep：忽略规则、排序、分页、输出模式和 ripgrep 失败映射；使用真实 rg。"""

import os
import sys
from pathlib import Path

import pytest

from ello_agent.environment import LocalEnvironment
from ello_agent.errors import ToolError, ToolTimeoutError
from ello_agent.tasks import TaskRegistry
from ello_agent.tools import FileReadState, ToolContext, ToolDisplay
from ello_agent.tools.builtin import (
    GlobArgs,
    GlobOutput,
    GlobTool,
    GrepArgs,
    GrepContentOutput,
    GrepCountOutput,
    GrepFilesOutput,
    GrepLine,
    GrepTool,
    _ripgrep,
)
from ello_agent.tools.builtin._ripgrep import split_globs
from tests.support import invoke, invoke_output, symlinks_supported

glob, grep = GlobTool(), GrepTool()


def put(root: Path, files: dict[str, str]) -> None:
    """写入文件，并按给定顺序把修改时间依次推后一秒。"""
    for index, (name, content) in enumerate(files.items()):
        path = root / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(content, encoding="utf-8", newline="\n")
        os.utime(path, (1_700_000_000 + index, 1_700_000_000 + index))


@pytest.fixture
def repo(tmp_path: Path) -> Path:
    """带嵌套忽略规则、隐藏文件和 VCS 目录的小仓库。"""
    put(
        tmp_path,
        {
            ".gitignore": "build/\n",
            "src/app.py": "import os\nconfig = load_config()\nreturn config\n",
            "src/.ignore": "generated.py\n",
            "src/generated.py": "config = 1\n",
            "src/cli.py": "def main():\n    pass\n\nconfig = load_config(path)\n",
            "build/out.py": "config = 2\n",
            ".hidden/tool.py": "Config = 3\n",
            ".git/config": "config = git\n",
            "web/app.ts": "const config = 1\n",
            "web/view.tsx": "const Config = 2\n",
        },
    )
    return tmp_path


# glob


async def test_glob_respects_ignores_hidden_files_and_mtime_order(ctx: ToolContext, repo: Path) -> None:
    everything = (await invoke(glob, ctx, pattern="**/*")).splitlines()
    assert ".hidden/tool.py" in everything and ".git/config" not in everything
    # --glob 是 rg 的覆盖规则：匹配的模式会重新包含被忽略的条目；*.py 不匹配目录名，build/ 仍被跳过。
    assert await invoke(glob, ctx, pattern="*.py") == "\n".join(
        [".hidden/tool.py", "src/cli.py", "src/generated.py", "src/app.py"]
    )


async def test_glob_pattern_is_relative_to_search_root(ctx: ToolContext, repo: Path) -> None:
    assert await invoke(glob, ctx, pattern="src/*.py") == "src/cli.py\nsrc/generated.py\nsrc/app.py"
    assert await invoke(glob, ctx, pattern="*.ts*", path="web") == "web/view.tsx\nweb/app.ts"


async def test_glob_truncates_to_100(ctx: ToolContext, tmp_path: Path) -> None:
    put(tmp_path, {f"f{i:03}.txt": "" for i in range(150)})
    lines = (await invoke(glob, ctx, pattern="*.txt")).splitlines()
    assert len(lines) == 101 and lines[0] == "f149.txt"
    assert lines[-1] == "[Showing 100 of 150 files. Use a more specific pattern or path.]"


async def test_glob_errors(ctx: ToolContext, repo: Path) -> None:
    assert await invoke(glob, ctx, pattern="*.rs") == "No files found"
    with pytest.raises(ToolError, match="unclosed alternate group"):
        await invoke(glob, ctx, pattern="a{")
    with pytest.raises(ToolError, match="File not found: nope"):
        await invoke(glob, ctx, pattern="*", path="nope")
    with pytest.raises(ToolError, match=r"Not a directory: src/app\.py"):
        await invoke(glob, ctx, pattern="*", path="src/app.py")


async def test_glob_outside_working_directory_shows_absolute_paths(
    ctx: ToolContext, tmp_path: Path, tool_env: dict[str, str]
) -> None:
    outside = tmp_path / "outside"
    put(outside, {"x.md": ""})
    inner = tmp_path / "inner"
    inner.mkdir()
    local = ToolContext("agent", TaskRegistry(), FileReadState(), LocalEnvironment(inner, env=tool_env))
    assert await invoke(glob, local, pattern="*.md", path=str(outside)) == str(outside / "x.md")


# grep


async def test_grep_files_with_matches_sorted_by_mtime(ctx: ToolContext, repo: Path) -> None:
    assert await invoke(grep, ctx, pattern="config") == "\n".join(["web/app.ts", "src/cli.py", "src/app.py"])
    assert await invoke(grep, ctx, pattern="config", **{"-i": True}) == "\n".join(
        ["web/view.tsx", "web/app.ts", ".hidden/tool.py", "src/cli.py", "src/app.py"]
    )


async def test_grep_content_with_context_and_separators(ctx: ToolContext, repo: Path) -> None:
    output = await invoke(grep, ctx, pattern="load_config", path="src", output_mode="content", **{"-B": 1})
    assert sorted(output.split("\n--\n")) == [
        "src/app.py-1-import os\nsrc/app.py:2:config = load_config()",
        "src/cli.py-3-\nsrc/cli.py:4:config = load_config(path)",
    ]


async def test_grep_content_on_single_file_and_multiline(ctx: ToolContext, repo: Path) -> None:
    with pytest.raises(ToolError, match=r'the literal "\\n" is not allowed'):
        await invoke(grep, ctx, pattern=r"main\(\):\n\s+pass", path="src/cli.py", output_mode="content")
    output = await invoke(
        grep, ctx, pattern=r"main\(\):\n\s+pass", path="src/cli.py", output_mode="content", multiline=True
    )
    assert output == "src/cli.py:1:def main():\nsrc/cli.py:2:    pass"


async def test_grep_count_mode(ctx: ToolContext, repo: Path) -> None:
    output = await invoke(grep, ctx, pattern="config", output_mode="count")
    assert output == "src/app.py:2\nsrc/cli.py:1\nweb/app.ts:1\nFound 4 matches across 3 files"


async def test_grep_glob_and_type_filters(ctx: ToolContext, repo: Path) -> None:
    assert await invoke(grep, ctx, pattern="onfig", glob="*.{ts,tsx}") == "web/view.tsx\nweb/app.ts"
    assert await invoke(grep, ctx, pattern="onfig", glob="*.tsx, *.py") == (
        "web/view.tsx\n.hidden/tool.py\nsrc/cli.py\nsrc/generated.py\nsrc/app.py"
    )
    assert await invoke(grep, ctx, pattern="onfig", type="ts") == "web/view.tsx\nweb/app.ts"
    with pytest.raises(ToolError, match="unrecognized file type"):
        await invoke(grep, ctx, pattern="x", type="nosuchtype")


def test_split_globs_keeps_braces_together() -> None:
    assert split_globs("*.{ts,tsx}, *.py  src/**") == ["*.{ts,tsx}", "*.py", "src/**"]
    assert split_globs("") == []


async def test_grep_pagination(ctx: ToolContext, tmp_path: Path) -> None:
    put(tmp_path, {"a.txt": "".join(f"hit {i}\n" for i in range(1, 8))})
    page = await invoke(grep, ctx, pattern="hit", output_mode="content", head_limit=3, offset=2)
    assert page.startswith("a.txt:3:hit 3\na.txt:4:hit 4\na.txt:5:hit 5\n[Showing results 3-5")
    assert "offset=5" in page
    last = await invoke(grep, ctx, pattern="hit", output_mode="content", head_limit=3, offset=5)
    assert last == "a.txt:6:hit 6\na.txt:7:hit 7"
    # head_limit=0 已被禁止，防止单次调用打爆上下文
    with pytest.raises(ValueError):
        await invoke(grep, ctx, pattern="hit", output_mode="content", head_limit=0)
    with pytest.raises(ToolError, match="offset 9 is beyond the 7 results"):
        await invoke(grep, ctx, pattern="hit", output_mode="content", offset=9)


async def test_grep_files_pagination(ctx: ToolContext, tmp_path: Path) -> None:
    put(tmp_path, {f"f{i}.txt": "hit" for i in range(5)})
    out = await invoke(grep, ctx, pattern="hit", head_limit=2, offset=1)
    assert out.startswith("f3.txt\nf2.txt\n[Showing results 2-3 of 5.")
    assert "offset=3" in out


async def test_grep_truncates_long_lines(ctx: ToolContext, tmp_path: Path) -> None:
    put(tmp_path, {"min.js": "x" * 700 + "needle\n"})
    output = await invoke(grep, ctx, pattern="needle", output_mode="content")
    assert output == f"min.js:1:{'x' * 500}… [line truncated]"


async def test_grep_errors(ctx: ToolContext, repo: Path) -> None:
    assert await invoke(grep, ctx, pattern="zzz_nothing") == "No matches found"
    with pytest.raises(ToolError, match="regex parse error"):
        await invoke(grep, ctx, pattern="a(")
    with pytest.raises(ToolError, match="File not found: nope"):
        await invoke(grep, ctx, pattern="x", path="nope")


@pytest.mark.skipif(sys.platform == "win32", reason="chmod(0) does not restrict NTFS reads on Windows")
async def test_grep_partial_failure_keeps_results(ctx: ToolContext, tmp_path: Path) -> None:
    put(tmp_path, {"ok.txt": "secret\n", "locked.txt": "secret\n"})
    (tmp_path / "locked.txt").chmod(0)
    try:
        output = await invoke(grep, ctx, pattern="secret")
    finally:
        (tmp_path / "locked.txt").chmod(0o644)
    lines = output.splitlines()
    assert lines[0] == "ok.txt" and "locked.txt" in lines[1] and "Permission denied" in lines[1]


async def test_search_timeout(ctx: ToolContext, repo: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(_ripgrep, "SEARCH_TIMEOUT", 1e-9)
    with pytest.raises(ToolTimeoutError, match="Narrow the path"):
        await invoke(grep, ctx, pattern="config")


async def test_missing_ripgrep(tmp_path: Path) -> None:
    # 系统目录中没有 rg，也没有追加 bundled 链接的目录。
    env = LocalEnvironment(tmp_path, env={"PATH": "/usr/bin:/bin"})
    bare = ToolContext("agent", TaskRegistry(), FileReadState(), env)
    with pytest.raises(ToolError, match=r"ripgrep \(rg\) is not available in this environment"):
        await invoke(glob, bare, pattern="*")


# 类型化输出与展示


async def test_grep_outputs_are_discriminated_by_mode(ctx: ToolContext, repo: Path) -> None:
    files = await invoke_output(grep, ctx, pattern="config", head_limit=1)
    assert isinstance(files, GrepFilesOutput) and (files.paths, files.total) == (["web/app.ts"], 3)
    assert grep.result_summary(files) == "3 files"
    counts = await invoke_output(grep, ctx, pattern="config", output_mode="count")
    assert isinstance(counts, GrepCountOutput) and grep.result_summary(counts) == "4 matches in 3 files"
    content = await invoke_output(grep, ctx, pattern="load_config", path="src", output_mode="content")
    assert isinstance(content, GrepContentOutput)
    assert sorted(content.lines, key=lambda line: line.path) == [
        GrepLine(path="src/app.py", line=2, text="config = load_config()", is_match=True),
        GrepLine(path="src/cli.py", line=4, text="config = load_config(path)", is_match=True),
    ]
    # 本页内容不因渲染模型文本而改变。
    grep.to_content(files)
    assert grep.output_adapter.validate_python(grep.metadata(files)).paths == ["web/app.ts"]
    assert grep.output_adapter.validate_python(grep.metadata(content)) == content


def test_search_displays(tmp_path: Path) -> None:
    assert grep.display(GrepArgs(pattern="TODO"), tmp_path) == ToolDisplay(title="Grep", summary='"TODO"')
    args = GrepArgs.model_validate({"pattern": "x", "path": str(tmp_path / "src"), "output_mode": "count"})
    assert grep.display(args, tmp_path).summary == '"x" in src (count)'
    assert glob.display(GlobArgs(pattern="*.py", path="web"), tmp_path).summary == "*.py in web"


async def test_grep_dash_prefixed_filename_does_not_inject_options(tmp_path: Path, tool_env: dict[str, str]) -> None:
    (tmp_path / "-foo.txt").write_text("needle\n")
    local = ToolContext("agent", TaskRegistry(), FileReadState(), LocalEnvironment(tmp_path, env=tool_env))
    output = await invoke(grep, local, pattern="needle", path="-foo.txt", output_mode="content")
    assert output == "-foo.txt:1:needle"


async def test_grep_count_single_file_includes_filename(ctx: ToolContext, repo: Path) -> None:
    counts = await invoke_output(grep, ctx, pattern="load_config", path="src/app.py", output_mode="count")
    assert isinstance(counts, GrepCountOutput)
    assert [(c.path, c.count) for c in counts.counts] == [("src/app.py", 1)]


@pytest.mark.skipif(not symlinks_supported(), reason="Windows host lacks symlink privilege")
async def test_search_root_symlink_to_dir_and_file(ctx: ToolContext, repo: Path) -> None:
    (repo / "link_dir").symlink_to("src", target_is_directory=True)
    (repo / "link_file").symlink_to(Path("src") / "app.py")
    files = await invoke_output(grep, ctx, pattern="load_config", path="link_dir")
    assert isinstance(files, GrepFilesOutput) and set(files.paths) == {"link_dir/app.py", "link_dir/cli.py"}
    with pytest.raises(ToolError, match="Not a directory: link_file"):
        await invoke(glob, ctx, pattern="*", path="link_file")


@pytest.mark.skipif(sys.platform == "win32", reason="chmod(0) does not restrict NTFS directory traversal on Windows")
async def test_glob_surfaces_stderr_warning(ctx: ToolContext, tmp_path: Path) -> None:
    put(tmp_path, {"ok.txt": "x\n", "locked_dir/a.txt": "x\n"})
    (tmp_path / "locked_dir").chmod(0)
    try:
        output = await invoke_output(glob, ctx, pattern="*.txt")
        assert isinstance(output, GlobOutput)
        assert output.paths == ["ok.txt"]
        assert output.warning is not None
        assert output.warning in glob.to_content(output)
    finally:
        (tmp_path / "locked_dir").chmod(0o755)
