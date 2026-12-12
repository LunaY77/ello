# pyright: strict
"""Bot 唯一名称校验、Unicode `name_key` 归一化与最长前缀 `@` 提及解析引擎。"""

from __future__ import annotations

import re
import unicodedata
from collections.abc import Sequence

from ello.models.bot import BotRow

from .errors import InvalidBotNameError

BOT_NAME_MAX_LENGTH = 64
FORBIDDEN_BOT_NAME_CHARS: frozenset[str] = frozenset({"@", "/", "\\", "`", "[", "]", "<", ">"})

_HORIZONTAL_WS_CHARS = " \t\u00a0"
_HORIZONTAL_WS_RE = re.compile(r"[ \t\u00a0]+")
_FENCED_CODE_RE = re.compile(r"(`{3,}|~{3,})[\s\S]*?\1")
_INLINE_CODE_RE = re.compile(r"(`+)([^\n]*?)\1")
_URL_RE = re.compile(r"https?://\S+")

_EMAIL_LOCAL_CHARS: frozenset[str] = frozenset("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789._+-")
_ASCII_TOKEN_CHARS: frozenset[str] = frozenset("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-")
_VALID_LEFT_OPENING_PUNCT: frozenset[str] = frozenset("([{（「『【，。；、：！？\"'“‘\ufffc")


def _has_control_or_newline_char(ch: str) -> bool:
    if ord(ch) < 32:
        return True
    category = unicodedata.category(ch)
    return category.startswith("C") or category in ("Zl", "Zp")


def validate_bot_name(raw: str) -> str:
    """校验并规范化单一 Bot `name`（NFC 归一化、剥离前导 `@`、折叠水平空白、长度 `1..64`）。"""
    normalized = unicodedata.normalize("NFC", raw)
    stripped_leading = normalized.strip(_HORIZONTAL_WS_CHARS).lstrip("@")
    collapsed = _HORIZONTAL_WS_RE.sub(" ", stripped_leading).strip(" ")

    if not collapsed:
        raise InvalidBotNameError(
            f"Invalid bot name {raw!r}: name must not be empty.",
            details={"name": raw, "reason": "empty"},
        )
    if len(collapsed) > BOT_NAME_MAX_LENGTH:
        raise InvalidBotNameError(
            f"Invalid bot name {raw!r}: length {len(collapsed)} exceeds {BOT_NAME_MAX_LENGTH} characters.",
            details={"name": raw, "max_length": BOT_NAME_MAX_LENGTH},
        )
    for ch in collapsed:
        if ch in FORBIDDEN_BOT_NAME_CHARS:
            raise InvalidBotNameError(
                f"Invalid bot name {raw!r}: character {ch!r} is forbidden.",
                details={"name": raw, "forbidden_char": ch},
            )
        if _has_control_or_newline_char(ch):
            raise InvalidBotNameError(
                f"Invalid bot name {raw!r}: control or newline characters are forbidden.",
                details={"name": raw, "reason": "control_character"},
            )
    return collapsed


def normalize_bot_name_key(raw: str) -> str:
    """将输入名称规范化为全 Unicode 大小写无关的唯一键（`validate_bot_name(raw).casefold()`）。"""
    return validate_bot_name(raw).casefold()


def mask_non_mention_spans(text: str) -> str:
    """将围栏代码块、行内代码与 `http(s)://` URL 替换为等长空格，保持原字符串索引对齐。"""

    def _blank(match: re.Match[str]) -> str:
        return " " * (match.end() - match.start())

    masked = _FENCED_CODE_RE.sub(_blank, text)
    masked = _INLINE_CODE_RE.sub(_blank, masked)
    return _URL_RE.sub(_blank, masked)


def _is_valid_left_boundary(text: str, at_index: int) -> bool:
    if at_index == 0:
        return True
    prev_ch = text[at_index - 1]
    if prev_ch in _EMAIL_LOCAL_CHARS:
        return False
    return prev_ch.isspace() or prev_ch in _VALID_LEFT_OPENING_PUNCT


def _is_valid_right_boundary(bot_name: str, text: str, end_index: int) -> bool:
    if end_index >= len(text):
        return True
    next_ch = text[end_index]
    if next_ch == "/":
        return False
    return not (bot_name and bot_name[-1] in _ASCII_TOKEN_CHARS and next_ch in _ASCII_TOKEN_CHARS)


def _sorted_bot_candidates(active_bots: Sequence[BotRow]) -> list[tuple[BotRow, str, str]]:
    prepared: list[tuple[BotRow, str, str]] = []
    for bot in active_bots:
        norm_name = unicodedata.normalize("NFC", bot.name)
        if not norm_name:
            continue
        raw_key = getattr(bot, "name_key", None)
        norm_key = raw_key if isinstance(raw_key, str) and raw_key else norm_name.casefold()
        prepared.append((bot, norm_name, norm_key))
    prepared.sort(key=lambda item: (-len(item[1]), item[0].id))
    return prepared


def _match_longest_at(
    at_idx: int,
    norm_text: str,
    masked_text: str,
    candidates: Sequence[tuple[BotRow, str, str]],
) -> tuple[BotRow, int] | None:
    text_len = len(masked_text)
    for bot, norm_name, norm_key in candidates:
        end_idx = at_idx + 1 + len(norm_name)
        if end_idx > text_len:
            continue
        if masked_text[at_idx + 1 : end_idx].casefold() != norm_key:
            continue
        if not _is_valid_right_boundary(norm_name, norm_text, end_idx):
            continue
        return bot, end_idx
    return None


def match_bot_mentions_longest(text: str, active_bots: Sequence[BotRow]) -> tuple[BotRow, ...]:
    """屏蔽代码块与 URL 后，在合法边界按 `len(bot.name)` 降序最长匹配活跃 Bot，按提及顺序去重返回。"""
    if not text or not active_bots:
        return ()

    norm_text = unicodedata.normalize("NFC", text)
    masked_text = mask_non_mention_spans(norm_text)
    candidates = _sorted_bot_candidates(active_bots)
    if not candidates:
        return ()

    matched: list[BotRow] = []
    seen_ids: set[str] = set()
    cursor = 0

    while cursor < len(masked_text):
        at_idx = masked_text.find("@", cursor)
        if at_idx == -1:
            break
        if not _is_valid_left_boundary(norm_text, at_idx):
            cursor = at_idx + 1
            continue

        hit = _match_longest_at(at_idx, norm_text, masked_text, candidates)
        if hit is None:
            cursor = at_idx + 1
            continue

        bot, end_idx = hit
        if bot.id not in seen_ids:
            seen_ids.add(bot.id)
            matched.append(bot)
        cursor = end_idx

    return tuple(matched)


def match_leading_bot_mention(text: str, active_bots: Sequence[BotRow]) -> tuple[BotRow, str] | None:
    """匹配消息首部 `@<Bot Name> [body]`（支持中文与空格多词名称最长前缀匹配），返回 `(bot, body_text)`。"""
    stripped = unicodedata.normalize("NFC", text).strip()
    if not stripped.startswith("@") or not active_bots:
        return None
    candidates = _sorted_bot_candidates(active_bots)
    hit = _match_longest_at(0, stripped, stripped, candidates)
    if hit is None:
        return None
    bot, end_idx = hit
    return bot, stripped[end_idx:].strip()


__all__ = [
    "BOT_NAME_MAX_LENGTH",
    "FORBIDDEN_BOT_NAME_CHARS",
    "mask_non_mention_spans",
    "match_bot_mentions_longest",
    "match_leading_bot_mention",
    "normalize_bot_name_key",
    "validate_bot_name",
]
