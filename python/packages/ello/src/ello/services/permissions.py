"""原生工具的权限判定、用户批复和已批准的调用队列。"""

import asyncio
import hashlib
import hmac
import json
import os
from collections.abc import Awaitable, Callable
from dataclasses import dataclass
from fnmatch import fnmatch
from pathlib import Path
from typing import Literal

from loguru import logger

from ello.core.settings import PermissionsConfig
from ello.db import Approval
from ello.repositories import ApprovalRepository
from ello_agent.errors import ElloError
from ello_agent.messages import JsonObject, Message
from ello_agent.tools import ToolContext

from .inbox import Inbox
from .outbox import Outbox

UNCERTAIN = "已批准，但执行时服务重启，结果未知，请先检查"


def _snapshot_version(ctx: ToolContext | None, name: str, arguments: JsonObject) -> str | None:
    if ctx is None or name not in ("edit", "write"):
        return None
    path = Path(os.path.normpath(ctx.env.cwd / arguments["file_path"]))
    return json.dumps(ctx.file_state.snapshot(path))


def args_digest(tool: str, arguments: str) -> str:
    """计算工具名与原始参数的 SHA-256 摘要，用于审批防篡改校验。"""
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
    """用户已批复这条审批。"""


@dataclass(frozen=True)
class ApprovalExecution:
    """审批通过后的单次工具执行结果。"""

    ok: bool
    output: str


class Approvals:
    """工具权限门禁：创建审批、批复、崩溃恢复与已批准执行队列。"""

    def __init__(self, inbox: Inbox, outbox: Outbox, rules: PermissionsConfig) -> None:
        self.db, self.inbox, self.outbox, self.rules = inbox.db, inbox, outbox, rules
        self.repo = ApprovalRepository(self.db)
        self.wake = asyncio.Event()

    async def gate(self, sid: str, rid: str, call: JsonObject, ctx: ToolContext | None = None) -> Message | None:
        """在工具执行前判定是否放行、直接拒绝或挂起等待你审批。"""
        name, cid, raw = call["name"], call["call_id"], call.get("arguments") or ""
        existing = await self.repo.get_by_session_call(sid, cid)
        if existing is not None:
            return self._submitted(cid, existing.id)
        arguments = json.loads(raw or "{}")
        decision = decide(self.rules, name, arguments)
        if decision == "allow":
            return None
        if decision == "deny":
            return Message.tool(cid, "这个操作被用户的规则禁止。", outcome="failed")
        async with self.db.uow():
            read_version = _snapshot_version(ctx, name, arguments)
            summary = f"{name} {raw}"[:200]
            digest = args_digest(name, raw)
            created = await self.repo.create(
                session_id=sid,
                run_id=rid,
                call_id=cid,
                tool=name,
                arguments=raw,
                args_hash=digest,
                summary=summary,
                read_version=read_version,
            )
            last_source = await self.inbox.events.last_owner_message_for_session(sid)
            preferred = last_source.source if last_source is not None else None
            await self.outbox.put(
                session_id=sid,
                run_id=rid,
                channel=self.outbox.default_channel(active_only=True, preferred=preferred),
                kind="approval",
                idem_key=f"approval:{created.id}",
                text=f"需要你批准 #{created.id}：{summary}。回复「同意 {created.id}」或「拒绝 {created.id}」。",
            )
            return self._submitted(cid, created.id)

    @staticmethod
    def _submitted(cid: str, aid: int | None) -> Message:
        return Message.tool(
            cid,
            f"已提交审批，等待你审批（#{aid}），不要重试或以其他方式重复执行；结果会作为新消息到来。",
            metadata={"approval_id": aid},
        )

    async def _event(self, row: Approval, status: Literal["denied", "executed", "failed", "uncertain"]) -> None:
        aid = row.id
        await self.inbox.write(
            "approval",
            f"approval:{aid}",
            "approval.answered",
            row.session_id,
            {
                "approval_id": aid,
                "call_id": row.call_id,
                "tool": row.tool,
                "decision": "denied" if status == "denied" else "allowed",
                "status": status,
            },
        )

    async def answer(
        self, aid: int, allow: bool, via: Literal["app", "feishu", "qq"], *, message_id: str | None = None
    ) -> None:
        """记录用户对审批的允许或拒绝决定。"""
        async with self.db.uow():
            row = await self.repo.get(aid)
            if row is None:
                raise KeyError(aid)
            if row.status != "pending":
                raise AlreadyAnswered
            await self.repo.update_fields(
                aid,
                status="allowed" if allow else "denied",
                decided_via=via,
                answer_mid=message_id,
                result=None if allow else "用户已拒绝。",
            )
            if not allow:
                await self._event(row, "denied")
        if allow:
            self.wake.set()

    async def recover(self) -> None:
        """重启恢复时将崩溃前正在 executing 的审批标为 uncertain 并回写事件。"""
        async with self.db.uow():
            for row in await self.repo.list_executing():
                await self.repo.update_fields(row.id, status="uncertain", result=UNCERTAIN)
                await self._event(row, "uncertain")

    async def run(self, execute: Callable[[Approval], Awaitable[ApprovalExecution]]) -> None:
        """常驻审批执行循环：依次领取 allowed 审批并执行工具调用。"""
        while True:
            self.wake.clear()
            row = await self.repo.next_allowed_for_execution()
            if row is None:
                await self.wake.wait()
                continue
            expected = args_digest(row.tool, row.arguments or "")
            if not hmac.compare_digest(row.args_hash or "", expected):
                logger.warning(
                    "审批 {} 参数摘要校验不通过（session_id={} run_id={} tool={}）",
                    row.id,
                    row.session_id,
                    row.run_id,
                    row.tool,
                )
                execution = ApprovalExecution(False, "执行失败：审批参数摘要校验不通过。")
            else:
                try:
                    execution = await execute(row)
                except ElloError as exc:
                    execution = ApprovalExecution(False, f"执行失败（{exc.code.value}）：{exc.message}")
                except Exception as exc:  # noqa: BLE001  # 审批执行循环隔离未知异常
                    logger.exception(
                        "审批 {} 执行异常 (session_id={} tool={})",
                        row.id,
                        row.session_id,
                        row.tool,
                    )
                    execution = ApprovalExecution(False, f"执行失败（{type(exc).__name__}）")
            status: Literal["executed", "failed"] = "executed" if execution.ok else "failed"
            logger.info("审批 {} 执行完成 status={} session_id={}", row.id, status, row.session_id)
            async with self.db.uow():
                await self.repo.update_fields(row.id, status=status, result=execution.output[:8000])
                await self._event(row, status)
