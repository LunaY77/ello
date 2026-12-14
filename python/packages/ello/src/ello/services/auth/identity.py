# pyright: strict
"""主脑持久化 Ed25519 身份密钥、`server_id`、`server_pepper` 与跨平台安全落盘。"""

from __future__ import annotations

import contextlib
import errno
import hashlib
import json
import os
import secrets
import socket
import stat
import sys
import tempfile
import threading
import time
from dataclasses import dataclass
from datetime import UTC, datetime
from pathlib import Path
from typing import Any

from cryptography.exceptions import InvalidSignature
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey, Ed25519PublicKey
from cryptography.hazmat.primitives.serialization import Encoding, NoEncryption, PrivateFormat, PublicFormat

from ello.core.database import utc
from ello.core.logging import log
from ello.models.enums import generate_id
from ello.services.realtime.redaction import InMemorySecretRegistry, SecretRedactor

from .principal import (
    b64url_decode_nopad,
    b64url_encode_nopad,
    build_pairing_exchange_message,
)

ID_PREFIX_SERVER = "srv_"
_FILE_ATTRIBUTE_REPARSE_POINT = 0x0400


def compute_public_key_fingerprint(raw_public_key: bytes) -> str:
    """计算 32 字节 Ed25519 原始公钥的 SHA-256 前 64-bit（8 字节）无填充 `base64url` 指纹（11 字符）。"""
    if len(raw_public_key) != 32:
        raise ValueError("Ed25519 raw public key must be exactly 32 bytes")
    digest_prefix = hashlib.sha256(raw_public_key).digest()[:8]
    return b64url_encode_nopad(digest_prefix)


def _replace_file_atomic(src: str, dst: Path) -> None:
    """跨平台原子替换目标文件；Windows 下对杀软或并发读取短暂占用做有限重试。"""
    if sys.platform != "win32":
        os.replace(src, dst)
        return
    for attempt in range(5):
        try:
            os.replace(src, dst)
        except PermissionError:
            if attempt == 4:
                raise
            time.sleep(0.05 * (attempt + 1))
        else:
            return


def _win32_current_user_sid() -> str | None:
    """通过 Win32 Advapi32 读取当前进程令牌用户 SID 字符串（零子进程、与系统语言无关）。"""
    if sys.platform != "win32":
        return None
    import ctypes
    from ctypes import wintypes

    advapi32 = ctypes.WinDLL("advapi32", use_last_error=True)
    kernel32 = ctypes.WinDLL("kernel32", use_last_error=True)

    token_query = 0x0008
    token_user_class = 1

    class _SidAndAttributes(ctypes.Structure):
        _fields_ = [("Sid", wintypes.LPVOID), ("Attributes", wintypes.DWORD)]

    class _TokenUser(ctypes.Structure):
        _fields_ = [("User", _SidAndAttributes)]

    advapi32.OpenProcessToken.argtypes = [wintypes.HANDLE, wintypes.DWORD, ctypes.POINTER(wintypes.HANDLE)]
    advapi32.OpenProcessToken.restype = wintypes.BOOL
    advapi32.GetTokenInformation.argtypes = [
        wintypes.HANDLE,
        wintypes.DWORD,
        wintypes.LPVOID,
        wintypes.DWORD,
        ctypes.POINTER(wintypes.DWORD),
    ]
    advapi32.GetTokenInformation.restype = wintypes.BOOL
    advapi32.ConvertSidToStringSidW.argtypes = [wintypes.LPVOID, ctypes.POINTER(wintypes.LPWSTR)]
    advapi32.ConvertSidToStringSidW.restype = wintypes.BOOL
    kernel32.GetCurrentProcess.restype = wintypes.HANDLE
    kernel32.CloseHandle.argtypes = [wintypes.HANDLE]
    kernel32.CloseHandle.restype = wintypes.BOOL
    kernel32.LocalFree.argtypes = [wintypes.HLOCAL]
    kernel32.LocalFree.restype = wintypes.HLOCAL

    token_handle = wintypes.HANDLE()
    if not advapi32.OpenProcessToken(kernel32.GetCurrentProcess(), token_query, ctypes.byref(token_handle)):
        return None
    try:
        buf_size = wintypes.DWORD(0)
        advapi32.GetTokenInformation(token_handle, token_user_class, None, 0, ctypes.byref(buf_size))
        if buf_size.value == 0:
            return None
        buffer = ctypes.create_string_buffer(buf_size.value)
        if not advapi32.GetTokenInformation(
            token_handle, token_user_class, buffer, buf_size.value, ctypes.byref(buf_size)
        ):
            return None
        token_user = ctypes.cast(buffer, ctypes.POINTER(_TokenUser)).contents
        sid_ptr = wintypes.LPWSTR()
        if not advapi32.ConvertSidToStringSidW(token_user.User.Sid, ctypes.byref(sid_ptr)):
            return None
        try:
            return sid_ptr.value
        finally:
            kernel32.LocalFree(sid_ptr)
    finally:
        kernel32.CloseHandle(token_handle)


