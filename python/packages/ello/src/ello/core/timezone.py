"""为免打扰时段、日程及健康状态选取同一个可持久化的时区名。"""

import os
from contextlib import suppress
from pathlib import Path
from zoneinfo import TZPATH, ZoneInfo, ZoneInfoNotFoundError, available_timezones

from ello.core.logging import log


def _parse_zone_tab(path: Path) -> set[str]:
    locations: set[str] = set()
    with suppress(OSError, UnicodeError):
        for line in path.read_text().splitlines():
            cols = line.split("\t")
            if not line.startswith("#") and len(cols) >= 3:
                locations.add(cols[2])
    return locations


def _find_matching_zone(name: str, data: bytes, roots: list[Path]) -> ZoneInfo | None:
    for root in roots:
        with suppress(OSError):
            path = root / name
            if path.stat().st_size == len(data) and path.read_bytes() == data:
                return ZoneInfo(name)
            return None
    return None


def _match_file(data: bytes, roots: list[Path]) -> ZoneInfo | None:
    if not data.startswith(b"TZif"):
        return None
    # 多个别名可有完全相同的内容，优先选地名表里的名字。
    locations: set[str] = set()
    for root in roots:
        locations.update(_parse_zone_tab(root / "zone.tab"))
    names = available_timezones() - {"localtime", "posixrules"}
    for name in sorted(names, key=lambda n: (n not in locations, n)):
        zone = _find_matching_zone(name, data, roots)
        if zone is not None:
            return zone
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
        log.warning(
            f"环境变量 TZ={tz_env!r} 不是有效的 IANA 时区名，回退到系统时区识别",
            event_name="timezone_env_invalid",
            tz_env=tz_env,
        )
        return None


def _zone_from_symlink(local: Path, roots: list[Path]) -> ZoneInfo | None:
    if not local.is_symlink():
        return None
    try:
        target = local.resolve(strict=True)
    except (OSError, RuntimeError):
        return None
    for root in roots:
        with suppress(ValueError, ZoneInfoNotFoundError):
            return ZoneInfo(target.relative_to(root.resolve()).as_posix())
    return None


def owner_zone(configured: str, etc: Path, *, tz_env: str | None = None) -> ZoneInfo:
    """依次读取显式配置、环境和系统时区，无法识别系统时区时告警。"""
    if configured:
        return ZoneInfo(configured)
    if zone := _zone_from_tz_env(tz_env if tz_env is not None else os.environ.get("TZ")):
        return zone
    local = etc / "localtime"
    roots = [Path(d) for d in TZPATH if Path(d).is_dir()]
    if zone := _zone_from_symlink(local, roots):
        return zone
    with suppress(OSError, ValueError, ZoneInfoNotFoundError):
        return ZoneInfo((etc / "timezone").read_text().strip())
    with suppress(OSError):
        if zone := _match_file(local.read_bytes(), roots):
            return zone
    log.warning(
        '无法识别系统时区，使用 UTC。可在 config.toml 顶层设置 timezone = "Asia/Shanghai" 等 IANA 时区名。',
        event_name="timezone_fallback_utc",
    )
    return ZoneInfo("UTC")
