"""QQ OneBot v11 消息准入校验、CQ 码规范化、媒体下载与合并转发递归解包。"""

from __future__ import annotations

import asyncio
import base64
import binascii
import json
import re
from collections.abc import Mapping
from datetime import UTC, datetime, tzinfo
from pathlib import Path
from typing import Any, NamedTuple, cast
from urllib.parse import unquote, urlparse

from loguru import logger

from ello.connectors import DeliveryError
from ello.core.connectors import QQConfig
from ello.services.attachments import save_attachment
from ello_agent.images import MAX_IMAGE_BYTES, sniff_image_type

from .client import OneBotClient, TooLarge, admitted_private_message, log_ignored_event

_CQ_TAG_RE = re.compile(r"\[CQ:([A-Za-z0-9_.-]+)((?:,[^,\]]*=[^\]]*)*)\]")
_MAX_FORWARD_NODES = 100


class ParsedQQMessage(NamedTuple):
    """入站 QQ 消息解析后的正文、引用消息 ID 与已落盘附件列表。"""

    text: str
    quoted: str | None
    images: list[dict[str, Any]]
    files: list[dict[str, Any]]


def admitted(event: Mapping[str, Any], owners: tuple[str, ...]) -> bool:
    """仅受理白名单用户的私聊消息，严格拦截群聊与陌生人事件。"""
    return admitted_private_message(event, owners)


def hashed_ignore_log(event: Mapping[str, Any]) -> None:
    """以不可逆哈希记录被拦截事件，绝不输出原始 QQ 号、群号或正文。"""
    log_ignored_event(event)


def _unescape_text(raw: str) -> str:
    return raw.replace("&#91;", "[").replace("&#93;", "]").replace("&amp;", "&")


def _unescape_param(raw: str) -> str:
    return raw.replace("&#44;", ",").replace("&#91;", "[").replace("&#93;", "]").replace("&amp;", "&")


def _parse_cq_params(raw_params: str) -> dict[str, str]:
    params: dict[str, str] = {}
    for part in raw_params.split(","):
        if not part:
            continue
        key, sep, val = part.partition("=")
        if sep and key:
            params[key] = _unescape_param(val)
    return params


def _parse_segment_list(items: list[object]) -> list[dict[str, Any]]:
    segments: list[dict[str, Any]] = []
    for item in items:
        if not isinstance(item, dict):
            continue
        item_dict = cast(dict[str, Any], item)
        seg_type = item_dict.get("type")
        if not isinstance(seg_type, str) or not seg_type:
            continue
        raw_data = item_dict.get("data")
        data = cast(dict[str, Any], raw_data) if isinstance(raw_data, dict) else {}
        segments.append({"type": seg_type, "data": data})
    return segments


def _parse_cq_string(raw_message: str) -> list[dict[str, Any]]:
    segments: list[dict[str, Any]] = []
    pos = 0
    for match in _CQ_TAG_RE.finditer(raw_message):
        if match.start() > pos:
            plain = _unescape_text(raw_message[pos : match.start()])
            if plain:
                segments.append({"type": "text", "data": {"text": plain}})
        segments.append({"type": match.group(1), "data": _parse_cq_params(match.group(2))})
        pos = match.end()
    if pos < len(raw_message):
        tail = _unescape_text(raw_message[pos:])
        if tail:
            segments.append({"type": "text", "data": {"text": tail}})
    return segments


def parse_segments(raw_message: object) -> list[dict[str, Any]]:
    """把 OneBot 数组消息段或 CQ 码字符串统一解析为标准消息段列表。"""
    if isinstance(raw_message, list):
        return _parse_segment_list(cast(list[object], raw_message))
    if isinstance(raw_message, str):
        return _parse_cq_string(raw_message)
    return []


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


