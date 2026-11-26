"""把飞书私聊写入当前会话，并将投递与接收登记到外壳。"""

import asyncio
import json
import re
from typing import TYPE_CHECKING, Any

from loguru import logger

from ello.repositories import ApprovalRepository, EventRepository, OutboxRepository
from ello.services.attachments import save_attachment
from ello.services.inbox import Inbox
from ello.services.permissions import AlreadyAnswered
from ello_agent.images import MAX_IMAGE_BYTES, sniff_image_type

from .feishu_api import Credentials, FeishuAPI, FeishuSender, TooLarge
from .feishu_socket import listen

if TYPE_CHECKING:
    from ello.services.shell import Shell


def _node_text(node: dict[str, Any], mentions: dict[str, str]) -> str:
    tag, text = node.get("tag"), node.get("text") or ""
    if tag == "a":
        href = node.get("href") or ""
        return f"{text}（{href}）" if href and text.strip() and text != href else href or text
    if tag == "at":
        key = node.get("user_id") or ""
        name = node.get("user_name") or mentions.get(key) or text or key
        return name if name.startswith("@") else "@" + name
    if tag == "emotion":
        return f"[{node['emoji_type']}]" if node.get("emoji_type") else text
    if tag == "hr":
        return text or "---"
    if tag == "media":
        return text or "[视频]"
    # text、md、code_block 和未知节点都保留原文。
    return text


