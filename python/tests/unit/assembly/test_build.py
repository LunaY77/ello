"""装配根：Paths、build、按生效配置缓存的 runtime_for、执行环境与日志。"""

import json
import re
import subprocess
import sys
import sysconfig
from collections.abc import AsyncIterator, Iterator
from pathlib import Path

import pytest
from loguru import logger

from ello.assembly import Assembly, Paths, build
from ello_agent import AgentRuntime, DirectoryLibrary
from ello_agent.environment import LocalEnvironment
from ello_agent.errors import ModelConfigError
from ello_agent.session import HeaderRecord, JsonlSessionStore, Session
from tests.support import agent_of, write_skill

USER_CONFIG = """
[models.roles]
primary = "flash"

[models.profiles.flash]
base_url="https://example.invalid/v1"
api_model = "flash-model"

[models.profiles.pro]
base_url="https://example.invalid/v1"
api_model = "pro-model"
"""


@pytest.fixture(autouse=True)
def _restore_logging() -> Iterator[None]:
    """build 会替换全部 Loguru handler；测试结束后恢复默认的 stderr handler。"""
    yield
    logger.remove()
    logger.add(sys.stderr)


@pytest.fixture(autouse=True)
async def _close_assemblies(monkeypatch: pytest.MonkeyPatch) -> AsyncIterator[None]:
    """测试结束后关闭本模块构造的全部 Assembly：导出并关闭开启的 trace 管线。"""
    built: list[Assembly] = []
    original = build

    def tracking(paths: Paths) -> Assembly:
        built.append(assembly := original(paths))
        return assembly

    monkeypatch.setitem(globals(), "build", tracking)
    yield
    for assembly in built:
        await assembly.close()


@pytest.fixture
def paths(tmp_path: Path) -> Paths:
    """只含一份明文 api_key 用户配置的 ELLO_HOME。"""
    home = tmp_path / "home"
    home.mkdir()
    (home / "config.toml").write_text(USER_CONFIG)
    (home / "config.toml").chmod(0o600)
    return Paths(home)


def project(root: Path, config: str | None = None, *, git: bool = False) -> Path:
    """一个执行目录；可选 `.git` 与项目层配置。"""
    root.mkdir(parents=True)
    if git:
        (root / ".git").mkdir()
    if config is not None:
        (root / ".ello").mkdir()
        (root / ".ello/config.toml").write_text(config)
    return root


async def model_name(runtime: AgentRuntime, ref: str = "primary") -> str:
    """runtime 解析出的 provider 模型名（按档案的 api_model）。"""
    return (await runtime.model_resolver.resolve(ref)).name


# Paths


