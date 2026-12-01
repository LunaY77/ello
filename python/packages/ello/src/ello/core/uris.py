"""只读 `ello://` 资源 URI 纯函数构造与解析器（严格遵守复数集合段规范）。

支持两类命名空间：
- v2 生效：`sessions/<sid>[#<node_id>]`、`bots/<bot_id>/memory/<topic>`、
  `projects/<pid>/files/<path>[#L<a>[-L<b>]]`、`projects/<pid>/memory/<topic>`；
- v3 预留：`projects/<pid>/kb/<path>[#<fragment>]`、`kb/<vault_id>/<path>[#<fragment>]`、
  `canvas/<cid>[#<node_id>]`、`highlights/<hl_id>`、`artifacts/<art_id>`。
"""

from __future__ import annotations

import re
from dataclasses import dataclass
from urllib.parse import quote, unquote, urlsplit

from .errors import InvalidUriError

ELLO_URI_SCHEME = "ello"

_SEGMENT_FORBIDDEN_RE = re.compile(r"[\x00/\\#?]")
_LINE_RANGE_RE = re.compile(r"^L([1-9][0-9]*)(?:-L([1-9][0-9]*))?$")


def _validate_id(value: str, label: str) -> str:
    if not value or value in {".", ".."} or _SEGMENT_FORBIDDEN_RE.search(value):
        raise InvalidUriError(f"Invalid {label} segment in ello:// URI: {value!r}")
    return value


def _validate_rel_path(path: str, label: str = "path") -> str:
    if not path or "\x00" in path or "\\" in path or path.startswith("/") or path.endswith("/"):
        raise InvalidUriError(f"Invalid {label} in ello:// URI: {path!r}")
    parts = path.split("/")
    if any(part in {"", ".", ".."} for part in parts):
        raise InvalidUriError(f"Path traversal or empty segment in ello:// URI: {path!r}")
    return path


def _encode_segment(value: str) -> str:
    return quote(value, safe="-._~:@!$&'()*+,;=")


def _encode_path(path: str) -> str:
    return "/".join(_encode_segment(part) for part in path.split("/"))


def _validate_line_range(start_line: int | None, end_line: int | None) -> tuple[int | None, int | None]:
    if start_line is None and end_line is not None:
        raise InvalidUriError("end_line requires start_line in project file URI")
    if start_line is not None and start_line < 1:
        raise InvalidUriError(f"start_line must be >= 1, got {start_line}")
    if end_line is not None:
        if end_line < 1:
            raise InvalidUriError(f"end_line must be >= 1, got {end_line}")
        if start_line is not None and end_line < start_line:
            raise InvalidUriError(f"end_line ({end_line}) must be >= start_line ({start_line})")
    return start_line, end_line


@dataclass(frozen=True, slots=True)
class SessionUri:
    """会话或其节点锚点 URI：`ello://sessions/<sid>[#<node_id>]`。"""

    session_id: str
    node_id: str | None = None

    @property
    def is_v3_reserved(self) -> bool:
        """是否属于 v3 预留命名空间。"""
        return False

    def to_uri(self) -> str:
        """格式化为规范 `ello://` 字符串。"""
        return session_uri(self.session_id, self.node_id)


@dataclass(frozen=True, slots=True)
class BotMemoryUri:
    """Bot 私有记忆主题 URI：`ello://bots/<bot_id>/memory/<topic>`。"""

    bot_id: str
    topic: str

    @property
    def is_v3_reserved(self) -> bool:
        """是否属于 v3 预留命名空间。"""
        return False

    def to_uri(self) -> str:
        """格式化为规范 `ello://` 字符串。"""
        return bot_memory_uri(self.bot_id, self.topic)


@dataclass(frozen=True, slots=True)
class ProjectFileUri:
    """项目工作区文件与行范围 URI：`ello://projects/<pid>/files/<path>[#L<a>[-L<b>]]`。"""

    project_id: str
    path: str
    start_line: int | None = None
    end_line: int | None = None

    @property
    def is_v3_reserved(self) -> bool:
        """是否属于 v3 预留命名空间。"""
        return False

    def to_uri(self) -> str:
        """格式化为规范 `ello://` 字符串。"""
        return project_file_uri(
            self.project_id,
            self.path,
            start_line=self.start_line,
            end_line=self.end_line,
        )


