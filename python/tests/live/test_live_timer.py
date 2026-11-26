"""从真实 HTTP 消息到模型设定、触发单次提醒。"""

import asyncio
import os
import socket
import sqlite3
from contextlib import closing
from datetime import UTC, datetime, timedelta
from pathlib import Path
from uuid import uuid4

import httpx
import pytest

from tests.live.support import WriteConfig


@pytest.mark.live
@pytest.mark.skipif(os.getenv("ELLO_LIVE_TESTS") != "1", reason="需要本机模型网关")
async def test_gateway_followup(tmp_path: Path, write_config: WriteConfig):
    home = tmp_path / "home"
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    assert port != 8765
    write_config(home, f"[api]\nport={port}\n[worker]\nmerge_window_seconds=0\n[timers]\npoll_seconds=0.2")
    server = await asyncio.create_subprocess_exec("ello", "serve", env=os.environ | {"ELLO_HOME": str(home)})
    try:
        async with asyncio.timeout(150), httpx.AsyncClient(base_url=f"http://127.0.0.1:{port}/v1") as c:
            while True:
                assert server.returncode is None
                try:
                    c.headers["Authorization"] = "Bearer " + (home / "run/api.token").read_text().strip()
                    (await c.get("health")).raise_for_status()
                    break
                except (FileNotFoundError, httpx.ConnectError):
                    await asyncio.sleep(0.05)
            sid = (await c.post("sessions", json={"title": "喝水提醒"})).json()["id"]
            at = (datetime.now(UTC) + timedelta(minutes=3)).isoformat(timespec="seconds")
            sent = await c.post(
                f"sessions/{sid}/messages",
                json=dict(
                    client_id=str(uuid4()),
                    text=f"三分钟后提醒我喝水。请用 timer 工具的 once 动作设一次提醒，时间是 {at}。",
                ),
            )
            sent.raise_for_status()

            async def completed(kind):
                while True:
                    rows = (await c.get("runs", params={"session": sid})).json()["items"]
                    for row in rows:
                        if kind in row["trigger_kinds"] and row["status"] != "running":
                            assert row["status"] == "completed", row["error_code"]
                            return row["id"]
                    await asyncio.sleep(0.1)

            await completed("owner.message")
            records = (await c.get(f"sessions/{sid}/records")).json()["records"]
            assert any(r["data"].get("item", {}).get("name") == "timer" for r in records)
            [timer] = (await c.get("timers?kind=followup&status=active")).json()["items"]
            assert timer["session_id"] == sid
            with closing(sqlite3.connect(home / "ello.db")) as db, db:
                db.execute(
                    "UPDATE timers SET next_fire_at=strftime('%Y-%m-%dT%H:%M:%fZ','now') WHERE id=?", (timer["id"],)
                )
            rid = await completed("timer.due")
            outputs = [r for r in (await c.get("outbox")).json()["items"] if r["run_id"] == rid]
            assert all(r["kind"] == "proactive" and r["channel"] == "app" for r in outputs)
            print("单次提醒任务已完成；主动消息数", len(outputs))
    finally:
        if server.returncode is None:
            server.terminate()
        try:
            await asyncio.wait_for(server.wait(), 15)
        except TimeoutError:
            server.kill()
            await server.wait()
        assert server.returncode == 0
