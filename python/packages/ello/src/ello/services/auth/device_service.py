# pyright: strict
"""配对协议服务与设备级可吊销 Token 鉴权管理（缓存、脱敏、原子消费与即时吊销）。"""

from __future__ import annotations

import hmac
import ipaddress
import json
import secrets
import threading
import time
from collections.abc import Callable, Generator, Sequence
from contextlib import contextmanager
from dataclasses import dataclass
from datetime import UTC, datetime, timedelta
from typing import Protocol, cast
from urllib.parse import urlsplit

from sqlalchemy import select, update

from ello.core.database import Database, utc
from ello.core.errors import InvalidRequestError, PairingCodeInvalidError, ResourceNotFoundError
from ello.core.logging import log
from ello.core.tickets import StreamTicketStore
from ello.models.device import PairedDeviceRow, PairingSessionRow
from ello.models.enums import (
    ID_PREFIX_DEVICE,
    ID_PREFIX_PAIRING_SESSION,
    DevicePlatform,
    DeviceRole,
    generate_id,
)
from ello.schemas.devices import (
    CreatePairingCodeRequest,
    DeviceListResponse,
    DevicePatchRequest,
    DeviceView,
    PairingCodeResponse,
    PairingExchangeRequest,
    PairingExchangeResponse,
)
from ello.services.realtime.redaction import InMemorySecretRegistry, SecretRedactor
from ello.services.realtime.ws_protocol import WS_CLOSE_UNAUTHORIZED

from .identity import ServerIdentity, ServerIdentityStore
from .principal import (
    DEFAULT_ROLE_SCOPES,
    AuthPrincipal,
    build_device_token,
    compute_code_hash,
    compute_token_hash,
    extract_token_prefix,
    format_code_preview,
    format_pairing_uri,
    is_valid_challenge,
    is_valid_pairing_code,
    parse_device_token,
)
from .rate_limit import PairingExchangeRateLimiter

_LAST_SEEN_THROTTLE_SEC = 60.0


class DeviceWsKickerProtocol(Protocol):
    """按 `device_id` 查询与踢断活跃 WebSocket 连接的最小协议。"""

    def has_device_connections(self, device_id: str) -> bool:
        """判断指定设备当前是否持有活跃 WebSocket 连接。"""
        ...

    async def disconnect_device(
        self,
        device_id: str,
        *,
        code: int = WS_CLOSE_UNAUTHORIZED,
        reason: str = "Device revoked",
    ) -> int:
        """以指定关闭码立即踢断目标设备的全部活跃 WebSocket 连接。"""
        ...


class OnlineHostSummary(Protocol):
    """在线执行宿主的最小只读视图，供 `GET /v1/devices` 聚合在线态与能力清单。"""

    @property
    def host_id(self) -> str: ...
    @property
    def capabilities(self) -> tuple[str, ...]: ...
    @property
    def healthy(self) -> bool: ...
    @property
    def connection_id(self) -> str: ...


class HostRegistrySnapshotProtocol(Protocol):
    """宿主注册表只读视图协议（解耦 `services/auth` 与具体 `HostBridge` 实现）。"""

    def list_hosts(self, *, only_alive: bool = True) -> Sequence[OnlineHostSummary]:
        """列举当前存活宿主。"""
        ...

    def get_device_id_for_connection(self, connection_id: str) -> str | None:
        """可选按连接 ID 反查关联的 `device_id`。"""
        ...


@dataclass(frozen=True, slots=True)
class _CachedDevice:
    device_id: str
    role: DeviceRole
    scopes: tuple[str, ...]
    token_hash: str
    host_id: str | None


