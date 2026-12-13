# pyright: strict
"""GitHub 三认证模式支持：本机 `gh` 零配置探测、多账号短期 Token 缓存、PAT 与 GitHub App JWT 签发。"""

from __future__ import annotations

import asyncio
import base64
import contextlib
import hashlib
import json
import os
import re
import time
from collections import OrderedDict
from collections.abc import Callable, Mapping, Sequence
from dataclasses import dataclass
from datetime import UTC, datetime
from typing import Any, cast

import httpx

from ello.core.logging import log
from ello.services.connectors.secrets import SecretStore
from ello_agent.environment import resolve_argv_executable

from ._subprocess import CommandResult, build_safe_subprocess_env
from .errors import GitHubAuthError, GitHubValidationError
from .guards import assert_github_cli_argv_allowed
from .identity import build_github_api_base_url, validate_github_host
from .models import GhAccountInfo, GhAuthInventory, GhScopeCheck, GitHubAccountBinding, GitHubAuthMode

DEFAULT_GH_AUTH_TIMEOUT_SEC = 10.0
TOKEN_POSITIVE_CACHE_TTL_SEC = 300.0
TOKEN_NEGATIVE_CACHE_TTL_SEC = 30.0
TOKEN_CACHE_MAX_ENTRIES = 128
MIN_RSA_KEY_BITS = 2048
GITHUB_APP_JWT_TTL_SEC = 540
GITHUB_APP_REFRESH_MARGIN_SEC = 300.0
_POSITIVE_INT_ID_RE = re.compile(r"^[1-9][0-9]*$")

REQUIRED_BASE_SCOPES: tuple[str, ...] = ("repo", "read:org")
OPTIONAL_ACTIONS_SCOPES: tuple[str, ...] = ("workflow",)

_STRIPPED_GH_TOKEN_ENV_KEYS: frozenset[str] = frozenset(
    {"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"}
)
_HOST_HEADER_RE = re.compile(r"^([A-Za-z0-9][A-Za-z0-9._-]*(?::\d+)?)$")
_LOGGED_IN_RE = re.compile(
    r"Logged in to\s+(?P<host>\S+)\s+account\s+(?P<user>[^\s(]+)(?:\s+\((?P<source>[^)]+)\))?",
    re.IGNORECASE,
)
_LEGACY_LOGGED_IN_RE = re.compile(
    r"Logged in to\s+(?P<host>\S+)\s+as\s+(?P<user>[^\s(]+)(?:\s+\((?P<source>[^)]+)\))?",
    re.IGNORECASE,
)
_FAILED_ACCOUNT_RE = re.compile(
    r"Failed to log in to\s+(?P<host>\S+)\s+account\s+(?P<user>[^\s(]+)(?:\s+\((?P<source>[^)]+)\))?",
    re.IGNORECASE,
)
_ACTIVE_ACCOUNT_RE = re.compile(r"Active account:\s*(true|false)", re.IGNORECASE)
_SCOPES_RE = re.compile(r"Token scopes:\s*(.+)$", re.IGNORECASE)

# PKCS#1 v1.5 SHA-256 DigestInfo DER 前缀
_SHA256_DER_PREFIX = bytes.fromhex("3031300d060960864801650304020105000420")

type GhCommandRunner = Callable[[Sequence[str], Mapping[str, str], float], asyncio.Future[CommandResult] | Any]


@dataclass(frozen=True, slots=True)
class _TokenCacheEntry:
    token: str | None
    expires_at: float
    error: str | None = None


@dataclass(frozen=True, slots=True)
class _AppTokenCacheEntry:
    token: str
    expires_at_epoch: float


def _b64url(data: bytes) -> str:
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode("ascii")


def _der_read_length(data: bytes, offset: int) -> tuple[int, int]:
    if offset < 0 or offset >= len(data):
        raise ValueError("Unexpected end of DER length field")
    first = data[offset]
    offset += 1
    if first < 0x80:
        return first, offset
    num_bytes = first & 0x7F
    if num_bytes == 0 or num_bytes > 8 or offset + num_bytes > len(data):
        raise ValueError("Invalid DER length encoding")
    length = int.from_bytes(data[offset : offset + num_bytes], "big")
    return length, offset + num_bytes


