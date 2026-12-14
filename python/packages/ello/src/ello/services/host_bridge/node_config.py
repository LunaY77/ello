# pyright: strict
"""轻量无状态执行节点（`ello node`）配置持久化与 `ello node join` 强验签配对换发逻辑。

设计要点：
- 无独立业务 SQLite，仅原子保存本地 `node.json`（POSIX `0o600` / Windows 受保护仅当前用户 NTFS DACL）；
- `os.lstat` + `FILE_ATTRIBUTE_REPARSE_POINT` 严防符号链接与 Windows NTFS Junction 劫持读写；
- `join_node` 强制校验配对 URI 版本 `v=1`、角色 `r=n`（拒 `r=u`）、未过期，
  生成 128-bit `challenge` 换发并独立校验 `SHA-256(server_public_key)` 前 64-bit == `fp`
  及 Ed25519 挑战签名，验签失败立即丢弃且绝不落盘。
"""

from __future__ import annotations

import json
import os
import platform
import re
import secrets
import socket
import stat
import sys
from collections.abc import Callable, Sequence
from datetime import UTC, datetime
from pathlib import Path
from typing import Any

import httpx
from pydantic import BaseModel, ConfigDict, Field, ValidationError

from ello.core.logging import log
from ello.models.enums import DevicePlatform
from ello.schemas.devices import PairingExchangeResponse
from ello.services.auth.identity import (
    verify_pairing_exchange_signature,
    write_secret_file_atomic,
)
from ello.services.auth.principal import (
    b64url_encode_nopad,
    compute_code_hash,
    parse_pairing_uri,
)

from .artifacts import validate_safe_host_id
from .models import HostCapability, HostTransportKind

_FILE_ATTRIBUTE_REPARSE_POINT = 0x0400
_SLUG_RE = re.compile(r"[^A-Za-z0-9._-]+")
DEFAULT_NODE_CONFIG_FILENAME = "node.json"
DEFAULT_NODE_CAPABILITIES: tuple[HostCapability, ...] = ("linux_shell", "local_git", "local_fs")


