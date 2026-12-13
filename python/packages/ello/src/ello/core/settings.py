"""Server 统一配置：基于 pydantic-settings 与 python-dotenv 的分层配置加载与校验。

优先级：OS Env > 当前目录 .env > $ELLO_HOME/.env > $ELLO_HOME/config.toml > 默认值。
所有配置模型启用 `frozen=True, extra="forbid"`，未知键直接报错。
"""

from __future__ import annotations

import asyncio
import os
import re
import stat
import tomllib
from collections.abc import Mapping
from contextvars import ContextVar
from dataclasses import dataclass
from pathlib import Path
from typing import Annotated, Any, Literal, Self, cast, get_args

from dotenv import load_dotenv
from pydantic import BaseModel, ConfigDict, Field, HttpUrl, SecretStr, ValidationError, model_validator
from pydantic.fields import FieldInfo
from pydantic_settings import (
    BaseSettings,
    DotEnvSettingsSource,
    PydanticBaseSettingsSource,
    SettingsConfigDict,
)

from ello.core.logging import log
from ello_agent.context import CompactionPolicy
from ello_agent.errors import ModelConfigError
from ello_agent.memory import DEFAULT_FEEDBACK_MAX_CHARS
from ello_agent.models import CatalogResolver, ModelResolver, ResolvedModel
from ello_agent.models.profile import ModelProfile, ReasoningEffort
from ello_agent.models.retry import RetryPolicy

from .antigravity_config import AntigravityConfig
from .connectors import ConnectorsConfig
from .web_search import WebSearchConfig

_ENV_REF_RE = re.compile(r"^\$\{([A-Za-z_][A-Za-z0-9_]*)\}$")


def resolve_env_ref(value: str, environ: Mapping[str, str] = os.environ) -> str:
    """展开 `${VAR}` 占位符；非占位符原样返回。"""
    match = _ENV_REF_RE.match(value)
    if match is None:
        return value
    return environ.get(match.group(1), "")


class MemoryPolicy(BaseModel):
    """`[memory]`：后台记忆抽取。只在用户层配置：不受信的仓库不能关闭它或改变它使用的模型与开销。

    `enabled = false` 时 Server 不抽取记忆、不注入索引；memory 工具仍是内置工具，选择了它们的定义仍能读写。
    `model` 缺省时用 `auxiliary` 角色。
    """

    model_config = ConfigDict(frozen=True, extra="forbid")

    enabled: bool = True
    model: str = ""
    feedback_max_chars: int = Field(default=DEFAULT_FEEDBACK_MAX_CHARS, ge=-1)
    dream_cron: str = "0 4 * * *"
    extract: bool = True
    extract_idle_minutes: float = Field(default=10, gt=0, allow_inf_nan=False)
    extract_max_window_tokens: int = Field(default=40000, ge=1000)
    extract_max_turns: int = Field(default=8, ge=1)


type ContentPolicy = Literal["metadata", "full"]


class LangfuseExporter(BaseModel):
    """Langfuse 的 OTLP/HTTP 端点与凭据。secret 只从环境变量读取，不写进配置文件。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    base_url: HttpUrl
    """例如 http://localhost:3000；不提供缺省，避免误发到云端。"""
    public_key: str = Field(min_length=1)
    secret_key_env: str = Field(default="LANGFUSE_SECRET_KEY", min_length=1)


class TracingConfig(BaseModel):
    """`[tracing]`：是否导出 trace、导出到哪里、是否包含原文。只在用户层配置。

    `metadata`（缺省）只导出结构、耗时、状态、模型名与 token；`full` 另外导出用户输入、模型输出、
    工具参数与结果。
    """

    model_config = ConfigDict(frozen=True, extra="forbid")

    exporter: Literal["none", "file", "langfuse"] = "none"
    content: ContentPolicy = "metadata"
    langfuse: LangfuseExporter | None = None

    @model_validator(mode="after")
    def _check(self) -> Self:
        if self.exporter == "langfuse" and self.langfuse is None:
            raise ValueError('tracing.exporter = "langfuse" requires [tracing.langfuse]')
        return self


class ModelRoles(BaseModel):
    """角色对应的档案名或模型 id。"""

    model_config = ConfigDict(frozen=True, extra="forbid")
    primary: str | None = None
    auxiliary: str | None = None


_VALID_EFFORTS: frozenset[str] = frozenset(get_args(ReasoningEffort))