def _der_read_tlv(data: bytes, offset: int) -> tuple[int, bytes, int]:
    if offset < 0 or offset >= len(data):
        raise ValueError("Unexpected end of DER input")
    tag = data[offset]
    length, body_start = _der_read_length(data, offset + 1)
    body_end = body_start + length
    if body_end > len(data):
        raise ValueError("DER element extends past end of buffer")
    return tag, data[body_start:body_end], body_end


def _parse_rsa_pkcs1_key(der: bytes) -> tuple[int, int]:
    if not der:
        raise ValueError("Empty PKCS#1 DER payload")
    tag, seq_body, _ = _der_read_tlv(der, 0)
    if tag != 0x30:
        raise ValueError("Expected DER SEQUENCE for PKCS#1 RSA private key")
    ints: list[int] = []
    pos = 0
    while pos < len(seq_body) and len(ints) < 4:
        item_tag, item_val, pos = _der_read_tlv(seq_body, pos)
        if item_tag != 0x02 or not item_val:
            raise ValueError("Expected non-empty DER INTEGER in PKCS#1 RSA private key")
        ints.append(int.from_bytes(item_val, "big"))
    if len(ints) < 4 or ints[1] <= 0 or ints[3] <= 0:
        raise ValueError("Incomplete or non-positive PKCS#1 RSA private key fields")
    # RSAPrivateKey ::= SEQUENCE { version, modulus (n), publicExponent (e), privateExponent (d), ... }
    return ints[1], ints[3]


def _parse_rsa_pkcs8_key(der: bytes) -> tuple[int, int]:
    """解析 PKCS#8 PrivateKeyInfo DER 字节并返回 `(modulus_n, private_exponent_d)`。"""
    if not der:
        raise ValueError("Empty PKCS#8 DER payload")
    tag, seq_body, _ = _der_read_tlv(der, 0)
    if tag != 0x30:
        raise ValueError("Expected outer DER SEQUENCE for PKCS#8 key")
    _, _, pos = _der_read_tlv(seq_body, 0)  # version
    _, _, pos = _der_read_tlv(seq_body, pos)  # algorithmIdentifier
    pk_tag, pk_octets, _ = _der_read_tlv(seq_body, pos)
    if pk_tag != 0x04 or not pk_octets:
        raise ValueError("Expected non-empty OCTET STRING privateKey inside PKCS#8")
    return _parse_rsa_pkcs1_key(pk_octets)


def parse_rsa_private_key_pem(pem_text: str) -> tuple[int, int]:
    """零外部依赖解析 PKCS#1 或 PKCS#8 PEM RSA 私钥，返回 `(modulus_n, private_exponent_d)`。"""
    cleaned = pem_text.strip()
    is_pkcs8 = "BEGIN PRIVATE KEY" in cleaned
    is_pkcs1 = "BEGIN RSA PRIVATE KEY" in cleaned
    if not (is_pkcs8 or is_pkcs1):
        raise GitHubAuthError("GitHub App private key must be a PKCS#1 or PKCS#8 PEM RSA key.")
    b64_lines = [line.strip() for line in cleaned.splitlines() if line.strip() and not line.strip().startswith("-----")]
    try:
        der = base64.b64decode("".join(b64_lines), validate=True)
    except ValueError as exc:
        raise GitHubAuthError(f"Invalid PEM base64 encoding: {exc}") from exc
    if not der:
        raise GitHubAuthError("Empty RSA private key DER payload.")

    try:
        return _parse_rsa_pkcs1_key(der) if is_pkcs1 else _parse_rsa_pkcs8_key(der)
    except ValueError as exc:
        raise GitHubAuthError(f"Failed to parse RSA private key DER structure: {exc}") from exc