def _restrict_win32_owner_only_dacl(path: Path) -> bool:
    """在 Windows NTFS 上将文件 DACL 收窄为受保护的仅当前用户完全控制（`D:P(A;;FA;;;<SID>)`）。"""
    if sys.platform != "win32":
        return False
    sid_str = _win32_current_user_sid()
    if not sid_str:
        return False

    import ctypes
    from ctypes import wintypes

    advapi32 = ctypes.WinDLL("advapi32", use_last_error=True)
    kernel32 = ctypes.WinDLL("kernel32", use_last_error=True)

    sddl_revision_1 = 1
    se_file_object = 1
    dacl_security_information = 0x00000004
    protected_dacl_security_information = 0x80000000

    advapi32.ConvertStringSecurityDescriptorToSecurityDescriptorW.argtypes = [
        wintypes.LPCWSTR,
        wintypes.DWORD,
        ctypes.POINTER(wintypes.LPVOID),
        ctypes.POINTER(wintypes.ULONG),
    ]
    advapi32.ConvertStringSecurityDescriptorToSecurityDescriptorW.restype = wintypes.BOOL
    advapi32.GetSecurityDescriptorDacl.argtypes = [
        wintypes.LPVOID,
        ctypes.POINTER(wintypes.BOOL),
        ctypes.POINTER(wintypes.LPVOID),
        ctypes.POINTER(wintypes.BOOL),
    ]
    advapi32.GetSecurityDescriptorDacl.restype = wintypes.BOOL
    advapi32.SetNamedSecurityInfoW.argtypes = [
        wintypes.LPWSTR,
        wintypes.DWORD,
        wintypes.DWORD,
        wintypes.LPVOID,
        wintypes.LPVOID,
        wintypes.LPVOID,
        wintypes.LPVOID,
    ]
    advapi32.SetNamedSecurityInfoW.restype = wintypes.DWORD
    kernel32.LocalFree.argtypes = [wintypes.HLOCAL]
    kernel32.LocalFree.restype = wintypes.HLOCAL

    sddl = f"D:P(A;;FA;;;{sid_str})"
    sd_ptr = wintypes.LPVOID()
    if not advapi32.ConvertStringSecurityDescriptorToSecurityDescriptorW(
        sddl,
        sddl_revision_1,
        ctypes.byref(sd_ptr),
        None,
    ):
        return False
    try:
        dacl_present = wintypes.BOOL()
        dacl_ptr = wintypes.LPVOID()
        dacl_defaulted = wintypes.BOOL()
        if not advapi32.GetSecurityDescriptorDacl(
            sd_ptr, ctypes.byref(dacl_present), ctypes.byref(dacl_ptr), ctypes.byref(dacl_defaulted)
        ):
            return False
        if not dacl_present.value:
            return False
        status_code = advapi32.SetNamedSecurityInfoW(
            str(path),
            se_file_object,
            dacl_security_information | protected_dacl_security_information,
            None,
            None,
            dacl_ptr,
            None,
        )
        return int(status_code) == 0
    finally:
        kernel32.LocalFree(sd_ptr)


def restrict_secret_file_permissions(path: Path) -> None:
    """跨平台收紧敏感文件权限：POSIX 设为 `0o600`，Windows 设置受保护的仅当前用户 NTFS DACL。"""
    if sys.platform == "win32":
        if not _restrict_win32_owner_only_dacl(path):
            log.warning(
                "Windows NTFS 仅当前用户 DACL 收紧未生效（非 NTFS 文件系统或权限受限）",
                event_name="server_identity_win32_dacl_skipped",
                path=str(path),
            )
        return
    os.chmod(path, 0o600)


