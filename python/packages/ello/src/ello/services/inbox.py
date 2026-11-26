"""事件写入、路由与交付时的展示格式。"""

import asyncio
import json
from datetime import datetime, tzinfo
from pathlib import Path
from typing import Any

from loguru import logger

from ello.db import Approval, Database, Event
from ello.repositories import EventRepository, RouteRepository, SessionRepository
from ello_agent import UserInput, new_session_id
from ello_agent.images import image_part
from ello_agent.messages import text_part


class Inbox:
    """控制面统一入站收件箱：负责会话路由与幂等事件入库。"""

    def __init__(self, db: Database) -> None:
        self.db = db
        self.sessions = SessionRepository(db)
        self.routes = RouteRepository(db)
        self.events = EventRepository(db)
        self.wake = asyncio.Event()

    async def create_session(self, title: str | None = None, *, timer_id: int | None = None) -> str:
        """创建新的原生主助手会话并返回会话 ID。"""
        sid = new_session_id(self.db.clock())
        await self.sessions.create(
            sid=sid,
            agent="ello",
            harness="native",
            title=title,
            timer_id=timer_id,
            cwd=str(self.db.home / "workspace"),
        )
        return sid

    async def current(self, channel: str, *, new: bool = False) -> str:
        """获取渠道当前绑定的会话；若不存在或要求新建则原子切换路由。"""
        async with self.db.uow():
            existing = await self.routes.get_session_id(channel)
            if existing and not new:
                return existing
            sid = await self.create_session()
            await self.routes.set_route(channel, sid)
            return sid

    async def write(
        self,
        source: str,
        external_id: str,
        kind: str,
        session_id: str,
        payload: dict[str, Any],
    ) -> int | None:
        """幂等写入入站事件；首次插入时唤醒调度器并返回事件 ID。"""
        eid = await self.events.write_idempotent(
            source=source,
            external_id=external_id,
            kind=kind,
            session_id=session_id,
            payload=json.dumps(payload),
        )
        if eid is not None:
            logger.debug("事件入队 id={} source={} kind={} session_id={}", eid, source, kind, session_id)
            self.wake.set()
            return eid
        logger.debug("忽略重复事件 source={} external_id={} session_id={}", source, external_id, session_id)
        return None


def render(
    row: Event,
    home: Path,
    now: datetime,
    zone: tzinfo,
    *,
    image_paths: bool = False,
    approval: Approval | None = None,
) -> UserInput:
    """将数据库事件行渲染为带本地时间戳的 <event> XML 用户输入。"""
    payload = json.loads(row.payload)
    owner = row.kind == "owner.message"

    def local(at: datetime) -> str:
        text = at.astimezone(zone).strftime("%Y-%m-%d %H:%M %z")
        return text[:-2] + ":" + text[-2:]

    channel = payload.get("channel", row.source)
    lines = [
        f'<event kind="{row.kind}" channel="{channel}" time="{local(now)} {now.astimezone(zone):%a}" '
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
    elif row.kind == "approval.answered":
        status = approval.status if approval is not None else payload.get("status", "failed")
        detail = (approval.result if approval is not None else None) or ("执行失败。" if status == "failed" else "")
        lines.extend([f"[approval {payload['call_id']} {status}]", detail])
    elif row.kind == "timer.due":
        lines.append(payload["prompt"])
        if payload.get("timer_kind") == "schedule":
            lines.append(f"[schedule] {payload['name']}")
            lines.extend(
                f"[sent before, {local(datetime.fromisoformat(m['sent_at']))}] {m['text']}"
                for m in payload.get("previous", [])
            )
    elif row.kind == "delegation.task":
        lines.append(payload["task"])
    elif row.kind == "delegation.done":
        lines.extend(
            [
                f"[delegation {payload['call_id']} {payload['agent']} {payload['status']}]",
                payload["final_text"] or payload.get("error") or "",
            ]
        )
    else:
        raise ValueError("不支持的事件种类")
    if image_paths:
        lines.extend(f"[image] {home.absolute() / i['path']}" for i in payload.get("images", []))
    text = "\n".join([*lines, "</event>"])
    return (
        [
            text_part(text),
            *(image_part((home.absolute() / i["path"]).read_bytes(), i["media_type"]) for i in payload["images"]),
        ]
        if not image_paths and payload.get("images")
        else text
    )
