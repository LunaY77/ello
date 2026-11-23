"""Server 配置：读取用户目录下唯一的 `config.toml` 并校验模型来源。

所有层级使用 `frozen=True, extra="forbid"`，未知键直接报错。本包只被装配根导入。
"""

import asyncio
import stat
import tomllib
from pathlib import Path
from typing import Annotated, Any, Literal, Self

from loguru import logger
from pydantic import BaseModel, ConfigDict, Field, HttpUrl, SecretStr, ValidationError, model_validator

from ello_agent.context import CompactionPolicy
from ello_agent.errors import ModelConfigError
from ello_agent.memory import DEFAULT_FEEDBACK_MAX_CHARS
from ello_agent.models import CatalogResolver, ModelResolver, ResolvedModel
from ello_agent.models.profile import ModelProfile, ReasoningEffort
from ello_agent.models.retry import RetryPolicy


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
    extract_idle_minutes: float = Field(default=10, gt=0)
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


class FileModel(BaseModel):
    model_config = ConfigDict(frozen=True)
    id: str = Field(min_length=1)
    name: str
    context: int = Field(ge=0)
    output: int = Field(ge=0)
    images: bool
    efforts: tuple[ReasoningEffort, ...]


class ModelFile(BaseModel):
    model_config = ConfigDict(frozen=True)
    default: str
    base_url: str
    api_key: SecretStr
    models: tuple[FileModel, ...]


class FileResolver:
    """每次解析从文件读快照；正在请求的模型不持有可变配置。"""

    def __init__(self, path: Path, auxiliary: str | None):
        self.path, self.auxiliary = path, auxiliary

    async def for_run(self, ref: str) -> ResolvedModel:
        return await asyncio.to_thread(self.resolve, ref)

    def resolve(self, ref: str) -> ResolvedModel:
        try:
            data = ModelFile.model_validate_json(self.path.read_bytes())
            entries = {m.id: m for m in data.models}
            if data.default not in entries or len(entries) != len(data.models):
                raise ValueError
            name = (
                data.default
                if ref == "primary"
                else ((self.auxiliary if self.auxiliary in entries else data.default) if ref == "auxiliary" else ref)
            )
            m = entries[name or ""]
            effort = ("medium" if "medium" in m.efforts else m.efforts[-1]) if m.efforts else None
            profile = ModelProfile(
                api_model=m.id,
                base_url=data.base_url,
                api_key=data.api_key,
                context_window=m.context or None,
                max_output_tokens=m.output or None,
                image_input=m.images,
                reasoning_effort=effort,
            )
            return ResolvedModel(profile.params(), profile.context_window, m.images, efforts=m.efforts)
        except (OSError, ValueError, KeyError):
            raise ModelConfigError("Model source is unavailable or invalid") from None


class ModelSource(BaseModel):
    """选择唯一生效的模型来源。"""

    model_config = ConfigDict(frozen=True, extra="forbid")
    source: Literal["config", "file"] = "config"
    file: Path | None = None
    profiles: dict[str, ModelProfile] = Field(default_factory=dict)
    roles: ModelRoles = ModelRoles()

    @model_validator(mode="before")
    @classmethod
    def _inactive(cls, value: Any) -> Any:
        if isinstance(value, dict) and value.get("source") == "file":
            return {**value, "profiles": {}}
        return value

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
        if self.source == "file":
            return FileResolver((self.file or home / "models.json").expanduser(), self.roles.auxiliary)
        return CatalogResolver(
            self.profiles, {"primary": self.roles.primary, "auxiliary": self.roles.auxiliary or self.roles.primary}
        )


