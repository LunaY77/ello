"""按 ADR-0019 的顺序解析模型引用：角色 → 命名档案 → `provider:model`。"""

from ello_server.config import ElloConfig
from ello_server.errors import ModelConfigError

from .base import ResolvedModel
from .providers import build_model, infer


class CatalogResolver:
    """基于 ElloConfig 的模型解析器；同一引用只构造一次 client。"""

    def __init__(self, config: ElloConfig) -> None:
        self._config = config
        self._resolved: dict[str, ResolvedModel] = {}

    def resolve(self, ref: str) -> ResolvedModel:
        """解析 `primary`、`auxiliary`、档案名或 `provider:model`。

        Raises:
            ModelConfigError: 角色未配置、引用未知或档案凭据缺失。
        """
        name = self._role(ref)
        if name not in self._resolved:
            self._resolved[name] = self._build(name)
        return self._resolved[name]

    def _role(self, ref: str) -> str:
        roles = {"primary": self._config.primary_model, "auxiliary": self._config.auxiliary_model}
        if ref not in roles:
            return ref
        if (name := roles[ref]) is None:
            raise ModelConfigError(f"Model role {ref!r} is not configured")
        return name

    def _build(self, name: str) -> ResolvedModel:
        if (profile := self._config.models.get(name)) is not None:
            return ResolvedModel(build_model(profile), profile.settings(), profile.context_window)
        if ":" in name:
            return ResolvedModel(infer(name))
        raise ModelConfigError(f"Unknown model {name!r}")
