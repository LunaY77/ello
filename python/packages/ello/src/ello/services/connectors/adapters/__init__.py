# pyright: strict
"""连接器可插拔适配器子包命名空间（按子包动态发现注册，零平台硬编码）。"""

from __future__ import annotations

import importlib
import pkgutil
from collections.abc import Callable
from typing import cast

from ..protocol import AdapterRegistry


def register_builtin_adapters(registry: AdapterRegistry) -> list[str]:
    """扫描并调用本包下所有适配器子包的 `register_adapter(registry)`，返回已注册子包列表。"""
    registered: list[str] = []
    for module_info in pkgutil.iter_modules(__path__):
        if module_info.name.startswith("_"):
            continue
        module = importlib.import_module(f"{__name__}.{module_info.name}")
        registrar = getattr(module, "register_adapter", None)
        if callable(registrar):
            cast(Callable[[AdapterRegistry], object], registrar)(registry)
            registered.append(module_info.name)
    return registered


__all__ = ["register_builtin_adapters"]
