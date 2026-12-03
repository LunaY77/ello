# pyright: strict
"""可观测性控制面 HTTP 路由（`/v1/observability/status`、`/v1/runs/{run_id}/score`）。

本模块不导入 `opentelemetry.sdk`，可在 `[tracing] exporter = "none"` 时零开销加载。
"""

from __future__ import annotations

from collections.abc import Awaitable, Mapping
from datetime import UTC, datetime
from typing import Annotated
from uuid import uuid4

from fastapi import APIRouter, Depends, Path
from pydantic import JsonValue

from ello.api.deps import (
    LangfuseScoresClientDep,
    ObservabilityEnvDep,
    RunTraceResolver,
    RunTraceResolverDep,
    ScoreAuditSink,
    ScoreAuditSinkDep,
    ScoreAuditStoreDep,
    SecretRedactorDep,
    TracingConfigDep,
    TracingExportHealthDep,
    require_auth,
)
from ello.core.logging import log
from ello.core.settings import TracingConfig
from ello.observability.audit import RunScoreAuditStore
from ello.schemas.observability import (
    ExportHealthView,
    ObservabilityStatusResponse,
    RunScoreAuditEvent,
    RunScoreRequest,
    RunScoreResponse,
)
from ello.services.realtime.redaction import InMemorySecretRegistry, SecretRedactor
from ello.tracing.context import is_valid_trace_id, trace_identity
from ello.tracing.health import TracingExportHealthSnapshot
from ello.tracing.scores import (
    LangfuseScoresClient,
    ScoreResult,
    ScoreSubmission,
    infer_score_data_type,
    langfuse_trace_url_template,
    sanitize_langfuse_base_url,
)

_SENSITIVE_ENV_VARS: tuple[str, ...] = (
    "LANGFUSE_SECRET_KEY",
    "LANGFUSE_PUBLIC_KEY",
    "ELLO_RUN_TOKEN",
    "ELLO_API_TOKEN",
)


def _utc_now_iso() -> str:
    return datetime.now(UTC).isoformat().replace("+00:00", "Z")


def _build_api_redactor(
    config: TracingConfig,
    *,
    base_redactor: SecretRedactor | None,
    environ: Mapping[str, str],
) -> SecretRedactor:
    secrets: list[str] = []
    if base_redactor is not None and base_redactor.registry is not None:
        secrets.extend(base_redactor.registry.get_secrets())
    for env_key in _SENSITIVE_ENV_VARS:
        val = environ.get(env_key, "")
        if val:
            secrets.append(val)
    if config.langfuse is not None:
        secrets.append(config.langfuse.public_key)
        lf_secret = environ.get(config.langfuse.secret_key_env, "")
        if lf_secret:
            secrets.append(lf_secret)
    return SecretRedactor(InMemorySecretRegistry(secrets))


def _snapshot_to_view(snapshot: TracingExportHealthSnapshot, redactor: SecretRedactor) -> ExportHealthView:
    safe_error = redactor.redact_text(snapshot.last_error) if snapshot.last_error else None
    return ExportHealthView(
        exported_spans=snapshot.exported_spans,
        failed_exports=snapshot.failed_exports,
        dropped_spans=snapshot.dropped_spans,
        last_error=safe_error,
        last_export_at=snapshot.last_export_at,
        last_error_at=snapshot.last_error_at,
    )


async def _resolve_trace_id_for_run(
    run_id: str,
    explicit_trace_id: str | None,
    resolver: RunTraceResolver | None,
) -> str:
    if explicit_trace_id:
        return explicit_trace_id
    if resolver is not None:
        resolved = resolver(run_id)
        if isinstance(resolved, Awaitable):
            resolved = await resolved
        if isinstance(resolved, str) and resolved:
            return resolved
    if is_valid_trace_id(run_id):
        return run_id
    active = trace_identity()
    if active is not None:
        return active[0]
    return run_id


async def _forward_score_to_langfuse(
    config: TracingConfig,
    submission: ScoreSubmission,
    *,
    scores_client: LangfuseScoresClient | None,
    redactor: SecretRedactor,
    environ: Mapping[str, str],
) -> ScoreResult | None:
    if scores_client is not None:
        return await scores_client.submit_score(submission)
    if config.exporter != "langfuse" or config.langfuse is None:
        return None
    ephemeral = LangfuseScoresClient.from_settings(config.langfuse, environ=environ, redactor=redactor)
    if ephemeral is None:
        return None
    async with ephemeral as client:
        return await client.submit_score(submission)


