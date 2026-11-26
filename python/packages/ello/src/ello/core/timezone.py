"""为免打扰时段、日程及健康状态选取同一个可持久化的时区名。"""

import os
from contextlib import suppress
from pathlib import Path
from zoneinfo import TZPATH, ZoneInfo, ZoneInfoNotFoundError, available_timezones

from loguru import logger


def _match_file(data: bytes, roots: list[Path]) -> ZoneInfo | None:
    if not data.startswith(b"TZif"):
        return None
    # 多个别名可有完全相同的内容，优先选地名表里的名字。
    locations: set[str] = set()
    for root in roots:
        with suppress(OSError, UnicodeError):
            for line in (root / "zone.tab").read_text().splitlines():
                cols = line.split("\t")
                if not line.startswith("#") and len(cols) >= 3:
                    locations.add(cols[2])
    names = available_timezones() - {"localtime", "posixrules"}
    for name in sorted(names, key=lambda n: (n not in locations, n)):
        for root in roots:
            with suppress(OSError):
                path = root / name
                if path.stat().st_size == len(data) and path.read_bytes() == data:
                    return ZoneInfo(name)
                break
    return None


def _zone_from_tz_env(tz_env: str | None) -> ZoneInfo | None:
    if not tz_env:
        return None
    candidate = tz_env.strip().removeprefix(":")
    if not candidate:
        return None
    try:
        return ZoneInfo(candidate)
    except (ZoneInfoNotFoundError, ValueError):
        logger.warning("环境变量 TZ={!r} 不是有效的 IANA 时区名，回退到系统时区识别", tz_env)
        return None


def owner_zone(configured: str, etc: Path, *, tz_env: str | None = None) -> ZoneInfo:
    """依次读取显式配置、环境和系统时区，无法识别系统时区时告警。"""
    if configured:
        return ZoneInfo(configured)
    if zone := _zone_from_tz_env(tz_env if tz_env is not None else os.environ.get("TZ")):
        return zone
    local = etc / "localtime"
    roots = [Path(d) for d in TZPATH if Path(d).is_dir()]
    if local.is_symlink():
        with suppress(OSError, RuntimeError):
            target = local.resolve(strict=True)
            for root in roots:
                with suppress(ValueError, ZoneInfoNotFoundError):
                    return ZoneInfo(target.relative_to(root.resolve()).as_posix())
    with suppress(OSError, ValueError, ZoneInfoNotFoundError):
        return ZoneInfo((etc / "timezone").read_text().strip())
    with suppress(OSError):
        if zone := _match_file(local.read_bytes(), roots):
            return zone
    logger.warning('无法识别系统时区，使用 UTC。可在 config.toml 顶层设置 timezone = "Asia/Shanghai" 等 IANA 时区名。')
    return ZoneInfo("UTC")
