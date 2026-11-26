"""逐字草稿只在当前请求期间驻留；每个订阅独立追赶。"""

import asyncio
from collections.abc import Generator
from contextlib import contextmanager
from typing import Any

from ello.harness import ModelEvent


class Drafts:
    def __init__(self):
        self.drafts: dict[str, tuple[str, dict[tuple[str, int], str]]] = {}
        self.listeners: dict[str, set[asyncio.Queue[dict[str, Any]]]] = {}

    def full(self, sid: str) -> dict[str, Any]:
        rid, items = self.drafts[sid]
        return {
            "event": "full",
            "run_id": rid,
            "items": [{"kind": k, "item_index": i, "text": t} for (k, i), t in items.items()],
        }

    def publish(self, sid: str, rid: str, event: ModelEvent) -> None:
        if event.kind in ("retry", "end"):
            self.drafts.pop(sid, None)
            data = {"event": "discard" if event.kind == "retry" else "end", "run_id": rid}
        else:
            existing: tuple[str, dict[tuple[str, int], str]] | None = self.drafts.get(sid)
            if existing is None or existing[0] != rid:
                existing = (rid, {})
                self.drafts[sid] = existing
            _, items = existing
            key = event.kind, event.item_index
            items[key] = items.get(key, "") + event.text
            data = {
                "event": "delta",
                "run_id": rid,
                "kind": event.kind,
                "item_index": event.item_index,
                "text": event.text,
            }
        for q in self.listeners.get(sid, ()):
            if q.full():
                while not q.empty():
                    q.get_nowait()
                q.put_nowait(self.full(sid) if sid in self.drafts else data)
            else:
                q.put_nowait(data)

    @contextmanager
    def subscribe(self, sid: str) -> Generator[asyncio.Queue[dict[str, Any]]]:
        q: asyncio.Queue[dict[str, Any]] = asyncio.Queue(256)
        listeners = self.listeners.setdefault(sid, set())
        listeners.add(q)
        try:
            if sid in self.drafts:
                q.put_nowait(self.full(sid))
            yield q
        finally:
            listeners.remove(q)
            if not listeners:
                del self.listeners[sid]
