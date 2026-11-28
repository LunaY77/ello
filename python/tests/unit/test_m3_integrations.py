"""M3 连接器（Feishu）与 Harness（psutil/ClaudeCode/NativeRun）回归测试。"""

import asyncio
import json
from pathlib import Path
from types import SimpleNamespace
from typing import Any, cast

import httpx
import pytest

from ello.connectors import Delivery, DeliveryError
from ello.connectors.feishu import FeishuSource
from ello.connectors.feishu_api import Credentials, FeishuAPI, FeishuSender
from ello.connectors.feishu_socket import _drain_stderr, _handle_stdout_line, admitted
from ello.core.connectors import FeishuConfig
from ello.harness import HarnessRequest, RunInput
from ello.harness.claude_code import ClaudeCodeHarness, ClaudeRun
from ello.harness.native import NativeRun
from ello_agent import AgentDefinition
from ello_agent.session import JsonlSessionStore
from tests.test_shell import setup


def _feishu_config(monkeypatch: pytest.MonkeyPatch) -> FeishuConfig:
    cred_var = "M3_FEISHU_CRED_VAR"
    monkeypatch.setenv("M3_FEISHU_ID", "cli_test_id")
    monkeypatch.setenv(cred_var, "sec_super_secret_token")
    return FeishuConfig(
        app_id_env="M3_FEISHU_ID",
        app_secret_env=cred_var,
        owner_open_ids=("ou_owner",),
        chunk_chars=100,
    )


async def test_feishu_token_refresh_retry_on_expired_code(monkeypatch: pytest.MonkeyPatch) -> None:
    """CR-070: 缓存的 tenant_access_token 提前失效时应清缓存刷新并重试一次。"""
    config = _feishu_config(monkeypatch)
    tokens_issued: list[str] = []
    auth_headers: list[str] = []

    def handler(request: httpx.Request) -> httpx.Response:
        if request.url.path.endswith("/tenant_access_token/internal"):
            tok = f"tok-{len(tokens_issued) + 1}"
            tokens_issued.append(tok)
            return httpx.Response(200, json={"code": 0, "tenant_access_token": tok, "expire": 3600})
        auth_headers.append(request.headers.get("Authorization", ""))
        if len(auth_headers) == 1:
            return httpx.Response(200, json={"code": 99991663, "msg": "token expired"})
        return httpx.Response(200, json={"code": 0, "data": {"message_id": "mid-refreshed"}})

    api = FeishuAPI(Credentials(config), httpx.MockTransport(handler), clock=lambda: 0.0)
    try:
        sender = FeishuSender(config, api)
        mid = await sender.send(Delivery(1, 0, "idem-1", "sid-1", "notice", "hello", None))
        assert mid == "mid-refreshed"
        assert tokens_issued == ["tok-1", "tok-2"]
        assert auth_headers == ["Bearer tok-1", "Bearer tok-2"]
    finally:
        await api.aclose()


async def test_feishu_token_refresh_retry_exhausted_raises_rejected(monkeypatch: pytest.MonkeyPatch) -> None:
    """CR-070: 刷新令牌重试后仍报失效，应返回 rejected 而非 unknown。"""
    config = _feishu_config(monkeypatch)

    def handler(request: httpx.Request) -> httpx.Response:
        if request.url.path.endswith("/tenant_access_token/internal"):
            return httpx.Response(200, json={"code": 0, "tenant_access_token": "tok", "expire": 3600})
        return httpx.Response(401, json={"code": 99991663})

    api = FeishuAPI(Credentials(config), httpx.MockTransport(handler), clock=lambda: 0.0)
    try:
        sender = FeishuSender(config, api)
        with pytest.raises(DeliveryError) as exc_info:
            await sender.send(Delivery(1, 0, "idem-2", "sid-1", "notice", "hello", None))
        assert exc_info.value.outcome == "rejected"
    finally:
        await api.aclose()


