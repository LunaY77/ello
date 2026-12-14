# pyright: strict
"""轻量无状态执行节点 CLI：`ello node join`、`ello node start` 与 `ello node status`。

特点：
- 不创建任何业务 SQLite，仅以跨平台受保护权限（POSIX `0o600` / Windows 仅当前用户 DACL）保存 `$ELLO_HOME/node.json`；
- `join` 强制校验配对 URI 版本 `v=1`、角色 `r=n`（拒绝 `r=u`）、未过期，并完成 Ed25519 挑战验签后才落盘；
- `start` 使用 `DirectWsTransport` + `Bearer ello_dev_...` 反向连入主脑，支持 15s 心跳、指数退避重连与 `4401` 吊销即停；
- `status` 输出本地节点脱敏摘要，绝不打印明文 `device_token`。
"""

from __future__ import annotations

import asyncio
import contextlib
import json
import signal
import sys
from collections.abc import Generator, Sequence
from contextlib import contextmanager
from contextvars import ContextVar
from pathlib import Path
from typing import Annotated, Any, cast

import httpx
import typer

from ello.assembly import Paths
from ello.core.errors import DomainError
from ello.services.host_bridge import (
    DEFAULT_HEARTBEAT_INTERVAL_SEC,
    DEFAULT_NODE_CONFIG_FILENAME,
    KNOWN_HOST_CAPABILITIES,
    HostCapability,
    NodeAgent,
    join_node,
    load_node_config,
)

node_app = typer.Typer(
    name="node",
    help="轻量无状态执行节点：扫码配对加入主脑、反向长连执行任务与查看节点状态。",
    no_args_is_help=True,
)

_HTTP_TRANSPORT_OVERRIDE: ContextVar[httpx.BaseTransport | None] = ContextVar(
    "ello_node_http_transport_override",
    default=None,
)


@contextmanager
def node_http_transport_override(transport: httpx.BaseTransport) -> Generator[None]:
    """在离线单测中临时注入自定义 `httpx.BaseTransport`，退出时自动恢复。"""
    token = _HTTP_TRANSPORT_OVERRIDE.set(transport)
    try:
        yield
    finally:
        _HTTP_TRANSPORT_OVERRIDE.reset(token)


def _default_node_config_path() -> Path:
    return Paths(Paths.from_env().home.resolve()).home / DEFAULT_NODE_CONFIG_FILENAME


def _parse_capabilities(raw_caps: Sequence[str] | None) -> tuple[HostCapability, ...] | None:
    if not raw_caps:
        return None
    parsed: list[HostCapability] = []
    for item in raw_caps:
        for part in item.split(","):
            cap = part.strip()
            if not cap:
                continue
            if cap not in KNOWN_HOST_CAPABILITIES:
                allowed = ", ".join(sorted(KNOWN_HOST_CAPABILITIES))
                raise ValueError(f"Unsupported host capability {cap!r}. Allowed: {allowed}")
            parsed.append(cast(HostCapability, cap))
    return tuple(dict.fromkeys(parsed)) if parsed else None


@contextlib.contextmanager
def _bind_node_stop_signals(loop: asyncio.AbstractEventLoop, on_stop: Any) -> Generator[None]:
    """跨平台绑定节点优雅停止信号（兼容 Linux/macOS 事件循环句柄与 Windows ProactorEventLoop）。"""
    if sys.platform != "win32":
        for sig in (signal.SIGTERM, signal.SIGINT):
            loop.add_signal_handler(sig, on_stop)
        try:
            yield
        finally:
            for sig in (signal.SIGTERM, signal.SIGINT):
                loop.remove_signal_handler(sig)
        return

    win_signals: list[signal.Signals] = [signal.SIGINT, signal.SIGTERM]
    sigbreak = getattr(signal, "SIGBREAK", None)
    if isinstance(sigbreak, signal.Signals):
        win_signals.append(sigbreak)

    def _win_handler(_signum: int, _frame: Any) -> None:
        with contextlib.suppress(RuntimeError):
            loop.call_soon_threadsafe(on_stop)

    prev_handlers: dict[signal.Signals, Any] = {}
    for sig in win_signals:
        with contextlib.suppress(ValueError, OSError):
            prev_handlers[sig] = signal.signal(sig, _win_handler)
    try:
        yield
    finally:
        for sig, prev in prev_handlers.items():
            with contextlib.suppress(ValueError, OSError):
                signal.signal(sig, prev)


@node_app.command("join")
def node_join_cmd(
    pairing_uri: Annotated[
        str, typer.Argument(help="主脑签发的一次性执行节点配对链接（ello://pair?v=1&...&r=n...）。")
    ],
    name: Annotated[str | None, typer.Option("--name", help="节点展示名（默认使用本机主机名）。")] = None,
    host_id: Annotated[str | None, typer.Option("--host-id", help="可选自定义稳定 host_id 标识符。")] = None,
    capability: Annotated[
        list[str] | None,
        typer.Option(
            "--capability",
            "-c",
            help="显式开启的节点能力（可重复或逗号分隔，如 linux_shell,docker_ops,local_git,local_fs）。",
        ),
    ] = None,
    config: Annotated[
        Path | None,
        typer.Option("--config", help="node.json 保存路径（默认 $ELLO_HOME/node.json）。"),
    ] = None,
    as_json: Annotated[bool, typer.Option("--json", help="以 JSON 格式输出配对结果（自动脱敏 Token）。")] = False,
) -> None:
    """使用 `ello://pair?...` 配对码完成主脑 Ed25519 验签换发，并安全写入本地 `node.json`。"""
    config_path = config.resolve() if config is not None else _default_node_config_path()
    try:
        caps = _parse_capabilities(capability)
        node_cfg = join_node(
            pairing_uri,
            config_path=config_path,
            device_name=name,
            host_id=host_id,
            capabilities=caps,
            http_transport=_HTTP_TRANSPORT_OVERRIDE.get(),
        )
        summary = node_cfg.redacted_summary()
        summary["config_path"] = str(config_path)
        if as_json:
            typer.echo(json.dumps({"ok": True, "node": summary}, ensure_ascii=False, indent=2))
        else:
            typer.echo(
                f"节点已加入主脑: host_id={node_cfg.host_id} device_id={node_cfg.device_id} "
                f"server={node_cfg.server_id} fp={node_cfg.server_fingerprint} "
                f"capabilities={','.join(node_cfg.capabilities)}"
            )
    except (OSError, ValueError, RuntimeError, DomainError, httpx.HTTPError) as exc:
        typer.echo(str(exc), err=True)
        raise typer.Exit(code=1) from None


