"""项目指令与环境信息 source：收集顺序、git 边界、缺失文件、只读取一次、装配条件和内置定义。"""

import subprocess
from collections.abc import AsyncIterator
from pathlib import Path

import pytest

from ello_agent import DirectoryLibrary
from ello_agent.context import ContextBuildRequest, EnvironmentInfoSource, ProjectInstructionsSource
from ello_agent.environment import LocalEnvironment
from ello_agent.messages import JsonObject
from ello_agent.models import ScriptInfo
from tests.support import make_agent

REQUEST = ContextBuildRequest(0)


async def texts(source: ProjectInstructionsSource | EnvironmentInfoSource) -> list[str]:
    """source 贡献的系统指令文本。"""
    return [part for part in await source.contribute(REQUEST) if isinstance(part, str)]


def instructions(path: Path, body: str) -> str:
    """一个项目指令文件的期望包裹格式。"""
    return f'<project-instructions path="{path}">\n{body}\n</project-instructions>'


@pytest.fixture
def repo(tmp_path: Path) -> Path:
    """repo/ 是 git 根目录，外层 tmp_path 也有 AGENTS.md（不应被读取）。"""
    root = tmp_path / "repo"
    (root / ".git").mkdir(parents=True)
    (root / "pkg/sub").mkdir(parents=True)
    (tmp_path / "AGENTS.md").write_text("outside the repo")
    (root / "AGENTS.md").write_text("root rules\n")
    (root / "pkg/sub/AGENTS.md").write_text("sub rules")
    return root


async def test_collects_user_then_git_root_to_cwd(repo: Path, tmp_path: Path) -> None:
    user_dir = tmp_path / "user"
    user_dir.mkdir()
    (user_dir / "AGENTS.md").write_text("user rules")
    source = ProjectInstructionsSource(LocalEnvironment(repo / "pkg/sub"), DirectoryLibrary(user_dir))
    assert await texts(source) == [
        instructions(user_dir / "AGENTS.md", "user rules"),
        instructions(repo / "AGENTS.md", "root rules"),
        instructions(repo / "pkg/sub/AGENTS.md", "sub rules"),
    ]


async def test_missing_files_and_user_dir_are_skipped(repo: Path, tmp_path: Path) -> None:
    expected = [instructions(repo / "AGENTS.md", "root rules")]
    assert (
        await texts(
            ProjectInstructionsSource(LocalEnvironment(repo / "pkg"), DirectoryLibrary(tmp_path / "no-user-dir"))
        )
        == expected
    )
    assert await texts(ProjectInstructionsSource(LocalEnvironment(repo / "pkg"), None)) == expected


async def test_outside_git_only_the_working_directory_is_read(tmp_path: Path) -> None:
    (tmp_path / "project").mkdir()
    (tmp_path / "AGENTS.md").write_text("parent")
    (tmp_path / "project/AGENTS.md").write_text("here")
    source = ProjectInstructionsSource(LocalEnvironment(tmp_path / "project"), None)
    assert await texts(source) == [instructions(tmp_path / "project/AGENTS.md", "here")]


async def test_instructions_are_read_only_once(repo: Path) -> None:
    source = ProjectInstructionsSource(LocalEnvironment(repo), None)
    first = await texts(source)
    (repo / "AGENTS.md").write_text("changed")
    (repo / "ELLO.md").write_text("added later")
    assert await texts(source) == first


async def test_agents_md_then_ello_md_in_each_directory(repo: Path, tmp_path: Path) -> None:
    user_dir = tmp_path / "user"
    user_dir.mkdir()
    (user_dir / "AGENTS.md").write_text("user shared")
    (user_dir / "ELLO.md").write_text("user ello")
    (repo / "ELLO.md").write_text("root ello")
    (repo / "pkg/ELLO.md").write_text("pkg ello only")
    source = ProjectInstructionsSource(LocalEnvironment(repo / "pkg/sub"), DirectoryLibrary(user_dir))
    assert await texts(source) == [
        instructions(user_dir / "AGENTS.md", "user shared"),
        instructions(user_dir / "ELLO.md", "user ello"),
        instructions(repo / "AGENTS.md", "root rules"),
        instructions(repo / "ELLO.md", "root ello"),
        instructions(repo / "pkg/ELLO.md", "pkg ello only"),
        instructions(repo / "pkg/sub/AGENTS.md", "sub rules"),
    ]


