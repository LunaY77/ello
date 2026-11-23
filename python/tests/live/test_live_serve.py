"""通过真实套接字覆盖模型逐字、工具往返和记录交接。"""

import asyncio
import json
import os
import socket
from pathlib import Path
from uuid import uuid4

import httpx
import pytest

from tests.live.support import WriteConfig


@pytest.mark.live
@pytest.mark.skipif(os.getenv("ELLO_LIVE_TESTS") != "1", reason="需要本机模型网关")
async def test_gateway_through_serve(tmp_path: Path, write_config: WriteConfig):
    home = tmp_path / "home"
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    write_config(home, f"[api]\nport={port}\n[worker]\nmerge_window_seconds=0")
    (home / "workspace").mkdir()
    answer = uuid4().hex[:10]
    (home / "workspace" / "receipt.txt").write_text(answer)
    server = await asyncio.create_subprocess_exec("ello", "serve", env=os.environ | {"ELLO_HOME": str(home)})
    try:
        async with (
            asyncio.timeout(120),
            httpx.AsyncClient(base_url=f"http://127.0.0.1:{port}/v1", timeout=90) as client,
        ):
            while True:
                assert server.returncode is None
                try:
                    token = (home / "run/api.token").read_text().strip()
                    client.headers["Authorization"] = "Bearer " + token
                    (await client.get("health")).raise_for_status()
                    break
                except (FileNotFoundError, httpx.ConnectError):
                    await asyncio.sleep(0.02)
            sid = (await client.post("sessions", json={"title": "工具收据"})).json()["id"]
            start = (await client.get("changes?after=0&wait=0")).json()["seq"]
            async with client.stream("GET", f"sessions/{sid}/stream") as stream:
                stream.raise_for_status()
                msg = await client.post(
                    f"sessions/{sid}/messages",
                    json=dict(
                        client_id=str(uuid4()),
                        text="请仅调用一次 read 工具读取当前工作目录的 receipt.txt，然后原样回答其文本。",
                    ),
                )
                assert msg.status_code == 202
                records = []
                delta = False
                async for line in stream.aiter_lines():
                    if not line.startswith("data:"):
                        continue
                    event = json.loads(line[5:])
                    delta |= event["event"] == "delta"
                    if event["event"] == "end":
                        records = (await client.get(f"sessions/{sid}/records")).json()["records"]
                        if any(
                            r["kind"] == "item"
                            and r["data"]["item"].get("role") == "assistant"
                            and answer in str(r["data"]["item"]["content"])
                            for r in records
                        ):
                            break
            items = [r["data"]["item"] for r in records if r["kind"] == "item"]
            assert delta and any(i["type"] == "function_call" and i["name"] == "read" for i in items)
            assert any(i["type"] == "function_call_output" for i in items)
            assert any(i.get("role") == "assistant" and answer in str(i["content"]) for i in items)
            assert (await client.get(f"changes?after={start}&wait=0")).json()["changes"]
    finally:
        if server.returncode is None:
            server.terminate()
        try:
            await asyncio.wait_for(server.wait(), 15)
        except TimeoutError:
            server.kill()
            await server.wait()
        assert server.returncode == 0
