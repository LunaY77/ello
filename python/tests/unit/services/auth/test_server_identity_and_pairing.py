# pyright: strict
"""主脑持久化 Ed25519 身份密钥、跨平台安全权限与配对 URI 协议单元测试。"""

from __future__ import annotations

import base64
import hashlib
import os
import secrets
import sys
import threading
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

import pytest

from ello.services.auth import (
    ServerIdentityStore,
    compute_code_hash,
    compute_public_key_fingerprint,
    format_pairing_uri,
    is_valid_challenge,
    parse_pairing_uri,
    verify_pairing_exchange_signature,
)
from ello.services.realtime.redaction import InMemorySecretRegistry, SecretRedactor


def test_server_identity_persists_ed25519_fingerprint_and_redacts_secrets(tmp_path: Path) -> None:
    """首次启动生成持久化 `server_id`、`server_pepper` 与 Ed25519 密钥对，重启复用且密钥自动入脱敏表。"""
    registry = InMemorySecretRegistry()
    redactor = SecretRedactor(registry=registry)
    identity_path = tmp_path / "server_identity.json"

    store1 = ServerIdentityStore(identity_path, server_name="win-brain", redactor=redactor)
    first = store1.load_or_create()

    assert first.server_id.startswith("srv_")
    assert first.server_name == "win-brain"
    assert len(first.server_pepper) == 32
    assert len(first.public_key_bytes) == 32
    # 32 字节原始公钥 -> 43 字符无填充 base64url
    assert len(first.server_public_key) == 43
    assert "=" not in first.server_public_key
    # SHA-256(raw_pub)[:8] -> 11 字符无填充 base64url
    expected_fp = base64.urlsafe_b64encode(hashlib.sha256(first.public_key_bytes).digest()[:8]).rstrip(b"=").decode()
    assert first.server_fingerprint == expected_fp
    assert len(first.server_fingerprint) == 11
    assert compute_public_key_fingerprint(first.public_key_bytes) == expected_fp

    if os.name == "posix":
        assert identity_path.stat().st_mode & 0o777 == 0o600

    # 重启重新加载应得到完全一致的公钥、指纹与 pepper
    store2 = ServerIdentityStore(identity_path)
    second = store2.load_or_create()
    assert second.server_id == first.server_id
    assert second.server_pepper == first.server_pepper
    assert second.server_public_key == first.server_public_key
    assert second.server_fingerprint == first.server_fingerprint

    # 原始私钥与 pepper 不得在脱敏输出中明文出现
    raw_file_text = identity_path.read_text(encoding="utf-8")
    redacted = redactor.redact_text(raw_file_text)
    pepper_b64 = base64.urlsafe_b64encode(first.server_pepper).rstrip(b"=").decode()
    assert pepper_b64 not in redacted


def test_server_identity_rejects_symlink_or_junction(tmp_path: Path) -> None:
    """`server_identity.json` 为符号链接或 NTFS Junction 时必须 fail-closed 拒绝读写。"""
    target = tmp_path / "real_target"
    link_path = tmp_path / "server_identity.json"

    if sys.platform == "win32":
        import _winapi

        target.mkdir()
        _winapi.CreateJunction(str(target), str(link_path))
        try:
            store = ServerIdentityStore(link_path)
            with pytest.raises(ValueError, match=r"regular file|reparse point"):
                store.load_or_create()
        finally:
            os.rmdir(link_path)
    else:
        target.write_text("{}", encoding="utf-8")
        os.symlink(target, link_path)
        store = ServerIdentityStore(link_path)
        with pytest.raises(ValueError, match="regular file"):
            store.load_or_create()


def test_server_identity_rejects_dangling_symlink_or_junction(tmp_path: Path) -> None:
    """目标指向已删除路径的悬空符号链接 / Windows 悬空 NTFS Junction 必须命中安全拒绝而非裸 PermissionError。"""
    target = tmp_path / "vanished_target"
    link_path = tmp_path / "server_identity.json"

    if sys.platform == "win32":
        import _winapi

        target.mkdir()
        _winapi.CreateJunction(str(target), str(link_path))
        target.rmdir()
        try:
            store = ServerIdentityStore(link_path)
            with pytest.raises(ValueError, match=r"reparse point|junction|regular file"):
                store.load_or_create()
        finally:
            os.rmdir(link_path)
    else:
        os.symlink(target, link_path)
        store = ServerIdentityStore(link_path)
        with pytest.raises(ValueError, match="regular file"):
            store.load_or_create()


