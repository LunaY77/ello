"""事件写入、路由与交付时的展示格式。"""

import asyncio
import json
import sqlite3
from datetime import datetime, tzinfo
from pathlib import Path
from typing import Any

from loguru import logger

from ello.db import Database
from ello_agent import UserInput, new_session_id
from ello_agent.images import image_part
from ello_agent.messages import text_part


class Inbox:
    def __init__(self, db: Database):
        self.db = db
        self.wake = asyncio.Event()

    def create_session(self, title: str | None = None, *, timer_id: int | None = None) -> str:
        with self.db.transaction() as sql:
            sid = new_session_id(self.db.clock())
            sql.execute(
                "INSERT INTO sessions(id,agent,harness,title,timer_id,cwd,created_at,updated_at) "
                "VALUES(?,'ello','native',?,?,?,utc_now(),utc_now())",
                (sid, title, timer_id, str(self.db.home / "workspace")),
            )
            return sid

    def current(self, channel: str, *, new: bool = False) -> str:
        with self.db.transaction() as sql:
            existing = sql.execute("SELECT session_id FROM routes WHERE channel=?", (channel,)).fetchone()
            if existing and not new:
                return existing[0]
            sid = self.create_session()
            sql.execute("INSERT OR REPLACE INTO routes VALUES(?,?,utc_now())", (channel, sid))
            return sid

    def write(self, source: str, external_id: str, kind: str, session_id: str, payload: dict[str, Any]) -> int | None:
        with self.db.transaction() as sql:
            row = sql.execute(
                "INSERT INTO events(source,external_id,kind,session_id,payload,created_at,updated_at) "
                "VALUES(?,?,?,?,?,utc_now(),utc_now()) ON CONFLICT(source,external_id) DO NOTHING "
                "RETURNING id",
                (source, external_id, kind, session_id, json.dumps(payload)),
            ).fetchone()
            if row:
                logger.debug("事件入队 id={} source={} kind={} session_id={}", row[0], source, kind, session_id)
                self.db.notify("session", session_id)
                self.wake.set()
                return row[0]
            logger.debug("忽略重复事件 source={} external_id={} session_id={}", source, external_id, session_id)
            return None


def render(
    row: sqlite3.Row,
    home: Path,
    now: datetime,
    zone: tzinfo,
    *,
    image_paths: bool = False,
    approval: sqlite3.Row | None = None,
) -> UserInput:
    payload = json.loads(row["payload"])
    owner = row["kind"] == "owner.message"

    def local(at: datetime) -> str:
        text = at.astimezone(zone).strftime("%Y-%m-%d %H:%M %z")
        return text[:-2] + ":" + text[-2:]

    channel = payload.get("channel", row["source"])
    lines = [
        f'<event kind="{row["kind"]}" channel="{channel}" time="{local(now)} {now.astimezone(zone):%a}" '
        f'reply="{"expected" if owner else "not_expected"}">'
    ]
    if owner:
        lines.append(payload["text"])
        lines.extend(
            f"[file] {home.absolute() / f['path']} ({f['name']}, {f['size']} bytes)" for f in payload.get("files", [])
        )
        lines.extend(
            f"[earlier message from you, sent {local(datetime.fromisoformat(m['sent_at']))}] {m['text']}"
            for m in payload.get("carried", [])
        )
    elif row["kind"] == "approval.answered" and approval is not None:
        status = approval["status"]
        detail = approval["result"] or ("执行失败。" if status == "failed" else "")
        lines.extend([f"[approval {payload['call_id']} {status}]", detail])
    elif row["kind"] == "timer.due":
        lines.append(payload["prompt"])
        if payload.get("timer_kind") == "schedule":
            lines.append(f"[schedule] {payload['name']}")
            lines.extend(
                f"[sent before, {local(datetime.fromisoformat(m['sent_at']))}] {m['text']}"
                for m in payload.get("previous", [])
            )
    elif row["kind"] == "delegation.task":
        lines.append(payload["task"])
    elif row["kind"] == "delegation.done":
        lines.extend(
            [
                f"[delegation {payload['call_id']} {payload['agent']} {payload['status']}]",
                payload["final_text"] or payload.get("error") or "",
            ]
        )
    else:
        raise ValueError("不支持的事件种类")
    if image_paths:
        lines.extend(f"[image] {home / i['path']}" for i in payload.get("images", []))
    text = "\n".join([*lines, "</event>"])
    return (
        [text_part(text), *(image_part((home / i["path"]).read_bytes(), i["media_type"]) for i in payload["images"])]
        if not image_paths and payload.get("images")
        else text
    )