@dataclass(frozen=True, slots=True)
class ProjectMemoryUri:
    """项目共享记忆主题 URI：`ello://projects/<pid>/memory/<topic>`。"""

    project_id: str
    topic: str

    @property
    def is_v3_reserved(self) -> bool:
        """是否属于 v3 预留命名空间。"""
        return False

    def to_uri(self) -> str:
        """格式化为规范 `ello://` 字符串。"""
        return project_memory_uri(self.project_id, self.topic)


@dataclass(frozen=True, slots=True)
class ProjectKbUri:
    """v3 预留项目知识库 URI：`ello://projects/<pid>/kb/<path>[#<fragment>]`。"""

    project_id: str
    path: str
    fragment: str | None = None

    @property
    def is_v3_reserved(self) -> bool:
        """是否属于 v3 预留命名空间。"""
        return True

    def to_uri(self) -> str:
        """格式化为规范 `ello://` 字符串。"""
        return project_kb_uri(self.project_id, self.path, fragment=self.fragment)


@dataclass(frozen=True, slots=True)
class VaultKbUri:
    """v3 预留个人/外部 Vault 知识库 URI：`ello://kb/<vault_id>/<path>[#<fragment>]`。"""

    vault_id: str
    path: str
    fragment: str | None = None

    @property
    def is_v3_reserved(self) -> bool:
        """是否属于 v3 预留命名空间。"""
        return True

    def to_uri(self) -> str:
        """格式化为规范 `ello://` 字符串。"""
        return vault_kb_uri(self.vault_id, self.path, fragment=self.fragment)


@dataclass(frozen=True, slots=True)
class CanvasUri:
    """v3 预留画布及节点 URI：`ello://canvas/<cid>[#<node_id>]`。"""

    canvas_id: str
    node_id: str | None = None

    @property
    def is_v3_reserved(self) -> bool:
        """是否属于 v3 预留命名空间。"""
        return True

    def to_uri(self) -> str:
        """格式化为规范 `ello://` 字符串。"""
        return canvas_uri(self.canvas_id, self.node_id)


@dataclass(frozen=True, slots=True)
class HighlightUri:
    """v3 预留高亮批注 URI：`ello://highlights/<hl_id>`。"""

    highlight_id: str

    @property
    def is_v3_reserved(self) -> bool:
        """是否属于 v3 预留命名空间。"""
        return True

    def to_uri(self) -> str:
        """格式化为规范 `ello://` 字符串。"""
        return highlight_uri(self.highlight_id)


@dataclass(frozen=True, slots=True)
class ArtifactUri:
    """v3 预留产出物 URI：`ello://artifacts/<art_id>`。"""

    artifact_id: str

    @property
    def is_v3_reserved(self) -> bool:
        """是否属于 v3 预留命名空间。"""
        return True

    def to_uri(self) -> str:
        """格式化为规范 `ello://` 字符串。"""
        return artifact_uri(self.artifact_id)


type ElloUri = (
    SessionUri
    | BotMemoryUri
    | ProjectFileUri
    | ProjectMemoryUri
    | ProjectKbUri
    | VaultKbUri
    | CanvasUri
    | HighlightUri
    | ArtifactUri
)


def session_uri(session_id: str, node_id: str | None = None) -> str:
    """构造 `ello://sessions/<sid>[#<node_id>]`。"""
    sid = _validate_id(session_id, "session_id")
    base = f"{ELLO_URI_SCHEME}://sessions/{_encode_segment(sid)}"
    if node_id is None:
        return base
    nid = _validate_id(node_id, "node_id")
    return f"{base}#{_encode_segment(nid)}"


def bot_memory_uri(bot_id: str, topic: str) -> str:
    """构造 `ello://bots/<bot_id>/memory/<topic>`。"""
    bid = _validate_id(bot_id, "bot_id")
    rel = _validate_rel_path(topic, "topic")
    return f"{ELLO_URI_SCHEME}://bots/{_encode_segment(bid)}/memory/{_encode_path(rel)}"


