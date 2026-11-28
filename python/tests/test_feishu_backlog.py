"""停用、缺凭据和重启均不丢失待发送队列里的回复。"""

import asyncio
import json
from datetime import timedelta
from typing import cast

import httpx

from ello.connectors.feishu_api import FeishuSender
from ello.core.connectors import FeishuConfig
from ello.services.shell import Shell
from tests.support import db_one, db_query, db_scalar
from tests.test_feishu import transport
from tests.test_shell import Clock, settle, setup


async def test_disabled_worker_and_backlog(tmp_path, monkeypatch):
    config = FeishuConfig(app_id_env="B4_ID", app_secret_env="B4_SECRET", owner_open_ids=("ou_fixture",))
    monkeypatch.setenv("B4_ID", "fixture-id")
    monkeypatch.setenv("B4_SECRET", "fixture-secret")
    shell = setup(tmp_path)
    clock = cast(Clock, shell.db.clock)
    shell.refresh_models()
    try:
        for channel in ("feishu", "app"):
            sid = await shell.inbox.create_session()
            await shell.inbox.write(channel, "question", "owner.message", sid, dict(text="你好", reply_to="original"))
            clock.now += timedelta(seconds=3)
            await shell.worker.tick()
            await settle(shell)
        assert [tuple(r) for r in db_query(shell, "SELECT channel,status,attempts FROM outbox ORDER BY id")] == [
            ("feishu", "pending", 0),
            ("app", "sent", 0),
        ]
        assert (await shell.health())["counts"]["outbox_pending"] == 1
    finally:
        await asyncio.gather(*shell.worker.titles)
        await shell.assembly.close()
        await shell.db.close()

    reopened = setup(tmp_path)
    sent = []

    def handle(r):
        sent.append((r.url.path, json.loads(r.content)))
        return httpx.Response(200, json={"code": 0, "data": {"message_id": "receipt"}})

    reopened.register_connector(FeishuSender(config, transport(config, handle)))
    cast(Clock, reopened.db.clock).now = clock.now
    try:
        assert await reopened.outbox.tick()
        assert sent[0][0].endswith("/original/reply")
        assert db_scalar(reopened, "SELECT status FROM outbox WHERE channel='feishu'") == "sent"
    finally:
        await reopened.assembly.close()
        await reopened.db.close()


async def test_missing_credentials_preserve_budget(tmp_path, monkeypatch):
    from ello.assembly import Paths, build

    (tmp_path / "config.toml").write_text("""[models.roles]
primary="fake"
[models.profiles.fake]
api_model="fake"
base_url="https://example.invalid/v1"
api_key="test"
[connectors.feishu]
app_id_env="B4_TEST_APP"
app_secret_env="B4_TEST_SECRET"
owner_open_ids=["${B4_TEST_OWNER}"]
""")
    monkeypatch.setenv("B4_TEST_APP", "private-test-value")
    for name in ("B4_TEST_SECRET", "B4_TEST_OWNER"):
        monkeypatch.delenv(name, raising=False)
    clock = Clock()
    shell = Shell(build(Paths(tmp_path)), clock)
    try:
        shell.refresh_models()
        oid = await shell.outbox.put(
            session_id=await shell.inbox.create_session(),
            run_id=None,
            kind="notice",
            channel="feishu",
            text="积压",
            idem_key="key",
        )
        for _ in range(12):
            await shell.outbox.tick()
            clock.now += timedelta(hours=1)
        row = db_one(shell, "SELECT status,attempts FROM outbox WHERE id=?", (oid,))
        assert row is not None and tuple(row) == ("pending", 0)
        health = await shell.health()
        error = health["connectors"]["feishu"]["error"]
        assert health["status"] == "degraded" and "B4_TEST_SECRET" in error and "B4_TEST_OWNER" in error
        assert "B4_TEST_APP" not in error and "private-test-value" not in str(health)
    finally:
        await shell.assembly.close()
        await shell.db.close()
    monkeypatch.setenv("B4_TEST_SECRET", "test-only")
    monkeypatch.setenv("B4_TEST_OWNER", "ou_fixture")
    shell = Shell(build(Paths(tmp_path)), clock)
    try:

        def handle(r):
            if r.url.path.endswith("/internal"):
                return httpx.Response(200, json={"code": 0, "tenant_access_token": "test", "expire": 3600})
            return httpx.Response(200, json={"code": 0, "data": {"message_id": "sent"}})

        assert shell.feishu
        shell.feishu.api.transport = httpx.MockTransport(handle)
        assert await shell.outbox.tick()
        assert db_scalar(shell, "SELECT status FROM outbox WHERE id=?", (oid,)) == "sent"
    finally:
        await shell.assembly.close()
        await shell.db.close()
