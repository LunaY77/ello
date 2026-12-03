# pyright: strict
"""可观测性、脱敏与可选降级资源的 FastAPI 依赖解析器（供 ``ello.api.deps`` 汇聚导出）。"""

from __future__ import annotations

import os
from collections.abc import Awaitable, Callable, Mapping
from typing import Annotated, cast

from fastapi import Depends, Request

from ello.api.auth import get_runtime_or_none
from ello.core.database import Database
from ello.core.runtime import AppRuntime
from ello.core.settings import TracingConfig
from ello.observability.audit import RunScoreAuditStore
from ello.schemas.observability import RunScoreAuditEvent
from ello.services.harness import HarnessRegistry
from ello.services.host_bridge import HostBridge
from ello.services.realtime import RealtimeHub
from ello.services.realtime.redaction import SecretRedactor
from ello.services.workspace.ports import PortScanner
from ello.tracing.health import TracingExportHealth, get_process_export_health
from ello.tracing.scores import LangfuseScoresClient

type RunTraceResolver = Callable[[str], str | None] | Callable[[str], Awaitable[str | None]]
type ScoreAuditSink = Callable[[RunScoreAuditEvent], None] | Callable[[RunScoreAuditEvent], Awaitable[None]]


def _resolve_optional[T](
    request: Request,
    attr: str,
    kind: type[T],
    pick: Callable[[AppRuntime], T | None],
) -> T | None:
    runtime = get_runtime_or_none(request)
    if runtime is not None:
        return pick(runtime)
    direct = getattr(request.app.state, attr, None)
    return direct if isinstance(direct, kind) else None


def get_optional_database(request: Request) -> Database | None:
    """取得可选的异步数据库引擎（供健康检查降级）。"""
    runtime = get_runtime_or_none(request)
    if runtime is not None:
        return runtime.resources.database
    for attr in ("database", "db"):
        direct = getattr(request.app.state, attr, None)
        if isinstance(direct, Database):
            return direct
    return None


def get_optional_realtime_hub(request: Request) -> RealtimeHub | None:
    """取得可选的实时事件总线中心。"""
    return _resolve_optional(request, "realtime_hub", RealtimeHub, lambda rt: rt.resources.realtime_hub)


def get_optional_harness_registry(request: Request) -> HarnessRegistry | None:
    """取得可选的执行 Harness 注册表（供首屏摘要降级）。"""
    return _resolve_optional(request, "harness_registry", HarnessRegistry, lambda rt: rt.registries.harness_registry)


def get_optional_port_scanner(request: Request) -> PortScanner | None:
    """取得可选的终端端口扫描服务（用于创建/删除终端后失效缓存）。"""
    return _resolve_optional(request, "port_scanner", PortScanner, lambda rt: rt.modules.port_scanner)


def get_optional_host_bridge(request: Request) -> HostBridge | None:
    """取得可选的桌面宿主执行桥接器（供健康检查探测在线态）。"""
    return _resolve_optional(request, "host_bridge", HostBridge, lambda rt: rt.registries.host_bridge)


def get_tracing_config(request: Request) -> TracingConfig:
    """取得脱敏可观测性配置。"""
    found = _resolve_optional(request, "tracing_config", TracingConfig, lambda rt: rt.settings.tracing)
    return found if found is not None else TracingConfig()


def get_tracing_export_health(request: Request) -> TracingExportHealth:
    """取得进程级 Trace 导出健康计数。"""
    found = _resolve_optional(
        request, "tracing_export_health", TracingExportHealth, lambda rt: rt.resources.tracing_export_health
    )
    return found if found is not None else get_process_export_health()


def get_langfuse_scores_client(request: Request) -> LangfuseScoresClient | None:
    """取得可选的 Langfuse Scores 上报客户端。"""
    return _resolve_optional(
        request, "langfuse_scores_client", LangfuseScoresClient, lambda rt: rt.resources.langfuse_scores_client
    )


