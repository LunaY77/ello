# pyright: strict
"""跨机执行流式回传、脱敏、幂等去重/取消、断连部分输出与大产物上传权限/限流/防穿越测试。"""

from __future__ import annotations

import asyncio
import hashlib
import os
import sys
from collections.abc import AsyncIterator
from pathlib import Path

import httpx
import pytest
from fastapi import APIRouter, FastAPI
from pydantic import ValidationError

from ello.api.errors import register_exception_handlers
from ello.api.v1.browser_ws import router as browser_ws_router
from ello.api.v1.host_artifacts import router as host_artifacts_router
from ello.core.database import Database
from ello.core.errors import InvalidRequestError, PayloadTooLargeError
from ello.core.lifespan import LifespanCoordinator
from ello.schemas.devices import CreatePairingCodeRequest, PairingExchangeRequest
from ello.services.auth import (
    DeviceAuthService,
    ServerIdentityStore,
    b64url_encode_nopad,
    parse_pairing_uri,
)
from ello.services.host_bridge import (
    DEFAULT_MAX_INLINE_ARTIFACT_BYTES,
    BridgeCloseError,
    HostArtifactStore,
    HostBridge,
    HostBridgeConfig,
    HostExecArtifactRef,
    HostExecCancelParams,
    HostExecChunkParams,
    HostExecFinishParams,
    HostExecStartParams,
    NodeAgent,
    NodeConfig,
    NodeExecutor,
    build_inline_artifact_ref,
    make_http_artifact_uploader,
    should_inline_artifact,
    validate_safe_host_id,
)
from ello.services.realtime import RealtimeHub, SessionEventType, SessionStreamEvent
from ello.services.realtime.redaction import InMemorySecretRegistry, SecretRedactor
from tests.runtime_helpers import mount_test_runtime
from tests.unit.services.browser._fakes import FakeWebSocketTransport


class _LoopbackBridgeTransport:
    """把 `NodeAgent` 与服务端 `FakeWebSocketTransport` 直接内存对接的测试桥接传输。"""

    def __init__(self, server_ws: FakeWebSocketTransport) -> None:
        self._server_ws = server_ws
        self._incoming: asyncio.Queue[str | None] = asyncio.Queue()
        self._connected = False

        def _on_server_send(text: str) -> None:
            self._incoming.put_nowait(text)

        self._server_ws.set_on_send(_on_server_send)

    @property
    def transport_kind(self) -> str:
        return "direct"

    @property
    def is_connected(self) -> bool:
        return self._connected

    async def connect(self) -> None:
        self._connected = True

    async def send_text(self, data: str) -> None:
        if not self._connected:
            raise BridgeCloseError(1006, "closed")
        self._server_ws.push_text(data)

    async def receive_text(self) -> str:
        item = await self._incoming.get()
        if item is None:
            self._connected = False
            raise BridgeCloseError(1000, "eof")
        return item

    async def close(self, code: int = 1000, reason: str = "") -> None:
        self._connected = False
        self._incoming.put_nowait(None)
        self._server_ws.push_eof()


