# pyright: strict
"""连接器 Secret-Ref 凭据边界：SQLite 仅保存引用句柄，明文密钥严格驻留密钥库或环境变量。"""

from __future__ import annotations

import asyncio
import importlib
import os
import re
import threading
from collections.abc import Mapping
from typing import Any, Literal, Protocol, cast

from pydantic import JsonValue

from ello.core.logging import log
from ello.services.realtime.redaction import InMemorySecretRegistry

from .errors import ConnectorSecretError

type SecretSource = Literal["keyring", "env", "none"]

_ENV_PREFIX = "env:"
_KEYRING_PREFIX = "keyring:"
_ENV_NAME_RE = re.compile(r"^[A-Za-z_][A-Za-z0-9_]{0,127}$")
_KEYRING_KEY_RE = re.compile(r"^[A-Za-z0-9._:/-]{1,128}$")

# 禁止在非敏感 config_json 中落盘明文的键名集合（归一化小写下划线比较）
_FORBIDDEN_PLAINTEXT_CONFIG_KEYS: frozenset[str] = frozenset(
    {
        "app_secret",
        "client_secret",
        "encrypt_key",
        "signing_secret",
        "verification_token",
        "access_token",
        "bot_token",
        "secret",
        "password",
        "private_key",
    }
)


def classify_secret_source(secret_ref: str | None) -> SecretSource:
    """识别 `secret_ref` 句柄的来源类型，未知或空值一律返回 `none`。"""
    if not secret_ref:
        return "none"
    if secret_ref.startswith(_KEYRING_PREFIX) and _KEYRING_KEY_RE.fullmatch(secret_ref[len(_KEYRING_PREFIX) :]):
        return "keyring"
    if secret_ref.startswith(_ENV_PREFIX) and _ENV_NAME_RE.fullmatch(secret_ref[len(_ENV_PREFIX) :]):
        return "env"
    return "none"


def validate_secret_ref(secret_ref: str) -> str:
    """校验引用句柄符合 `env:<VAR>` 或 `keyring:<key>` 规范，拒绝将明文写入句柄字段。"""
    source = classify_secret_source(secret_ref)
    if source == "none":
        raise ConnectorSecretError(
            "Invalid secret_ref format: must be 'env:<ENV_VAR>' or 'keyring:<key>'.",
            details={"reason": "invalid_secret_ref_format"},
        )
    return secret_ref


def has_secret_ref(secret_ref: str | None) -> bool:
    """判断连接器是否已配置有效的密钥引用句柄。"""
    return classify_secret_source(secret_ref) != "none"


def assert_config_has_no_plaintext_secrets(config: Mapping[str, JsonValue]) -> None:
    """校验连接器扩展配置字典不包含明文密钥键，阻断敏感凭据落盘 SQLite `config_json`。"""
    for key, value in config.items():
        normalized = key.strip().lower().replace("-", "_")
        if normalized in _FORBIDDEN_PLAINTEXT_CONFIG_KEYS:
            raise ConnectorSecretError(
                f"Plaintext secret key '{key}' is forbidden in connector config; use write-only secret fields.",
                details={"forbidden_key": key},
            )
        if isinstance(value, Mapping):
            assert_config_has_no_plaintext_secrets(cast(Mapping[str, JsonValue], value))


class VaultBackend(Protocol):
    """底层密钥存储后端协议（支持 OS Keyring 或测试/进程注入内存库）。"""

    async def get(self, key: str) -> str | None:
        """读取指定键对应的明文密钥；不存在时返回 `None`。"""
        ...

    async def set(self, key: str, value: str) -> None:
        """原子写入或覆盖指定键对应的明文密钥。"""
        ...

    async def delete(self, key: str) -> bool:
        """删除指定键对应的明文密钥；存在且成功删除返回 `True`。"""
        ...


class InMemoryVaultBackend:
    """线程安全的内存密钥存储后端，适用于离线测试与无 OS Keyring 环境的显式注入。"""

    def __init__(self, initial: Mapping[str, str] | None = None) -> None:
        self._lock = threading.Lock()
        self._items: dict[str, str] = dict(initial) if initial is not None else {}

    async def get(self, key: str) -> str | None:
        """按逻辑键读取已存储的密钥值。"""
        with self._lock:
            return self._items.get(key)

    async def set(self, key: str, value: str) -> None:
        """按逻辑键保存密钥值。"""
        with self._lock:
            self._items[key] = value

    async def delete(self, key: str) -> bool:
        """删除逻辑键对应的密钥值。"""
        with self._lock:
            return self._items.pop(key, None) is not None

    def keys(self) -> tuple[str, ...]:
        """返回当前已存储的逻辑键快照（不含明文值）。"""
        with self._lock:
            return tuple(self._items.keys())


