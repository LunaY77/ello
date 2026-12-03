"""验证配置来源、凭据、角色和文件快照。"""

import json
from pathlib import Path

import pytest

from ello.config import ElloConfig
from ello_agent.errors import ModelConfigError

CONFIG = """[models.roles]
primary="p"
[models.profiles.p]
base_url="http://example.invalid/v1"
api_model="upstream/id"
api_key_env="TEST_KEY"
"""


async def test_config_source(tmp_path: Path, monkeypatch: pytest.MonkeyPatch):
    path = tmp_path / "config.toml"
    path.write_text(CONFIG)
    (tmp_path / "models.json").write_text("not JSON")
    resolver = ElloConfig.load(path).models.resolver(tmp_path)
    monkeypatch.delenv("TEST_KEY", raising=False)
    with pytest.raises(ModelConfigError):
        await resolver.resolve("primary")
    monkeypatch.setenv("TEST_KEY", "test")
    model = await resolver.resolve("primary")
    assert model is await resolver.resolve("auxiliary") is await resolver.resolve("p")
    assert model.name == "upstream/id" and model.params["api_key"] == "test"
    with pytest.raises(ModelConfigError):
        await resolver.resolve("arbitrary/id")


@pytest.mark.parametrize(
    "extra",
    [
        'protocol="openai"',
        'endpoint="responses"',
        'reasoning_effort="off"',
        'reasoning_effort="bogus"',
        'api_key="private-value"',
    ],
)
def test_invalid_profile(tmp_path: Path, extra: str):
    path = tmp_path / "config.toml"
    path.write_text(CONFIG + extra)
    with pytest.raises(ValueError) as exc:
        ElloConfig.load(path)
    assert str(path) in str(exc.value) and "private-value" not in str(exc.value)


async def test_file_source(tmp_path: Path):
    source = ElloConfig.model_validate(
        {"models": {"source": "file", "profiles": {"bad": {}}, "roles": {"auxiliary": "b"}}}
    ).models
    resolver = source.resolver(tmp_path)
    path = tmp_path / "models.json"
    for data in (None, "oops", "{}"):
        if data:
            path.write_text(data)
        with pytest.raises(ModelConfigError):
            await resolver.resolve("primary")
    entry = {
        "id": "a",
        "name": "A",
        "context": 0,
        "output": 0,
        "images": False,
        "efforts": ["high", "medium", "low"],
        "unknown": 42,
    }
    catalog: dict[str, object] = {
        "default": "a",
        "api_key": "",
        "base_url": "http://example.invalid/v1",
        "models": [entry, {**entry, "id": "b", "efforts": ["low", "high"]}],
        "extra": {},
    }
    path.write_text(json.dumps(catalog))
    a = await resolver.resolve("primary")
    b = await resolver.resolve("auxiliary")
    assert a.params["reasoning_effort"] == "medium" and a.context_window is None and not a.image_input
    assert b.name == "b" and b.params["reasoning_effort"] == "high" and "max_output_tokens" not in b.params
    assert "reasoning_effort" not in b.with_params({"reasoning_effort": "xhigh"}).params
    catalog["models"] = [
        {**entry, "id": "m", "efforts": ["low", "medium", "high", "max", "ultra", "future-tier"]},
        {**entry, "id": "u", "efforts": ["max", "ultra"]},
    ]
    catalog["default"] = "m"
    path.write_text(json.dumps(catalog))
    resolved_m = await resolver.resolve("primary")
    resolved_u = await resolver.resolve("u")
    assert resolved_m.params["reasoning_effort"] == "medium"
    assert resolved_m.efforts == ("low", "medium", "high", "max", "ultra")
    assert resolved_u.params["reasoning_effort"] == "ultra"
    assert resolved_u.with_params({"reasoning_effort": "max"}).params["reasoning_effort"] == "max"
    catalog["default"] = "a"
    catalog["models"] = [{**entry, "efforts": []}]
    path.write_text(json.dumps(catalog))
    assert (await resolver.resolve("auxiliary")).name == "a" and "reasoning_effort" not in (
        await resolver.resolve("a")
    ).params
    with pytest.raises(ModelConfigError):
        await resolver.resolve("b")
    assert a.params["reasoning_effort"] == "medium"


async def test_missing_file_fails_the_run_not_session_creation(tmp_path: Path):
    from ello.core.settings import ElloConfig
    from ello_agent import AgentDefinition, AgentRuntime, DirectoryLibrary, TaskRegistry
    from ello_agent.environment import LocalEnvironment
    from ello_agent.events import RunFailed
    from ello_agent.session import JsonlSessionStore, RunEndedRecord, Session, SessionDeps

    (tmp_path / "config.toml").write_text('[models]\nsource="file"')
    config = ElloConfig.load(tmp_path / "config.toml", cwd_env=None)
    resolver = config.models.resolver(tmp_path)
    store = JsonlSessionStore(tmp_path / "sessions")
    runtime = AgentRuntime(model_resolver=resolver, task_registry=TaskRegistry(), library=DirectoryLibrary(tmp_path))

    class _Defs:
        def load(self, ref: str) -> AgentDefinition:
            return AgentDefinition(name=ref, prompt="p", model="primary")

    async def _rt(_env: object) -> AgentRuntime:
        return runtime

    deps = SessionDeps(
        store=store,
        environment=lambda cwd: LocalEnvironment(cwd),
        definitions=_Defs(),
        runtime=_rt,
    )
    async with await Session.create(deps, cwd=tmp_path, agent="coder") as session:
        events = [event async for event in session.stream("test")]
    assert isinstance(events[-1], RunFailed) and events[-1].error.code.value == "A0004"
    ended = (await store.read(session.id))[-1]
    assert isinstance(ended, RunEndedRecord) and ended.data.status == "failed"