async def test_host_exec_real_streaming_redaction_session_sse_idempotency_and_cancel(tmp_path: Path) -> None:
    """实跑 `host.exec.start`/`chunk`/`finish`/`cancel`：验证脱敏推送 `tool.delta`、幂等去重与真实杀进程树。"""
    secret_registry = InMemorySecretRegistry()
    secret_value = "sk-live-SUPERSECRETTOKEN1234567890"  # noqa: S105
    secret_registry.register(secret_value)
    redactor = SecretRedactor(registry=secret_registry)

    hub = RealtimeHub(ws_token="node-token", redactor=redactor)  # noqa: S106
    bridge = HostBridge(ws_manager=hub.ws, hub=hub, redactor=redactor)

    server_ws = FakeWebSocketTransport()
    node_transport = _LoopbackBridgeTransport(server_ws)

    node_cfg = NodeConfig(
        endpoint="http://127.0.0.1:8765",
        device_id="dev_01JEXEC0000000000000000001",
        device_token="ello_dev_01JEXEC0000000000000000001.secretsecretsecretsecretsecretsecretsecret0",  # noqa: S106
        host_id="node-exec-1",
        display_name="Node Exec 1",
        server_id="srv_01JTEST",
        server_public_key="AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
        server_fingerprint="AAAAAAAAAAA",
        capabilities=("linux_shell", "local_fs"),
    )
    executor = NodeExecutor(
        enabled_capabilities=("linux_shell", "local_fs"),
        workspace_root=tmp_path,
        ledger_path=tmp_path / "node-jobs.json",
    )
    agent = NodeAgent(
        node_cfg,
        executor=executor,
        transport_factory=lambda _cfg: node_transport,  # type: ignore[arg-type]
        heartbeat_interval_sec=30.0,
    )

    server_task = asyncio.create_task(
        bridge.serve_connection(
            server_ws,
            headers={"Authorization": "Bearer node-token"},
            device_id=node_cfg.device_id,
            enable_heartbeat=False,
        )
    )
    agent_task = asyncio.create_task(agent.run(max_attempts=1))
    sess_sub = hub.subscribe_session("ses_remote_1")

    try:
        # 等待节点完成 host.register
        for _ in range(100):
            if bridge.registry.is_alive("node-exec-1"):
                break
            await asyncio.sleep(0.02)
        assert bridge.registry.is_alive("node-exec-1")

        # 1. 实跑跨机命令：打印含动态注册敏感凭据的输出 -> 必须经 SecretRedactor 脱敏并推送到 Session SSE tool.delta
        received_chunks: list[HostExecChunkParams] = []
        outcome = await bridge.exec_on_host(
            "node-exec-1",
            capability="linux_shell",
            action="run",
            args={
                "argv": [
                    sys.executable,
                    "-c",
                    f"import sys; print('hello token={secret_value}', flush=True); "
                    "print('warn_err', file=sys.stderr, flush=True)",
                ]
            },
            call_id="call_real_1",
            idempotency_key="idem_real_1",
            session_id="ses_remote_1",
            run_id="run_remote_1",
            on_chunk=received_chunks.append,
        )
        assert outcome.status == "ok"
        assert outcome.exit_code == 0
        assert secret_value not in outcome.stdout
        assert "hello token=" in outcome.stdout
        assert "warn_err" in outcome.stderr
        assert len(received_chunks) >= 2

        # 校验 Session SSE 收到脱敏后的 tool.delta 事件
        sse_events: list[SessionStreamEvent] = []
        for _ in range(len(received_chunks)):
            evt = await asyncio.wait_for(sess_sub.next_item(), timeout=1.0)
            assert isinstance(evt, SessionStreamEvent)
            sse_events.append(evt)
        assert all(evt.event == SessionEventType.TOOL_DELTA for evt in sse_events)
        combined_sse = "".join(str(evt.payload.get("data", "")) for evt in sse_events)
        assert secret_value not in combined_sse
        assert "hello token=" in combined_sse

        # 2. idempotency_key 去重：重复提交相同 idempotency_key 不得二次执行命令
        counter_file = tmp_path / "run_count.txt"
        script = f"open({str(counter_file)!r}, 'a', encoding='utf-8').write('1\\n')"
        first_res = await bridge.exec_on_host(
            "node-exec-1",
            capability="linux_shell",
            action="run",
            args={"argv": [sys.executable, "-c", script]},
            call_id="call_idem_a",
            idempotency_key="idem_once_only",
        )
        assert first_res.status == "ok"
        second_res = await bridge.exec_on_host(
            "node-exec-1",
            capability="linux_shell",
            action="run",
            args={"argv": [sys.executable, "-c", script]},
            call_id="call_idem_b",
            idempotency_key="idem_once_only",
        )
        assert second_res.status == "ok"
        assert counter_file.read_text(encoding="utf-8").splitlines() == ["1"]

        # 3. 实跑长任务 + host.exec.cancel 终止进程树 + 二次 cancel 幂等返回终态不报错
        long_task = asyncio.create_task(
            bridge.exec_on_host(
                "node-exec-1",
                capability="linux_shell",
                action="run",
                args={"argv": [sys.executable, "-c", "import time; print('started', flush=True); time.sleep(30)"]},
                call_id="call_cancel_me",
                idempotency_key="idem_cancel_me",
                timeout_sec=30.0,
            )
        )
        # 等待进程启动并输出第一行
        for _ in range(100):
            if executor.active_job_count > 0:
                break
            await asyncio.sleep(0.02)
        await asyncio.sleep(0.1)

        cancel_res_1 = await bridge.cancel_exec("node-exec-1", "call_cancel_me", reason="user_abort")
        assert cancel_res_1.status == "cancelled"

        cancelled_outcome = await asyncio.wait_for(long_task, timeout=5.0)
        assert cancelled_outcome.status == "cancelled"

        # 幂等再次 cancel 已结束任务 -> 返回终态而非抛错
        cancel_res_2 = await bridge.cancel_exec("node-exec-1", "call_cancel_me", reason="duplicate_cancel")
        assert cancel_res_2.already_finished is True
        assert cancel_res_2.status == "cancelled"
    finally:
        sess_sub.close()
        agent.request_stop()
        await node_transport.close()
        await asyncio.gather(agent_task, server_task, return_exceptions=True)
        await bridge.close()
        await hub.close()