@node_app.command("start")
def node_start_cmd(
    config: Annotated[
        Path | None,
        typer.Option("--config", help="node.json 路径（默认 $ELLO_HOME/node.json）。"),
    ] = None,
    capability: Annotated[
        list[str] | None,
        typer.Option("--capability", "-c", help="临时覆盖本次启动上报的能力列表。"),
    ] = None,
    heartbeat_interval: Annotated[
        float,
        typer.Option(
            "--heartbeat-interval",
            min=1.0,
            max=60.0,
            help="向主脑发送 host.heartbeat 的间隔秒数（默认 15s）。",
        ),
    ] = DEFAULT_HEARTBEAT_INTERVAL_SEC,
    cwd: Annotated[
        Path | None,
        typer.Option("--cwd", help="可选工作区根目录（设置后 local_fs 与子进程默认工作目录受此约束）。"),
    ] = None,
) -> None:
    """启动轻量执行节点，反向长连主脑 `WS /v1/hosts/bridge` 并执行跨机任务。"""
    config_path = config.resolve() if config is not None else _default_node_config_path()
    try:
        node_cfg = load_node_config(config_path)
        caps_override = _parse_capabilities(capability)
        if caps_override is not None:
            node_cfg = node_cfg.model_copy(update={"capabilities": caps_override})

        ledger_path = config_path.parent / "node-jobs.json"
        agent = NodeAgent(
            node_cfg,
            heartbeat_interval_sec=heartbeat_interval,
            workspace_root=cwd.resolve() if cwd is not None else None,
            ledger_path=ledger_path,
        )

        async def _serve_node() -> int:
            loop = asyncio.get_running_loop()
            with _bind_node_stop_signals(loop, agent.request_stop):
                return await agent.run()

        exit_code = asyncio.run(_serve_node())
    except (OSError, ValueError, RuntimeError, DomainError) as exc:
        typer.echo(str(exc), err=True)
        raise typer.Exit(code=1) from None
    if exit_code != 0:
        if agent.is_revoked:
            typer.echo(f"设备凭据已被主脑吊销（WS 4401），已停止重连: {agent.revoked_reason}", err=True)
        raise typer.Exit(code=exit_code)


@node_app.command("status")
def node_status_cmd(
    config: Annotated[
        Path | None,
        typer.Option("--config", help="node.json 路径（默认 $ELLO_HOME/node.json）。"),
    ] = None,
    as_json: Annotated[bool, typer.Option("--json", help="以 JSON 格式输出脱敏节点状态摘要。")] = False,
) -> None:
    """展示本地执行节点配置与凭据脱敏摘要（严禁打印明文 Device Token）。"""
    config_path = config.resolve() if config is not None else _default_node_config_path()
    try:
        node_cfg = load_node_config(config_path)
        summary = node_cfg.redacted_summary()
        summary["config_path"] = str(config_path)
        summary["configured"] = True
        if as_json:
            typer.echo(json.dumps(summary, ensure_ascii=False, indent=2))
        else:
            typer.echo(f"host_id:            {node_cfg.host_id}")
            typer.echo(f"display_name:       {node_cfg.display_name}")
            typer.echo(f"device_id:          {node_cfg.device_id}")
            typer.echo(f"token:              {summary['device_token_preview']}")
            typer.echo(f"endpoint:           {node_cfg.endpoint}")
            typer.echo(f"server_id:          {node_cfg.server_id}")
            typer.echo(f"server_fingerprint: {node_cfg.server_fingerprint}")
            typer.echo(f"transport:          {node_cfg.transport}")
            typer.echo(f"capabilities:       {', '.join(node_cfg.capabilities)}")
            typer.echo(f"config_path:        {config_path}")
    except FileNotFoundError:
        if as_json:
            typer.echo(
                json.dumps(
                    {"configured": False, "config_path": str(config_path)},
                    ensure_ascii=False,
                    indent=2,
                )
            )
        else:
            typer.echo(f"未配置执行节点（{config_path} 不存在）。请先运行 `ello node join <ello://pair?...>`。")
        raise typer.Exit(code=1) from None
    except (OSError, ValueError, RuntimeError, DomainError) as exc:
        typer.echo(str(exc), err=True)
        raise typer.Exit(code=1) from None


def register_node_cli(root_app: typer.Typer) -> None:
    """将 `ello node` 子命令注册到主 `ello` Typer 应用。"""
    root_app.add_typer(node_app, name="node")


__all__ = [
    "node_app",
    "node_http_transport_override",
    "register_node_cli",
]