def _lstat_if_present(path: Path) -> os.stat_result | None:
    """使用 `os.lstat` 检测路径实体是否存在而不跟随链接，确保悬空符号链接与 Windows 悬空 NTFS Junction 均可被命中。"""
    try:
        return os.lstat(path)
    except FileNotFoundError:
        return None


def _assert_safe_regular_file(path: Path, *, st: os.stat_result | None = None) -> os.stat_result:
    """通过 `os.lstat` 校验目标为普通文件且非符号链接 / NTFS Reparse Point，防止链接劫持读写。"""
    stat_result = os.lstat(path) if st is None else st
    file_attrs = getattr(stat_result, "st_file_attributes", 0)
    if file_attrs & _FILE_ATTRIBUTE_REPARSE_POINT:
        raise ValueError(f"Secret identity path must not be a reparse point or junction: {path}")
    if stat.S_ISLNK(stat_result.st_mode) or not stat.S_ISREG(stat_result.st_mode):
        raise ValueError(f"Secret identity path is not a regular file: {path}")
    return stat_result


def _write_temp_secret_file(path: Path, content: bytes) -> str:
    """在目标同目录写入并 `fsync` 临时敏感文件，并在发布前收紧文件权限。"""
    tmp_name: str | None = None
    try:
        with tempfile.NamedTemporaryFile(
            dir=path.parent,
            prefix=f".{path.name}.",
            suffix=".tmp",
            delete=False,
        ) as tmp:
            tmp_name = tmp.name
            tmp.write(content)
            tmp.flush()
            os.fsync(tmp.fileno())
        restrict_secret_file_permissions(Path(tmp_name))
    except BaseException:
        if tmp_name is not None:
            with contextlib.suppress(OSError):
                os.unlink(tmp_name)
        raise
    else:
        return tmp_name


def _publish_file_exclusive(tmp_name: str, dst: Path, content: bytes) -> bool:
    """优先使用原子硬链接 `os.link` 独占发布临时文件；若底层文件系统不支持硬链接则回退 `O_CREAT | O_EXCL`。"""
    try:
        os.link(tmp_name, dst)
    except FileExistsError:
        return False
    except OSError as exc:
        winerror = getattr(exc, "winerror", None)
        if exc.errno not in (errno.EPERM, errno.ENOTSUP, errno.EOPNOTSUPP, errno.EXDEV) and winerror not in (1, 50):
            raise
        flags = os.O_WRONLY | os.O_CREAT | os.O_EXCL | getattr(os, "O_BINARY", 0)
        try:
            fd = os.open(dst, flags, 0o600)
        except FileExistsError:
            return False
        try:
            with os.fdopen(fd, "wb") as handle:
                handle.write(content)
                handle.flush()
                os.fsync(handle.fileno())
        except BaseException:
            with contextlib.suppress(OSError):
                os.unlink(dst)
            raise
        restrict_secret_file_permissions(dst)
        return True
    else:
        return True


def write_secret_file_atomic(path: Path, content: bytes) -> None:
    """以同目录临时文件 + `fsync` + 跨平台安全权限 + 原子替换写入敏感密钥文件。"""
    path.parent.mkdir(parents=True, exist_ok=True)
    if os.name == "posix":
        with contextlib.suppress(OSError):
            os.chmod(path.parent, 0o700)
    existing_st = _lstat_if_present(path)
    if existing_st is not None:
        _assert_safe_regular_file(path, st=existing_st)

    tmp_name: str | None = _write_temp_secret_file(path, content)
    try:
        _replace_file_atomic(tmp_name, path)
        tmp_name = None
        # Windows 替换到目标路径后再确认目标文件 DACL（兼容个别卷在 rename 时继承父目录 ACL 的行为）
        if sys.platform == "win32":
            restrict_secret_file_permissions(path)
    finally:
        if tmp_name is not None:
            with contextlib.suppress(OSError):
                os.unlink(tmp_name)