async def test_node_executor_capability_gate_and_tiered_artifact_upload(tmp_path: Path) -> None:
    """验证节点能力开关强拦截，以及 `<= 256 KB` 内联 / `> 256 KB` 走 HTTP 上传分层策略。"""
    # 1. 分层策略单测
    assert should_inline_artifact(DEFAULT_MAX_INLINE_ARTIFACT_BYTES) is True
    assert should_inline_artifact(DEFAULT_MAX_INLINE_ARTIFACT_BYTES + 1) is False

    small_ref = build_inline_artifact_ref(name="small.txt", data=b"hello", mime_type="text/plain; charset=utf-8")
    assert small_ref.inline_base64 is not None
    assert small_ref.mime_type == "text/plain"

    # 超过 256 KB 试图内联 -> Pydantic 校验拒绝
    with pytest.raises(ValidationError):
        HostExecArtifactRef(
            name="huge.bin",
            size_bytes=DEFAULT_MAX_INLINE_ARTIFACT_BYTES + 1,
            inline_base64="AAAA",
        )

    # 2. local_fs 读取小文件走内联，大文件（> 256 KB）走 HTTP 上传器返回 artifact_id
    small_file = tmp_path / "small.log"
    small_file.write_bytes(b"small-content")
    large_file = tmp_path / "large.bin"
    large_payload = b"X" * (DEFAULT_MAX_INLINE_ARTIFACT_BYTES + 1024)
    large_file.write_bytes(large_payload)

    uploaded_calls: list[tuple[str, int, str]] = []

    async def _fake_uploader(data: bytes, name: str, mime_type: str) -> HostExecArtifactRef:
        uploaded_calls.append((name, len(data), mime_type))
        return HostExecArtifactRef(
            name=name,
            mime_type=mime_type,
            size_bytes=len(data),
            artifact_id="hart_uploaded_001",
            sha256=hashlib.sha256(data).hexdigest(),
        )

    executor = NodeExecutor(
        enabled_capabilities=("local_fs",),
        workspace_root=tmp_path,
        artifact_uploader=_fake_uploader,
    )

    # 未开启的能力（docker_ops）直接拒绝
    async def _noop_chunk(_chunk: HostExecChunkParams) -> None:
        return None

    finishes: list[HostExecFinishParams] = []

    async def _record_finish(fin: HostExecFinishParams) -> None:
        finishes.append(fin)

    with pytest.raises(ValueError, match="not enabled"):
        await executor.start_exec(
            HostExecStartParams(
                call_id="c_denied",
                idempotency_key="k_denied",
                capability="docker_ops",
                action="ps",
            ),
            lease_epoch=1,
            emit_chunk=_noop_chunk,
            emit_finish=_record_finish,
        )

    # 小文件内联
    await executor.start_exec(
        HostExecStartParams(
            call_id="c_small",
            idempotency_key="k_small",
            capability="local_fs",
            action="read",
            args={"path": "small.log", "mime_type": "text/plain"},
        ),
        lease_epoch=1,
        emit_chunk=_noop_chunk,
        emit_finish=_record_finish,
    )
    # 大文件走 HTTP 上传
    await executor.start_exec(
        HostExecStartParams(
            call_id="c_large",
            idempotency_key="k_large",
            capability="local_fs",
            action="read",
            args={"path": "large.bin", "mime_type": "application/octet-stream"},
        ),
        lease_epoch=1,
        emit_chunk=_noop_chunk,
        emit_finish=_record_finish,
    )
    for _ in range(50):
        if len(finishes) == 2:
            break
        await asyncio.sleep(0.02)
    assert len(finishes) == 2

    by_id = {f.call_id: f for f in finishes}
    assert by_id["c_small"].artifacts[0].inline_base64 is not None
    assert by_id["c_small"].artifacts[0].artifact_id is None

    assert by_id["c_large"].artifacts[0].artifact_id == "hart_uploaded_001"
    assert by_id["c_large"].artifacts[0].inline_base64 is None
    assert uploaded_calls == [("large.bin", len(large_payload), "application/octet-stream")]

    # 未找到任务 cancel 幂等返回 not_found
    nf = await executor.cancel_exec(HostExecCancelParams(call_id="does_not_exist"))
    assert nf.status == "not_found"
    assert nf.already_finished is True


