# pyright: strict
"""Ello v2 工作流控制面 FastAPI 路由（`/v1/workflows/*`）：CRUD、202 异步运行、游标历史与事件触发。"""

from __future__ import annotations

from collections.abc import Callable, Coroutine, Sequence
from typing import Annotated, Any
from weakref import WeakKeyDictionary

from fastapi import APIRouter, Body, Depends, Header, Path, Query, Request, Response, status
from fastapi.encoders import jsonable_encoder
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse
from fastapi.routing import APIRoute

from ello.core.errors import DomainError, ServerDrainingError
from ello.core.lifespan import LifespanCoordinator
from ello.models.enums import WorkflowTriggerKind
from ello.services.sessions.idempotency import IdempotencyGuard
from ello.services.workflows import (
    CreateWorkflowInput,
    TriggerEventRequest,
    TriggerEventResponse,
    TriggerWorkflowRequest,
    TriggerWorkflowResponse,
    UpdateWorkflowInput,
    WorkflowEngine,
    WorkflowOverlapSkippedError,
    WorkflowPage,
    WorkflowRunPage,
    WorkflowValidationError,
    WorkflowView,
)
from ello_agent.errors import ElloError

from ..deps import require_auth
from ..errors import Fault

type WorkflowEngineProvider = WorkflowEngine | Callable[[], WorkflowEngine]

_IDEM_GUARDS: WeakKeyDictionary[WorkflowEngine, IdempotencyGuard] = WeakKeyDictionary()


def _v2_json_response(status_code: int, content: dict[str, Any]) -> JSONResponse:
    return JSONResponse(status_code=status_code, content=content, media_type="application/json; charset=utf-8")


def _translate_exception(exc: Exception) -> JSONResponse | None:
    if isinstance(exc, DomainError):
        return _v2_json_response(exc.http_status, exc.to_envelope())
    if isinstance(exc, RequestValidationError):
        encoded = jsonable_encoder(exc.errors(), custom_encoder={BaseException: str})
        return _v2_json_response(
            status.HTTP_422_UNPROCESSABLE_CONTENT,
            {
                "error": {
                    "code": "VALIDATION_ERROR",
                    "message": "Invalid request payload or query parameters.",
                    "retryable": False,
                    "details": {"errors": encoded},
                }
            },
        )
    if isinstance(exc, Fault):
        return _v2_json_response(
            exc.status_code,
            {
                "error": {
                    "code": exc.code,
                    "message": str(exc.detail),
                    "retryable": exc.status_code == status.HTTP_503_SERVICE_UNAVAILABLE,
                    "details": dict(exc.details),
                }
            },
        )
    if isinstance(exc, ElloError):
        return _v2_json_response(
            status.HTTP_400_BAD_REQUEST,
            {
                "error": {
                    "code": exc.code.value,
                    "message": exc.message,
                    "retryable": False,
                    "details": {},
                }
            },
        )
    return None


class _WorkflowRoute(APIRoute):
    """统一将工作流领域错误、校验异常（`jsonable_encoder`）与鉴权/排水异常转为 v2 错误信封。"""

    def get_route_handler(self) -> Callable[[Request], Coroutine[Any, Any, Response]]:
        original = super().get_route_handler()

        async def _wrapped(request: Request) -> Response:
            try:
                return await original(request)
            except Exception as exc:
                translated = _translate_exception(exc)
                if translated is not None:
                    return translated
                raise

        return _wrapped


def get_workflow_engine(request: Request) -> WorkflowEngine:
    """从 FastAPI 应用状态获取 `WorkflowEngine` 实例（支持 `app.state.workflow_engine` 或 `shell.workflow_engine`）。"""
    direct = getattr(request.app.state, "workflow_engine", None)
    if isinstance(direct, WorkflowEngine):
        return direct
    shell = getattr(request.app.state, "shell", None)
    nested = getattr(shell, "workflow_engine", None)
    if isinstance(nested, WorkflowEngine):
        return nested
    raise Fault(status.HTTP_503_SERVICE_UNAVAILABLE, "A0001", "WorkflowEngine is not configured on app.state")


def _get_idem_guard(engine: WorkflowEngine) -> IdempotencyGuard:
    guard = _IDEM_GUARDS.get(engine)
    if guard is None:
        guard = IdempotencyGuard(engine.db)
        _IDEM_GUARDS[engine] = guard
    return guard


