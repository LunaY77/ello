"""通过真实 Ello 服务验证原生分派、外部只读任务和续接。"""

import asyncio
import os
import shutil
import socket
import sqlite3
from contextlib import closing
from pathlib import Path
from uuid import uuid4

import httpx
import pytest

pytestmark = [pytest.mark.live, pytest.mark.skipif(os.getenv("ELLO_LIVE_TESTS") != "1", reason="需要本机网关")]


@pytest.mark.parametrize("agent", ["coder", "claude-coder", "agy-coder"])
async def test_live_delegation(tmp_path, write_config, agent):
    if agent == "claude-coder" and os.getenv("ELLO_LIVE_CLAUDE") != "1":
        pytest.skip("需要已登录的 Claude Code")
    if agent == "agy-coder" and not (shutil.which("agy") or (Path.home() / ".local" / "bin" / "agy").is_file()):
        pytest.skip("需要本机已安装 agy CLI")
    home = tmp_path / "home"
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        port = s.getsockname()[1]
    assert port not in {8765, 18791}
    extra = '[harness.antigravity]\nmodel="gemini-4-hydrogen-low"\n' if agent == "agy-coder" else ""
    write_config(
        home,
        f"[api]\nport={port}\n[worker]\nmerge_window_seconds=0\n[quiet_hours]\nenabled=false\n{extra}",
    )
    work = home / "workspace"
    work.mkdir()
    marker = uuid4().hex[:12]
    if agent in {"claude-coder", "agy-coder"}:
        (work / "source.txt").write_text(marker)
        task = (
            "只用只读文件工具读取执行目录里的 source.txt 并原样复述内容，不做其他操作。"
            if agent == "agy-coder"
            else "只用 Read 读取执行目录里的 source.txt 并复述内容，不做其他操作。"
        )
    else:
        task = f"在执行目录内创建 proof.txt，内容为 {marker}。"
    server = await asyncio.create_subprocess_exec(
        "ello",
        "serve",
        cwd=tmp_path,
        env=os.environ | {"ELLO_HOME": str(home)},
        stdout=asyncio.subprocess.DEVNULL,
        stderr=asyncio.subprocess.DEVNULL,
    )
    try:
        async with asyncio.timeout(180), httpx.AsyncClient(base_url=f"http://127.0.0.1:{port}/v1/") as c:
            while True:
                assert server.returncode is None
                try:
                    c.headers["Authorization"] = "Bearer " + (home / "run/api.token").read_text().strip()
                    (await c.get("health")).raise_for_status()
                    break
                except (FileNotFoundError, httpx.ConnectError):
                    await asyncio.sleep(0.05)
            sid = (await c.post("sessions", json={"title": "分派验证"})).json()["id"]

            async def send(text):
                (
                    await c.post(f"sessions/{sid}/messages", json=dict(client_id=str(uuid4()), text=text))
                ).raise_for_status()

            await send(
                f"请实际用 delegate 把以下任务分派给 {agent}，只分派一次：{task}"
                "子会话回执到达后务必告诉我实际结果，包含文件内容。"
            )
            while not (children := (await c.get("sessions", params={"parent": sid})).json()["items"]):
                await asyncio.sleep(0.1)
            [child] = children
            cid = child["id"]
            assert child["agent"] == agent

            async def complete(count):
                while True:
                    rows = (await c.get("runs", params={"session": cid})).json()["items"]
                    if len(rows) >= count and rows[0]["status"] != "running":
                        assert rows[0]["status"] == "completed", rows[0]["error_code"]
                        return
                    await asyncio.sleep(0.1)

            await complete(1)
            while True:
                out = (await c.get(f"sessions/{sid}/outbox")).json()["items"]
                if any(
                    marker in x["text"] and x["kind"] in {"proactive", "reply", "message"} and x["status"] == "sent"
                    for x in out
                ):
                    break
                await asyncio.sleep(0.1)
            if agent == "coder":
                assert (work / "proof.txt").read_text().strip() == marker
            else:
                with closing(sqlite3.connect(home / "ello.db")) as db:
                    ref = db.execute("SELECT harness_ref FROM sessions WHERE id=?", (cid,)).fetchone()[0]
                assert ref
                await send(
                    f"实际用 delegate 续接 {agent} 子会话 {cid}（continue_session）。"
                    "只让它根据上次读到的内容回答，不要调用任何工具。"
                )
                await complete(2)
                raw_page = (await c.get(f"sessions/{cid}/raw")).json()
                raw = raw_page["lines"]
                if agent == "agy-coder":
                    assert raw_page["format"] == "antigravity/stream-json"
                    assert len({x["run_id"] for x in raw if x.get("line", {}).get("event") == "result"}) == 2
                    assert {x["line"]["conversation_id"] for x in raw if x.get("line", {}).get("event") == "init"} == {
                        ref
                    }
                else:
                    assert len({x["run_id"] for x in raw if x.get("line", {}).get("type") == "result"}) == 2
                    assert {x["line"]["session_id"] for x in raw if x.get("line", {}).get("subtype") == "init"} == {ref}
    finally:
        if server.returncode is None:
            server.terminate()
        try:
            await asyncio.wait_for(server.wait(), 20)
        except TimeoutError:
            server.kill()
            await server.wait()
