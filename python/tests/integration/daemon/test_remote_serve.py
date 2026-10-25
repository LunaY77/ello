"""`ello-server serve --profile remote`：真实进程、假 OpenAI 服务、TCP 上的 WebSocket 与 token。"""

import re
import signal
import subprocess
import sys
from pathlib import Path
from typing import Any

import pytest

from tests.integration.daemon.conftest import DaemonHome
from tests.protocol_client import ProtocolClient, RpcError

TOKEN = "remote-token-" + "x" * 20
READY = re.compile(r"listening on (ws://127\.0\.0\.1:\d+/ws)")


def remote_config(home: DaemonHome, workspace: Path, extra: str = "") -> None:
    base = (home.home / "config.toml").read_text()
    section = f'\n[remote]\nhost = "127.0.0.1"\nport = 0\nworkspace = "{workspace}"\n{extra}'
    (home.home / "config.toml").write_text(base + section)


def serve(home: DaemonHome, env: dict[str, str] | None = None) -> subprocess.Popen[str]:
    process = subprocess.Popen(
        [sys.executable, "-m", "ello", "serve", "--profile", "remote"],
        env={**home.env(), **(env if env is not None else {"ELLO_REMOTE_TOKEN": TOKEN})},
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
    )
    home.processes.append(process)
    return process


def ready_url(process: subprocess.Popen[str]) -> str:
    assert process.stderr is not None
    for line in process.stderr:
        if match := READY.search(line):
            return match.group(1)
    raise AssertionError(f"the server exited with {process.wait()} before listening")


async def test_a_remote_client_runs_a_task_in_the_workspace(daemon_home: DaemonHome) -> None:
    workspace = daemon_home.home / "workspace"
    workspace.mkdir()
    remote_config(daemon_home, workspace)
    process = serve(daemon_home)
    url = ready_url(process)
    client = await ProtocolClient.tcp(url, token=TOKEN)
    created = await client.request("session.create", {})
    assert created["cwd"] == str(workspace.resolve())
    await client.request("session.input", {"session_id": created["session_id"], "input_id": "i1", "content": "hello"})

    def ended(params: dict[str, Any]) -> bool:
        body = params["body"]
        return body["type"] == "record" and body["record"]["kind"] == "run.ended"

    events = await client.events(created["session_id"], until=ended, timeout=30)
    assert events[-1]["body"]["record"]["data"]["status"] == "completed"
    await client.close()
    with pytest.raises(RpcError) as caught:
        await ProtocolClient.tcp(url, token="y" * 32)
    assert caught.value.code == "A0009"
    process.send_signal(signal.SIGTERM)
    assert process.wait(timeout=20) == 0


def test_remote_serve_refuses_unsafe_or_incomplete_setups(daemon_home: DaemonHome) -> None:
    workspace = daemon_home.home / "workspace"
    workspace.mkdir()
    original = (daemon_home.home / "config.toml").read_text()

    def run(config: str, env: dict[str, str]) -> subprocess.CompletedProcess[str]:
        (daemon_home.home / "config.toml").write_text(original + config)
        return subprocess.run(
            [sys.executable, "-m", "ello", "serve", "--profile", "remote"],
            env={**daemon_home.env(), **env},
            capture_output=True,
            text=True,
            timeout=60,
        )

    no_section = run("", {"ELLO_REMOTE_TOKEN": TOKEN})
    assert no_section.returncode == 2 and "[remote]" in no_section.stderr
    section = f'\n[remote]\nport = 0\nworkspace = "{workspace}"\n'
    without_token = run(section, {"ELLO_REMOTE_TOKEN": ""})
    assert without_token.returncode == 2 and "ELLO_REMOTE_TOKEN" in without_token.stderr
    short = run(section, {"ELLO_REMOTE_TOKEN": "short"})
    assert short.returncode == 2 and "at least" in short.stderr
    public = run(f'\n[remote]\nhost = "0.0.0.0"\nport = 0\nworkspace = "{workspace}"\n', {"ELLO_REMOTE_TOKEN": TOKEN})
    assert public.returncode == 2 and "tls_cert" in public.stderr
    missing = run(f'\n[remote]\nport = 0\nworkspace = "{workspace}/nope"\n', {"ELLO_REMOTE_TOKEN": TOKEN})
    assert missing.returncode == 2 and "not a directory" in missing.stderr
