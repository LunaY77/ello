# pyright: strict
"""多 Harness 能力探测、Antigravity Google 登录流、熔断器复位与实时额度路由（`/v1/harnesses/*`）。"""

from __future__ import annotations

from typing import Annotated

from fastapi import APIRouter, Body, Depends, Query

from ello.api.deps import HarnessRegistryDep, RealtimeHubDep, require_auth
from ello.api.errors import ErrorResponse
from ello.core.errors import InvalidRequestError, ServiceUnavailableError
from ello.schemas.harnesses import (
    AgyAuthCancelRequest,
    AgyAuthCompleteRequest,
    AgyAuthFlowStatus,
    AgyAuthLoginRequest,
    AgyAuthStatusResponse,
    AgyQuotaSnapshot,
    HarnessListResponse,
    HarnessProbeRequest,
)
from ello.services.harness import AgyHarness, HarnessId, HarnessProbeResult

router = APIRouter(prefix="/harnesses", tags=["harnesses"], dependencies=[Depends(require_auth)])


def _resolve_agy_harness(registry: HarnessRegistryDep, hub: RealtimeHubDep) -> AgyHarness:
    adapter = registry.get("agy")
    if not isinstance(adapter, AgyHarness):
        raise ServiceUnavailableError("Antigravity (agy) harness adapter is not available.")
    adapter.bind_realtime_hub(hub)
    return adapter


@router.get(
    "",
    response_model=HarnessListResponse,
    responses={404: {"model": ErrorResponse}, 503: {"model": ErrorResponse}},
)
async def list_harnesses(
    registry: HarnessRegistryDep,
    hub: RealtimeHubDep,
    harness_id: Annotated[HarnessId | None, Query()] = None,
    refresh: Annotated[bool, Query()] = False,
) -> HarnessListResponse:
    """返回四大 Harness 安装态、CLI 版本、能力矩阵、每模型动态 Schema、Provider 命令与熔断健康度。"""
    if "agy" in registry.registered_ids():
        adapter = registry.get("agy")
        if isinstance(adapter, AgyHarness):
            adapter.bind_realtime_hub(hub)
            if refresh:
                adapter.invalidate_probe_cache()
    if harness_id is not None:
        result = await registry.probe_one(harness_id, force=refresh)
        return HarnessListResponse(items=[result])
    results = await registry.probe_all(force=refresh)
    return HarnessListResponse(items=list(results))


@router.post(
    "/probe",
    response_model=HarnessListResponse,
    responses={404: {"model": ErrorResponse}, 503: {"model": ErrorResponse}},
)
async def probe_harnesses(
    registry: HarnessRegistryDep,
    hub: RealtimeHubDep,
    payload: Annotated[HarnessProbeRequest | None, Body()] = None,
) -> HarnessListResponse:
    """强制刷新指定（或全部）Harness 的本地 CLI 版本、模型能力与熔断健康态探测缓存。"""
    target_ids = payload.harness_ids if payload is not None else None
    if (target_ids is None or "agy" in target_ids) and "agy" in registry.registered_ids():
        adapter = registry.get("agy")
        if isinstance(adapter, AgyHarness):
            adapter.bind_realtime_hub(hub)
            adapter.invalidate_probe_cache()
    results = await registry.probe_all(harness_ids=target_ids, force=True)
    return HarnessListResponse(items=list(results))


@router.post(
    "/agy/auth/login",
    response_model=AgyAuthFlowStatus,
    responses={400: {"model": ErrorResponse}, 503: {"model": ErrorResponse}},
)
async def start_agy_auth_login(
    registry: HarnessRegistryDep,
    hub: RealtimeHubDep,
    payload: Annotated[AgyAuthLoginRequest | None, Body()] = None,
) -> AgyAuthFlowStatus:
    """启动官方 `agy acp --login` 客户端内 Google 登录流并返回当前状态与授权链接。"""
    agy = _resolve_agy_harness(registry, hub)
    intent = payload.intent if payload is not None else "sign_in"
    return await agy.sign_in_manager.start(intent=intent)


@router.get(
    "/agy/auth/status",
    response_model=AgyAuthStatusResponse,
    responses={503: {"model": ErrorResponse}},
)
async def get_agy_auth_status(
    registry: HarnessRegistryDep,
    hub: RealtimeHubDep,
) -> AgyAuthStatusResponse:
    """查询 Antigravity 当前登录态、认证模式及进行中的登录流状态。"""
    agy = _resolve_agy_harness(registry, hub)
    return await agy.get_auth_status()


@router.post(
    "/agy/auth/complete",
    response_model=AgyAuthFlowStatus,
    responses={400: {"model": ErrorResponse}, 503: {"model": ErrorResponse}},
)
async def complete_agy_auth_login(
    registry: HarnessRegistryDep,
    hub: RealtimeHubDep,
    payload: AgyAuthCompleteRequest,
) -> AgyAuthFlowStatus:
    """校验并回填浏览器 Google OAuth 授权码或回调链接至 `agy acp --login` 子进程 stdin。"""
    agy = _resolve_agy_harness(registry, hub)
    try:
        return await agy.sign_in_manager.complete(payload.flow_id, payload.code_or_url)
    except ValueError as exc:
        raise InvalidRequestError(str(exc)) from exc


@router.post(
    "/agy/auth/cancel",
    response_model=AgyAuthFlowStatus | None,
    responses={503: {"model": ErrorResponse}},
)
async def cancel_agy_auth_login(
    registry: HarnessRegistryDep,
    hub: RealtimeHubDep,
    payload: AgyAuthCancelRequest,
) -> AgyAuthFlowStatus | None:
    """取消当前 `agy acp --login` 登录流并终止子进程。"""
    agy = _resolve_agy_harness(registry, hub)
    return await agy.sign_in_manager.cancel(payload.flow_id)


@router.post(
    "/agy/circuit-breaker/reset",
    response_model=HarnessProbeResult,
    responses={503: {"model": ErrorResponse}},
)
async def reset_agy_circuit_breaker(
    registry: HarnessRegistryDep,
    hub: RealtimeHubDep,
) -> HarnessProbeResult:
    """显式复位 `AgyCircuitBreaker` 并立即执行一次强制重新探测。"""
    agy = _resolve_agy_harness(registry, hub)
    agy.circuit_breaker.reset()
    agy.invalidate_probe_cache()
    return await registry.probe_one("agy", force=True)


@router.get(
    "/agy/quota",
    response_model=AgyQuotaSnapshot,
    responses={503: {"model": ErrorResponse}},
)
async def get_agy_quota(
    registry: HarnessRegistryDep,
    hub: RealtimeHubDep,
) -> AgyQuotaSnapshot:
    """返回 Antigravity 实时额度快照（首次调用时懒启动后台轮询并在无缓存时执行一次抓取）。"""
    agy = _resolve_agy_harness(registry, hub)
    agy.quota_poller.ensure_started()
    snap = agy.quota_poller.snapshot()
    if snap.fetched_at is None and snap.status == "unavailable":
        return await agy.quota_poller.refresh(force=False)
    return snap


@router.post(
    "/agy/quota/refresh",
    response_model=AgyQuotaSnapshot,
    responses={503: {"model": ErrorResponse}},
)
async def refresh_agy_quota(
    registry: HarnessRegistryDep,
    hub: RealtimeHubDep,
) -> AgyQuotaSnapshot:
    """手动触发一次 Antigravity 额度强制刷新（受 30 秒最小间隔保护）。"""
    agy = _resolve_agy_harness(registry, hub)
    agy.quota_poller.ensure_started()
    return await agy.quota_poller.refresh(force=True)


__all__ = ["router"]
