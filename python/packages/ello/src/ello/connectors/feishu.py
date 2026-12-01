"""把飞书私聊写入当前会话，并将投递与接收登记到 Ello 服务。"""

import asyncio
import json
import re
from collections.abc import Awaitable, Callable
from datetime import tzinfo
from typing import TYPE_CHECKING, Any, cast

from loguru import logger

from ello.core.connectors import FeishuConfig
from ello.repositories import ApprovalRepository, EventRepository, OutboxRepository
from ello.services.attachments import save_attachment
from ello.services.inbox import Inbox
from ello.services.outbox import Outbox
from ello.services.permissions import AlreadyAnswered, Approvals
from ello_agent.images import MAX_IMAGE_BYTES, sniff_image_type

from .feishu_api import Credentials, FeishuAPI, FeishuSender, TooLarge
from .feishu_socket import listen

if TYPE_CHECKING:
    from ello.services.shell import Shell


def _node_text(node: dict[str, Any], mentions: dict[str, str]) -> str:
    tag = node.get("tag")
    raw_text = node.get("text")
    text = raw_text if isinstance(raw_text, str) else ""
    if tag == "a":
        href = node.get("href")
        href_str = href if isinstance(href, str) else ""
        return f"{text}（{href_str}）" if href_str and text.strip() and text != href_str else href_str or text
    if tag == "at":
        key = node.get("user_id")
        key_str = key if isinstance(key, str) else ""
        user_name = node.get("user_name")
        resolved = user_name if isinstance(user_name, str) and user_name else ""
        name = resolved or mentions.get(key_str) or text or key_str
        return name if name.startswith("@") else "@" + name
    if tag == "emotion":
        emoji = node.get("emoji_type")
        return f"[{emoji}]" if isinstance(emoji, str) and emoji else text
    if tag == "hr":
        return text or "---"
    if tag == "media":
        return text or "[视频]"
    # text、md、code_block 和未知节点都保留原文。
    return text


def _parse_content(message: dict[str, Any], kind: str) -> dict[str, Any] | None:
    if kind not in {"file", "image", "text", "post"}:
        return {}
    raw_content = message.get("content")
    if not isinstance(raw_content, str):
        return None
    try:
        parsed: object = json.loads(raw_content)
    except ValueError:
        return None
    if not isinstance(parsed, dict):
        return None
    return cast(dict[str, Any], parsed)


def _safe_mentions(raw: object) -> dict[str, str]:
    if not isinstance(raw, dict):
        return {}
    return {k: v for k, v in cast(dict[object, object], raw).items() if isinstance(k, str) and isinstance(v, str)}


def _safe_int(value: object) -> int:
    if isinstance(value, bool):
        return 0
    if isinstance(value, int):
        return value
    if isinstance(value, str):
        try:
            return int(value)
        except ValueError:
            return 0
    return 0


