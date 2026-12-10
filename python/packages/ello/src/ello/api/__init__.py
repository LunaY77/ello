# pyright: strict
"""HTTP API 包：延迟导出 FastAPI 应用工厂与 OpenAPI 构造器，避免子模块导入触发路由循环依赖。"""

from __future__ import annotations

from typing import TYPE_CHECKING, Any

if TYPE_CHECKING:
    from ello.main import create_app, create_openapi_app


def __getattr__(name: str) -> Any:
    if name in ("create_app", "create_openapi_app"):
        from ello import main as main_module

        return getattr(main_module, name)
    raise AttributeError(f"module {__name__!r} has no attribute {name!r}")


__all__ = ["create_app", "create_openapi_app"]