class NodeConfig(BaseModel):
    """`node.json` 持久化配置模型（仅保存配对凭据与本机能力清单，不含任何业务数据库状态）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    version: int = Field(default=1, ge=1)
    endpoint: str = Field(min_length=1)
    device_id: str = Field(min_length=1)
    device_token: str = Field(min_length=1)
    host_id: str = Field(min_length=1, max_length=128)
    display_name: str = Field(min_length=1, max_length=128)
    server_id: str = Field(min_length=1)
    server_name: str | None = None
    server_public_key: str = Field(min_length=1)
    server_fingerprint: str = Field(min_length=1)
    capabilities: tuple[HostCapability, ...] = Field(default=DEFAULT_NODE_CAPABILITIES)
    transport: HostTransportKind = "direct"

    def redacted_summary(self) -> dict[str, Any]:
        """返回脱敏后的节点配置摘要（严禁输出 `device_token` 明文或秘密段）。"""
        token_prefix = self.device_token.split(".", 1)[0] if "." in self.device_token else self.device_token[:12]
        return {
            "version": self.version,
            "endpoint": self.endpoint,
            "host_id": self.host_id,
            "display_name": self.display_name,
            "device_id": self.device_id,
            "device_token_preview": f"{token_prefix}...[REDACTED]",
            "server_id": self.server_id,
            "server_name": self.server_name,
            "server_fingerprint": self.server_fingerprint,
            "capabilities": list(self.capabilities),
            "transport": self.transport,
        }


def detect_node_platform() -> DevicePlatform:
    """检测当前执行节点操作系统并返回配对协议标准平台标识。"""
    if sys.platform == "darwin":
        return "macos"
    if sys.platform == "win32":
        return "windows"
    return "linux"


def detect_node_os_arch() -> tuple[str, str]:
    """返回当前节点的 `(os, arch)` 元数据标识。"""
    return sys.platform, platform.machine() or "unknown"


def generate_default_host_id(hostname: str | None = None) -> str:
    """基于本机主机名生成跨平台安全的默认 `host_id` 标识符。"""
    raw = (hostname or socket.gethostname() or "node").strip().lower()
    slug = _SLUG_RE.sub("-", raw).strip(".-_")[:40] or "node"
    candidate = f"node-{slug}-{secrets.token_hex(4)}"
    return validate_safe_host_id(candidate)


def _assert_safe_config_file(path: Path) -> os.stat_result:
    """通过 `os.lstat` 拒绝符号链接与 Windows NTFS Junction/Reparse Point，确保配置为普通文件。"""
    st = os.lstat(path)
    file_attrs = getattr(st, "st_file_attributes", 0)
    if file_attrs & _FILE_ATTRIBUTE_REPARSE_POINT:
        raise ValueError(f"Node config path must not be a reparse point or junction: {path}")
    if stat.S_ISLNK(st.st_mode) or not stat.S_ISREG(st.st_mode):
        raise ValueError(f"Node config path is not a regular file: {path}")
    return st


def save_node_config(path: Path, config: NodeConfig) -> None:
    """以跨平台受保护权限（POSIX `0o600` / Windows 仅当前用户 DACL）原子落盘 `node.json`。"""
    serialized = (json.dumps(config.model_dump(mode="json"), ensure_ascii=False, indent=2) + "\n").encode("utf-8")
    write_secret_file_atomic(path, serialized)


def load_node_config(path: Path) -> NodeConfig:
    """安全校验并读取本地 `node.json` 配置；拒绝符号链接、NTFS Junction 或损坏 JSON。"""
    try:
        _assert_safe_config_file(path)
    except FileNotFoundError as exc:
        raise FileNotFoundError(f"Node configuration not found: {path}") from exc
    raw_bytes = path.read_bytes()
    try:
        parsed = json.loads(raw_bytes.decode("utf-8"))
        return NodeConfig.model_validate(parsed)
    except (UnicodeDecodeError, json.JSONDecodeError, ValidationError) as exc:
        raise ValueError(f"Invalid node configuration at {path}: {exc}") from exc


def _verify_exchange_payload(
    raw_payload: object,
    *,
    expected_fingerprint: str,
    challenge: str,
    pairing_code: str,
) -> PairingExchangeResponse:
    """严格反序列化换发回执并独立完成主脑公钥指纹与 Ed25519 挑战签名校验。"""
    try:
        exchange = PairingExchangeResponse.model_validate(raw_payload)
    except ValidationError as exc:
        raise ValueError(f"Pairing exchange returned invalid payload: {exc}") from exc

    if exchange.role != "execution_node":
        raise ValueError(f"Server issued unexpected role {exchange.role!r}; expected 'execution_node'.")
    if exchange.server_fingerprint != expected_fingerprint:
        raise ValueError("Server fingerprint mismatch between pairing URI and exchange response; aborting.")

    verified = verify_pairing_exchange_signature(
        server_public_key=exchange.server_public_key,
        expected_fingerprint=expected_fingerprint,
        challenge=challenge,
        server_id=exchange.server_id,
        device_id=exchange.device_id,
        code_sha256_hex=compute_code_hash(pairing_code),
        challenge_signature=exchange.challenge_signature,
    )
    if not verified:
        raise ValueError("Server Ed25519 challenge signature verification failed; refusing to save credentials.")
    return exchange


def join_node(
    pairing_uri: str,
    *,
    config_path: Path,
    device_name: str | None = None,
    host_id: str | None = None,
    capabilities: Sequence[HostCapability] | None = None,
    http_transport: httpx.BaseTransport | None = None,
    now_fn: Callable[[], datetime] | None = None,
    timeout: float = 15.0,
) -> NodeConfig:
    """执行 `ello node join`：解析 URI、校验角色与过期、发 128-bit `challenge` 换发、强制 Ed25519 验签并安全落盘。"""
    parsed = parse_pairing_uri(pairing_uri)
    if parsed.version != "1":
        raise ValueError(f"Unsupported pairing URI version: {parsed.version!r}")
    if parsed.role != "execution_node":
        raise ValueError(
            "Pairing URI role is 'ui_client' (r=u), not 'execution_node' (r=n). "
            "Please generate an execution node pairing code."
        )

    now = now_fn() if now_fn is not None else datetime.now(UTC)
    if now.tzinfo is None:
        now = now.replace(tzinfo=UTC)
    if parsed.expires_unix <= int(now.timestamp()):
        raise ValueError("Pairing URI has expired. Please generate a new pairing code.")

    effective_name = (device_name or socket.gethostname() or "ello-node").strip()[:128] or "ello-node"
    effective_host_id = (
        validate_safe_host_id(host_id) if host_id is not None else generate_default_host_id(effective_name)
    )
    effective_caps: tuple[HostCapability, ...] = (
        tuple(dict.fromkeys(capabilities)) if capabilities else DEFAULT_NODE_CAPABILITIES
    )
    challenge = b64url_encode_nopad(secrets.token_bytes(16))

    exchange_body: dict[str, Any] = {
        "code": parsed.code,
        "challenge": challenge,
        "device_name": effective_name,
        "platform": detect_node_platform(),
        "host_id": effective_host_id,
    }

    with httpx.Client(
        base_url=parsed.endpoint.rstrip("/"),
        transport=http_transport,
        timeout=timeout,
    ) as client:
        response = client.post("/v1/pairing/exchange", json=exchange_body)

    if response.status_code != 200:
        raise ValueError(f"Pairing exchange failed (HTTP {response.status_code}): {response.text[:300]}")

    try:
        raw_json: object = response.json()
    except ValueError as exc:
        raise ValueError("Pairing exchange returned invalid JSON.") from exc

    exchange = _verify_exchange_payload(
        raw_json,
        expected_fingerprint=parsed.fingerprint,
        challenge=challenge,
        pairing_code=parsed.code,
    )

    config = NodeConfig(
        version=1,
        endpoint=parsed.endpoint.rstrip("/"),
        device_id=exchange.device_id,
        device_token=exchange.device_token,
        host_id=effective_host_id,
        display_name=effective_name,
        server_id=exchange.server_id,
        server_name=exchange.server_name,
        server_public_key=exchange.server_public_key,
        server_fingerprint=exchange.server_fingerprint,
        capabilities=effective_caps,
        transport=parsed.transport_hint,
    )
    save_node_config(config_path, config)
    log.info(
        "执行节点配对并完成 Ed25519 验签落盘",
        event_name="node_joined",
        host_id=config.host_id,
        device_id=config.device_id,
        server_id=config.server_id,
        server_fingerprint=config.server_fingerprint,
        capabilities=list(config.capabilities),
    )
    return config


__all__ = [
    "DEFAULT_NODE_CAPABILITIES",
    "DEFAULT_NODE_CONFIG_FILENAME",
    "NodeConfig",
    "detect_node_os_arch",
    "detect_node_platform",
    "generate_default_host_id",
    "join_node",
    "load_node_config",
    "save_node_config",
]
