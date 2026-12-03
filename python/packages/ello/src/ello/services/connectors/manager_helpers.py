# pyright: strict
"""连接器配置合并、密钥句柄流转与只读视图构建辅助模块。"""

from __future__ import annotations

from typing import cast

from pydantic import JsonValue

from ello.models import ConnectorConnectionState, ConnectorRow, ConnectorTransportMode, ConnectorWhitelistRow

from .models import (
    ENCRYPT_KEY_REF_FIELD,
    extract_encrypt_key_ref,
    parse_config_json,
    public_config,
)
from .protocol import ConnectorView, PeerKind, WhitelistMemberView
from .repository import ConnectorBotAclRepository, ConnectorWhitelistRepository
from .secrets import SecretStore, assert_config_has_no_plaintext_secrets, validate_secret_ref


def merge_updated_config(
    old_config: dict[str, JsonValue],
    incoming: dict[str, JsonValue] | None,
) -> dict[str, JsonValue]:
    """合并更新后的连接器非敏感配置，保留既有加密密钥引用句柄。"""
    if incoming is None:
        return dict(old_config)
    assert_config_has_no_plaintext_secrets(incoming)
    merged = dict(incoming)
    existing_enc_ref = extract_encrypt_key_ref(old_config)
    if existing_enc_ref is not None:
        merged[ENCRYPT_KEY_REF_FIELD] = existing_enc_ref
    return merged


async def store_initial_secret(
    secrets: SecretStore,
    connector_id: str,
    slot: str,
    plaintext: str | None,
    explicit_ref: str | None,
) -> str | None:
    """持久化新建连接器的初始密钥或校验显式引用句柄。"""
    if plaintext is not None:
        return await secrets.put(f"{connector_id}:{slot}", plaintext)
    if explicit_ref is not None:
        return validate_secret_ref(explicit_ref)
    return None


async def resolve_updated_secret(
    secrets: SecretStore,
    *,
    connector_id: str,
    slot: str,
    current_ref: str | None,
    plaintext: str | None,
    explicit_ref: str | None,
    clear: bool,
) -> tuple[str | None, str | None]:
    """解析连接器更新时的密钥句柄变更，并返回需要清理的旧 keyring 句柄。"""
    if clear:
        old_to_delete = current_ref if secrets.source_of(current_ref) == "keyring" else None
        return None, old_to_delete
    if plaintext is not None:
        new_ref = await secrets.put(f"{connector_id}:{slot}", plaintext)
        old_to_delete = current_ref if current_ref != new_ref and secrets.source_of(current_ref) == "keyring" else None
        return new_ref, old_to_delete
    if explicit_ref is not None:
        validated = validate_secret_ref(explicit_ref)
        old_to_delete = (
            current_ref if current_ref != validated and secrets.source_of(current_ref) == "keyring" else None
        )
        return validated, old_to_delete
    return current_ref, None


def requires_connector_reload(before: ConnectorRow, after: ConnectorRow) -> bool:
    """判断连接器配置变更是否需要热重启底层适配器。"""
    return (
        before.app_id != after.app_id
        or before.secret_ref != after.secret_ref
        or before.endpoint != after.endpoint
        or before.transport_mode != after.transport_mode
        or before.config_json != after.config_json
    )


async def build_connector_view(
    row: ConnectorRow,
    *,
    secrets: SecretStore,
    whitelist_repo: ConnectorWhitelistRepository,
    acl_repo: ConnectorBotAclRepository,
) -> ConnectorView:
    """将数据库行与白名单/ACL 信息聚合为脱敏后的 `ConnectorView`。"""
    raw_config = parse_config_json(row.config_json)
    encrypt_ref = extract_encrypt_key_ref(raw_config)
    whitelist = await whitelist_repo.list_for_connector(row.id)
    acl = await acl_repo.list_for_connector(row.id)
    return ConnectorView(
        id=row.id,
        kind=row.kind,
        name=row.name,
        mark=row.mark,
        enabled=bool(row.enabled),
        transport_mode=cast(ConnectorTransportMode | None, row.transport_mode),
        endpoint=row.endpoint,
        app_id=row.app_id,
        has_secret=secrets.has_secret(row.secret_ref),
        secret_source=secrets.source_of(row.secret_ref),
        has_encrypt_key=secrets.has_secret(encrypt_ref),
        encrypt_key_source=secrets.source_of(encrypt_ref),
        config=public_config(raw_config),
        default_bot_id=row.default_bot_id,
        connection_state=cast(ConnectorConnectionState, row.connection_state),
        last_error=row.last_error,
        last_connected_at=row.last_connected_at,
        whitelist_count=len(whitelist),
        allowed_bot_ids=tuple(sorted(entry.bot_id for entry in acl)),
        revision=row.revision,
        created_at=row.created_at,
        updated_at=row.updated_at,
    )


def whitelist_row_to_view(row: ConnectorWhitelistRow) -> WhitelistMemberView:
    """将白名单数据库行映射为只读视图。"""
    peer_kind: PeerKind = "group" if row.peer_kind == "group" else "dm"
    return WhitelistMemberView(
        connector_id=row.connector_id,
        peer_id=row.peer_id,
        peer_kind=peer_kind,
        display_name=row.display_name,
        note=row.note,
        created_at=row.created_at,
    )


__all__ = [
    "build_connector_view",
    "merge_updated_config",
    "requires_connector_reload",
    "resolve_updated_secret",
    "store_initial_secret",
    "whitelist_row_to_view",
]
