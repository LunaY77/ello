"""显式开启才验证飞书长连接与同一消息的立即去重。"""

import asyncio
import hashlib
import json
import os
from uuid import uuid4

import pytest

from ello.connectors.feishu_api import Credentials, FeishuAPI
from ello.connectors.feishu_socket import listen
from ello.core.connectors import FeishuConfig


@pytest.mark.live
@pytest.mark.skipif(os.getenv("ELLO_FEISHU_LIVE") != "1", reason="未启用飞书实投")
async def test_live_feishu():
    config = FeishuConfig(owner_open_ids=("${ELLO_FEISHU_OWNER_OPEN_ID}",))
    creds = Credentials(config)
    if not creds.ready:
        pytest.skip("缺少飞书凭据")
    api = FeishuAPI(creds)
    if not await api.token():
        pytest.fail("未取得 token")
    print("已取得 tenant token")
    ready = asyncio.Event()

    async def ignore(message):
        raise ValueError("联调不消费来信")

    task = asyncio.create_task(listen(config, ready.set, ignore))
    waiter = asyncio.create_task(ready.wait())
    try:
        done, _ = await asyncio.wait([task, waiter], timeout=50, return_when=asyncio.FIRST_COMPLETED)
        if waiter not in done:
            pytest.fail("长连接未建立")
    finally:
        for job in (task, waiter):
            job.cancel()
        await asyncio.gather(task, waiter, return_exceptions=True)
    print("长连接已建立并关闭")
    content = {"zh_cn": {"title": "", "content": [[{"tag": "md", "text": "[Ello 联调测试] 飞书渠道即时去重验证。"}]]}}
    body = dict(
        receive_id=creds.owners[0],
        msg_type="post",
        content=json.dumps(content),
        uuid=hashlib.sha256(uuid4().bytes).hexdigest()[:32],
    )

    async def send():
        status, data = await api.post("im/v1/messages", body, {"receive_id_type": "open_id"})
        if status != 200 or data.get("code") != 0 or not (data.get("data") or {}).get("message_id"):
            pytest.fail(f"飞书未确认 post (HTTP {status})")
        return data["data"]["message_id"]

    original = await send()
    print("post 已获 message_id")
    if await send() != original:
        pytest.fail("同一 uuid 返回了不同的消息 ID，停止联调")
    print("同一 uuid 返回相同 message_id")