async def _record_audit_event(
    audit_store: RunScoreAuditStore,
    audit_sink: ScoreAuditSink | None,
    event: RunScoreAuditEvent,
) -> None:
    audit_store.append(event)
    if audit_sink is not None:
        maybe_coro = audit_sink(event)
        if isinstance(maybe_coro, Awaitable):
            await maybe_coro
    log.info(
        "已记录本地 Run 评分审计事件",
        event_name="run_score_recorded",
        score_id=event.score_id,
        run_id=event.run_id,
        trace_id=event.trace_id,
        name=event.name,
        source=event.source,
    )


router = APIRouter(tags=["observability"], dependencies=[Depends(require_auth)])


@router.get("/observability/status", response_model=ObservabilityStatusResponse)
async def get_observability_status(
    config: TracingConfigDep,
    health: TracingExportHealthDep,
    base_redactor: SecretRedactorDep,
    environ: ObservabilityEnvDep,
) -> ObservabilityStatusResponse:
    """返回当前 tracing 导出器、脱敏后的 Langfuse 地址、Trace 深链模板与本进程导出健康计数。"""
    active_redactor = _build_api_redactor(config, base_redactor=base_redactor, environ=environ)
    raw_base = str(config.langfuse.base_url) if config.langfuse is not None else None
    sanitized_base = sanitize_langfuse_base_url(raw_base)
    if sanitized_base is not None:
        sanitized_base = active_redactor.redact_text(sanitized_base)
    deep_link_template = langfuse_trace_url_template(sanitized_base)
    langfuse_configured = config.exporter == "langfuse" and config.langfuse is not None

    return ObservabilityStatusResponse(
        exporter=config.exporter,
        content_policy=config.content,
        langfuse_configured=langfuse_configured,
        langfuse_base_url=sanitized_base,
        trace_url_template=deep_link_template,
        export_health=_snapshot_to_view(health.snapshot(), active_redactor),
    )


@router.post("/runs/{run_id}/score", response_model=RunScoreResponse)
async def create_run_score(
    run_id: Annotated[str, Path(min_length=1, max_length=128)],
    body: RunScoreRequest,
    config: TracingConfigDep,
    audit_store: ScoreAuditStoreDep,
    scores_client: LangfuseScoresClientDep,
    run_trace_resolver: RunTraceResolverDep,
    audit_sink: ScoreAuditSinkDep,
    base_redactor: SecretRedactorDep,
    environ: ObservabilityEnvDep,
) -> RunScoreResponse:
    """记录本地 Run 评分审计事件，并在配置 Langfuse 时异步上报至 `POST /api/public/scores`。"""
    active_redactor = _build_api_redactor(config, base_redactor=base_redactor, environ=environ)
    trace_id = await _resolve_trace_id_for_run(run_id, body.trace_id, run_trace_resolver)
    data_type = body.data_type if body.data_type is not None else infer_score_data_type(body.value)
    score_id = f"score_{uuid4().hex}"
    safe_name = active_redactor.redact_text(body.name)
    safe_comment = active_redactor.redact_text(body.comment) if body.comment is not None else None
    raw_meta: dict[str, JsonValue] = {**body.metadata, "run_id": run_id, "source": body.source}
    safe_meta = active_redactor.redact_value(raw_meta)
    safe_value: float | int | bool | str = (
        active_redactor.redact_text(body.value) if isinstance(body.value, str) else body.value
    )

    audit_event = RunScoreAuditEvent(
        score_id=score_id,
        run_id=run_id,
        trace_id=trace_id,
        observation_id=body.observation_id,
        name=safe_name,
        value=safe_value,
        data_type=data_type,
        source=body.source,
        comment=safe_comment,
        metadata=safe_meta,
        recorded_at=_utc_now_iso(),
    )
    await _record_audit_event(audit_store, audit_sink, audit_event)

    submission = ScoreSubmission(
        trace_id=trace_id,
        name=safe_name,
        value=safe_value,
        data_type=data_type,
        observation_id=body.observation_id,
        comment=safe_comment,
        metadata=safe_meta,
        score_id=score_id,
    )
    forward_result = await _forward_score_to_langfuse(
        config,
        submission,
        scores_client=scores_client,
        redactor=active_redactor,
        environ=environ,
    )
    safe_forward_error = (
        active_redactor.redact_text(forward_result.error)
        if (forward_result is not None and forward_result.error)
        else None
    )
    return RunScoreResponse(
        score_id=forward_result.score_id if (forward_result and forward_result.score_id) else score_id,
        run_id=run_id,
        trace_id=trace_id,
        name=safe_name,
        data_type=data_type,
        recorded_locally=True,
        langfuse_forwarded=bool(forward_result and forward_result.delivered),
        langfuse_error=safe_forward_error,
    )


__all__ = ["router"]