def normalize_pairing_endpoint(
    pairing_address: str | None,
    *,
    fallback_host: str = "127.0.0.1",
    fallback_port: int = 8765,
) -> str:
    """将 `--pairing-address` 或监听地址归一化为不含尾部斜杠的标准端点 URL。"""
    raw = (pairing_address or "").strip().rstrip("/")
    if raw:
        if raw.startswith(("http://", "https://", "ws://", "wss://")):
            return raw
        try:
            addr = ipaddress.ip_address(raw)
        except ValueError:
            parsed = urlsplit(f"http://{raw}")
            if parsed.port is not None:
                return f"http://{raw}"
            return f"http://{raw}:{fallback_port}"
        if isinstance(addr, ipaddress.IPv6Address):
            return f"http://[{raw}]:{fallback_port}"
        return f"http://{raw}:{fallback_port}"

    host = fallback_host.strip() or "127.0.0.1"
    if host == "0.0.0.0":  # noqa: S104  # 仅识别通配绑定地址并转换为本机可达回环地址
        host = "127.0.0.1"
    elif host == "::":
        host = "::1"
    try:
        parsed_host = ipaddress.ip_address(host)
    except ValueError:
        return f"http://{host}:{fallback_port}"
    if isinstance(parsed_host, ipaddress.IPv6Address):
        return f"http://[{host}]:{fallback_port}"
    return f"http://{host}:{fallback_port}"


def _parse_iso_utc(raw: str) -> datetime:
    normalized = raw[:-1] + "+00:00" if raw.endswith("Z") else raw
    parsed = datetime.fromisoformat(normalized)
    if parsed.tzinfo is None:
        return parsed.replace(tzinfo=UTC)
    return parsed.astimezone(UTC)


def _decode_scopes(scopes_json: str) -> tuple[str, ...]:
    try:
        parsed: object = json.loads(scopes_json)
    except ValueError:
        return ()
    if not isinstance(parsed, list):
        return ()
    items = cast(list[object], parsed)
    return tuple(item for item in items if isinstance(item, str) and item)


