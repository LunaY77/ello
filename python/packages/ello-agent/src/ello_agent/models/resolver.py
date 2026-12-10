"""只在生效的档案集合内解析角色和模型名。"""

from collections.abc import Mapping
from types import MappingProxyType
from typing import Self

from ello_agent.errors import ModelConfigError

from .base import ModelClientPool, ResolvedModel
from .profile import ModelProfile


class CatalogResolver:
    """基于一组命名档案和角色映射的模型解析器；同一档案在派生链中只解析一次，共享底层连接池。"""

    def __init__(
        self,
        profiles: Mapping[str, ModelProfile],
        roles: Mapping[str, str | None],
        *,
        pool: ModelClientPool | None = None,
    ) -> None:
        self._profiles = profiles
        self._roles = roles
        self._pool = pool or ModelClientPool()
        self._resolved: dict[str, ResolvedModel] = {}

    @property
    def profiles(self) -> Mapping[str, ModelProfile]:
        """已配置命名模型档案的只读映射。"""
        return MappingProxyType(self._profiles)

    @property
    def roles(self) -> Mapping[str, str | None]:
        """已配置角色到档案名的只读映射。"""
        return MappingProxyType(self._roles)

    async def resolve(self, ref: str) -> ResolvedModel:
        """解析 `primary`、`auxiliary`、档案名。

        Raises:
            ModelConfigError: 角色未配置、引用未知或档案凭据缺失。
        """
        return self.resolve_sync(ref)

    def resolve_sync(self, ref: str) -> ResolvedModel:
        """同步解析静态档案，供启动期配置校验使用。"""
        name = self._role(ref)
        if name not in self._resolved:
            self._resolved[name] = self._build(name)
        return self._resolved[name]

    def with_roles(self, roles: Mapping[str, str | None]) -> Self:
        """同一组档案、不同角色映射的解析器；与本解析器共享已解析的模型与连接池。"""
        derived = type(self)(self._profiles, roles, pool=self._pool)
        derived._resolved = self._resolved
        return derived

    async def aclose(self) -> None:
        """关闭共享 HTTP 连接池。"""
        await self._pool.aclose()

    def _role(self, ref: str) -> str:
        if ref not in self._roles:
            return ref
        if (name := self._roles[ref]) is None:
            raise ModelConfigError(f"Model role {ref!r} is not configured")
        return name

    def _build(self, name: str) -> ResolvedModel:
        if (profile := self._profiles.get(name)) is not None:
            return ResolvedModel(
                profile.params(),
                profile.context_window,
                profile.image_input,
                completion=self._pool.complete,
            )
        raise ModelConfigError(f"Unknown model {name!r}")
