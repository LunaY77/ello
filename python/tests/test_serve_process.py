"""在独立进程里验证同一主目录互斥，以及停机不把运行伪记为取消。"""

import asyncio
import os
import socket
import sqlite3
from uuid import uuid4

import httpx


async def test_lock_token_and_grace_expiry(tmp_path):
    port_socket = socket.socket()
    port_socket.bind(("127.0.0.1", 0))
    port = port_socket.getsockname()[1]
    port_socket.close()
    entered, closed = asyncio.Event(), asyncio.Event()

    async def hold(reader, writer):
        try:
            await reader.readuntil(b"\r\n\r\n")
            entered.set()
            await reader.read()
        finally:
            writer.close()
            await writer.wait_closed()
            closed.set()

    provider = await asyncio.start_server(hold, "127.0.0.1", 0)
    api_port = provider.sockets[0].getsockname()[1]
    env = os.environ | dict(ELLO_HOME=str(tmp_path), ELLO_API_TOKEN=uuid4().hex)
    (tmp_path / "config.toml").write_text(f"""[api]
port={port}
[models.roles]
primary="local"
[models.profiles.local]
api_model="local"
base_url="http://127.0.0.1:{api_port}/v1"
[worker]
merge_window_seconds=0
[recovery]
shutdown_grace_seconds=1
""")
    p = await asyncio.create_subprocess_exec("ello", "serve", env=env)
    try:
        async with (
            asyncio.timeout(12),
            httpx.AsyncClient(
                base_url=f"http://127.0.0.1:{port}/v1", headers={"Authorization": "Bearer " + env["ELLO_API_TOKEN"]}
            ) as client,
        ):
            while True:
                assert p.returncode is None
                try:
                    (await client.get("health")).raise_for_status()
                    break
                except httpx.ConnectError:
                    await asyncio.sleep(0.02)
            path = tmp_path / "run/api.token"
            assert path.read_text().strip() == env["ELLO_API_TOKEN"] and path.stat().st_mode & 0o777 == 0o600
            second = await asyncio.create_subprocess_exec("ello", "serve", env=env, stderr=asyncio.subprocess.PIPE)
            try:
                _, err = await second.communicate()
                assert second.returncode == 1 and f"pid {p.pid}".encode() in err
            finally:
                if second.returncode is None:
                    second.kill()
                    await second.wait()
            res = await client.post("sessions/new-message", json=dict(text="开始", client_id=str(uuid4())))
            assert res.status_code == 202
            await entered.wait()
            p.terminate()
            while (response := await client.post("sessions", json={})).status_code == 201:
                pass
            assert response.status_code == 503 and response.json()["error"]["code"] == "B2011"
            assert await p.wait() == 0
            await closed.wait()
        db = sqlite3.connect(tmp_path / "ello.db")
        try:
            assert db.execute("SELECT status FROM runs").fetchall() == [("running",)]
            assert db.execute("SELECT status FROM events").fetchall() == [("claimed",)]
        finally:
            db.close()
    finally:
        if p.returncode is None:
            p.kill()
            await p.wait()
        provider.close()
        await provider.wait_closed()