def get_score_audit_store(request: Request) -> RunScoreAuditStore:
    """取得本地 Run 评分审计事件缓冲区。"""
    existing = _resolve_optional(
        request, "score_audit_store", RunScoreAuditStore, lambda rt: rt.resources.score_audit_store
    )
    if existing is not None:
        return existing
    created = RunScoreAuditStore()
    request.app.state.score_audit_store = created
    return created


def get_run_trace_resolver(request: Request) -> RunTraceResolver | None:
    """取得可选的 Run -> Trace ID 解析回调。"""
    runtime = get_runtime_or_none(request)
    if runtime is not None:
        return runtime.resolve_run_trace_id
    direct = getattr(request.app.state, "run_trace_resolver", None)
    return cast(RunTraceResolver, direct) if callable(direct) else None


def get_score_audit_sink(request: Request) -> ScoreAuditSink | None:
    """取得可选的本地评分审计事件外发回调。"""
    direct = getattr(request.app.state, "score_audit_sink", None)
    return cast(ScoreAuditSink, direct) if callable(direct) else None


def get_secret_redactor(request: Request) -> SecretRedactor | None:
    """取得可选的敏感信息脱敏器。"""
    return _resolve_optional(request, "redactor", SecretRedactor, lambda rt: rt.resources.redactor)


def get_observability_env(request: Request) -> Mapping[str, str]:
    """取得用于脱敏与 Langfuse 凭据读取的环境变量映射。"""
    direct = getattr(request.app.state, "observability_environ", None)
    if isinstance(direct, Mapping):
        return cast(Mapping[str, str], direct)
    return os.environ


OptionalDatabaseDep = Annotated[Database | None, Depends(get_optional_database)]
OptionalRealtimeHubDep = Annotated[RealtimeHub | None, Depends(get_optional_realtime_hub)]
OptionalHarnessRegistryDep = Annotated[HarnessRegistry | None, Depends(get_optional_harness_registry)]
OptionalPortScannerDep = Annotated[PortScanner | None, Depends(get_optional_port_scanner)]
OptionalHostBridgeDep = Annotated[HostBridge | None, Depends(get_optional_host_bridge)]
TracingConfigDep = Annotated[TracingConfig, Depends(get_tracing_config)]
TracingExportHealthDep = Annotated[TracingExportHealth, Depends(get_tracing_export_health)]
LangfuseScoresClientDep = Annotated[LangfuseScoresClient | None, Depends(get_langfuse_scores_client)]
ScoreAuditStoreDep = Annotated[RunScoreAuditStore, Depends(get_score_audit_store)]
RunTraceResolverDep = Annotated[RunTraceResolver | None, Depends(get_run_trace_resolver)]
ScoreAuditSinkDep = Annotated[ScoreAuditSink | None, Depends(get_score_audit_sink)]
SecretRedactorDep = Annotated[SecretRedactor | None, Depends(get_secret_redactor)]
ObservabilityEnvDep = Annotated[Mapping[str, str], Depends(get_observability_env)]

__all__ = [
    "LangfuseScoresClientDep",
    "ObservabilityEnvDep",
    "OptionalDatabaseDep",
    "OptionalHarnessRegistryDep",
    "OptionalHostBridgeDep",
    "OptionalPortScannerDep",
    "OptionalRealtimeHubDep",
    "RunTraceResolver",
    "RunTraceResolverDep",
    "ScoreAuditSink",
    "ScoreAuditSinkDep",
    "ScoreAuditStoreDep",
    "SecretRedactorDep",
    "TracingConfigDep",
    "TracingExportHealthDep",
    "get_langfuse_scores_client",
    "get_observability_env",
    "get_optional_database",
    "get_optional_harness_registry",
    "get_optional_host_bridge",
    "get_optional_port_scanner",
    "get_optional_realtime_hub",
    "get_run_trace_resolver",
    "get_score_audit_sink",
    "get_score_audit_store",
    "get_secret_redactor",
    "get_tracing_config",
    "get_tracing_export_health",
]
