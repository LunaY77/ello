# pyright: strict
"""轻量异步 Langfuse Scores 客户端（`POST /api/public/scores`）与安全 URL 脱敏工具。

直接复用 `httpx.AsyncClient`，零 `langfuse` SDK 依赖、零 `opentelemetry.sdk` 依赖。
"""

from __future__ import annotations

import os
from collections.abc import Mapping, Sequence
from types import TracebackType
from typing import Literal, Self, cast
from urllib.parse import urlsplit, urlunsplit

import httpx
from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello.core.logging import log
from ello.core.settings import LangfuseExporter
from ello.services.realtime.redaction import InMemorySecretRegistry, SecretRedactor, SecretRegistry

SCORES_API_PATH = "/api/public/scores"
DEFAULT_SCORES_TIMEOUT_SECONDS = 5.0
_MAX_ERROR_CHARS = 512

type ScoreDataType = Literal["NUMERIC", "BOOLEAN", "CATEGORICAL"]
type UserRating = Literal["up", "down"] | bool | float | int


class _MergedSecretRegistry:
    """将多个 `SecretRegistry` 与静态凭据合并为只读注册表。"""

    def __init__(self, registries: Sequence[SecretRegistry], literals: Sequence[str]) -> None:
        self._registries = tuple(registries)
        self._literals = tuple(item for item in literals if item)

    def get_secrets(self) -> tuple[str, ...]:
        collected: list[str] = list(self._literals)
        for registry in self._registries:
            collected.extend(registry.get_secrets())
        return tuple(collected)


def sanitize_langfuse_base_url(raw_url: str | None) -> str | None:
    """清洗 Langfuse 根地址：剥离 userinfo、查询串与片段，绝不泄露内嵌凭据。"""
    if not raw_url:
        return None
    stripped = raw_url.strip()
    if not stripped:
        return None
    parts = urlsplit(stripped)
    if not parts.scheme or not parts.hostname:
        return None
    host = parts.hostname
    if ":" in host and not host.startswith("["):
        host = f"[{host}]"
    netloc = f"{host}:{parts.port}" if parts.port is not None else host
    clean_path = parts.path.rstrip("/")
    return urlunsplit((parts.scheme, netloc, clean_path, "", ""))


def langfuse_trace_url_template(base_url: str | None) -> str | None:
    """基于脱敏后的 Langfuse 根地址构造 Trace 深链模板（`<base_url>/trace/{trace_id}`）。"""
    clean_base = sanitize_langfuse_base_url(base_url)
    if clean_base is None:
        return None
    return f"{clean_base}/trace/{{trace_id}}"


def infer_score_data_type(value: float | int | bool | str) -> ScoreDataType:
    """根据评分值类型自动推断 Langfuse Score `dataType`。"""
    if isinstance(value, bool):
        return "BOOLEAN"
    if isinstance(value, (int, float)):
        return "NUMERIC"
    return "CATEGORICAL"


class ScoreSubmission(BaseModel):
    """提交给 Langfuse `POST /api/public/scores` 的强类型评分载荷。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    trace_id: str = Field(min_length=1, max_length=128)
    name: str = Field(min_length=1, max_length=128)
    value: float | int | bool | str
    data_type: ScoreDataType | None = None
    observation_id: str | None = Field(default=None, min_length=1, max_length=128)
    comment: str | None = Field(default=None, max_length=4096)
    metadata: dict[str, JsonValue] = Field(default_factory=dict)
    score_id: str | None = Field(default=None, min_length=1, max_length=128)

    def resolved_data_type(self) -> ScoreDataType:
        """返回显式指定或按值类型自动推断的 `ScoreDataType`。"""
        return self.data_type if self.data_type is not None else infer_score_data_type(self.value)


class ScoreResult(BaseModel):
    """Langfuse Scores 上报结果；失败时静默降级并携带脱敏错误文案。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    delivered: bool
    status_code: int | None = None
    score_id: str | None = None
    error: str | None = None


def _normalize_score_value(value: float | int | bool | str, data_type: ScoreDataType) -> float | int | str:
    if data_type == "BOOLEAN":
        if isinstance(value, bool):
            return 1 if value else 0
        if isinstance(value, (int, float)):
            return 1 if value != 0 else 0
        return 1 if value.strip().lower() in ("1", "true", "yes", "up", "pass", "passed") else 0
    if data_type == "NUMERIC":
        if isinstance(value, bool):
            return 1.0 if value else 0.0
        if isinstance(value, (int, float)):
            return value
        return float(value)
    return str(value)


def _truncate_error(text: str) -> str:
    cleaned = text.strip()
    if len(cleaned) > _MAX_ERROR_CHARS:
        return cleaned[: _MAX_ERROR_CHARS - 3] + "..."
    return cleaned


