# pyright: strict
"""飞书长连接子进程隔离收发器：向上游透传任意 `sender_open_id`（`peer_id`）并由控制面动态鉴权。"""

from __future__ import annotations

import asyncio
import contextlib
import importlib
import json
import logging
import sys
import threading
from collections.abc import Awaitable, Callable
from queue import Queue
from typing import Any, cast

from ello.core.logging import log
from ello.services.realtime.redaction import SecretRedactor
from ello_agent.environment import resolve_argv_executable
from ello_agent.errors import ElloError

type SocketReceiveCallback = Callable[[dict[str, Any]], Awaitable[None]]
type SocketConnectedCallback = Callable[[], Awaitable[None]]
type SocketListenFn = Callable[
    [str, str, SocketConnectedCallback, SocketReceiveCallback, SecretRedactor], Awaitable[None]
]

_CONNECT_TIMEOUT_SEC = 45.0
_STOP_GRACE_SEC = 3.0
_RECEIVE_ERRORS = (ElloError, RuntimeError, OSError, ValueError, TypeError, LookupError, TimeoutError)


def _safe_attr(obj: object, *names: str) -> object:
    current: object = obj
    for name in names:
        if current is None:
            return None
        current = getattr(current, name, None)
    return current


def _extract_mentions(message_obj: object) -> dict[str, str]:
    raw_mentions = getattr(message_obj, "mentions", None)
    if not isinstance(raw_mentions, list):
        return {}
    mentions: dict[str, str] = {}
    for item in cast(list[object], raw_mentions):
        key = getattr(item, "key", None)
        name = getattr(item, "name", None)
        if isinstance(key, str) and key and isinstance(name, str) and name:
            mentions[key] = name
    return mentions


class _WsClientStub:
    def __init__(self, app_id: str, app_secret: str, *, event_handler: Any, auto_reconnect: bool) -> None:
        pass

    async def _connect(self) -> None:
        pass

    async def _receive_message_loop(self) -> None:
        pass

    def start(self) -> None:
        pass


def _child_main() -> None:
    """隔离运行官方 `lark_oapi` 长连接循环，将标准事件行写至 stdout 并等待父进程确认。"""
    logging.disable(logging.CRITICAL)
    lark: Any = importlib.import_module("lark_oapi")
    ws_client_mod: Any = importlib.import_module("lark_oapi.ws.client")
    base_client: type[_WsClientStub] = ws_client_mod.Client

    init_line = sys.stdin.buffer.readline()
    creds_obj = json.loads(init_line.decode("utf-8"))
    app_id = str(creds_obj.get("app_id", ""))
    app_secret = str(creds_obj.get("app_secret", ""))
    replies: Queue[bytes] = Queue()
    shutdown_event = threading.Event()

    def _watch_parent() -> None:
        for line in sys.stdin.buffer:
            replies.put(line.strip())
        shutdown_event.set()
        replies.put(b"eof")

    threading.Thread(target=_watch_parent, daemon=True).start()

    def _receive(data: Any) -> None:
        event = getattr(data, "event", None)
        if event is None:
            print(json.dumps({"malformed": "missing_event"}), flush=True)
            return
        sender_open_id = _safe_attr(event, "sender", "sender_id", "open_id")
        msg = getattr(event, "message", None)
        message_id = getattr(msg, "message_id", None)
        message_type = getattr(msg, "message_type", None)
        chat_type = getattr(msg, "chat_type", None)
        if (
            not isinstance(sender_open_id, str)
            or not sender_open_id
            or not isinstance(message_id, str)
            or not message_id
            or not isinstance(message_type, str)
            or not message_type
        ):
            print(json.dumps({"malformed": "missing_fields"}), flush=True)
            return
        payload: dict[str, object] = {
            "sender_open_id": sender_open_id,
            "chat_type": chat_type if isinstance(chat_type, str) else "p2p",
            "chat_id": getattr(msg, "chat_id", None),
            "message_id": message_id,
            "message_type": message_type,
            "parent_id": getattr(msg, "parent_id", None),
            "content": getattr(msg, "content", None),
            "mentions": _extract_mentions(msg),
        }
        print(json.dumps(payload, ensure_ascii=False), flush=True)
        ack = replies.get()
        if ack != b"ok":
            raise ValueError("Parent did not acknowledge event")

    class _ManagedSocket(base_client):
        async def _connect(self) -> None:
            await super()._connect()
            print('"connected"', flush=True)

        async def _receive_message_loop(self) -> None:
            await super()._receive_message_loop()

    handler = lark.EventDispatcherHandler.builder("", "").register_p2_im_message_receive_v1(_receive).build()
    _ManagedSocket(app_id, app_secret, event_handler=handler, auto_reconnect=False).start()