def _normalize_idempotency_key(raw: str | None) -> str | None:
    if raw is None:
        return None
    stripped = raw.strip()
    if not stripped:
        raise WorkflowValidationError(
            "Idempotency-Key header must not be empty.",
            details={"header": "Idempotency-Key"},
        )
    return stripped


def _check_draining(
    request: Request,
    *,
    engine: WorkflowEngine | None = None,
    explicit_lifespan: LifespanCoordinator | None = None,
) -> None:
    if request.method in ("GET", "HEAD", "OPTIONS"):
        return
    if explicit_lifespan is not None and explicit_lifespan.is_draining:
        raise ServerDrainingError()
    app_lifespan = getattr(request.app.state, "lifespan", None)
    if isinstance(app_lifespan, LifespanCoordinator) and app_lifespan.is_draining:
        raise ServerDrainingError()
    if engine is not None and engine.is_draining:
        raise ServerDrainingError()


def _resolve_engine(request: Request, provider: WorkflowEngineProvider | None) -> WorkflowEngine:
    if provider is None:
        return get_workflow_engine(request)
    return provider() if callable(provider) else provider


def _register_crud_routes(
    api_router: APIRouter,
    engine_provider: WorkflowEngineProvider | None,
    explicit_lifespan: LifespanCoordinator | None,
) -> None:
    @api_router.get("", response_model=WorkflowPage)
    async def list_workflows(
        request: Request,
        bot_id: Annotated[str | None, Query()] = None,
        enabled_only: Annotated[bool, Query()] = False,
        trigger_kind: Annotated[WorkflowTriggerKind | None, Query()] = None,
        cursor: Annotated[str | None, Query()] = None,
        limit: Annotated[int, Query(ge=1, le=200)] = 50,
    ) -> WorkflowPage:
        """游标分页列举工作流定义。"""
        engine = _resolve_engine(request, engine_provider)
        return await engine.list_workflows(
            bot_id=bot_id,
            enabled_only=enabled_only,
            trigger_kind=trigger_kind,
            cursor=cursor,
            limit=limit,
        )

    @api_router.post("", response_model=WorkflowView, status_code=status.HTTP_201_CREATED)
    async def create_workflow(
        request: Request,
        payload: CreateWorkflowInput,
        idempotency_key: Annotated[str | None, Header(alias="Idempotency-Key")] = None,
    ) -> WorkflowView:
        """创建工作流（强制校验调度表达式、precheck 语法与 CLI 防封号红线）。"""
        engine = _resolve_engine(request, engine_provider)
        _check_draining(request, engine=engine, explicit_lifespan=explicit_lifespan)
        idem = _normalize_idempotency_key(idempotency_key)
        result, _replayed = await _get_idem_guard(engine).execute(
            idem_key=idem,
            method="POST",
            route="/v1/workflows",
            payload=payload.model_dump(mode="json"),
            status_code=status.HTTP_201_CREATED,
            response_model=WorkflowView,
            action=lambda: engine.create_workflow(payload),
        )
        return result

    @api_router.get("/{wf_id}", response_model=WorkflowView)
    async def get_workflow(
        request: Request,
        wf_id: Annotated[str, Path(min_length=1)],
    ) -> WorkflowView:
        """查询单个工作流定义详情。"""
        engine = _resolve_engine(request, engine_provider)
        return await engine.get_workflow(wf_id)

    @api_router.patch("/{wf_id}", response_model=WorkflowView)
    async def update_workflow(
        request: Request,
        wf_id: Annotated[str, Path(min_length=1)],
        payload: UpdateWorkflowInput,
    ) -> WorkflowView:
        """按乐观锁 `expected_revision` 更新工作流配置（409 冲突保护）。"""
        engine = _resolve_engine(request, engine_provider)
        _check_draining(request, engine=engine, explicit_lifespan=explicit_lifespan)
        return await engine.update_workflow(wf_id, payload)

    @api_router.delete("/{wf_id}", status_code=status.HTTP_204_NO_CONTENT)
    async def delete_workflow(
        request: Request,
        wf_id: Annotated[str, Path(min_length=1)],
    ) -> Response:
        """删除工作流定义。"""
        engine = _resolve_engine(request, engine_provider)
        _check_draining(request, engine=engine, explicit_lifespan=explicit_lifespan)
        await engine.delete_workflow(wf_id)
        return Response(status_code=status.HTTP_204_NO_CONTENT)


