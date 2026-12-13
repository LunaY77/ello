# pyright: strict
"""四引擎多模态附件安全暂存器与原生协议块编码器。"""

from __future__ import annotations

import base64
import binascii
import hashlib
import os
import re
import sys
import tempfile
import time
from collections.abc import Mapping, Sequence
from dataclasses import dataclass, replace
from pathlib import Path
from typing import Any, Final, cast

from ello_agent.messages import ContentPart, InputImagePart, InputTextPart, JsonObject

from .models import RunInput, render_run_inputs

MAX_STAGED_ATTACHMENT_BYTES: Final[int] = 20 * 1024 * 1024
ALLOWED_IMAGE_MIME_TO_EXT: Final[dict[str, str]] = {
    "image/png": ".png",
    "image/jpeg": ".jpg",
    "image/gif": ".gif",
    "image/webp": ".webp",
}
_SAFE_FILENAME_RE: Final[re.Pattern[str]] = re.compile(r"[^A-Za-z0-9._-]+")
_SAFE_SESSION_DIR_RE: Final[re.Pattern[str]] = re.compile(r"[^A-Za-z0-9._-]+")


@dataclass(frozen=True, slots=True)
class ParsedInlineImage:
    """经过校验并可选落盘暂存的单张图片载荷。"""

    mime_type: str
    raw_base64: str
    staged_path: str | None = None


def normalize_image_mime(raw_mime: str) -> str | None:
    """将常见图片 MIME 归一化为受支持的 4 种标准类型；不支持时返回 None。"""
    cleaned = raw_mime.strip().lower()
    if cleaned == "image/jpg":
        cleaned = "image/jpeg"
    return cleaned if cleaned in ALLOWED_IMAGE_MIME_TO_EXT else None


def parse_base64_image_data_url(url: str) -> tuple[str, str, bytes] | None:
    """解析 `data:image/<ext>;base64,...` 并校验合法性与体积上限（<= 20 MiB）。"""
    if not url.startswith("data:"):
        return None
    header, sep, b64_body = url.partition(",")
    if not sep or ";base64" not in header.lower():
        return None
    raw_mime = header[len("data:") :].split(";", 1)[0]
    mime = normalize_image_mime(raw_mime)
    if mime is None:
        return None
    clean_b64 = "".join(b64_body.split())
    try:
        decoded = base64.b64decode(clean_b64, validate=True)
    except (binascii.Error, ValueError):
        return None
    if not decoded or len(decoded) > MAX_STAGED_ATTACHMENT_BYTES:
        return None
    return mime, clean_b64, decoded


def _current_user_tag() -> str:
    """返回跨平台临时目录隔离用户标识（POSIX 用 UID，Windows 用清洗后的用户名）。"""
    if sys.platform != "win32":
        return str(os.getuid())
    raw = os.environ.get("USERNAME") or os.environ.get("USER") or "user"
    return _SAFE_SESSION_DIR_RE.sub("_", raw) or "user"


def _resolve_attachments_dir(ello_home: Path | None, session_id: str) -> Path:
    safe_sid = _SAFE_SESSION_DIR_RE.sub("_", session_id.strip()) or "default"
    if ello_home is not None:
        return ello_home.expanduser().resolve() / "sessions" / safe_sid / "attachments"
    return Path(tempfile.gettempdir()).resolve() / f"ello-attachments-{_current_user_tag()}-{os.getpid()}" / safe_sid


def _replace_atomic(src: str, dst: Path) -> None:
    if sys.platform != "win32":
        os.replace(src, dst)
        return
    for attempt in range(5):
        try:
            os.replace(src, dst)
        except PermissionError:
            if attempt == 4:
                raise
            time.sleep(0.05 * (attempt + 1))
        else:
            return