def project_file_uri(
    project_id: str,
    path: str,
    *,
    start_line: int | None = None,
    end_line: int | None = None,
) -> str:
    """构造 `ello://projects/<pid>/files/<path>[#L<a>[-L<b>]]`。"""
    pid = _validate_id(project_id, "project_id")
    rel = _validate_rel_path(path, "file path")
    s_line, e_line = _validate_line_range(start_line, end_line)
    base = f"{ELLO_URI_SCHEME}://projects/{_encode_segment(pid)}/files/{_encode_path(rel)}"
    if s_line is None:
        return base
    if e_line is None:
        return f"{base}#L{s_line}"
    return f"{base}#L{s_line}-L{e_line}"


def project_memory_uri(project_id: str, topic: str) -> str:
    """构造 `ello://projects/<pid>/memory/<topic>`。"""
    pid = _validate_id(project_id, "project_id")
    rel = _validate_rel_path(topic, "topic")
    return f"{ELLO_URI_SCHEME}://projects/{_encode_segment(pid)}/memory/{_encode_path(rel)}"


def project_kb_uri(project_id: str, path: str, *, fragment: str | None = None) -> str:
    """构造 v3 预留 `ello://projects/<pid>/kb/<path>[#<fragment>]`。"""
    pid = _validate_id(project_id, "project_id")
    rel = _validate_rel_path(path, "kb path")
    base = f"{ELLO_URI_SCHEME}://projects/{_encode_segment(pid)}/kb/{_encode_path(rel)}"
    if fragment is None:
        return base
    frag = _validate_id(fragment, "fragment")
    return f"{base}#{_encode_segment(frag)}"


def vault_kb_uri(vault_id: str, path: str, *, fragment: str | None = None) -> str:
    """构造 v3 预留 `ello://kb/<vault_id>/<path>[#<fragment>]`。"""
    vid = _validate_id(vault_id, "vault_id")
    rel = _validate_rel_path(path, "kb path")
    base = f"{ELLO_URI_SCHEME}://kb/{_encode_segment(vid)}/{_encode_path(rel)}"
    if fragment is None:
        return base
    frag = _validate_id(fragment, "fragment")
    return f"{base}#{_encode_segment(frag)}"


def canvas_uri(canvas_id: str, node_id: str | None = None) -> str:
    """构造 v3 预留 `ello://canvas/<cid>[#<node_id>]`。"""
    cid = _validate_id(canvas_id, "canvas_id")
    base = f"{ELLO_URI_SCHEME}://canvas/{_encode_segment(cid)}"
    if node_id is None:
        return base
    nid = _validate_id(node_id, "node_id")
    return f"{base}#{_encode_segment(nid)}"


def highlight_uri(highlight_id: str) -> str:
    """构造 v3 预留 `ello://highlights/<hl_id>`。"""
    hid = _validate_id(highlight_id, "highlight_id")
    return f"{ELLO_URI_SCHEME}://highlights/{_encode_segment(hid)}"


def artifact_uri(artifact_id: str) -> str:
    """构造 v3 预留 `ello://artifacts/<art_id>`。"""
    aid = _validate_id(artifact_id, "artifact_id")
    return f"{ELLO_URI_SCHEME}://artifacts/{_encode_segment(aid)}"


def format_ello_uri(parsed: ElloUri) -> str:
    """将结构化 `ElloUri` 格式化为规范字符串。"""
    return parsed.to_uri()


def _parse_project_uri(segments: list[str], fragment: str) -> ProjectFileUri | ProjectMemoryUri | ProjectKbUri:
    if len(segments) < 3:
        raise InvalidUriError("Project URI must include project_id, subcollection, and target path")
    pid = _validate_id(segments[0], "project_id")
    sub = segments[1]
    rel = _validate_rel_path("/".join(segments[2:]), "project resource path")
    if sub == "files":
        if not fragment:
            return ProjectFileUri(project_id=pid, path=rel)
        match = _LINE_RANGE_RE.match(fragment)
        if match is None:
            raise InvalidUriError(f"Invalid line range fragment in project file URI: #{fragment}")
        start_line = int(match.group(1))
        end_line = int(match.group(2)) if match.group(2) is not None else None
        _validate_line_range(start_line, end_line)
        return ProjectFileUri(project_id=pid, path=rel, start_line=start_line, end_line=end_line)
    if sub == "memory":
        if fragment:
            raise InvalidUriError("Project memory URI does not accept a fragment")
        return ProjectMemoryUri(project_id=pid, topic=rel)
    if sub == "kb":
        frag = _validate_id(fragment, "fragment") if fragment else None
        return ProjectKbUri(project_id=pid, path=rel, fragment=frag)
    raise InvalidUriError(f"Unsupported project subcollection in ello:// URI: {sub!r}")