def sign_github_app_jwt(
    *,
    app_id: str,
    private_key_pem: str,
    now_epoch: int | None = None,
) -> str:
    """使用纯 Python RSA PKCS#1 v1.5 SHA-256 签发 GitHub App RS256 JWT（强制 >= 2048-bit 模数）。"""
    modulus_n, priv_d = parse_rsa_private_key_pem(private_key_pem)
    bit_len = modulus_n.bit_length()
    if bit_len < MIN_RSA_KEY_BITS:
        raise GitHubAuthError(
            f"RSA key size ({bit_len} bits) is below RFC 7518 minimum of {MIN_RSA_KEY_BITS} bits for RS256."
        )
    key_bytes = (bit_len + 7) // 8

    now = int(time.time()) if now_epoch is None else int(now_epoch)
    header = _b64url(json.dumps({"alg": "RS256", "typ": "JWT"}, separators=(",", ":")).encode("utf-8"))
    payload = _b64url(
        json.dumps(
            {
                "iat": now - 60,
                "exp": now + GITHUB_APP_JWT_TTL_SEC,
                "iss": app_id.strip(),
            },
            separators=(",", ":"),
        ).encode("utf-8")
    )
    signing_input = f"{header}.{payload}".encode("ascii")
    digest = hashlib.sha256(signing_input).digest()
    digest_info = _SHA256_DER_PREFIX + digest
    ps_len = key_bytes - len(digest_info) - 3
    if ps_len < 8:
        raise GitHubAuthError("RSA modulus is too small to fit PKCS#1 v1.5 SHA-256 padding.")
    em = b"\x00\x01" + (b"\xff" * ps_len) + b"\x00" + digest_info
    sig_int = pow(int.from_bytes(em, "big"), priv_d, modulus_n)
    signature = _b64url(sig_int.to_bytes(key_bytes, "big"))
    return f"{header}.{payload}.{signature}"


def build_isolated_gh_env(*, strip_token_env: bool = True, base_env: Mapping[str, str] | None = None) -> dict[str, str]:
    """构造 `gh` 子进程隔离环境：默认剥离 `GH_TOKEN`/`GITHUB_TOKEN` 并禁用交互提示。"""
    source = dict(base_env) if base_env is not None else dict(os.environ)
    env = build_safe_subprocess_env()
    # 以传入 base_env 覆盖系统路径等非敏感变量
    if base_env is not None:
        for key, value in source.items():
            if not key.upper().startswith(("ELLO_API_TOKEN", "ELLO_SERVER_TOKEN", "ELLO_SECRET_")):
                env[key] = value
    if strip_token_env:
        for key in list(env.keys()):
            if key.upper() in _STRIPPED_GH_TOKEN_ENV_KEYS:
                env.pop(key, None)
    env["GH_PROMPT_DISABLED"] = "1"
    env["NO_COLOR"] = "1"
    return env


async def _default_gh_runner(argv: Sequence[str], env: Mapping[str, str], timeout: float) -> CommandResult:
    assert_github_cli_argv_allowed(argv)
    launch_argv = resolve_argv_executable(argv, env=env)
    proc = await asyncio.create_subprocess_exec(
        *launch_argv,
        stdin=asyncio.subprocess.DEVNULL,
        stdout=asyncio.subprocess.PIPE,
        stderr=asyncio.subprocess.PIPE,
        env=dict(env),
    )
    try:
        stdout, stderr = await asyncio.wait_for(proc.communicate(), timeout=timeout)
    except TimeoutError:
        with contextlib.suppress(ProcessLookupError):
            proc.kill()
        with contextlib.suppress(Exception):
            await proc.wait()
        raise
    return CommandResult(returncode=int(proc.returncode or 0), stdout=stdout, stderr=stderr)


def _parse_scopes_list(raw: str) -> tuple[str, ...]:
    items: list[str] = []
    for part in raw.split(","):
        cleaned = part.strip().strip("'").strip('"').strip()
        if cleaned and cleaned.lower() != "none":
            items.append(cleaned)
    return tuple(dict.fromkeys(items))