class FileModel(BaseModel):
    """外部 models.json 中的单条模型描述。"""

    model_config = ConfigDict(frozen=True)
    id: str = Field(min_length=1)
    name: str
    context: int = Field(ge=0)
    output: int = Field(ge=0)
    images: bool
    efforts: tuple[Annotated[str, Field(min_length=1)], ...]


class ModelFile(BaseModel):
    """外部 models.json 清单结构。"""

    model_config = ConfigDict(frozen=True)
    default: str
    base_url: str
    api_key: SecretStr
    models: tuple[FileModel, ...]


class FileResolver:
    """每次解析从文件读快照；正在请求的模型不持有可变配置。"""

    def __init__(self, path: Path, auxiliary: str | None):
        self.path, self.auxiliary = path, auxiliary

    async def resolve(self, ref: str) -> ResolvedModel:
        """异步读取模型清单快照并解析指定模型引用。"""
        return await asyncio.to_thread(self.resolve_sync, ref)

    async def aclose(self) -> None:
        """无长驻连接需要释放。"""
        return None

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

    def resolve_sync(self, ref: str) -> ResolvedModel:
        """同步读取模型清单快照并解析 `primary` / `auxiliary` 或显式模型 ID。"""
        data, entries = self._load_entries()
        if ref == "primary":
            name = data.default
        elif ref == "auxiliary":
            name = self.auxiliary if self.auxiliary in entries else data.default
        else:
            name = ref

        model = entries.get(name)
        if model is None:
            raise ModelConfigError(f"Unknown model {name!r} in {self.path}")

        supported_efforts: tuple[ReasoningEffort, ...] = tuple(
            cast(ReasoningEffort, e) for e in model.efforts if e in _VALID_EFFORTS
        )
        effort: ReasoningEffort | None = (
            ("medium" if "medium" in supported_efforts else supported_efforts[-1]) if supported_efforts else None
        )

        try:
            profile = ModelProfile(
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

        return ResolvedModel(profile.params(), profile.context_window, model.images, efforts=supported_efforts)


class ModelSource(BaseModel):
    """选择唯一生效的配置来源。"""

    model_config = ConfigDict(frozen=True, extra="forbid")
    source: Literal["config", "file"] = "config"
    file: Path | None = None
    profiles: dict[str, ModelProfile] = Field(default_factory=dict)
    roles: ModelRoles = ModelRoles()

    @model_validator(mode="before")
    @classmethod
    def _inactive(cls, value: object) -> object:
        if not isinstance(value, Mapping):
            return value
        raw = cast(Mapping[str, object], value)
        if raw.get("source") == "file":
            updated: dict[str, object] = {**raw, "profiles": {}}
            return updated
        return raw

    @model_validator(mode="after")
    def _roles(self) -> Self:
        if self.source == "config":
            if self.profiles and not self.roles.primary:
                raise ValueError("Set [models.roles] primary")
            for ref in (self.roles.primary, self.roles.auxiliary):
                if ref is not None and ref not in self.profiles:
                    raise ValueError("Unknown model in [models.roles]")
        return self

    def resolver(self, home: Path) -> ModelResolver:
        """根据配置返回文件或静态目录模型解析器。"""
        if self.source == "file":
            return FileResolver((self.file or home / "models.json").expanduser(), self.roles.auxiliary)
        return CatalogResolver(
            self.profiles, {"primary": self.roles.primary, "auxiliary": self.roles.auxiliary or self.roles.primary}
        )


class Section(BaseModel):
    """配置节基类：不可变且禁止未声明字段。"""

    model_config = ConfigDict(frozen=True, extra="forbid")


class ApiConfig(Section):
    """HTTP 控制面与鉴权配置。"""

    host: str = "127.0.0.1"
    port: int = Field(default=8765, ge=0, le=65535)
    allow_remote: bool = False
    pairing_address: str | None = None
    allow_public: bool = False
    refuse_public: bool = False
    token_env: str = "ELLO_API_TOKEN"  # noqa: S105
    cors_origins: tuple[str, ...] = (
        "tauri://localhost",
        "http://tauri.localhost",
        "http://127.0.0.1:5173",
        "http://localhost:5173",
    )

    @property
    def effective_allow_public(self) -> bool:
        """综合判定是否允许公网来源访问；`refuse_public` 为最高优先级硬拒绝开关。"""
        return self.allow_public and not self.refuse_public


class DelegationConfig(Section):
    """子会话分派配置。"""

    max_parallel: int = Field(default=3, gt=0)
    result_max_chars: int = Field(default=8000, gt=0)


class ExecutionConfig(Section):
    """命令执行边界与环境变量白/黑名单。"""

    grants: tuple[str, ...] = ()
    env_allow: tuple[str, ...] = ("PATH", "HOME", "LANG", "LC_ALL", "TZ", "TERM", "USER", "SHELL", "TMPDIR")
    env: dict[str, str] = Field(default_factory=dict)
    env_deny: tuple[str, ...] = ("ELLO_API_TOKEN",)


class ClaudeCodeConfig(Section):
    """Claude Code 外部 Harness 配置。"""

    bin: str = Field(default="claude", min_length=1)
    env_pass: tuple[str, ...] = ()


class HarnessConfig(Section):
    """外部 Harness 总配置。"""

    claude_code: ClaudeCodeConfig = ClaudeCodeConfig()
    antigravity: AntigravityConfig = AntigravityConfig()


class PermissionsConfig(Section):
    """原生工具权限门禁配置。"""

    ask_tools: tuple[str, ...] = ()
    deny_tools: tuple[str, ...] = ()
    ask_bash: tuple[str, ...] = (
        "git push*",
        "gh pr create*",
        "gh pr merge*",
        "gh issue comment*",
        "gh pr comment*",
        "gh release create*",
    )


class WorkerConfig(Section):
    """Worker 调度与合并窗口配置。"""

    merge_window_seconds: float = Field(default=2, ge=0, allow_inf_nan=False)


class RecoveryConfig(Section):
    """崩溃恢复与关服宽限配置。"""

    max_resumes: int = Field(default=2, ge=0)
    shutdown_grace_seconds: float = Field(default=10, ge=0, allow_inf_nan=False)


class OutboxConfig(Section):
    """待发送队列重试与单轮发送上限配置。"""

    backoff_seconds: tuple[Annotated[int, Field(ge=0)], ...] = Field(default=(10, 60, 600, 3600), min_length=1)
    max_attempts: int = Field(default=5, ge=1)
    max_sends_per_run: int = Field(default=5, ge=1)


class TimersConfig(Section):
    """定时器轮询与补跑配置。"""

    poll_seconds: float = Field(default=30, gt=0, allow_inf_nan=False)
    schedule_catchup_hours: float = Field(default=12, ge=0, allow_inf_nan=False)
    max_active: int = Field(default=50, ge=1)


class QuietHours(Section):
    """免打扰时段配置。"""

    enabled: bool = True
    start: str = Field(default="23:00", pattern=r"^([01][0-9]|2[0-3]):[0-5][0-9]$")
    end: str = Field(default="08:00", pattern=r"^([01][0-9]|2[0-3]):[0-5][0-9]$")


class SecurityConfig(Section):
    """宿主安全基线配置（默认关闭 `full_access`，需显式开启）。"""

    allow_full_access: bool = False


class LoggingConfig(Section):
    """日志级别与 SQL 调试开关配置。"""

    level: Literal["TRACE", "DEBUG", "INFO", "SUCCESS", "WARNING", "ERROR", "CRITICAL"] = "INFO"
    sql_debug: bool = False


@dataclass(frozen=True)
class _LoadContext:
    toml_data: dict[str, Any]
    cwd_env: Path | None
    home_env: Path | None


_LOAD_CONTEXT: ContextVar[_LoadContext | None] = ContextVar("_LOAD_CONTEXT", default=None)


class _TomlDictSource(PydanticBaseSettingsSource):
    """从已解析的 config.toml 字典提供配置源。"""

    def __init__(self, settings_cls: type[BaseSettings], data: dict[str, Any]) -> None:
        super().__init__(settings_cls)
        self._data = data

    def get_field_value(self, field: FieldInfo, field_name: str) -> tuple[Any, str, bool]:
        value = self._data.get(field_name)
        return value, field_name, False

    def __call__(self) -> dict[str, Any]:
        return dict(self._data)


class Settings(BaseSettings):
    """会话生效的统一配置（支持 OS Env > .env > $ELLO_HOME/.env > config.toml > defaults）。"""

    model_config = SettingsConfigDict(
        frozen=True,
        extra="forbid",
        env_prefix="ELLO_",
        env_nested_delimiter="__",
        case_sensitive=False,
        dotenv_filtering="only_existing",
    )

    timezone: str = ""
    api: ApiConfig = ApiConfig()
    security: SecurityConfig = SecurityConfig()
    connectors: ConnectorsConfig = ConnectorsConfig()
    permissions: PermissionsConfig = PermissionsConfig()
    execution: ExecutionConfig = ExecutionConfig()
    delegation: DelegationConfig = DelegationConfig()
    harness: HarnessConfig = HarnessConfig()
    worker: WorkerConfig = WorkerConfig()
    recovery: RecoveryConfig = RecoveryConfig()
    timers: TimersConfig = TimersConfig()
    quiet_hours: QuietHours = QuietHours()
    outbox: OutboxConfig = OutboxConfig()
    logging: LoggingConfig = LoggingConfig()
    models: ModelSource = Field(default_factory=ModelSource)
    model_retry: RetryPolicy = Field(default_factory=RetryPolicy)
    context: CompactionPolicy = Field(default_factory=CompactionPolicy)
    memory: MemoryPolicy = Field(default_factory=MemoryPolicy)
    tracing: TracingConfig = Field(default_factory=TracingConfig)
    web_search: WebSearchConfig = WebSearchConfig()

    @property
    def memory_model(self) -> str:
        """后台记忆抽取使用的模型引用。"""
        return self.memory.model or "auxiliary"

    @classmethod
    def settings_customise_sources(
        cls,
        settings_cls: type[BaseSettings],
        init_settings: PydanticBaseSettingsSource,
        env_settings: PydanticBaseSettingsSource,
        dotenv_settings: PydanticBaseSettingsSource,
        file_secret_settings: PydanticBaseSettingsSource,
    ) -> tuple[PydanticBaseSettingsSource, ...]:
        ctx = _LOAD_CONTEXT.get()
        if ctx is None:
            return (init_settings, env_settings, dotenv_settings)
        sources: list[PydanticBaseSettingsSource] = [init_settings, env_settings]
        if ctx.cwd_env is not None:
            sources.append(DotEnvSettingsSource(settings_cls, env_file=ctx.cwd_env, env_file_encoding="utf-8"))
        if ctx.home_env is not None:
            sources.append(DotEnvSettingsSource(settings_cls, env_file=ctx.home_env, env_file_encoding="utf-8"))
        sources.append(_TomlDictSource(settings_cls, ctx.toml_data))
        return tuple(sources)

    @classmethod
    def load(cls, path: Path, *, cwd_env: Path | None = Path(".env")) -> Self:
        """按标准优先级读取配置：OS Env > .env > $ELLO_HOME/.env > config.toml > 默认值。

        Raises:
            ValueError: TOML 非法或字段校验失败；消息以 `<path>:` 开头并保留具体字段错误。
        """
        origin = str(path)
        toml_data: dict[str, Any] = {}
        if path.exists():
            if os.name == "posix" and (path.stat().st_mode & (stat.S_IRGRP | stat.S_IROTH)):
                log.warning(
                    f"{path} may contain API keys and is accessible by other users; run `chmod 600 {path}`",
                    event_name="config_file_insecure_permissions",
                    config_path=str(path),
                )
            toml_data = _toml(path.read_text(encoding="utf-8"), origin)
            _reject_legacy_keys(toml_data, origin)

        home_env = path.parent / ".env"
        if cwd_env is not None and cwd_env.is_file():
            load_dotenv(cwd_env, override=False)
        if home_env.is_file():
            load_dotenv(home_env, override=False)

        token = _LOAD_CONTEXT.set(_LoadContext(toml_data=toml_data, cwd_env=cwd_env, home_env=home_env))
        try:
            return cls()
        except ValidationError as exc:
            raise _format_validation_error(exc, origin) from exc
        finally:
            _LOAD_CONTEXT.reset(token)


ElloConfig = Settings


def _toml(text: str, origin: str) -> dict[str, Any]:
    try:
        return tomllib.loads(text)
    except tomllib.TOMLDecodeError as exc:
        raise ValueError(f"{origin}: invalid TOML: {exc}") from exc


def _reject_legacy_keys(data: dict[str, Any], origin: str) -> None:
    for old, new in (
        ("primary_model", "[models.roles] primary"),
        ("auxiliary_model", "[models.roles] auxiliary"),
        ("channels", "[connectors]"),
    ):
        if old in data:
            raise ValueError(f"{origin}: use {new} instead of {old}")


def _format_validation_error(exc: ValidationError, origin: str) -> ValueError:
    errors = exc.errors(include_input=False)
    details: list[str] = []
    has_models_error = False
    for err in errors:
        loc_parts = tuple(map(str, err["loc"]))
        if loc_parts and loc_parts[0] == "models":
            has_models_error = True
        loc = ".".join(loc_parts)
        details.append(f"{loc}: {err['msg']}" if loc else err["msg"])
    message = f"{origin}: {'; '.join(details)}"
    if has_models_error:
        message += "; use [models.profiles.<name>] with api_model and base_url, and [models.roles]"
    return ValueError(message)
