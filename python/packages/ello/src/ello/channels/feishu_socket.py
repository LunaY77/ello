"""隔离长连接 SDK 的全局事件循环；外壳提交事件后才允许 SDK 回执。"""

import asyncio
import hashlib
import json
import logging
import os
import sys
import threading
from queue import Queue

from ello.core.settings import FeishuConfig

from .feishu_api import Credentials


def admitted(event, owners):
    return event.sender.sender_id.open_id in owners and event.message.chat_type == "p2p"


def _child():
    logging.disable(logging.CRITICAL)
    import lark_oapi as lark
    from lark_oapi.ws.client import Client

    config = FeishuConfig.model_validate_json(sys.stdin.buffer.readline())
    creds = Credentials(config)
    replies = Queue()

    def watch_parent():
        for line in sys.stdin.buffer:
            replies.put(line.strip())
        os._exit(0)

    threading.Thread(target=watch_parent, daemon=True).start()

    def receive(data):
        if not admitted(data.event, creds.owners):
            ids = [data.event.sender.sender_id.open_id, data.event.message.chat_id]
            print(
                json.dumps({"ignored": [hashlib.sha256((v or "").encode()).hexdigest()[:12] for v in ids]}), flush=True
            )
            return
        m = data.event.message
        message = {k: getattr(m, k, None) for k in ("message_id", "message_type", "parent_id", "content")}
        message["mentions"] = {item.key: item.name for item in m.mentions or [] if item.key and item.name}
        print(json.dumps(message), flush=True)
        if replies.get() != b"ok":
            raise ValueError("事件未写入")

    class Socket(Client):
        async def _connect(self):
            await super()._connect()
            print('"connected"', flush=True)

        async def _receive_message_loop(self):
            try:
                await super()._receive_message_loop()
            finally:
                os._exit(1)

    handler = lark.EventDispatcherHandler.builder("", "").register_p2_im_message_receive_v1(receive).build()
    Socket(creds.app, creds.secret, event_handler=handler, auto_reconnect=False).start()


async def listen(config, connected, receive):
    """运行一次连接；断开返回，由来源安排重连。"""
    from loguru import logger

    proc = await asyncio.create_subprocess_exec(
        sys.executable,
        "-I",
        "-m",
        __name__,
        stdin=asyncio.subprocess.PIPE,
        stdout=asyncio.subprocess.PIPE,
        stderr=asyncio.subprocess.DEVNULL,
        limit=4 * 1024 * 1024,
    )
    assert proc.stdin and proc.stdout
    try:
        proc.stdin.write(config.model_dump_json().encode() + b"\n")
        await proc.stdin.drain()
        async with asyncio.timeout(45):
            if await proc.stdout.readline() != b'"connected"\n':
                return
        connected()
        async for line in proc.stdout:
            message = json.loads(line)
            if "ignored" in message:
                logger.info("忽略飞书事件 open_id#={} chat_id#={}", *message["ignored"])
                continue
            try:
                await receive(message)
            except Exception:
                logger.exception("飞书事件未写入，等待重新投递")
                proc.stdin.write(b"failed\n")
            else:
                proc.stdin.write(b"ok\n")
            await proc.stdin.drain()
    finally:
        proc.stdin.close()
        if proc.returncode is None:
            try:
                proc.kill()
            except ProcessLookupError:
                pass
        await proc.wait()


if __name__ == "__main__":
    _child()
