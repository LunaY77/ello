"""隔离长连接 SDK 的全局事件循环；Ello 服务提交事件后才允许 SDK 回执。"""

import asyncio
import contextlib
import hashlib
import importlib
import json
import logging
import os
import re
import sys
import threading
from collections.abc import Awaitable, Callable
from queue import Queue
from typing import Any, cast

from ello.core.connectors import FeishuConfig

from .feishu_api import Credentials

_MIN_SECRET_LEN = 6


def _safe_attr(obj: object, *names: str) -> object:
    cur: object = obj
    for name in names:
        if cur is None:
            return None
        cur = getattr(cur, name, None)
    return cur


def _sanitize_stderr(text: str, creds: Credentials) -> str:
    cleaned = re.sub(r"sk-[A-Za-z0-9_-]+", "sk-***", text)
    secrets = [s for s in (creds.app, creds.secret) if len(s) >= _MIN_SECRET_LEN]
    for secret in sorted(secrets, key=len, reverse=True):
        cleaned = cleaned.replace(secret, "***")
    return cleaned


def admitted(event: object, owners: tuple[str, ...]) -> bool:
    """校验飞书事件是否来自白名单用户的私聊，防御性处理缺失字段。"""
    open_id = _safe_attr(event, "sender", "sender_id", "open_id")
    chat_type = _safe_attr(event, "message", "chat_type")
    return isinstance(open_id, str) and open_id in owners and chat_type == "p2p"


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


class _WsClient:
    def __init__(self, app_id: str, app_secret: str, *, event_handler: Any, auto_reconnect: bool) -> None:
        pass

    async def _connect(self) -> None:
        pass

    async def _receive_message_loop(self) -> None:
        pass

    def start(self) -> None:
        pass


def _child() -> None:
    logging.disable(logging.CRITICAL)
    lark: Any = importlib.import_module("lark_oapi")
    ws_client_mod: Any = importlib.import_module("lark_oapi.ws.client")
    base_client: type[_WsClient] = ws_client_mod.Client

    config = FeishuConfig.model_validate_json(sys.stdin.buffer.readline())
    creds = Credentials(config)
    replies: Queue[bytes] = Queue()

    def watch_parent() -> None:
        for line in sys.stdin.buffer:
            replies.put(line.strip())
        os._exit(0)

    threading.Thread(target=watch_parent, daemon=True).start()

    def receive(data: Any) -> None:
        event = getattr(data, "event", None)
        if event is None:
            print(json.dumps({"malformed": "missing_event"}), flush=True)
            return
        if not admitted(event, creds.owners):
            raw_open_id = _safe_attr(event, "sender", "sender_id", "open_id")
            raw_chat_id = _safe_attr(event, "message", "chat_id")
            ids = [
                raw_open_id if isinstance(raw_open_id, str) else "",
                raw_chat_id if isinstance(raw_chat_id, str) else "",
            ]
            print(
                json.dumps({"ignored": [hashlib.sha256(v.encode()).hexdigest()[:12] for v in ids]}),
                flush=True,
            )
            return
        msg = getattr(event, "message", None)
        message_id = getattr(msg, "message_id", None)
        message_type = getattr(msg, "message_type", None)
        if not isinstance(message_id, str) or not message_id or not isinstance(message_type, str) or not message_type:
            print(json.dumps({"malformed": "missing_message_fields"}), flush=True)
            return
        payload: dict[str, object] = {
            k: getattr(msg, k, None) for k in ("message_id", "message_type", "parent_id", "content")
        }
        payload["mentions"] = _extract_mentions(msg)
        print(json.dumps(payload), flush=True)
        if replies.get() != b"ok":
            raise ValueError("事件未写入")

    class Socket(base_client):
        async def _connect(self) -> None:
            await super()._connect()
            print('"connected"', flush=True)

        async def _receive_message_loop(self) -> None:
            try:
                await super()._receive_message_loop()
            finally:
                os._exit(1)

    handler = lark.EventDispatcherHandler.builder("", "").register_p2_im_message_receive_v1(receive).build()
    Socket(creds.app, creds.secret, event_handler=handler, auto_reconnect=False).start()


async def _drain_stderr(stream: asyncio.StreamReader, creds: Credentials) -> None:
    from loguru import logger

    while line := await stream.readline():
        text = line.decode(errors="replace").rstrip("\r\n")
        if text:
            logger.warning("飞书长连接子进程 stderr: {}", _sanitize_stderr(text[:2000], creds))


async def _handle_stdout_line(
    line: bytes,
    receive: Callable[[dict[str, Any]], Awaitable[None]],
    stdin: asyncio.StreamWriter,
) -> None:
    from loguru import logger

    try:
        parsed: object = json.loads(line)
    except (ValueError, UnicodeDecodeError) as exc:
        logger.warning("飞书长连接子进程输出非法的 JSON 行，已忽略: {}", exc)
        return
    if not isinstance(parsed, dict):
        logger.warning("飞书长连接子进程输出非对象消息，已忽略")
        return
    message = cast(dict[str, Any], parsed)
    if "ignored" in message:
        ignored = message["ignored"]
        if isinstance(ignored, list):
            ignored_list = cast(list[object], ignored)
            if len(ignored_list) == 2:
                logger.info("忽略飞书事件 open_id#={} chat_id#={}", ignored_list[0], ignored_list[1])
        return
    if "malformed" in message:
        logger.warning("收到格式异常的飞书毒丸事件 ({})，已消费跳过", message["malformed"])
        return
    try:
        await receive(message)
    except Exception as exc:  # 入库失败需通知子进程拒绝 ACK，触发飞书重投
        logger.exception("飞书事件未写入，等待重新投递: {}", exc)
        stdin.write(b"failed\n")
    else:
        stdin.write(b"ok\n")
    await stdin.drain()


async def listen(
    config: FeishuConfig,
    connected: Callable[[], None],
    receive: Callable[[dict[str, Any]], Awaitable[None]],
) -> None:
    """运行一次连接；断开返回，由来源安排重连。"""
    creds = Credentials(config)
    proc = await asyncio.create_subprocess_exec(
        sys.executable,
        "-I",
        "-m",
        __name__,
        stdin=asyncio.subprocess.PIPE,
        stdout=asyncio.subprocess.PIPE,
        stderr=asyncio.subprocess.PIPE,
        limit=4 * 1024 * 1024,
    )
    if proc.stdin is None or proc.stdout is None or proc.stderr is None:
        raise RuntimeError("飞书长连接子进程管道未就绪")
    stderr_task = asyncio.create_task(_drain_stderr(proc.stderr, creds))
    try:
        proc.stdin.write(config.model_dump_json().encode() + b"\n")
        await proc.stdin.drain()
        async with asyncio.timeout(45):
            if await proc.stdout.readline() != b'"connected"\n':
                return
        connected()
        async for line in proc.stdout:
            await _handle_stdout_line(line, receive, proc.stdin)
    finally:
        proc.stdin.close()
        if proc.returncode is None:
            with contextlib.suppress(ProcessLookupError):
                proc.kill()
        await proc.wait()
        stderr_task.cancel()
        with contextlib.suppress(asyncio.CancelledError):
            await stderr_task


if __name__ == "__main__":
    _child()
