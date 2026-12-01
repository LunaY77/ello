"""QQ OneBot v11 连接器装配入口。"""

from __future__ import annotations

from typing import TYPE_CHECKING

from starlette.routing import WebSocketRoute

from .client import OneBotClient, QQCredentials
from .sender import QQSender
from .source import QQSource

if TYPE_CHECKING:
    from ello.services.shell import Shell

__all__ = ["OneBotClient", "QQCredentials", "QQSender", "QQSource", "register"]


def register(shell: Shell) -> QQSource | None:
    """按配置装配 QQ 入站源与外发连接器并注册到 Ello 服务。"""
    config = shell.config.connectors.qq
    if config is None or not config.enabled:
        return None
    creds = QQCredentials(config)
    client = OneBotClient(config, creds)
    source = QQSource(config, client, shell.outbox, shell.zone, shell.approvals)
    sender = QQSender(config, client)
    if not creds.ready:
        shell.outbox.paused.add(source.name)
    if config.mode == "reverse":
        shell.routes.append(WebSocketRoute(config.reverse_path, client.handle_reverse_ws))
    shell.register_connector(sender, source)
    return source