def _parse_single_id_collection(
    collection: str,
    segments: list[str],
    fragment: str,
) -> SessionUri | CanvasUri | HighlightUri | ArtifactUri:
    if len(segments) != 1:
        raise InvalidUriError(f"ello://{collection}/... expects exactly one identifier segment")
    ident = _validate_id(segments[0], f"{collection} id")
    if collection == "sessions":
        node_id = _validate_id(fragment, "node_id") if fragment else None
        return SessionUri(session_id=ident, node_id=node_id)
    if collection == "canvas":
        node_id = _validate_id(fragment, "node_id") if fragment else None
        return CanvasUri(canvas_id=ident, node_id=node_id)
    if fragment:
        raise InvalidUriError(f"ello://{collection}/... does not accept a fragment")
    if collection == "highlights":
        return HighlightUri(highlight_id=ident)
    return ArtifactUri(artifact_id=ident)


def _parse_bot_uri(segments: list[str], fragment: str) -> BotMemoryUri:
    if len(segments) < 3 or segments[1] != "memory":
        raise InvalidUriError("Bot URI must match ello://bots/<bot_id>/memory/<topic>")
    if fragment:
        raise InvalidUriError("Bot memory URI does not accept a fragment")
    return BotMemoryUri(
        bot_id=_validate_id(segments[0], "bot_id"),
        topic=_validate_rel_path("/".join(segments[2:]), "topic"),
    )


def _parse_vault_kb_uri(segments: list[str], fragment: str) -> VaultKbUri:
    if len(segments) < 2:
        raise InvalidUriError("KB URI must match ello://kb/<vault_id>/<path>")
    frag = _validate_id(fragment, "fragment") if fragment else None
    return VaultKbUri(
        vault_id=_validate_id(segments[0], "vault_id"),
        path=_validate_rel_path("/".join(segments[1:]), "kb path"),
        fragment=frag,
    )


def parse_ello_uri(uri: str) -> ElloUri:
    """解析并校验 `ello://` 规范资源 URI，返回强类型值对象。"""
    if not uri or any(ch.isspace() for ch in uri):
        raise InvalidUriError(f"Invalid ello:// URI: {uri!r}")
    parts = urlsplit(uri)
    if parts.scheme != ELLO_URI_SCHEME or parts.query or not parts.netloc:
        raise InvalidUriError(f"Invalid ello:// URI structure: {uri!r}")
    if not parts.path.startswith("/"):
        raise InvalidUriError(f"Missing resource path in ello:// URI: {uri!r}")
    raw_path = parts.path[1:]
    if not raw_path or raw_path.startswith("/") or raw_path.endswith("/"):
        raise InvalidUriError(f"Missing or malformed resource path in ello:// URI: {uri!r}")

    collection = parts.netloc
    segments = [unquote(seg) for seg in raw_path.split("/")]
    fragment = unquote(parts.fragment) if parts.fragment else ""

    if collection in {"sessions", "canvas", "highlights", "artifacts"}:
        return _parse_single_id_collection(collection, segments, fragment)
    if collection == "bots":
        return _parse_bot_uri(segments, fragment)
    if collection == "projects":
        return _parse_project_uri(segments, fragment)
    if collection == "kb":
        return _parse_vault_kb_uri(segments, fragment)
    raise InvalidUriError(f"Unsupported or non-plural collection in ello:// URI: {collection!r}")


__all__ = [
    "ELLO_URI_SCHEME",
    "ArtifactUri",
    "BotMemoryUri",
    "CanvasUri",
    "ElloUri",
    "HighlightUri",
    "ProjectFileUri",
    "ProjectKbUri",
    "ProjectMemoryUri",
    "SessionUri",
    "VaultKbUri",
    "artifact_uri",
    "bot_memory_uri",
    "canvas_uri",
    "format_ello_uri",
    "highlight_uri",
    "parse_ello_uri",
    "project_file_uri",
    "project_kb_uri",
    "project_memory_uri",
    "session_uri",
    "vault_kb_uri",
]