def _atomic_write_0600(target: Path, data: bytes) -> Path:
    if target.is_file():
        return target
    target.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    tmp_path: str | None = None
    try:
        with tempfile.NamedTemporaryFile(
            dir=target.parent,
            prefix=f".{target.name}.",
            suffix=".tmp",
            delete=False,
        ) as tmp:
            tmp_path = tmp.name
            tmp.write(data)
            tmp.flush()
            os.fsync(tmp.fileno())
        if os.name == "posix":
            os.chmod(tmp_path, 0o600)
        _replace_atomic(tmp_path, target)
        tmp_path = None
    finally:
        if tmp_path is not None:
            Path(tmp_path).unlink(missing_ok=True)
    return target


def _stage_image_url(url: str, attachments_dir: Path) -> tuple[str, str] | None:
    parsed = parse_base64_image_data_url(url)
    if parsed is None:
        return None
    mime, clean_b64, decoded = parsed
    digest = hashlib.sha256(decoded).hexdigest()
    ext = ALLOWED_IMAGE_MIME_TO_EXT[mime]
    staged = _atomic_write_0600(attachments_dir / f"{digest}{ext}", decoded)
    return f"data:{mime};base64,{clean_b64}", str(staged)


def _stage_input_file_dict(raw_part: Mapping[str, Any], attachments_dir: Path) -> JsonObject:
    raw_b64 = "".join(str(raw_part.get("data") or "").split())
    filename_raw = str(raw_part.get("filename") or "attachment.bin")
    safe_name = _SAFE_FILENAME_RE.sub("_", Path(filename_raw).name)[:80] or "attachment.bin"
    raw_mime = str(raw_part.get("media_type") or "application/octet-stream")
    image_mime = normalize_image_mime(raw_mime)

    try:
        decoded = base64.b64decode(raw_b64, validate=True) if raw_b64 else b""
    except (binascii.Error, ValueError):
        decoded = b""

    if not decoded or len(decoded) > MAX_STAGED_ATTACHMENT_BYTES:
        return {"type": "input_text", "text": f"[Attachment omitted: {safe_name}]"}

    digest = hashlib.sha256(decoded).hexdigest()
    if image_mime is not None:
        ext = ALLOWED_IMAGE_MIME_TO_EXT[image_mime]
        staged = _atomic_write_0600(attachments_dir / f"{digest}{ext}", decoded)
        return {
            "type": "input_image",
            "image_url": f"data:{image_mime};base64,{raw_b64}",
            "staged_path": str(staged),
        }

    staged_file = _atomic_write_0600(attachments_dir / f"{digest[:16]}_{safe_name}", decoded)
    return {"type": "input_text", "text": f"[Attached file: {safe_name} ({staged_file})]"}


def _stage_single_part(part: ContentPart | JsonObject, attachments_dir: Path) -> ContentPart | JsonObject:
    if isinstance(part, InputImagePart):
        staged_res = _stage_image_url(part.image_url, attachments_dir)
        if staged_res is None:
            return part
        norm_url, staged_path = staged_res
        return {"type": "input_image", "image_url": norm_url, "staged_path": staged_path}

    if not isinstance(part, Mapping):
        return part

    part_map = cast(Mapping[str, Any], part)
    kind = str(part_map.get("type") or "")
    if kind == "input_image":
        raw_url = str(part_map.get("image_url") or "")
        existing_staged = part_map.get("staged_path")
        if isinstance(existing_staged, str) and existing_staged and Path(existing_staged).is_file():
            return dict(part_map)
        staged_res = _stage_image_url(raw_url, attachments_dir)
        if staged_res is None:
            return dict(part_map)
        norm_url, staged_path = staged_res
        out: JsonObject = {"type": "input_image", "image_url": norm_url, "staged_path": staged_path}
        if part_map.get("detail") in {"low", "high", "auto"}:
            out["detail"] = part_map["detail"]
        return out

    if kind == "input_file":
        return _stage_input_file_dict(part_map, attachments_dir)

    return dict(part_map)