def _collect_gh_accounts(combined_output: str) -> list[GhAccountInfo]:
    """逐行扫描合并后的 `gh auth status` 文本并提取全部账号条目。"""
    accounts: list[GhAccountInfo] = []
    cur: dict[str, Any] | None = None

    def _flush() -> None:
        nonlocal cur
        if cur is None:
            return
        accounts.append(
            GhAccountInfo(
                host=str(cur["host"]),
                user=str(cur["user"]),
                active=bool(cur["active"]),
                source=str(cur["source"]),
                scopes=tuple(cast(list[str], cur["scopes"])),
                token_valid=bool(cur["token_valid"]),
                error=cast(str | None, cur["error"]),
            )
        )
        cur = None

    for raw_line in combined_output.splitlines():
        stripped = raw_line.strip()
        if not stripped:
            continue
        if not raw_line.startswith((" ", "\t")) and _HOST_HEADER_RE.fullmatch(stripped):
            _flush()
            continue
        logged = _LOGGED_IN_RE.search(stripped) or _LEGACY_LOGGED_IN_RE.search(stripped)
        if logged is not None:
            _flush()
            cur = {
                "host": logged.group("host").strip().lower(),
                "user": logged.group("user").strip(),
                "active": False,
                "source": (logged.group("source") or "keyring").strip(),
                "scopes": [],
                "token_valid": True,
                "error": None,
            }
            continue
        failed = _FAILED_ACCOUNT_RE.search(stripped)
        if failed is not None:
            _flush()
            cur = {
                "host": failed.group("host").strip().lower(),
                "user": failed.group("user").strip(),
                "active": False,
                "source": (failed.group("source") or "keyring").strip(),
                "scopes": [],
                "token_valid": False,
                "error": stripped,
            }
            continue
        if cur is not None:
            _apply_account_detail_line(cur, stripped)

    _flush()
    return accounts


def _apply_account_detail_line(cur: dict[str, Any], stripped: str) -> None:
    active_m = _ACTIVE_ACCOUNT_RE.search(stripped)
    if active_m is not None:
        cur["active"] = active_m.group(1).lower() == "true"
        return
    scopes_m = _SCOPES_RE.search(stripped)
    if scopes_m is not None:
        cur["scopes"] = list(_parse_scopes_list(scopes_m.group(1)))
        return
    lower = stripped.lower()
    if "token" in lower and ("invalid" in lower or "expired" in lower):
        cur["token_valid"] = False
        cur["error"] = stripped


def _evaluate_host_scopes(
    accounts: Sequence[GhAccountInfo],
    required_scopes: tuple[str, ...],
) -> tuple[dict[str, tuple[str, ...]], dict[str, str]]:
    missing_by_host: dict[str, tuple[str, ...]] = {}
    refresh_commands: dict[str, str] = {}
    for host in dict.fromkeys(acc.host for acc in accounts):
        host_valid = [acc for acc in accounts if acc.host == host and acc.token_valid]
        target = next((acc for acc in host_valid if acc.active), host_valid[0] if host_valid else None)
        if target is None:
            continue
        present_set = set(target.scopes)
        missing = tuple(scope for scope in required_scopes if scope not in present_set)
        if missing:
            missing_by_host[host] = missing
            refresh_commands[host] = f"gh auth refresh -h {host} -s {','.join(missing)}"
    return missing_by_host, refresh_commands


def parse_gh_auth_status(
    combined_output: str,
    *,
    require_workflow_scope: bool = False,
) -> GhAuthInventory:
    """解析合并后的 `gh auth status`（`stdout + stderr`），容忍部分 host 失效导致的非零退出码。"""
    accounts = _collect_gh_accounts(combined_output)
    valid_accounts = [acc for acc in accounts if acc.token_valid]
    if valid_accounts and not any(acc.active for acc in valid_accounts):
        first = valid_accounts[0]
        accounts = [
            acc.model_copy(update={"active": True}) if (acc.host == first.host and acc.user == first.user) else acc
            for acc in accounts
        ]

    active_acc = next((acc for acc in accounts if acc.token_valid and acc.active), None) or (
        valid_accounts[0] if valid_accounts else None
    )
    required_scopes = REQUIRED_BASE_SCOPES + (OPTIONAL_ACTIONS_SCOPES if require_workflow_scope else ())
    missing_by_host, refresh_commands = _evaluate_host_scopes(accounts, required_scopes)

    active_scopes: set[str] = set(active_acc.scopes) if active_acc is not None else set()
    scope_checks = tuple(
        [
            *(
                GhScopeCheck(scope=scope, required=True, present=(scope in active_scopes))
                for scope in REQUIRED_BASE_SCOPES
            ),
            *(
                GhScopeCheck(
                    scope=scope,
                    required=require_workflow_scope,
                    present=(scope in active_scopes),
                )
                for scope in OPTIONAL_ACTIONS_SCOPES
            ),
        ]
    )

    failed_hosts = [acc.host for acc in accounts if not acc.token_valid]
    warning = f"Partial auth failure on hosts: {', '.join(dict.fromkeys(failed_hosts))}" if failed_hosts else None

    return GhAuthInventory(
        gh_installed=True,
        accounts=tuple(accounts),
        active_host=active_acc.host if active_acc is not None else None,
        active_user=active_acc.user if active_acc is not None else None,
        scope_checks=scope_checks,
        missing_scopes_by_host=missing_by_host,
        refresh_commands=refresh_commands,
        raw_warning=warning,
    )


