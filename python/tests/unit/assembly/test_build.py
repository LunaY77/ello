"""装配根：Paths、build、按生效配置缓存的 runtime_for、本机 profile 的 Environment 与日志。"""

import json
import os
import re
import sqlite3
import subprocess
import sys
import sysconfig
from collections.abc import AsyncIterator, Iterator
from dataclasses import replace
from pathlib import Path

import pytest
from loguru import logger

from ello.assembly import LOCAL, Assembly, Paths, Profile, build
from ello.runtime import QueuedInput
from ello.store import FileInputQueue
from ello.store.sql import SqlSessionStore, sql_stores
from ello_agent import AgentRuntime, DirectoryLibrary
from ello_agent.environment import LocalEnvironment
from ello_agent.models import ResolvedModel
from ello_agent.session import HeaderRecord, JsonlSessionStore, Session
from tests.support import agent_of, write_skill

USER_CONFIG = """
primary_model = "flash"

[models.flash]
protocol = "anthropic"
api_model = "flash-model"
api_key = "plain-secret"

[models.pro]
protocol = "anthropic"
api_model = "pro-model"
api_key = "plain-secret"
"""


@pytest.fixture(autouse=True)
def _restore_logging() -> Iterator[None]:
    """build 会替换全部 Loguru handler；测试结束后恢复默认的 stderr handler。"""
    yield
    logger.remove()
    logger.add(sys.stderr)


@pytest.fixture(autouse=True)
async def _close_assemblies(monkeypatch: pytest.MonkeyPatch) -> AsyncIterator[None]:
    """测试结束后关闭本模块构造的全部 Assembly：未关闭的数据库连接会在之后的测试中被回收并告警。"""
    built: list[Assembly] = []
    original = build

    def tracking(profile: Profile, paths: Paths) -> Assembly:
        built.append(assembly := original(profile, paths))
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


def model_name(runtime: AgentRuntime, ref: str = "primary") -> str:
    """runtime 解析出的 provider 模型名（去掉 LiteLLM 的 provider 前缀）。"""
    return runtime.model_resolver.resolve(ref).name.split("/", 1)[1]


# Paths