def test_paths_layout_and_environment(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    paths = Paths(tmp_path)
    assert (paths.config, paths.sessions, paths.logs, paths.run) == (
        tmp_path / "config.toml",
        tmp_path / "sessions",
        tmp_path / "logs",
        tmp_path / "run",
    )
    assert Paths.from_env({"ELLO_HOME": "/srv/ello"}).home == Path("/srv/ello")
    monkeypatch.setenv("HOME", str(tmp_path))
    assert Paths.from_env({}).home == tmp_path / ".ello"


# build


async def test_build_assembles_deps_that_create_a_session(paths: Paths, tmp_path: Path) -> None:
    assembly = build(paths)
    assert (assembly.paths, assembly.config.models.roles.primary) == (paths, "flash")
    work = project(tmp_path / "work")
    async with await Session.create(assembly.deps, cwd=work, agent="coder") as session:
        assert session.definition.name == "coder"
    [header] = await assembly.deps.store.read(session.id)
    assert isinstance(header, HeaderRecord) and header.data.cwd == str(work)
    assert next(paths.sessions.rglob("*.jsonl")).name.endswith(f"-{session.id}.jsonl")
    assert assembly.deps.store is assembly.sessions and isinstance(assembly.sessions, JsonlSessionStore)
    assert (await assembly.sessions.get_session(session.id)).cwd == str(work)
    await assembly.close()


def test_build_without_user_config(tmp_path: Path) -> None:
    with pytest.raises(ModelConfigError):
        build(Paths(tmp_path / "empty"))


def test_invalid_user_config_names_the_file(paths: Paths) -> None:
    paths.config.write_text("primary_model = ")
    with pytest.raises(ValueError, match=f"^{re.escape(str(paths.config))}:"):
        build(paths)
    paths.config.write_text('primary_model = "missing"')
    with pytest.raises(ValueError, match=f"^{re.escape(str(paths.config))}:"):
        build(paths)


def test_unwritable_home_is_an_os_error(tmp_path: Path) -> None:
    (tmp_path / "home").write_text("not a directory")
    with pytest.raises(OSError):
        build(Paths(tmp_path / "home"))


# runtime_for


async def runtime_at(assembly: Assembly, cwd: Path) -> AgentRuntime:
    """该执行目录的 runtime。"""
    return await assembly.runtime_for(LocalEnvironment(cwd))


async def test_same_effective_config_shares_one_runtime(paths: Paths, tmp_path: Path) -> None:
    assembly = build(paths)
    plain = await runtime_at(assembly, project(tmp_path / "plain"))
    empty = await runtime_at(assembly, project(tmp_path / "empty", ""))
    assert plain is empty
    assert isinstance(plain.library, DirectoryLibrary) and plain.library.root == paths.home


async def test_project_cannot_override_user_models(paths: Paths, tmp_path: Path) -> None:
    assembly = build(paths)
    for i, config in enumerate(('primary_model="pro"', "broken config")):
        work = project(tmp_path / str(i), config, git=True)
        assert await model_name(await runtime_at(assembly, work)) == "flash-model"


# 执行环境


async def test_local_environment_appends_only_bundled_rg_to_path(
    paths: Paths, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setenv("PATH", "/usr/bin:/bin")
    build(paths)
    assembly = build(paths)
    environment = assembly.deps.environment(project(tmp_path / "work"))
    result = await environment.commands.run("echo $PATH; command -v rg; command -v python python3 pytest")
    path, rg, *others = result.stdout.splitlines()
    assert path == f"/usr/bin:/bin:{paths.run / 'bin'}"
    assert rg == str(paths.run / "bin/rg") and (paths.run / "bin/rg").is_symlink()
    assert not any(line.startswith(sysconfig.get_path("scripts")) for line in others)


# 日志


def test_library_logging_is_disabled_until_build(paths: Paths) -> None:
    """库内 warning（配置权限提示）：build 之前不输出；build 先初始化日志再读配置，因此两次加载均写入日志文件。"""
    paths.config.chmod(0o644)
    paths.run.mkdir()
    (paths.run / "api.token").write_text("")
    (paths.home / "models.json").write_text('{"api_key":""}')
    script = (
        "import sys\n"
        "from pathlib import Path\n"
        "from loguru import logger\n"
        "from ello.assembly import Paths, build\n"
        "from ello.config import ElloConfig\n"
        "paths = Paths(Path(sys.argv[1]))\n"
        "ElloConfig.load(paths.config)\n"
        "print('built', file=sys.stderr)\n"
        "build(paths)\n"
        "ElloConfig.load(paths.config)\n"
        "logger.complete()\n"
    )
    result = subprocess.run([sys.executable, "-c", script, str(paths.home)], capture_output=True, text=True, check=True)
    before, _ = result.stderr.split("built\n")
    assert "chmod 600" not in before
    records = [json.loads(line)["record"] for line in (paths.logs / "ello.log").read_text().splitlines()]
    assert len(records) == 2
    assert all("chmod 600" in r["message"] and r["name"] == "ello.core.settings" for r in records)


# 会话级 source


async def system_prompt(session: Session) -> str:
    """Agent 下一次模型请求的系统指令（只组装上下文，不调用模型）。"""
    messages = await agent_of(session).context.build()
    return "\n".join(m.text for m in messages if m.role == "system")


async def test_skill_catalog_follows_the_skill_tool_on_create_and_resume(paths: Paths, tmp_path: Path) -> None:
    work = project(tmp_path / "work", git=True)
    write_skill(paths.home / "skills", "review", "Review code.")
    plain = paths.home / "agents/plain.md"
    plain.parent.mkdir(exist_ok=True)
    plain.write_text("---\nname: plain\ndescription: 测试\ntools: [read]\n---\nNo skills here.\n")
    assembly = build(paths)

    async with await Session.create(assembly.deps, cwd=work, agent="coder") as with_skill:
        created = await system_prompt(with_skill)
    async with await Session.create(assembly.deps, cwd=work, agent="plain") as without:
        assert "<available-skills>" not in await system_prompt(without)
    write_skill(work / ".ello/skills", "deploy", "Deploy it.")
    async with await Session.resume(assembly.deps, with_skill.id) as resumed:
        after_resume = await system_prompt(resumed)

    assert "<available-skills>" in created and "- review: Review code." in created and "- deploy:" not in created
    assert "- deploy: Deploy it.\n- review: Review code." in after_resume


async def test_memory_index_follows_memory_read_and_the_enabled_switch(paths: Paths, tmp_path: Path) -> None:
    work = project(tmp_path / "work", git=True)
    plain = paths.home / "agents/plain.md"
    plain.parent.mkdir(exist_ok=True)
    plain.write_text("---\nname: plain\ndescription: 测试\ntools: [read]\n---\nNo memory here.\n")
    assembly = build(paths)

    assert assembly.memory is not None
    assert assembly.memory.store.root == paths.home / "memory"
    async with await Session.create(assembly.deps, cwd=work, agent="coder") as with_memory:
        assert "<memory>\n" in await system_prompt(with_memory)
    async with await Session.create(assembly.deps, cwd=work, agent="plain") as without:
        assert "<memory>" not in await system_prompt(without)

    (paths.home / "config.toml").write_text(USER_CONFIG + "\n[memory]\nenabled = false\n")
    disabled = build(paths)
    assert disabled.memory is None
    async with await Session.create(disabled.deps, cwd=work, agent="coder") as off:
        assert "<memory>" not in await system_prompt(off)


async def test_memory_is_not_allowed_in_project_config(paths: Paths, tmp_path: Path) -> None:
    assembly = build(paths)
    work = project(tmp_path / "work", "[memory]\nenabled = false\n", git=True)
    assert (await (await runtime_at(assembly, work)).model_resolver.resolve("primary")).name == "flash-model"
    assert assembly.memory is not None


async def test_assembly_propagates_web_search_config_and_ello_tool_registration(paths: Paths, tmp_path: Path) -> None:
    (paths.home / "config.toml").write_text(
        USER_CONFIG
        + '\n[web_search]\nenabled = true\ntimeout_seconds = 18.0\nfallback_order = ["deepseek", "google"]\n',
        encoding="utf-8",
    )
    assembly = build(paths)
    work = project(tmp_path / "work")
    runtime = await runtime_at(assembly, work)
    assert runtime.web_search.timeout_seconds == 18.0
    assert runtime.web_search.fallback_order == ("deepseek", "google")

    ello_def = assembly.agents.load("ello")
    assert ello_def.tools is not None and "web_search" in ello_def.tools

    researcher = paths.home / "agents/researcher.md"
    researcher.parent.mkdir(exist_ok=True)
    researcher.write_text("---\nname: researcher\ndescription: 联网研究助手\n---\n使用 web_search。\n")
    rebuilt = build(paths)
    async with await Session.create(rebuilt.deps, cwd=work, agent="researcher") as session:
        agent = agent_of(session)
        assert "web_search" in agent.tools.names()
        assert agent._loop._scheduler._context.web_search == rebuilt.config.web_search