class GhAuthService:
    """本机 `gh` 认证探测器、项目级多账号短期 Token 缓存与三模式统一凭据解析器。"""

    def __init__(
        self,
        *,
        timeout_sec: float = DEFAULT_GH_AUTH_TIMEOUT_SEC,
        positive_ttl_sec: float = TOKEN_POSITIVE_CACHE_TTL_SEC,
        negative_ttl_sec: float = TOKEN_NEGATIVE_CACHE_TTL_SEC,
        max_cache_entries: int = TOKEN_CACHE_MAX_ENTRIES,
        runner: GhCommandRunner | None = None,
        transport: httpx.AsyncBaseTransport | None = None,
        clock: Callable[[], float] = time.monotonic,
        epoch_clock: Callable[[], float] = time.time,
    ) -> None:
        self._timeout_sec = timeout_sec
        self._positive_ttl_sec = positive_ttl_sec
        self._negative_ttl_sec = negative_ttl_sec
        self._max_cache_entries = max(1, max_cache_entries)
        self._runner: GhCommandRunner = runner or _default_gh_runner
        self._transport = transport
        self._clock = clock
        self._epoch_clock = epoch_clock

        self._token_cache: OrderedDict[tuple[str, str], _TokenCacheEntry] = OrderedDict()
        self._inflight_tokens: dict[tuple[str, str], asyncio.Task[str | None]] = {}
        self._app_token_cache: OrderedDict[tuple[str, str, str], _AppTokenCacheEntry] = OrderedDict()

    def clear_cache(self) -> None:
        """清空内存中的全部短期 Token 缓存。"""
        self._token_cache.clear()
        self._app_token_cache.clear()

    async def probe_gh_inventory(self, *, require_workflow_scope: bool = False) -> GhAuthInventory:
        """探测本机 `gh auth status` 全景（合并 stdout+stderr，容忍部分 host 失效）。"""
        env = build_isolated_gh_env(strip_token_env=False)
        try:
            res = await self._runner(["gh", "auth", "status"], env, self._timeout_sec)
        except FileNotFoundError:
            return GhAuthInventory(
                gh_installed=False,
                accounts=(),
                scope_checks=tuple(
                    GhScopeCheck(scope=s, required=(s in REQUIRED_BASE_SCOPES), present=False)
                    for s in (*REQUIRED_BASE_SCOPES, *OPTIONAL_ACTIONS_SCOPES)
                ),
                raw_warning="gh CLI is not installed on this host.",
            )
        except TimeoutError:
            return GhAuthInventory(
                gh_installed=True,
                accounts=(),
                raw_warning="gh auth status timed out.",
            )
        except OSError as exc:
            return GhAuthInventory(
                gh_installed=False,
                accounts=(),
                raw_warning=f"Failed to execute gh CLI: {exc}",
            )

        combined = "\n".join(part for part in (res.stdout_text, res.stderr_text) if part)
        return parse_gh_auth_status(combined, require_workflow_scope=require_workflow_scope)

    def _read_token_cache(self, key: tuple[str, str]) -> _TokenCacheEntry | None:
        entry = self._token_cache.get(key)
        if entry is None:
            return None
        if self._clock() >= entry.expires_at:
            self._token_cache.pop(key, None)
            return None
        self._token_cache.move_to_end(key)
        return entry

    def _write_token_cache(self, key: tuple[str, str], entry: _TokenCacheEntry) -> None:
        self._token_cache[key] = entry
        self._token_cache.move_to_end(key)
        while len(self._token_cache) > self._max_cache_entries:
            self._token_cache.popitem(last=False)

    async def get_gh_account_token(
        self,
        *,
        host: str = "github.com",
        user: str | None = None,
    ) -> str | None:
        """按 `(host, user)` 从本机 `gh` 获取隔离 Token（剥离 `GH_TOKEN`，绝不 `gh auth switch`）。"""
        norm_host = host.strip().lower() or "github.com"
        norm_user = (user or "").strip()
        cache_key = (norm_host, norm_user)

        cached = self._read_token_cache(cache_key)
        if cached is not None:
            return cached.token

        existing = self._inflight_tokens.get(cache_key)
        if existing is not None:
            return await asyncio.shield(existing)

        async def _fetch() -> str | None:
            argv = ["gh", "auth", "token", "--hostname", norm_host]
            if norm_user:
                argv.extend(["--user", norm_user])
            # 绑定特定账号或取 keyring Token 时先剥离 GH_TOKEN / GITHUB_TOKEN，防止覆盖项目级账号
            env = build_isolated_gh_env(strip_token_env=True)
            try:
                res = await self._runner(argv, env, self._timeout_sec)
            except (FileNotFoundError, TimeoutError, OSError) as exc:
                self._write_token_cache(
                    cache_key,
                    _TokenCacheEntry(
                        token=None,
                        expires_at=self._clock() + self._negative_ttl_sec,
                        error=type(exc).__name__,
                    ),
                )
                return None

            token = res.stdout_text.strip()
            if res.returncode != 0 or not token:
                self._write_token_cache(
                    cache_key,
                    _TokenCacheEntry(
                        token=None,
                        expires_at=self._clock() + self._negative_ttl_sec,
                        error=f"exit_{res.returncode}",
                    ),
                )
                return None

            self._write_token_cache(
                cache_key,
                _TokenCacheEntry(
                    token=token,
                    expires_at=self._clock() + self._positive_ttl_sec,
                ),
            )
            return token

        task = asyncio.create_task(_fetch(), name=f"gh-token:{norm_host}:{norm_user or 'default'}")
        self._inflight_tokens[cache_key] = task

        def _cleanup_inflight(finished: asyncio.Task[str | None]) -> None:
            if self._inflight_tokens.get(cache_key) is finished:
                self._inflight_tokens.pop(cache_key, None)
            if not finished.cancelled():
                _ = finished.exception()

        task.add_done_callback(_cleanup_inflight)
        return await asyncio.shield(task)

    def _write_app_token_cache(self, key: tuple[str, str, str], entry: _AppTokenCacheEntry) -> None:
        self._app_token_cache[key] = entry
        self._app_token_cache.move_to_end(key)
        while len(self._app_token_cache) > self._max_cache_entries:
            self._app_token_cache.popitem(last=False)

    async def get_github_app_installation_token(
        self,
        *,
        host: str,
        app_id: str,
        installation_id: str,
        private_key_pem: str,
    ) -> str:
        """签发并缓存 GitHub App 1 小时 Installation Token（严格校验 `host` 与正整数 `installation_id`）。"""
        norm_host = validate_github_host(host)
        clean_install_id = installation_id.strip()
        if not _POSITIVE_INT_ID_RE.fullmatch(clean_install_id):
            raise GitHubValidationError(
                f"Invalid GitHub App installation_id '{installation_id}'; must be a positive integer.",
                details={"installation_id": installation_id[:64]},
            )
        clean_app_id = app_id.strip()
        if not clean_app_id or any(ord(ch) <= 0x20 or ord(ch) == 0x7F for ch in clean_app_id):
            raise GitHubValidationError("Invalid GitHub App app_id.")

        cache_key = (norm_host, clean_app_id, clean_install_id)
        now_epoch = self._epoch_clock()
        cached = self._app_token_cache.get(cache_key)
        if cached is not None:
            if now_epoch < cached.expires_at_epoch - GITHUB_APP_REFRESH_MARGIN_SEC:
                self._app_token_cache.move_to_end(cache_key)
                return cached.token
            self._app_token_cache.pop(cache_key, None)

        jwt_token = sign_github_app_jwt(app_id=clean_app_id, private_key_pem=private_key_pem, now_epoch=int(now_epoch))
        api_base = build_github_api_base_url(norm_host)
        url = f"{api_base}/app/installations/{clean_install_id}/access_tokens"
        headers = {
            "Authorization": f"Bearer {jwt_token}",
            "Accept": "application/vnd.github+json",
            "X-GitHub-Api-Version": "2022-11-28",
        }
        async with httpx.AsyncClient(transport=self._transport, timeout=self._timeout_sec) as client:
            resp = await client.post(url, headers=headers)
        if resp.status_code >= 400:
            log.warning(
                "GitHub App 签发 Installation Token 失败",
                event_name="github_app_token_failed",
                host=norm_host,
                status_code=resp.status_code,
            )
            raise GitHubAuthError(
                f"GitHub App installation token exchange failed with HTTP {resp.status_code}.",
                details={"host": norm_host, "status_code": resp.status_code},
            )
        raw_payload: object = resp.json()
        if not isinstance(raw_payload, dict):
            raise GitHubAuthError("GitHub App installation token response missing token field.")
        payload = cast(dict[str, Any], raw_payload)
        raw_token = payload.get("token")
        if not isinstance(raw_token, str) or not raw_token:
            raise GitHubAuthError("GitHub App installation token response missing token field.")
        token = raw_token
        expires_epoch = now_epoch + 3600.0
        raw_exp = payload.get("expires_at")
        if isinstance(raw_exp, str) and raw_exp.strip():
            with contextlib.suppress(ValueError):
                exp_dt = datetime.fromisoformat(raw_exp.strip().replace("Z", "+00:00"))
                expires_epoch = exp_dt.astimezone(UTC).timestamp()

        self._write_app_token_cache(cache_key, _AppTokenCacheEntry(token=token, expires_at_epoch=expires_epoch))
        return token

    async def resolve_token(
        self,
        *,
        auth_mode: GitHubAuthMode,
        host: str = "github.com",
        account_binding: GitHubAccountBinding | None = None,
        secrets: SecretStore | None = None,
        secret_ref: str | None = None,
        app_id: str | None = None,
        installation_id: str | None = None,
    ) -> tuple[str, str]:
        """按认证模式解析 `(bearer_token, account_label)`，失败时抛出 `GitHubAuthError`。"""
        effective_host = account_binding.host if account_binding is not None else host
        effective_user = account_binding.user if account_binding is not None else None

        if auth_mode == "gh_cli":
            token = await self.get_gh_account_token(host=effective_host, user=effective_user)
            if not token:
                raise GitHubAuthError(
                    f"No active gh CLI token found for host '{effective_host}'"
                    + (f" and user '{effective_user}'." if effective_user else "."),
                    details={"host": effective_host, "auth_mode": "gh_cli"},
                )
            return token, effective_user or "gh-default"

        if auth_mode == "pat":
            if secrets is None or not secret_ref:
                raise GitHubAuthError("PAT mode requires a stored secret_ref in SecretStore.")
            token = await secrets.resolve(secret_ref)
            if not token or not token.strip():
                raise GitHubAuthError("Stored GitHub PAT secret could not be resolved.")
            return token.strip(), effective_user or "pat"

        if auth_mode == "github_app":
            if secrets is None or not secret_ref or not app_id or not installation_id:
                raise GitHubAuthError(
                    "GitHub App mode requires app_id, installation_id, and private key in SecretStore."
                )
            pem = await secrets.resolve(secret_ref)
            if not pem or not pem.strip():
                raise GitHubAuthError("Stored GitHub App private key could not be resolved.")
            token = await self.get_github_app_installation_token(
                host=effective_host,
                app_id=app_id,
                installation_id=installation_id,
                private_key_pem=pem,
            )
            return token, f"app:{app_id.strip()}"

        raise GitHubAuthError(f"Unsupported GitHub auth_mode: {auth_mode}")


__all__ = [
    "DEFAULT_GH_AUTH_TIMEOUT_SEC",
    "GITHUB_APP_JWT_TTL_SEC",
    "MIN_RSA_KEY_BITS",
    "OPTIONAL_ACTIONS_SCOPES",
    "REQUIRED_BASE_SCOPES",
    "TOKEN_CACHE_MAX_ENTRIES",
    "TOKEN_NEGATIVE_CACHE_TTL_SEC",
    "TOKEN_POSITIVE_CACHE_TTL_SEC",
    "GhAuthService",
    "GhCommandRunner",
    "build_isolated_gh_env",
    "parse_gh_auth_status",
    "parse_rsa_private_key_pem",
    "sign_github_app_jwt",
]
