"""在临时系统目录中验证时区选择和它对日程、投递的影响。"""

import json
import shutil
from datetime import UTC, datetime
from pathlib import Path
from zoneinfo import TZPATH

import pytest
from loguru import logger

from ello.assembly import Paths, build
from ello.services.shell import Shell


@pytest.mark.parametrize(
    ("mode", "expected"),
    [
        ("link", "Asia/Shanghai"),
        ("text", "Asia/Tokyo"),
        ("copy", "Asia/Shanghai"),
        ("config", "Europe/Berlin"),
        ("env", "America/New_York"),
        ("missing", "UTC"),
    ],
)
async def test_timezone_selection(tmp_path, monkeypatch, mode, expected):
    etc = tmp_path / "etc"
    etc.mkdir()
    home = tmp_path / "home"
    home.mkdir()
    monkeypatch.setenv("ELLO_HOME", str(home))
    monkeypatch.delenv("TZ", raising=False)
    config = 'timezone="Europe/Berlin"\n' if mode == "config" else ""
    (home / "config.toml").write_text(config + '[models]\nsource="file"\n')
    (home / "config.toml").chmod(0o600)
    if mode in ("env", "config"):
        monkeypatch.setenv("TZ", "America/New_York")
    if mode in ("text", "link", "env", "config"):
        (etc / "timezone").write_text("Asia/Tokyo\n")
    if mode != "missing":
        source = next(path for root in TZPATH if (path := Path(root) / "Asia/Shanghai").is_file())
        if mode == "link":
            (etc / "localtime").symlink_to(source)
        else:
            shutil.copyfile(source, etc / "localtime")
    now = datetime(2026, 11, 23, 15, 30, tzinfo=UTC)
    s = Shell(build(Paths(home)), clock=lambda: now, system_etc=etc)
    try:
        s.refresh_models()
        health = s.health()
        if mode == "copy":
            assert health["quiet_hours"] == dict(active=True, until="2026-11-24T00:00:00.000Z")
            sid = s.inbox.create_session("时区回归")
            with s.db.transaction():
                rid = s.worker.create_run(sid)
            message = s.outbox.send_message(rid, "remind", "提醒")
            assert message["deferred_until"] == "2026-11-24T08:00:00+08:00"
            assert not await s.outbox.tick()
            timer = s.timers.schedule(None, "本地午夜", "测试", "0 0 * * *", created_by="system")
            assert timer["next_fire_at"] == "2026-11-23T16:00:00.000Z"
            assert s.timers.list_active()[0]["next_fire_local"] == "2026-11-24T00:00:00+08:00"
        assert health["timezone"] == expected
        await logger.complete()
        records = [json.loads(line)["record"] for line in (home / "logs/ello.log").read_text().splitlines()]
        warnings = [r["message"] for r in records if r["level"]["name"] == "WARNING" and "UTC" in r["message"]]
        if mode == "missing":
            assert len(warnings) == 1 and "config.toml" in warnings[0] and "timezone" in warnings[0]
        else:
            assert not warnings
    finally:
        s.db.sql.close()
        await s.assembly.close()