async def test_post_host_artifacts_auth_cross_node_403_size_limit_50mb_and_traversal_guard(tmp_path: Path) -> None:
    """验证 `POST /v1/hosts/{host_id}/artifacts` 鉴权隔离、跨节点越权 403、50 MB 限流与路径穿越/Junction 防护。"""
    db = Database(tmp_path)
    await db.init()
    hub = RealtimeHub(ws_token="admin-secret")  # noqa: S106
    lifespan = LifespanCoordinator(shutdown_grace_sec=5.0)
    # 使用 2048 字节配置验证真实流式超限中断，同时单独验证 50 MB 默认常量与 Content-Length 拦截
    bridge_cfg = HostBridgeConfig(max_artifact_bytes=2048)
    bridge = HostBridge(
        ws_manager=hub.ws,
        config=bridge_cfg,
        hub=hub,
        lifespan=lifespan,
        artifacts_root=tmp_path / "artifacts" / "remote",
    )
    identity_store = ServerIdentityStore(tmp_path / "server_identity.json")
    device_svc = DeviceAuthService(db, identity_store, ws_kicker=hub.ws)

    # 签发 3 个设备凭据：ui_client、node_a（拥有 host-a）、node_b（试图越权上传到 host-a）
    ui_pair = await device_svc.create_pairing_code(CreatePairingCodeRequest(role="ui_client", label="Mac UI"))
    node_a_pair = await device_svc.create_pairing_code(CreatePairingCodeRequest(role="execution_node", label="Node A"))
    node_b_pair = await device_svc.create_pairing_code(CreatePairingCodeRequest(role="execution_node", label="Node B"))

    ui_ex = await device_svc.exchange_pairing_code(
        PairingExchangeRequest(
            code=parse_pairing_uri(ui_pair.uri).code,
            challenge=b64url_encode_nopad(os.urandom(16)),
            device_name="Mac UI",
            platform="macos",
        ),
        client_ip="127.0.0.1",
    )
    node_a_ex = await device_svc.exchange_pairing_code(
        PairingExchangeRequest(
            code=parse_pairing_uri(node_a_pair.uri).code,
            challenge=b64url_encode_nopad(os.urandom(16)),
            device_name="Node A",
            platform="linux",
            host_id="host-a",
        ),
        client_ip="127.0.0.1",
    )
    node_b_ex = await device_svc.exchange_pairing_code(
        PairingExchangeRequest(
            code=parse_pairing_uri(node_b_pair.uri).code,
            challenge=b64url_encode_nopad(os.urandom(16)),
            device_name="Node B",
            platform="linux",
            host_id="host-b",
        ),
        client_ip="127.0.0.1",
    )

    # 将 host-a 注册为 node_a_ex.device_id 持有的在线执行节点
    ws_a = FakeWebSocketTransport()
    serve_a = asyncio.create_task(
        bridge.serve_connection(
            ws_a,
            presented_token=node_a_ex.device_token,
            verifier=lambda _t: True,
            device_id=node_a_ex.device_id,
            enable_heartbeat=False,
        )
    )
    ws_a.push_json(
        {
            "jsonrpc": "2.0",
            "id": "reg-a",
            "method": "host.register",
            "params": {
                "host_id": "host-a",
                "display_name": "Cloud Node A",
                "capabilities": ["linux_shell"],
                "node_kind": "headless_node",
                "os": "linux",
                "arch": "x86_64",
            },
        }
    )
    for _ in range(50):
        if bridge.registry.is_alive("host-a"):
            break
        await asyncio.sleep(0.01)

    app = FastAPI()
    register_exception_handlers(app)
    v1 = APIRouter(prefix="/v1")
    v1.include_router(browser_ws_router)
    v1.include_router(host_artifacts_router)
    app.include_router(v1)
    rt = mount_test_runtime(
        app,
        host_bridge=bridge,
        lifespan=lifespan,
        token=b"admin-secret",
        realtime_hub=hub,
        database=db,
        ws_enable_heartbeat=False,
    )
    rt.modules.device_auth_service = device_svc  # type: ignore[attr-defined]

    try:
        transport = httpx.ASGITransport(app=app)
        async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
            # 1. GET /v1/hosts 包含全部扩展字段（由 ui_client 读取）
            hosts_resp = await client.get("/v1/hosts", headers={"Authorization": f"Bearer {ui_ex.device_token}"})
            assert hosts_resp.status_code == 200
            item = hosts_resp.json()["items"][0]
            assert item["host_id"] == "host-a"
            assert item["display_name"] == "Cloud Node A"
            assert item["device_id"] == node_a_ex.device_id
            assert item["node_kind"] == "headless_node"
            assert item["os"] == "linux"
            assert item["arch"] == "x86_64"
            assert item["transport"] == "direct"
            assert item["active_jobs"] == 0
            assert item["lease_epoch"] == 1

            # 2. 未鉴权 -> 401
            assert (await client.post("/v1/hosts/host-a/artifacts", content=b"abc")).status_code == 401

            # 3. ui_client 拒返 403
            ui_up = await client.post(
                "/v1/hosts/host-a/artifacts",
                headers={"Authorization": f"Bearer {ui_ex.device_token}"},
                content=b"abc",
            )
            assert ui_up.status_code == 403

            # 4. 另一个 execution_node（node_b）跨节点上传到 host-a -> 拒返 403！
            cross_up = await client.post(
                "/v1/hosts/host-a/artifacts",
                headers={"Authorization": f"Bearer {node_b_ex.device_token}"},
                content=b"stolen",
            )
            assert cross_up.status_code == 403

            # 5. host-a 本身（device_id 匹配）流式上传成功 -> 201 + 准确 sha256 与落盘文件
            body = b"compiled-binary-payload-12345"
            ok_up = await client.post(
                "/v1/hosts/host-a/artifacts",
                headers={
                    "Authorization": f"Bearer {node_a_ex.device_token}",
                    "Content-Type": "application/octet-stream",
                },
                content=body,
            )
            assert ok_up.status_code == 201
            up_json = ok_up.json()
            assert up_json["artifact_id"].startswith("hart_")
            assert up_json["sha256"] == hashlib.sha256(body).hexdigest()
            assert up_json["size_bytes"] == len(body)
            assert up_json["mime_type"] == "application/octet-stream"
            saved_file = tmp_path / "artifacts" / "remote" / "host-a" / f"{up_json['artifact_id']}.bin"
            assert saved_file.read_bytes() == body

            # 6. 通过 make_http_artifact_uploader 端到端上传
            uploader = make_http_artifact_uploader(
                endpoint="http://test",
                host_id="host-a",
                device_token=node_a_ex.device_token,
                http_transport=transport,
            )
            ref = await uploader(b"helper-upload", "build.log", "text/plain")
            assert ref.artifact_id is not None
            assert ref.size_bytes == len(b"helper-upload")

            # 7. 超出上限（流式超限 & Content-Length 超限）-> 413 且无残留 .part 临时文件
            too_big_resp = await client.post(
                "/v1/hosts/host-a/artifacts",
                headers={"Authorization": f"Bearer {node_a_ex.device_token}"},
                content=b"A" * 2049,
            )
            assert too_big_resp.status_code == 413
            assert too_big_resp.json()["error"]["code"] == "PAYLOAD_TOO_LARGE"
            part_files = list((tmp_path / "artifacts" / "remote" / "host-a").glob("*.part"))
            assert part_files == []

            # 8. 无 Content-Length 的 chunked 流式超限同样拦截 413
            async def _oversized_stream() -> AsyncIterator[bytes]:
                yield b"B" * 1500
                yield b"B" * 1000

            chunked_resp = await client.post(
                "/v1/hosts/host-a/artifacts",
                headers={"Authorization": f"Bearer {node_a_ex.device_token}"},
                content=_oversized_stream(),
            )
            assert chunked_resp.status_code == 413

        # 9. 默认 50 MB 上限校验
        default_store = HostArtifactStore(tmp_path / "default_store")
        assert default_store.max_bytes == 50 * 1024 * 1024

        async def _over_50mb_stream() -> AsyncIterator[bytes]:
            chunk = b"0" * (1024 * 1024)
            for _ in range(51):
                yield chunk

        with pytest.raises(PayloadTooLargeError):
            await default_store.save_stream(host_id="host-a", chunks=_over_50mb_stream())
    finally:
        ws_a.push_eof()
        if not serve_a.done():
            serve_a.cancel()
        await bridge.close()
        await hub.close()
        await db.close()