def test_server_identity_concurrent_first_startup_converges_to_single_server_id(tmp_path: Path) -> None:
    """多实例并发首次 `load_or_create()` 通过独占发布原语收敛至唯一 `server_id` 且与磁盘文件一致。"""
    identity_path = tmp_path / "server_identity.json"
    barrier = threading.Barrier(2)

    def _worker() -> tuple[str, str, bytes]:
        store = ServerIdentityStore(identity_path, server_name="concurrent-brain")
        barrier.wait()
        loaded = store.load_or_create()
        return loaded.server_id, loaded.server_public_key, loaded.server_pepper

    with ThreadPoolExecutor(max_workers=2) as pool:
        f1 = pool.submit(_worker)
        f2 = pool.submit(_worker)
        res1 = f1.result()
        res2 = f2.result()

    assert res1 == res2
    disk_identity = ServerIdentityStore(identity_path, server_name="concurrent-brain").load_or_create()
    assert (disk_identity.server_id, disk_identity.server_public_key, disk_identity.server_pepper) == res1
    leftover_tmps = list(tmp_path.glob("*.tmp"))
    assert leftover_tmps == []


def test_pairing_uri_format_direct_and_relay_roundtrip() -> None:
    """验证 `ello://pair?v=1&...` 直连不带 `&m=`，中继仅在 `relay` 时附加 `&m=r`，并可精确解析还原。"""
    code = secrets.token_urlsafe(16)
    fp = base64.urlsafe_b64encode(b"\x01\x02\x03\x04\x05\x06\x07\x08").rstrip(b"=").decode()
    direct_uri = format_pairing_uri(
        endpoint="http://100.64.12.8:8765",
        code=code,
        fingerprint=fp,
        role="ui_client",
        expires_unix=1800000300,
        transport_hint="direct",
    )
    assert direct_uri.startswith("ello://pair?v=1&e=")
    assert "&m=" not in direct_uri
    assert f"&c={code}&fp={fp}&r=u&x=1800000300" in direct_uri

    parsed_direct = parse_pairing_uri(direct_uri)
    assert parsed_direct.endpoint == "http://100.64.12.8:8765"
    assert parsed_direct.code == code
    assert parsed_direct.fingerprint == fp
    assert parsed_direct.role == "ui_client"
    assert parsed_direct.expires_unix == 1800000300
    assert parsed_direct.transport_hint == "direct"

    relay_uri = format_pairing_uri(
        endpoint="wss://relay.example.com/r/hub_1",
        code=code,
        fingerprint=fp,
        role="execution_node",
        expires_unix=1800000600,
        transport_hint="relay",
    )
    assert relay_uri.endswith("&r=n&x=1800000600&m=r")
    parsed_relay = parse_pairing_uri(relay_uri)
    assert parsed_relay.role == "execution_node"
    assert parsed_relay.transport_hint == "relay"


def test_ed25519_challenge_signature_verification_and_tamper_rejection(tmp_path: Path) -> None:
    """验证 `pairing_exchange_v1|<challenge>|<server_id>|<device_id>|<sha256(code)>` Ed25519 端到端验签与防篡改。"""
    identity = ServerIdentityStore(tmp_path / "server_identity.json").load_or_create()
    rogue = ServerIdentityStore(tmp_path / "rogue_identity.json").load_or_create()

    challenge = secrets.token_urlsafe(16)
    assert is_valid_challenge(challenge)
    assert not is_valid_challenge("short")
    assert not is_valid_challenge(challenge + "==")
    assert not is_valid_challenge("!" * 22)

    code = secrets.token_urlsafe(16)
    code_hash = compute_code_hash(code)
    device_id = "dev_01JAAAAAAAAAAAAAAAAAAAAAAA"
    sig = identity.sign_pairing_exchange(
        challenge=challenge,
        device_id=device_id,
        code_sha256_hex=code_hash,
    )

    assert verify_pairing_exchange_signature(
        server_public_key=identity.server_public_key,
        expected_fingerprint=identity.server_fingerprint,
        challenge=challenge,
        server_id=identity.server_id,
        device_id=device_id,
        code_sha256_hex=code_hash,
        challenge_signature=sig,
    )
    # 篡改任意一项或冒充主脑公钥均必须验签失败
    assert not verify_pairing_exchange_signature(
        server_public_key=identity.server_public_key,
        expected_fingerprint=rogue.server_fingerprint,
        challenge=challenge,
        server_id=identity.server_id,
        device_id=device_id,
        code_sha256_hex=code_hash,
        challenge_signature=sig,
    )
    assert not verify_pairing_exchange_signature(
        server_public_key=identity.server_public_key,
        expected_fingerprint=identity.server_fingerprint,
        challenge=secrets.token_urlsafe(16),
        server_id=identity.server_id,
        device_id=device_id,
        code_sha256_hex=code_hash,
        challenge_signature=sig,
    )
    assert not verify_pairing_exchange_signature(
        server_public_key=rogue.server_public_key,
        expected_fingerprint=identity.server_fingerprint,
        challenge=challenge,
        server_id=identity.server_id,
        device_id=device_id,
        code_sha256_hex=code_hash,
        challenge_signature=sig,
    )
