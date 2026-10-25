"""远端监听：TCP 上的 WebSocket（`/ws`），bearer token 认证、静态文件、TLS 与执行目录限制。"""

import shutil
import ssl
import subprocess
from collections.abc import AsyncIterator
from pathlib import Path

import httpx
import pytest
from websockets.exceptions import InvalidStatus

from ello.devtools.scenarios import Rig, rig
from ello.protocol import StaticTokenAuthenticator
from ello.transport import TransportServer
from tests.protocol_client import ProtocolClient, RpcError
from tests.unit.protocol.conftest import Models

TOKEN = "t" * 32


@pytest.fixture
async def remote(tmp_path: Path) -> AsyncIterator[tuple[Rig, TransportServer, int, Path]]:
    workspace = tmp_path / "workspace"
    (workspace / "project").mkdir(parents=True)
    app = tmp_path / "app"
    (app / "assets").mkdir(parents=True)
    (app / "index.html").write_text("<!doctype html><title>Ello</title>")
    (app / "assets" / "index-abc.js").write_text("console.log(1)")
    async with rig(tmp_path, Models(), default_cwd=workspace, authenticator=StaticTokenAuthenticator(TOKEN)) as built:
        transport = TransportServer(built.server)
        port = await transport.listen_tcp("127.0.0.1", 0, app_dir=app)
        try:
            yield built, transport, port, workspace
        finally:
            await transport.aclose()


async def test_the_token_is_required_and_checked(remote: tuple[Rig, TransportServer, int, Path]) -> None:
    _, _, port, _ = remote
    url = f"ws://127.0.0.1:{port}/ws"
    for token, code in ((None, "A0005"), ("x" * 32, "A0009")):
        client = await ProtocolClient.tcp(url, handshake=False)
        params = {"protocol_version": 1, **({"token": token} if token else {})}
        with pytest.raises(RpcError) as caught:
            await client.request("handshake", params)
        assert caught.value.code == code
        await client.close()
    client = await ProtocolClient.tcp(url, token=TOKEN)
    assert client.handshake_result is not None
    assert client.handshake_result["ello_home"] is None  # 远端不暴露 Server 的路径
    await client.close()


async def test_sessions_default_to_and_stay_inside_the_workspace(
    remote: tuple[Rig, TransportServer, int, Path],
) -> None:
    _, _, port, workspace = remote
    client = await ProtocolClient.tcp(f"ws://127.0.0.1:{port}/ws", token=TOKEN)
    info = await client.request("server.info")
    assert info["default_cwd"] == str(workspace.resolve())
    created = await client.request("session.create", {})
    assert created["cwd"] == str(workspace.resolve())
    inside = await client.request("session.create", {"cwd": str(workspace / "project")})
    assert inside["cwd"] == str(workspace / "project")
    with pytest.raises(RpcError) as caught:
        await client.request("session.create", {"cwd": str(workspace.parent)})
    assert caught.value.code == "A0006"
    await client.close()


async def test_other_paths_serve_the_app_and_never_upgrade(remote: tuple[Rig, TransportServer, int, Path]) -> None:
    _, _, port, _ = remote
    async with httpx.AsyncClient(base_url=f"http://127.0.0.1:{port}") as http:
        index = await http.get("/")
        assert index.status_code == 200 and "<title>Ello</title>" in index.text
        assert index.headers["cache-control"] == "no-cache"
        asset = await http.get("/assets/index-abc.js")
        assert asset.headers["content-type"].startswith("text/javascript")
        assert "immutable" in asset.headers["cache-control"]
        assert (await http.get("/c/origin/s/abc")).text == index.text  # 前端路由回到 index.html
        assert (await http.get("/missing.js")).status_code == 404
        assert (await http.get("/../../etc/passwd")).status_code in (200, 404)  # 不会读出 root 之外的文件
        escaped = await http.get("/%2e%2e/%2e%2e/etc/passwd")
        assert "root:" not in escaped.text
    with pytest.raises(InvalidStatus):
        await ProtocolClient.tcp(f"ws://127.0.0.1:{port}/other", token=TOKEN)


async def test_listen_tcp_refuses_to_start_without_an_authenticator(tmp_path: Path) -> None:
    async with rig(tmp_path, Models()) as built:
        transport = TransportServer(built.server)
        with pytest.raises(ValueError, match="authenticator"):
            await transport.listen_tcp("127.0.0.1", 0)
        await transport.aclose()


@pytest.mark.skipif(shutil.which("openssl") is None, reason="needs openssl to make a certificate")
async def test_tls_terminates_in_process(tmp_path: Path) -> None:
    cert, key = tmp_path / "cert.pem", tmp_path / "key.pem"
    subprocess.run(
        ["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-keyout", str(key), "-out", str(cert),
         "-days", "1", "-subj", "/CN=localhost", "-addext", "subjectAltName=IP:127.0.0.1"],
        check=True,
        capture_output=True,
    )  # fmt: skip
    server_tls = ssl.create_default_context(ssl.Purpose.CLIENT_AUTH)
    server_tls.load_cert_chain(cert, key)
    client_tls = ssl.create_default_context(cafile=str(cert))
    async with rig(tmp_path, Models(), authenticator=StaticTokenAuthenticator(TOKEN)) as built:
        transport = TransportServer(built.server)
        port = await transport.listen_tcp("127.0.0.1", 0, ssl=server_tls)
        client = await ProtocolClient.tcp(f"wss://127.0.0.1:{port}/ws", token=TOKEN, ssl=client_tls)
        assert client.handshake_result is not None
        await client.close()
        await transport.aclose()


def test_short_tokens_are_rejected() -> None:
    with pytest.raises(ValueError, match="at least"):
        StaticTokenAuthenticator("short")
