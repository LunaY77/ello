"""真实子进程只打印合成环境；检查凭据别名和显式放行的优先级。"""

import json
import os
import sys
from pathlib import Path
from typing import get_args
from uuid import uuid4

import pytest
from loguru import logger
from pydantic import BaseModel

from ello.assembly import Paths, build
from ello.config import ElloConfig
from ello.services.boundary import SECRET_ENV_FIELDS, process_env
from ello.services.shell import Shell
from ello_agent.models import ScriptedCompletion, StaticResolver
from ello_agent.models.scripted import tool_call
from tests.support import db_one
from tests.test_delegation import delegate, finish
from tests.test_shell import Clock


def test_all_credential_references_have_a_policy():
    visited = set()
    found = set()

    def walk(annotation):
        if isinstance(annotation, type) and issubclass(annotation, BaseModel):
            if annotation in visited:
                return
            visited.add(annotation)
            for name, field in annotation.model_fields.items():
                if name.endswith("_env"):
                    found.add((annotation, name))
                walk(field.annotation)
        else:
            for arg in get_args(annotation):
                walk(arg)

    walk(ElloConfig)
    assert found == {(model, field) for model, fields in SECRET_ENV_FIELDS.items() for field in fields}


@pytest.mark.parametrize("model_source", ["config", "file"])
@pytest.mark.parametrize("mode", ["workspace", "full"])
@pytest.mark.parametrize("agent", ["coder", "claude-coder", "agy-coder"])
async def test_external_environment_has_no_shell_credentials(tmp_path: Path, monkeypatch, mode, agent, model_source):
    for k in list(os.environ):
        monkeypatch.delenv(k)
    monkeypatch.setenv("HOME", str(tmp_path))
    monkeypatch.setenv("PATH", "/usr/bin:/bin")
    independent = uuid4().hex
    monkeypatch.setenv("RUNNER_AUTH", independent)
    files = {k: uuid4().hex for k in ("json", "toml", "token", "public")}
    names = (
        "MODEL_CRED",
        "BOT_ID",
        "BOT_AUTH",
        "QQ_AUTH",
        "SERVICE_AUTH",
        "TRACE_CRED",
        "SEARCH_GEMINI_CRED",
        "SEARCH_DEEPSEEK_CRED",
        "GEMINI_API_KEY",
        "DEEPSEEK_API_KEY",
        "EXCLUDE",
    )
    values = [uuid4().hex for _ in names]
    for k, v in zip(names, values, strict=True):
        monkeypatch.setenv(k, v)
    secrets = [*values, *files.values()]
    aliases = [f"ALIAS_{i}" for i in range(len(secrets))]
    for k, v in zip(aliases, secrets, strict=True):
        monkeypatch.setenv(k, v)
    sink = tmp_path / "workspace/observed.json"
    binary = tmp_path / "runner"
    binary.write_text(f"""#!{sys.executable}
import json, os, sys
from pathlib import Path
sys.stdin.read()
Path("observed.json").write_text(json.dumps(dict(os.environ)))
if any(a.startswith("-p=") for a in sys.argv[1:]):
    print(json.dumps(dict(event="init",conversation_id="c1")))
    print(json.dumps(dict(event="result",result=dict(status="SUCCESS",response="ok"))))
else:
    print(json.dumps(dict(type="result",subtype="success",result="ok")))
""")
    binary.chmod(0o700)
    (tmp_path / "config.toml").write_text(f'''[models]
source="{model_source}"
[models.roles]
primary="env"
[models.profiles.env]
api_model="env"
base_url="https://example.invalid"
api_key_env="MODEL_CRED"
[models.profiles.literal]
api_model="literal"
base_url="https://example.invalid"
api_key="{files["toml"]}"
[api]
token_env="SERVICE_AUTH"
[connectors.feishu]
app_id_env="BOT_ID"
app_secret_env="BOT_AUTH"
owner_open_ids=["ou_test"]
[connectors.qq]
access_token_env="QQ_AUTH"
owner_qq_ids=["100001"]
[tracing.langfuse]
base_url="https://example.invalid"
public_key="{files["public"]}"
secret_key_env="TRACE_CRED"
[web_search.google]
api_key_env="SEARCH_GEMINI_CRED"
[web_search.deepseek]
api_key_env="SEARCH_DEEPSEEK_CRED"
[harness.claude_code]
bin="{binary}"
env_pass=["RUNNER_AUTH","{aliases[-1]}"]
[harness.antigravity]
bin="{binary}"
env_pass=["RUNNER_AUTH","{aliases[-1]}"]
[execution]
env_allow={json.dumps(["PATH", *names, *aliases])}
env_deny=["EXCLUDE"]
''')
    (tmp_path / "models.json").write_text(json.dumps({"api_key": files["json"]}))
    (tmp_path / "agents").mkdir()
    harness = "native" if agent == "coder" else "antigravity" if agent == "agy-coder" else "claude-code"
    (tmp_path / f"agents/{agent}.md").write_text(
        f"---\ndescription: 测试\nharness: {harness}\nboundary: {mode}\n---\n任务"
    )

    async def script(items, info):
        if not sink.exists() and not any(t["name"] == "delegate" for t in info.tools):
            cmd = f"""{sys.executable} -c 'import os,json; print(json.dumps(dict(os.environ)))' > observed.json"""
            yield tool_call("bash", json.dumps({"command": cmd}))
        else:
            yield "ok"

    (tmp_path / "run").mkdir()
    (tmp_path / "run/api.token").write_text(files["token"])
    shell = Shell(build(Paths(tmp_path), resolver=StaticResolver(ScriptedCompletion(script).resolved())), Clock())
    (tmp_path / "run/api.token").unlink()
    (tmp_path / ("models.json" if model_source == "config" else "config.toml")).write_bytes(b"\xff")
    logs = []
    handler = logger.add(lambda line: logs.append(str(line)), level="WARNING")
    try:
        parent = await shell.inbox.create_session("父")
        sid = (await delegate(shell, parent, agent=agent, task="检查"))["child_session_id"]
        await shell.worker.tick()
        await finish(shell, sid)
        await finish(shell, parent)
        env = json.loads(sink.read_text())
        assert not set(names + tuple(aliases)).intersection(env)
        assert not set(secrets).intersection(env.values())
        if agent in {"claude-coder", "agy-coder"}:
            assert env["RUNNER_AUTH"] == independent
            assert any(aliases[-1] in line for line in logs)
        assert not any(v in line for v in secrets for line in logs)
    finally:
        logger.remove(handler)
        await shell.db.close()