class DeviceAuthService:
    """统筹一次性配对码签发/原子换发、设备级 Token 鉴权缓存与即时吊销。"""

    def __init__(
        self,
        db: Database,
        identity_store: ServerIdentityStore,
        *,
        redactor: SecretRedactor | None = None,
        ws_kicker: DeviceWsKickerProtocol | None = None,
        stream_tickets: StreamTicketStore | None = None,
        endpoint_provider: Callable[[], str] | None = None,
        host_snapshot_provider: Callable[[], Sequence[tuple[str, str | None, tuple[str, ...]]]] | None = None,
        rate_limiter: PairingExchangeRateLimiter | None = None,
        monotonic: Callable[[], float] = time.monotonic,
    ) -> None:
        self._db = db
        self._identity_store = identity_store
        self._redactor = redactor
        self._ws_kicker = ws_kicker
        self._stream_tickets = stream_tickets
        self._endpoint_provider = endpoint_provider or (lambda: "http://127.0.0.1:8765")
        self._host_snapshot_provider = host_snapshot_provider
        self._rate_limiter = rate_limiter or PairingExchangeRateLimiter(monotonic=monotonic)
        self._monotonic = monotonic

        self._cache_lock = threading.Lock()
        self._active_cache: dict[str, _CachedDevice] = {}
        self._last_seen_mono: dict[str, float] = {}
        self._active_sse_counts: dict[str, int] = {}
        self._revocation_generation: int = 0
        self._revoked_devices: set[str] = set()

    @property
    def identity_store(self) -> ServerIdentityStore:
        """主脑持久化身份存储。"""
        return self._identity_store

    @property
    def rate_limiter(self) -> PairingExchangeRateLimiter:
        """配对换发来源 IP 限流器。"""
        return self._rate_limiter

    def ensure_identity(self) -> ServerIdentity:
        """加载或懒生成主脑持久化身份（`server_id`、`server_pepper` 与 Ed25519 密钥对）。"""
        return self._identity_store.load_or_create()

    def _register_token_secret(self, *, device_token: str, raw_secret: str) -> None:
        if self._redactor is None:
            return
        registry = self._redactor.registry
        if isinstance(registry, InMemorySecretRegistry):
            registry.register(device_token)
            registry.register(raw_secret)

    def _cache_put(self, entry: _CachedDevice, *, expected_generation: int | None = None) -> bool:
        """在 `_cache_lock` 内核验未吊销且吊销代际未变化后再回填活跃缓存，防止并发吊销缓存复活。"""
        with self._cache_lock:
            if entry.device_id in self._revoked_devices:
                return False
            if expected_generation is not None and self._revocation_generation != expected_generation:
                return False
            self._active_cache[entry.device_id] = entry
            return True

    def _cache_get_with_generation(self, device_id: str) -> tuple[_CachedDevice | None, int, bool]:
        """原子读取活跃缓存条目、当前全局吊销代际版本号与目标设备的吊销墓碑标记。"""
        with self._cache_lock:
            if device_id in self._revoked_devices:
                return None, self._revocation_generation, True
            return self._active_cache.get(device_id), self._revocation_generation, False

    def _cache_evict_revoked(self, device_id: str) -> None:
        """递增全局吊销代际、写入设备吊销墓碑并驱逐内存缓存，阻断在途读库结果的脏回填。"""
        with self._cache_lock:
            self._revocation_generation += 1
            self._revoked_devices.add(device_id)
            self._active_cache.pop(device_id, None)
            self._last_seen_mono.pop(device_id, None)

    def clear_cache(self) -> None:
        """清空内存活跃设备鉴权缓存（主要用于测试隔离）。"""
        with self._cache_lock:
            self._revocation_generation += 1
            self._active_cache.clear()
            self._last_seen_mono.clear()
            self._revoked_devices.clear()

    @contextmanager
    def track_sse_connection(self, device_id: str | None) -> Generator[None]:
        """跟踪 UI 客户端 Global SSE 活跃订阅，供设备列表实时呈现在线状态。"""
        if not device_id:
            yield
            return
        with self._cache_lock:
            self._active_sse_counts[device_id] = self._active_sse_counts.get(device_id, 0) + 1
        try:
            yield
        finally:
            with self._cache_lock:
                remaining = self._active_sse_counts.get(device_id, 1) - 1
                if remaining <= 0:
                    self._active_sse_counts.pop(device_id, None)
                else:
                    self._active_sse_counts[device_id] = remaining

    def _has_active_sse(self, device_id: str) -> bool:
        with self._cache_lock:
            return self._active_sse_counts.get(device_id, 0) > 0

    async def create_pairing_code(self, req: CreatePairingCodeRequest) -> PairingCodeResponse:
        """生成 128-bit 一次性配对码并写入 `pairing_sessions`，返回含主脑指纹的 `ello://pair?...` URI。"""
        identity = self.ensure_identity()
        code = secrets.token_urlsafe(16)
        code_hash = compute_code_hash(code)
        pair_id = generate_id(ID_PREFIX_PAIRING_SESSION)
        scopes = DEFAULT_ROLE_SCOPES[req.role]

        now_dt = self._db.clock().astimezone(UTC)
        expires_dt = now_dt + timedelta(seconds=req.ttl_seconds)
        now_iso = utc(now_dt)
        expires_iso = utc(expires_dt)
        expires_unix = int(expires_dt.timestamp())

        row = PairingSessionRow(
            id=pair_id,
            code_hash=code_hash,
            role=req.role,
            label=req.label.strip() if req.label is not None else None,
            scopes_json=json.dumps(list(scopes), ensure_ascii=False, separators=(",", ":")),
            transport_hint=req.transport_hint,
            expires_at=expires_iso,
            consumed_at=None,
            consumed_by_device_id=None,
            created_at=now_iso,
        )
        async with self._db.uow() as unit:
            unit.session.add(row)

        endpoint = self._endpoint_provider()
        uri = format_pairing_uri(
            endpoint=endpoint,
            code=code,
            fingerprint=identity.server_fingerprint,
            role=req.role,
            expires_unix=expires_unix,
            transport_hint=req.transport_hint,
        )
        log.info(
            "一次性配对码已签发",
            event_name="pairing_code_created",
            pair_id=pair_id,
            role=req.role,
            transport_hint=req.transport_hint,
            expires_at=expires_iso,
        )
        return PairingCodeResponse(
            pair_id=pair_id,
            uri=uri,
            code_preview=format_code_preview(code),
            role=req.role,
            label=row.label,
            transport_hint=req.transport_hint,
            expires_at=expires_iso,
        )

    async def revoke_pairing_code(self, pair_id: str) -> None:
        """作废尚未消费的配对码；不存在时抛出 `ResourceNotFoundError`。"""
        async with self._db.uow() as unit:
            row = await unit.session.get(PairingSessionRow, pair_id)
            if row is None:
                raise ResourceNotFoundError(entity="pairing_session", entity_id=pair_id)
            if row.consumed_at is None:
                row.consumed_at = self._db.now()
        log.info("配对码已作废", event_name="pairing_code_revoked", pair_id=pair_id)

    async def exchange_pairing_code(
        self,
        req: PairingExchangeRequest,
        *,
        client_ip: str,
    ) -> PairingExchangeResponse:
        """按真实来源 IP 限流、在 `BEGIN IMMEDIATE` 事务内原子消费配对码并签发设备 Token 与 Ed25519 挑战签名。"""
        # 无论配对码或 challenge 格式是否合法，均先计入 IP 限流，防止在线探测与暴力枚举
        self._rate_limiter.check_and_record(client_ip)

        code = req.code.strip()
        challenge = req.challenge.strip()
        if not is_valid_pairing_code(code) or not is_valid_challenge(challenge):
            raise PairingCodeInvalidError()

        identity = self.ensure_identity()
        code_hash = compute_code_hash(code)
        device_id = generate_id(ID_PREFIX_DEVICE)
        raw_secret = secrets.token_urlsafe(32)
        device_token = build_device_token(device_id, raw_secret)
        token_hash = compute_token_hash(identity.server_pepper, raw_secret)
        token_prefix = extract_token_prefix(device_id)
        normalized_ip = client_ip.strip() or None

        async with self._db.uow() as unit:
            now_dt = self._db.clock().astimezone(UTC)
            now_iso = utc(now_dt)
            stmt = select(PairingSessionRow).where(PairingSessionRow.code_hash == code_hash)
            session_row = (await unit.session.execute(stmt)).scalar_one_or_none()
            if session_row is None or session_row.consumed_at is not None:
                raise PairingCodeInvalidError()
            if _parse_iso_utc(session_row.expires_at) <= now_dt:
                raise PairingCodeInvalidError()

            role = cast(DeviceRole, session_row.role)
            scopes = _decode_scopes(session_row.scopes_json) or DEFAULT_ROLE_SCOPES[role]
            device_name = req.device_name.strip() or (session_row.label or f"{req.platform}-{token_prefix}")

            device_row = PairedDeviceRow(
                id=device_id,
                name=device_name,
                role=role,
                scopes_json=json.dumps(list(scopes), ensure_ascii=False, separators=(",", ":")),
                token_hash=token_hash,
                token_prefix=token_prefix,
                platform=req.platform,
                public_key=req.public_key.strip() if req.public_key is not None else None,
                host_id=req.host_id.strip() if req.host_id is not None else None,
                created_at=now_iso,
                last_seen_at=now_iso,
                revoked_at=None,
                last_ip=normalized_ip,
            )
            unit.session.add(device_row)
            await unit.session.flush()

            # 双重防护：在 BEGIN IMMEDIATE 事务内以 consumed_at IS NULL 条件原子置位，确保绝对单次消费
            consume_stmt = (
                update(PairingSessionRow)
                .where(
                    PairingSessionRow.id == session_row.id,
                    PairingSessionRow.consumed_at.is_(None),
                )
                .values(consumed_at=now_iso, consumed_by_device_id=device_id)
            )
            consume_result = await unit.session.execute(consume_stmt)
            if int(getattr(consume_result, "rowcount", 0) or 0) != 1:
                raise PairingCodeInvalidError()

            unit.track(
                "device",
                "created",
                device_id,
                patch={
                    "device_id": device_id,
                    "name": device_name,
                    "role": role,
                    "platform": req.platform,
                    "host_id": device_row.host_id,
                },
            )

        self._cache_put(
            _CachedDevice(
                device_id=device_id,
                role=role,
                scopes=scopes,
                token_hash=token_hash,
                host_id=device_row.host_id,
            )
        )
        self._register_token_secret(device_token=device_token, raw_secret=raw_secret)
        challenge_signature = identity.sign_pairing_exchange(
            challenge=challenge,
            device_id=device_id,
            code_sha256_hex=code_hash,
        )
        log.info(
            "配对码已原子消费并签发设备凭据",
            event_name="pairing_exchange_succeeded",
            device_id=device_id,
            role=role,
            platform=req.platform,
            token_prefix=token_prefix,
        )
        return PairingExchangeResponse(
            device_id=device_id,
            device_token=device_token,
            role=role,
            scopes=scopes,
            server_id=identity.server_id,
            server_name=identity.server_name,
            server_public_key=identity.server_public_key,
            server_fingerprint=identity.server_fingerprint,
            challenge_signature=challenge_signature,
        )

    async def _load_active_device(self, device_id: str) -> _CachedDevice | None:
        cached, load_generation, is_revoked = self._cache_get_with_generation(device_id)
        if is_revoked:
            return None
        if cached is not None:
            return cached
        async with self._db.read_session() as session:
            row = await session.get(PairedDeviceRow, device_id)
        if row is None or row.revoked_at is not None:
            return None
        entry = _CachedDevice(
            device_id=row.id,
            role=cast(DeviceRole, row.role),
            scopes=_decode_scopes(row.scopes_json),
            token_hash=row.token_hash,
            host_id=row.host_id,
        )
        if not self._cache_put(entry, expected_generation=load_generation):
            # 读库期间发生了并发吊销事件：若目标设备已进入吊销集合则立即拒绝，否则放弃脏回填并二次复核数据库
            with self._cache_lock:
                if device_id in self._revoked_devices:
                    return None
            async with self._db.read_session() as verify_session:
                fresh_row = await verify_session.get(PairedDeviceRow, device_id)
            if fresh_row is None or fresh_row.revoked_at is not None:
                return None
            return entry
        return entry

    async def is_device_active(self, device_id: str) -> bool:
        """检查目标设备是否仍处于未吊销活跃态。"""
        return (await self._load_active_device(device_id)) is not None

    def _schedule_last_seen_touch(self, device_id: str, client_ip: str | None) -> None:
        now_mono = self._monotonic()
        with self._cache_lock:
            prev = self._last_seen_mono.get(device_id)
            if prev is not None and (now_mono - prev) < _LAST_SEEN_THROTTLE_SEC:
                return
            self._last_seen_mono[device_id] = now_mono

        async def _touch() -> None:
            async with self._db.uow() as unit:
                values: dict[str, object] = {"last_seen_at": self._db.now()}
                if client_ip:
                    values["last_ip"] = client_ip
                await unit.session.execute(
                    update(PairedDeviceRow)
                    .where(PairedDeviceRow.id == device_id, PairedDeviceRow.revoked_at.is_(None))
                    .values(**values)
                )

        self._db.schedule(f"device-touch:{device_id}", _touch())

    async def authenticate_device_token(
        self,
        raw_token: str,
        *,
        client_ip: str | None = None,
    ) -> AuthPrincipal | None:
        """校验 `ello_dev_<ulid>.<secret>` 设备 Token；未吊销且常时哈希匹配时返回 `AuthPrincipal`。"""
        parsed = parse_device_token(raw_token)
        if parsed is None:
            return None
        device_id, raw_secret = parsed
        entry = await self._load_active_device(device_id)
        if entry is None:
            return None
        identity = self.ensure_identity()
        computed_hash = compute_token_hash(identity.server_pepper, raw_secret)
        if not hmac.compare_digest(computed_hash, entry.token_hash):
            return None
        self._register_token_secret(device_token=raw_token, raw_secret=raw_secret)
        self._schedule_last_seen_touch(device_id, client_ip)
        return AuthPrincipal(
            kind="device",
            device_id=entry.device_id,
            role=entry.role,
            scopes=entry.scopes,
            host_id=entry.host_id,
        )

    def _collect_online_hosts(self) -> tuple[dict[str, tuple[str, tuple[str, ...]]], dict[str, tuple[str, ...]]]:
        """返回 `(by_device_id, by_host_id)` 在线宿主能力映射。"""
        by_device: dict[str, tuple[str, tuple[str, ...]]] = {}
        by_host: dict[str, tuple[str, ...]] = {}
        if self._host_snapshot_provider is None:
            return by_device, by_host
        for host_id, device_id, capabilities in self._host_snapshot_provider():
            by_host[host_id] = capabilities
            if device_id:
                by_device[device_id] = (host_id, capabilities)
        return by_device, by_host

    def _to_device_view(
        self,
        row: PairedDeviceRow,
        *,
        hosts_by_device: dict[str, tuple[str, tuple[str, ...]]],
        hosts_by_host: dict[str, tuple[str, ...]],
    ) -> DeviceView:
        host_id = row.host_id
        capabilities: tuple[str, ...] = ()
        online = False

        if row.revoked_at is None:
            if row.id in hosts_by_device:
                host_id, capabilities = hosts_by_device[row.id]
                online = True
            elif host_id and host_id in hosts_by_host:
                capabilities = hosts_by_host[host_id]
                online = True
            if not online and self._ws_kicker is not None and self._ws_kicker.has_device_connections(row.id):
                online = True
            if not online and self._has_active_sse(row.id):
                online = True

        return DeviceView(
            id=row.id,
            name=row.name,
            role=cast(DeviceRole, row.role),
            scopes=_decode_scopes(row.scopes_json),
            token_prefix=row.token_prefix,
            platform=cast(DevicePlatform, row.platform),
            public_key=row.public_key,
            host_id=host_id,
            online=online,
            capabilities=capabilities,
            created_at=row.created_at,
            last_seen_at=row.last_seen_at,
            revoked_at=row.revoked_at,
            last_ip=row.last_ip,
        )

    async def list_devices(self, *, include_revoked: bool = False) -> DeviceListResponse:
        """列举已配对设备（不含 `token_hash` 或明文），附带实时在线态与执行节点能力。"""
        async with self._db.read_session() as session:
            stmt = select(PairedDeviceRow).order_by(PairedDeviceRow.created_at.desc())
            if not include_revoked:
                stmt = stmt.where(PairedDeviceRow.revoked_at.is_(None))
            rows = (await session.execute(stmt)).scalars().all()
        hosts_by_device, hosts_by_host = self._collect_online_hosts()
        items = tuple(
            self._to_device_view(row, hosts_by_device=hosts_by_device, hosts_by_host=hosts_by_host) for row in rows
        )
        return DeviceListResponse(items=items)

    async def rename_device(self, device_id: str, req: DevicePatchRequest) -> DeviceView:
        """修改已配对设备展示名并原子写入 `device.updated` 变更事件。"""
        new_name = req.name.strip()
        if not new_name:
            raise InvalidRequestError("Device name must not be blank.")
        async with self._db.uow() as unit:
            row = await unit.session.get(PairedDeviceRow, device_id)
            if row is None:
                raise ResourceNotFoundError(entity="device", entity_id=device_id)
            row.name = new_name
            unit.track(
                "device",
                "updated",
                device_id,
                patch={"device_id": device_id, "name": new_name, "role": row.role},
            )
            await unit.session.flush()
            updated_row = row
        hosts_by_device, hosts_by_host = self._collect_online_hosts()
        return self._to_device_view(updated_row, hosts_by_device=hosts_by_device, hosts_by_host=hosts_by_host)

    async def revoke_device(self, device_id: str) -> DeviceView:
        """即时吊销设备：写 `revoked_at`、清理鉴权缓存与未消费短票据、踢断活跃 WS（4401）并广播 `device.revoked`。"""
        async with self._db.uow() as unit:
            row = await unit.session.get(PairedDeviceRow, device_id)
            if row is None:
                raise ResourceNotFoundError(entity="device", entity_id=device_id)
            if row.revoked_at is None:
                row.revoked_at = self._db.now()
                unit.track(
                    "device",
                    "deleted",
                    device_id,
                    patch={
                        "device_id": device_id,
                        "name": row.name,
                        "role": row.role,
                        "revoked_at": row.revoked_at,
                    },
                )
            await unit.session.flush()
            revoked_row = row

        # 事务落盘后立即推进吊销代际、写墓碑并清内存鉴权缓存，随后吊销未消费流票据并踢断活跃 WS 连接
        self._cache_evict_revoked(device_id)
        if self._stream_tickets is not None:
            self._stream_tickets.revoke_device(device_id)
        kicked_count = 0
        if self._ws_kicker is not None:
            kicked_count = await self._ws_kicker.disconnect_device(
                device_id,
                code=WS_CLOSE_UNAUTHORIZED,
                reason="Device revoked",
            )
        log.info(
            "设备已即时吊销",
            event_name="device_revoked",
            device_id=device_id,
            role=revoked_row.role,
            kicked_ws_count=kicked_count,
        )
        return self._to_device_view(revoked_row, hosts_by_device={}, hosts_by_host={})


__all__ = [
    "DeviceAuthService",
    "DeviceWsKickerProtocol",
    "normalize_pairing_endpoint",
]