class LangfuseScoresClient:
    """轻量异步 Langfuse Scores 客户端，封装 `POST /api/public/scores` 与故障安全降级。"""

    def __init__(
        self,
        *,
        base_url: str,
        public_key: str,
        secret_key: str,
        timeout: float = DEFAULT_SCORES_TIMEOUT_SECONDS,
        transport: httpx.AsyncBaseTransport | None = None,
        redactor: SecretRedactor | None = None,
    ) -> None:
        clean_base = sanitize_langfuse_base_url(base_url)
        if clean_base is None:
            raise ValueError("base_url must be a valid HTTP/HTTPS URL")
        if not public_key.strip():
            raise ValueError("public_key must not be empty")
        if not secret_key.strip():
            raise ValueError("secret_key must not be empty")
        if timeout <= 0:
            raise ValueError("timeout must be > 0")

        self._base_url = clean_base
        self._redactor = _build_scores_redactor(redactor, public_key=public_key, secret_key=secret_key)
        self._client = httpx.AsyncClient(
            base_url=clean_base,
            auth=httpx.BasicAuth(public_key, secret_key),
            timeout=timeout,
            transport=transport,
        )
        self._closed = False

    @classmethod
    def from_settings(
        cls,
        settings: LangfuseExporter,
        *,
        environ: Mapping[str, str] = os.environ,
        timeout: float = DEFAULT_SCORES_TIMEOUT_SECONDS,
        transport: httpx.AsyncBaseTransport | None = None,
        redactor: SecretRedactor | None = None,
    ) -> LangfuseScoresClient | None:
        """按 `[tracing.langfuse]` 配置与环境变量构造客户端；缺少密钥环境变量时返回 None。"""
        secret = environ.get(settings.secret_key_env, "").strip()
        if not secret:
            return None
        return cls(
            base_url=str(settings.base_url),
            public_key=settings.public_key,
            secret_key=secret,
            timeout=timeout,
            transport=transport,
            redactor=redactor,
        )

    @property
    def base_url(self) -> str:
        """脱敏后的 Langfuse 根地址。"""
        return self._base_url

    @property
    def closed(self) -> bool:
        """底层 HTTP 客户端是否已关闭。"""
        return self._closed

    async def submit_score(self, score: ScoreSubmission) -> ScoreResult:
        """向 Langfuse 提交单条评分；comment/metadata 全量脱敏，网络或 HTTP 错误降级不抛异常。"""
        if self._closed:
            return ScoreResult(delivered=False, error="LangfuseScoresClient is closed")

        payload = self._build_payload(score)
        try:
            response = await self._client.post(SCORES_API_PATH, json=payload)
        except (httpx.HTTPError, OSError, ValueError) as exc:
            safe_err = _truncate_error(self._redactor.redact_text(f"{type(exc).__name__}: {exc}"))
            log.warning(
                "Langfuse 评分提交失败",
                event_name="tracing_langfuse_score_submit_failed",
                trace_id=score.trace_id,
                score_name=score.name,
                error=safe_err,
            )
            return ScoreResult(delivered=False, error=safe_err)

        return self._handle_response(score, response)

    async def submit_user_feedback(
        self,
        *,
        trace_id: str,
        rating: UserRating,
        comment: str | None = None,
        run_id: str | None = None,
        message_id: str | None = None,
        observation_id: str | None = None,
        metadata: Mapping[str, JsonValue] | None = None,
        score_id: str | None = None,
    ) -> ScoreResult:
        """上报用户对消息或 Run 的点赞/点踩或数值评分。"""
        value, data_type = _parse_user_rating(rating)
        merged_meta: dict[str, JsonValue] = dict(metadata) if metadata else {}
        merged_meta["source"] = "user_feedback"
        if run_id:
            merged_meta["run_id"] = run_id
        if message_id:
            merged_meta["message_id"] = message_id
        submission = ScoreSubmission(
            trace_id=trace_id,
            name="user_feedback",
            value=value,
            data_type=data_type,
            observation_id=observation_id,
            comment=comment,
            metadata=merged_meta,
            score_id=score_id,
        )
        return await self.submit_score(submission)

    async def submit_verifier_score(
        self,
        *,
        trace_id: str,
        passed: bool,
        score: float | None = None,
        verdict: str | None = None,
        verifier_name: str = "verifier",
        comment: str | None = None,
        observation_id: str | None = None,
        run_id: str | None = None,
        swarm_id: str | None = None,
        metadata: Mapping[str, JsonValue] | None = None,
        score_id: str | None = None,
    ) -> ScoreResult:
        """上报 Swarm `verifier` 验收结论与评测得分，绑定到对应 `trace_id`/`observation_id`。"""
        merged_meta: dict[str, JsonValue] = dict(metadata) if metadata else {}
        merged_meta["source"] = "swarm_verifier"
        merged_meta["verifier"] = verifier_name
        merged_meta["passed"] = passed
        if verdict:
            merged_meta["verdict"] = verdict
        if run_id:
            merged_meta["run_id"] = run_id
        if swarm_id:
            merged_meta["swarm_id"] = swarm_id

        if score is not None:
            submission = ScoreSubmission(
                trace_id=trace_id,
                name="verifier_score",
                value=float(score),
                data_type="NUMERIC",
                observation_id=observation_id,
                comment=comment,
                metadata=merged_meta,
                score_id=score_id,
            )
        else:
            submission = ScoreSubmission(
                trace_id=trace_id,
                name="verifier_verdict",
                value=passed,
                data_type="BOOLEAN",
                observation_id=observation_id,
                comment=comment,
                metadata=merged_meta,
                score_id=score_id,
            )
        return await self.submit_score(submission)

    async def aclose(self) -> None:
        """关闭底层异步 HTTP 客户端（幂等）。"""
        if self._closed:
            return
        self._closed = True
        await self._client.aclose()

    async def __aenter__(self) -> Self:
        return self

    async def __aexit__(
        self,
        exc_type: type[BaseException] | None,
        exc: BaseException | None,
        traceback: TracebackType | None,
    ) -> None:
        await self.aclose()

    def _build_payload(self, score: ScoreSubmission) -> dict[str, JsonValue]:
        data_type = score.resolved_data_type()
        payload: dict[str, JsonValue] = {
            "traceId": score.trace_id,
            "name": self._redactor.redact_text(score.name),
            "value": _normalize_score_value(score.value, data_type),
            "dataType": data_type,
        }
        if score.observation_id is not None:
            payload["observationId"] = score.observation_id
        if score.score_id is not None:
            payload["id"] = score.score_id
        if score.comment is not None:
            payload["comment"] = self._redactor.redact_text(score.comment)
        if score.metadata:
            payload["metadata"] = self._redactor.redact_value(score.metadata)
        return payload

    def _handle_response(self, score: ScoreSubmission, response: httpx.Response) -> ScoreResult:
        if 200 <= response.status_code < 300:
            returned_id = _extract_score_id(response) or score.score_id
            return ScoreResult(delivered=True, status_code=response.status_code, score_id=returned_id)

        body_preview = _truncate_error(self._redactor.redact_text(response.text))
        safe_err = f"HTTP {response.status_code}" + (f": {body_preview}" if body_preview else "")
        log.warning(
            "Langfuse 拒绝了评分上报请求",
            event_name="tracing_langfuse_score_rejected",
            trace_id=score.trace_id,
            score_name=score.name,
            status_code=response.status_code,
            error=safe_err,
        )
        return ScoreResult(delivered=False, status_code=response.status_code, error=safe_err)


