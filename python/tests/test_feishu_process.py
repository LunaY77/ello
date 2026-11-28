"""实际服务退出时，阻塞在假长连接上的 SDK 进程也必须退出。"""

import asyncio
import os
import signal
import sys

import pytest

# 保留生产环境的 stdin 管道和 EOF 守护，只替换 SDK 的网络握手。
CHILD = """
import os, runpy
from pathlib import Path
from lark_oapi.ws.client import Client
async def offline(self):
    Path(os.environ['ELLO_HOME'], 'child.pid').write_text(str(os.getpid()))
Client._connect = offline
runpy.run_module('ello.connectors.feishu_socket', run_name='__main__')
"""
PARENT = """
import asyncio, sys
from ello.cli.serve import main
spawn = asyncio.create_subprocess_exec
async def offline(*args, **kwargs):
    if args[-1] == 'ello.connectors.feishu_socket':
        return await spawn(sys.executable, '-I', '-c', CHILD, **kwargs)
    return await spawn(*args, **kwargs)
asyncio.create_subprocess_exec = offline
sys.argv = ['ello', 'serve']
main()
"""


def alive(pid):
    try:
        os.kill(pid, 0)
        return True
    except ProcessLookupError:
        return False


@pytest.mark.parametrize("sig", [signal.SIGTERM, signal.SIGKILL])
async def test_socket_exits_with_serve(tmp_path, sig):
    (tmp_path / "config.toml").write_text("""[api]
port=0
[models.roles]
primary="fake"
[models.profiles.fake]
api_model="fake"
base_url="http://127.0.0.1:1/v1"
[connectors.feishu]
app_id_env="B4_FAKE_ID"
app_secret_env="B4_FAKE_SECRET"
owner_open_ids=["ou_fixture"]
""")
    marker = tmp_path / "child.pid"
    proc = await asyncio.create_subprocess_exec(
        sys.executable,
        "-I",
        "-c",
        f"CHILD={CHILD!r}\n" + PARENT,
        env=os.environ | dict(ELLO_HOME=str(tmp_path), B4_FAKE_ID="fake", B4_FAKE_SECRET="fake"),
    )
    child = None
    try:
        async with asyncio.timeout(20):
            while not marker.exists() or not marker.stat().st_size:
                assert proc.returncode is None
                await asyncio.sleep(0.02)
            child = int(marker.read_text())
            assert alive(child)
            proc.send_signal(sig)
            assert await proc.wait() == (0 if sig == signal.SIGTERM else -sig)
            while alive(child):
                await asyncio.sleep(0.02)
    finally:
        if proc.returncode is None:
            proc.kill()
            await proc.wait()
        if child and alive(child):
            os.kill(child, signal.SIGKILL)
