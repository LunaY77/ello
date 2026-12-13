# pyright: strict
"""按需 `chrome-devtools-mcp` 只读前端调试通道配置生成器。

基于 Electron 40 `CdpWsProxy` 暴露的本机回环带令牌单页 CDP 地址，生成面向
`ChromeDevTools/chrome-devtools-mcp` 的即插即用只读挂载配置：
- 仅暴露 Console / Network / Performance 只读诊断，所有页面写操作继续归口 `ello browser`；
- 严格校验 `browser_tab_id`（`btab_` 前缀）与回环地址（拒绝非回环远端 CDP 泄露）。
"""

from __future__ import annotations

import ipaddress
from urllib.parse import parse_qsl, urlencode, urlparse, urlunparse

from pydantic import BaseModel, ConfigDict, Field, JsonValue

from .models import validate_browser_tab_id

READONLY_DEVTOOLS_TOOLS: tuple[str, ...] = (
    "list_console_messages",
    "get_console_message",
    "list_network_requests",
    "get_network_request",
    "performance_start_trace",
    "performance_stop_trace",
    "performance_analyze_insight",
    "take_snapshot",
    "take_screenshot",
)


class DevToolsMcpConfig(BaseModel):
    """按需挂载 Google 官方 `chrome-devtools-mcp` 的只读调试配置载荷。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    server_name: str = Field(default="chrome-devtools", min_length=1)
    browser_tab_id: str = Field(min_length=1)
    host_id: str | None = None
    read_only: bool = True
    command: str = "npx"
    args: tuple[str, ...]
    cdp_ws_url: str = Field(min_length=1)
    redacted_cdp_ws_url: str = Field(min_length=1)
    allowed_tools: tuple[str, ...] = READONLY_DEVTOOLS_TOOLS
    mcp_servers: dict[str, JsonValue]
    notes: str = Field(min_length=1)


def _assert_loopback_cdp_url(cdp_ws_url: str) -> str:
    """校验 CDP 地址为受控本机回环 `ws://` 或 `http://` 端点，拒绝远端地址。"""
    cleaned = cdp_ws_url.strip()
    parsed = urlparse(cleaned)
    if parsed.scheme not in {"ws", "wss", "http", "https"} or not parsed.hostname:
        raise ValueError(f"Invalid CDP endpoint URL: {cdp_ws_url!r}")
    host = parsed.hostname.lower()
    is_loopback = host == "localhost"
    if not is_loopback:
        try:
            is_loopback = ipaddress.ip_address(host).is_loopback
        except ValueError:
            is_loopback = False
    if not is_loopback:
        raise ValueError(f"Refusing non-loopback CDP endpoint host: {host!r}")
    return cleaned


def redact_cdp_ws_url(cdp_ws_url: str) -> str:
    """脱敏 CDP URL 中的 `token` 查询参数，便于日志与界面安全展示。"""
    parsed = urlparse(cdp_ws_url)
    if not parsed.query:
        return cdp_ws_url
    pairs = [(k, "<redacted>" if k.lower() in {"token", "ticket", "key"} else v) for k, v in parse_qsl(parsed.query)]
    return urlunparse(parsed._replace(query=urlencode(pairs)))


def build_chrome_devtools_mcp_config(
    browser_tab_id: str,
    cdp_ws_url: str,
    *,
    host_id: str | None = None,
    server_name: str = "chrome-devtools",
) -> DevToolsMcpConfig:
    """为指定 `btab_` 单页构造只读 `chrome-devtools-mcp` MCP Server 配置。"""
    valid_tab_id = validate_browser_tab_id(browser_tab_id)
    valid_cdp = _assert_loopback_cdp_url(cdp_ws_url)
    redacted = redact_cdp_ws_url(valid_cdp)
    args = (
        "-y",
        "chrome-devtools-mcp@latest",
        "--wsEndpoint",
        valid_cdp,
        "--isolated",
    )
    mcp_entry: dict[str, JsonValue] = {
        "command": "npx",
        "args": list(args),
        "env": {
            "ELLO_BROWSER_TAB_ID": valid_tab_id,
            "ELLO_DEVTOOLS_READ_ONLY": "1",
        },
    }
    return DevToolsMcpConfig(
        server_name=server_name,
        browser_tab_id=valid_tab_id,
        host_id=host_id,
        read_only=True,
        command="npx",
        args=args,
        cdp_ws_url=valid_cdp,
        redacted_cdp_ws_url=redacted,
        allowed_tools=READONLY_DEVTOOLS_TOOLS,
        mcp_servers={server_name: mcp_entry},
        notes=(
            "Read-only DevTools diagnostics (Console / Network / Performance) attached to the "
            "authenticated loopback CdpWsProxy endpoint. Keep all page mutations on `ello browser`."
        ),
    )


__all__ = [
    "READONLY_DEVTOOLS_TOOLS",
    "DevToolsMcpConfig",
    "build_chrome_devtools_mcp_config",
    "redact_cdp_ws_url",
]