def test_paths_layout_and_environment(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    paths = Paths(tmp_path)
    assert (paths.config, paths.sessions, paths.state, paths.logs, paths.run) == (
        tmp_path / "config.toml",
        tmp_path / "sessions",
        tmp_path / "state",
        tmp_path / "logs",
        tmp_path / "run",
    )
    assert Paths.from_env({"ELLO_HOME": "/srv/ello"}).home == Path("/srv/ello")
    monkeypatch.setenv("HOME", str(tmp_path))
    assert Paths.from_env({}).home == tmp_path / ".ello"


# build


async def test_build_assembles_deps_that_create_a_session(paths: Paths, tmp_path: Path) -> None:
    assembly = build(LOCAL, paths)
    assert (assembly.profile, assembly.paths, assembly.config.primary_model) == (LOCAL, paths, "flash")
    work = project(tmp_path / "work")
    async with await Session.create(assembly.deps, cwd=work, agent=LOCAL.default_agent) as session:
        assert session.definition.name == "ello"
    [header] = await assembly.deps.store.read(session.id)
    assert isinstance(header, HeaderRecord) and header.data.cwd == str(work)
    assert next(paths.sessions.rglob("*.jsonl")).name.endswith(f"-{session.id}.jsonl")
    assert assembly.deps.store is assembly.stores.sessions
    assert (await assembly.stores.sessions.get_session(session.id)).cwd == str(work)
    await assembly.close()


async def test_the_local_profile_stores_files_and_no_database(paths: Paths, tmp_path: Path) -> None:
    assembly = build(LOCAL, paths)
    assert isinstance(assembly.stores.sessions, JsonlSessionStore)
    assert isinstance(assembly.stores.queue, FileInputQueue)
    work = project(tmp_path / "work")
    async with await Session.create(assembly.deps, cwd=work, agent=LOCAL.default_agent) as session:
        pass
    await assembly.stores.queue.enqueue(session.id, QueuedInput(id="a", kind="steer", content="hi"))
    assert list((paths.state / "queue").iterdir()) == [paths.state / "queue" / f"{session.id}.json"]
    assert not list(paths.home.rglob("*.sqlite"))
    await assembly.close()


def test_a_profile_can_choose_the_sql_store(paths: Paths) -> None:
    profile = replace(LOCAL, name="sql", stores=lambda p: sql_stores(p.state / "sessions.sqlite"))
    assembly = build(profile, paths)
    assert isinstance(assembly.stores.sessions, SqlSessionStore)
    with sqlite3.connect(paths.state / "sessions.sqlite") as connection:
        assert connection.execute("SELECT version_num FROM alembic_version").fetchone() == ("0001",)
    with sqlite3.connect(paths.state / "sessions.sqlite") as connection:
        connection.execute("UPDATE alembic_version SET version_num = '9999'")
    with pytest.raises(ValueError, match=f"^{re.escape(str(paths.state / 'sessions.sqlite'))}: database revision 9999"):
        build(profile, paths)


def test_build_without_user_config(tmp_path: Path) -> None:
    assembly = build(LOCAL, Paths(tmp_path / "empty"))
    assert assembly.config.models == {}


def test_invalid_user_config_names_the_file(paths: Paths) -> None:
    paths.config.write_text("primary_model = ")
    with pytest.raises(ValueError, match=f"^Invalid {re.escape(str(paths.config))}:"):
        build(LOCAL, paths)
    paths.config.write_text('primary_model = "missing"')
    with pytest.raises(ValueError, match=f"^Invalid {re.escape(str(paths.config))}:"):
        build(LOCAL, paths)


def test_unwritable_home_is_an_os_error(tmp_path: Path) -> None:
    (tmp_path / "home").write_text("not a directory")
    with pytest.raises(OSError):
        build(LOCAL, Paths(tmp_path / "home"))


# runtime_for


async def runtime_at(assembly: Assembly, cwd: Path) -> AgentRuntime:
    """该执行目录的 runtime。"""
    return await assembly.runtime_for(LocalEnvironment(cwd))


async def test_same_effective_config_shares_one_runtime(paths: Paths, tmp_path: Path) -> None:
    assembly = build(LOCAL, paths)
    plain = await runtime_at(assembly, project(tmp_path / "plain"))
    empty = await runtime_at(assembly, project(tmp_path / "empty", ""))
    assert plain is empty
    assert isinstance(plain.library, DirectoryLibrary) and plain.library.root == paths.home


async def test_project_layers_get_their_own_runtime_with_shared_resources(paths: Paths, tmp_path: Path) -> None:
    assembly = build(LOCAL, paths)
    base = await runtime_at(assembly, project(tmp_path / "plain"))
    layer = 'primary_model = "pro"\n[context]\nkeep_recent_tokens = 7'
    pro = await runtime_at(assembly, project(tmp_path / "pro", layer))
    assert pro is not base and pro.task_registry is base.task_registry
    assert (model_name(base), model_name(pro)) == ("flash-model", "pro-model")
    assert pro.compaction.keep_recent_tokens == 7
    assert pro.compaction.compact_buffer_tokens == base.compaction.compact_buffer_tokens
    resolved: ResolvedModel = pro.model_resolver.resolve("flash")
    assert resolved is base.model_resolver.resolve("primary")


async def test_project_config_is_read_from_the_git_root(paths: Paths, tmp_path: Path) -> None:
    assembly = build(LOCAL, paths)
    repo = project(tmp_path / "repo", 'primary_model = "pro"', git=True)
    (repo / "pkg/sub").mkdir(parents=True)
    (repo / "pkg/.ello").mkdir()
    (repo / "pkg/.ello/config.toml").write_text("ignored = true")
    assert model_name(await runtime_at(assembly, repo / "pkg/sub")) == "pro-model"
    assert model_name(await runtime_at(assembly, repo / "pkg")) == "pro-model"


async def test_project_config_is_reread_for_each_session(paths: Paths, tmp_path: Path) -> None:
    assembly = build(LOCAL, paths)
    work = project(tmp_path / "work", 'primary_model = "pro"')
    assert model_name(await runtime_at(assembly, work)) == "pro-model"
    (work / ".ello/config.toml").write_text('primary_model = "flash"')
    assert model_name(await runtime_at(assembly, work)) == "flash-model"


@pytest.mark.parametrize(
    ("text", "detail"),
    [
        ('[models.x]\nprotocol = "openai"\napi_model = "m"', "models"),
        ('api_key = "stolen"', "api_key"),
        ("unknown = 1", "unknown"),
        ('primary_model = "missing"', "missing"),
    ],
)
async def test_invalid_project_config_is_rejected(paths: Paths, tmp_path: Path, text: str, detail: str) -> None:
    assembly = build(LOCAL, paths)
    work = project(tmp_path / "work", text)
    origin = re.escape(str(work / ".ello/config.toml"))
    with pytest.raises(ValueError, match=f"^Invalid {origin}:") as info:
        await runtime_at(assembly, work)
    assert detail in str(info.value)


async def test_unreadable_project_config_propagates(paths: Paths, tmp_path: Path) -> None:
    if os.geteuid() == 0:
        pytest.skip("root can read any file")
    assembly = build(LOCAL, paths)
    work = project(tmp_path / "work", 'primary_model = "pro"')
    (work / ".ello/config.toml").chmod(0)
    with pytest.raises(PermissionError):
        await runtime_at(assembly, work)


# 本机 profile 的 Environment


async def test_local_environment_appends_only_bundled_rg_to_path(
    paths: Paths, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setenv("PATH", "/usr/bin:/bin")
    build(LOCAL, paths)
    assembly = build(LOCAL, paths)
    environment = assembly.deps.environment(project(tmp_path / "work"))
    result = await environment.commands.run("echo $PATH; command -v rg; command -v python python3 pytest")
    path, rg, *others = result.stdout.splitlines()
    assert path == f"/usr/bin:/bin:{paths.run / 'bin'}"
    assert rg == str(paths.run / "bin/rg") and (paths.run / "bin/rg").is_symlink()
    assert not any(line.startswith(sysconfig.get_path("scripts")) for line in others)


# 日志


def test_library_logging_is_disabled_until_build(paths: Paths) -> None:
    """库内 warning（配置权限提示）：build 之前不输出；build 读配置时经默认 stderr 输出；之后写入日志文件。"""
    paths.config.chmod(0o644)
    script = (
        "import sys\n"
        "from pathlib import Path\n"
        "from loguru import logger\n"
        "from ello.assembly import LOCAL, Paths, build\n"
        "from ello.config import ElloConfig\n"
        "paths = Paths(Path(sys.argv[1]))\n"
        "ElloConfig.load(paths.config)\n"
        "print('built', file=sys.stderr)\n"
        "build(LOCAL, paths)\n"
        "ElloConfig.load(paths.config)\n"
        "logger.complete()\n"
    )
    result = subprocess.run([sys.executable, "-c", script, str(paths.home)], capture_output=True, text=True, check=True)
    before, after = result.stderr.split("built\n")
    assert "chmod 600" not in before and after.count("chmod 600") == 1
    [record] = [json.loads(line)["record"] for line in (paths.logs / "ello.log").read_text().splitlines()]
    assert "chmod 600" in record["message"] and record["name"] == "ello.config.settings"


# 项目配置


async def test_an_invalid_project_config_rejects_create_without_writing(paths: Paths, tmp_path: Path) -> None:
    assembly = build(LOCAL, paths)
    work = project(tmp_path / "work", "[models.x]\nprotocol = 'openai'\napi_model = 'm'")
    with pytest.raises(ValueError, match="models") as caught:
        await Session.create(assembly.deps, cwd=work, agent=LOCAL.default_agent)
    assert str(caught.value).startswith(f"Invalid {work / '.ello/config.toml'}:")
    assert not paths.sessions.exists()
    await assembly.close()


async def test_an_invalid_project_config_rejects_resume_and_keeps_the_records(paths: Paths, tmp_path: Path) -> None:
    assembly = build(LOCAL, paths)
    work = project(tmp_path / "work", 'primary_model = "pro"')
    async with await Session.create(assembly.deps, cwd=work, agent=LOCAL.default_agent) as session:
        pass
    before = await assembly.deps.store.read(session.id)
    (work / ".ello/config.toml").write_text("unknown = 1")
    with pytest.raises(ValueError, match="unknown"):
        await Session.resume(assembly.deps, session.id)
    assert await assembly.deps.store.read(session.id) == before
    writer, _ = await assembly.deps.store.open(session.id)  # 锁已释放
    await writer.close()
    await assembly.close()


# 会话级 source


async def system_prompt(session: Session) -> str:
    """Agent 下一次模型请求的系统指令（只组装上下文，不调用模型）。"""
    messages = await agent_of(session).context.build()
    return "\n".join(m.text for m in messages if m.role == "system")


async def test_skill_catalog_follows_the_skill_tool_on_create_and_resume(paths: Paths, tmp_path: Path) -> None:
    assembly = build(LOCAL, paths)
    work = project(tmp_path / "work", git=True)
    write_skill(paths.home / "skills", "review", "Review code.")
    plain = tmp_path / "plain.md"
    plain.write_text("---\nname: plain\ntools: [read]\n---\nNo skills here.\n")

    async with await Session.create(assembly.deps, cwd=work, agent=LOCAL.default_agent) as with_skill:
        created = await system_prompt(with_skill)
    async with await Session.create(assembly.deps, cwd=work, agent=str(plain)) as without:
        assert "<available-skills>" not in await system_prompt(without)
    write_skill(work / ".ello/skills", "deploy", "Deploy it.")
    async with await Session.resume(assembly.deps, with_skill.id) as resumed:
        after_resume = await system_prompt(resumed)

    assert "<available-skills>" in created and "- review: Review code." in created and "- deploy:" not in created
    assert "- deploy: Deploy it.\n- review: Review code." in after_resume


async def test_memory_index_follows_memory_read_and_the_enabled_switch(paths: Paths, tmp_path: Path) -> None:
    assembly = build(LOCAL, paths)
    work = project(tmp_path / "work", git=True)
    plain = tmp_path / "plain.md"
    plain.write_text("---\nname: plain\ntools: [read]\n---\nNo memory here.\n")

    assert assembly.memory is not None and assembly.hooks == (assembly.memory,)
    assert assembly.memory.store.root == paths.home / "memory"
    async with await Session.create(assembly.deps, cwd=work, agent=LOCAL.default_agent) as with_memory:
        assert "<memory>\n" in await system_prompt(with_memory)
    async with await Session.create(assembly.deps, cwd=work, agent=str(plain)) as without:
        assert "<memory>" not in await system_prompt(without)

    (paths.home / "config.toml").write_text(USER_CONFIG + "\n[memory]\nenabled = false\n")
    disabled = build(LOCAL, paths)
    assert disabled.memory is None and disabled.hooks == ()
    async with await Session.create(disabled.deps, cwd=work, agent=LOCAL.default_agent) as off:
        assert "<memory>" not in await system_prompt(off)


async def test_memory_is_not_allowed_in_project_config(paths: Paths, tmp_path: Path) -> None:
    assembly = build(LOCAL, paths)
    work = project(tmp_path / "work", "[memory]\nenabled = false\n", git=True)
    with pytest.raises(ValueError, match="keys not allowed in project config: memory"):
        await assembly.config_for(LocalEnvironment(work))