class OsKeyringVaultBackend:
    """基于系统 Keyring 的连接器专属隔离存储（独立服务名，绝不读取外部 CLI 凭据）。"""

    def __init__(self, service_name: str = "ello.connectors") -> None:
        if not service_name.strip():
            raise ValueError("service_name must not be empty")
        self._service_name = service_name

    def _import_keyring(self) -> Any:
        try:
            return importlib.import_module("keyring")
        except ImportError as exc:
            raise ConnectorSecretError(
                "OS keyring backend is unavailable; configure 'env:<VAR>' or inject a VaultBackend.",
                details={"reason": "keyring_not_installed"},
            ) from exc

    async def get(self, key: str) -> str | None:
        """在工作线程中从 OS Keyring 读取连接器密钥。"""
        mod = self._import_keyring()
        raw = await asyncio.to_thread(mod.get_password, self._service_name, key)
        return raw if isinstance(raw, str) and raw else None

    async def set(self, key: str, value: str) -> None:
        """在工作线程中将连接器密钥写入 OS Keyring。"""
        mod = self._import_keyring()
        await asyncio.to_thread(mod.set_password, self._service_name, key, value)

    async def delete(self, key: str) -> bool:
        """在工作线程中从 OS Keyring 删除连接器密钥。"""
        mod = self._import_keyring()
        errors_mod = importlib.import_module("keyring.errors")
        raw_err: object = getattr(errors_mod, "KeyringError", RuntimeError)
        keyring_err: type[BaseException] = (
            raw_err if isinstance(raw_err, type) and issubclass(raw_err, BaseException) else RuntimeError
        )
        try:
            await asyncio.to_thread(mod.delete_password, self._service_name, key)
        except (keyring_err, OSError, RuntimeError):
            log.debug(
                "OS Keyring 删除密钥忽略不存在或后端错误",
                event_name="connector_keyring_delete_ignored",
                key=key,
            )
            return False
        return True


class SecretStore(Protocol):
    """连接器统一 Secret-Ref 存储与解析端口。"""

    async def put(self, key: str, plaintext: str) -> str:
        """持久化明文密钥并返回 `keyring:<key>` 引用句柄。"""
        ...

    async def resolve(self, secret_ref: str | None) -> str | None:
        """解析 `env:<VAR>` 或 `keyring:<key>` 句柄为运行时明文密钥。"""
        ...

    async def delete(self, secret_ref: str | None) -> bool:
        """删除 `keyring:<key>` 句柄对应的密钥；环境变量引用不执行删除。"""
        ...

    def source_of(self, secret_ref: str | None) -> SecretSource:
        """返回句柄对应的来源枚举（`keyring` / `env` / `none`）。"""
        ...

    def has_secret(self, secret_ref: str | None) -> bool:
        """判断句柄是否指向已配置的凭据源。"""
        ...


class PluggableSecretStore:
    """可插拔 Secret-Ref 管理器：支持 `env:` 与注入式 `VaultBackend`，并自动登记脱敏注册表。"""

    def __init__(
        self,
        *,
        vault: VaultBackend | None = None,
        environ: Mapping[str, str] | None = None,
        redaction_registry: InMemorySecretRegistry | None = None,
    ) -> None:
        self._vault: VaultBackend = vault if vault is not None else InMemoryVaultBackend()
        self._environ = environ
        self._redaction_registry = redaction_registry

    def _register_for_redaction(self, value: str) -> None:
        if self._redaction_registry is not None and value:
            self._redaction_registry.register(value)

    async def put(self, key: str, plaintext: str) -> str:
        """校验逻辑键与明文非空，写入底层密钥库并返回 `keyring:<key>`。"""
        if not _KEYRING_KEY_RE.fullmatch(key):
            raise ConnectorSecretError(
                f"Invalid keyring key '{key}'.",
                details={"reason": "invalid_keyring_key"},
            )
        if not plaintext:
            raise ConnectorSecretError(
                "Secret plaintext must not be empty.",
                details={"reason": "empty_secret"},
            )
        await self._vault.set(key, plaintext)
        self._register_for_redaction(plaintext)
        ref = f"{_KEYRING_PREFIX}{key}"
        log.info("已写入连接器密钥引用", event_name="connector_secret_stored", secret_ref=ref)
        return ref

    async def resolve(self, secret_ref: str | None) -> str | None:
        """按句柄协议实时解引用明文密钥并自动注册到脱敏器，日志绝不输出明文。"""
        if not secret_ref:
            return None
        source = classify_secret_source(secret_ref)
        if source == "env":
            var_name = secret_ref[len(_ENV_PREFIX) :]
            env_map: Mapping[str, str] = self._environ if self._environ is not None else os.environ
            value = env_map.get(var_name)
            if value:
                self._register_for_redaction(value)
                return value
            return None
        if source == "keyring":
            key = secret_ref[len(_KEYRING_PREFIX) :]
            value = await self._vault.get(key)
            if value:
                self._register_for_redaction(value)
                return value
            return None
        raise ConnectorSecretError(
            "Invalid secret_ref format: must be 'env:<ENV_VAR>' or 'keyring:<key>'.",
            details={"reason": "invalid_secret_ref_format"},
        )

    async def delete(self, secret_ref: str | None) -> bool:
        """清理 `keyring:<key>` 对应的持久化密钥；`env:` 引用仅返回 `False`。"""
        if not secret_ref or classify_secret_source(secret_ref) != "keyring":
            return False
        key = secret_ref[len(_KEYRING_PREFIX) :]
        removed = await self._vault.delete(key)
        log.info(
            "已清理连接器密钥引用",
            event_name="connector_secret_deleted",
            secret_ref=secret_ref,
            removed=removed,
        )
        return removed

    def source_of(self, secret_ref: str | None) -> SecretSource:
        """返回句柄对应的凭据来源。"""
        return classify_secret_source(secret_ref)

    def has_secret(self, secret_ref: str | None) -> bool:
        """判断句柄是否有效配置。"""
        return has_secret_ref(secret_ref)


__all__ = [
    "InMemoryVaultBackend",
    "OsKeyringVaultBackend",
    "PluggableSecretStore",
    "SecretSource",
    "SecretStore",
    "VaultBackend",
    "assert_config_has_no_plaintext_secrets",
    "classify_secret_source",
    "has_secret_ref",
    "validate_secret_ref",
]
