"""原生工具的许可判定、主人回答和已经批准的调用队列。"""

import asyncio
import hashlib
import hmac
import json
import os
import sqlite3
from collections.abc import Awaitable, Callable
from dataclasses import dataclass
from fnmatch import fnmatch
from pathlib import Path
from typing import Literal

from loguru import logger

from ello.core.settings import PermissionsConfig
from ello_agent.errors import ElloError
from ello_agent.messages import JsonObject, Message
from ello_agent.tools import ToolContext

from .inbox import Inbox
from .outbox import Outbox

UNCERTAIN = "已批准，但执行时外壳重启，结果未知，请先检查"


def _snapshot_version(ctx: ToolContext | None, name: str, arguments: JsonObject) -> str | None:
    if ctx is None or name not in ("edit", "write"):
        return None
    path = Path(os.path.normpath(ctx.env.cwd / arguments["file_path"]))
    return json.dumps(ctx.file_state.snapshot(path))


def args_digest(tool: str, arguments: str) -> str:
    """计算工具名与原始参数的 SHA-256 摘要，用于审批单防篡改校验。"""
    return hashlib.sha256(f"{tool}\n{arguments}".encode()).hexdigest()


def decide(rules: PermissionsConfig, tool: str, arguments: JsonObject) -> Literal["allow", "ask", "deny"]:
    """拒绝优先；命令模式匹配去掉首尾空白后的整条命令。"""
    if tool in rules.deny_tools:
        return "deny"
    if tool in rules.ask_tools or (
        tool == "bash" and any(fnmatch(arguments["command"].strip(), p) for p in rules.ask_bash)
    ):
        return "ask"
    return "allow"


class AlreadyAnswered(Exception):
    """主人已回答这张审批单。"""


@dataclass(frozen=True)
class ApprovalExecution:
    """审批通过后的单次工具执行结果。"""

    ok: bool
    output: str


class Approvals:
    def __init__(self, inbox: Inbox, outbox: Outbox, rules: PermissionsConfig):
        self.db, self.inbox, self.outbox, self.rules = inbox.db, inbox, outbox, rules
        self.wake = asyncio.Event()

    async def gate(self, sid: str, rid: str, call: JsonObject, ctx: ToolContext | None = None) -> Message | None:
        name, cid, raw = call["name"], call["call_id"], call.get("arguments") or ""
        existing = self.db.sql.execute(
            "SELECT id FROM approvals WHERE session_id=? AND call_id=?", (sid, cid)
        ).fetchone()
        if existing:
            return self._submitted(cid, existing[0])
        arguments = json.loads(raw or "{}")
        decision = decide(self.rules, name, arguments)
        if decision == "allow":
            return None
        if decision == "deny":
            return Message.tool(cid, "这个操作被主人的规则禁止。", outcome="failed")
        with self.db.transaction() as sql:
            read_version = _snapshot_version(ctx, name, arguments)
            summary = f"{name} {raw}"[:200]
            digest = args_digest(name, raw)
            aid = sql.execute(
                "INSERT INTO approvals(session_id,run_id,call_id,tool,arguments,args_hash,summary,created_at,"
                "updated_at,read_version) VALUES(?,?,?,?,?,?,?,utc_now(),utc_now(),?)",
                (sid, rid, cid, name, raw, digest, summary, read_version),
            ).lastrowid
            self.outbox.put(
                session_id=sid,
                run_id=rid,
                channel="feishu" if "feishu" in self.outbox.senders else "app",
                kind="approval",
                idem_key=f"approval:{aid}",
                text=f"需要你批准 #{aid}：{summary}。回复「同意 {aid}」或「拒绝 {aid}」。",
            )
            return self._submitted(cid, aid)

    @staticmethod
    def _submitted(cid: str, aid: int | None) -> Message:
        return Message.tool(
            cid,
            f"已提交主人审批（#{aid}），不要重试或换别的方式做同一件事；结果会作为新消息到来。",
            metadata={"approval_id": aid},
        )

    def _event(self, row: sqlite3.Row, status: Literal["denied", "executed", "failed", "uncertain"]) -> None:
        aid = row["id"]
        self.inbox.write(
            "approval",
            f"approval:{aid}",
            "approval.answered",
            row["session_id"],
            dict(
                approval_id=aid,
                call_id=row["call_id"],
                tool=row["tool"],
                decision="denied" if status == "denied" else "allowed",
                status=status,
            ),
        )

    def answer(self, aid: int, allow: bool, via: Literal["app", "feishu"], *, message_id: str | None = None) -> None:
        with self.db.transaction() as sql:
            row = sql.execute("SELECT * FROM approvals WHERE id=?", (aid,)).fetchone()
            if not row:
                raise KeyError(aid)
            if row["status"] != "pending":
                raise AlreadyAnswered
            sql.execute(
                "UPDATE approvals SET status=?,decided_via=?,answer_mid=?,result=?,updated_at=utc_now() WHERE id=?",
                ("allowed" if allow else "denied", via, message_id, None if allow else "主人已拒绝。", aid),
            )
            if not allow:
                self._event(row, "denied")
        if allow:
            self.wake.set()

    def recover(self) -> None:
        with self.db.transaction() as sql:
            for row in sql.execute("SELECT * FROM approvals WHERE status='executing' ORDER BY id").fetchall():
                sql.execute(
                    "UPDATE approvals SET status='uncertain',result=?,updated_at=utc_now() WHERE id=?",
                    (UNCERTAIN, row["id"]),
                )
                self._event(row, "uncertain")

    async def run(self, execute: Callable[[sqlite3.Row], Awaitable[ApprovalExecution]]) -> None:
        while True:
            self.wake.clear()
            with self.db.transaction() as sql:
                row = sql.execute("SELECT * FROM approvals WHERE status='allowed' ORDER BY id LIMIT 1").fetchone()
                if row:
                    sql.execute("UPDATE approvals SET status='executing',updated_at=utc_now() WHERE id=?", (row["id"],))
            if not row:
                await self.wake.wait()
                continue
            expected = args_digest(row["tool"], row["arguments"] or "")
            if not hmac.compare_digest(row["args_hash"] or "", expected):
                logger.warning(
                    "审批单 {} 参数摘要校验不通过（session_id={} run_id={} tool={}）",
                    row["id"],
                    row["session_id"],
                    row["run_id"],
                    row["tool"],
                )
                execution = ApprovalExecution(False, "执行失败：审批参数摘要校验不通过。")
            else:
                try:
                    execution = await execute(row)
                except ElloError as exc:
                    execution = ApprovalExecution(False, f"执行失败（{exc.code.value}）：{exc.message}")
                except Exception as exc:  # noqa: BLE001  # 审批执行循环隔离未知异常
                    logger.exception(
                        "审批单 {} 执行异常 (session_id={} tool={})",
                        row["id"],
                        row["session_id"],
                        row["tool"],
                    )
                    execution = ApprovalExecution(False, f"执行失败（{type(exc).__name__}）")
            status: Literal["executed", "failed"] = "executed" if execution.ok else "failed"
            logger.info("审批单 {} 执行完成 status={} session_id={}", row["id"], status, row["session_id"])
            with self.db.transaction() as sql:
                sql.execute(
                    "UPDATE approvals SET status=?,result=?,updated_at=utc_now() WHERE id=?",
                    (status, execution.output[:8000], row["id"]),
                )
                self._event(row, status)