@pytest.mark.parametrize("source, status, code", [("config", "completed", None), ("file", "failed", "A0004")])
async def test_truncated_models_file_does_not_preempt_model_resolution(tmp_path, source, status, code):
    (tmp_path / "config.toml").write_text(f'''[models]
source="{source}"
[models.roles]
primary="offline"
[models.profiles.offline]
api_model="offline"
base_url="https://example.invalid"
[worker]
merge_window_seconds=0
''')
    (tmp_path / "models.json").write_bytes(b'{"api_key":')
    marker = tmp_path / "workspace/child-ok"

    async def script(items, info):
        if not marker.exists():
            yield tool_call("bash", json.dumps({"command": "printf ok > child-ok"}))
        else:
            yield "完成"

    resolver = StaticResolver(ScriptedCompletion(script).resolved()) if source == "config" else None
    s = Shell(build(Paths(tmp_path), resolver=resolver), Clock())
    try:
        sid = await s.inbox.create_session("凭据回归")
        await s.inbox.write("app", "owner", "owner.message", sid, {"text": "确认"})
        await s.worker.tick()
        if sid in s.worker.running:
            await finish(s, sid)
        row = db_one(s, "SELECT status,error_code FROM runs WHERE session_id=?", (sid,))
        assert row is not None and tuple(row) == (status, code)
        if source == "config":
            assert marker.read_text() == "ok"
    finally:
        await s.db.close()


@pytest.mark.parametrize("cause", ["FileNotFoundError", "IsADirectoryError", "JSONDecodeError", "ValueError"])
def test_optional_credential_sources_warn_without_content(tmp_path, cause):
    model_file = tmp_path / "models.json"
    marker = uuid4().hex
    if cause == "IsADirectoryError":
        model_file.mkdir()
    elif cause == "JSONDecodeError":
        model_file.write_text(marker)
    elif cause == "ValueError":
        model_file.write_text(json.dumps([marker]))
    (tmp_path / "run/api.token").mkdir(parents=True)
    (tmp_path / "config.toml").write_text(f'models="{marker}"')
    config = ElloConfig.model_validate({"models": {"source": "file"}, "execution": {"env": {"KEEP": "ok"}}})
    logs = []
    handler = logger.add(lambda msg: logs.append(msg.record["message"]), level="WARNING")
    try:
        assert process_env(tmp_path, config, "workspace")["KEEP"] == "ok"
    finally:
        logger.remove(handler)
    assert logs == [
        f"跳过凭据来源 {tmp_path / 'config.toml'}（ValueError）",
        f"跳过凭据来源 {tmp_path / 'run/api.token'}（IsADirectoryError）",
        f"跳过凭据来源 {model_file}（{cause}）",
    ]