async def test_host_artifact_store_rejects_traversal_ads_and_ntfs_junction(tmp_path: Path) -> None:
    """验证产物存储拒绝路径穿越、NTFS ADS、Windows 扩展前缀、符号链接与 NTFS Directory Junction。"""
    for bad_host in (
        "../escape",
        "host/sub",
        "host\\sub",
        "host:stream",
        "host::$DATA",
        "\\\\?\\C:\\Windows",
        "host.",
        "CON",
    ):
        with pytest.raises(InvalidRequestError):
            validate_safe_host_id(bad_host)

    remote_root = tmp_path / "junction_test_root"
    remote_root.mkdir(parents=True, exist_ok=True)
    outside_dir = tmp_path / "outside_target"
    outside_dir.mkdir(parents=True, exist_ok=True)
    link_dir = remote_root / "evil-host"

    def _create_link() -> None:
        if sys.platform == "win32":
            import _winapi

            _winapi.CreateJunction(str(outside_dir), str(link_dir))
        else:
            os.symlink(outside_dir, link_dir)

    def _remove_link() -> None:
        if os.path.lexists(link_dir):
            if sys.platform == "win32":
                os.rmdir(link_dir)
            else:
                os.unlink(link_dir)

    await asyncio.to_thread(_create_link)
    try:
        jstore = HostArtifactStore(remote_root)

        async def _tiny() -> AsyncIterator[bytes]:
            yield b"nope"

        with pytest.raises(InvalidRequestError):
            await jstore.save_stream(host_id="evil-host", chunks=_tiny())
    finally:
        await asyncio.to_thread(_remove_link)
