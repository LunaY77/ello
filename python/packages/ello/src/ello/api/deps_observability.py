# pyright: strict
"""可观测性、脱敏与可选降级资源的 FastAPI 依赖解析器（全部经 `app.state.runtime` 派生）。"""

from __future__ import annotations

import os
from collections.abc import Callable, Mapping
from typing import Annotated

from fastapi import Depends, Request

from ello.api.auth import get_runtime_or_none
from ello.api.runtime_protocol import RuntimeProtocol, RunTraceResolver, ScoreAuditSink
from ello.core.database import Database
from ello.core.settings import TracingConfig
from ello.observability.audit import RunScoreAuditStore
from ello.services.harness import HarnessRegistry
from ello.services.host_bridge import HostBridge
from ello.services.realtime import RealtimeHub
from ello.services.realtime.redaction import SecretRedactor
from ello.services.workspace.ports import PortScanner
from ello.tracing.health import TracingExportHealth, get_process_export_health
from ello.tracing.scores import LangfuseScoresClient


def from_runtime_optional[T](
    selector: Callable[[RuntimeProtocol], T | None],
) -> Callable[[Request], T | None]:
    """构造可选运行时字段提取器；仅在允许降级的健康/观测端点中返回 None，绝不读取散装 app.state。"""

    def _extract(request: Request) -> T | None:
        runtime = get_runtime_or_none(request)
        return selector(runtime) if runtime is not None else None

    return _extract


get_optional_database = from_runtime_optional(lambda rt: rt.resources.database)
get_optional_realtime_hub = from_runtime_optional(lambda rt: rt.resources.realtime_hub)
get_optional_harness_registry = from_runtime_optional(lambda rt: rt.registries.harness_registry)
get_optional_port_scanner = from_runtime_optional(lambda rt: rt.modules.port_scanner)
get_optional_host_bridge = from_runtime_optional(lambda rt: rt.registries.host_bridge)
get_langfuse_scores_client = from_runtime_optional(lambda rt: rt.resources.langfuse_scores_client)
get_score_audit_sink = from_runtime_optional(lambda rt: rt.score_audit_sink)
get_secret_redactor = from_runtime_optional(lambda rt: rt.resources.redactor)


def get_tracing_config(request: Request) -> TracingConfig:
    """取得脱敏可观测性配置（无运行时降级返回默认关闭态配置）。"""
    runtime = get_runtime_or_none(request)
    return runtime.settings.tracing if runtime is not None else TracingConfig()


def get_tracing_export_health(request: Request) -> TracingExportHealth:
    """取得进程级 Trace 导出健康计数。"""
    runtime = get_runtime_or_none(request)
    return runtime.resources.tracing_export_health if runtime is not None else get_process_export_health()


def get_score_audit_store(request: Request) -> RunScoreAuditStore:
    """取得本地 Run 评分审计事件缓冲区。"""
    runtime = get_runtime_or_none(request)
    if runtime is None:
        raise RuntimeError("AppRuntime is not configured on app.state.runtime.")
    return runtime.resources.score_audit_store


def get_run_trace_resolver(request: Request) -> RunTraceResolver | None:
    """取得可选的 Run -> Trace ID 解析回调。"""
    runtime = get_runtime_or_none(request)
    return runtime.resolve_run_trace_id if runtime is not None else None


def get_observability_env(request: Request) -> Mapping[str, str]:
    """取得用于脱敏与 Langfuse 凭据读取的环境变量映射。"""
    runtime = get_runtime_or_none(request)
    return runtime.environ if runtime is not None else os.environ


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
    "from_runtime_optional",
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