def stage_run_inputs_sync(
    inputs: Sequence[RunInput],
    *,
    session_id: str,
    ello_home: Path | None,
) -> tuple[RunInput, ...]:
    """将输入序列中的 `data:image/*` 与 `input_file` 幂等落盘到会话附件目录，补充 `staged_path`。"""
    has_structured = any(not isinstance(item.content, str) for item in inputs)
    if not has_structured:
        return tuple(inputs)
    attachments_dir = _resolve_attachments_dir(ello_home, session_id)
    staged_items: list[RunInput] = []
    for item in inputs:
        if isinstance(item.content, str):
            staged_items.append(item)
            continue
        new_parts = [_stage_single_part(part, attachments_dir) for part in item.content]
        staged_items.append(replace(item, content=new_parts))
    return tuple(staged_items)


def _extract_part_text(part: object) -> str:
    if isinstance(part, InputTextPart):
        return part.text
    if isinstance(part, Mapping):
        pmap = cast(Mapping[str, Any], part)
        if str(pmap.get("type") or "") in {"input_text", "text"}:
            return str(pmap.get("text") or "")
    return ""


def extract_text_only_from_inputs(inputs: Sequence[RunInput]) -> str:
    """仅提取文本内容块（不含图片占位符），用于原生多模态引擎的文本字段。"""
    chunks: list[str] = []
    for item in inputs:
        if isinstance(item.content, str):
            if item.content:
                chunks.append(item.content)
            continue
        lines = [txt for part in item.content if (txt := _extract_part_text(part))]
        if lines:
            chunks.append("\n".join(lines))
        chunks.extend(f"[attachment] {att}" for att in item.attachments)
    return "\n\n".join(chunks)


def _extract_image_from_part(part: object, *, session_id: str, ello_home: Path | None) -> ParsedInlineImage | None:
    raw_url = ""
    staged_path: str | None = None
    if isinstance(part, InputImagePart):
        raw_url = part.image_url
    elif isinstance(part, Mapping):
        pmap = cast(Mapping[str, Any], part)
        if str(pmap.get("type") or "") != "input_image":
            return None
        raw_url = str(pmap.get("image_url") or "")
        sp = pmap.get("staged_path") or pmap.get("path")
        if isinstance(sp, str) and sp:
            staged_path = sp
    else:
        return None

    parsed = parse_base64_image_data_url(raw_url)
    if parsed is None:
        return None
    mime, clean_b64, decoded = parsed
    if staged_path is None:
        att_dir = _resolve_attachments_dir(ello_home, session_id)
        digest = hashlib.sha256(decoded).hexdigest()
        ext = ALLOWED_IMAGE_MIME_TO_EXT[mime]
        staged_path = str(_atomic_write_0600(att_dir / f"{digest}{ext}", decoded))
    return ParsedInlineImage(mime_type=mime, raw_base64=clean_b64, staged_path=staged_path)


def extract_images_from_inputs(
    inputs: Sequence[RunInput],
    *,
    session_id: str = "default",
    ello_home: Path | None = None,
) -> list[ParsedInlineImage]:
    """提取所有合法内联图片（若尚未暂存则自动补落盘以供本地路径型引擎读取）。"""
    images: list[ParsedInlineImage] = []
    for item in inputs:
        if isinstance(item.content, str):
            continue
        for part in item.content:
            parsed = _extract_image_from_part(part, session_id=session_id, ello_home=ello_home)
            if parsed is not None:
                images.append(parsed)
    return images


def extract_staged_image_paths(
    inputs: Sequence[RunInput],
    *,
    session_id: str = "default",
    ello_home: Path | None = None,
) -> list[str]:
    """返回所有内联图片的本地暂存文件绝对路径（供 `codex exec -i` 等使用）。"""
    return [
        img.staged_path
        for img in extract_images_from_inputs(inputs, session_id=session_id, ello_home=ello_home)
        if img.staged_path is not None
    ]