async def _drain_stderr(stream: asyncio.StreamReader, redactor: SecretRedactor, extra_secrets: tuple[str, ...]) -> None:
    while line := await stream.readline():
        text = line.decode("utf-8", errors="replace").rstrip("\r\n")
        if text:
            cleaned = redactor.redact_text(text[:2000], extra_secrets=extra_secrets)
            log.warning("飞书长连接子进程 stderr 输出", event_name="feishu_socket_stderr", output=cleaned)


async def _handle_stdout_line(
    line: bytes,
    receive: SocketReceiveCallback,
    stdin: asyncio.StreamWriter,
) -> None:
    try:
        parsed: object = json.loads(line)
    except (ValueError, UnicodeDecodeError) as exc:
        log.warning("飞书长连接子进程输出非法 JSON 行，已忽略", event_name="feishu_socket_bad_json", error=str(exc))
        return
    if not isinstance(parsed, dict):
        return
    message = cast(dict[str, Any], parsed)
    if "malformed" in message:
        log.warning(
            "收到格式异常的飞书事件，已跳过",
            event_name="feishu_socket_malformed_event",
            reason=str(message["malformed"]),
        )
        return
    ack = b"ok\n"
    try:
        await receive(message)
    except _RECEIVE_ERRORS:
        log.exception("飞书事件处理失败，拒绝 ACK", event_name="feishu_event_handler_failed")
        ack = b"failed\n"
    stdin.write(ack)
    await stdin.drain()


async def _terminate_process(proc: asyncio.subprocess.Process) -> None:
    if proc.returncode is not None:
        return
    with contextlib.suppress(ProcessLookupError):
        proc.terminate()
    try:
        await asyncio.wait_for(proc.wait(), timeout=_STOP_GRACE_SEC)
    except TimeoutError:
        if proc.returncode is None:
            with contextlib.suppress(ProcessLookupError):
                proc.kill()
        await proc.wait()


async def run_feishu_socket(
    app_id: str,
    app_secret: str,
    on_connected: SocketConnectedCallback,
    on_message: SocketReceiveCallback,
    redactor: SecretRedactor,
) -> None:
    """运行一次隔离的飞书长连接子进程；断开或取消时彻底回收子进程与 stderr 任务。"""
    launch_argv = resolve_argv_executable((sys.executable, "-I", "-m", __name__))
    proc = await asyncio.create_subprocess_exec(
        *launch_argv,
        stdin=asyncio.subprocess.PIPE,
        stdout=asyncio.subprocess.PIPE,
        stderr=asyncio.subprocess.PIPE,
        limit=4 * 1024 * 1024,
    )
    if proc.stdin is None or proc.stdout is None or proc.stderr is None:
        await _terminate_process(proc)
        raise RuntimeError("Feishu socket subprocess pipes are unavailable")

    stderr_task = asyncio.create_task(
        _drain_stderr(proc.stderr, redactor, (app_id, app_secret)),
        name="feishu-socket-stderr",
    )
    try:
        init_payload = json.dumps({"app_id": app_id, "app_secret": app_secret}).encode("utf-8") + b"\n"
        proc.stdin.write(init_payload)
        await proc.stdin.drain()
        async with asyncio.timeout(_CONNECT_TIMEOUT_SEC):
            banner = await proc.stdout.readline()
            if banner.rstrip(b"\r\n") != b'"connected"':
                return
        await on_connected()
        async for line in proc.stdout:
            await _handle_stdout_line(line, on_message, proc.stdin)
    finally:
        with contextlib.suppress(OSError, RuntimeError):
            proc.stdin.close()
        await _terminate_process(proc)
        stderr_task.cancel()
        with contextlib.suppress(asyncio.CancelledError):
            await stderr_task


if __name__ == "__main__":
    _child_main()


__all__ = [
    "SocketConnectedCallback",
    "SocketListenFn",
    "SocketReceiveCallback",
    "run_feishu_socket",
]