async def test_feishu_poison_pill_events_consumed(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> None:
    """CR-074: 毒丸事件（缺字段/空指针/非法 JSON/畸形结构）应记日志并消费，不抛异常触发无限重投。"""
    assert admitted(None, ("ou_owner",)) is False
    assert admitted(SimpleNamespace(sender=None, message=None), ("ou_owner",)) is False
    assert admitted(SimpleNamespace(sender=SimpleNamespace(sender_id=None), message=None), ("ou_owner",)) is False

    config = _feishu_config(monkeypatch)
    shell = setup(tmp_path)

    def handler(request: httpx.Request) -> httpx.Response:
        if request.url.path.endswith("/tenant_access_token/internal"):
            return httpx.Response(200, json={"code": 0, "tenant_access_token": "tok", "expire": 3600})
        return httpx.Response(200, json={"code": 0})

    api = FeishuAPI(Credentials(config), httpx.MockTransport(handler), clock=lambda: 0.0)
    source = FeishuSource(config, api, shell.outbox, shell.zone, shell.approvals)
    try:
        poison_messages: list[dict[str, Any]] = [
            {},
            {"message_id": "", "message_type": "text", "content": "{}"},
            {"message_id": "m1", "message_type": "text", "content": None},
            {"message_id": "m2", "message_type": "text", "content": "{not-json"},
            {"message_id": "m3", "message_type": "text", "content": "[]"},
            {"message_id": "m4", "message_type": "text", "content": json.dumps({"text": None})},
            {"message_id": "m5", "message_type": "post", "content": json.dumps({"content": "not-a-list"})},
            {"message_id": "m6", "message_type": "post", "content": json.dumps({"zh_cn": "not-a-dict"})},
            {
                "message_id": "m7",
                "message_type": "file",
                "content": json.dumps({"file_size": "bad-int"}),
            },
        ]
        for msg in poison_messages:
            await source.receive(shell.inbox, msg)

        # 验证 socket stdout 行处理器也消费非法 JSON 与 malformed 标记而不写 failed
        reader = asyncio.StreamReader()
        reader.feed_data(b"not-json\n")
        reader.feed_data(b'{"malformed": "missing_event"}\n')
        reader.feed_eof()
        written: list[bytes] = []

        class FakeStdin:
            def write(self, data: bytes) -> None:
                written.append(data)

            async def drain(self) -> None:
                pass

        async def noop_receive(_msg: dict[str, Any]) -> None:
            raise AssertionError("poison pill should not reach receive")

        while line := await reader.readline():
            await _handle_stdout_line(line, noop_receive, cast(asyncio.StreamWriter, FakeStdin()))
        assert written == []
    finally:
        await api.aclose()
        await shell.db.close()


async def test_feishu_socket_stderr_sanitized(monkeypatch: pytest.MonkeyPatch) -> None:
    """CR-075: 飞书长连接子进程 stderr 应记录脱敏日志，不泄露应用密钥或 sk-* token。"""
    from loguru import logger

    config = _feishu_config(monkeypatch)
    creds = Credentials(config)
    warnings: list[str] = []
    sink_id = logger.add(lambda m: warnings.append(m.record["message"]), level="WARNING")
    stream = asyncio.StreamReader()
    stream.feed_data(b"error with sec_super_secret_token and sk-abcdef123456\n")
    stream.feed_eof()
    try:
        await _drain_stderr(stream, creds)
        assert len(warnings) == 1
        assert "sec_super_secret_token" not in warnings[0]
        assert "sk-abcdef123456" not in warnings[0]
        assert "***" in warnings[0]
    finally:
        logger.remove(sink_id)


async def test_claude_run_stop_skips_recycled_pid(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> None:
    """CR-067: 子进程已退出并被 wait 回收后，_stop() 不得再向旧 PID 发信号。"""
    import ello.harness.claude_code as cc_mod

    called = False

    async def fail_if_called(pid: int, grace: float) -> None:
        nonlocal called
        called = True
        raise AssertionError(f"should not signal exited pid {pid}")

    monkeypatch.setattr(cc_mod, "stop_process_group", fail_if_called)

    run = object.__new__(ClaudeRun)
    run.proc = cast(
        asyncio.subprocess.Process,
        SimpleNamespace(pid=99999, returncode=0, wait=lambda: asyncio.sleep(0)),
    )
    run.stop_task = None
    await run._stop()
    assert called is False


async def test_claude_run_pre_start_cancel_race(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> None:
    """CR-068: 启动前已取消时不应拉起子进程；启动后立即取消也不应进入 _exchange。"""
    import ello.harness.claude_code as cc_mod
    from ello.harness import ExecutionBoundary

    shell = setup(tmp_path)
    store = JsonlSessionStore(tmp_path / "sessions")
    harness = ClaudeCodeHarness(shell.db, store, "fake-claude")
    req = HarnessRequest(
        run_id="run-cancel-1",
        session_id="a" * 32,
        harness_ref=None,
        definition=AgentDefinition(name="claude-coder", description="test"),
        cwd=tmp_path,
        boundary=ExecutionBoundary("workspace", tmp_path, (tmp_path,), {}),
        inputs=(RunInput("input-1", "hello"),),
        raw=None,
        model=None,
    )

    spawned = False

    async def fake_spawn(*args: object, **kwargs: object) -> object:
        nonlocal spawned
        spawned = True
        raise AssertionError("cancelled before launch should not spawn")

    monkeypatch.setattr(asyncio, "create_subprocess_exec", fake_spawn)
    try:
        run = await harness.start(req)
        await run.cancel()
        result = await run.result()
        assert result.status == "cancelled"
        assert spawned is False

        # 第二种竞态：进程刚启动但 self.cancelled 在 _exchange 前已置位
        exchanged = False

        class FakeProc:
            pid = 12345
            returncode = 0
            stdin = None
            stdout = asyncio.StreamReader()
            stderr = asyncio.StreamReader()

            def __init__(self) -> None:
                self.stdout.feed_eof()
                self.stderr.feed_eof()

            async def wait(self) -> int:
                return 0

        async def fake_spawn_then_cancel(*args: object, **kwargs: object) -> FakeProc:
            run2.cancelled = True
            return FakeProc()

        async def fake_set_pid(run_id: str, pid: int) -> None:
            pass

        async def fail_exchange(*args: object, **kwargs: object) -> object:
            nonlocal exchanged
            exchanged = True
            raise AssertionError("should not enter _exchange when cancelled")

        monkeypatch.setattr(asyncio, "create_subprocess_exec", fake_spawn_then_cancel)
        monkeypatch.setattr(cc_mod.ClaudeRun, "_exchange", fail_exchange)
        req2 = HarnessRequest(
            run_id="run-cancel-2",
            session_id="b" * 32,
            harness_ref=None,
            definition=AgentDefinition(name="claude-coder", description="test"),
            cwd=tmp_path,
            boundary=ExecutionBoundary("workspace", tmp_path, (tmp_path,), {}),
            inputs=(RunInput("input-2", "hello"),),
            raw=None,
            model=None,
        )
        run2 = await harness.start(req2)
        monkeypatch.setattr(run2.runs, "set_harness_pid", fake_set_pid)
        res2 = await run2.result()
        assert res2.status == "cancelled"
        assert exchanged is False
    finally:
        await shell.db.close()


async def test_native_run_steer_returns_false_when_closing(tmp_path: Path) -> None:
    """CR-073: NativeRun 在关闭窗口（_closing=True）调用 steer() 应返回 False 且不再入队。"""
    from ello.harness import ExecutionBoundary

    steered: list[object] = []
    closing_entered = asyncio.Event()
    allow_close = asyncio.Event()

    class FakeSession:
        async def steer(self, content: object, *, idempotency_id: str) -> None:
            steered.append((content, idempotency_id))

        async def stream(self, _prompt: object, *, run_id: str):
            if False:
                yield None

        def withdraw_inputs(self) -> None:
            pass

        async def close(self) -> None:
            closing_entered.set()
            await allow_close.wait()

        async def cancel(self) -> None:
            pass

    req = HarnessRequest(
        run_id="run-native-1",
        session_id="sess-native-1",
        harness_ref=None,
        definition=AgentDefinition(name="ello", description="test"),
        cwd=tmp_path,
        boundary=ExecutionBoundary("workspace", tmp_path, (tmp_path,), {}),
        inputs=(),
        raw=None,
        model=None,
    )
    run = NativeRun(cast(Any, FakeSession()), req)
    await asyncio.wait_for(closing_entered.wait(), timeout=2.0)
    accepted = await run.steer(RunInput("in-late", "late message"))
    assert accepted is False
    assert steered == []
    allow_close.set()
    await run.result()