def build_agy_acp_prompt_blocks(
    inputs: Sequence[RunInput],
    *,
    handoff_markdown: str | None = None,
    supports_image: bool = True,
    session_id: str = "default",
    ello_home: Path | None = None,
) -> list[dict[str, Any]]:
    """构造 `agy acp` `session/prompt` 的 `prompt` 内容块数组（剥离 `data:...;base64,` 头）。"""
    images = extract_images_from_inputs(inputs, session_id=session_id, ello_home=ello_home)
    if not images or not supports_image:
        sections: list[str] = []
        if handoff_markdown:
            sections.append(handoff_markdown)
        fallback_text = render_run_inputs(inputs)
        if fallback_text:
            sections.append(fallback_text)
        joined = "\n\n".join(sections)
        return [{"type": "text", "text": joined or " "}]

    sections = []
    if handoff_markdown:
        sections.append(handoff_markdown)
    clean_text = extract_text_only_from_inputs(inputs)
    if clean_text:
        sections.append(clean_text)
    joined_text = "\n\n".join(sections)

    blocks: list[dict[str, Any]] = []
    if joined_text:
        blocks.append({"type": "text", "text": joined_text})
    blocks.extend({"type": "image", "mimeType": img.mime_type, "data": img.raw_base64} for img in images)
    return blocks


def build_claude_message_content(
    inputs: Sequence[RunInput],
    *,
    prefix_sections: Sequence[str] = (),
    fallback_prompt_text: str = "",
    session_id: str = "default",
    ello_home: Path | None = None,
) -> str | list[dict[str, Any]]:
    """构造 Claude `stream-json` `message.content`：无图时返字符串，有图时严格保持全部 `image` 在前、单 `text` 在末。"""
    images = extract_images_from_inputs(inputs, session_id=session_id, ello_home=ello_home)
    if not images:
        return fallback_prompt_text

    sections = [sec for sec in prefix_sections if sec]
    clean_text = extract_text_only_from_inputs(inputs)
    if clean_text:
        sections.append(clean_text)
    joined_text = "\n\n".join(sections)

    blocks: list[dict[str, Any]] = [
        {
            "type": "image",
            "source": {
                "type": "base64",
                "media_type": img.mime_type,
                "data": img.raw_base64,
            },
        }
        for img in images
    ]
    if joined_text:
        blocks.append({"type": "text", "text": joined_text})
    return blocks


def build_codex_user_inputs(
    inputs: Sequence[RunInput],
    *,
    prefix_sections: Sequence[str] = (),
    fallback_prompt_text: str = "",
    session_id: str = "default",
    ello_home: Path | None = None,
) -> list[dict[str, Any]]:
    """构造 `codex app-server` `turn/start|steer` 的 `UserInput[]` 数组（`text` + `localImage`）。"""
    images = extract_images_from_inputs(inputs, session_id=session_id, ello_home=ello_home)
    if not images:
        return [{"type": "text", "text": fallback_prompt_text}]

    sections = [sec for sec in prefix_sections if sec]
    clean_text = extract_text_only_from_inputs(inputs)
    if clean_text:
        sections.append(clean_text)
    joined_text = "\n\n".join(sections)

    blocks: list[dict[str, Any]] = []
    if joined_text:
        blocks.append({"type": "text", "text": joined_text})
    blocks.extend({"type": "localImage", "path": img.staged_path} for img in images if img.staged_path)
    return blocks or [{"type": "text", "text": " "}]


__all__ = [
    "ALLOWED_IMAGE_MIME_TO_EXT",
    "MAX_STAGED_ATTACHMENT_BYTES",
    "ParsedInlineImage",
    "build_agy_acp_prompt_blocks",
    "build_claude_message_content",
    "build_codex_user_inputs",
    "extract_images_from_inputs",
    "extract_staged_image_paths",
    "extract_text_only_from_inputs",
    "normalize_image_mime",
    "parse_base64_image_data_url",
    "stage_run_inputs_sync",
]