class FeishuSource:
    """飞书长连接入站适配器：接收私聊消息与审批回复并写入控制面。"""

    name = "feishu"

    def __init__(self, config, api, outbox, zone, approvals, connect=listen, sleep=asyncio.sleep) -> None:
        self.config, self.api, self.outbox, self.zone = config, api, outbox, zone
        self.approvals = approvals
        self.connect, self.sleep = connect, sleep
        self.connected = False

    def health(self) -> dict[str, Any]:
        """返回飞书长连接健康状态。"""
        error = (
            None
            if self.connected
            else (
                "reconnecting"
                if self.api.credentials.ready
                else "missing_credentials: " + ", ".join(self.api.credentials.missing)
            )
        )
        return {"enabled": True, "connected": self.connected, "error": error}

    async def run(self, inbox: Inbox) -> None:
        """常驻长连接循环：断线后按退避重连。"""

        def ready() -> None:
            self.connected = True
            logger.info("飞书长连接已建立")

        if not self.api.credentials.ready:
            await asyncio.Future()
        while True:
            try:
                await self.connect(self.config, ready, lambda m: self.receive(inbox, m))
            except Exception:  # 飞书长连接循环捕获异常后重连
                logger.exception("飞书长连接运行异常")
            finally:
                self.connected = False
            logger.warning("飞书长连接已断开，准备重连")
            await self.sleep(5)

    async def _approval_answer(self, inbox: Inbox, match: re.Match[str], mid: str, notice_key: str) -> bool:
        db = inbox.db
        approvals = ApprovalRepository(db)

        async def notice(reason: str) -> None:
            await self.outbox.put(
                session_id=await inbox.current("feishu"),
                run_id=None,
                channel="feishu",
                kind="notice",
                reply_to=mid,
                text=reason,
                idem_key=notice_key,
                not_before=db.now(),
            )

        if match[2] is None:
            pending = await approvals.list_pending()
            if not pending:
                return False
            if len(pending) > 1:
                choices = "\n".join(f"#{row.id}：{row.summary[:40]}" for row in pending)
                await notice(f"有多张待批单，请带编号回答（如「拒绝 {pending[0].id}」）：\n{choices}")
                return True
            aid = pending[0].id
        else:
            digits = match[2].lstrip("0") or "0"
            if len(digits) > 19 or int(digits) > 2**63 - 1:
                await notice("审批编号不存在。")
                return True
            aid = int(digits)
        try:
            await self.approvals.answer(aid, match[1] != "拒绝", "feishu", message_id=mid)
        except KeyError:
            await notice("审批编号不存在。")
        except AlreadyAnswered:
            await notice("这张审批单已经回答过了。")
        return True

    async def receive(self, inbox: Inbox, message: dict[str, Any]) -> None:
        """处理单条飞书入站消息，幂等落盘附件并写入事件或审批回复。"""
        mid, kind = message["message_id"], message["message_type"]
        db = inbox.db
        events_repo = EventRepository(db)
        outbox_repo = OutboxRepository(db)
        notice_key = f"notice:approval-answer:{mid}"
        if await events_repo.has_feishu_duplicate(mid, notice_key):
            return
        try:
            await self.api.reaction(mid, self.config.reaction_emoji)
        except Exception:  # 表情回应失败不阻塞消息接收
            logger.warning("飞书表情回应失败")
        content = json.loads(message["content"]) if kind in {"file", "image", "text", "post"} else {}
        images: list[dict[str, Any]] = []
        files: list[dict[str, Any]] = []
        lines: list[str] = []
        stamp = db.clock().astimezone(self.zone).strftime("%Y%m%d-%H%M%S")

        async def attachment(item: dict[str, Any], image: bool) -> None:
            limit = MAX_IMAGE_BYTES if image else self.config.max_file_mb * 1024**2
            try:
                if int(item.get("file_size") or 0) > limit:
                    raise TooLarge
                raw = await self.api.resource(
                    mid, item["image_key" if image else "file_key"], "image" if image else "file", limit
                )
                if len(raw) > limit:
                    raise TooLarge
            except TooLarge:
                lines.append("文件过大未保存")
                return
            media = sniff_image_type(raw) if image else None
            if image and not media:
                lines.append("图片格式不支持")
                return
            name = f"image.{media.split('/')[-1]}" if media else item.get("file_name", "file")
            path, name = await asyncio.to_thread(save_attachment, db.home, stamp, name, raw)
            if image:
                images.append({"path": path, "media_type": media})
            else:
                files.append({"path": path, "name": name, "size": len(raw)})

        if kind == "text":
            lines.append(content["text"])
        elif kind == "post":
            post = content if "content" in content else content.get("zh_cn") or next(iter(content.values()), {})
            if post.get("title"):
                lines.append(post["title"])
            for row in post.get("content", []):
                line = []
                for node in row:
                    if node.get("tag") == "img":
                        await attachment(node, True)
                    else:
                        line.append(_node_text(node, message.get("mentions", {})))
                lines.append("".join(line))
        elif kind in {"file", "image"}:
            await attachment(content, kind == "image")
        else:
            lines.append(f"[不支持的消息类型 {kind}]")
        text = "\n".join(lines)
        command = text.strip() == "/new"
        async with db.uow():
            match = re.fullmatch(r"(同意|允许|拒绝)(?:\s*[#＃]?(\d+))?[。.!！]?", text.strip())
            if match and await self._approval_answer(inbox, match, mid, notice_key):
                return
            sid = await inbox.current("feishu", new=command)
            if command:
                eid = await inbox.write("feishu", mid, "owner.command", sid, {"channel": "feishu", "command": "new"})
                if eid is not None:
                    await events_repo.mark_done(eid)
                await self.outbox.put(
                    session_id=sid,
                    run_id=None,
                    channel="feishu",
                    kind="notice",
                    text="已开始新会话。",
                    idem_key=f"notice:event:{eid}",
                )
            else:
                quoted = message.get("parent_id") or None
                carried = await outbox_repo.claim_carried_proactive(sid, quoted)
                await inbox.write(
                    "feishu",
                    mid,
                    "owner.message",
                    sid,
                    {
                        "channel": "feishu",
                        "text": text,
                        "files": files,
                        "images": images,
                        "reply_to": mid,
                        "quoted": quoted,
                        "carried": carried,
                    },
                )


def register(shell: "Shell") -> FeishuSource | None:
    """按配置装配飞书入站源与外发渠道并注册到外壳。"""
    config = shell.config.channels.feishu
    if config is None:
        return None
    api = FeishuAPI(Credentials(config))
    source = FeishuSource(config, api, shell.outbox, shell.zone, shell.approvals)
    if not api.credentials.ready:
        shell.outbox.paused.add(source.name)
    shell.register_channel(FeishuSender(config, api), source)
    return source
