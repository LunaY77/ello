# pyright: strict
"""已配对设备运维 CLI 子命令：`ello devices list` 与 `ello devices revoke <device_id>`。

优先通过本机 `api.token` 调用运行中的控制面 API（确保即时清缓存、4401 踢断活跃 WS 并广播 SSE）；
当控制面未运行时自动降级直连本地 SQLite 数据库执行查询与吊销。
"""

from __future__ import annotations

import asyncio
import json
from typing import Annotated, Any

import httpx
import typer

from ello.assembly import Paths
from ello.core.database import Database
from ello.core.errors import DomainError
from ello.core.settings import ElloConfig, resolve_env_ref
from ello.services.auth import DeviceAuthService, ServerIdentityStore, normalize_pairing_endpoint

devices_app = typer.Typer(
    name="devices",
    help="查看与即时吊销已配对的 UI 客户端及执行节点。",
    no_args_is_help=True,
)


def _paths_from_env() -> Paths:
    return Paths(Paths.from_env().home.resolve())


def _resolve_local_api_target(paths: Paths) -> tuple[str, str | None]:
    """解析本机控制面地址与 Bearer Token（若 `api.token` 尚未生成则返回 None）。"""
    config = ElloConfig.load(paths.config)
    api = config.api
    base_url = normalize_pairing_endpoint(None, fallback_host=api.host, fallback_port=api.port)
    env_token = resolve_env_ref(f"${{{api.token_env}}}") or None
    token_path = paths.run / "api.token"
    file_token = token_path.read_text(encoding="utf-8").strip() if token_path.is_file() else None
    return base_url, env_token or file_token


def _try_http_list(base_url: str, token: str, *, include_revoked: bool) -> dict[str, Any] | None:
    try:
        with httpx.Client(
            base_url=base_url,
            headers={"Authorization": f"Bearer {token}"},
            timeout=5.0,
        ) as client:
            resp = client.get("/v1/devices", params={"include_revoked": str(include_revoked).lower()})
            if resp.status_code == 200:
                data: dict[str, Any] = resp.json()
                return data
            raise RuntimeError(f"API 返回错误 ({resp.status_code}): {resp.text}")
    except httpx.ConnectError:
        return None


def _try_http_revoke(base_url: str, token: str, device_id: str) -> bool | None:
    try:
        with httpx.Client(
            base_url=base_url,
            headers={"Authorization": f"Bearer {token}"},
            timeout=5.0,
        ) as client:
            resp = client.delete(f"/v1/devices/{device_id}")
            if resp.status_code in (200, 204):
                return True
            if resp.status_code == 404:
                raise RuntimeError(f"设备不存在: {device_id}")
            raise RuntimeError(f"API 返回错误 ({resp.status_code}): {resp.text}")
    except httpx.ConnectError:
        return None


async def _db_list_devices(paths: Paths, *, include_revoked: bool) -> dict[str, Any]:
    db = Database(paths.home)
    try:
        await db.init()
        service = DeviceAuthService(db, ServerIdentityStore(paths.server_identity))
        listing = await service.list_devices(include_revoked=include_revoked)
        return listing.model_dump(mode="json")
    finally:
        await db.close()


async def _db_revoke_device(paths: Paths, device_id: str) -> dict[str, Any]:
    db = Database(paths.home)
    try:
        await db.init()
        service = DeviceAuthService(db, ServerIdentityStore(paths.server_identity))
        revoked = await service.revoke_device(device_id)
        return revoked.model_dump(mode="json")
    finally:
        await db.close()


def _format_device_table(items: list[dict[str, Any]]) -> str:
    if not items:
        return "暂无已配对设备。"
    lines: list[str] = []
    for item in items:
        status_label = "revoked" if item.get("revoked_at") else ("online" if item.get("online") else "offline")
        host_suffix = f" host={item['host_id']}" if item.get("host_id") else ""
        lines.append(
            f"{item['id']}  {item['role']:<14}  {item['platform']:<8}  {status_label:<7}  {item['name']}{host_suffix}"
        )
    return "\n".join(lines)


@devices_app.command("list")
def devices_list_cmd(
    include_revoked: Annotated[
        bool,
        typer.Option("--all", "--include-revoked", help="包含已吊销的历史设备记录。"),
    ] = False,
    as_json: Annotated[bool, typer.Option("--json", help="以 JSON 格式输出设备清单。")] = False,
) -> None:
    """列出全部已配对设备及在线状态。"""
    paths = _paths_from_env()
    try:
        base_url, token = _resolve_local_api_target(paths)
        payload = _try_http_list(base_url, token, include_revoked=include_revoked) if token else None
        if payload is None:
            payload = asyncio.run(_db_list_devices(paths, include_revoked=include_revoked))
        if as_json:
            typer.echo(json.dumps(payload, ensure_ascii=False, indent=2))
        else:
            items = list(payload.get("items", []))
            typer.echo(_format_device_table(items))
    except (OSError, ValueError, RuntimeError, DomainError) as exc:
        typer.echo(str(exc), err=True)
        raise typer.Exit(code=1) from None


@devices_app.command("revoke")
def devices_revoke_cmd(
    device_id: Annotated[str, typer.Argument(help="待吊销的设备 ID（`dev_<ULID>`）。")],
    as_json: Annotated[bool, typer.Option("--json", help="以 JSON 格式输出吊销结果。")] = False,
) -> None:
    """即时吊销指定设备的访问凭据并断开其活跃 WebSocket 连接。"""
    paths = _paths_from_env()
    try:
        base_url, token = _resolve_local_api_target(paths)
        online_revoked = _try_http_revoke(base_url, token, device_id) if token else None
        if online_revoked is None:
            result = asyncio.run(_db_revoke_device(paths, device_id))
            mode = "offline_db"
        else:
            result = {"id": device_id, "revoked": True}
            mode = "live_api"
        if as_json:
            typer.echo(json.dumps({"ok": True, "mode": mode, "device": result}, ensure_ascii=False, indent=2))
        else:
            typer.echo(f"已吊销设备 {device_id} ({mode})")
    except (OSError, ValueError, RuntimeError, DomainError) as exc:
        typer.echo(str(exc), err=True)
        raise typer.Exit(code=1) from None


def register_devices_cli(root_app: typer.Typer) -> None:
    """将 `ello devices` 子命令注册到主 CLI。"""
    root_app.add_typer(devices_app, name="devices")


__all__ = ["devices_app", "register_devices_cli"]