def _safe_media_name(data: Mapping[str, Any], fallback: str = "file") -> str:
    for key in ("name", "file_name"):
        val = data.get(key)
        if isinstance(val, str) and val.strip():
            return Path(val.strip()).name or fallback
    raw_file = data.get("file")
    if isinstance(raw_file, str) and raw_file.strip():
        candidate = raw_file.strip()
        if candidate.startswith("base64://"):
            return fallback
        if candidate.startswith(("http://", "https://")):
            path_name = Path(unquote(urlparse(candidate).path)).name
            return path_name or fallback
        return Path(candidate).name or fallback
    return fallback


def _decode_base64_payload(encoded: str, limit: int) -> bytes:
    # Base64 编码后长度约为原字节的 4/3，先做粗略上界拦截避免内存放大。
    if len(encoded) > (limit * 4 // 3) + 16:
        raise TooLarge
    try:
        raw = base64.b64decode(encoded, validate=True)
    except (binascii.Error, ValueError) as exc:
        raise ValueError("Base64 数据非法") from exc
    if len(raw) > limit:
        raise TooLarge
    return raw


async def _fetch_media_bytes(
    client: OneBotClient,
    data: Mapping[str, Any],
    *,
    image: bool,
    limit: int,
) -> tuple[bytes, str]:
    declared_size = _safe_int(data.get("file_size") or data.get("size"))
    if declared_size > limit:
        raise TooLarge
    file_name = _safe_media_name(data)
    url = data.get("url")
    file_ref = data.get("file_id") or data.get("file")

    if isinstance(url, str) and url.startswith(("http://", "https://")):
        return await client.download_url(url, limit), file_name
    if isinstance(file_ref, str) and file_ref.startswith("base64://"):
        return _decode_base64_payload(file_ref[9:], limit), file_name
    if isinstance(file_ref, str) and file_ref.startswith(("http://", "https://")):
        return await client.download_url(file_ref, limit), file_name
    if not isinstance(file_ref, str) or not file_ref:
        raise ValueError("缺少媒体定位参数")

    action = "get_image" if image else "get_file"
    params = {"file": file_ref} if image or not data.get("file_id") else {"file_id": file_ref}
    info = await client.call_action(action, params)
    resolved_name = _safe_media_name(info, fallback=file_name)
    resolved_size = _safe_int(info.get("file_size") or info.get("size"))
    if resolved_size > limit:
        raise TooLarge
    return await _download_from_action_info(client, info, limit), resolved_name


async def _download_from_action_info(client: OneBotClient, info: Mapping[str, Any], limit: int) -> bytes:
    resolved_url = info.get("url")
    if isinstance(resolved_url, str) and resolved_url.startswith(("http://", "https://")):
        return await client.download_url(resolved_url, limit)
    resolved_b64 = info.get("base64")
    if isinstance(resolved_b64, str) and resolved_b64:
        return _decode_base64_payload(resolved_b64, limit)
    resolved_file = info.get("file")
    if isinstance(resolved_file, str) and resolved_file.startswith("base64://"):
        return _decode_base64_payload(resolved_file[9:], limit)
    if isinstance(resolved_file, str) and resolved_file.startswith(("http://", "https://")):
        return await client.download_url(resolved_file, limit)
    raise ValueError("协议端未返回可下载的资源地址")


async def _ingest_media_segment(
    client: OneBotClient,
    home: Path,
    stamp: str,
    data: Mapping[str, Any],
    *,
    image: bool,
    depth: int,
    max_file_mb: int,
    images: list[dict[str, Any]],
    files: list[dict[str, Any]],
) -> str:
    limit = MAX_IMAGE_BYTES if image else max_file_mb * 1024 * 1024
    try:
        raw, name = await _fetch_media_bytes(client, data, image=image, limit=limit)
    except TooLarge:
        return "图片过大未保存" if image else "文件过大未保存"
    except (DeliveryError, ValueError, OSError) as exc:
        logger.warning("QQ 媒体下载跳过 ({}): {}", "image" if image else "file", exc)
        return "[图片下载失败]" if image else "[文件下载失败]"

    if len(raw) > limit:
        return "图片过大未保存" if image else "文件过大未保存"
    if image:
        media = sniff_image_type(raw)
        if not media:
            return "图片格式不支持"
        rel_path, _ = await asyncio.to_thread(save_attachment, home, stamp, f"image.{media.split('/')[-1]}", raw)
        images.append({"path": rel_path, "media_type": media})
        return "[图片]" if depth > 0 else ""
    rel_path, saved_name = await asyncio.to_thread(save_attachment, home, stamp, name, raw)
    files.append({"path": rel_path, "name": saved_name, "size": len(raw)})
    return f"[文件: {saved_name}]" if depth > 0 else ""


def _format_json_card(raw: object) -> str:
    if not isinstance(raw, str) or not raw.strip():
        return "[卡片消息]"
    try:
        obj: object = json.loads(raw)
    except ValueError:
        return "[卡片消息]"
    if not isinstance(obj, dict):
        return "[卡片消息]"
    obj_dict = cast(dict[str, Any], obj)
    meta = obj_dict.get("meta")
    if isinstance(meta, dict):
        for value in cast(dict[str, Any], meta).values():
            if not isinstance(value, dict):
                continue
            v_dict = cast(dict[str, Any], value)
            title = v_dict.get("title")
            jump = v_dict.get("jumpUrl") or v_dict.get("url")
            if isinstance(title, str) and title:
                return f"[分享: {title} ({jump})]" if isinstance(jump, str) and jump else f"[分享: {title}]"
    prompt = obj_dict.get("prompt")
    if isinstance(prompt, str) and prompt.strip():
        return f"[卡片: {prompt.strip()}]"
    return "[卡片消息]"


def _node_sender_label(node: Mapping[str, Any], node_data: Mapping[str, Any]) -> str:
    raw_sender = node_data.get("sender") if isinstance(node_data.get("sender"), dict) else node.get("sender")
    sender = cast(dict[str, Any], raw_sender) if isinstance(raw_sender, dict) else {}
    uid = sender.get("user_id") or node_data.get("user_id") or node_data.get("uin")
    nick = sender.get("nickname") or node_data.get("nickname") or node_data.get("name")
    if isinstance(nick, str) and nick.strip():
        return nick.strip()
    if uid is not None and not isinstance(uid, bool) and str(uid):
        return f"成员({uid})"
    return "未知成员"


def _node_time_prefix(node: Mapping[str, Any], node_data: Mapping[str, Any], zone: tzinfo) -> str:
    ts = _safe_int(node_data.get("time") or node.get("time"))
    if ts <= 0:
        return ""
    if ts >= 10**11:
        ts //= 1000
    try:
        dt = datetime.fromtimestamp(ts, tz=UTC).astimezone(zone)
    except (ValueError, OverflowError, OSError):
        return ""
    return dt.strftime("%Y-%m-%d %H:%M") + " "


class _SegmentExtractor:
    """递归解析 OneBot 消息段并收集文本、引用、图片与文件。"""

    def __init__(self, client: OneBotClient, home: Path, stamp: str, zone: tzinfo, config: QQConfig) -> None:
        self.client = client
        self.home = home
        self.stamp = stamp
        self.zone = zone
        self.config = config
        self.quoted: str | None = None
        self.images: list[dict[str, Any]] = []
        self.files: list[dict[str, Any]] = []
        self.visited: set[str] = set()

    async def extract(self, segments: list[dict[str, Any]], *, depth: int = 0) -> str:
        """把一组消息段转为文本片段（附件同步落盘）。"""
        parts: list[str] = []
        for seg in segments:
            piece = await self._one_segment(seg, depth=depth)
            if piece:
                parts.append(piece)
        return "".join(parts)

    async def _one_segment(self, seg: dict[str, Any], *, depth: int) -> str:
        seg_type = seg["type"]
        data = cast(dict[str, Any], seg["data"])
        if seg_type == "text":
            text = data.get("text")
            return text if isinstance(text, str) else ""
        if seg_type == "reply":
            rid = data.get("id")
            if depth == 0 and self.quoted is None and rid is not None and not isinstance(rid, bool) and str(rid):
                self.quoted = str(rid)
            return ""
        if seg_type == "at":
            target = data.get("name") or data.get("qq") or ""
            return f"@{target}" if target else "@"
        if seg_type == "face":
            fid = data.get("id")
            return f"[表情:{fid}]" if fid is not None else "[表情]"
        if seg_type in {"image", "file"}:
            return await _ingest_media_segment(
                self.client,
                self.home,
                self.stamp,
                data,
                image=seg_type == "image",
                depth=depth,
                max_file_mb=self.config.max_file_mb,
                images=self.images,
                files=self.files,
            )
        if seg_type == "forward":
            return await self._extract_forward(data, depth=depth)
        if seg_type == "json":
            return _format_json_card(data.get("data"))
        return f"[不支持的消息段 {seg_type}]"

    async def _resolve_forward_nodes(self, data: Mapping[str, Any]) -> list[object] | str:
        inline = data.get("content")
        if isinstance(inline, list):
            return cast(list[object], inline)
        forward_id = str(data.get("id") or "")
        if not forward_id or forward_id in self.visited:
            return "[合并转发循环或无效，已省略]"
        self.visited.add(forward_id)
        try:
            resp = await self.client.call_action("get_forward_msg", {"id": forward_id})
        except (DeliveryError, OSError, ValueError) as exc:
            logger.warning("获取 QQ 合并转发失败 (id={}): {}", forward_id, exc)
            return "[合并转发读取失败]"
        raw_nodes: object = resp.get("messages") or resp.get("message")
        if not isinstance(raw_nodes, list):
            return "[合并转发为空]"
        return cast(list[object], raw_nodes)

    async def _extract_forward(self, data: Mapping[str, Any], *, depth: int) -> str:
        if depth >= self.config.max_forward_depth:
            return "[合并转发层级超限，已省略]"
        nodes_or_note = await self._resolve_forward_nodes(data)
        if isinstance(nodes_or_note, str):
            return nodes_or_note
        lines: list[str] = []
        truncated = len(nodes_or_note) > _MAX_FORWARD_NODES
        for item in nodes_or_note[:_MAX_FORWARD_NODES]:
            line = await self._format_forward_node(item, depth=depth)
            if line:
                lines.append(line)
        if truncated:
            lines.append("[后续合并转发消息已截断]")
        if not lines:
            return "[合并转发为空]"
        joined = "\n".join(lines)
        return f"<forwarded_chat>\n{joined}\n</forwarded_chat>" if depth == 0 else f"\n{joined}"

    async def _format_forward_node(self, item: object, *, depth: int) -> str | None:
        if not isinstance(item, dict):
            return None
        node = cast(dict[str, Any], item)
        raw_data = node.get("data")
        node_data = cast(dict[str, Any], raw_data) if isinstance(raw_data, dict) else node
        content_raw = node_data.get("content")
        if content_raw is None:
            content_raw = node_data.get("message")
        if content_raw is None:
            content_raw = node.get("message")
        body = (await self.extract(parse_segments(content_raw), depth=depth + 1)).strip()
        if not body:
            return None
        prefix = _node_time_prefix(node, node_data, self.zone)
        label = _node_sender_label(node, node_data)
        return f"[{prefix}{label}]: {body}"


async def extract_message(
    event: Mapping[str, Any],
    client: OneBotClient,
    home: Path,
    stamp: str,
    zone: tzinfo,
    config: QQConfig,
) -> ParsedQQMessage:
    """解析 OneBot v11 私聊事件为文本、引用 ID 与落盘附件。"""
    raw_msg = event.get("message")
    if raw_msg is None:
        raw_msg = event.get("raw_message")
    segments = parse_segments(raw_msg)
    extractor = _SegmentExtractor(client, home, stamp, zone, config)
    text = await extractor.extract(segments, depth=0)
    return ParsedQQMessage(text=text, quoted=extractor.quoted, images=extractor.images, files=extractor.files)