class FeishuSource:
    """飞书长连接入站适配器：接收私聊消息与审批回复并写入控制面。"""

    name = "feishu"

    def __init__(
        self,
        config: FeishuConfig,
        api: FeishuAPI,
        outbox: Outbox,
        zone: tzinfo,
        approvals: Approvals,
        connect: Callable[
            [FeishuConfig, Callable[[], None], Callable[[dict[str, Any]], Awaitable[None]]], Awaitable[None]
        ] = listen,
        sleep: Callable[[float], Awaitable[object]] = asyncio.sleep,
    ) -> None:
        self.config = config
        self.api = api
        self.outbox = outbox
        self.zone = zone
        self.approvals = approvals
        self.connect = connect
        self.sleep = sleep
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
            except Exception as exc:  # 飞书长连接循环捕获异常后重连
                logger.exception("飞书长连接运行异常: {}", exc)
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
                await notice(f"有多个待审批请求，请带编号批复（如「拒绝 {pending[0].id}」）：\n{choices}")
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
            await notice("这条审批已处理。")
        return True

    async def _download_attachment(
        self,
        inbox: Inbox,
        mid: str,
        stamp: str,
        item: dict[str, Any],
        *,
        image: bool,
        lines: list[str],
        images: list[dict[str, Any]],
        files: list[dict[str, Any]],
    ) -> None:
        key_field = "image_key" if image else "file_key"
        resource_key = item.get(key_field)
        if not isinstance(resource_key, str) or not resource_key:
            logger.warning("飞书附件缺少 {} (mid={})，已跳过", key_field, mid)
            lines.append("附件信息无效")
            return
        limit = MAX_IMAGE_BYTES if image else self.config.max_file_mb * 1024**2
        if _safe_int(item.get("file_size")) > limit:
            lines.append("文件过大未保存")
            return
        try:
            raw = await self.api.resource(mid, resource_key, "image" if image else "file", limit)
        except TooLarge:
            lines.append("文件过大未保存")
            return
        if len(raw) > limit:
            lines.append("文件过大未保存")
            return
        media = sniff_image_type(raw) if image else None
        if image and not media:
            lines.append("图片格式不支持")
            return
        raw_name = item.get("file_name")
        fallback_name = raw_name if isinstance(raw_name, str) and raw_name else "file"
        name = f"image.{media.split('/')[-1]}" if media else fallback_name
        path, name = await asyncio.to_thread(save_attachment, inbox.db.home, stamp, name, raw)
        if image:
            images.append({"path": path, "media_type": media})
        else:
            files.append({"path": path, "name": name, "size": len(raw)})

    async def _extract_post(
        self,
        inbox: Inbox,
        mid: str,
        stamp: str,
        content: dict[str, Any],
        mentions: dict[str, str],
        lines: list[str],
        images: list[dict[str, Any]],
        files: list[dict[str, Any]],
    ) -> bool:
        empty_post: dict[str, Any] = {}
        raw_post: object = (
            content if "content" in content else content.get("zh_cn") or next(iter(content.values()), empty_post)
        )
        if not isinstance(raw_post, dict):
            return False
        post = cast(dict[str, Any], raw_post)
        title = post.get("title")
        if isinstance(title, str) and title:
            lines.append(title)
        rows = post.get("content", [])
        if not isinstance(rows, list):
            return False
        for row in cast(list[object], rows):
            if not isinstance(row, list):
                continue
            line: list[str] = []
            for node in cast(list[object], row):
                if not isinstance(node, dict):
                    continue
                node_dict = cast(dict[str, Any], node)
                if node_dict.get("tag") == "img":
                    await self._download_attachment(
                        inbox, mid, stamp, node_dict, image=True, lines=lines, images=images, files=files
                    )
                else:
                    line.append(_node_text(node_dict, mentions))
            lines.append("".join(line))
        return True

    async def receive(self, inbox: Inbox, message: dict[str, Any]) -> None:
        """处理单条飞书入站消息，幂等落盘附件并写入事件或审批回复。"""
        mid = message.get("message_id")
        kind = message.get("message_type")
        if not isinstance(mid, str) or not mid or not isinstance(kind, str) or not kind:
            logger.warning("飞书消息缺少 message_id 或 message_type，已消费跳过")
            return
        db = inbox.db
        events_repo = EventRepository(db)
        outbox_repo = OutboxRepository(db)
        notice_key = f"notice:approval-answer:{mid}"
        if await events_repo.has_connector_duplicate("feishu", mid, notice_key):
            return
        try:
            await self.api.reaction(mid, self.config.reaction_emoji)
        except (ValueError, Exception) as exc:  # 表情回应失败不阻塞消息接收
            logger.warning("飞书表情回应失败 (mid={}): {}", mid, exc)

        content = _parse_content(message, kind)
        if content is None:
            logger.warning("飞书消息 content 格式非法 (mid={}, kind={})，已消费跳过", mid, kind)
            return

        images: list[dict[str, Any]] = []
        files: list[dict[str, Any]] = []
        lines: list[str] = []
        stamp = db.clock().astimezone(self.zone).strftime("%Y%m%d-%H%M%S")

        if kind == "text":
            raw_text = content.get("text")
            if not isinstance(raw_text, str):
                logger.warning("飞书文本消息缺少 text 字段 (mid={})，已消费跳过", mid)
                return
            lines.append(raw_text)
        elif kind == "post":
            mentions = _safe_mentions(message.get("mentions"))
            if not await self._extract_post(inbox, mid, stamp, content, mentions, lines, images, files):
                logger.warning("飞书富文本消息结构非法 (mid={})，已消费跳过", mid)
                return
        elif kind in {"file", "image"}:
            await self._download_attachment(
                inbox, mid, stamp, content, image=kind == "image", lines=lines, images=images, files=files
            )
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
                raw_parent = message.get("parent_id")
                quoted = raw_parent if isinstance(raw_parent, str) and raw_parent else None
                carried = await outbox_repo.claim_carried_proactive(sid, quoted, channel="feishu")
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
    """按配置装配飞书入站源与外发连接器并注册到 Ello 服务。"""
    config = shell.config.connectors.feishu
    if config is None:
        return None
    api = FeishuAPI(Credentials(config))
    source = FeishuSource(config, api, shell.outbox, shell.zone, shell.approvals)
    if not api.credentials.ready:
        shell.outbox.paused.add(source.name)
    shell.register_connector(FeishuSender(config, api), source)
    return source
