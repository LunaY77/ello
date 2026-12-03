# pyright: strict
"""FastAPI 应用工厂导出入口：从 ``ello.main`` 重导出 ``create_app`` 与 ``create_openapi_app``。"""

from __future__ import annotations

from ello.main import create_app, create_openapi_app, make_lifespan

__all__ = ["create_app", "create_openapi_app", "make_lifespan"]
