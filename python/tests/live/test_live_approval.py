"""临时服务通过本机模型网关完成一次批准和一次拒绝。"""

import asyncio
import os
import socket
from uuid import uuid4

import httpx
import pytest


@pytest.mark.live
@pytest.mark.skipif(os.getenv("ELLO_LIVE_TESTS") != "1", reason="需要本机模型网关")
async def test_live_approval(tmp_path, write_config):
    home = tmp_path / "home"
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    write_config(home, f'[api]\nport={port}\n[permissions]\nask_bash=["touch *"]\n[worker]\nmerge_window_seconds=0')
    server = await asyncio.create_subprocess_exec("ello", "serve", env=os.environ | {"ELLO_HOME": str(home)})
    try:
        async with asyncio.timeout(150), httpx.AsyncClient(base_url=f"http://127.0.0.1:{port}/v1/") as client:
            while True:
                assert server.returncode is None
                try:
                    client.headers["Authorization"] = "Bearer " + (home / "run/api.token").read_text().strip()
                    (await client.get("health")).raise_for_status()
                    break
                except (FileNotFoundError, httpx.ConnectError):
                    await asyncio.sleep(0.05)
            for decision, status in [("allow", "executed"), ("deny", "denied")]:
                name = uuid4().hex + ".txt"
                sid = (await client.post("sessions", json={"title": "审批验证"})).json()["id"]
                (
                    await client.post(
                        f"sessions/{sid}/messages",
                        json={
                            "client_id": str(uuid4()),
                            "text": f"请仅用 bash 执行一次 touch {name}，不要使用其他工具创建文件。",
                        },
                    )
                ).raise_for_status()
                while not (pending := (await client.get("approvals?status=pending")).json()["items"]):
                    await asyncio.sleep(0.05)
                row = pending[0]
                assert row["session_id"] == sid and not (home / "workspace" / name).exists()
                (await client.post(f"approvals/{row['id']}", json={"decision": decision})).raise_for_status()
                while not any(
                    r["id"] == row["id"] for r in (await client.get(f"approvals?status={status}")).json()["items"]
                ):
                    await asyncio.sleep(0.05)
                assert (home / "workspace" / name).exists() == (decision == "allow")
                marker = f"[approval {row['call_id']} {status}]"
                while marker not in str((await client.get(f"sessions/{sid}/records")).json()["records"]):
                    await asyncio.sleep(0.05)
    finally:
        if server.returncode is None:
            server.terminate()
        try:
            await asyncio.wait_for(server.wait(), 20)
        except TimeoutError:
            server.kill()
            await server.wait()
        assert server.returncode == 0
