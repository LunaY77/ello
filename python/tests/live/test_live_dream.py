"""临时 Ello 服务里的用户纠正和系统日程；只访问本机模型网关。"""

import asyncio
import os
import socket
import sqlite3
from contextlib import closing
from pathlib import Path
from uuid import uuid4

import httpx
import pytest

from tests.live.support import WriteConfig


@pytest.mark.live
@pytest.mark.skipif(os.getenv("ELLO_LIVE_TESTS") != "1", reason="需要本机模型网关")
async def test_correction_and_dream(tmp_path: Path, write_config: WriteConfig):
    home = tmp_path / "home"
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    assert port not in (8765, 18791)
    write_config(
        home,
        f"[api]\nport={port}\n[worker]\nmerge_window_seconds=0\n[timers]\npoll_seconds=0.2\n[memory]\nextract=false",
    )
    server = await asyncio.create_subprocess_exec(
        "ello",
        "serve",
        env=os.environ | {"ELLO_HOME": str(home)},
        stdout=asyncio.subprocess.DEVNULL,
        stderr=asyncio.subprocess.DEVNULL,
    )
    try:
        async with (
            asyncio.timeout(240),
            httpx.AsyncClient(base_url=f"http://127.0.0.1:{port}/v1/", trust_env=False) as c,
        ):
            while True:
                assert server.returncode is None
                try:
                    c.headers["Authorization"] = "Bearer " + (home / "run/api.token").read_text().strip()
                    (await c.get("health")).raise_for_status()
                    break
                except (FileNotFoundError, httpx.ConnectError):
                    await asyncio.sleep(0.05)

            async def get(path):
                result = await c.get(path)
                result.raise_for_status()
                return result.json()

            async def completed(sid):
                while True:
                    runs = (await get(f"runs?session={sid}"))["items"]
                    if runs and runs[0]["status"] != "running":
                        assert runs[0]["status"] == "completed", runs[0]["error_code"]
                        return
                    await asyncio.sleep(0.2)

            sid = (await c.post("sessions", json={"title": "用户纠正"})).json()["id"]
            (
                await c.post(
                    f"sessions/{sid}/messages",
                    json={"client_id": str(uuid4()), "text": "纠正一下：以后回答我都用中文，不要用英文。"},
                )
            ).raise_for_status()
            await completed(sid)
            feedback = [t for t in (await get("memory"))["topics"] if t["type"] == "feedback"]
            assert any("中文" in (home / "memory" / (t["name"] + ".md")).read_text() for t in feedback)
            print("用户纠正后落盘的 feedback 条数：", len(feedback))
            dup = {
                "description": "读书会每周六上午十点开始",
                "type": "user",
                "body": "用户的读书会固定在每周六上午十点开始。",
                "expected_revision": None,
            }
            for name in ("reading-club", "weekly-reading-club"):
                (await c.put(f"memory/{name}", json=dup)).raise_for_status()
            [dream] = [r for r in (await get("timers"))["items"] if r["created_by"] == "system"]
            tid = dream["id"]
            with closing(sqlite3.connect(home / "ello.db")) as db, db:
                db.execute("UPDATE timers SET next_fire_at=strftime('%Y-%m-%dT%H:%M:%fZ','now') WHERE id=?", (tid,))
            while not (sessions := (await get(f"sessions?timer={tid}"))["items"]):
                await asyncio.sleep(0.1)
            [session] = sessions
            assert session["id"] != sid and session["agent"] == "ello"
            await completed(session["id"])
            records = (await get(f"sessions/{session['id']}/records"))["records"]
            calls = [
                r["data"]["item"]["name"] for r in records if r["data"].get("item", {}).get("type") == "function_call"
            ]
            remaining = sum(
                t["name"] in {"reading-club", "weekly-reading-club"} for t in (await get("memory"))["topics"]
            )
            print(
                "dream 的记忆工具调用：",
                [n for n in calls if n.startswith("memory_")],
                "；原重复条目剩余数：",
                remaining,
            )
            assert not (await get(f"sessions/{session['id']}/outbox"))["items"]
    finally:
        if server.returncode is None:
            server.terminate()
        try:
            await asyncio.wait_for(server.wait(), 15)
        except TimeoutError:
            server.kill()
            await server.wait()