def _register_execution_routes(
    api_router: APIRouter,
    engine_provider: WorkflowEngineProvider | None,
    explicit_lifespan: LifespanCoordinator | None,
) -> None:
    @api_router.post(
        "/events/{event_name}",
        response_model=TriggerEventResponse,
        status_code=status.HTTP_202_ACCEPTED,
    )
    async def trigger_event_workflows(
        request: Request,
        event_name: Annotated[str, Path(min_length=1)],
        payload: Annotated[TriggerEventRequest | None, Body()] = None,
    ) -> TriggerEventResponse:
        """按事件名匹配全部已启用 `event` 类型工作流并异步触发（202 Accepted）。"""
        engine = _resolve_engine(request, engine_provider)
        _check_draining(request, engine=engine, explicit_lifespan=explicit_lifespan)
        body = payload or TriggerEventRequest()
        return await engine.trigger_event(event_name, payload=body.payload)

    @api_router.post(
        "/{wf_id}/run",
        response_model=TriggerWorkflowResponse,
        status_code=status.HTTP_202_ACCEPTED,
    )
    async def run_workflow(
        request: Request,
        wf_id: Annotated[str, Path(min_length=1)],
        payload: Annotated[TriggerWorkflowRequest | None, Body()] = None,
        idempotency_key: Annotated[str | None, Header(alias="Idempotency-Key")] = None,
    ) -> TriggerWorkflowResponse:
        """手动异步触发工作流：立即落盘 `queued` 并返回 `202 Accepted`（支持 `Idempotency-Key`）。"""
        engine = _resolve_engine(request, engine_provider)
        _check_draining(request, engine=engine, explicit_lifespan=explicit_lifespan)
        idem = _normalize_idempotency_key(idempotency_key)
        body = payload or TriggerWorkflowRequest()

        async def _trigger() -> TriggerWorkflowResponse:
            res = await engine.trigger_workflow(
                wf_id,
                source="manual",
                event_payload=body.event_payload,
                override_prompt=body.override_prompt,
            )
            if not res.accepted:
                raise WorkflowOverlapSkippedError(
                    workflow_id=wf_id,
                    active_workflow_run_id=res.active_workflow_run_id,
                )
            return res

        result, _replayed = await _get_idem_guard(engine).execute(
            idem_key=idem,
            method="POST",
            route=f"/v1/workflows/{wf_id}/run",
            payload=body.model_dump(mode="json"),
            status_code=status.HTTP_202_ACCEPTED,
            response_model=TriggerWorkflowResponse,
            action=_trigger,
        )
        return result

    @api_router.get("/{wf_id}/runs", response_model=WorkflowRunPage)
    async def list_workflow_runs(
        request: Request,
        wf_id: Annotated[str, Path(min_length=1)],
        cursor: Annotated[str | None, Query()] = None,
        limit: Annotated[int, Query(ge=1, le=200)] = 50,
    ) -> WorkflowRunPage:
        """游标分页查询指定工作流的执行与投递历史。"""
        engine = _resolve_engine(request, engine_provider)
        return await engine.list_workflow_runs(wf_id, cursor=cursor, limit=limit)


def create_workflows_router(
    engine: WorkflowEngineProvider | None = None,
    *,
    prefix: str = "/workflows",
    dependencies: Sequence[Any] | None = None,
    lifespan: LifespanCoordinator | None = None,
) -> APIRouter:
    """构造可注入 `WorkflowEngine` 与 `LifespanCoordinator` 的 v2 Workflows FastAPI 路由。"""

    def _draining_guard(request: Request) -> None:
        _check_draining(request, explicit_lifespan=lifespan)

    effective_deps = list(dependencies) if dependencies is not None else []
    effective_deps.append(Depends(_draining_guard))
    api_router = APIRouter(
        prefix=prefix,
        tags=["workflows"],
        dependencies=effective_deps,
        route_class=_WorkflowRoute,
    )
    # 静态前缀 `/events/{event_name}` 必须在 `/{wf_id}` 之前注册
    _register_execution_routes(api_router, engine, lifespan)
    _register_crud_routes(api_router, engine, lifespan)
    return api_router


router = create_workflows_router(dependencies=[Depends(require_auth)])

__all__ = [
    "WorkflowEngineProvider",
    "create_workflows_router",
    "get_workflow_engine",
    "router",
]
