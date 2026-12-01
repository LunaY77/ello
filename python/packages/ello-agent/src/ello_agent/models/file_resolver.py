"""基于 models.json 快照的模型解析器：复用共享 ModelClientPool，避免每次请求新建客户端。"""

import asyncio
from pathlib import Path
from typing import Annotated, cast, get_args

from loguru import logger
from pydantic import BaseModel, ConfigDict, Field, SecretStr

from ello_agent.errors import ModelConfigError

from .base import ModelClientPool, ResolvedModel
from .profile import ModelProfile, ReasoningEffort

_VALID_EFFORTS: frozenset[str] = frozenset(get_args(ReasoningEffort))


class FileModel(BaseModel):
    """models.json 中的单条模型描述。"""

    model_config = ConfigDict(frozen=True, extra="ignore")

    id: str = Field(min_length=1)
    name: str
    context: int = Field(ge=0)
    output: int = Field(ge=0)
    images: bool
    efforts: tuple[Annotated[str, Field(min_length=1)], ...]


class ModelFile(BaseModel):
    """models.json 清单快照结构。"""

    model_config = ConfigDict(frozen=True, extra="ignore")

    default: str
    base_url: str
    api_key: SecretStr
    models: tuple[FileModel, ...]


class FileModelResolver:
    """每次解析从 models.json 读取快照，并复用共享 ModelClientPool 发起请求。"""

    def __init__(
        self,
        path: Path,
        auxiliary: str | None = None,
        *,
        pool: ModelClientPool | None = None,
    ) -> None:
        self.path = path
        self.auxiliary = auxiliary
        self._owns_pool = pool is None
        self._pool = pool if pool is not None else ModelClientPool()

    @property
    def pool(self) -> ModelClientPool:
        """该解析器复用的共享模型连接池。"""
        return self._pool

    async def resolve(self, ref: str) -> ResolvedModel:
        """异步读取 models.json 快照并解析指定模型引用。"""
        return await asyncio.to_thread(self.resolve_sync, ref)

    async def aclose(self) -> None:
        """幂等关闭自建连接池；外部注入的共享连接池由调用方统一管理生命周期。"""
        if self._owns_pool:
            await self._pool.aclose()

    def resolve_sync(self, ref: str) -> ResolvedModel:
        """同步读取 models.json 快照并解析 `primary`、`auxiliary` 或显式模型 ID。"""
        data, entries = self._load_entries()
        name = self._select_name(ref, data, entries)
        model = entries.get(name)
        if model is None:
            raise ModelConfigError(f"Unknown model {name!r} in {self.path}")
        supported_efforts: tuple[ReasoningEffort, ...] = tuple(
            cast("ReasoningEffort", item) for item in model.efforts if item in _VALID_EFFORTS
        )
        default_effort: ReasoningEffort = "medium"
        effort: ReasoningEffort | None = (
            (default_effort if default_effort in supported_efforts else supported_efforts[-1])
            if supported_efforts
            else None
        )
        profile = self._build_profile(data, model, effort)
        logger.debug("Resolved file model ref={} model={} path={}", ref, model.id, self.path)
        return ResolvedModel(
            profile.params(),
            profile.context_window,
            model.images,
            completion=self._pool.complete,
            efforts=supported_efforts,
        )

    def _load_entries(self) -> tuple[ModelFile, dict[str, FileModel]]:
        try:
            raw = self.path.read_bytes()
        except OSError as exc:
            raise ModelConfigError(f"Cannot read model file {self.path}: {exc}") from exc
        try:
            data = ModelFile.model_validate_json(raw)
        except ValueError as exc:
            raise ModelConfigError(f"Invalid model file {self.path}: {exc}") from exc
        entries = {model.id: model for model in data.models}
        if len(entries) != len(data.models):
            raise ModelConfigError(f"Duplicate model id in {self.path}")
        if data.default not in entries:
            raise ModelConfigError(f"Default model {data.default!r} not found in {self.path}")
        return data, entries

    def _select_name(self, ref: str, data: ModelFile, entries: dict[str, FileModel]) -> str:
        if ref == "primary":
            return data.default
        if ref == "auxiliary":
            return self.auxiliary if self.auxiliary in entries else data.default
        return ref

    def _build_profile(self, data: ModelFile, model: FileModel, effort: ReasoningEffort | None) -> ModelProfile:
        try:
            return ModelProfile(
                api_model=model.id,
                base_url=data.base_url,
                api_key=data.api_key,
                context_window=model.context or None,
                max_output_tokens=model.output or None,
                image_input=model.images,
                reasoning_effort=effort,
            )
        except ValueError as exc:
            raise ModelConfigError(f"Invalid model profile {model.id!r} in {self.path}: {exc}") from exc


__all__ = ["FileModel", "FileModelResolver", "ModelFile"]