def write_secret_file_exclusive(path: Path, content: bytes) -> bool:
    """独占发布首次生成的敏感密钥文件：仅在目标不存在时原子落盘，并发竞争失败返回 `False` 而不覆盖已有文件。"""
    path.parent.mkdir(parents=True, exist_ok=True)
    if os.name == "posix":
        with contextlib.suppress(OSError):
            os.chmod(path.parent, 0o700)
    existing_st = _lstat_if_present(path)
    if existing_st is not None:
        _assert_safe_regular_file(path, st=existing_st)
        return False

    tmp_name = _write_temp_secret_file(path, content)
    try:
        published = _publish_file_exclusive(tmp_name, path, content)
        if published and sys.platform == "win32":
            restrict_secret_file_permissions(path)
        return published
    finally:
        with contextlib.suppress(OSError):
            os.unlink(tmp_name)


@dataclass(frozen=True, slots=True)
class ServerIdentity:
    """主脑持久化身份凭据与 Ed25519 挑战签名器。"""

    server_id: str
    server_name: str
    server_pepper: bytes
    private_key: Ed25519PrivateKey
    public_key_bytes: bytes
    server_public_key: str
    server_fingerprint: str
    created_at: str

    def sign_pairing_exchange(
        self,
        *,
        challenge: str,
        device_id: str,
        code_sha256_hex: str,
    ) -> str:
        """使用主脑 Ed25519 私钥对配对交换挑战原文签名，返回无填充 `base64url` 签名串。"""
        message = build_pairing_exchange_message(
            challenge=challenge,
            server_id=self.server_id,
            device_id=device_id,
            code_sha256_hex=code_sha256_hex,
        )
        signature = self.private_key.sign(message)
        return b64url_encode_nopad(signature)


def verify_pairing_exchange_signature(
    *,
    server_public_key: str,
    expected_fingerprint: str,
    challenge: str,
    server_id: str,
    device_id: str,
    code_sha256_hex: str,
    challenge_signature: str,
) -> bool:
    """客户端侧核验主脑公钥指纹前缀等于 `fp` 且 Ed25519 `challenge_signature` 验签通过。"""
    raw_pub = b64url_decode_nopad(server_public_key)
    raw_sig = b64url_decode_nopad(challenge_signature)
    if raw_pub is None or len(raw_pub) != 32 or raw_sig is None or len(raw_sig) != 64:
        return False
    actual_fp = compute_public_key_fingerprint(raw_pub)
    if actual_fp != expected_fingerprint:
        return False
    try:
        pub_key = Ed25519PublicKey.from_public_bytes(raw_pub)
        message = build_pairing_exchange_message(
            challenge=challenge,
            server_id=server_id,
            device_id=device_id,
            code_sha256_hex=code_sha256_hex,
        )
        pub_key.verify(raw_sig, message)
    except (ValueError, InvalidSignature):
        return False
    return True


def _default_server_name() -> str:
    raw = socket.gethostname().strip()
    return raw or "ello-server"