class Section(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")


class FeishuConfig(Section):
    app_id_env: str = Field(default="ELLO_FEISHU_APP_ID", min_length=1)
    app_secret_env: str = Field(default="ELLO_FEISHU_APP_SECRET", min_length=1)
    owner_open_ids: tuple[Annotated[str, Field(pattern=r"^(ou_[\w-]+|\$\{[A-Za-z_][A-Za-z0-9_]*\})$")], ...] = Field(
        min_length=1
    )
    reaction_emoji: str = Field(default="OK", min_length=1)
    max_file_mb: int = Field(default=30, gt=0)
    chunk_chars: int = Field(default=4000, gt=0)
    dedupe_window_minutes: int = Field(default=30, gt=0)


class ChannelsConfig(Section):
    feishu: FeishuConfig | None = None


class ApiConfig(Section):
    host: str = "127.0.0.1"
    port: int = Field(default=8765, ge=0, le=65535)
    allow_remote: bool = False
    token_env: str = "ELLO_API_TOKEN"
    cors_origins: tuple[str, ...] = (
        "tauri://localhost",
        "http://tauri.localhost",
        "http://127.0.0.1:5173",
        "http://localhost:5173",
    )


class DelegationConfig(Section):
    max_parallel: int = Field(default=3, gt=0)
    result_max_chars: int = Field(default=8000, gt=0)


class ExecutionConfig(Section):
    grants: tuple[str, ...] = ()
    env_allow: tuple[str, ...] = ("PATH", "HOME", "LANG", "LC_ALL", "TZ", "TERM", "USER", "SHELL", "TMPDIR")
    env: dict[str, str] = Field(default_factory=dict)
    env_deny: tuple[str, ...] = ("ELLO_API_TOKEN",)


class ClaudeCodeConfig(Section):
    bin: str = Field(default="claude", min_length=1)
    env_pass: tuple[str, ...] = ()


class HarnessConfig(Section):
    claude_code: ClaudeCodeConfig = ClaudeCodeConfig()


class WorkerConfig(Section):
    merge_window_seconds: float = Field(default=2, ge=0, allow_inf_nan=False)


class RecoveryConfig(Section):
    max_resumes: int = Field(default=2, ge=0)
    shutdown_grace_seconds: float = Field(default=10, ge=0, allow_inf_nan=False)


class OutboxConfig(Section):
    backoff_seconds: tuple[Annotated[int, Field(ge=0)], ...] = Field(default=(10, 60, 600, 3600), min_length=1)
    max_attempts: int = Field(default=5, ge=1)
    max_sends_per_run: int = Field(default=5, ge=1)


class TimersConfig(Section):
    poll_seconds: float = Field(default=30, gt=0, allow_inf_nan=False)
    schedule_catchup_hours: float = Field(default=12, ge=0, allow_inf_nan=False)
    max_active: int = Field(default=50, ge=1)


class QuietHours(Section):
    enabled: bool = True
    start: str = Field(default="23:00", pattern=r"^([01][0-9]|2[0-3]):[0-5][0-9]$")
    end: str = Field(default="08:00", pattern=r"^([01][0-9]|2[0-3]):[0-5][0-9]$")


class LoggingConfig(Section):
    level: Literal["TRACE", "DEBUG", "INFO", "SUCCESS", "WARNING", "ERROR", "CRITICAL"] = "INFO"


class ElloConfig(BaseModel):
    """会话生效的用户配置。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    timezone: str = ""
    api: ApiConfig = ApiConfig()
    channels: ChannelsConfig = ChannelsConfig()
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

    @property
    def memory_model(self) -> str:
        return self.memory.model or "auxiliary"

    @classmethod
    def load(cls, path: Path) -> Self:
        """读取用户层配置文件；文件不存在时返回空配置。文件对 group 或 other 可读时记录 warning，仍然加载。

        Raises:
            ValueError: TOML 非法或字段校验失败；消息以 `Invalid {path}:` 开头。
        """
        if not path.exists():
            return cls()
        if path.stat().st_mode & (stat.S_IRGRP | stat.S_IROTH):
            logger.warning("{} may contain API keys and is accessible by other users; run `chmod 600 {}`", path, path)
        return _validated(cls, _toml(path.read_text(encoding="utf-8"), str(path)), str(path))


def _toml(text: str, origin: str) -> dict[str, Any]:
    try:
        return tomllib.loads(text)
    except tomllib.TOMLDecodeError:
        raise ValueError(f"{origin}: invalid TOML") from None


def _validated[ConfigT: ElloConfig](cls: type[ConfigT], data: dict[str, Any], origin: str) -> ConfigT:
    try:
        for old, new in (("primary_model", "[models.roles] primary"), ("auxiliary_model", "[models.roles] auxiliary")):
            if old in data:
                raise ValueError(f"{origin}: use {new} instead of {old}")
        # 后续部件拥有的配置只核对键名；未启用的能力不参与本步装配。
        reserved = {
            "permissions": "ask_tools deny_tools ask_bash",
        }
        data = data.copy()
        for section, keys in reserved.items():
            top, _, child = section.partition(".")
            if top not in data:
                continue
            fields = data.pop(top)
            if child:
                if not isinstance(fields, dict) or fields.keys() != {child}:
                    raise ValueError(f"{origin}: invalid {top}")
                fields = fields[child]
            if not isinstance(fields, dict):
                raise ValueError(f"{origin}: invalid {section}")
            for key in fields.keys() - set(keys.split()):
                raise ValueError(f"{origin}: unknown {section}.{key}")
        return cls.model_validate(data)
    except ValidationError as exc:
        keys = ", ".join(".".join(map(str, e["loc"])) for e in exc.errors(include_input=False))
        raise ValueError(
            f"{origin}: invalid {keys}; use [models.profiles.<name>] with api_model and base_url, and [models.roles]"
        ) from None