def _parse_user_rating(rating: UserRating) -> tuple[float | int | bool, ScoreDataType]:
    if isinstance(rating, bool):
        return rating, "BOOLEAN"
    if isinstance(rating, str):
        normalized = rating.strip().lower()
        if normalized == "up":
            return True, "BOOLEAN"
        if normalized == "down":
            return False, "BOOLEAN"
        raise ValueError(f"Unsupported user rating: {rating!r}")
    return float(rating), "NUMERIC"


def _extract_score_id(response: httpx.Response) -> str | None:
    try:
        parsed: object = response.json()
    except ValueError:
        return None
    if isinstance(parsed, Mapping):
        raw_id = cast(Mapping[str, object], parsed).get("id")
        if isinstance(raw_id, str) and raw_id:
            return raw_id
    return None


def _build_scores_redactor(
    redactor: SecretRedactor | None,
    *,
    public_key: str,
    secret_key: str,
) -> SecretRedactor:
    registries: list[SecretRegistry] = []
    if redactor is not None and redactor.registry is not None:
        registries.append(redactor.registry)
    if not registries:
        return SecretRedactor(InMemorySecretRegistry([secret_key, public_key]))
    return SecretRedactor(_MergedSecretRegistry(registries, [secret_key, public_key]))


__all__ = [
    "DEFAULT_SCORES_TIMEOUT_SECONDS",
    "SCORES_API_PATH",
    "LangfuseScoresClient",
    "ScoreDataType",
    "ScoreResult",
    "ScoreSubmission",
    "UserRating",
    "infer_score_data_type",
    "langfuse_trace_url_template",
    "sanitize_langfuse_base_url",
]