class ServerIdentityStore:
    """主脑身份密钥持久化加载器（懒加载 + 内存缓存 + 跨平台安全原子落盘）。"""

    def __init__(
        self,
        path: Path,
        *,
        server_name: str | None = None,
        redactor: SecretRedactor | None = None,
    ) -> None:
        self._path = path
        self._server_name_override = server_name.strip() if server_name and server_name.strip() else None
        self._redactor = redactor
        self._lock = threading.Lock()
        self._cached: ServerIdentity | None = None

    @property
    def path(self) -> Path:
        """身份凭据持久化文件路径。"""
        return self._path

    def _register_secrets(self, *, pepper_b64: str, priv_b64: str) -> None:
        if self._redactor is None:
            return
        registry = self._redactor.registry
        if isinstance(registry, InMemorySecretRegistry):
            registry.register(pepper_b64)
            registry.register(priv_b64)

    def _parse_identity(self, raw_bytes: bytes) -> tuple[ServerIdentity, str, str]:
        data: dict[str, Any] = json.loads(raw_bytes.decode("utf-8"))
        server_id = str(data["server_id"]).strip()
        server_name = self._server_name_override or str(data.get("server_name") or "").strip() or _default_server_name()
        pepper_b64 = str(data["server_pepper_b64"]).strip()
        priv_b64 = str(data["ed25519_private_key_b64"]).strip()
        created_at = str(data.get("created_at") or utc(datetime.now(UTC)))

        pepper_bytes = b64url_decode_nopad(pepper_b64)
        priv_bytes = b64url_decode_nopad(priv_b64)
        if not server_id or pepper_bytes is None or len(pepper_bytes) != 32:
            raise ValueError("Corrupted server_identity.json: invalid server_id or server_pepper")
        if priv_bytes is None or len(priv_bytes) != 32:
            raise ValueError("Corrupted server_identity.json: invalid Ed25519 private key")

        private_key = Ed25519PrivateKey.from_private_bytes(priv_bytes)
        public_key_bytes = private_key.public_key().public_bytes(Encoding.Raw, PublicFormat.Raw)
        server_public_key = b64url_encode_nopad(public_key_bytes)
        server_fingerprint = compute_public_key_fingerprint(public_key_bytes)
        identity = ServerIdentity(
            server_id=server_id,
            server_name=server_name,
            server_pepper=pepper_bytes,
            private_key=private_key,
            public_key_bytes=public_key_bytes,
            server_public_key=server_public_key,
            server_fingerprint=server_fingerprint,
            created_at=created_at,
        )
        return identity, pepper_b64, priv_b64

    def _read_existing_identity(self, *, st: os.stat_result | None = None) -> tuple[ServerIdentity, str, str]:
        stat_result = _assert_safe_regular_file(self._path, st=st)
        if os.name == "posix" and (stat_result.st_mode & 0o077):
            os.chmod(self._path, 0o600)
        return self._parse_identity(self._path.read_bytes())

    def _generate_and_persist(self) -> tuple[ServerIdentity, str, str]:
        server_id = generate_id(ID_PREFIX_SERVER)
        server_name = self._server_name_override or _default_server_name()
        pepper_bytes = secrets.token_bytes(32)
        pepper_b64 = b64url_encode_nopad(pepper_bytes)
        private_key = Ed25519PrivateKey.generate()
        priv_bytes = private_key.private_bytes(Encoding.Raw, PrivateFormat.Raw, NoEncryption())
        priv_b64 = b64url_encode_nopad(priv_bytes)
        public_key_bytes = private_key.public_key().public_bytes(Encoding.Raw, PublicFormat.Raw)
        server_public_key = b64url_encode_nopad(public_key_bytes)
        server_fingerprint = compute_public_key_fingerprint(public_key_bytes)
        created_at = utc(datetime.now(UTC))

        payload = {
            "version": 1,
            "server_id": server_id,
            "server_name": server_name,
            "server_pepper_b64": pepper_b64,
            "ed25519_private_key_b64": priv_b64,
            "ed25519_public_key_b64": server_public_key,
            "created_at": created_at,
        }
        serialized = (json.dumps(payload, ensure_ascii=False, indent=2) + "\n").encode("utf-8")
        if not write_secret_file_exclusive(self._path, serialized):
            # 并发首次启动竞争失利：丢弃本地候选并回读磁盘上胜出的持久化身份文件
            return self._read_existing_identity()
        log.info(
            "主脑持久化 Ed25519 身份密钥已生成",
            event_name="server_identity_created",
            server_id=server_id,
            server_fingerprint=server_fingerprint,
        )
        identity = ServerIdentity(
            server_id=server_id,
            server_name=server_name,
            server_pepper=pepper_bytes,
            private_key=private_key,
            public_key_bytes=public_key_bytes,
            server_public_key=server_public_key,
            server_fingerprint=server_fingerprint,
            created_at=created_at,
        )
        return identity, pepper_b64, priv_b64

    def load_or_create(self) -> ServerIdentity:
        """幂等加载主脑持久化身份；首次运行时独占原子生成并落盘，并发竞争自动收敛至磁盘唯一身份。"""
        with self._lock:
            if self._cached is not None:
                return self._cached
            existing_st = _lstat_if_present(self._path)
            if existing_st is not None:
                identity, pepper_b64, priv_b64 = self._read_existing_identity(st=existing_st)
            else:
                identity, pepper_b64, priv_b64 = self._generate_and_persist()
            self._register_secrets(pepper_b64=pepper_b64, priv_b64=priv_b64)
            self._cached = identity
            return identity


__all__ = [
    "ID_PREFIX_SERVER",
    "ServerIdentity",
    "ServerIdentityStore",
    "compute_public_key_fingerprint",
    "restrict_secret_file_permissions",
    "verify_pairing_exchange_signature",
    "write_secret_file_atomic",
    "write_secret_file_exclusive",
]