async def test_ello_md_identical_to_agents_md_appears_once(repo: Path) -> None:
    (repo / "pkg/sub/ELLO.md").symlink_to(repo / "pkg/sub/AGENTS.md")
    (repo / "ELLO.md").write_text("\n  root rules  \n")
    source = ProjectInstructionsSource(LocalEnvironment(repo / "pkg/sub"), None)
    assert await texts(source) == [
        instructions(repo / "AGENTS.md", "root rules"),
        instructions(repo / "pkg/sub/AGENTS.md", "sub rules"),
    ]


async def test_blank_files_are_skipped(repo: Path) -> None:
    (repo / "AGENTS.md").write_text("  \n\n")
    (repo / "ELLO.md").write_text("root ello")
    (repo / "pkg/sub/ELLO.md").write_text("\n")
    source = ProjectInstructionsSource(LocalEnvironment(repo / "pkg/sub"), None)
    assert await texts(source) == [
        instructions(repo / "ELLO.md", "root ello"),
        instructions(repo / "pkg/sub/AGENTS.md", "sub rules"),
    ]


async def test_other_instruction_file_names_are_not_read(repo: Path, tmp_path: Path) -> None:
    (tmp_path / "ELLO.md").write_text("outside the repo")
    (repo / ".ello").mkdir()
    (repo / ".ello/ELLO.md").write_text("dot ello")
    (repo / ".ello/instructions.md").write_text("dot instructions")
    (repo / "CLAUDE.md").write_text("claude")
    source = ProjectInstructionsSource(LocalEnvironment(repo), None)
    assert await texts(source) == [instructions(repo / "AGENTS.md", "root rules")]


async def test_unreadable_instruction_file_fails_the_first_build(repo: Path) -> None:
    (repo / "ELLO.md").mkdir()
    with pytest.raises(IsADirectoryError):
        await texts(ProjectInstructionsSource(LocalEnvironment(repo), None))


async def test_environment_info(repo: Path, tmp_path: Path) -> None:
    uname = subprocess.run(["uname", "-sr"], capture_output=True, text=True).stdout.strip()
    [info] = await texts(EnvironmentInfoSource(LocalEnvironment(repo / "pkg")))
    assert f"Working directory: {repo / 'pkg'}" in info and f"Platform: {uname}" in info
    assert "Is a git repository: yes" in info and "Today's date: 20" in info
    (tmp_path / "plain").mkdir()
    [plain] = await texts(EnvironmentInfoSource(LocalEnvironment(tmp_path / "plain")))
    assert "Is a git repository: no" in plain


async def test_agent_assembles_sources_only_with_environment(repo: Path) -> None:
    systems: list[str] = []

    async def model(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[str]:
        systems.append(info.params.get("instructions", ""))
        yield "ok"

    await make_agent(model, prompt="base prompt", environment=LocalEnvironment(repo)).run("hi")
    await make_agent(model, prompt="base prompt").run("hi")
    with_env, without = systems
    assert with_env.index("base prompt") < with_env.index("root rules") < with_env.index("<environment>")
    assert without == "base prompt"


def test_builtin_coder_definition_selects_its_builtin_tools(tmp_path: Path) -> None:
    from ello.agents import AgentCatalog

    catalog = AgentCatalog(tmp_path)
    d = catalog.load("coder")
    assert d.model == "primary" and "coding agent" in d.prompt
    assert set(d.tools or ()) == set(
        "read write edit grep glob bash bash_output task_status task_wait task_cancel skill memory_read".split()
    )
    with pytest.raises(FileNotFoundError):
        catalog.load("missing")


async def test_environment_info_falls_back_when_uname_fails(tmp_path: Path) -> None:
    from ello_agent.context import ContextBuildRequest, EnvironmentInfoSource

    class BrokenCommands:
        async def run(self, command: str, *, timeout: float | None = None) -> object:
            raise TimeoutError("uname timed out")

    class FakeEnv:
        cwd = tmp_path
        commands = BrokenCommands()

        class files:
            @staticmethod
            async def exists(path: Path) -> bool:
                return False

    [info] = await EnvironmentInfoSource(FakeEnv()).contribute(ContextBuildRequest(0))  # type: ignore[arg-type]
    assert isinstance(info, str) and "Platform: unknown" in info
